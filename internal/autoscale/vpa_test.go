// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"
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

func TestScalingOnRequests(t *testing.T) {
	var hpa, scaledObject map[string]any
	if err := yaml.Unmarshal([]byte(`
metrics:
- {type: Resource, resource: {name: cpu, target: {type: Utilization, averageUtilization: 70}}}
- {type: Resource, resource: {name: memory, target: {type: AverageValue, averageValue: 500Mi}}}
- {type: ContainerResource, containerResource: {name: memory, container: sidecar, target: {type: Utilization, averageUtilization: 80}}}
- {type: Pods, pods: {metric: {name: rps}}}
`), &hpa); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(`
triggers:
- {type: cpu, metadata: {value: "60"}}
- {type: memory, metricType: AverageValue, metadata: {value: "512"}}
`), &scaledObject); err != nil {
		t.Fatal(err)
	}
	gotHPA := hpaUtilization(hpa)
	wantHPA := []UtilizationMetric{{Resource: "cpu", Percent: 70}, {Resource: "memory", Container: "sidecar", Percent: 80}}
	if !reflect.DeepEqual(gotHPA, wantHPA) {
		t.Errorf("hpaUtilization: got %+v, want %+v", gotHPA, wantHPA)
	}
	if got := hpaUtilization(map[string]any{"targetCPUUtilizationPercentage": float64(50)}); !reflect.DeepEqual(got, []UtilizationMetric{{Resource: "cpu", Percent: 50}}) {
		t.Errorf("v1: got %+v", got)
	}
	gotSO := scaledObjectUtilization(scaledObject)
	if !reflect.DeepEqual(gotSO, []UtilizationMetric{{Resource: "cpu", Percent: 60}}) {
		t.Errorf("scaledObjectUtilization: got %+v", gotSO)
	}

	web := &WorkloadEntity{Kind: "Deployment", Name: "web", Namespace: "shop"}
	autoscalers := []*Autoscaler{
		{Kind: KindHPA, Name: "web", Namespace: "shop", TargetKind: "Deployment", TargetName: "web", Utilization: wantHPA},
		{Kind: KindHPA, Name: "api", Namespace: "shop", TargetKind: "Deployment", TargetName: "api", Utilization: wantHPA},
	}
	app := ScalingOnRequests(web, "app", autoscalers)
	if len(app) != 1 || app["cpu"].Autoscaler.Name != "web" {
		t.Errorf("app: got %+v", app)
	}
	if sidecar := ScalingOnRequests(web, "sidecar", autoscalers); len(sidecar) != 2 || sidecar["memory"].Container != "sidecar" {
		t.Errorf("sidecar: got %+v", sidecar)
	}
	// A ScaledObject targets a Deployment unless it names another kind.
	so := []*Autoscaler{{Kind: KindScaledObject, Name: "web", Namespace: "shop", TargetName: "web", Utilization: gotSO}}
	if got := ScalingOnRequests(web, "app", so); len(got) != 1 {
		t.Errorf("ScaledObject: got %+v", got)
	}

	note := app["cpu"].NoteFor(ResourceChange{Container: "app", Resource: "cpu", OldRequest: "500m", NewRequest: "50m"})
	want := "HorizontalPodAutoscaler web scales it on cpu utilization at 70% of the pod's requests, so it now scales out at 35m of cpu a pod from this container, where it did at 350m"
	if note != want {
		t.Errorf("note:\n got %s\nwant %s", note, want)
	}
}
