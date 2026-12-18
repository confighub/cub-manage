// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

// The commands that make an autoscaler for a workload: a VerticalPodAutoscaler,
// a HorizontalPodAutoscaler or a KEDA ScaledObject, each a Unit of its own beside
// the workload's.

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	goclientnew "github.com/confighub/sdk/core/openapi/goclient-new"
	"github.com/confighub/sdk/managerkit/write"

	"github.com/confighub/cub-manage/internal/autoscale"
	"github.com/confighub/cub-manage/internal/autoscale/snapshot"
	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
)

// unitManagedByLabel marks Units this tool authors.
const unitManagedByLabel = "cub manage autoscale"

// vpaUpdateModes are the update modes a VerticalPodAutoscaler accepts.
var vpaUpdateModes = []string{"Off", "Initial", "Recreate", "InPlaceOrRecreate", "Auto"}

// ensureTarget is the workload an ensure command makes an autoscaler for, and
// where its Unit is.
type ensureTarget struct {
	ref      write.UnitRef
	workload *autoscale.WorkloadEntity
}

// loadEnsureTarget finds the Deployment or StatefulSet in the Unit the argument
// names: the one named --workload, or the only one. A base's Unit is found too,
// since an autoscaler is often added where the workload is defined, to reach its
// variants by promotion.
func loadEnsureTarget(cmd *cobra.Command, arg, workloadName string) (*ensureTarget, error) {
	client, err := cub.Preflight(cmd.Context())
	if err != nil {
		return nil, err
	}
	ref, err := write.ParseUnitRef(cmd.Context(), client, arg)
	if err != nil {
		return nil, err
	}
	snap, err := snapshot.Load(cmd.Context(), client, fmt.Sprintf("SpaceID = '%s' AND Slug = '%s'", ref.SpaceID, ref.UnitSlug))
	if err != nil {
		return nil, err
	}
	var workloads []*autoscale.WorkloadEntity
	for _, c := range autoscale.BuildFleet(snap.Resources) {
		for _, w := range c.Workloads {
			if workloadName == "" || w.Name == workloadName {
				workloads = append(workloads, w)
			}
		}
	}
	switch {
	case len(workloads) == 1:
		return &ensureTarget{ref: ref, workload: workloads[0]}, nil
	case len(workloads) == 0 && workloadName != "":
		return nil, fmt.Errorf("no Deployment or StatefulSet %s in Unit %s/%s", workloadName, ref.SpaceSlug, ref.UnitSlug)
	case len(workloads) == 0:
		return nil, fmt.Errorf("no Deployment or StatefulSet in Unit %s/%s", ref.SpaceSlug, ref.UnitSlug)
	}
	names := make([]string, len(workloads))
	for i, w := range workloads {
		names[i] = w.Kind + "/" + w.Name
	}
	return nil, fmt.Errorf("Unit %s/%s holds %s: name one with --workload", ref.SpaceSlug, ref.UnitSlug, strings.Join(names, ", "))
}

// ensure writes the autoscaler's Unit, <workload>-<suffix>, in the workload's
// Space, creating it or replacing its configuration.
func (t *ensureTarget) ensure(cmd *cobra.Command, command, suffix string, manifest any, output string, commit write.CommitFlags, summary string) error {
	ch, err := commit.Change(summary)
	if err != nil {
		return err
	}
	data, err := yaml.Marshal(manifest)
	if err != nil {
		return err
	}
	client, err := cub.Preflight(cmd.Context())
	if err != nil {
		return err
	}
	slug := t.workload.Name + "-" + suffix
	res := cub.EnsureUnits(cmd.Context(), client, []cub.Creation{{
		SpaceSlug: t.ref.SpaceSlug,
		Unit: goclientnew.Unit{
			Slug:          slug,
			DisplayName:   slug,
			ToolchainType: "Kubernetes/YAML",
			SpaceID:       t.ref.SpaceID,
			Labels:        map[string]string{"managed-by": unitManagedByLabel},
		},
		Data: string(data),
	}}, ch)
	return write.ReportMutations(cmd, client, command, t.ref.SpaceSlug, ch.DryRun(), output, res)
}

