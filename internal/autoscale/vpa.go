// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	api "github.com/confighub/sdk/core/function/api"
)

// KindVPA is the VerticalPodAutoscaler kind. A VPA sets its target's container
// requests rather than its replica count, so it is kept apart from the
// Autoscalers.
const KindVPA = "VerticalPodAutoscaler"

// VPAResourceTypes are the VerticalPodAutoscaler versions.
var VPAResourceTypes = []string{"autoscaling.k8s.io/v1/VerticalPodAutoscaler"}

// VPA update modes. A VPA with no updatePolicy.updateMode runs in Auto.
const (
	VPAModeOff  = "Off"
	VPAModeAuto = "Auto"
)

// VPAEntity is a parsed VerticalPodAutoscaler.
type VPAEntity struct {
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	TargetKind string `json:"targetKind,omitempty"`
	TargetName string `json:"targetName"`
	// UpdateMode is spec.updatePolicy.updateMode, Auto when unset.
	UpdateMode string `json:"updateMode"`
	// ControlledResources are the resources it sets for every container, cpu and
	// memory unless the "*" container policy names others.
	ControlledResources []string       `json:"controlledResources"`
	Origin              ResourceOrigin `json:"origin"`
}

// Active reports whether the VPA changes pods' requests, which only Off does not.
func (v *VPAEntity) Active() bool { return v.UpdateMode != VPAModeOff }

// Container is a container of a workload's pod template with its resources, as
// quantities written in the configuration.
type Container struct {
	Name     string            `json:"name"`
	Requests map[string]string `json:"requests,omitempty"`
	Limits   map[string]string `json:"limits,omitempty"`
	// Runtime is what the container's process is told of its own memory and CPU,
	// when anything is.
	Runtime *Runtime `json:"runtime,omitempty"`
}

func parseVPA(name, namespace string, spec map[string]any, origin ResourceOrigin) *VPAEntity {
	ref, _ := asRecord(spec["targetRef"])
	tName, _ := asString(ref["name"])
	tKind, _ := asString(ref["kind"])
	mode := VPAModeAuto
	if policy, ok := asRecord(spec["updatePolicy"]); ok {
		if m, ok := asString(policy["updateMode"]); ok && m != "" {
			mode = m
		}
	}
	controlled := []string{"cpu", "memory"}
	if rp, ok := asRecord(spec["resourcePolicy"]); ok {
		for _, p := range asArray(rp["containerPolicies"]) {
			pr, ok := asRecord(p)
			if !ok {
				continue
			}
			if c, _ := asString(pr["containerName"]); c != "*" {
				continue
			}
			if m, _ := asString(pr["mode"]); m == VPAModeOff {
				controlled = nil
			} else if cr := asStringArray(pr["controlledResources"]); cr != nil {
				controlled = cr
			}
		}
	}
	return &VPAEntity{
		Name: name, Namespace: namespace, TargetKind: tKind, TargetName: tName,
		UpdateMode: mode, ControlledResources: controlled, Origin: origin,
	}
}

// parseContainers reads a pod template's containers and their resources.
func parseContainers(template map[string]any) []Container {
	podSpec, _ := asRecord(template["spec"])
	var out []Container
	for _, c := range asArray(podSpec["containers"]) {
		cr, ok := asRecord(c)
		if !ok {
			continue
		}
		name, _ := asString(cr["name"])
		resources, _ := asRecord(cr["resources"])
		out = append(out, Container{
			Name:     name,
			Requests: quantityMap(resources["requests"]),
			Limits:   quantityMap(resources["limits"]),
			Runtime:  parseRuntime(cr),
		})
	}
	return out
}

// quantityMap reads a requests or limits map, whose quantities may be written as
// numbers.
func quantityMap(v any) map[string]string {
	rec, ok := asRecord(v)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(rec))
	for k, val := range rec {
		if s := asScalarString(val); s != "" {
			out[k] = s
		} else if f, ok := val.(float64); ok {
			out[k] = fmt.Sprintf("%g", f)
		}
	}
	return out
}

