// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

// rightsize: containers' requests from their VerticalPodAutoscalers'
// recommendations, which k8sbot copies from each cluster into ConfigHub.

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/confighub/sdk/core/cubapi"
	api "github.com/confighub/sdk/core/function/api"
	goclientnew "github.com/confighub/sdk/core/openapi/goclient-new"
	"github.com/confighub/sdk/managerkit"
	"github.com/confighub/sdk/managerkit/write"

	"github.com/confighub/cub-manage/internal/autoscale"
	"github.com/confighub/cub-manage/internal/autoscale/snapshot"
	"github.com/confighub/cub-manage/internal/cub"
	"github.com/confighub/cub-manage/internal/kit"
)

// observedUnitIDAnnotation names, on an observed Unit, the Unit that declares the
// resource it mirrors.
const observedUnitIDAnnotation = "confighub.com/observed-unit-id"

// observedSpaceIDAnnotation and observedResourceAnnotation name, on an observed Unit, the Space
// of the Unit declaring the resource, and the resource, as "<type> <namespace>/<name>".
const (
	observedSpaceIDAnnotation  = "confighub.com/observed-space-id"
	observedResourceAnnotation = "confighub.com/observed-resource"
)

// variantGuard is recorded on the requests and limits rightsize writes in a Unit
// that has an upstream, so that a promotion from it does not overwrite them.
var variantGuard = goclientnew.GuardStamp{"Override": "Upstream"}

// rightsizeRow is a new request, and limit, for one resource of a container.
type rightsizeRow struct {
	Cluster      string `json:"cluster"`
	Namespace    string `json:"namespace,omitempty"`
	WorkloadKind string `json:"workloadKind"`
	Workload     string `json:"workload"`
	VPA          string `json:"vpa"`
	Space        string `json:"space"`
	Unit         string `json:"unit"`
	Guarded      bool   `json:"guarded,omitempty"`
	autoscale.ResourceChange
	// MonthlySaving is what the new request saves a month at the workload's
	// minimum replicas; negative, what it costs.
	MonthlySaving float64 `json:"monthlySaving"`
	// WithheldBy names, for a change the write did not make or on a dry run would
	// not, the guards on the request it was not cleared for, as KEY=VALUE.
	WithheldBy []string `json:"withheldBy,omitempty"`
}

// runtimeRow is a runtime setting of a container brought in step with its new
// limits, or, with no New, one to look at.
type runtimeRow struct {
	Cluster      string `json:"cluster"`
	Namespace    string `json:"namespace,omitempty"`
	WorkloadKind string `json:"workloadKind"`
	Workload     string `json:"workload"`
	Space        string `json:"space"`
	Unit         string `json:"unit"`
	Guarded      bool   `json:"guarded,omitempty"`
	autoscale.RuntimeChange
}

