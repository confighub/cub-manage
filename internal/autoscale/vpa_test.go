// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"reflect"
	"testing"
)

func vpaJSON(name, target, mode string) string {
	policy := ""
	if mode != "" {
		policy = `, "updatePolicy": {"updateMode": "` + mode + `"}`
	}
	return `{
  "apiVersion": "autoscaling.k8s.io/v1", "kind": "VerticalPodAutoscaler",
  "metadata": {"name": "` + name + `", "namespace": "prod"},
  "spec": {"targetRef": {"apiVersion": "apps/v1", "kind": "Deployment", "name": "` + target + `"}` + policy + `}
}`
}

const sizedDeploymentJSON = `{
  "apiVersion": "apps/v1", "kind": "Deployment",
  "metadata": {"name": "web", "namespace": "prod"},
  "spec": {"template": {"metadata": {"labels": {"app": "web"}}, "spec": {"containers": [
    {"name": "app", "resources": {"requests": {"cpu": "500m", "memory": "1Gi"}, "limits": {"memory": "2Gi"}}},
    {"name": "proxy", "resources": {"requests": {"cpu": 1}}}
  ]}}}
}`

func TestBuildFleetParsesVPAsAndContainers(t *testing.T) {
	clusters := BuildFleet([]FleetResource{
		res("c1", doc(t, sizedDeploymentJSON)),
		res("c1", doc(t, vpaJSON("web-vpa", "web", "Off"))),
		res("c1", doc(t, `{"apiVersion": "autoscaling.k8s.io/v1", "kind": "VerticalPodAutoscaler",
  "metadata": {"name": "db-vpa", "namespace": "prod"},
  "spec": {"targetRef": {"kind": "StatefulSet", "name": "db"},
    "resourcePolicy": {"containerPolicies": [{"containerName": "*", "controlledResources": ["memory"]}]}}}`)),
	})
	c := clusters["c1"]
	if len(c.VPAs) != 2 {
		t.Fatalf("VPAs: %d", len(c.VPAs))
	}
	web, db := c.VPAs[0], c.VPAs[1]
	if web.UpdateMode != "Off" || web.Active() || web.TargetName != "web" || !reflect.DeepEqual(web.ControlledResources, []string{"cpu", "memory"}) {
		t.Errorf("web-vpa: %+v", web)
	}
	if db.UpdateMode != "Auto" || !db.Active() || !reflect.DeepEqual(db.ControlledResources, []string{"memory"}) {
		t.Errorf("db-vpa: unset mode is Auto and the * policy narrows the resources: %+v", db)
	}
	want := []Container{
		{Name: "app", Requests: map[string]string{"cpu": "500m", "memory": "1Gi"}, Limits: map[string]string{"memory": "2Gi"}},
		{Name: "proxy", Requests: map[string]string{"cpu": "1"}},
	}
	if got := c.Workloads[0].Containers; !reflect.DeepEqual(got, want) {
		t.Errorf("containers:\n got %+v\nwant %+v", got, want)
	}
}

func TestFindingsVPAHPAConflict(t *testing.T) {
	hpaOn := func(metric string) string {
		return `{"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscaler",
  "metadata": {"name": "web", "namespace": "prod"},
  "spec": {"scaleTargetRef": {"kind": "Deployment", "name": "web"}, "minReplicas": 2, "maxReplicas": 10,
    "metrics": [{"type": "Resource", "resource": {"name": "` + metric + `", "target": {"type": "Utilization", "averageUtilization": 70}}}]}}`
	}
	for _, tc := range []struct {
		name, mode, metric string
		want               bool
	}{
		{"auto VPA and a cpu HPA", "", "cpu", true},
		{"recreate VPA and a memory HPA", "Recreate", "memory", true},
		{"VPA that only recommends", "Off", "cpu", false},
		{"HPA on another resource", "Auto", "ephemeral-storage", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clusters := BuildFleet([]FleetResource{
				res("c1", doc(t, deploymentJSON("web", 2, "web"))),
				res("c1", doc(t, vpaJSON("web-vpa", "web", tc.mode))),
				res("c1", doc(t, hpaOn(tc.metric))),
			})
			if got := hasFinding(Findings(clusters), "vpa-hpa-conflict", "web-vpa"); got != tc.want {
				t.Errorf("vpa-hpa-conflict = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFindingsVPANoTarget(t *testing.T) {
	clusters := BuildFleet([]FleetResource{
		res("c1", doc(t, deploymentJSON("web", 2, "web"))),
		res("c1", doc(t, vpaJSON("api-vpa", "api", "Off"))),
		res("c1", doc(t, vpaJSON("web-vpa", "web", "Off"))),
	})
	var names []string
	for _, f := range Findings(clusters) {
		if f.Analyzer == "vpa-no-target" {
			names = append(names, f.Name)
		}
	}
	if !reflect.DeepEqual(names, []string{"api-vpa"}) {
		t.Errorf("vpa-no-target on %v, want [api-vpa]", names)
	}
}
