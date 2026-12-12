// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/confighub/sdk/managerkit"

	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
	"github.com/confighub/cub-manage/internal/rbac"
	"github.com/confighub/cub-manage/internal/rbac/snapshot"
)

// objectFilter narrows the objects listed.
type objectFilter struct {
	kind, cluster, namespace, name string
	labels                         []string
	unread                         bool
}

func newObjectsCmd() *cobra.Command {
	var output string
	var showLabels, all bool
	var filter kit.FilterFlags
	var only objectFilter
	cmd := &cobra.Command{
		Use:   "objects",
		Short: "List the Secrets and ConfigMaps each cluster has, and the workloads that read them",
		Long: `objects lists the Secrets and ConfigMaps each cluster has, or will have, and
the workloads in ConfigHub that read each: before taking away access to a kind
of object, see what reads it. 'uses' is the same from the side of one
ServiceAccount.

ConfigHub holds what is declared, and some of a cluster's Secrets are not:
an ExternalSecret creates spec.target.name (or a Secret of its own name),
labeled from spec.target.template.metadata.labels; a SealedSecret, a Secret of
its own name labeled from spec.template.metadata.labels; a cert-manager
Certificate, spec.secretName labeled from spec.secretTemplate.labels. Those are
listed too, CREATED BY the resource that makes them.

A workload reads an object in one of two ways:
  API READERS     through the Kubernetes API, which takes RBAC access: a
                  k8s-sidecar container finds objects by label (its LABEL,
                  LABEL_VALUE, NAMESPACE and RESOURCE settings). Other programs
                  that read objects through the API are not seen: 'who-can get
                  secrets' lists who may.
  POD REFERENCES  by name, in its volumes or its containers' env. The kubelet
                  resolves those, so they take no RBAC access.

Objects of one namespace that the same containers find by label are one line
with their number; --all lists each. -o json always has each.

It never shows an object's data. Filter with --kind, --label (KEY or
KEY=VALUE, repeatable, all must match), --name, --cluster and --namespace;
--unread lists only objects nothing in ConfigHub reads.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if only.kind != "" && !strings.EqualFold(only.kind, "Secret") && !strings.EqualFold(only.kind, "ConfigMap") {
				return fmt.Errorf("--kind is Secret or ConfigMap, not %q", only.kind)
			}
			client, err := cub.Preflight(cmd.Context())
			if err != nil {
				return err
			}
			where, err := filter.Predicate()
			if err != nil {
				return err
			}
			objects, _, err := snapshot.LoadObjects(cmd.Context(), client, where)
			if err != nil {
				return err
			}
			kept := []rbac.Object{}
			for _, o := range objects {
				if only.keep(o) {
					kept = append(kept, o)
				}
			}
			if done, err := managerkit.Render(cmd.OutOrStdout(), output, kept); done || err != nil {
				return err
			}
			printObjects(cmd.OutOrStdout(), kept, showLabels, all || showLabels)
			return nil
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddFilterFlags(cmd, &filter)
	kit.AddClusterFlag(cmd, &only.cluster)
	kit.AddNamespaceFlag(cmd, &only.namespace)
	cmd.Flags().StringVar(&only.kind, "kind", "", "only this kind: Secret | ConfigMap")
	cmd.Flags().StringVar(&only.name, "name", "", "only objects of this name")
	cmd.Flags().StringArrayVar(&only.labels, "label", nil, "only objects with this label, as KEY or KEY=VALUE (repeatable; all must match)")
	cmd.Flags().BoolVar(&only.unread, "unread", false, "only objects no workload in ConfigHub reads")
	cmd.Flags().BoolVar(&showLabels, "show-labels", false, "add a LABELS column, and list every object")
	cmd.Flags().BoolVar(&all, "all", false, "list every object, not one line for those the same containers find by label")
	return cmd
}

func (f objectFilter) keep(o rbac.Object) bool {
	if (f.kind != "" && !strings.EqualFold(o.Kind, f.kind)) || (f.cluster != "" && o.Cluster != f.cluster) ||
		(f.namespace != "" && o.Namespace != f.namespace) || (f.name != "" && o.Name != f.name) || (f.unread && len(o.ReadBy) > 0) {
		return false
	}
	for _, l := range f.labels {
		key, value, hasValue := strings.Cut(l, "=")
		v, ok := o.Labels[key]
		if !ok || (hasValue && v != value) {
			return false
		}
	}
	return true
}

// groupAbove is how many objects of one namespace, found by the same containers, the table lists
// before it counts them instead: the labels that find them say what they are.
const groupAbove = 3

// objectRow is a line of the table: an object, or a group of count of them.
type objectRow struct {
	rbac.Object
	count                     int
	apiReaders, podReferences string
}

// objectRows are the table's lines. Objects of one namespace and kind that the same containers find
// by label, and nothing else tells apart, are one line when there are more than groupAbove of them.
func objectRows(objects []rbac.Object, all bool) []objectRow {
	type group struct{ cluster, namespace, kind, space, apiReaders string }
	rows := make([]objectRow, len(objects))
	sizes := map[group]int{}
	groupOf := func(r objectRow) (group, bool) {
		return group{r.Cluster, r.Namespace, r.Kind, r.Space, r.apiReaders},
			!all && r.apiReaders != "" && r.podReferences == "" && r.CreatedBy == ""
	}
	for i, o := range objects {
		var apiReaders, podReferences []string
		for _, r := range o.ReadBy {
			name := r.Kind + " " + kit.UnitLabel(r.Namespace, r.Name)
			if r.Label != "" {
				apiReaders = append(apiReaders, fmt.Sprintf("%s (container %s, by label %s)", name, r.Container, r.Label))
			} else {
				podReferences = append(podReferences, name)
			}
		}
		rows[i] = objectRow{Object: o, count: 1, apiReaders: strings.Join(apiReaders, ", "), podReferences: strings.Join(podReferences, ", ")}
		if g, ok := groupOf(rows[i]); ok {
			sizes[g]++
		}
	}
	var out []objectRow
	for _, r := range rows {
		if g, ok := groupOf(r); ok && sizes[g] != 0 {
			if sizes[g] < 0 {
				continue // counted in an earlier line
			}
			if sizes[g] > groupAbove {
				r.count = sizes[g]
				sizes[g] = -1
			}
		}
		out = append(out, r)
	}
	return out
}

func printObjects(w io.Writer, objects []rbac.Object, showLabels, all bool) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	header := "CLUSTER\tNAMESPACE\tKIND\tNAME\tCREATED BY\tUNIT\tAPI READERS\tPOD REFERENCES"
	if showLabels {
		header += "\tLABELS"
	}
	fmt.Fprintln(tw, header)
	created, unread := 0, 0
	for _, o := range objects {
		if o.CreatedBy != "" {
			created++
		}
		if len(o.ReadBy) == 0 {
			unread++
		}
	}
	grouped := false
	for _, r := range objectRows(objects, all) {
		name, unit := r.Name, kit.UnitLabel(r.Space, r.Unit)
		if r.count > 1 {
			grouped = true
			name, unit = fmt.Sprintf("(%d objects)", r.count), kit.UnitLabel(r.Space, "*")
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s", r.Cluster, kit.Dash(r.Namespace), r.Kind, name,
			kit.Dash(r.CreatedBy), unit, kit.Dash(r.apiReaders), kit.Dash(r.podReferences))
		if showLabels {
			line += "\t" + kit.Dash(labelPairs(r.Labels))
		}
		fmt.Fprintln(tw, line)
	}
	_ = tw.Flush()
	summary := fmt.Sprintf("\n%d object(s): %d created on the cluster by another resource, %d read by no workload in ConfigHub", len(objects), created, unread)
	if grouped {
		summary += "; --all lists each"
	}
	kit.Fprintln(w, summary)
}

// labelPairs is labels as KEY=VALUE, in key order.
func labelPairs(labels map[string]string) string {
	keys := slices.Sorted(maps.Keys(labels))
	for i, k := range keys {
		keys[i] = k + "=" + labels[k]
	}
	return strings.Join(keys, ",")
}