// rightsizeSkip is a VerticalPodAutoscaler, container or resource left as it is,
// and why.
type rightsizeSkip struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace,omitempty"`
	VPA       string `json:"vpa"`
	Container string `json:"container,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Reason    string `json:"reason"`
	// ForgoneSaving is what sizing the resource would have saved a month, for a
	// resource left as it is because an autoscaler scales on it.
	ForgoneSaving float64 `json:"forgoneSaving,omitempty"`
}

// declaringSpace is a Space declaring observed VPAs, with the labels the filter flags select
// Spaces by and the namespaces of its VPAs.
type declaringSpace struct {
	Space      string            `json:"space"`
	Labels     map[string]string `json:"labels,omitempty"`
	Namespaces []string          `json:"namespaces"`
	VPAs       int               `json:"vpas"`
}

type rightsizeReport struct {
	Changes []rightsizeRow `json:"changes"`
	// MonthlySaving is the changes' saving a month at the minimum replicas.
	MonthlySaving float64 `json:"monthlySaving"`
	// Withheld are the changes a guard on the request kept the write from making,
	// or on a dry run would: the reason the guard records outranks the
	// recommendation until someone clears it.
	Withheld []rightsizeRow  `json:"withheld,omitempty"`
	Runtime  []runtimeRow    `json:"runtime,omitempty"`
	Skipped  []rightsizeSkip `json:"skipped,omitempty"`
	// OutOfScope counts the observed VPAs declared by Units the filter leaves out.
	OutOfScope int `json:"outOfScope,omitempty"`
	// DeclaredIn are the Spaces declaring the observed VPAs, and their namespaces, when the
	// filter leaves out every one of them: what to scope by, since a filter matching nothing
	// says nothing of why.
	DeclaredIn []declaringSpace `json:"declaredIn,omitempty"`
	Filter     string           `json:"filter,omitempty"`
	Result     *write.Report    `json:"result,omitempty"`
}

// unitEdit is the edit of one workload Unit: every container change of every
// workload in it, made in one Revision.
type unitEdit struct {
	unitID  string
	space   string
	unit    string
	variant bool
	rows    []rightsizeRow
	runtime []runtimeRow
}

func newRightsizeCmd() *cobra.Command {
	var output, use, clusterFilter, namespaceFilter string
	var resources []string
	var tolerance int
	var limitFactor float64
	var limits string
	var includeScaled bool
	var rates rateFlags
	var filter kit.FilterFlags
	var commit write.CommitFlags
	cmd := &cobra.Command{
		Use:   "rightsize",
		Short: "Set containers' requests from their VerticalPodAutoscalers' recommendations",
		Long: `rightsize sets the cpu and memory requests of each container a
VerticalPodAutoscaler recommends for, in the workload's Unit, to what it
recommends.

The recommendations are read from ConfigHub, not from the cluster: k8sbot, with
an observe rule for VerticalPodAutoscalers' status.recommendation, copies each
VPA's status into a Unit of its cluster's observed Space, and its annotations
name the Unit that declares the VPA. From that Unit rightsize finds the VPA, its
target, and the target's containers. Make a VPA for a workload with
'ensure-vpa', whose update mode Off leaves the requests to this command.

Requests are set to the recommendation's target, or with --use upperBound to its
upper bound, rounded up to whole millicores and whole Mi. A request within
--tolerance percent of the recommendation is left as it is. --resources
narrows the change to cpu or memory.

Limits are left as they are (--limits keep, the default): what a container
reserves, and costs, is its requests, and a lower limit buys only OOM kills and
throttling. A limit below the new request is raised to it. --limits ratio keeps
each limit's ratio to its request, as the VPA itself does, and --limit-factor
sets every limit to the request times the factor; with either, a memory limit
is not lowered below the VPA's upper bound. A container with no limit is given
none. A container the
workload's configuration does not have, such as one injected on the cluster, is
skipped.

A process told its own size does not follow its limits, so rightsize reads
what each container's process is told, from its environment and command line.
A JVM with a maximum heap (-Xmx or -XX:MaxHeapSize, in JAVA_TOOL_OPTIONS,
JDK_JAVA_OPTIONS, JAVA_OPTS or the command line) keeps a memory limit its heap
is at most 75% of, since usage at normal load says nothing of how far the heap
grows; the heap itself is reported, not changed. A GOMEMLIMIT keeps its ratio to
the memory limit (90% if it had none), and a GOMAXPROCS that was the CPU limit
rounded up stays so. Settings in an environment variable set from a ConfigMap
or Secret are not seen.

An HPA or ScaledObject that scales a workload on cpu or memory utilization
measures it against the requests, so a new request moves the usage at which it
scales: lowering the request of a workload scaled on cpu at 70% makes it scale
out sooner, and raising it later. Such a resource is left as it is, and
reported; --include-scaled sizes it anyway, and reports where it now scales.
Retune the autoscaler's target with it ('set-hpa').

Each change is priced as 'cost' prices workloads: the difference in the
request, at the workload's region's rates, times its replicas, or its
autoscaler's minimum. --rates and --provider choose the rates.

