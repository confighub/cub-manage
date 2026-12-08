// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"sort"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/confighub/sdk/managerkit"

	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
	"github.com/confighub/cub-manage/internal/scheduling/snapshot"
)

type clusterSummary struct {
	Cluster         string `json:"cluster"`
	Workloads       int    `json:"workloads"`
	WithSelector    int    `json:"withNodeSelector"`
	WithToleration  int    `json:"withTolerations"`
	WithAffinity    int    `json:"withNodeAffinity"`
	WithSpread      int    `json:"withTopologySpread"`
	WithAnti        int    `json:"withPodAntiAffinity"`
	Units           int    `json:"units"`
	GatedUnits      int    `json:"gatedUnits"`
	UnreleasedUnits int    `json:"unreleasedUnits"`
}

type snapshotReport struct {
	Clusters []clusterSummary `json:"clusters"`
	Totals   struct {
		Clusters        int `json:"clusters"`
		Workloads       int `json:"workloads"`
		WithSelector    int `json:"withNodeSelector"`
		WithToleration  int `json:"withTolerations"`
		WithAffinity    int `json:"withNodeAffinity"`
		WithSpread      int `json:"withTopologySpread"`
		WithAnti        int `json:"withPodAntiAffinity"`
		Units           int `json:"units"`
		GatedUnits      int `json:"gatedUnits"`
		UnreleasedUnits int `json:"unreleasedUnits"`
	} `json:"totals"`
	Filter string `json:"filter,omitempty"`
}

func newSnapshotCmd() *cobra.Command {
	var output string
	var filter kit.FilterFlags
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Fleet inventory: per-cluster workload counts and how many set each scheduling constraint",
		Long: `snapshot loads the fleet-wide scheduling view and reports a per-cluster
inventory: workload counts, and how many set a nodeSelector, tolerations, node
affinity, topology spread constraints, or pod anti-affinity, plus how many Units
are gated or unreleased. 'spread' shows each cluster's default spread constraints.

Clusters are ConfigHub Targets, named by Target slug, or <space>/<slug> where
Targets in more than one Space share the slug; Units whose Space has no release
Target are under None.
Canonical base/policy Spaces are excluded.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := cub.Preflight(cmd.Context())
			if err != nil {
				return err
			}
			where, err := filter.Predicate()
			if err != nil {
				return err
			}
			snap, err := snapshot.Load(cmd.Context(), client, where)
			if err != nil {
				return err
			}
			report := buildSnapshotReport(snap)
			if done, err := managerkit.Render(cmd.OutOrStdout(), output, report); done || err != nil {
				return err
			}
			printSnapshotTable(cmd, report)
			return nil
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddFilterFlags(cmd, &filter)
	return cmd
}

func buildSnapshotReport(snap *snapshot.Snapshot) snapshotReport {
	byCluster := map[string]*clusterSummary{}
	get := func(name string) *clusterSummary {
		c, ok := byCluster[name]
		if !ok {
			c = &clusterSummary{Cluster: name}
			byCluster[name] = c
		}
		return c
	}
	for name, c := range snap.Clusters {
		cs := get(name)
		cs.Workloads = len(c.Workloads)
		for _, w := range c.Workloads {
			if w.HasNodeSelector() {
				cs.WithSelector++
			}
			if w.HasTolerations() {
				cs.WithToleration++
			}
			if w.HasNodeAffinity {
				cs.WithAffinity++
			}
			if len(w.TopologySpread) > 0 {
				cs.WithSpread++
			}
			if len(w.PodAntiAffinity) > 0 {
				cs.WithAnti++
			}
		}
	}
	for _, u := range snap.Units {
		key := cub.UnitCluster(u, snap.Clusters)
		if _, ok := snap.Clusters[key]; !ok {
			continue
		}
		cs := get(key)
		cs.Units++
		if u.Gated() {
			cs.GatedUnits++
		}
		if u.Unreleased() {
			cs.UnreleasedUnits++
		}
	}
	var report snapshotReport
	for _, cs := range byCluster {
		report.Clusters = append(report.Clusters, *cs)
	}
	sort.Slice(report.Clusters, func(i, j int) bool { return report.Clusters[i].Cluster < report.Clusters[j].Cluster })
	for _, cs := range report.Clusters {
		report.Totals.Workloads += cs.Workloads
		report.Totals.WithSelector += cs.WithSelector
		report.Totals.WithToleration += cs.WithToleration
		report.Totals.WithAffinity += cs.WithAffinity
		report.Totals.WithSpread += cs.WithSpread
		report.Totals.WithAnti += cs.WithAnti
		report.Totals.Units += cs.Units
		report.Totals.GatedUnits += cs.GatedUnits
		report.Totals.UnreleasedUnits += cs.UnreleasedUnits
	}
	report.Totals.Clusters = len(report.Clusters)
	report.Filter = snap.Filter
	return report
}

func printSnapshotTable(cmd *cobra.Command, r snapshotReport) {
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tWORKLOADS\tNODESELECTOR\tTOLERATIONS\tNODEAFFINITY\tSPREAD\tANTI-AFFINITY\tUNITS\tGATED\tUNAPPLIED")
	for _, c := range r.Clusters {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n",
			c.Cluster, c.Workloads, c.WithSelector, c.WithToleration, c.WithAffinity, c.WithSpread, c.WithAnti, c.Units, c.GatedUnits, c.UnreleasedUnits)
	}
	_ = tw.Flush()
	kit.Fprintln(cmd.OutOrStdout(), fmt.Sprintf(
		"\n%d clusters, %d workloads (%d nodeSelector, %d tolerations, %d nodeAffinity, %d topology spread, %d pod anti-affinity), %d units (%d gated, %d unreleased)",
		r.Totals.Clusters, r.Totals.Workloads, r.Totals.WithSelector, r.Totals.WithToleration, r.Totals.WithAffinity, r.Totals.WithSpread, r.Totals.WithAnti,
		r.Totals.Units, r.Totals.GatedUnits, r.Totals.UnreleasedUnits))
}
