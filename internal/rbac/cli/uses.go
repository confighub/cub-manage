// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"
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

func newUsesCmd() *cobra.Command {
	var output, cluster string
	cmd := &cobra.Command{
		Use:   "uses <service account>",
		Short: "List what a ServiceAccount's workloads read through the Kubernetes API",
		Long: `uses lists the workloads that run as a ServiceAccount, on each cluster, and the
Secrets and ConfigMaps their containers are known to read through the Kubernetes
API: what the access granted to it serves. Look before narrowing that access,
since a container that still looks for what it may no longer read gets errors.

A container is known to read objects through the API when it is a k8s-sidecar,
whose settings say what it looks for:
  LOOKS FOR  the kind and label of the objects
  IN         the namespaces it looks in
  SETTING    the container's env var that picks the kinds
  FINDS      the objects ConfigHub holds there, or that a resource it holds
             creates, such as an ExternalSecret; a container can look for a kind
             and find none

What a program reads in its own code is not seen: a workload without such a
container is listed as not known. Secrets and ConfigMaps a pod names in its
volumes and env are left out, since the kubelet reads those and they take no RBAC
access; 'objects' lists them.

SERVICE ACCOUNT is <namespace>/<name>, or ServiceAccount:<namespace>/<name> as
'who-can' prints it.`,
		Example: `  cub manage rbac uses monitoring/prometheus
  cub manage rbac uses ServiceAccount:apps/ci-deployer --cluster prod-us-1/target`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := args[0]
			if !strings.Contains(arg, ":") {
				arg = "ServiceAccount:" + arg
			}
			subject, err := parseSubjectRef(arg)
			if err != nil {
				return err
			}
			if subject.Kind != "ServiceAccount" {
				return fmt.Errorf("uses takes a ServiceAccount, which workloads run as, not a %s", subject.Kind)
			}
			client, err := cub.Preflight(cmd.Context())
			if err != nil {
				return err
			}
			uses, err := snapshot.LoadUses(cmd.Context(), client, subject.Namespace, subject.Name)
			if err != nil {
				return err
			}
			kept := []rbac.Use{}
			for _, u := range uses {
				if cluster == "" || u.Cluster == cluster {
					kept = append(kept, u)
				}
			}
			if done, err := managerkit.Render(cmd.OutOrStdout(), output, kept); done || err != nil {
				return err
			}
			printUses(cmd.OutOrStdout(), kept)
			return nil
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddClusterFlag(cmd, &cluster)
	return cmd
}

func printUses(w io.Writer, uses []rbac.Use) {
	if len(uses) == 0 {
		kit.Fprintln(w, "No workload in ConfigHub runs as it. One that another resource creates on the cluster, such as an operator's, is not seen.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tWORKLOAD UNIT\tCONTAINER\tLOOKS FOR\tIN\tSETTING\tFINDS")
	unknown := map[string]bool{}
	for _, u := range uses {
		looksFor, in := "not known", "-"
		if u.Kind != "" {
			looksFor, in = u.Kind+" "+u.Label, strings.Join(u.Namespaces, ",")
		} else {
			unknown[u.Cluster+" "+u.Workload] = true
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", u.Cluster, kit.UnitLabel(u.Space, u.Unit), kit.Dash(u.Container),
			looksFor, in, kit.Dash(u.Setting), findsLabel(u))
	}
	_ = tw.Flush()
	note := "\nOther reads through the API, in a program's own code, are not seen"
	if len(unknown) > 0 {
		note += fmt.Sprintf(": %d workload(s) say nothing of what they read", len(unknown))
	}
	kit.Fprintln(w, note+".")
}

// findsLabel names the objects a container finds, or, when there are more than groupAbove, counts
// them by namespace.
func findsLabel(u rbac.Use) string {
	if u.Kind == "" {
		return "-"
	}
	if len(u.Finds) == 0 {
		return "none"
	}
	if len(u.Finds) <= groupAbove {
		names := make([]string, len(u.Finds))
		for i, o := range u.Finds {
			names[i] = kit.UnitLabel(o.Namespace, o.Name)
			if o.CreatedBy != "" {
				names[i] += " (created by " + o.CreatedBy + ")"
			}
		}
		return strings.Join(names, ", ")
	}
	var namespaces []string
	for _, o := range u.Finds {
		if !slices.Contains(namespaces, o.Namespace) {
			namespaces = append(namespaces, o.Namespace)
		}
	}
	return fmt.Sprintf("%d objects in %s", len(u.Finds), strings.Join(namespaces, ", "))
}