Each Unit's changes are one Revision. In a Unit with an upstream, such as a
variant's, the new values are guarded with Override=Upstream, so a promotion
from its base does not overwrite them; --guard records other reasons instead.
A request held by a guard the change is not cleared for, such as one recording
that another team sizes the workload, is not written: it is reported as held by
guards, on a dry run as on a commit, and its saving is not counted. Clear the
guard only when its reason no longer holds.
Scope the workloads with --where and the shorthand flags, --cluster and
--namespace.

It writes with --change-desc "…"; --dry-run previews it. It never
publishes a Release.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limitFactor > 0 {
				if cmd.Flags().Changed("limits") && limits != autoscale.LimitsFactor {
					return fmt.Errorf("--limit-factor sets the limits from the requests, so it does not go with --limits %s", limits)
				}
				limits = autoscale.LimitsFactor
			}
			if limits != autoscale.LimitsKeep && limits != autoscale.LimitsRatio && limits != autoscale.LimitsFactor {
				return fmt.Errorf("--limits is keep or ratio, or factor with --limit-factor, not %q", limits)
			}
			if limits == autoscale.LimitsFactor && limitFactor == 0 {
				return fmt.Errorf("--limits factor needs --limit-factor")
			}
			opts := autoscale.SizeOptions{Use: use, Resources: resources, Tolerance: float64(tolerance) / 100, Limits: limits, LimitFactor: limitFactor}
			if use != autoscale.UseTarget && use != autoscale.UseUpperBound {
				return fmt.Errorf("--use is %s or %s, not %q", autoscale.UseTarget, autoscale.UseUpperBound, use)
			}
			for _, r := range resources {
				if r != "cpu" && r != "memory" {
					return fmt.Errorf("--resources takes cpu and memory, not %q", r)
				}
			}
			if tolerance < 0 || limitFactor < 0 || (limitFactor > 0 && limitFactor < 1) {
				return fmt.Errorf("--tolerance must not be negative, and --limit-factor is 0 or at least 1")
			}
			book, err := rates.book()
			if err != nil {
				return err
			}
			ch, err := commit.Change("set container requests from VerticalPodAutoscaler recommendations")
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
			rep, edits, err := planRightsize(cmd.Context(), client, snap, opts, includeScaled, pricing{book, rates.provider}, clusterFilter, namespaceFilter)
			if err != nil {
				return err
			}
			rep.Filter = snap.Filter
			var results []*cubapi.Result
			for _, e := range edits {
				res, err := cub.MutateUnitYQ(cmd.Context(), client, e.expression(), cub.WhereResourceTypes(workloadResourceTypes...),
					cubapi.Selector{Where: fmt.Sprintf("UnitID = '%s'", e.unitID)}, e.change(ch, commit))
				if err != nil {
					return err
				}
				results = append(results, res)
			}
			result := write.Summarize("rightsize", "", ch.DryRun(), results...)
			rep.separateWithheld(result)
			if output != managerkit.OutputTable {
				rep.Result = &result
				if done, err := managerkit.Render(cmd.OutOrStdout(), output, rep); done || err != nil {
					return err
				}
			}
			printRightsizeReport(cmd.OutOrStdout(), rep)
			if len(results) > 0 {
				write.ReportOutcome(cmd, "rightsize", "", ch.DryRun(), results...)
			}
			return nil
		},
	}
	kit.AddOutputFlag(cmd, &output)
	kit.AddFilterFlags(cmd, &filter)
	kit.AddClusterFlag(cmd, &clusterFilter)
	kit.AddNamespaceFlag(cmd, &namespaceFilter)
	commit.Bind(cmd)
	cmd.Flags().StringVar(&use, "use", autoscale.UseTarget, "the recommendation to set requests to: target or upperBound")
	cmd.Flags().StringSliceVar(&resources, "resources", []string{"cpu", "memory"}, "the resources to size: cpu, memory or both")
	cmd.Flags().IntVar(&tolerance, "tolerance", 10, "leave a request within this percent of the recommendation as it is")
	cmd.Flags().StringVar(&limits, "limits", autoscale.LimitsKeep, "how limits follow the new requests: keep (leave them, raising one below its request), ratio (keep each limit's ratio to its request), or factor (with --limit-factor)")
	cmd.Flags().Float64Var(&limitFactor, "limit-factor", 0, "set each limit to the request times this factor (implies --limits factor)")
	rates.bind(cmd)
	cmd.Flags().BoolVar(&includeScaled, "include-scaled", false, "also size the requests an HPA or ScaledObject measures utilization against, which moves where it scales")
	return cmd
}

