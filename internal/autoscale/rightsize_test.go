// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"reflect"
	"testing"
)

const observedVPAYAML = `apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: web-vpa
  namespace: shop
status:
  recommendation:
    containerRecommendations:
    - containerName: app
      lowerBound: {cpu: 100m, memory: "262144k"}
      target: {cpu: 163m, memory: "272061154"}
      uncappedTarget: {cpu: 163m, memory: "272061154"}
      upperBound: {cpu: "1", memory: 1Gi}
`

func TestParseObservedVPA(t *testing.T) {
	v, err := ParseObservedVPA([]byte(observedVPAYAML))
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "web-vpa" || v.Namespace != "shop" || len(v.Recommendations) != 1 {
		t.Fatalf("parsed %+v", v)
	}
	r := v.Recommendations[0]
	if r.Container != "app" || r.Target["cpu"] != "163m" || r.UpperBound["memory"] != "1Gi" {
		t.Errorf("recommendation %+v", r)
	}
	if _, err := ParseObservedVPA([]byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n")); err == nil {
		t.Error("a ConfigMap was taken for a VerticalPodAutoscaler")
	}
}

func TestSize(t *testing.T) {
	rec := Recommendation{
		Container:  "app",
		Target:     map[string]string{"cpu": "163m", "memory": "272061154"},
		UpperBound: map[string]string{"cpu": "1", "memory": "1Gi"},
	}
	both := []string{"cpu", "memory"}
	for _, tc := range []struct {
		name      string
		container Container
		opts      SizeOptions
		want      []ResourceChange
		kept      map[string]string
	}{
		{
			name: "limits keep their ratio to the requests",
			container: Container{Name: "app",
				Requests: map[string]string{"cpu": "500m", "memory": "512Mi"},
				Limits:   map[string]string{"cpu": "1", "memory": "1Gi"}},
			opts: SizeOptions{Use: UseTarget, Resources: both, Tolerance: 0.1},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "500m", NewRequest: "163m", OldLimit: "1", NewLimit: "326m"},
				// 272061154 bytes is 259.46Mi, rounded up.
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "260Mi", OldLimit: "1Gi", NewLimit: "520Mi"},
			},
		},
		{
			name:      "a container with no limit is given none, and one with no requests gets them",
			container: Container{Name: "app"},
			opts:      SizeOptions{Use: UseTarget, Resources: both},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", NewRequest: "163m"},
				{Container: "app", Resource: "memory", NewRequest: "260Mi"},
			},
		},
		{
			name:      "a limit with no request stands for both, so the limit follows the request",
			container: Container{Name: "app", Limits: map[string]string{"memory": "2Gi"}},
			opts:      SizeOptions{Use: UseTarget, Resources: []string{"memory"}},
			want: []ResourceChange{
				{Container: "app", Resource: "memory", NewRequest: "260Mi", OldLimit: "2Gi", NewLimit: "260Mi"},
			},
		},
		{
			name:      "a limit factor replaces the ratio, and the upper bound can be used",
			container: Container{Name: "app", Requests: map[string]string{"cpu": "250m"}, Limits: map[string]string{"cpu": "4"}},
			opts:      SizeOptions{Use: UseUpperBound, Resources: []string{"cpu"}, LimitFactor: 1.5},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "250m", NewRequest: "1", OldLimit: "4", NewLimit: "1500m"},
			},
		},
		{
			name:      "a request within the tolerance is kept",
			container: Container{Name: "app", Requests: map[string]string{"cpu": "170m", "memory": "512Mi"}},
			opts:      SizeOptions{Use: UseTarget, Resources: both, Tolerance: 0.1},
			want: []ResourceChange{
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "260Mi"},
			},
			kept: map[string]string{"cpu": "request 170m is within 10% of 163m"},
		},
		{
			name:      "a resource with no recommendation is kept",
			container: Container{Name: "app"},
			opts:      SizeOptions{Use: UseTarget, Resources: []string{"ephemeral-storage"}},
			kept:      map[string]string{"ephemeral-storage": "no target recommended"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, kept, err := Size(tc.container, rec, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("changes:\n got %+v\nwant %+v", got, tc.want)
			}
			if tc.kept == nil {
				tc.kept = map[string]string{}
			}
			if !reflect.DeepEqual(kept, tc.kept) {
				t.Errorf("kept: got %v, want %v", kept, tc.kept)
			}
		})
	}
}

func TestFormatRoundsUp(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"cpu", "1500m"}:         "1500m",
		{"cpu", "2"}:             "2",
		{"cpu", "0.0101"}:        "11m",
		{"memory", "1Gi"}:        "1Gi",
		{"memory", "262144k"}:    "250Mi",
		{"memory", "1048577"}:    "2Mi",
		{"memory", "2147483648"}: "2Gi",
	} {
		q, err := roundUp(in[0], in[1])
		if err != nil {
			t.Fatal(err)
		}
		if got := format(in[0], q); got != want {
			t.Errorf("%s %s: got %s, want %s", in[0], in[1], got, want)
		}
	}
}
