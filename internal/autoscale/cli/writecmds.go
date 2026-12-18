// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/confighub/sdk/core/cubapi"
	"github.com/confighub/sdk/managerkit/write"

	"github.com/confighub/cub-manage/internal/autoscale"
	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
)

// newSetHPACmd edits an existing HorizontalPodAutoscaler Unit's replica bounds
// and/or cpu/memory utilization targets.
func newSetHPACmd() *cobra.Command {
	var output string
	var min, max, cpu, memory int
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "set-hpa <space>/<unit>",
		Short: "Edit a HorizontalPodAutoscaler's min/max replicas and cpu/memory targets",
		Long: `set-hpa edits an existing HorizontalPodAutoscaler Unit (autoscaling/v2):

  --min N        set spec.minReplicas
  --max N        set spec.maxReplicas
  --cpu PCT      set a cpu Resource metric at PCT average Utilization
  --memory PCT   set a memory Resource metric at PCT average Utilization

At least one flag is required. --cpu / --memory replace spec.metrics with the
given Resource utilization target(s); --min / --max only touch the replica bounds.
To add an HPA to a workload that has none see 'ensure-hpa'; to convert an HPA to
KEDA, 'convert-keda'. Writes with --change-desc; --dry-run previews; never
bypasses ValidationErrors.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			var parts []string
			if flags.Changed("min") {
				parts = append(parts, fmt.Sprintf(".spec.minReplicas = %d", min))
			}
			if flags.Changed("max") {
				parts = append(parts, fmt.Sprintf(".spec.maxReplicas = %d", max))
			}
			metrics := resourceMetrics(flags.Changed("cpu"), cpu, flags.Changed("memory"), memory)
			if metrics != "" {
				parts = append(parts, ".spec.metrics = "+metrics)
			}
			if len(parts) == 0 {
				return fmt.Errorf("nothing to change: pass at least one of --min, --max, --cpu, --memory")
			}
			if flags.Changed("min") && flags.Changed("max") && min > max {
				return fmt.Errorf("--min (%d) must not exceed --max (%d)", min, max)
			}
			expr := strings.Join(parts, " | ")
			ch, err := commit.Change(fmt.Sprintf("set HPA bounds/targets on %s", args[0]))
			if err != nil {
				return err
			}
			return runYQ(cmd, "set-hpa", args[0], expr, cub.HPAResourceTypes, ch, output)
		},
	}
	kit.AddOutputFlag(cmd, &output)
	commit.Bind(cmd)
	cmd.Flags().IntVar(&min, "min", 0, "spec.minReplicas")
	cmd.Flags().IntVar(&max, "max", 0, "spec.maxReplicas")
	cmd.Flags().IntVar(&cpu, "cpu", 0, "cpu target as average Utilization percent")
	cmd.Flags().IntVar(&memory, "memory", 0, "memory target as average Utilization percent")
	return cmd
}

// resourceMetrics builds a yq array literal of Resource/Utilization metric entries
// for the requested cpu/memory targets, or "" if neither was requested.
func resourceMetrics(hasCPU bool, cpu int, hasMemory bool, memory int) string {
	var entries []string
	if hasCPU {
		entries = append(entries, resourceMetricEntry("cpu", cpu))
	}
	if hasMemory {
		entries = append(entries, resourceMetricEntry("memory", memory))
	}
	if len(entries) == 0 {
		return ""
	}
	return "[" + strings.Join(entries, ", ") + "]"
}

func resourceMetricEntry(name string, pct int) string {
	return fmt.Sprintf(`{"type": "Resource", "resource": {"name": %q, "target": {"type": "Utilization", "averageUtilization": %d}}}`, name, pct)
}

// runYQ resolves the target and applies a set-yq expression to its resources of
// the given types, dry-run or commit.
func runYQ(cmd *cobra.Command, command, target, expr string, types []string, ch cubapi.Change, output string) error {
	client, err := cub.Preflight(cmd.Context())
	if err != nil {
		return err
	}
	ref, err := write.ParseUnitRef(cmd.Context(), client, target)
	if err != nil {
		return err
	}
	res, err := cub.MutateUnitYQ(cmd.Context(), client, expr, cub.WhereResourceTypes(types...), ref.Selector(), ch)
	if err != nil {
		return err
	}
	return write.ReportMutations(cmd, client, command, ref.SpaceSlug, ch.DryRun(), output, res)
}

// newSetVPACmd edits an existing VerticalPodAutoscaler Unit's update mode and the
// bounds of what it recommends.
func newSetVPACmd() *cobra.Command {
	var output, mode string
	var bounds vpaBounds
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "set-vpa <space>/<unit>",
		Short: "Edit a VerticalPodAutoscaler's update mode and recommendation bounds",
		Long: `set-vpa edits an existing VerticalPodAutoscaler Unit:

  --mode MODE                  set spec.updatePolicy.updateMode (Off only recommends)
  --min-cpu, --min-memory      the lowest request to recommend for any container
  --max-cpu, --max-memory      the highest request to recommend for any container
  --controlled-resources LIST  recommend only cpu, only memory, or both

The bounds are those of the "*" container policy, which is added if the VPA has
none; a policy for one container by name is left as it is. At least one flag is
required. To add a VPA to a workload that has none see 'ensure-vpa'. Writes with --change-desc;
--dry-run previews; never bypasses ValidationErrors.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("mode") {
				if err := validMode(mode); err != nil {
					return err
				}
			}
			if err := bounds.validate(); err != nil {
				return err
			}
			expr := setVPAExpression(cmd.Flags().Changed("mode"), mode, bounds)
			if expr == "" {
				return fmt.Errorf("nothing to change: pass at least one of --mode, --min-cpu, --min-memory, --max-cpu, --max-memory, --controlled-resources")
			}
			ch, err := commit.Change(fmt.Sprintf("set VPA mode/bounds on %s", args[0]))
			if err != nil {
				return err
			}
			return runYQ(cmd, "set-vpa", args[0], expr, autoscale.VPAResourceTypes, ch, output)
		},
	}
	kit.AddOutputFlag(cmd, &output)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&mode, "mode", "", "updateMode: "+strings.Join(vpaUpdateModes, ", "))
	bounds.bind(cmd)
	return cmd
}

