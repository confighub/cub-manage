// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cub

import (
	"testing"

	"github.com/confighub/sdk/core/cubapi"
)

func TestUnitCluster(t *testing.T) {
	shared := map[string]int{"prod-us-1/target": 1, "prod-eu-1/target": 1, "prod-oci": 1}
	cases := []struct {
		name string
		unit cubapi.UnitMeta
		want string
	}{
		{"unshared slug", cubapi.UnitMeta{TargetSlug: "prod-oci", TargetSpaceSlug: "fleet"}, "prod-oci"},
		{"shared slug", cubapi.UnitMeta{TargetSlug: "target", TargetSpaceSlug: "prod-eu-1"}, "prod-eu-1/target"},
		{"no Target", cubapi.UnitMeta{SpaceSlug: "base"}, cubapi.ClusterNone},
	}
	for _, tc := range cases {
		if got := UnitCluster(tc.unit, shared); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Two clusters can be bound to one Target, and one cluster to two; each cluster
// takes the facts of the first of its Targets by ID.
func TestAssignFacts(t *testing.T) {
	clustersOf := map[string][]string{
		"t1": {"prod-us-1/target"},
		"t2": {"prod-eu-1/target", "eu"},
		"t3": {"eu"},
	}
	facts := map[string]map[string]string{
		"t1": {"Zones": "a"},
		"t2": {"Zones": "b"},
		"t3": {"Zones": "c"},
	}
	got := map[string]map[string]string{}
	assignFacts(got, clustersOf, []string{"t1", "t2", "t3", "t4"}, facts)
	want := map[string]string{"prod-us-1/target": "a", "prod-eu-1/target": "b", "eu": "b"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for cluster, zones := range want {
		if got[cluster]["Zones"] != zones {
			t.Errorf("%s: got %v, want Zones %s", cluster, got[cluster], zones)
		}
	}
}

func TestClusterName(t *testing.T) {
	if got := clusterName("target", "prod-us-1", true); got != "prod-us-1/target" {
		t.Errorf("shared: got %q", got)
	}
	if got := clusterName("prod-oci", "fleet", false); got != "prod-oci" {
		t.Errorf("unshared: got %q", got)
	}
}
