// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"
)

func containerFrom(t *testing.T, doc string) Container {
	t.Helper()
	var tmpl map[string]any
	if err := yaml.Unmarshal([]byte(doc), &tmpl); err != nil {
		t.Fatal(err)
	}
	cs := parseContainers(tmpl)
	if len(cs) != 1 {
		t.Fatalf("got %d containers", len(cs))
	}
	return cs[0]
}

func TestParseRuntime(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want *Runtime
	}{
		{
			name: "nothing set",
			doc:  "spec: {containers: [{name: app, env: [{name: PORT, value: '80'}]}]}",
		},
		{
			name: "the command line wins over JAVA_TOOL_OPTIONS",
			doc: `spec:
  containers:
  - name: app
    env:
    - {name: JAVA_TOOL_OPTIONS, value: "-Xms64m -Xmx384m"}
    args: ["-XX:MaxHeapSize=1g", "-jar", "app.jar"]`,
			want: &Runtime{JavaHeap: &Setting{Source: "command line", Raw: "-XX:MaxHeapSize=1g", Value: 1 << 30}}},
		{
			name: "a heap in JAVA_TOOL_OPTIONS",
			doc:  `spec: {containers: [{name: app, env: [{name: JAVA_TOOL_OPTIONS, value: "-Xms64m -Xmx384m"}]}]}`,
			want: &Runtime{JavaHeap: &Setting{Source: "env JAVA_TOOL_OPTIONS", Raw: "-Xmx384m", Value: 384 << 20}}},
		{
			name: "Go's settings, and a variable from a ConfigMap is not seen",
			doc: `spec:
  containers:
  - name: app
    env:
    - {name: GOMEMLIMIT, value: 460MiB}
    - {name: GOMAXPROCS, value: "2"}
    - {name: JAVA_TOOL_OPTIONS, valueFrom: {configMapKeyRef: {name: jvm, key: opts}}}`,
			want: &Runtime{
				GoMemLimit: &Setting{Source: "env GOMEMLIMIT", Raw: "460MiB", Value: 460 << 20},
				GoMaxProcs: &Setting{Source: "env GOMAXPROCS", Raw: "2", Value: 2}}},
		{
			name: "GOMEMLIMIT off is no limit",
			doc:  `spec: {containers: [{name: app, env: [{name: GOMEMLIMIT, value: "off"}]}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := containerFrom(t, tc.doc).Runtime
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestParseSizes(t *testing.T) {
	for in, want := range map[string]float64{"384m": 384 << 20, "2G": 2 << 30, "512k": 512 << 10, "1048576": 1 << 20} {
		if got, ok := parseJavaSize(in); !ok || got != want {
			t.Errorf("parseJavaSize(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "m", "1.5g", "0"} {
		if _, ok := parseJavaSize(in); ok {
			t.Errorf("parseJavaSize(%q) should fail", in)
		}
	}
	for in, want := range map[string]float64{"460MiB": 460 << 20, "1GiB": 1 << 30, "1048576B": 1 << 20, "1048576": 1 << 20} {
		if got, ok := parseGoSize(in); !ok || got != want {
			t.Errorf("parseGoSize(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	if _, ok := parseGoSize("off"); ok {
		t.Error("parseGoSize(off) should fail")
	}
}

func TestSizeKeepsRoomForTheJavaHeap(t *testing.T) {
	jvm := Container{Name: "server",
		Requests: map[string]string{"memory": "400Mi"}, Limits: map[string]string{"memory": "600Mi"},
		Runtime: &Runtime{JavaHeap: &Setting{Source: "env JAVA_TOOL_OPTIONS", Raw: "-Xmx384m", Value: 384 << 20}}}
	opts := SizeOptions{Use: UseTarget, Resources: []string{"memory"}, Tolerance: 0.1, Limits: LimitsRatio}

	// 200Mi with the 1.5 ratio would be a 300Mi limit; the 384Mi heap needs 512Mi.
	got, _, err := Size(jvm, Recommendation{Container: "server", Target: map[string]string{"memory": "200Mi"}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []ResourceChange{{Container: "server", Resource: "memory", OldRequest: "400Mi", NewRequest: "200Mi", Recommended: "200Mi", OldLimit: "600Mi", NewLimit: "512Mi",
		Note: "limit kept at 512Mi, so the JVM's -Xmx384m heap (env JAVA_TOOL_OPTIONS) is at most 75% of it"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}

	// A limit already above the floor is left to the ratio.
	got, _, err = Size(jvm, Recommendation{Container: "server", Target: map[string]string{"memory": "500Mi"}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].NewLimit != "750Mi" || got[0].Note != "" {
		t.Errorf("got %+v", got[0])
	}

	// A kept limit stays when the heap fits it, and is raised when it does not.
	opts.Limits = LimitsKeep
	got, _, err = Size(jvm, Recommendation{Container: "server", Target: map[string]string{"memory": "200Mi"}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].NewLimit != "" {
		t.Errorf("kept limit changed: %+v", got[0])
	}
	small := jvm
	small.Limits = map[string]string{"memory": "450Mi"}
	got, _, err = Size(small, Recommendation{Container: "server", Target: map[string]string{"memory": "200Mi"}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].NewLimit != "512Mi" {
		t.Errorf("kept limit below the heap's floor: %+v", got[0])
	}
}

func TestRuntimeChanges(t *testing.T) {
	goApp := Container{Name: "app", Runtime: &Runtime{
		GoMemLimit: &Setting{Source: "env GOMEMLIMIT", Raw: "460MiB", Value: 460 << 20},
		GoMaxProcs: &Setting{Source: "env GOMAXPROCS", Raw: "2", Value: 2}}}
	got := RuntimeChanges(goApp, []ResourceChange{
		{Container: "app", Resource: "cpu", OldRequest: "1", NewRequest: "400m", OldLimit: "2", NewLimit: "800m"},
		{Container: "app", Resource: "memory", OldRequest: "256Mi", NewRequest: "128Mi", OldLimit: "512Mi", NewLimit: "256Mi"},
	})
	want := []RuntimeChange{
		{Container: "app", Setting: "GOMAXPROCS", Source: "env GOMAXPROCS", Old: "2", New: "1"},
		// 460MiB of 512Mi is 89.8%, of 256Mi 230MiB.
		{Container: "app", Setting: "GOMEMLIMIT", Source: "env GOMEMLIMIT", Old: "460MiB", New: "230MiB"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}

	// A GOMAXPROCS other than the limit rounded up was chosen, and is reported; a
	// GOMEMLIMIT with no limit to keep a ratio to is 90% of the new one.
	got = RuntimeChanges(goApp, []ResourceChange{
		{Container: "app", Resource: "cpu", OldRequest: "1", NewRequest: "400m", OldLimit: "4", NewLimit: "1600m"},
		{Container: "app", Resource: "memory", NewRequest: "128Mi", NewLimit: "256Mi"},
	})
	want = []RuntimeChange{
		{Container: "app", Setting: "GOMAXPROCS", Source: "env GOMAXPROCS", Old: "2",
			Note: "left as it is, since it was not the CPU limit rounded up; the new limit, 1600m, rounds up to 2"},
		{Container: "app", Setting: "GOMEMLIMIT", Source: "env GOMEMLIMIT", Old: "460MiB", New: "230MiB"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}

	// A JVM's heap is reported when its memory limit changes.
	jvm := Container{Name: "server", Runtime: &Runtime{JavaHeap: &Setting{Source: "env JAVA_TOOL_OPTIONS", Raw: "-Xmx384m", Value: 384 << 20}}}
	got = RuntimeChanges(jvm, []ResourceChange{{Container: "server", Resource: "memory", NewRequest: "200Mi", OldLimit: "600Mi", NewLimit: "512Mi"}})
	want = []RuntimeChange{{Container: "server", Setting: "-Xmx", Source: "env JAVA_TOOL_OPTIONS", Old: "-Xmx384m",
		Note: "the heap stays 384Mi whatever the limit; -XX:MaxRAMPercentage=75 in place of -Xmx384m would size it from the limit"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