// noteReplicas warns that a workload which sets replicas has them reset to that
// count by each apply, so an HPA or ScaledObject's scale does not last.
func (t *ensureTarget) noteReplicas(cmd *cobra.Command) {
	if t.workload.Replicas != nil {
		kit.Fprintln(cmd.ErrOrStderr(), fmt.Sprintf(
			"Note: %s %s sets replicas (%d), which each apply resets the scale to; remove spec.replicas from it once the autoscaler is released.",
			t.workload.Kind, t.workload.Name, *t.workload.Replicas))
	}
}

type objectMeta struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

type crossVersionRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

func (t *ensureTarget) targetRef() crossVersionRef {
	return crossVersionRef{APIVersion: "apps/v1", Kind: t.workload.Kind, Name: t.workload.Name}
}

func (t *ensureTarget) meta(suffix string) objectMeta {
	return objectMeta{Name: t.workload.Name + "-" + suffix, Namespace: t.workload.Namespace}
}

type vpaManifest struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Metadata   objectMeta `json:"metadata"`
	Spec       vpaSpec    `json:"spec"`
}

type vpaSpec struct {
	TargetRef      crossVersionRef    `json:"targetRef"`
	UpdatePolicy   vpaUpdatePolicy    `json:"updatePolicy"`
	ResourcePolicy *vpaResourcePolicy `json:"resourcePolicy,omitempty"`
}

type vpaUpdatePolicy struct {
	UpdateMode string `json:"updateMode"`
}

type vpaResourcePolicy struct {
	ContainerPolicies []vpaContainerPolicy `json:"containerPolicies"`
}

type vpaContainerPolicy struct {
	ContainerName       string            `json:"containerName"`
	ControlledResources []string          `json:"controlledResources,omitempty"`
	MinAllowed          map[string]string `json:"minAllowed,omitempty"`
	MaxAllowed          map[string]string `json:"maxAllowed,omitempty"`
}

// vpaBounds are the flags that bound what a VerticalPodAutoscaler recommends for
// every container, the "*" container policy.
type vpaBounds struct {
	minCPU, minMemory, maxCPU, maxMemory string
	controlled                           []string
}

func (b *vpaBounds) bind(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&b.minCPU, "min-cpu", "", "lowest cpu request to recommend for any container (e.g. 50m)")
	f.StringVar(&b.minMemory, "min-memory", "", "lowest memory request to recommend for any container (e.g. 64Mi)")
	f.StringVar(&b.maxCPU, "max-cpu", "", "highest cpu request to recommend for any container (e.g. 2)")
	f.StringVar(&b.maxMemory, "max-memory", "", "highest memory request to recommend for any container (e.g. 4Gi)")
	f.StringSliceVar(&b.controlled, "controlled-resources", nil, "resources to recommend: cpu, memory or both (default both)")
}

func (b *vpaBounds) policy() *vpaContainerPolicy {
	p := vpaContainerPolicy{ContainerName: "*", ControlledResources: b.controlled}
	p.MinAllowed = quantities(b.minCPU, b.minMemory)
	p.MaxAllowed = quantities(b.maxCPU, b.maxMemory)
	if p.ControlledResources == nil && p.MinAllowed == nil && p.MaxAllowed == nil {
		return nil
	}
	return &p
}

func (b *vpaBounds) validate() error {
	for _, r := range b.controlled {
		if r != "cpu" && r != "memory" {
			return fmt.Errorf("--controlled-resources takes cpu and memory, not %q", r)
		}
	}
	return nil
}

