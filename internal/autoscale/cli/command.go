// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

// Package cli is the 'cub manage autoscale' command group.
package cli

import (
	"github.com/spf13/cobra"

	"github.com/confighub/cub-manage/internal/kit"
)

// Domain is this command group's name under 'cub manage'.
const Domain = "autoscale"

// InvocationName is how to spell this command group in a suggestion the user
// can paste back into a shell.
func InvocationName() string { return kit.InvocationName(Domain) }

// NewCommand builds the 'autoscale' command group.
func NewCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   Domain,
		Short: "Autoscaling: HorizontalPodAutoscalers, KEDA ScaledObjects and VerticalPodAutoscalers",
		Long: `autoscale manages Kubernetes autoscaling -- HorizontalPodAutoscalers, KEDA
ScaledObjects and VerticalPodAutoscalers -- across the fleet: inventory, findings
(including a PodDisruptionBudget that blocks every eviction at an autoscaler's
minimum scale, and a VPA and an HPA that chase each other), making an autoscaler
for a workload, edits to an HPA's or VPA's bounds, converting an HPA to a KEDA
ScaledObject, and rightsizing containers' requests from their VPAs'
recommendations.

'convert-keda' runs the convert-hpa-to-keda function in-process rather than on
the server. Authoring the PodDisruptionBudget itself is 'cub manage workload
ensure-pdb'.

` + kit.DomainHelpFooter,
	}
	kit.AddGroups(cmd)
	kit.AddReadCommands(cmd,
		newSnapshotCmd(),
		newListCmd(),
		newFindingsCmd(),
	)
	kit.AddWriteCommands(cmd,
		newEnsureVPACmd(),
		newEnsureHPACmd(),
		newEnsureScaledObjectCmd(),
		newSetHPACmd(),
		newSetVPACmd(),
		newRightsizeCmd(),
		newCostCmd(),
		newConvertCmd(),
		newFleetEditCmd(),
		newGuardrailsCmd(),
	)
	return cmd
}
