// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

// Package podrefs reads which ConfigMaps and Secrets a workload's pods read: by
// name, through their volumes and their containers' env, and by label, through
// a k8s-sidecar container, as Grafana's chart finds its datasources and
// dashboards.
package podrefs

import (
	"slices"
	"strings"
)

// WorkloadKinds are the kinds that hold a pod spec.
var WorkloadKinds = map[string]bool{
	"Deployment":  true,
	"StatefulSet": true,
	"DaemonSet":   true,
	"ReplicaSet":  true,
	"Job":         true,
	"CronJob":     true,
	"Pod":         true,
}

// Spec is the pod spec of a workload of the given kind, nil for another kind.
func Spec(kind string, doc map[string]any) map[string]any {
	switch {
	case !WorkloadKinds[kind]:
		return nil
	case kind == "Pod":
		return record(doc, "spec")
	case kind == "CronJob":
		return record(doc, "spec", "jobTemplate", "spec", "template", "spec")
	default:
		return record(doc, "spec", "template", "spec")
	}
}

// Named are the ConfigMaps and Secrets a pod reads by name: those its volumes
// mount, directly or projected, and those its containers' and init
// containers' env and envFrom read. A reference marked optional is included:
// the pod reads the object when it is there.
type Named struct {
	ConfigMaps []string
	Secrets    []string
}

// NamedIn returns what the pod spec reads by name.
func NamedIn(podSpec map[string]any) Named {
	var n Named
	add := func(list *[]string, name string) {
		if name != "" && !slices.Contains(*list, name) {
			*list = append(*list, name)
		}
	}
	for _, v := range records(podSpec["volumes"]) {
		add(&n.ConfigMaps, str(record(v, "configMap")["name"]))
		add(&n.Secrets, str(record(v, "secret")["secretName"]))
		for _, src := range records(record(v, "projected")["sources"]) {
			add(&n.ConfigMaps, str(record(src, "configMap")["name"]))
			add(&n.Secrets, str(record(src, "secret")["name"]))
		}
	}
	for _, c := range Containers(podSpec) {
		for _, e := range records(c["envFrom"]) {
			add(&n.ConfigMaps, str(record(e, "configMapRef")["name"]))
			add(&n.Secrets, str(record(e, "secretRef")["name"]))
		}
		for _, e := range records(c["env"]) {
			add(&n.ConfigMaps, str(record(e, "valueFrom", "configMapKeyRef")["name"]))
			add(&n.Secrets, str(record(e, "valueFrom", "secretKeyRef")["name"]))
		}
	}
	return n
}

// ServiceAccount is the name of the ServiceAccount the pod runs as.
func ServiceAccount(podSpec map[string]any) string {
	// serviceAccount is the deprecated alias of serviceAccountName.
	for _, field := range []string{"serviceAccountName", "serviceAccount"} {
		if name := str(podSpec[field]); name != "" {
			return name
		}
	}
	return "default"
}

// Containers are a pod spec's init containers and containers.
func Containers(podSpec map[string]any) []map[string]any {
	return append(records(podSpec["initContainers"]), records(podSpec["containers"])...)
}

// SidecarImage is the repository of kiwigrid's k8s-sidecar, which finds
// ConfigMaps and Secrets by label through the Kubernetes API and writes them to
// a volume.
const SidecarImage = "k8s-sidecar"

// Discovery is what one k8s-sidecar container finds by label.
type Discovery struct {
	Container string
	Label     string
	// Value is the label value an object has to have, any when empty.
	Value string
	// Namespaces it looks in: the pod's own when empty, every one with "ALL".
	Namespaces []string
	// ConfigMaps and Secrets say which kinds it finds, from its RESOURCE:
	// configmap (the default), secret, or both.
	ConfigMaps bool
	Secrets    bool
	// Resource is its RESOURCE setting, empty when it has none.
	Resource string
}

// Discoveries are what the pod spec's k8s-sidecar containers find, from their
// LABEL, LABEL_VALUE, NAMESPACE and RESOURCE settings. A sidecar with no LABEL
// finds nothing.
func Discoveries(podSpec map[string]any) []Discovery {
	var out []Discovery
	for _, c := range Containers(podSpec) {
		repo := ImageRepository(str(c["image"]))
		if repo != SidecarImage && !strings.HasSuffix(repo, "/"+SidecarImage) {
			continue
		}
		env := map[string]string{}
		for _, e := range records(c["env"]) {
			if v, ok := e["value"].(string); ok {
				env[str(e["name"])] = v
			}
		}
		if env["LABEL"] == "" {
			continue
		}
		d := Discovery{Container: str(c["name"]), Label: env["LABEL"], Value: env["LABEL_VALUE"], Resource: env["RESOURCE"]}
		switch strings.ToLower(env["RESOURCE"]) {
		case "secret":
			d.Secrets = true
		case "both":
			d.ConfigMaps, d.Secrets = true, true
		default:
			d.ConfigMaps = true
		}
		for _, ns := range strings.Split(env["NAMESPACE"], ",") {
			if ns = strings.TrimSpace(ns); ns != "" {
				d.Namespaces = append(d.Namespaces, ns)
			}
		}
		out = append(out, d)
	}
	return out
}

// Finds reports whether the discovery finds an object with the labels in
// objectNamespace, for a pod in podNamespace. It does not look at the kind.
func (d Discovery) Finds(labels map[string]string, objectNamespace, podNamespace string) bool {
	v, ok := labels[d.Label]
	if !ok || (d.Value != "" && v != d.Value) {
		return false
	}
	if len(d.Namespaces) == 0 {
		return objectNamespace == podNamespace
	}
	return slices.Contains(d.Namespaces, "ALL") || slices.Contains(d.Namespaces, objectNamespace)
}

// Selector is the label the discovery selects by, as KEY=VALUE, or KEY when any
// value will do.
func (d Discovery) Selector() string {
	if d.Value == "" {
		return d.Label
	}
	return d.Label + "=" + d.Value
}

// ImageRepository is an image reference without its tag or digest.
func ImageRepository(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}
	return image
}

func record(rec map[string]any, keys ...string) map[string]any {
	cur := rec
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func records(v any) []map[string]any {
	arr, _ := v.([]any)
	out := make([]map[string]any, 0, len(arr))
	for _, x := range arr {
		if rec, ok := x.(map[string]any); ok {
			out = append(out, rec)
		}
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
