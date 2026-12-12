// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/confighub/sdk/configkit/yqkit"
	"github.com/confighub/sdk/core/cubapi"
	goclientnew "github.com/confighub/sdk/core/openapi/goclient-new"
	"github.com/confighub/sdk/managerkit/write"

	"github.com/confighub/cub-manage/internal/autoscale"
)

// One Unit's edit sets each container's requests and limits, and the runtime
// settings brought in step with them, in the workload it names.
func TestUnitEditExpression(t *testing.T) {
	const deployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
spec:
  template:
    spec:
      containers:
      - name: app
        env:
        - name: GOMEMLIMIT
          value: 460MiB
        - name: PORT
          value: "8080"
        resources:
          requests: {memory: 256Mi}
          limits: {memory: 512Mi}
      - name: sidecar
        resources:
          requests: {memory: 64Mi}
`
	w := rightsizeRow{WorkloadKind: "Deployment", Workload: "api"}
	r := w
	r.ResourceChange = autoscale.ResourceChange{Container: "app", Resource: "memory", NewRequest: "128Mi", NewLimit: "256Mi"}
	rt := runtimeRow{WorkloadKind: "Deployment", Workload: "api",
		RuntimeChange: autoscale.RuntimeChange{Container: "app", Setting: "GOMEMLIMIT", Old: "460MiB", New: "230MiB"}}
	e := &unitEdit{rows: []rightsizeRow{r}, runtime: []runtimeRow{rt}}
	out, err := yqkit.EvalYQExpression(e.expression(), deployment)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"requests: {memory: 128Mi}", "limits: {memory: 256Mi}", "value: 230MiB", `value: "8080"`, "requests: {memory: 64Mi}"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

// A change whose request a guard held back is reported as withheld, with the
// guard, and its saving is not counted; the same workload's other resources, and
// the same workload in another variant, are changes as before.
func TestSeparateWithheld(t *testing.T) {
	row := func(space, resource string, saving float64) rightsizeRow {
		return rightsizeRow{Space: space, Unit: "loadgenerator", Namespace: "shop", Workload: "loadgenerator",
			ResourceChange: autoscale.ResourceChange{Container: "main", Resource: resource, OldRequest: "500m", NewRequest: "11m"},
			MonthlySaving:  saving}
	}
	rep := &rightsizeReport{
		Changes:       []rightsizeRow{row("shop-us", "cpu", 10), row("shop-us", "memory", 1), row("shop-eu", "cpu", 5)},
		MonthlySaving: 16,
	}
	result := write.Report{Outcomes: []write.Outcome{{
		Space: "shop-us", Unit: "loadgenerator",
		Withheld: []goclientnew.MutationConflict{{
			Reason:   "Guarded",
			Path:     "spec.template.spec.containers.?name=main.resources.requests.cpu",
			Resource: &goclientnew.ResourceInfo{ResourceName: "shop/loadgenerator"},
			Guards:   []goclientnew.WithheldGuard{{Key: "Owner", Value: "SRE"}},
		}},
	}}}
	rep.separateWithheld(result)
	if len(rep.Withheld) != 1 || rep.Withheld[0].Space != "shop-us" || rep.Withheld[0].Resource != "cpu" ||
		!slices.Equal(rep.Withheld[0].WithheldBy, []string{"Owner=SRE"}) {
		t.Fatalf("withheld: %+v", rep.Withheld)
	}
	if len(rep.Changes) != 2 || rep.MonthlySaving != 6 {
		t.Fatalf("changes %+v, saving %v", rep.Changes, rep.MonthlySaving)
	}
}

func TestPrintRightsizeReportSizingAndHistory(t *testing.T) {
	rep := &rightsizeReport{
		Sizing: rightsizeSizing{Use: autoscale.UseTarget, MemoryHeadroomPercent: 20, MinCPU: "10m", MinMemory: "64Mi"},
		Changes: []rightsizeRow{
			{Cluster: "prod", Namespace: "shop", WorkloadKind: "Deployment", Workload: "currency", Space: "shop-prod", Unit: "currency",
				ResourceChange: autoscale.ResourceChange{Container: "server", Resource: "memory", OldRequest: "256Mi", NewRequest: "587Mi",
					Recommended: "489Mi", OldLimit: "512Mi", NewLimit: "734Mi", Note: "limit raised to 734Mi, so the new request is at most 80% of it"}},
			{Cluster: "prod", Namespace: "shop", WorkloadKind: "Deployment", Workload: "checkout", Space: "shop-prod", Unit: "checkout",
				ResourceChange: autoscale.ResourceChange{Container: "server", Resource: "memory", OldRequest: "128Mi", NewRequest: "64Mi",
					Recommended: "16Mi"}},
		},
		LittleHistory: []historyRow{{Cluster: "prod", Namespace: "shop", Workload: "checkout", Container: "server", Resource: "memory", UpperToTarget: 4.1}},
	}
	var b strings.Builder
	printRightsizeReport(&b, rep)
	out := b.String()
	for _, want := range []string{
		"Requests are the VPA's target, plus 20% for memory, and at least 10m cpu and 64Mi memory (RECOMMENDED is the VPA's target).",
		"RECOMMENDED",
		"489Mi",
		"prod, namespace shop (memory upper bound 4.1x the target): checkout/server",
		"or size memory from the upper bound with --memory-use upperBound:",
		"2 request(s) to change",
		"; limits: 1 raised",
		"; 1 container(s) recommended from little history",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// Little history is said of the resource it is true of, and sizing memory from its
// upper bound is suggested only when that is memory.
func TestPrintLittleHistoryByResource(t *testing.T) {
	row := func(workload, resource string, spread float64) historyRow {
		return historyRow{Cluster: "prod", Namespace: "shop", Workload: workload, Container: "server", Resource: resource, UpperToTarget: spread}
	}
	print := func(rows ...historyRow) string {
		var b strings.Builder
		printRightsizeReport(&b, &rightsizeReport{Sizing: rightsizeSizing{Use: autoscale.UseTarget}, LittleHistory: rows,
			Changes: []rightsizeRow{{Cluster: "prod", Namespace: "shop", Workload: "web", Space: "shop-prod", Unit: "web",
				ResourceChange: autoscale.ResourceChange{Container: "server", Resource: "cpu", OldRequest: "100m", NewRequest: "11m"}}}})
		return b.String()
	}

	out := print(row("web", "cpu", 3.5))
	if !strings.Contains(out, "prod, namespace shop (cpu upper bound 3.5x the target): web/server") || strings.Contains(out, "--memory-use") {
		t.Errorf("cpu alone:\n%s", out)
	}
	out = print(row("web", "cpu", 3.5), row("web", "memory", 2.5), row("api", "cpu", 4))
	for _, want := range []string{
		"size memory from the upper bound with --memory-use upperBound",
		"(cpu upper bound 3.5-4.0x the target): web/server, api/server",
		"(memory upper bound 2.5x the target): web/server",
		"; 2 container(s) recommended from little history",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A Unit is written only when the preview mutates it: one whose every change a
// guard holds would otherwise get a Revision of nothing but conflicts.
func TestChangesNothing(t *testing.T) {
	held := goclientnew.MutationConflict{Path: "spec.template.spec.containers.?name=main.resources.requests.cpu"}
	for _, tc := range []struct {
		name string
		res  cubapi.Result
		want bool
	}{
		{"every request held", cubapi.Result{Outcomes: []cubapi.UnitOutcome{{Success: true, Conflicts: []goclientnew.MutationConflict{held}}}}, true},
		{"some written, some held", cubapi.Result{Outcomes: []cubapi.UnitOutcome{{Success: true, HasMutations: true, Conflicts: []goclientnew.MutationConflict{held}}}}, false},
		{"a failure is left for the write to report", cubapi.Result{Outcomes: []cubapi.UnitOutcome{{Success: false, Error: "denied"}}}, false},
	} {
		if got := changesNothing(&tc.res); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSizingDescribesMemoryUse(t *testing.T) {
	s := rightsizeSizing{Use: autoscale.UseTarget, MemoryUse: autoscale.UseUpperBound, MinCPU: "10m", MinMemory: "64Mi"}
	want := "Requests are the VPA's target for cpu and its upper bound for memory, and at least 10m cpu and 64Mi memory (RECOMMENDED is the VPA's target for cpu and its upper bound for memory)."
	if got := s.describe(); got != want {
		t.Errorf("describe() = %q, want %q", got, want)
	}
}