// hpaResourceMetrics are the resources an HPA's utilization or value metrics are
// computed from: its Resource and ContainerResource metrics, and v1's
// targetCPUUtilizationPercentage.
func hpaResourceMetrics(spec map[string]any) []string {
	var out []string
	if _, ok := spec["targetCPUUtilizationPercentage"]; ok {
		out = append(out, "cpu")
	}
	for _, m := range asArray(spec["metrics"]) {
		mr, ok := asRecord(m)
		if !ok {
			continue
		}
		t, _ := asString(mr["type"])
		var src map[string]any
		switch t {
		case "Resource":
			src, _ = asRecord(mr["resource"])
		case "ContainerResource":
			src, _ = asRecord(mr["containerResource"])
		default:
			continue
		}
		if n, ok := asString(src["name"]); ok {
			out = append(out, n)
		}
	}
	return out
}

// scaledObjectResourceMetrics are the resources a ScaledObject's cpu and memory
// triggers scale on.
func scaledObjectResourceMetrics(spec map[string]any) []string {
	var out []string
	for _, tr := range asArray(spec["triggers"]) {
		r, ok := asRecord(tr)
		if !ok {
			continue
		}
		if t, _ := asString(r["type"]); t == "cpu" || t == "memory" {
			out = append(out, t)
		}
	}
	return out
}

// VPAForWorkload returns the VPAs targeting a workload, by targetRef in the same
// namespace.
func VPAForWorkload(w *WorkloadEntity, vpas []*VPAEntity) []*VPAEntity {
	var out []*VPAEntity
	for _, v := range vpas {
		if v.Namespace == w.Namespace && v.TargetName == w.Name && (v.TargetKind == "" || v.TargetKind == w.Kind) {
			out = append(out, v)
		}
	}
	return out
}

// vpaFindings computes the VPA findings of a cluster:
//   - vpa-hpa-conflict (medium): a VPA that changes requests of a workload an
//     HPA or ScaledObject scales on the same resource. The VPA raises requests,
//     which lowers utilization, which scales the workload in, and the two chase
//     each other.
//   - vpa-no-target (medium): a VPA whose target is not on its cluster.
func vpaFindings(c *ClusterAutoscale) []Finding {
	var out []Finding
	for _, v := range c.VPAs {
		var target *WorkloadEntity
		for _, w := range c.Workloads {
			if len(VPAForWorkload(w, []*VPAEntity{v})) > 0 {
				target = w
				break
			}
		}
		if target == nil {
			out = append(out, Finding{
				Severity: api.ScoreMedium, Analyzer: "vpa-no-target",
				Cluster: v.Origin.Cluster, Namespace: v.Namespace, Kind: KindVPA, Name: v.Name,
				Space: v.Origin.Space, UnitSlug: v.Origin.UnitSlug,
				Message: fmt.Sprintf("no %s %s in namespace %s on the cluster to size", targetKindOr(v.TargetKind), v.TargetName, v.Namespace),
			})
			continue
		}
		if !v.Active() {
			continue
		}
		a := autoscalerForWorkload(target, c.Autoscalers)
		if a == nil {
			continue
		}
		if shared := intersect(v.ControlledResources, a.ResourceMetrics); len(shared) > 0 {
			out = append(out, Finding{
				Severity: api.ScoreMedium, Analyzer: "vpa-hpa-conflict",
				Cluster: v.Origin.Cluster, Namespace: v.Namespace, Kind: KindVPA, Name: v.Name,
				Space: v.Origin.Space, UnitSlug: v.Origin.UnitSlug,
				Message: fmt.Sprintf("updateMode %s sets %s requests of %s %s, which %s %s scales on: set updateMode Off, or scale on another metric",
					v.UpdateMode, strings.Join(shared, " and "), target.Kind, target.Name, a.Kind, a.Name),
			})
		}
	}
	return out
}

func targetKindOr(kind string) string {
	if kind == "" {
		return "workload"
	}
	return kind
}

func intersect(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []string
	for _, x := range a {
		if in[x] {
			out = append(out, x)
			delete(in, x)
		}
	}
	sort.Strings(out)
	return out
}

