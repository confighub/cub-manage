// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

// cost: the monthly cost of the capacity workloads request.

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/confighub/sdk/managerkit"

	"github.com/confighub/cub-manage/internal/autoscale"
	"github.com/confighub/cub-manage/internal/autoscale/snapshot"
	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
)

// rateFlags choose the rates workloads are priced at.
type rateFlags struct {
	file     string
	provider string
}

func (f *rateFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.file, "rates", "", "a YAML file of rates to price at in place of the built-in ones, of their shape (see 'cost --help')")
	cmd.Flags().StringVar(&f.provider, "provider", "", "the cloud a Space with no "+autoscale.ProviderLabel+" label runs in (default: the rates' default)")
}

func (f *rateFlags) book() (*autoscale.RateBook, error) {
	if f.file == "" {
		return autoscale.DefaultRateBook(), nil
	}
	return autoscale.LoadRateBook(f.file)
}

// clusterCost is the total of a cluster's workloads.
type clusterCost struct {
	Cluster    string  `json:"cluster"`
	Workloads  int     `json:"workloads"`
	Monthly    float64 `json:"monthly"`
	MonthlyMax float64 `json:"monthlyMax"`
}

type costReport struct {
	Workloads  []autoscale.WorkloadCost `json:"workloads"`
	Clusters   []clusterCost            `json:"clusters"`
	Monthly    float64                  `json:"monthly"`
	MonthlyMax float64                  `json:"monthlyMax"`
	Filter     string                   `json:"filter,omitempty"`
}

func newCostCmd() *cobra.Command {
	var output, clusterFilter, namespaceFilter string
	var filter kit.FilterFlags
	var rates rateFlags
	cmd := &cobra.Command{
		Use:   "cost",
		Short: "Estimate what the capacity workloads request costs a month",
		Long: `cost estimates what each Deployment and StatefulSet's requests cost a month:
the cpu, memory and GPUs its pods request, and the storage of a StatefulSet's
volume claims, times its replicas, at its region's rates. It is the cost of
what the requests reserve, not a bill: how pods pack onto nodes, idle nodes,
discounts and traffic are not in it. Limits do not count, and a container
requesting no cpu or memory adds nothing for it, and is reported.

A workload with an HPA or ScaledObject is priced at its autoscaler's minimum
replicas, with the cost at its maximum beside it; any other at spec.replicas.

Rates are chosen by the workload's Space's labels: Region, such as us-east-1,
and Provider, such as aws or gcp (--provider for Spaces with none). A Space with
no Region, or one not priced, is priced at the default region, and reported.
The built-in rates are rounded on-demand list prices for a few aws and gcp
regions. --rates replaces them with a file of the same shape:

  defaultProvider: aws
  defaultRegion: us-east-1
  hoursPerMonth: 730
  rates:   # US dollars per core-hour, GiB-hour, GPU-hour and GiB-month
  - {provider: aws, region: us-east-1, cpu: 0.031, memory: 0.004, gpu: 0.9, storage: 0.08}

Scope the workloads with --where and the shorthand flags, --cluster and
--namespace. 'rightsize' prices its changes the same way.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			book, err := rates.book()
			if err != nil {
				return err
			}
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
			rep := costOf(snap, book, rates.provider, clusterFilter, namespaceFilter)
			rep.Filter = snap.Filter
			if done, err := managerkit.Render(cmd.OutOrStdout(), output, rep); done || err != nil {
				return err
			}
			printCostReport(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddFilterFlags(cmd, &filter)
	kit.AddClusterFlag(cmd, &clusterFilter)
	kit.AddNamespaceFlag(cmd, &namespaceFilter)
	rates.bind(cmd)
	return cmd
}

func costOf(snap *snapshot.Snapshot, book *autoscale.RateBook, provider, clusterFilter, namespaceFilter string) *costReport {
	rep := &costReport{Workloads: []autoscale.WorkloadCost{}, Clusters: []clusterCost{}}
	for _, name := range sortedKeys(snap.Clusters) {
		c := snap.Clusters[name]
		if clusterFilter != "" && c.Cluster != clusterFilter {
			continue
		}
		total := clusterCost{Cluster: c.Cluster}
		for _, w := range c.Workloads {
			if namespaceFilter != "" && w.Namespace != namespaceFilter {
				continue
			}
			wc := autoscale.CostOf(c, w, book, provider)
			rep.Workloads = append(rep.Workloads, wc)
			total.Workloads++
			total.Monthly += wc.Monthly
			total.MonthlyMax += wc.MonthlyMax
		}
		if total.Workloads == 0 {
			continue
		}
		rep.Clusters = append(rep.Clusters, total)
		rep.Monthly += total.Monthly
		rep.MonthlyMax += total.MonthlyMax
	}
	sort.SliceStable(rep.Workloads, func(i, j int) bool {
		a, b := rep.Workloads[i], rep.Workloads[j]
		if a.Cluster != b.Cluster {
			return a.Cluster < b.Cluster
		}
		if a.Monthly != b.Monthly {
			return a.Monthly > b.Monthly
		}
		return a.Namespace+"/"+a.Name < b.Namespace+"/"+b.Name
	})
	return rep
}

func printCostReport(w io.Writer, rep *costReport) {
	if len(rep.Workloads) == 0 {
		kit.Fprintln(w, "No Deployments or StatefulSets in scope.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tNAMESPACE\tWORKLOAD\tREPLICAS\tCPU/POD\tMEMORY/POD\tMONTHLY\tUNIT")
	for _, c := range rep.Workloads {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", c.Cluster, kit.Dash(c.Namespace), c.Kind+"/"+c.Name,
			replicaRange(c.Replicas), cores(c.Pod.CPU), gib(c.Pod.Memory), dollarRange(c.Monthly, c.MonthlyMax), kit.UnitLabel(c.Space, c.Unit))
	}
	_ = tw.Flush()
	fmt.Fprintln(w)
	var notes []string
	seen := map[string]bool{}
	for _, c := range rep.Workloads {
		if c.RateNote != "" && !seen[c.Space] {
			seen[c.Space] = true
			notes = append(notes, fmt.Sprintf("%s: %s", c.Space, c.RateNote))
		}
		if len(c.Pod.Unrequested) > 0 {
			notes = append(notes, fmt.Sprintf("%s %s/%s: container(s) %s request no cpu or no memory, which is not counted",
				c.Cluster, kit.Dash(c.Namespace), c.Name, strings.Join(c.Pod.Unrequested, ", ")))
		}
	}
	for _, n := range notes {
		fmt.Fprintln(w, n)
	}
	if len(notes) > 0 {
		fmt.Fprintln(w)
	}
	for _, c := range rep.Clusters {
		fmt.Fprintf(w, "%s: %s a month for %d workload(s)\n", c.Cluster, dollarRange(c.Monthly, c.MonthlyMax), c.Workloads)
	}
	kit.Fprintln(w, fmt.Sprintf("Total: %s a month, for what the requests reserve", dollarRange(rep.Monthly, rep.MonthlyMax)))
}

func replicaRange(r autoscale.ReplicaRange) string {
	if r.Min == r.Max {
		return fmt.Sprint(r.Min)
	}
	return fmt.Sprintf("%d-%d", r.Min, r.Max)
}

func cores(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
}

func gib(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".") + "Gi"
}

func dollars(v float64) string {
	return fmt.Sprintf("$%.2f", v)
}

// dollarRange is a cost at the minimum replicas, and at the maximum when it differs.
func dollarRange(min, max float64) string {
	if max-min < 0.005 {
		return dollars(min)
	}
	return dollars(min) + " (" + dollars(max) + " at most)"
}