func quantities(cpu, memory string) map[string]string {
	m := map[string]string{}
	if cpu != "" {
		m["cpu"] = cpu
	}
	if memory != "" {
		m["memory"] = memory
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func validMode(mode string) error {
	for _, m := range vpaUpdateModes {
		if m == mode {
			return nil
		}
	}
	return fmt.Errorf("--mode is one of %s, not %q", strings.Join(vpaUpdateModes, ", "), mode)
}

func newEnsureVPACmd() *cobra.Command {
	var output, workloadName, mode string
	var bounds vpaBounds
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "ensure-vpa <space>/<unit>",
		Short: "Make a VerticalPodAutoscaler Unit that recommends a workload's requests",
		Long: `ensure-vpa makes a VerticalPodAutoscaler Unit, <workload>-vpa, for the
Deployment or StatefulSet in a Unit (name it with --workload when the Unit holds
several), in the same Space as the workload. It creates the Unit, or brings an
existing one up to date, so running it again changes nothing.

The update mode is Off unless --mode says otherwise: the VPA only recommends,
and the recommendations reach the configuration with 'rightsize', as reviewed
changes. In any other mode the VPA changes pods' requests on the cluster, which
the next apply of the workload undoes. --min-cpu, --min-memory, --max-cpu and
--max-memory bound what it recommends for every container, and
--controlled-resources limits it to cpu or memory.

Recommendations need the VPA recommender on the cluster, and reach ConfigHub when
k8sbot observes the VPA's status.recommendation. Writes with --change-desc;
--dry-run previews.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validMode(mode); err != nil {
				return err
			}
			if err := bounds.validate(); err != nil {
				return err
			}
			t, err := loadEnsureTarget(cmd, args[0], workloadName)
			if err != nil {
				return err
			}
			manifest := vpaManifest{
				APIVersion: "autoscaling.k8s.io/v1", Kind: autoscale.KindVPA, Metadata: t.meta("vpa"),
				Spec: vpaSpec{TargetRef: t.targetRef(), UpdatePolicy: vpaUpdatePolicy{UpdateMode: mode}},
			}
			if p := bounds.policy(); p != nil {
				manifest.Spec.ResourcePolicy = &vpaResourcePolicy{ContainerPolicies: []vpaContainerPolicy{*p}}
			}
			return t.ensure(cmd, "ensure-vpa", "vpa", manifest, output, commit,
				fmt.Sprintf("ensure VerticalPodAutoscaler for %s %s (updateMode %s)", t.workload.Kind, t.workload.Name, mode))
		},
	}
	kit.AddOutputFlag(cmd, &output)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&workloadName, "workload", "", "the Deployment or StatefulSet, when the Unit holds several")
	cmd.Flags().StringVar(&mode, "mode", "Off", "updateMode: "+strings.Join(vpaUpdateModes, ", "))
	bounds.bind(cmd)
	return cmd
}

type hpaManifest struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Metadata   objectMeta `json:"metadata"`
	Spec       hpaSpec    `json:"spec"`
}

type hpaSpec struct {
	ScaleTargetRef crossVersionRef `json:"scaleTargetRef"`
	MinReplicas    int             `json:"minReplicas"`
	MaxReplicas    int             `json:"maxReplicas"`
	Metrics        []any           `json:"metrics"`
}

type scaledObjectManifest struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   objectMeta       `json:"metadata"`
	Spec       scaledObjectSpec `json:"spec"`
}

type scaledObjectSpec struct {
	ScaleTargetRef  crossVersionRef `json:"scaleTargetRef"`
	MinReplicaCount int             `json:"minReplicaCount"`
	MaxReplicaCount int             `json:"maxReplicaCount"`
	Triggers        []any           `json:"triggers"`
}

// scaleFlags are the replica bounds and utilization targets of an HPA or a
// ScaledObject.
type scaleFlags struct {
	min, max, cpu, memory int
}

func (s *scaleFlags) bind(cmd *cobra.Command, defaultMin int) {
	f := cmd.Flags()
	f.IntVar(&s.min, "min", defaultMin, "fewest replicas")
	f.IntVar(&s.max, "max", 0, "most replicas (required)")
	f.IntVar(&s.cpu, "cpu", 0, "scale on cpu at this average Utilization percent (default 70, unless --memory is given)")
	f.IntVar(&s.memory, "memory", 0, "scale on memory at this average Utilization percent")
	_ = cmd.MarkFlagRequired("max")
}

func (s *scaleFlags) validate(cmd *cobra.Command) error {
	if s.min > s.max {
		return fmt.Errorf("--min (%d) must not exceed --max (%d)", s.min, s.max)
	}
	if !cmd.Flags().Changed("cpu") && !cmd.Flags().Changed("memory") {
		s.cpu = 70
	}
	for name, pct := range map[string]int{"cpu": s.cpu, "memory": s.memory} {
		if cmd.Flags().Changed(name) && (pct < 1 || pct > 100) {
			return fmt.Errorf("--%s is a percentage from 1 to 100, not %d", name, pct)
		}
	}
	return nil
}

// resources are the resources to scale on with their utilization targets, cpu
// first.
func (s *scaleFlags) resources() [][2]any {
	var out [][2]any
	if s.cpu > 0 {
		out = append(out, [2]any{"cpu", s.cpu})
	}
	if s.memory > 0 {
		out = append(out, [2]any{"memory", s.memory})
	}
	return out
}

func newEnsureHPACmd() *cobra.Command {
	var output, workloadName string
	var scale scaleFlags
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "ensure-hpa <space>/<unit>",
		Short: "Make a HorizontalPodAutoscaler Unit that scales a workload",
		Long: `ensure-hpa makes a HorizontalPodAutoscaler (autoscaling/v2) Unit,
<workload>-hpa, for the Deployment or StatefulSet in a Unit (name it with
--workload when the Unit holds several), in the same Space as the workload. It
creates the Unit, or brings an existing one up to date, so running it again
changes nothing.

It scales between --min (default 2) and --max replicas on cpu at --cpu percent
average Utilization (default 70), on memory at --memory, or both. Utilization is
a percentage of the containers' requests, so they must set them. A workload that
sets replicas has its scale reset by each apply: remove spec.replicas from it.
To edit the HPA afterwards use 'set-hpa'. Writes with --change-desc;
--dry-run previews.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := scale.validate(cmd); err != nil {
				return err
			}
			t, err := loadEnsureTarget(cmd, args[0], workloadName)
			if err != nil {
				return err
			}
			var metrics []any
			for _, r := range scale.resources() {
				metrics = append(metrics, map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name":   r[0],
						"target": map[string]any{"type": "Utilization", "averageUtilization": r[1]},
					},
				})
			}
			manifest := hpaManifest{
				APIVersion: "autoscaling/v2", Kind: string(autoscale.KindHPA), Metadata: t.meta("hpa"),
				Spec: hpaSpec{ScaleTargetRef: t.targetRef(), MinReplicas: scale.min, MaxReplicas: scale.max, Metrics: metrics},
			}
			t.noteReplicas(cmd)
			return t.ensure(cmd, "ensure-hpa", "hpa", manifest, output, commit,
				fmt.Sprintf("ensure HorizontalPodAutoscaler for %s %s (%d-%d replicas)", t.workload.Kind, t.workload.Name, scale.min, scale.max))
		},
	}
	kit.AddOutputFlag(cmd, &output)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&workloadName, "workload", "", "the Deployment or StatefulSet, when the Unit holds several")
	scale.bind(cmd, 2)
	return cmd
}

