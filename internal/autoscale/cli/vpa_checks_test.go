// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"testing"

	"github.com/confighub/cub-manage/internal/celrule/celruletest"
)

const (
	vpaYAML = "apiVersion: autoscaling.k8s.io/v1\nkind: VerticalPodAutoscaler\nmetadata:\n  name: web-vpa\n  namespace: shop\nspec:\n" +
		"  targetRef: {apiVersion: apps/v1, kind: Deployment, name: web}\n"
	cpuHPAYAML = "apiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: web\n  namespace: shop\nspec:\n" +
		"  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}\n  maxReplicas: 10\n  metrics:\n" +
		"    - type: Resource\n      resource: {name: cpu, target: {type: Utilization, averageUtilization: 70}}\n"
	webYAML = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: shop\nspec:\n  template:\n    spec:\n      containers:\n        - name: app\n"
)

func TestAutoscaleVPAHPAConflict(t *testing.T) {
	check := celruletest.Check(t, Pack, "autoscale-vpa-hpa-conflict")
	hpas := celruletest.Other{"autoscalers": {cpuHPAYAML}}
	withMode := func(mode string) string { return vpaYAML + "  updatePolicy: {updateMode: " + mode + "}\n" }

	// A VPA with no update mode runs in Auto, and sets the cpu the HPA scales on.
	result := celruletest.EvalCheckOther(t, nil, nil, hpas, check, vpaYAML)
	celruletest.Expect(t, result, "spec.updatePolicy.updateMode")
	celruletest.ExpectResource(t, result, "shop/web-vpa", "autoscaling.k8s.io/v1/VerticalPodAutoscaler")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil, hpas, check, withMode("Recreate")), "spec.updatePolicy.updateMode")
	// Off only recommends.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil, hpas, check, withMode("'Off'")))
	// No autoscaler, or one scaling another workload or on another resource.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil, nil, check, vpaYAML))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil,
		celruletest.Other{"autoscalers": {strings.Replace(cpuHPAYAML, "name: web}", "name: api}", 1)}}, check, vpaYAML))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil,
		celruletest.Other{"autoscalers": {strings.Replace(cpuHPAYAML, "name: cpu", "name: ephemeral-storage", 1)}}, check, vpaYAML))
	// A VPA that sets only memory beside an HPA on cpu.
	memoryOnly := vpaYAML + "  resourcePolicy:\n    containerPolicies:\n      - {containerName: '*', controlledResources: [memory]}\n"
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil, hpas, check, memoryOnly))
	// v1's targetCPUUtilizationPercentage, and a ScaledObject's memory trigger, which targets a
	// Deployment unless it says otherwise.
	v1 := "apiVersion: autoscaling/v1\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: web\n  namespace: shop\nspec:\n" +
		"  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}\n  maxReplicas: 10\n  targetCPUUtilizationPercentage: 70\n"
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil, celruletest.Other{"autoscalers": {v1}}, check, vpaYAML), "spec.updatePolicy.updateMode")
	scaledObject := "apiVersion: keda.sh/v1alpha1\nkind: ScaledObject\nmetadata:\n  name: web\n  namespace: shop\nspec:\n" +
		"  scaleTargetRef: {name: web}\n  triggers:\n    - type: memory\n      metadata: {value: '80'}\n"
	celruletest.Expect(t, celruletest.EvalCheckOther(t, nil, nil, celruletest.Other{"autoscalers": {scaledObject}}, check, memoryOnly), "spec.updatePolicy.updateMode")
}