// workloadResourceTypes are the kinds of workload a VerticalPodAutoscaler is
// matched to here, those the autoscale model reads.
var workloadResourceTypes = []string{"apps/v1/Deployment", "apps/v1/StatefulSet"}

// planRightsize matches each observed VerticalPodAutoscaler to its declaration
// in the snapshot and its target, and sizes the target's containers.
// pricing is the rates changes are priced at.
type pricing struct {
	book     *autoscale.RateBook
	provider string
}

// monthly is what a change to a request of a workload saves a month at its
// minimum replicas.
func (p pricing) monthly(c *autoscale.ClusterAutoscale, w *autoscale.WorkloadEntity, ch autoscale.ResourceChange) float64 {
	rate, _ := p.book.RatesFor(w.Origin, p.provider)
	return ch.MonthlySaving(rate, p.book.HoursPerMonth) * float64(autoscale.ReplicasOf(w, c.Autoscalers).Min)
}

func planRightsize(ctx context.Context, client *cubapi.Client, snap *snapshot.Snapshot, opts autoscale.SizeOptions, includeScaled bool, price pricing, clusterFilter, namespaceFilter string) (*rightsizeReport, []*unitEdit, error) {
	type declared struct {
		vpa     *autoscale.VPAEntity
		cluster *autoscale.ClusterAutoscale
	}
	byUnit := map[string][]declared{}
	for _, c := range snap.Clusters {
		if clusterFilter != "" && c.Cluster != clusterFilter {
			continue
		}
		for _, v := range c.VPAs {
			if namespaceFilter != "" && v.Namespace != namespaceFilter {
				continue
			}
			byUnit[v.Origin.UnitID] = append(byUnit[v.Origin.UnitID], declared{v, c})
		}
	}
	observed, err := cubapi.ListUnits(ctx, client, cubapi.NewWhere("Labels.ObservedKind = '"+autoscale.KindVPA+"'"), cubapi.ListOpts{})
	if err != nil {
		return nil, nil, fmt.Errorf("list observed VerticalPodAutoscalers: %w", err)
	}
	rep := &rightsizeReport{Changes: []rightsizeRow{}}
	edits := map[string]*unitEdit{}
	outside := map[string]*declaringSpace{} // by Space ID
	inScope := 0
	leftOut := func(u *goclientnew.Unit) {
		rep.OutOfScope++
		id := u.Annotations[observedSpaceIDAnnotation]
		if id == "" {
			return
		}
		d := outside[id]
		if d == nil {
			d = &declaringSpace{}
			outside[id] = d
		}
		d.VPAs++
		// The annotation is "<type> <namespace>/<name>".
		if _, ref, ok := strings.Cut(u.Annotations[observedResourceAnnotation], " "); ok {
			if ns, _, ok := strings.Cut(ref, "/"); ok && !slices.Contains(d.Namespaces, ns) {
				d.Namespaces = append(d.Namespaces, ns)
			}
		}
	}
	for _, ou := range observed {
		if ou.Unit == nil {
			continue
		}
		decls := byUnit[ou.Unit.Annotations[observedUnitIDAnnotation]]
		if len(decls) == 0 {
			leftOut(ou.Unit)
			continue
		}
		data, err := cubapi.UnitData(ctx, client, ou.Unit.SpaceID, ou.Unit.UnitID)
		if err != nil {
			return nil, nil, fmt.Errorf("read observed Unit %s: %w", ou.Unit.Slug, err)
		}
		obs, err := autoscale.ParseObservedVPA([]byte(data))
		if err != nil {
			return nil, nil, fmt.Errorf("observed Unit %s: %w", ou.Unit.Slug, err)
		}
		var d *declared
		for i := range decls {
			if decls[i].vpa.Name == obs.Name && decls[i].vpa.Namespace == obs.Namespace {
				d = &decls[i]
			}
		}
		if d == nil {
			leftOut(ou.Unit)
			continue
		}
		inScope++
		v, c := d.vpa, d.cluster
		skip := func(container, resource, reason string) *rightsizeSkip {
			rep.Skipped = append(rep.Skipped, rightsizeSkip{Cluster: c.Cluster, Namespace: v.Namespace, VPA: v.Name, Container: container, Resource: resource, Reason: reason})
			return &rep.Skipped[len(rep.Skipped)-1]
		}
		targets := c.Workloads[:0:0]
		for _, w := range c.Workloads {
			if len(autoscale.VPAForWorkload(w, []*autoscale.VPAEntity{v})) > 0 {
				targets = append(targets, w)
			}
		}
		if len(targets) != 1 {
			skip("", "", fmt.Sprintf("its target, %s %s, is not on the cluster's configuration", targetKindLabel(v.TargetKind), v.TargetName))
			continue
		}
		w := targets[0]
		if len(obs.Recommendations) == 0 {
			skip("", "", "it has no recommendation yet")
			continue
		}
		containers := map[string]autoscale.Container{}
		for _, ct := range w.Containers {
			containers[ct.Name] = ct
		}
		for _, rec := range obs.Recommendations {
			ct, ok := containers[rec.Container]
			if !ok {
				skip(rec.Container, "", fmt.Sprintf("%s %s's configuration has no such container", w.Kind, w.Name))
				continue
			}
			scaledOn := autoscale.ScalingOnRequests(w, ct.Name, c.Autoscalers)
			copts := opts
			if !includeScaled && len(scaledOn) > 0 {
				copts.Resources = nil
				for _, r := range opts.Resources {
					if s, ok := scaledOn[r]; ok {
						sk := skip(rec.Container, r, s.Describe()+", so a new request would move where it scales (--include-scaled sizes it anyway)")
						only := opts
						only.Resources = []string{r}
						if would, _, err := autoscale.Size(ct, rec, only); err == nil && len(would) == 1 {
							sk.ForgoneSaving = price.monthly(c, w, would[0])
						}
						continue
					}
					copts.Resources = append(copts.Resources, r)
				}
			}
			changes, kept, err := autoscale.Size(ct, rec, copts)
			if err != nil {
				return nil, nil, fmt.Errorf("%s %s/%s: %w", w.Kind, w.Namespace, w.Name, err)
			}
			for i, ch := range changes {
				if s, ok := scaledOn[ch.Resource]; ok {
					changes[i].Note = joinNotes(ch.Note, s.NoteFor(ch))
				}
			}
			for _, r := range sortedKeys(kept) {
				skip(rec.Container, r, kept[r])
			}
			if len(changes) == 0 {
				continue
			}
			e := edits[w.Origin.UnitID]
			if e == nil {
				meta := snap.Units[w.Origin.UnitID]
				e = &unitEdit{unitID: w.Origin.UnitID, space: w.Origin.Space, unit: w.Origin.UnitSlug, variant: meta.UpstreamRevisionNum > 0}
				edits[w.Origin.UnitID] = e
			}
			for _, change := range changes {
				row := rightsizeRow{
					Cluster: c.Cluster, Namespace: w.Namespace, WorkloadKind: w.Kind, Workload: w.Name, VPA: v.Name,
					Space: w.Origin.Space, Unit: w.Origin.UnitSlug, Guarded: e.variant, ResourceChange: change,
					MonthlySaving: price.monthly(c, w, change),
				}
				e.rows = append(e.rows, row)
				rep.Changes = append(rep.Changes, row)
				rep.MonthlySaving += row.MonthlySaving
			}
			for _, rc := range autoscale.RuntimeChanges(ct, changes) {
				row := runtimeRow{
					Cluster: c.Cluster, Namespace: w.Namespace, WorkloadKind: w.Kind, Workload: w.Name,
					Space: w.Origin.Space, Unit: w.Origin.UnitSlug, Guarded: e.variant && rc.New != "", RuntimeChange: rc,
				}
				if rc.New != "" {
					e.runtime = append(e.runtime, row)
				}
				rep.Runtime = append(rep.Runtime, row)
			}
		}
	}
	sort.SliceStable(rep.Changes, func(i, j int) bool {
		a, b := rep.Changes[i], rep.Changes[j]
		for _, p := range [][2]string{{a.Cluster, b.Cluster}, {a.Namespace, b.Namespace}, {a.Workload, b.Workload}, {a.Container, b.Container}, {a.Resource, b.Resource}} {
			if p[0] != p[1] {
				return p[0] < p[1]
			}
		}
		return false
	})
	if inScope == 0 && len(outside) > 0 {
		spaces, err := cubapi.ListSpaces(ctx, client, cubapi.Where{}.InStrings("SpaceID", sortedKeys(outside)),
			cubapi.ListOpts{Select: "SpaceID,Slug,Labels"})
		if err != nil {
			return nil, nil, fmt.Errorf("list the Spaces declaring VerticalPodAutoscalers: %w", err)
		}
		for _, es := range spaces {
			if es.Space == nil {
				continue
			}
			d := outside[es.Space.SpaceID.String()]
			d.Space, d.Labels = es.Space.Slug, es.Space.Labels
			slices.Sort(d.Namespaces)
			rep.DeclaredIn = append(rep.DeclaredIn, *d)
		}
		sort.Slice(rep.DeclaredIn, func(i, j int) bool { return rep.DeclaredIn[i].Space < rep.DeclaredIn[j].Space })
	}
	out := make([]*unitEdit, 0, len(edits))
	for _, id := range sortedKeys(edits) {
		out = append(out, edits[id])
	}
	return rep, out, nil
}