func newEnsureScaledObjectCmd() *cobra.Command {
	var output, workloadName string
	var scale scaleFlags
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "ensure-scaledobject <space>/<unit>",
		Short: "Make a KEDA ScaledObject Unit that scales a workload on cpu or memory",
		Long: `ensure-scaledobject makes a KEDA ScaledObject Unit, <workload>-scaledobject,
for the Deployment or StatefulSet in a Unit (name it with --workload when the
Unit holds several), in the same Space as the workload. It creates the Unit, or
brings an existing one up to date, so running it again changes nothing.

It scales between --min (default 1) and --max replicas with a cpu trigger at
--cpu percent average Utilization (default 70), a memory trigger at --memory, or
both. Add event triggers (queues, schedules, metrics) to the Unit afterwards;
to turn an existing HPA into a ScaledObject use 'convert-keda'. KEDA must be on
the cluster. Writes with --change-desc; --dry-run previews.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := scale.validate(cmd); err != nil {
				return err
			}
			t, err := loadEnsureTarget(cmd, args[0], workloadName)
			if err != nil {
				return err
			}
			var triggers []any
			for _, r := range scale.resources() {
				triggers = append(triggers, map[string]any{
					"type":       r[0],
					"metricType": "Utilization",
					"metadata":   map[string]any{"value": fmt.Sprint(r[1])},
				})
			}
			manifest := scaledObjectManifest{
				APIVersion: "keda.sh/v1alpha1", Kind: string(autoscale.KindScaledObject), Metadata: t.meta("scaledobject"),
				Spec: scaledObjectSpec{ScaleTargetRef: t.targetRef(), MinReplicaCount: scale.min, MaxReplicaCount: scale.max, Triggers: triggers},
			}
			t.noteReplicas(cmd)
			return t.ensure(cmd, "ensure-scaledobject", "scaledobject", manifest, output, commit,
				fmt.Sprintf("ensure ScaledObject for %s %s (%d-%d replicas)", t.workload.Kind, t.workload.Name, scale.min, scale.max))
		},
	}
	kit.AddOutputFlag(cmd, &output)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&workloadName, "workload", "", "the Deployment or StatefulSet, when the Unit holds several")
	scale.bind(cmd, 1)
	return cmd
}