// UtilizationMetric is an autoscaler's metric on a resource's utilization: its
// usage as a percent of the request, of one container or, with no Container, of
// all the pod's containers together.
type UtilizationMetric struct {
	Resource  string `json:"resource"`
	Container string `json:"container,omitempty"`
	// Percent is the target utilization, when it is given as a number.
	Percent int `json:"percent,omitempty"`
}

// hpaUtilization are an HPA's utilization metrics: Resource and ContainerResource
// metrics whose target is a Utilization, and v1's targetCPUUtilizationPercentage.
func hpaUtilization(spec map[string]any) []UtilizationMetric {
	var out []UtilizationMetric
	if p, ok := spec["targetCPUUtilizationPercentage"]; ok {
		out = append(out, UtilizationMetric{Resource: "cpu", Percent: percent(p)})
	}
	for _, m := range asArray(spec["metrics"]) {
		mr, ok := asRecord(m)
		if !ok {
			continue
		}
		t, _ := asString(mr["type"])
		var src map[string]any
		switch t {
		case "Resource":
			src, _ = asRecord(mr["resource"])
		case "ContainerResource":
			src, _ = asRecord(mr["containerResource"])
		default:
			continue
		}
		target, _ := asRecord(src["target"])
		if tt, _ := asString(target["type"]); tt != "Utilization" {
			continue
		}
		name, _ := asString(src["name"])
		container, _ := asString(src["container"])
		out = append(out, UtilizationMetric{Resource: name, Container: container, Percent: percent(target["averageUtilization"])})
	}
	return out
}

// scaledObjectUtilization are a ScaledObject's cpu and memory triggers on
// utilization, KEDA's default metricType.
func scaledObjectUtilization(spec map[string]any) []UtilizationMetric {
	var out []UtilizationMetric
	for _, tr := range asArray(spec["triggers"]) {
		r, ok := asRecord(tr)
		if !ok {
			continue
		}
		t, _ := asString(r["type"])
		if t != "cpu" && t != "memory" {
			continue
		}
		if mt, _ := asString(r["metricType"]); mt != "" && mt != "Utilization" {
			continue
		}
		md, _ := asRecord(r["metadata"])
		container, _ := asString(md["containerName"])
		out = append(out, UtilizationMetric{Resource: t, Container: container, Percent: percent(md["value"])})
	}
	return out
}

// percent is a whole-number percent written as a number or a string, or 0.
func percent(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(asScalarString(v)))
	return n
}

// UtilizationScaling is an autoscaler that scales a workload on the utilization
// of a resource, measured against a container's request.
type UtilizationScaling struct {
	Autoscaler *Autoscaler
	UtilizationMetric
}

// ScalingOnRequests returns, by resource, the autoscalers that scale w on the
// utilization of a resource the container requests, so that changing the
// request moves the usage at which they scale.
func ScalingOnRequests(w *WorkloadEntity, container string, autoscalers []*Autoscaler) map[string]UtilizationScaling {
	out := map[string]UtilizationScaling{}
	for _, a := range autoscalers {
		kind := a.TargetKind
		if kind == "" && a.Kind == KindScaledObject {
			kind = "Deployment"
		}
		if a.Namespace != w.Namespace || a.TargetName != w.Name || kind != w.Kind {
			continue
		}
		for _, m := range a.Utilization {
			if m.Container != "" && m.Container != container {
				continue
			}
			if _, seen := out[m.Resource]; !seen {
				out[m.Resource] = UtilizationScaling{Autoscaler: a, UtilizationMetric: m}
			}
		}
	}
	return out
}

// Describe says how the autoscaler scales on the resource, for a report.
func (s UtilizationScaling) Describe() string {
	of := "its request"
	if s.Container == "" {
		of = "the pod's requests"
	}
	target := ""
	if s.Percent > 0 {
		target = fmt.Sprintf(" at %d%%", s.Percent)
	}
	return fmt.Sprintf("%s %s scales it on %s utilization%s of %s", s.Autoscaler.Kind, s.Autoscaler.Name, s.Resource, target, of)
}