// separateWithheld moves out of Changes, into Withheld, each change whose request
// the write withheld, or on a dry run would, because of a guard its clearance did
// not cover, and takes its saving out of MonthlySaving. The plan cannot tell: a
// guard is on the Unit's paths, and only the write reads them.
func (rep *rightsizeReport) separateWithheld(result write.Report) {
	guards := map[string][]string{}
	for _, o := range result.Outcomes {
		for _, c := range o.Withheld {
			if c.Resource == nil || len(c.Guards) == 0 && c.Guard == nil {
				continue
			}
			list := c.Guards
			if len(list) == 0 {
				list = []goclientnew.WithheldGuard{*c.Guard}
			}
			key := withheldKey(o.Space, o.Unit, c.Resource.ResourceName, c.Path)
			for _, g := range list {
				if g.Value == "" {
					guards[key] = append(guards[key], g.Key)
				} else {
					guards[key] = append(guards[key], g.Key+"="+g.Value)
				}
			}
		}
	}
	if len(guards) == 0 {
		return
	}
	kept := rep.Changes[:0]
	for _, r := range rep.Changes {
		name := r.Workload
		if r.Namespace != "" {
			name = r.Namespace + "/" + r.Workload
		}
		path := fmt.Sprintf("spec.template.spec.containers.?name=%s.resources.requests.%s", r.Container, r.Resource)
		if g := guards[withheldKey(r.Space, r.Unit, name, path)]; len(g) > 0 {
			r.WithheldBy = g
			rep.Withheld = append(rep.Withheld, r)
			rep.MonthlySaving -= r.MonthlySaving
			continue
		}
		kept = append(kept, r)
	}
	rep.Changes = kept
}