// setVPAExpression is the set-yq expression for set-vpa's flags, or "" when they
// change nothing.
func setVPAExpression(setMode bool, mode string, b vpaBounds) string {
	var parts []string
	if setMode {
		parts = append(parts, fmt.Sprintf(".spec.updatePolicy.updateMode = %q", mode))
	}
	const all = `(.spec.resourcePolicy.containerPolicies[] | select(.containerName == "*")`
	var policy []string
	for _, q := range []struct{ field, resource, value string }{
		{"minAllowed", "cpu", b.minCPU}, {"minAllowed", "memory", b.minMemory},
		{"maxAllowed", "cpu", b.maxCPU}, {"maxAllowed", "memory", b.maxMemory},
	} {
		if q.value != "" {
			policy = append(policy, fmt.Sprintf("%s | .%s.%s) = %q", all, q.field, q.resource, q.value))
		}
	}
	if len(b.controlled) > 0 {
		quoted := make([]string, len(b.controlled))
		for i, r := range b.controlled {
			quoted[i] = fmt.Sprintf("%q", r)
		}
		policy = append(policy, fmt.Sprintf("%s | .controlledResources) = [%s]", all, strings.Join(quoted, ", ")))
	}
	if len(policy) > 0 {
		parts = append(parts, `.spec.resourcePolicy.containerPolicies |= ((. // []) | `+
			`(select(any_c(.containerName == "*")) // (. + [{"containerName": "*"}])))`)
		parts = append(parts, policy...)
	}
	return strings.Join(parts, " | ")
}
