// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"testing"

	"github.com/confighub/sdk/configkit/yqkit"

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
