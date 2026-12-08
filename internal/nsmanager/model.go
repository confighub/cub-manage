// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

// Package nsmanager is the namespace analysis engine: it parses Namespaces and
// the pod-bearing workloads that occupy them, drawn from ConfigHub Units, into a
// typed domain model, then summarizes each namespace and checks the fleet's
// consistency over it.
//
// A namespace needs the Namespace object itself and a Pod Security Standard
// level to be governed at all. The manager reports which namespaces lack a
// Namespace object, which names collide on one cluster, which level each
// namespace's workloads meet, and which components let a namespace name drift
// across variants -- the fleet-wide read a per-resource validator or a runtime
// tenancy controller (Capsule, HNC) cannot do.
//
// It deliberately stops there. Whether a namespace has the NetworkPolicy
// coverage it needs is the netpol command group's subject, and whether its RBAC
// is sound is the rbac group's; each reasons about its own resources far more
// carefully than a check here could.
//
// Parsing is lenient: malformed documents are skipped, never errored on — a bad
// resource in one Unit must not take down fleet-wide analysis.
package nsmanager

// ResourceOrigin records where a resource came from in ConfigHub. Clusters are
// Targets: a Unit's Target identifies the cluster it deploys to, and Units from
// many Spaces can share one cluster Target. Cluster is the Target slug when the
// Unit is bound (<space>/<slug> where Targets in several Spaces share the slug),
// and None for unbound Units; Target is set only when actually bound.
type ResourceOrigin struct {
	Cluster     string            `json:"cluster"`
	Target      string            `json:"target,omitempty"`
	Space       string            `json:"space"`
	SpaceID     string            `json:"spaceId"`
	SpaceLabels map[string]string `json:"spaceLabels,omitempty"`
	// Component is the slug of the Component the Space is a Variant of, empty
	// when it is not a Variant of one.
	Component    string `json:"component,omitempty"`
	UnitID       string `json:"unitId"`
	UnitSlug     string `json:"unitSlug"`
	ResourceName string `json:"resourceName"`
	// Canonical is true for definitions in base/policy Spaces that aren't
	// deployed anywhere — shown in the explorer but excluded from cluster
	// analysis (namespace summaries, duplicates).
	Canonical bool `json:"canonical,omitempty"`
}

// FleetResource is a parsed resource document plus its ConfigHub origin. Doc is
// the decoded JSON body (typically a map[string]any).
type FleetResource struct {
	Origin ResourceOrigin
	Doc    any
}

// NamespaceEntity is a parsed v1 Namespace. Its labels carry the pod-security
// admission level (pod-security.kubernetes.io/enforce).
type NamespaceEntity struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
	Origin ResourceOrigin    `json:"origin"`
}

// PodSecurityEnforceLabel is the Pod Security Admission enforce-level label.
const PodSecurityEnforceLabel = "pod-security.kubernetes.io/enforce"

// PodSecurityEnforce returns the namespace's enforced Pod Security level
// ("baseline", "restricted", "privileged"), or "" if none is set.
func (n *NamespaceEntity) PodSecurityEnforce() string {
	return n.Labels[PodSecurityEnforceLabel]
}

// WorkloadEntity is a parsed pod-bearing resource (Deployment, StatefulSet,
// DaemonSet, ReplicaSet, Job, CronJob, or bare Pod) — used to identify which
// namespaces are occupied and therefore want a Namespace object and a Pod
// Security Standard level.
type WorkloadEntity struct {
	Kind      string            `json:"kind"`
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels,omitempty"`
	Origin    ResourceOrigin    `json:"origin"`
}

// PodSecurityEnforce returns the Pod Security level the workload's own labels
// hold it to -- a copy of its namespace's, which vet-pod-security-standard checks
// it against -- or "" if none is set.
func (w *WorkloadEntity) PodSecurityEnforce() string {
	return w.Labels[PodSecurityEnforceLabel]
}

// ClusterNamespaces holds the namespace-relevant entities of one cluster.
type ClusterNamespaces struct {
	Cluster    string             `json:"cluster"`
	Namespaces []*NamespaceEntity `json:"namespaces"`
	Workloads  []*WorkloadEntity  `json:"workloads"`
	// Base is true for a base Space analyzed on its own in place of a cluster. Its namespace
	// is usually the placeholder its variants replace, so there the placeholder is a namespace
	// like any other rather than an unrendered one to skip.
	Base bool `json:"base,omitempty"`
}

// skipsNamespace reports whether analysis passes over a namespace: one with no name, or the
// placeholder of an unrendered base where the cluster is not that base itself.
func (c *ClusterNamespaces) skipsNamespace(name string) bool {
	return name == "" || (name == PlaceholderNamespace && !c.Base)
}

// workloadKinds is the set of pod-bearing kinds whose presence marks a namespace
// as occupied.
var workloadKinds = map[string]bool{
	"Deployment":  true,
	"StatefulSet": true,
	"DaemonSet":   true,
	"ReplicaSet":  true,
	"Job":         true,
	"CronJob":     true,
	"Pod":         true,
}

// BuildFleet indexes parsed fleet resources into per-cluster entity sets.
// Unrecognized kinds and unparseable docs are ignored. Entities within a cluster
// preserve input order.
func BuildFleet(resources []FleetResource) map[string]*ClusterNamespaces {
	clusters := make(map[string]*ClusterNamespaces)
	forCluster := func(name string) *ClusterNamespaces {
		c, ok := clusters[name]
		if !ok {
			c = &ClusterNamespaces{Cluster: name}
			clusters[name] = c
		}
		return c
	}

	for _, fr := range resources {
		rec, ok := asRecord(fr.Doc)
		if !ok {
			continue
		}
		kind, hasKind := asString(rec["kind"])
		apiVersion, _ := asString(rec["apiVersion"])
		metadata, _ := asRecord(rec["metadata"])
		name, hasName := asString(metadata["name"])
		if !hasKind || !hasName {
			continue
		}
		namespace, _ := asString(metadata["namespace"])
		labels := asStringMap(metadata["labels"])
		cluster := forCluster(fr.Origin.Cluster)

		switch {
		case kind == "Namespace" && apiVersion == "v1":
			cluster.Namespaces = append(cluster.Namespaces, &NamespaceEntity{
				Name: name, Labels: labels, Origin: fr.Origin,
			})
		case workloadKinds[kind]:
			cluster.Workloads = append(cluster.Workloads, &WorkloadEntity{
				Kind: kind, Name: name, Namespace: namespace, Labels: labels, Origin: fr.Origin,
			})
		}
	}
	return clusters
}

// ResourceMeta extracts the kind, name, and namespace from a decoded resource
// document. ok is false when the doc is not an object or lacks a kind/name.
func ResourceMeta(doc any) (kind, name, namespace string, ok bool) {
	rec, isRec := asRecord(doc)
	if !isRec {
		return "", "", "", false
	}
	kind, _ = asString(rec["kind"])
	md, _ := asRecord(rec["metadata"])
	name, _ = asString(md["name"])
	namespace, _ = asString(md["namespace"])
	return kind, name, namespace, kind != "" && name != ""
}

// --- lenient decoding helpers ---

func asRecord(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asStringMap(v any) map[string]string {
	rec, ok := asRecord(v)
	if !ok {
		return map[string]string{}
	}
	out := make(map[string]string, len(rec))
	for k, val := range rec {
		if s, ok := val.(string); ok {
			out[k] = s
		}
	}
	return out
}