func TestAutoscaleVPACoverage(t *testing.T) {
	check := celruletest.Check(t, Pack, "autoscale-vpa-coverage")
	if !check.Optional {
		t.Error("autoscale-vpa-coverage is installed only when asked for")
	}
	onCluster := map[string]any{"TargetID": "4d6b2a1e-0000-4000-8000-000000000001"}
	result := celruletest.EvalCheckOther(t, onCluster, nil, nil, check, webYAML)
	celruletest.Expect(t, result, "metadata.name")
	celruletest.ExpectResource(t, result, "shop/web", "apps/v1/Deployment")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"vpas": {vpaYAML}}, check, webYAML))
	// A VPA for another workload, or in another namespace, does not cover it.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil,
		celruletest.Other{"vpas": {strings.Replace(vpaYAML, "name: web}", "name: api}", 1)}}, check, webYAML), "metadata.name")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil,
		celruletest.Other{"vpas": {strings.Replace(vpaYAML, "namespace: shop", "namespace: other", 1)}}, check, webYAML), "metadata.name")
	// Not checked on no known cluster.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, map[string]any{}, nil, nil, check, webYAML))
}

func TestAutoscaleRuntimeMemory(t *testing.T) {
	check := celruletest.Check(t, Pack, "autoscale-runtime-memory")
	if !check.Optional {
		t.Error("autoscale-runtime-memory is installed only when asked for")
	}
	with := func(container string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: ads\n  namespace: shop\nspec:\n  template:\n    spec:\n      containers:\n" + container
	}
	const path = "spec.template.spec.containers.?name=server.resources.limits.memory"
	jvm := func(limit, opts string) string {
		return with("        - name: server\n          env:\n            - {name: JAVA_TOOL_OPTIONS, value: '" + opts + "'}\n" +
			"          resources: {limits: {memory: " + limit + "}}\n")
	}
	// A 384m heap needs a 512Mi limit.
	result := celruletest.EvalCheck(t, check, jvm("500Mi", "-Xms64m -Xmx384m"))
	celruletest.Expect(t, result, path)
	celruletest.ExpectResource(t, result, "shop/ads", "apps/v1/Deployment")
	celruletest.Expect(t, celruletest.EvalCheck(t, check, jvm("512Mi", "-Xms64m -Xmx384m")))
	celruletest.Expect(t, celruletest.EvalCheck(t, check, jvm("1G", "-Xmx1g")), path)
	celruletest.Expect(t, celruletest.EvalCheck(t, check, jvm("1.5Gi", "-XX:MaxHeapSize=1G")))
	// The command line comes after JAVA_TOOL_OPTIONS, and its heap is the one the JVM gets.
	celruletest.Expect(t, celruletest.EvalCheck(t, check, with("        - name: server\n          env:\n            - {name: JAVA_TOOL_OPTIONS, value: '-Xmx2g'}\n"+
		"          args: ['-Xmx256m', '-jar', 'ads.jar']\n          resources: {limits: {memory: 512Mi}}\n")))
	// No heap, so the JVM sizes it from the limit; no limit, or one in a form not parsed.
	celruletest.Expect(t, celruletest.EvalCheck(t, check, jvm("256Mi", "-XX:MaxRAMPercentage=75")))
	celruletest.Expect(t, celruletest.EvalCheck(t, check, with("        - name: server\n          env:\n            - {name: JAVA_TOOL_OPTIONS, value: '-Xmx2g'}\n")))
	celruletest.Expect(t, celruletest.EvalCheck(t, check, jvm("'1e9'", "-Xmx2g")))
	// A limit written as a number of bytes.
	celruletest.Expect(t, celruletest.EvalCheck(t, check, jvm("1e9", "-Xmx2g")), path)

	goApp := func(limit, memLimit string) string {
		return with("        - name: server\n          env:\n            - {name: GOMEMLIMIT, value: '" + memLimit + "'}\n" +
			"          resources: {limits: {memory: " + limit + "}}\n")
	}
	celruletest.Expect(t, celruletest.EvalCheck(t, check, goApp("256Mi", "300MiB")), path)
	celruletest.Expect(t, celruletest.EvalCheck(t, check, goApp("256Mi", "230MiB")))
	celruletest.Expect(t, celruletest.EvalCheck(t, check, goApp("256Mi", "off")))
	celruletest.Expect(t, celruletest.EvalCheck(t, check, goApp("268435456", "268435457")), path)
}