func withheldKey(space, unit, resource, path string) string {
	return space + "\x00" + unit + "\x00" + resource + "\x00" + path
}

// expression is the set-yq expression for the Unit's changes.
func (e *unitEdit) expression() string {
	var parts []string
	for _, r := range e.rows {
		sel := fmt.Sprintf(`select(.kind == %q and .metadata.name == %q)`, r.WorkloadKind, r.Workload)
		container := fmt.Sprintf(`%s | .spec.template.spec.containers[] | select(.name == %q) | .resources`, sel, r.Container)
		parts = append(parts, fmt.Sprintf(`(%s.requests.%s) = %q`, container, r.Resource, r.NewRequest))
		if r.NewLimit != "" {
			parts = append(parts, fmt.Sprintf(`(%s.limits.%s) = %q`, container, r.Resource, r.NewLimit))
		}
	}
	for _, r := range e.runtime {
		sel := fmt.Sprintf(`select(.kind == %q and .metadata.name == %q)`, r.WorkloadKind, r.Workload)
		parts = append(parts, fmt.Sprintf(`(%s | .spec.template.spec.containers[] | select(.name == %q) | .env[] | select(.name == %q) | .value) = %q`,
			sel, r.Container, r.Setting, r.New))
	}
	return strings.Join(parts, " | ")
}

