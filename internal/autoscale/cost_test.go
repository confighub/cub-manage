// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func i64(n int64) *int64 { return &n }

func TestDefaultRateBook(t *testing.T) {
	b := DefaultRateBook()
	if b.HoursPerMonth != 730 {
		t.Errorf("hours: %v", b.HoursPerMonth)
	}
	r, note := b.For("gcp", "us-central1")
	if r.Region != "us-central1" || note != "" {
		t.Errorf("gcp us-central1: %+v %q", r, note)
	}
	r, note = b.For("", "")
	if r.Provider != "aws" || r.Region != "us-east-1" || note != "no Region label: priced at aws us-east-1" {
		t.Errorf("default: %+v %q", r, note)
	}
	if _, note = b.For("aws", "mars-1"); note != "no rates for aws mars-1: priced at aws us-east-1" {
		t.Errorf("unpriced: %q", note)
	}
	// The Space's labels choose the rates, and its Provider wins over the flag.
	r, _ = b.RatesFor(ResourceOrigin{SpaceLabels: map[string]string{"Region": "europe-west1", "Provider": "gcp"}}, "aws")
	if r.Provider != "gcp" {
		t.Errorf("labels: %+v", r)
	}
}

func TestLoadRateBook(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "rates.yaml")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	b, err := LoadRateBook(write("defaultProvider: onprem\ndefaultRegion: dc1\nrates:\n- {provider: onprem, region: dc1, cpu: 0.02, memory: 0.003}\n"))
	if err != nil || b.HoursPerMonth != 730 {
		t.Fatalf("%v %+v", err, b)
	}
	if _, err := LoadRateBook(write("defaultProvider: aws\ndefaultRegion: us-east-1\nrates:\n- {provider: aws, region: us-east-1, cpus: 1}\n")); err == nil {
		t.Error("an unknown field should fail")
	}
	if _, err := LoadRateBook(write("defaultProvider: aws\ndefaultRegion: eu-west-1\nrates:\n- {provider: aws, region: us-east-1, cpu: 1}\n")); err == nil {
		t.Error("a default region with no rates should fail")
	}
}

func TestRequestsOf(t *testing.T) {
	w := &WorkloadEntity{Containers: []Container{
		{Name: "app", Requests: map[string]string{"cpu": "500m", "memory": "1Gi"}, Limits: map[string]string{"nvidia.com/gpu": "1"}},
		// A limit with no request is requested.
		{Name: "sidecar", Limits: map[string]string{"cpu": "250m", "memory": "512Mi"}},
		{Name: "bare"},
	}, ClaimStorage: []string{"10Gi", "512Mi"}}
	got := RequestsOf(w)
	want := PodRequests{CPU: 0.75, Memory: 1.5, GPU: 1, Storage: 10.5, Unrequested: []string{"bare"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestReplicasOf(t *testing.T) {
	web := &WorkloadEntity{Kind: "Deployment", Name: "web", Namespace: "shop", Replicas: i64(3)}
	if got := ReplicasOf(web, nil); got != (ReplicaRange{Min: 3, Max: 3}) {
		t.Errorf("replicas: %+v", got)
	}
	if got := ReplicasOf(&WorkloadEntity{Kind: "Deployment", Name: "web"}, nil); got != (ReplicaRange{Min: 1, Max: 1}) {
		t.Errorf("default: %+v", got)
	}
	hpa := &Autoscaler{Kind: KindHPA, Name: "web", Namespace: "shop", TargetKind: "Deployment", TargetName: "web", Max: i64(10)}
	if got := ReplicasOf(web, []*Autoscaler{hpa}); got != (ReplicaRange{Min: 1, Max: 10, Autoscaler: "HorizontalPodAutoscaler web"}) {
		t.Errorf("HPA: %+v", got)
	}
	so := &Autoscaler{Kind: KindScaledObject, Name: "web", Namespace: "shop", TargetName: "web"}
	if got := ReplicasOf(web, []*Autoscaler{so}); got != (ReplicaRange{Min: 0, Max: 100, Autoscaler: "ScaledObject web"}) {
		t.Errorf("ScaledObject: %+v", got)
	}
}

func TestCostOf(t *testing.T) {
	book := &RateBook{DefaultProvider: "aws", DefaultRegion: "r", HoursPerMonth: 100,
		Rates: []Rate{{Provider: "aws", Region: "r", CPU: 1, Memory: 0.5, GPU: 10, Storage: 2}}}
	w := &WorkloadEntity{Kind: "StatefulSet", Name: "db", Namespace: "shop", Replicas: i64(2),
		Containers:   []Container{{Name: "db", Requests: map[string]string{"cpu": "2", "memory": "4Gi"}}},
		ClaimStorage: []string{"10Gi"}}
	c := &ClusterAutoscale{Cluster: "prod", Workloads: []*WorkloadEntity{w}}
	got := CostOf(c, w, book, "")
	// A pod: 2 cores × $1 + 4GiB × $0.5, for 100 hours, plus 10GiB × $2; two pods.
	if !near(got.Monthly, 2*(400+20)) || !near(got.MonthlyMax, got.Monthly) {
		t.Errorf("monthly: %v .. %v", got.Monthly, got.MonthlyMax)
	}
}

func TestMonthlySaving(t *testing.T) {
	rate := Rate{CPU: 0.04, Memory: 0.005}
	if got := (ResourceChange{Resource: "cpu", OldRequest: "500m", NewRequest: "100m"}).MonthlySaving(rate, 730); !near(got, 0.4*0.04*730) {
		t.Errorf("cpu: %v", got)
	}
	if got := (ResourceChange{Resource: "memory", OldRequest: "256Mi", NewRequest: "512Mi"}).MonthlySaving(rate, 730); !near(got, -0.25*0.005*730) {
		t.Errorf("memory: %v", got)
	}
	// With no request, the limit was the request.
	if got := (ResourceChange{Resource: "cpu", OldLimit: "1", NewRequest: "500m"}).MonthlySaving(rate, 730); !near(got, 0.5*0.04*730) {
		t.Errorf("limit: %v", got)
	}
}

func TestBuildFleetReadsClaimStorage(t *testing.T) {
	clusters := BuildFleet([]FleetResource{res("c1", doc(t, `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"db","namespace":"shop"},
		"spec":{"volumeClaimTemplates":[{"spec":{"resources":{"requests":{"storage":"20Gi"}}}},{"spec":{}}]}}`))})
	if got := clusters["c1"].Workloads[0].ClaimStorage; !reflect.DeepEqual(got, []string{"20Gi"}) {
		t.Errorf("got %v", got)
	}
}
