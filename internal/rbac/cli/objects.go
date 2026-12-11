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
	var showLabels bool
	var filter kit.FilterFlags
	var only objectFilter
	cmd := &cobra.Command{
		Use:   "objects",
		Short: "List the Secrets and ConfigMaps each cluster has, and the workloads that read them",
		Long: `objects lists the Secrets and ConfigMaps each cluster has, or will have, and
the workloads in ConfigHub that read each: before taking away access to a kind
of object, see what reads it.

ConfigHub holds what is declared, and some of a cluster's Secrets are not:
an ExternalSecret creates spec.target.name (or a Secret of its own name),
labeled from spec.target.template.metadata.labels; a SealedSecret, a Secret of
its own name labeled from spec.template.metadata.labels; a cert-manager
Certificate, spec.secretName labeled from spec.secretTemplate.labels. Those are
listed too, CREATED BY the resource that makes them.

A workload reads an object by name when its volumes or its containers' env
name it, and by label when a k8s-sidecar container finds it through the
Kubernetes API (LABEL, LABEL_VALUE, NAMESPACE and RESOURCE), as Grafana's
chart finds its datasources and dashboards. Other programs that read objects
through the API are not seen: 'who-can get secrets' lists who may.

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
			printObjects(cmd.OutOrStdout(), kept, showLabels)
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
	cmd.Flags().BoolVar(&showLabels, "show-labels", false, "add a LABELS column")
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

func printObjects(w io.Writer, objects []rbac.Object, showLabels bool) {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	header := "CLUSTER\tNAMESPACE\tKIND\tNAME\tCREATED BY\tUNIT\tREAD BY"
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
		readers := make([]string, len(o.ReadBy))
		for i, r := range o.ReadBy {
			readers[i] = r.Kind + " " + kit.Dash(r.Namespace) + "/" + r.Name
			if r.Label != "" {
				readers[i] += fmt.Sprintf(" (container %s, by label %s)", r.Container, r.Label)
			}
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s", o.Cluster, kit.Dash(o.Namespace), o.Kind, o.Name,
			kit.Dash(o.CreatedBy), kit.UnitLabel(o.Space, o.Unit), kit.Dash(strings.Join(readers, ", ")))
		if showLabels {
			line += "\t" + kit.Dash(labelPairs(o.Labels))
		}
		fmt.Fprintln(tw, line)
	}
	_ = tw.Flush()
	kit.Fprintln(w, fmt.Sprintf("\n%d object(s): %d created on the cluster by another resource, %d read by no workload in ConfigHub", len(objects), created, unread))
}

// labelPairs is labels as KEY=VALUE, in key order.
func labelPairs(labels map[string]string) string {
	keys := slices.Sorted(maps.Keys(labels))
	for i, k := range keys {
		keys[i] = k + "=" + labels[k]
	}
	return strings.Join(keys, ",")
}
