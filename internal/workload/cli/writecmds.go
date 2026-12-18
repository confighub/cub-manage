// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/confighub/sdk/core/cubapi"
	api "github.com/confighub/sdk/core/function/api"
	"github.com/confighub/sdk/managerkit/write"

	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
)

// newHardenCmd applies the security-context and automount defaults to a workload.
func newHardenCmd() *cobra.Command {
	var output string
	var whereResource string
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "harden <space>/<unit>",
		Short: "Apply pod/container security-context defaults and disable SA-token automount",
		Long: `harden runs the hermetic, idempotent security defaulting functions over a
workload Unit, in one change:

  - set-pod-container-security-context-defaults (runAsNonRoot, runAsUser 1000,
    runAsGroup 3000, fsGroup 2000, seccomp RuntimeDefault; per container
    readOnlyRootFilesystem, no privilege escalation, not privileged, drop ALL)
  - set-automount-service-account-token-false

Both set only what the Unit leaves unset (or holds a placeholder for), so a
value already chosen -- readOnlyRootFilesystem: false for a container that
writes to its filesystem, automountServiceAccountToken: true for one that calls
the Kubernetes API -- is kept. Check that the image runs as 1000:3000, or set
runAsUser/runAsGroup first, since those are filled in when unset.

They change every workload in the Unit. For a Unit that holds more than the one
to harden, --where-resource selects it, as in
--where-resource "ConfigHub.ResourceName = 'kube-system/efs-csi-controller'".

The dry run prints the diff: each path the functions would set, with its value
before and after. The Unit is edited, not published — rolling it out is a
separate 'cub release publish <space>'. Writes with --change-desc; --dry-run previews;
never bypasses ValidationErrors.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ch, err := commit.Change(fmt.Sprintf("harden workload %s", args[0]))
			if err != nil {
				return err
			}
			dryRun := ch.DryRun()
			client, err := cub.Preflight(cmd.Context())
			if err != nil {
				return err
			}
			ref, err := write.ParseUnitRef(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			res, err := cub.InvokeMutations(cmd.Context(), client, []api.FunctionInvocation{
				{FunctionName: "set-pod-container-security-context-defaults"},
				{FunctionName: "set-automount-service-account-token-false"},
			}, resourcesOf(ref, whereResource), ch)
			if err != nil {
				return err
			}
			return write.ReportMutations(cmd, client, "harden", ref.SpaceSlug, dryRun, output, res)
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddWhereResourceFlag(cmd, &whereResource)
	commit.Bind(cmd)
	return cmd
}

// resourceTier maps a named tier to (cpu, memory) requests.
var resourceTiers = map[string]struct{ cpu, memory string }{
	"small":  {"100m", "128Mi"},
	"medium": {"250m", "256Mi"},
	"large":  {"500m", "512Mi"},
}

// newSetResourcesCmd sets container requests/limits via set-container-resources.
func newSetResourcesCmd() *cobra.Command {
	var output, container, tier, cpu, memory string
	var limitFactor int
	var whereResource string
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "set-resources <space>/<unit>",
		Short: "Set container CPU/memory requests and limits (by tier or explicit values)",
		Long: `set-resources runs set-container-resources over a workload Unit, setting cpu and
memory requests and deriving limits as requests × --limit-factor.

Pick a --tier (small=100m/128Mi, medium=250m/256Mi, large=500m/512Mi) or give
explicit --cpu and --memory. --container selects the container by name (default
'*' = all). Operation is 'all' (set unconditionally).

Writes with --change-desc; --dry-run previews; never bypasses ValidationErrors.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if tier != "" {
				t, ok := resourceTiers[tier]
				if !ok {
					return fmt.Errorf("unknown --tier %q (want small | medium | large)", tier)
				}
				cpu, memory = t.cpu, t.memory
			}
			if cpu == "" || memory == "" {
				return fmt.Errorf("provide --tier, or both --cpu and --memory")
			}
			ch, err := commit.Change(fmt.Sprintf("set resources on %s (%s/%s, limit-factor %d)", args[0], cpu, memory, limitFactor))
			if err != nil {
				return err
			}
			dryRun := ch.DryRun()
			client, err := cub.Preflight(cmd.Context())
			if err != nil {
				return err
			}
			ref, err := write.ParseUnitRef(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			resArgs := []api.FunctionArgument{
				{ParameterName: "container-name", Value: container},
				{ParameterName: "operation", Value: "all"},
				{ParameterName: "cpu", Value: cpu},
				{ParameterName: "memory", Value: memory},
				{ParameterName: "limit-factor", Value: limitFactor},
			}
			res, err := cub.InvokeMutation(cmd.Context(), client, "set-container-resources", resArgs, resourcesOf(ref, whereResource), ch)
			if err != nil {
				return err
			}
			return write.ReportMutations(cmd, client, "set-resources", ref.SpaceSlug, dryRun, output, res)
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddWhereResourceFlag(cmd, &whereResource)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&container, "container", "*", "container name to set (default '*' = all)")
	cmd.Flags().StringVar(&tier, "tier", "", "resource tier: small | medium | large")
	cmd.Flags().StringVar(&cpu, "cpu", "", "cpu request quantity (e.g. 250m); overrides --tier")
	cmd.Flags().StringVar(&memory, "memory", "", "memory request quantity (e.g. 256Mi); overrides --tier")
	cmd.Flags().IntVar(&limitFactor, "limit-factor", 2, "limit = request × this factor (0 = no limits)")
	return cmd
}

