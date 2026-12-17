// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"github.com/confighub/sdk/managerkit/guardrails"

	"github.com/confighub/cub-manage/internal/autoscale"
	"github.com/confighub/cub-manage/internal/celrule"
)

var (
	// otherAutoscalers are the HPAs and ScaledObjects on a VPA's cluster, which
	// autoscale-vpa-hpa-conflict reads.
	otherAutoscalers = guardrails.OtherData{Key: "autoscalers", ResourceTypes: celrule.AutoscalerTypes}
	// otherVPAs are the VerticalPodAutoscalers on a workload's cluster, which
	// autoscale-vpa-coverage reads.
	otherVPAs = guardrails.OtherData{Key: "vpas", ResourceTypes: autoscale.VPAResourceTypes}
)

// orEmpty is the list at the optional path x, or an empty list.
func orEmpty(x string) string {
	return "(" + x + ".orValue(null) == null ? [] : " + x + ".value())"
}

var (
	vpaMode = "r.?spec.?updatePolicy.?updateMode.orValue('Auto')"

	// vpaAllPolicies are the VPA's "*" container policies, which say what it sets for
	// every container.
	vpaAllPolicies = orEmpty("r.?spec.?resourcePolicy.?containerPolicies") + ".filter(p, p.?containerName.orValue('') == '*')"

	// vpaControlled are the resources the VPA sets: cpu and memory, unless its "*"
	// policy names others, or turns it off.
	vpaControlled = "(size(" + vpaAllPolicies + ") == 0 ? ['cpu', 'memory'] : (" + vpaAllPolicies + "[0].?mode.orValue('Auto') == 'Off' ? [] : " +
		vpaAllPolicies + "[0].?controlledResources.orValue(['cpu', 'memory'])))"

	// scalesVPATarget is whether the autoscaler a scales the VPA's target.
	scalesVPATarget = "(" + celrule.NamespaceOf("a") + " == " + celrule.NamespaceOf("r") +
		" && a.?spec.?scaleTargetRef.?name.orValue('') == r.?spec.?targetRef.?name.orValue('') && " +
		"(a.kind == 'ScaledObject' ? a.?spec.?scaleTargetRef.?kind.orValue('Deployment') : a.?spec.?scaleTargetRef.?kind.orValue('')) == r.?spec.?targetRef.?kind.orValue(''))"

	// scalesOn are the container resources the autoscaler a scales on: an HPA's Resource
	// and ContainerResource metrics and v1's targetCPUUtilizationPercentage, and a
	// ScaledObject's cpu and memory triggers.
	scalesOn = "(a.kind == 'ScaledObject' ? " +
		orEmpty("a.?spec.?triggers") + ".filter(t, t.?type.orValue('') in ['cpu', 'memory']).map(t, t.type) : " +
		orEmpty("a.?spec.?metrics") + ".filter(m, m.?type.orValue('') == 'Resource').map(m, m.?resource.?name.orValue('')) + " +
		orEmpty("a.?spec.?metrics") + ".filter(m, m.?type.orValue('') == 'ContainerResource').map(m, m.?containerResource.?name.orValue('')) + " +
		"(a.?spec.?targetCPUUtilizationPercentage.orValue(null) != null ? ['cpu'] : []))"

	conflicting = celrule.OnCluster(otherAutoscalers) + ".filter(a, " + scalesVPATarget + " && " + scalesOn + ".exists(m, m in " + vpaControlled + "))"

	// celVPAHPAConflict fails a VPA that changes pods' requests of a workload an HPA or
	// ScaledObject scales on the same resource: the VPA raises the requests, utilization
	// falls, and the autoscaler scales in, so the two chase each other.
	celVPAHPAConflict = celrule.When(vpaMode+" != 'Off' && size("+conflicting+") > 0",
		"["+celrule.Failure(celrule.Lit("spec.updatePolicy.updateMode"), "r.?spec.?updatePolicy.?updateMode",
			"'updateMode ' + "+vpaMode+" + ' changes the requests of ' + r.spec.targetRef.kind + ' ' + r.spec.targetRef.name + "+
				"', which ' + "+conflicting+"[0].kind + ' ' + "+conflicting+"[0].metadata.name + ' scales on, so the two chase each other'")+"]")

	// celVPACoverage fails a Deployment or StatefulSet that no VerticalPodAutoscaler on its
	// cluster targets. A Unit with no Target is on no known cluster, so it passes.
	celVPACoverage = celrule.When(celrule.OnACluster+" && !"+celrule.OnCluster(otherVPAs)+".exists(v, "+
		celrule.NamespaceOf("v")+" == "+celrule.NamespaceOf("r")+" && v.?spec.?targetRef.?name.orValue('') == r.metadata.name && "+
		"v.?spec.?targetRef.?kind.orValue('') == r.kind)",
		"["+celrule.Failure(celrule.Lit("metadata.name"), celrule.Some("r.metadata.name"),
			"'no VerticalPodAutoscaler on the cluster recommends requests for ' + r.kind + ' ' + r.metadata.name + "+celrule.ReadNote(otherVPAs, "VerticalPodAutoscalers"))+"]")
)

var vpaHPAConflict = guardrails.Check{Control: "CH-1204", Name: "autoscale-vpa-hpa-conflict", Rule: "autoscale-vpa-hpa-conflict",
	DisplayName: "VPAs and HPAs do not chase each other",
	Description: "Warns on a VerticalPodAutoscaler whose update mode is not Off and whose target an HPA or ScaledObject on its cluster scales on cpu or memory, a resource the VPA sets: the VPA raises requests, utilization falls, and the autoscaler scales in. Fix: `cub manage autoscale set-vpa --mode Off`, and size the requests with `cub manage autoscale rightsize`; or scale on another metric.",
	Engine:      guardrails.EngineCEL, Priority: guardrails.PriorityMedium,
	ResourceTypes: autoscale.VPAResourceTypes, Failures: celVPAHPAConflict, Event: guardrails.EventRelease, OtherData: []guardrails.OtherData{otherAutoscalers},
	Fix: "cub manage autoscale set-vpa --mode Off"}

var vpaCoverage = guardrails.Check{Control: "CH-1205", Name: "autoscale-vpa-coverage", Rule: "autoscale-vpa-coverage",
	DisplayName: "Workloads have a VerticalPodAutoscaler",
	Description: "Optional. Warns on a Deployment or StatefulSet that no VerticalPodAutoscaler on its cluster targets, so nothing recommends its requests, and they stay what they were first set to. Not checked for a Unit with no Target. Fix: `cub manage autoscale ensure-vpa`, which recommends only, then `cub manage autoscale rightsize`.",
	Engine:      guardrails.EngineCEL, Priority: guardrails.PriorityLow, Optional: true,
	ResourceTypes: []string{"apps/v1/Deployment", "apps/v1/StatefulSet"}, Failures: celVPACoverage, Event: guardrails.EventRelease, OtherData: []guardrails.OtherData{otherVPAs},
	Fix: "cub manage autoscale ensure-vpa <space>/<unit>"}
