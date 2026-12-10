// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/confighub/sdk/configkit/yqkit"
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