// newSetProbesCmd adds probe defaults via set-container-probe-defaults.
func newSetProbesCmd() *cobra.Command {
	var output, livenessPath, readinessPath, startupPath string
	var whereResource string
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "set-probes <space>/<unit>",
		Short: "Add liveness/readiness/startup probe defaults to containers missing them",
		Long: `set-probes runs set-container-probe-defaults over a workload Unit, adding HTTP GET
liveness, readiness, and startup probes (on the first container port) to
containers that don't already have them.

Override the probe paths with --liveness-path / --readiness-path / --startup-path
(each defaults to /healthz). Writes with --change-desc; --dry-run previews; never
bypasses ValidationErrors.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ch, err := commit.Change(fmt.Sprintf("add probe defaults to %s", args[0]))
			if err != nil {
				return err
			}
			dryRun := ch.DryRun()
			client, err := cub.Preflight(cmd.Context())
			if err != nil {
				return err
			}
			ref, err := write.ParseUnitRef(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			var fnArgs []api.FunctionArgument
			addArg := func(name, val string) {
				if val != "" {
					fnArgs = append(fnArgs, api.FunctionArgument{ParameterName: name, Value: val})
				}
			}
			addArg("liveness-path", livenessPath)
			addArg("readiness-path", readinessPath)
			addArg("startup-path", startupPath)
			res, err := cub.InvokeMutation(cmd.Context(), client, "set-container-probe-defaults", fnArgs, resourcesOf(ref, whereResource), ch)
			if err != nil {
				return err
			}
			return write.ReportMutations(cmd, client, "set-probes", ref.SpaceSlug, dryRun, output, res)
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddWhereResourceFlag(cmd, &whereResource)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&livenessPath, "liveness-path", "", "HTTP path for the liveness probe (default /healthz)")
	cmd.Flags().StringVar(&readinessPath, "readiness-path", "", "HTTP path for the readiness probe (default /healthz)")
	cmd.Flags().StringVar(&startupPath, "startup-path", "", "HTTP path for the startup probe (default /healthz)")
	return cmd
}

// resourcesOf selects the Unit ref names, narrowed to the resources whereResource selects when it
// is set.
func resourcesOf(ref write.UnitRef, whereResource string) cubapi.Selector {
	sel := ref.Selector()
	sel.WhereResource = whereResource
	return sel
}
