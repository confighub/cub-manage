// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package rbac

// objects: the Secrets and ConfigMaps each cluster will have, and the workloads
// that read them. ConfigHub holds what is declared, and some of a cluster's
// Secrets are not declared: an ExternalSecret, a SealedSecret or a cert-manager
// Certificate creates one, with the labels its template gives it. Removing
// access to Secrets is safe only when those are accounted for too.

import (
	"slices"
	"sort"

	"github.com/confighub/cub-manage/internal/kit/podrefs"
)

// ObjectResourceTypes are the resource types BuildObjects reads: the objects,
// what creates Secrets on the cluster, and the workloads that read them.
var ObjectResourceTypes = []string{
	"v1/Secret",
	"v1/ConfigMap",
	"external-secrets.io/v1/ExternalSecret",
	"external-secrets.io/v1beta1/ExternalSecret",
	"bitnami.com/v1alpha1/SealedSecret",
	"cert-manager.io/v1/Certificate",
	"apps/v1/Deployment",
	"apps/v1/StatefulSet",
	"apps/v1/DaemonSet",
	"apps/v1/ReplicaSet",
	"batch/v1/Job",
	"batch/v1/CronJob",
	"v1/Pod",
}

// Object is a Secret or ConfigMap a cluster has, or will have once what creates
// it runs. It never carries the object's data.
type Object struct {
	Cluster   string            `json:"cluster"`
	Kind      string            `json:"kind"`
	Namespace string            `json:"namespace,omitempty"`
	Name      string            `json:"name"`
	Labels    map[string]string `json:"labels,omitempty"`
	// CreatedBy names the resource that creates the object on the cluster, as
	// "<Kind> <namespace>/<name>", for an object ConfigHub does not hold itself.
	CreatedBy string `json:"createdBy,omitempty"`
	// Space and Unit hold the object, or what creates it.
	Space  string   `json:"space"`
	Unit   string   `json:"unit"`
	ReadBy []Reader `json:"readBy,omitempty"`
}

// Reader is a workload that reads an object.
type Reader struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	// Container is the k8s-sidecar container that finds the object, for one read
	// by label.
	Container string `json:"container,omitempty"`
	// Label is the label it finds the object by, as KEY=VALUE or KEY; empty for
	// a workload that names the object in a volume or its env.
	Label string `json:"label,omitempty"`
	Space string `json:"space"`
	Unit  string `json:"unit"`
}

// generator is how a kind that creates a Secret on the cluster says what it
// creates.
type generator struct {
	// name is the created Secret's name, from the generator's metadata name
	// and spec.
	name func(name string, spec map[string]any) string
	// labels are the created Secret's labels.
	labels func(spec map[string]any) map[string]string
}

// generators are the kinds that create a Secret, by kind. ExternalSecret
// creates spec.target.name, or a Secret of its own name, labeled from
// spec.target.template.metadata.labels; SealedSecret, a Secret of its own name
// labeled from spec.template.metadata.labels; Certificate, spec.secretName
// labeled from spec.secretTemplate.labels.
var generators = map[string]generator{
	"ExternalSecret": {
		name: func(name string, spec map[string]any) string {
			if n, _ := asString(nested(spec, "target")["name"]); n != "" {
				return n
			}
			return name
		},
		labels: func(spec map[string]any) map[string]string {
			return asStringMap(nested(spec, "target", "template", "metadata")["labels"])
		},
	},
	"SealedSecret": {
		name: func(name string, _ map[string]any) string { return name },
		labels: func(spec map[string]any) map[string]string {
			return asStringMap(nested(spec, "template", "metadata")["labels"])
		},
	},
	"Certificate": {
		name: func(_ string, spec map[string]any) string {
			n, _ := asString(spec["secretName"])
			return n
		},
		labels: func(spec map[string]any) map[string]string {
			return asStringMap(nested(spec, "secretTemplate")["labels"])
		},
	},
}

