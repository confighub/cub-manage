// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cub

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/confighub/sdk/core/cubapi"
)

// idsPerQuery bounds how many IDs one IN filter names, so that the query string
// stays within what the server accepts however large the fleet.
const idsPerQuery = 100

// UnitCluster names the cluster a fleet snapshot put the Unit's resources in,
// given the snapshot's clusters: its Target's slug, or <space>/<slug> where that
// is how the snapshot names it, because Targets in several Spaces share the
// slug; None when the Unit has no Target.
func UnitCluster[C any](u cubapi.UnitMeta, clusters map[string]C) string {
	if u.TargetSlug == "" {
		return cubapi.ClusterNone
	}
	if q := cubapi.QualifiedClusterKey(u); q != u.TargetSlug {
		if _, ok := clusters[q]; ok {
			return q
		}
	}
	return u.TargetSlug
}

// ClusterNames names the cluster of each Target, by ID, as a fleet snapshot
// does: its slug, or <space>/<slug> where Targets in more than one Space share
// the slug. Whether a slug is shared is judged from every Target the caller can
// view, not only these, so a cluster has one name whatever was selected.
func ClusterNames(ctx context.Context, c *cubapi.Client, targetIDs []string) (map[string]string, error) {
	type target struct{ slug, space string }
	targets := map[string]target{}
	slugSet := map[string]bool{}
	for ids := range slices.Chunk(slices.Sorted(slices.Values(targetIDs)), idsPerQuery) {
		listed, err := cubapi.ListTargets(ctx, c, cubapi.Where{}.InStrings("TargetID", ids),
			cubapi.ListOpts{Select: "TargetID,SpaceID,SpaceSlug,Slug"})
		if err != nil {
			return nil, fmt.Errorf("list Targets for their names: %w", err)
		}
		for _, et := range listed {
			if et.Target != nil {
				targets[et.Target.TargetID.String()] = target{et.Target.Slug, et.Target.SpaceSlug}
				slugSet[et.Target.Slug] = true
			}
		}
	}
	spacesOf := map[string]map[string]bool{} // slug -> Space IDs
	for slugs := range slices.Chunk(slices.Sorted(maps.Keys(slugSet)), idsPerQuery) {
		listed, err := cubapi.ListTargets(ctx, c, cubapi.Where{}.InStrings("Slug", slugs),
			cubapi.ListOpts{Select: "TargetID,SpaceID,Slug"})
		if err != nil {
			return nil, fmt.Errorf("list Targets that share a slug: %w", err)
		}
		for _, et := range listed {
			if et.Target == nil {
				continue
			}
			if spacesOf[et.Target.Slug] == nil {
				spacesOf[et.Target.Slug] = map[string]bool{}
			}
			spacesOf[et.Target.Slug][et.Target.SpaceID.String()] = true
		}
	}
	names := make(map[string]string, len(targets))
	for id, t := range targets {
		names[id] = clusterName(t.slug, t.space, len(spacesOf[t.slug]) > 1)
	}
	return names, nil
}

// clusterName is a Target's cluster name, qualified with its Space when other
// Spaces have a Target with its slug.
func clusterName(slug, space string, shared bool) string {
	if shared && space != "" {
		return space + "/" + slug
	}
	return slug
}

// TargetFactsByCluster reads the facts of each cluster's Target, keyed by the
// cluster's name in the fleet snapshot. unitClusters maps a Unit's ID to the
// cluster the snapshot put its resources in; a cluster's Target is the one its
// Units are bound to. Going through the Units, rather than matching a cluster's
// name to a Target slug, holds however the snapshot names clusters: Targets in
// several Spaces can share a slug, and the snapshot then qualifies it with the
// Space. Units with no Target, and clusters no Unit names, get no facts. A
// cluster whose Units are bound to more than one Target keeps the first by ID.
func TargetFactsByCluster(ctx context.Context, c *cubapi.Client, units map[string]cubapi.UnitMeta, unitClusters map[string]string) (map[string]map[string]string, error) {
	clustersOf := map[string][]string{} // Target ID -> clusters
	for unitID, cluster := range unitClusters {
		u, ok := units[unitID]
		if !ok || u.TargetID == "" || slices.Contains(clustersOf[u.TargetID], cluster) {
			continue
		}
		clustersOf[u.TargetID] = append(clustersOf[u.TargetID], cluster)
	}
	factsByCluster := map[string]map[string]string{}
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(clustersOf)), idsPerQuery) {
		targets, err := cubapi.ListTargets(ctx, c, cubapi.Where{}.InStrings("TargetID", ids),
			cubapi.ListOpts{Select: "TargetID,Facts"})
		if err != nil {
			return nil, fmt.Errorf("list Targets for their facts: %w", err)
		}
		facts := map[string]map[string]string{}
		for _, et := range targets {
			if et.Target != nil {
				facts[et.Target.TargetID.String()] = et.Target.Facts
			}
		}
		assignFacts(factsByCluster, clustersOf, ids, facts)
	}
	return factsByCluster, nil
}

// assignFacts gives each cluster the facts of the first of its Targets, by ID,
// that has been read.
func assignFacts(factsByCluster map[string]map[string]string, clustersOf map[string][]string, targetIDs []string, facts map[string]map[string]string) {
	for _, id := range targetIDs {
		f, ok := facts[id]
		if !ok {
			continue
		}
		for _, cluster := range clustersOf[id] {
			if _, seen := factsByCluster[cluster]; !seen {
				factsByCluster[cluster] = f
			}
		}
	}
}