// change is the Change to write the Unit with: in a Unit with an upstream, guarded
// with Override=Upstream unless --guard named the reasons.
func (e *unitEdit) change(ch cubapi.Change, commit write.CommitFlags) cubapi.Change {
	if !e.variant || len(commit.Guards) > 0 {
		return ch
	}
	ch.Guards = variantGuard
	ch.Clearance = append(append(goclientnew.Clearance{}, ch.Clearance...), goclientnew.ClearanceRequirement{
		Key: "Override", Operator: string(api.ClearanceOperatorIn), Values: []string{"Upstream"},
	})
	return ch
}

func printRightsizeReport(w io.Writer, rep *rightsizeReport) {
	if len(rep.Changes) > 0 {
		printRightsizeChanges(w, rep.Changes)
		for _, r := range rep.Changes {
			if r.Note != "" {
				fmt.Fprintf(w, "%s %s/%s container %s %s: %s\n", r.Cluster, kit.Dash(r.Namespace), r.Workload, r.Container, r.Resource, r.Note)
			}
		}
		if slices.ContainsFunc(rep.Changes, func(r rightsizeRow) bool { return r.Note != "" }) {
			fmt.Fprintln(w)
		}
	}
	if len(rep.Withheld) > 0 {
		fmt.Fprintln(w, "Held by guards, so left as they are (the guard records why the value is what it is):")
		for _, r := range rep.Withheld {
			fmt.Fprintf(w, "  %s %s/%s container %s %s: %s, not %s, guarded by %s\n", r.Cluster, kit.Dash(r.Namespace), r.Workload,
				r.Container, r.Resource, r.OldRequest, r.NewRequest, strings.Join(r.WithheldBy, ", "))
		}
		fmt.Fprintln(w)
	}
	if len(rep.Runtime) > 0 {
		fmt.Fprintln(w, "Runtime settings:")
		for _, r := range rep.Runtime {
			what := fmt.Sprintf("%s %s/%s container %s %s (%s)", r.Cluster, kit.Dash(r.Namespace), r.Workload, r.Container, r.Old, r.Source)
			if r.New != "" {
				fmt.Fprintf(w, "  %s → %s=%s\n", what, r.Setting, r.New)
			} else {
				fmt.Fprintf(w, "  %s: %s\n", what, r.Note)
			}
		}
		fmt.Fprintln(w)
	}
	if len(rep.Skipped) > 0 {
		fmt.Fprintln(w, "Left as they are:")
		for _, s := range rep.Skipped {
			what := s.Cluster + " " + kit.Dash(s.Namespace) + "/" + s.VPA
			if s.Container != "" {
				what += " container " + s.Container
			}
			if s.Resource != "" {
				what += " " + s.Resource
			}
			reason := s.Reason
			if s.ForgoneSaving > 0.005 {
				reason += fmt.Sprintf("; sizing it would save %s a month", dollars(s.ForgoneSaving))
			}
			fmt.Fprintf(w, "  %s: %s\n", what, reason)
		}
		fmt.Fprintln(w)
	}
	summary := fmt.Sprintf("%d request(s) to change", len(rep.Changes))
	switch {
	case len(rep.Changes) == 0:
	case rep.MonthlySaving < -0.005:
		summary += fmt.Sprintf(", costing %s more a month at the minimum replicas", dollars(-rep.MonthlySaving))
	default:
		summary += fmt.Sprintf(", saving %s a month at the minimum replicas", dollars(rep.MonthlySaving))
	}
	if len(rep.Withheld) > 0 {
		summary += fmt.Sprintf("; %d held by guards", len(rep.Withheld))
	}
	if rep.OutOfScope > 0 {
		summary += fmt.Sprintf("; %d observed VerticalPodAutoscaler(s) outside the filter", rep.OutOfScope)
	}
	kit.Fprintln(w, summary)
	if len(rep.DeclaredIn) > 0 {
		kit.Fprintln(w, "\nThe filter leaves out every one. They are declared in these Spaces, which --where and the label\nflags select by their labels, and --namespace by the namespace:")
		for _, d := range rep.DeclaredIn {
			kit.Fprintln(w, fmt.Sprintf("  %s (%s): %d in namespace %s", d.Space, labelList(d.Labels), d.VPAs, strings.Join(d.Namespaces, ", ")))
		}
	}
}