// BuildObjects lists the Secrets and ConfigMaps of each cluster, declared or
// created by a generator, with the workloads in the same cluster that read
// each: by name, in a volume or env, or by label, through a k8s-sidecar.
// Canonical definitions, which deploy nowhere, are left out.
func BuildObjects(resources []FleetResource) []Object {
	type workload struct {
		origin          ResourceOrigin
		kind, namespace string
		name            string
		named           podrefs.Named
		discoveries     []podrefs.Discovery
	}
	var objects []Object
	var workloads []workload
	for _, r := range resources {
		if r.Origin.Canonical {
			continue
		}
		doc, ok := asRecord(r.Doc)
		if !ok {
			continue
		}
		kind, _ := asString(doc["kind"])
		metadata := nested(doc, "metadata")
		name, _ := asString(metadata["name"])
		namespace, _ := asString(metadata["namespace"])
		spec := nested(doc, "spec")
		if name == "" {
			continue
		}
		switch {
		case kind == "Secret" || kind == "ConfigMap":
			objects = append(objects, Object{
				Cluster: r.Origin.Cluster, Kind: kind, Namespace: namespace, Name: name,
				Labels: asStringMap(metadata["labels"]), Space: r.Origin.Space, Unit: r.Origin.UnitSlug,
			})
		case generators[kind].name != nil:
			g := generators[kind]
			created := g.name(name, spec)
			if created == "" {
				continue
			}
			objects = append(objects, Object{
				Cluster: r.Origin.Cluster, Kind: "Secret", Namespace: namespace, Name: created,
				Labels: g.labels(spec), CreatedBy: kind + " " + qualified(namespace, name),
				Space: r.Origin.Space, Unit: r.Origin.UnitSlug,
			})
		case podrefs.WorkloadKinds[kind]:
			podSpec := podrefs.Spec(kind, doc)
			workloads = append(workloads, workload{
				origin: r.Origin, kind: kind, namespace: namespace, name: name,
				named: podrefs.NamedIn(podSpec), discoveries: podrefs.Discoveries(podSpec),
			})
		}
	}
	for i := range objects {
		o := &objects[i]
		for _, w := range workloads {
			if w.origin.Cluster != o.Cluster {
				continue
			}
			reader := Reader{Kind: w.kind, Namespace: w.namespace, Name: w.name, Space: w.origin.Space, Unit: w.origin.UnitSlug}
			byName := w.named.ConfigMaps
			if o.Kind == "Secret" {
				byName = w.named.Secrets
			}
			if w.namespace == o.Namespace && slices.Contains(byName, o.Name) {
				o.ReadBy = append(o.ReadBy, reader)
			}
			for _, d := range w.discoveries {
				if (o.Kind == "Secret" && !d.Secrets) || (o.Kind == "ConfigMap" && !d.ConfigMaps) {
					continue
				}
				if d.Finds(o.Labels, o.Namespace, w.namespace) {
					byLabel := reader
					byLabel.Container, byLabel.Label = d.Container, d.Selector()
					o.ReadBy = append(o.ReadBy, byLabel)
				}
			}
		}
	}
	sort.SliceStable(objects, func(i, j int) bool {
		a, b := objects[i], objects[j]
		for _, p := range [][2]string{{a.Cluster, b.Cluster}, {a.Namespace, b.Namespace}, {a.Kind, b.Kind}, {a.Name, b.Name}} {
			if p[0] != p[1] {
				return p[0] < p[1]
			}
		}
		return false
	})
	return objects
}

// Use is what one container of a workload reads of one kind through the
// Kubernetes API, or, with no Kind, a workload for which that is not known.
type Use struct {
	Cluster string `json:"cluster"`
	// Space and Unit hold the workload.
	Space     string `json:"space"`
	Unit      string `json:"unit"`
	Workload  string `json:"workload"` // <Kind> <namespace>/<name>
	Container string `json:"container,omitempty"`
	Kind      string `json:"kind,omitempty"` // Secret | ConfigMap
	Label     string `json:"label,omitempty"`
	// Setting is the container's setting that picks the kinds it reads.
	Setting string `json:"setting,omitempty"`
	// Namespaces are where it looks: ALL for every one.
	Namespaces []string `json:"namespaces,omitempty"`
	// Finds are the objects there for it to read.
	Finds []Object `json:"finds,omitempty"`
}

// BuildUses lists what the workloads that run as the ServiceAccount
// namespace/name read through the Kubernetes API, in each cluster: what access
// granted to it serves. Only k8s-sidecar containers say what they read; a
// workload without one is listed with no Kind.
func BuildUses(resources []FleetResource, namespace, name string) []Use {
	var objects []Object
	var uses []Use
	for _, r := range resources {
		doc, ok := asRecord(r.Doc)
		if !ok || r.Origin.Canonical {
			continue
		}
		kind, workload, workloadNamespace, ok := ResourceMeta(doc)
		podSpec := podrefs.Spec(kind, doc)
		if !ok || podSpec == nil || workloadNamespace != namespace || podrefs.ServiceAccount(podSpec) != name {
			continue
		}
		if objects == nil {
			objects = BuildObjects(resources)
		}
		use := Use{
			Cluster: r.Origin.Cluster, Space: r.Origin.Space, Unit: r.Origin.UnitSlug,
			Workload: kind + " " + qualified(workloadNamespace, workload),
		}
		discoveries := podrefs.Discoveries(podSpec)
		if len(discoveries) == 0 {
			uses = append(uses, use)
		}
		for _, d := range discoveries {
			for _, read := range []struct {
				kind  string
				reads bool
			}{{"Secret", d.Secrets}, {"ConfigMap", d.ConfigMaps}} {
				if !read.reads {
					continue
				}
				u := use
				u.Container, u.Kind, u.Label, u.Namespaces = d.Container, read.kind, d.Selector(), d.Namespaces
				if d.Resource != "" {
					u.Setting = "RESOURCE=" + d.Resource
				}
				if len(u.Namespaces) == 0 {
					u.Namespaces = []string{workloadNamespace}
				} else if slices.Contains(u.Namespaces, "ALL") {
					u.Namespaces = []string{"ALL"}
				}
				for _, o := range objects {
					if o.Cluster == u.Cluster && o.Kind == u.Kind && d.Finds(o.Labels, o.Namespace, workloadNamespace) {
						u.Finds = append(u.Finds, o)
					}
				}
				uses = append(uses, u)
			}
		}
	}
	sort.SliceStable(uses, func(i, j int) bool {
		a, b := uses[i], uses[j]
		if a.Cluster != b.Cluster {
			return a.Cluster < b.Cluster
		}
		return a.Workload < b.Workload
	})
	return uses
}

func nested(rec map[string]any, keys ...string) map[string]any {
	cur := rec
	for _, k := range keys {
		next, ok := asRecord(cur[k])
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func qualified(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}
