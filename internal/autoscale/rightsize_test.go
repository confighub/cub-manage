// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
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
			name: "limits are kept by default",
			container: Container{Name: "app",
				Requests: map[string]string{"cpu": "500m", "memory": "512Mi"},
				Limits:   map[string]string{"cpu": "1", "memory": "1Gi"}},
			opts: SizeOptions{Use: UseTarget, Resources: both, Tolerance: 0.1},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "500m", NewRequest: "163m", Recommended: "163m", OldLimit: "1"},
				// 272061154 bytes is 259.46Mi, rounded up.
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "260Mi", Recommended: "260Mi", OldLimit: "1Gi"},
			},
		},
		{
			name:      "a kept limit below the new request is raised to it",
			container: Container{Name: "app", Requests: map[string]string{"cpu": "100m"}, Limits: map[string]string{"cpu": "120m"}},
			opts:      SizeOptions{Use: UseTarget, Resources: []string{"cpu"}, Tolerance: 0.1},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "100m", NewRequest: "163m", Recommended: "163m", OldLimit: "120m", NewLimit: "163m",
					Note: "limit raised to 163m, the new request"},
			},
		},
		{
			name: "limits keep their ratio to the requests, a memory limit no lower than the upper bound",
			container: Container{Name: "app",
				Requests: map[string]string{"cpu": "500m", "memory": "512Mi"},
				Limits:   map[string]string{"cpu": "1", "memory": "2Gi"}},
			opts: SizeOptions{Use: UseTarget, Resources: both, Tolerance: 0.1, Limits: LimitsRatio},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "500m", NewRequest: "163m", Recommended: "163m", OldLimit: "1", NewLimit: "326m"},
				// The ratio would make it 1040Mi; the upper bound is 1Gi, which is lower.
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "260Mi", Recommended: "260Mi", OldLimit: "2Gi", NewLimit: "1040Mi"},
			},
		},
		{
			name: "a memory limit lowered by its ratio stops at the upper bound",
			container: Container{Name: "app",
				Requests: map[string]string{"memory": "1Gi"}, Limits: map[string]string{"memory": "2Gi"}},
			opts: SizeOptions{Use: UseTarget, Resources: []string{"memory"}, Tolerance: 0.1, Limits: LimitsRatio},
			want: []ResourceChange{
				// The ratio would make it 520Mi.
				{Container: "app", Resource: "memory", OldRequest: "1Gi", NewRequest: "260Mi", Recommended: "260Mi", OldLimit: "2Gi", NewLimit: "1Gi",
					Note: "limit kept at 1Gi, the VPA's upper bound or the old limit, whichever is lower"},
			},
		},
		{
			name:      "a container with no limit is given none, and one with no requests gets them",
			container: Container{Name: "app"},
			opts:      SizeOptions{Use: UseTarget, Resources: both},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", NewRequest: "163m", Recommended: "163m"},
				{Container: "app", Resource: "memory", NewRequest: "260Mi", Recommended: "260Mi"},
			},
		},
		{
			name:      "a limit with no request stands for both, so with ratio the limit follows the request",
			container: Container{Name: "app", Limits: map[string]string{"cpu": "2"}},
			opts:      SizeOptions{Use: UseTarget, Resources: []string{"cpu"}, Limits: LimitsRatio},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", NewRequest: "163m", Recommended: "163m", OldLimit: "2", NewLimit: "163m"},
			},
		},
		{
			name:      "a limit factor replaces the ratio, and the upper bound can be used",
			container: Container{Name: "app", Requests: map[string]string{"cpu": "250m"}, Limits: map[string]string{"cpu": "4"}},
			opts:      SizeOptions{Use: UseUpperBound, Resources: []string{"cpu"}, Limits: LimitsFactor, LimitFactor: 1.5},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "250m", NewRequest: "1", Recommended: "1", OldLimit: "4", NewLimit: "1500m"},
			},
		},
		{
			name: "memory gets headroom over the target, and requests no less than the minimums",
			container: Container{Name: "app",
				Requests: map[string]string{"cpu": "500m", "memory": "512Mi"}},
			opts: SizeOptions{Use: UseTarget, Resources: both, Tolerance: 0.1, MemoryHeadroom: 0.2,
				MinRequests: map[string]resource.Quantity{"cpu": resource.MustParse("200m"), "memory": resource.MustParse("64Mi")}},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "500m", NewRequest: "200m", Recommended: "163m"},
				// 259.46Mi plus 20% is 311.35Mi, rounded up.
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "312Mi", Recommended: "260Mi"},
			},
		},
		{
			name: "memory can be sized from the upper bound while cpu stays at the target",
			container: Container{Name: "app",
				Requests: map[string]string{"cpu": "500m", "memory": "512Mi"}, Limits: map[string]string{"memory": "2Gi"}},
			opts: SizeOptions{Use: UseTarget, MemoryUse: UseUpperBound, Resources: both, Tolerance: 0.1},
			want: []ResourceChange{
				{Container: "app", Resource: "cpu", OldRequest: "500m", NewRequest: "163m", Recommended: "163m"},
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "1Gi", Recommended: "1Gi", OldLimit: "2Gi"},
			},
		},
		{
			name:      "the tolerance compares against the request after headroom",
			container: Container{Name: "app", Requests: map[string]string{"memory": "300Mi"}},
			opts:      SizeOptions{Use: UseTarget, Resources: []string{"memory"}, Tolerance: 0.1, MemoryHeadroom: 0.2},
			kept:      map[string]string{"memory": "request 300Mi is within 10% of 312Mi"},
		},
		{
			name: "a kept memory limit the new request would take more than 80% of is raised",
			container: Container{Name: "app",
				Requests: map[string]string{"cpu": "100m", "memory": "128Mi"}, Limits: map[string]string{"cpu": "200m", "memory": "320Mi"}},
			opts: SizeOptions{Use: UseTarget, Resources: both, MemoryHeadroom: 0.2},
			want: []ResourceChange{
				// A cpu limit is raised only when the request is above it.
				{Container: "app", Resource: "cpu", OldRequest: "100m", NewRequest: "163m", Recommended: "163m", OldLimit: "200m"},
				// 312Mi is 97.5% of 320Mi. The upper bound, 1Gi, is over twice the target,
				// 259.46Mi, so the limit goes to twice that, rounded up.
				{Container: "app", Resource: "memory", OldRequest: "128Mi", NewRequest: "312Mi", Recommended: "260Mi", OldLimit: "320Mi", NewLimit: "519Mi",
					Note: "limit raised to 519Mi, 2 times the VPA's target, as its upper bound, 1Gi, rests on little history"},
			},
		},
		{
			name:      "a request within the tolerance is kept",
			container: Container{Name: "app", Requests: map[string]string{"cpu": "170m", "memory": "512Mi"}},
			opts:      SizeOptions{Use: UseTarget, Resources: both, Tolerance: 0.1},
			want: []ResourceChange{
				{Container: "app", Resource: "memory", OldRequest: "512Mi", NewRequest: "260Mi", Recommended: "260Mi"},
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

// A limit that is raised goes to what makes the new request 80% of it or to the
// VPA's upper bound, whichever is higher.
func TestRaisedMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		target, upper string
		limit, note   string
	}{
		{"the upper bound is higher", "600Mi", "993Mi", "993Mi", "limit raised to 993Mi, the VPA's upper bound"},
		{"the upper bound is lower", "600Mi", "700Mi", "900Mi", "limit raised to 900Mi, so the new request is at most 80% of it"},
		{"the upper bound rests on little history", "600Mi", "15Gi", "1200Mi",
			"limit raised to 1200Mi, 2 times the VPA's target, as its upper bound, 15Gi, rests on little history"},
		{"there is no upper bound", "600Mi", "", "900Mi", "limit raised to 900Mi, so the new request is at most 80% of it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := Recommendation{Container: "app", Target: map[string]string{"memory": tc.target}}
			if tc.upper != "" {
				rec.UpperBound = map[string]string{"memory": tc.upper}
			}
			c := Container{Name: "app", Requests: map[string]string{"memory": "256Mi"}, Limits: map[string]string{"memory": "512Mi"}}
			got, _, err := Size(c, rec, SizeOptions{Use: UseTarget, Resources: []string{"memory"}, MemoryHeadroom: 0.2})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].NewRequest != "720Mi" || got[0].NewLimit != tc.limit || got[0].Note != tc.note {
				t.Errorf("got %+v, want a 720Mi request and limit %s, %q", got, tc.limit, tc.note)
			}
		})
	}
}

func TestSpread(t *testing.T) {
	for _, tc := range []struct {
		rec   Recommendation
		want  float64
		which string
	}{
		{Recommendation{Target: map[string]string{"cpu": "100m", "memory": "100Mi"}, UpperBound: map[string]string{"cpu": "150m", "memory": "400Mi"}}, 4, "memory"},
		{Recommendation{Target: map[string]string{"cpu": "100m"}, UpperBound: map[string]string{"cpu": "250m", "memory": "1Gi"}}, 2.5, "cpu"},
		{Recommendation{Target: map[string]string{"cpu": "100m"}}, 0, ""},
	} {
		got, which := tc.rec.Spread()
		if got != tc.want || which != tc.which {
			t.Errorf("%+v: got %g %s, want %g %s", tc.rec, got, which, tc.want, tc.which)
		}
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
