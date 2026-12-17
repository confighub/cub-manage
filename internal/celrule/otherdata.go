// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package celrule

import (
	"slices"
	"strings"

	"github.com/confighub/sdk/configkit/k8skit"
	"github.com/confighub/sdk/managerkit/guardrails"
)

// A check that reads other resources -- the NetworkPolicies selecting a workload, the
// PodDisruptionBudgets guarding it -- declares them as the check's OtherData. The rule's
// Trigger then selects, for each Space, the resources of those types released to the same
// Target, and vet-cel passes them as other.<key>, along with the Unit's own as resources. A check
// reads the two together with OnCluster.

// Other is the list of resources passed under key, empty when none were. A check reads
// OnCluster instead, which adds the Unit's own.
func Other(key string) string {
	return "other.?" + key + ".orValue([])"
}

// OnCluster is the list of resources on the Unit's cluster of the types a check reads as data:
// the Unit's own resources, and those its selection passed from other Units. A Unit's own
// resources are on its cluster too, and the selection does not pass them until it holds the
// Unit, which it does from the next refresh of the Space's Triggers after the Unit is added, so a
// binding and the Role it names in one Unit find each other in a new variant. The Unit's own, when
// the selection holds it, are left out of what the selection passed, by where each came from, so
// that a check counting resources counts each once.
func OnCluster(data guardrails.OtherData) string {
	other, origins := Other(data.Key), "otherOrigins.?"+data.Key+".orValue([])"
	fromOtherUnits := "lists.range(size(" + other + ")).filter(i, size(" + origins + ") != size(" + other + ") || " +
		"string(" + origins + "[i].?UnitID.orValue('')) != string(functionContext.?UnitID.orValue('-'))).map(i, " + other + "[i])"
	return "(" + ownOfType(data) + " + " + fromOtherUnits + ")"
}

// ownOfType is the list of the Unit's own resources of the types data reads. data's WhereResource
// narrows the resources a selection passes, and cannot be applied to the Unit's own here, so with
// one the list is empty and only the selection's are read.
func ownOfType(data guardrails.OtherData) string {
	if data.WhereResource != "" {
		return "[]"
	}
	types := make([]string, 0, len(data.ResourceTypes))
	for _, t := range data.ResourceTypes {
		types = append(types, Lit(t))
	}
	return "resources.filter(x, x.?apiVersion.orValue('') + '/' + x.?kind.orValue('') in [" + strings.Join(types, ", ") + "])"
}

// ReadNote is a CEL string to append to the detail of a failure for something a check did not
// find among the resources of data OnCluster, which plural names, such as 'ServiceAccounts'. It
// says when the check found none of them, or none in the Units of the checked Unit's Space, and
// is empty otherwise. A Space's Triggers read the Units on its cluster as of their last refresh,
// so a resource in another Unit added since -- as every Unit of a new variant is, cloned in after
// its Space is created -- is not read, and the check reports it missing until the Triggers are
// refreshed. The note tells that apart from a resource that is missing.
func ReadNote(data guardrails.OtherData, plural string) string {
	fromThisSpace := "(size(" + ownOfType(data) + ") > 0 || otherOrigins.?" + data.Key +
		".orValue([]).exists(o, string(o.?SpaceID.orValue('')) == string(functionContext.?SpaceID.orValue('-'))))"
	refresh := ", and reads the other Units on the cluster as of the last refresh of the Triggers of the Space: refresh them if Units were added since"
	return "(size(" + OnCluster(data) + ") == 0 ? " + Lit("; the check found no "+plural+" on the cluster"+refresh) +
		" : !" + fromThisSpace + " ? " + Lit("; the check found no "+plural+" in the Units of this Space"+refresh) + " : '')"
}

// OnACluster says the Unit is released to a Target, and so is on a cluster whose other
// resources a selection picked. A Unit with no Target is passed only its own Unit's
// resources, so a check of what the cluster holds cannot tell what is missing there; it
// passes, until a Space without a Target can select its own Units in place of the cluster's.
const OnACluster = "functionContext.?TargetID.orValue('') != ''"

// NamespaceOf is the namespace of the resource x, a CEL expression: its own, or default for
// one that names none, as the API server places it.
func NamespaceOf(x string) string {
	return "(" + x + ".?metadata.?namespace.orValue('') != '' ? " + x + ".metadata.namespace : 'default')"
}