// printRightsizeChanges prints the changes a table per cluster, namespace and Space, which would
// otherwise repeat on every row and take most of its width.
func printRightsizeChanges(w io.Writer, changes []rightsizeRow) {
	type group struct{ cluster, namespace, space string }
	var groups []group
	rows := map[group][]rightsizeRow{}
	for _, r := range changes {
		g := group{r.Cluster, r.Namespace, r.Space}
		if _, ok := rows[g]; !ok {
			groups = append(groups, g)
		}
		rows[g] = append(rows[g], r)
	}
	for _, g := range groups {
		rs := rows[g]
		heading := fmt.Sprintf("%s, namespace %s, Space %s", g.cluster, kit.Dash(g.namespace), g.space)
		allGuarded := !slices.ContainsFunc(rs, func(r rightsizeRow) bool { return !r.Guarded })
		if allGuarded {
			heading += " (a variant: the new values are guarded Override=Upstream)"
		}
		fmt.Fprintln(w, heading+":")
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "  WORKLOAD\tCONTAINER\tRESOURCE\tREQUEST\tLIMIT\tSAVING/MONTH\tUNIT")
		for _, r := range rs {
			workload := r.Workload
			if r.WorkloadKind != "Deployment" {
				workload = r.WorkloadKind + "/" + r.Workload
			}
			unit := r.Unit
			if r.Guarded && !allGuarded {
				unit += " (guarded)"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", workload, r.Container, r.Resource,
				fromTo(r.OldRequest, r.NewRequest), fromTo(r.OldLimit, r.NewLimit), saving(r.MonthlySaving), unit)
		}
		_ = tw.Flush()
		fmt.Fprintln(w)
	}
}

// labelList is a Space's labels as KEY=VALUE, in key order.
func labelList(labels map[string]string) string {
	if len(labels) == 0 {
		return "no labels"
	}
	keys := slices.Sorted(maps.Keys(labels))
	for i, k := range keys {
		keys[i] = k + "=" + labels[k]
	}
	return strings.Join(keys, ", ")
}

// saving is a monthly saving, negative for a cost.
func saving(v float64) string {
	if v < -0.005 {
		return "-" + dollars(-v)
	}
	return dollars(v)
}

func joinNotes(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

func fromTo(from, to string) string {
	switch {
	case to == "" && from == "":
		return "-"
	case to == "":
		return from
	case from == "":
		return "(none) → " + to
	}
	return from + " → " + to
}

func targetKindLabel(kind string) string {
	if kind == "" {
		return "workload"
	}
	return kind
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
