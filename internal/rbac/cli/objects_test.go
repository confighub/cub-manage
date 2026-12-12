// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/confighub/cub-manage/internal/rbac"
	"github.com/confighub/cub-manage/internal/rbac/reduce"
)

func TestObjectFilter(t *testing.T) {
	o := rbac.Object{Kind: "Secret", Name: "loki", Labels: map[string]string{"grafana_datasource": "1", "team": "obs"}}
	for _, tc := range []struct {
		f    objectFilter
		want bool
	}{
		{objectFilter{labels: []string{"grafana_datasource"}}, true},
		{objectFilter{labels: []string{"grafana_datasource=1", "team=obs"}}, true},
		{objectFilter{labels: []string{"grafana_datasource=0"}}, false},
		{objectFilter{kind: "configmap"}, false},
		{objectFilter{kind: "secret", unread: true}, true},
		{objectFilter{unread: true, labels: []string{"team"}, name: "other"}, false},
	} {
		if got := tc.f.keep(o); got != tc.want {
			t.Errorf("%+v: got %v, want %v", tc.f, got, tc.want)
		}
	}
}

// Objects the same container finds by label are counted; any that differ in what reads or creates
// them, or that nothing reads, keep a line of their own.
func TestObjectRowsCountsWhatOneContainerFinds(t *testing.T) {
	byLabel := rbac.Reader{Kind: "Deployment", Namespace: "obs", Name: "viewer", Container: "sync", Label: "dashboard=1"}
	byName := rbac.Reader{Kind: "Deployment", Namespace: "obs", Name: "viewer"}
	var objects []rbac.Object
	add := func(cluster, name, createdBy string, readers ...rbac.Reader) {
		objects = append(objects, rbac.Object{Cluster: cluster, Kind: "Secret", Namespace: "obs", Name: name,
			CreatedBy: createdBy, Space: "obs-" + cluster, Unit: name, ReadBy: readers})
	}
	for i := range 5 {
		add("eu", fmt.Sprintf("board-%d", i), "", byLabel)
	}
	for i := range groupAbove {
		add("us", fmt.Sprintf("board-%d", i), "", byLabel)
	}
	add("eu", "generated", "ExternalSecret obs/generated", byLabel)
	add("eu", "also-mounted", "", byLabel, byName)
	for i := range 5 {
		add("eu", fmt.Sprintf("unread-%d", i), "")
	}

	var b strings.Builder
	printObjects(&b, objects, false, false)
	out := b.String()
	for _, want := range []string{"(5 objects)", "obs-eu/*", "generated", "also-mounted", "unread-4", "--all lists each", "15 object(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the table does not have %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "obs-eu/board-") || strings.Count(out, "obs-us/board-") != groupAbove {
		t.Errorf("counted the wrong objects:\n%s", out)
	}
	b.Reset()
	printObjects(&b, objects, false, true)
	if out := b.String(); strings.Count(out, "/board-") != 5+groupAbove || strings.Contains(out, "--all") {
		t.Errorf("--all does not list each object:\n%s", out)
	}
}

func TestPrintUses(t *testing.T) {
	var b strings.Builder
	use := rbac.Use{Cluster: "eu", Space: "obs-eu", Unit: "viewer", Workload: "Deployment obs/viewer", Container: "sync",
		Kind: "Secret", Label: "source=1", Setting: "RESOURCE=both", Namespaces: []string{"ALL"}}
	nothing := use
	use.Finds = []rbac.Object{{Namespace: "obs", Name: "db", CreatedBy: "ExternalSecret obs/db"}}
	printUses(&b, []rbac.Use{use, nothing, {Cluster: "eu", Space: "obs-eu", Unit: "app", Workload: "Deployment obs/app"}})
	lines := strings.Split(b.String(), "\n")
	for i, want := range [][]string{
		1: {"obs-eu/viewer", "Secret source=1", "ALL", "RESOURCE=both", "obs/db (created by ExternalSecret obs/db)"},
		2: {"obs-eu/viewer", "none"},
		3: {"obs-eu/app", "not known"},
		5: {"1 workload(s) say nothing"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("line %d does not have %q:\n%s", i, w, b.String())
			}
		}
	}
}

func TestGrantedByLabel(t *testing.T) {
	got := grantedByLabel([]reduce.GrantingRule{
		{Space: "rbac", Unit: "reader", Rule: 2, Resources: []string{"a", "b", "c", "d", "e", "f"}, Verbs: []string{"get", "list"}},
		{Space: "rbac", Unit: "named", Rule: 0, Resources: []string{"secrets"}, ResourceNames: []string{"tls"}, Verbs: []string{"get"}},
	})
	if want := "rbac/reader rule 2: a,b,c,d,+2 [get,list]; rbac/named rule 0: secrets [get] named tls"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := grantedByLabel(nil); got != "-" {
		t.Errorf("a builtin role's rules are in no Unit: got %q", got)
	}
}