// WorkloadTypes are the resource types that run pods, whose labels podLabels reads: those
// with a pod template in the Kubernetes resource-type specs, and a bare Pod.
func WorkloadTypes() []string {
	types := []string{}
	for _, t := range k8skit.PodLabelsResourceTypes() {
		types = append(types, string(t))
	}
	return types
}

// PodLabelsPath is a CEL expression for the path of the labels of r's pods, wherever its kind
// keeps them, such as a CronJob's spec.jobTemplate.spec.template.metadata.labels.
func PodLabelsPath() string {
	entries := []string{}
	for _, t := range k8skit.PodLabelsResourceTypes() {
		path, ok := k8skit.PodLabelsPath(t)
		if !ok {
			continue
		}
		entries = append(entries, Lit(string(t))+": "+Lit(strings.Join(path, ".")))
	}
	slices.Sort(entries)
	return "{" + strings.Join(entries, ", ") + "}[" + resourceType + "]"
}

// PodSpecOf is the pod spec of the workload x, a CEL expression, wherever its kind keeps it, such
// as a CronJob's spec.jobTemplate.spec.template.spec: an empty map when it has none.
func PodSpecOf(x string) string {
	byPath := map[string][]string{}
	for _, t := range k8skit.PodLabelsResourceTypes() {
		paths := k8skit.PodSpecPaths(t)
		if len(paths) == 0 {
			continue
		}
		byPath[paths[0]] = append(byPath[paths[0]], Lit(string(t)))
	}
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	expr := "{}"
	for _, path := range slices.Backward(paths) {
		types := byPath[path]
		slices.Sort(types)
		expr = "(" + x + ".apiVersion + '/' + " + x + ".kind in [" + strings.Join(types, ", ") + "] ? " +
			x + ".?" + strings.ReplaceAll(path, ".", ".?") + ".orValue({}) : " + expr + ")"
	}
	return expr
}

// AutoscalerTypes are the autoscalers that scale a workload: HorizontalPodAutoscalers and KEDA
// ScaledObjects.
var AutoscalerTypes = []string{
	"autoscaling/v1/HorizontalPodAutoscaler", "autoscaling/v2/HorizontalPodAutoscaler", "keda.sh/v1alpha1/ScaledObject",
}

// Scales is whether the autoscaler a scales the workload w: its scaleTargetRef names w's kind
// and name in its namespace. A ScaledObject's target kind defaults to Deployment.
func Scales(a, w string) string {
	kind := "(" + a + ".kind == 'ScaledObject' ? " + a + ".?spec.?scaleTargetRef.?kind.orValue('Deployment') : " +
		a + ".?spec.?scaleTargetRef.?kind.orValue(''))"
	return "(" + NamespaceOf(a) + " == " + NamespaceOf(w) + " && " + a + ".?spec.?scaleTargetRef.?name.orValue('') == " +
		w + ".metadata.name && " + kind + " == " + w + ".kind)"
}

// MinReplicas is the fewest replicas the autoscaler a scales to: an HPA's minReplicas, 1 when
// unset, or a ScaledObject's minReplicaCount, 0 when unset.
func MinReplicas(a string) string {
	return "(" + a + ".kind == 'ScaledObject' ? int(" + a + ".?spec.?minReplicaCount.orValue(0)) : int(" +
		a + ".?spec.?minReplicas.orValue(1)))"
}

// PodSpecPath is a CEL expression for the path of r's pod spec, wherever its kind keeps it, such
// as spec.jobTemplate.spec.template.spec for a CronJob.
func PodSpecPath() string {
	entries := []string{}
	for _, t := range k8skit.PodLabelsResourceTypes() {
		if paths := k8skit.PodSpecPaths(t); len(paths) > 0 {
			entries = append(entries, Lit(string(t))+": "+Lit(paths[0]))
		}
	}
	slices.Sort(entries)
	return "{" + strings.Join(entries, ", ") + "}[" + resourceType + "]"
}

// ServiceAccountOf is the ServiceAccount the pods of the workload x run as: its pod spec's
// serviceAccountName, the deprecated serviceAccount, or default.
func ServiceAccountOf(x string) string {
	spec := PodSpecOf(x)
	return "(" + spec + ".?serviceAccountName.orValue('') != '' ? " + spec + ".serviceAccountName : " +
		spec + ".?serviceAccount.orValue('') != '' ? " + spec + ".serviceAccount : 'default')"
}
