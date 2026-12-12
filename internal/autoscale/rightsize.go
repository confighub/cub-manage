// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

import (
	"fmt"
	"math"
	"sort"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// Recommendation is a VerticalPodAutoscaler's recommendation for one container,
// from status.recommendation.containerRecommendations.
type Recommendation struct {
	Container      string            `json:"containerName"`
	Target         map[string]string `json:"target,omitempty"`
	LowerBound     map[string]string `json:"lowerBound,omitempty"`
	UpperBound     map[string]string `json:"upperBound,omitempty"`
	UncappedTarget map[string]string `json:"uncappedTarget,omitempty"`
}

// The recommendations rightsizing can use.
const (
	UseTarget     = "target"
	UseUpperBound = "upperBound"
)

// Pick returns the recommendation's quantities of the given kind.
func (r Recommendation) Pick(use string) map[string]string {
	if use == UseUpperBound {
		return r.UpperBound
	}
	return r.Target
}

// LittleHistorySpread is how many times its target a recommendation's upper bound
// is, at most, before the recommendation is said to rest on little history. The
// recommender widens the upper bound by (1 + 1/days) for the days of usage it has
// seen, so it is about twice the target after a day or less.
const LittleHistorySpread = 2.0

// Spread is the most times its target any resource's upper bound is, and that
// resource; 0 when no resource has both.
func (r Recommendation) Spread() (float64, string) {
	var most float64
	var which string
	for _, res := range []string{"cpu", "memory"} {
		t, ok1 := r.Target[res]
		u, ok2 := r.UpperBound[res]
		if !ok1 || !ok2 {
			continue
		}
		tq, err1 := resource.ParseQuantity(t)
		uq, err2 := resource.ParseQuantity(u)
		if err1 != nil || err2 != nil || scalar(res, tq) <= 0 {
			continue
		}
		if s := scalar(res, uq) / scalar(res, tq); s > most {
			most, which = s, res
		}
	}
	return most, which
}

// ObservedVPA is a VerticalPodAutoscaler's status as copied into ConfigHub: the
// name and namespace it has on its cluster, and its recommendations.
type ObservedVPA struct {
	Name            string
	Namespace       string
	Recommendations []Recommendation
}

// ParseObservedVPA reads an observed VerticalPodAutoscaler: the resource's
// apiVersion, kind and metadata, and whatever of its status was copied.
func ParseObservedVPA(data []byte) (*ObservedVPA, error) {
	var doc struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Status struct {
			Recommendation struct {
				ContainerRecommendations []Recommendation `json:"containerRecommendations"`
			} `json:"recommendation"`
		} `json:"status"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != KindVPA {
		return nil, fmt.Errorf("holds a %s, not a %s", doc.Kind, KindVPA)
	}
	return &ObservedVPA{
		Name: doc.Metadata.Name, Namespace: doc.Metadata.Namespace,
		Recommendations: doc.Status.Recommendation.ContainerRecommendations,
	}, nil
}

// SizeOptions say how recommendations become requests and limits.
type SizeOptions struct {
	// Use is which recommendation to set requests to: UseTarget or UseUpperBound.
	Use string
	// MemoryUse, when set, is which recommendation to set memory requests to,
	// in place of Use: memory is not compressible, so a recommendation resting on
	// little history can be taken from its upper bound for memory alone.
	MemoryUse string
	// Resources are the resources to size: cpu, memory or both.
	Resources []string
	// Tolerance is the fraction a request may differ from the recommendation
	// and be left as it is, so that small drifts do not each make a change.
	Tolerance float64
	// Limits is how the limits follow the new requests: LimitsKeep (the default,
	// when empty), LimitsRatio or LimitsFactor. A container with no limit is
	// given none, whichever it is.
	Limits string
	// LimitFactor, for LimitsFactor, sets each limit to the new request times it.
	LimitFactor float64
	// MemoryHeadroom is the fraction added to the recommended memory: the target is
	// the usage the recommender expects, and memory is not compressible.
	MemoryHeadroom float64
	// MinRequests are the least each resource's request is set to, after headroom.
	MinRequests map[string]resource.Quantity
}

// UseFor is the recommendation a resource's request is set to.
func (o SizeOptions) UseFor(resource string) string {
	if resource == "memory" && o.MemoryUse != "" {
		return o.MemoryUse
	}
	return o.Use
}

// MaxMemoryLimitUse is the most of a kept memory limit a new request may take:
// one closer to its limit leaves no room for a peak, so the limit is raised.
const MaxMemoryLimitUse = 0.8

// raisedMemoryLimit is what a memory limit too close to the new request is raised
// to, and why: what makes the request MaxMemoryLimitUse of it, or the VPA's upper
// bound when that is higher, since the recommender thinks the container may need
// that much. An upper bound over LittleHistorySpread times the target says how
// little usage the recommender has seen rather than what the container may need, so
// it counts for no more than that.
func raisedMemoryLimit(newReq resource.Quantity, rec Recommendation) (limit, note string) {
	const r = "memory"
	byUse := scaled(r, scalar(r, newReq)/MaxMemoryLimitUse)
	limit = format(r, byUse)
	note = fmt.Sprintf("limit raised to %s, so the new request is at most %g%% of it", limit, MaxMemoryLimitUse*100)
	upper, err := roundUp(r, rec.UpperBound[r])
	if err != nil {
		return limit, note
	}
	why := "the VPA's upper bound"
	if target, err := resource.ParseQuantity(rec.Target[r]); err == nil {
		if most := scaled(r, scalar(r, target)*LittleHistorySpread); scalar(r, upper) > scalar(r, most) {
			why = fmt.Sprintf("%g times the VPA's target, as its upper bound, %s, rests on little history", LittleHistorySpread, format(r, upper))
			upper = most
		}
	}
	if scalar(r, upper) > scalar(r, byUse) {
		limit = format(r, upper)
		note = fmt.Sprintf("limit raised to %s, %s", limit, why)
	}
	return limit, note
}

// How limits follow the new requests.
const (
	// LimitsKeep leaves each limit as it is: rightsizing lowers what a container
	// reserves, which its requests decide, and a lower limit buys nothing but OOM
	// kills and throttling. A limit below the new request, a memory limit the new
	// request takes more than MaxMemoryLimitUse of (see raisedMemoryLimit), or one
	// below what a JVM's heap needs, is raised.
	LimitsKeep = "keep"
	// LimitsRatio keeps each limit's ratio to its request, as the VPA itself does.
	LimitsRatio = "ratio"
	// LimitsFactor sets each limit to the request times LimitFactor.
	LimitsFactor = "factor"
)

// ResourceChange is a new request, and limit, for one resource of a container.
type ResourceChange struct {
	Container  string `json:"container"`
	Resource   string `json:"resource"`
	OldRequest string `json:"oldRequest,omitempty"`
	NewRequest string `json:"newRequest"`
	// Recommended is the recommendation the new request was made from, before
	// headroom and minimums.
	Recommended string `json:"recommended,omitempty"`
	OldLimit    string `json:"oldLimit,omitempty"`
	NewLimit    string `json:"newLimit,omitempty"`
	// Note says why the new limit is not what the request alone would make it.
	Note string `json:"note,omitempty"`
}

// Size returns the changes that bring a container's requests to a
// recommendation, with opts' headroom and minimums, and for each resource left
// as it is, why. A JVM with a
// maximum heap keeps a memory limit its heap is at most JavaHeapFraction of:
// usage at normal load says nothing of how far the heap grows.
func Size(c Container, rec Recommendation, opts SizeOptions) (changes []ResourceChange, kept map[string]string, err error) {
	kept = map[string]string{}
	for _, r := range opts.Resources {
		use := opts.UseFor(r)
		want, ok := rec.Pick(use)[r]
		if !ok {
			kept[r] = "no " + use + " recommended"
			continue
		}
		recQ, err := resource.ParseQuantity(want)
		if err != nil {
			return nil, nil, fmt.Errorf("container %s: %s %s: %w", c.Name, use, r, err)
		}
		v := scalar(r, recQ)
		if r == "memory" && opts.MemoryHeadroom > 0 {
			v *= 1 + opts.MemoryHeadroom
		}
		if least, ok := opts.MinRequests[r]; ok && v < scalar(r, least) {
			v = scalar(r, least)
		}
		newReq := parseFormatted(r, format(r, scaled(r, v)))
		oldReqStr, oldLimStr := c.Requests[r], c.Limits[r]
		// A container with a limit and no request is given a request equal to the
		// limit when it is created.
		effectiveReq := oldReqStr
		if effectiveReq == "" {
			effectiveReq = oldLimStr
		}
		var oldReq, oldLim *resource.Quantity
		if effectiveReq != "" {
			q, err := resource.ParseQuantity(effectiveReq)
			if err != nil {
				return nil, nil, fmt.Errorf("container %s: request %s: %w", c.Name, r, err)
			}
			oldReq = &q
		}
		if oldLimStr != "" {
			q, err := resource.ParseQuantity(oldLimStr)
			if err != nil {
				return nil, nil, fmt.Errorf("container %s: limit %s: %w", c.Name, r, err)
			}
			oldLim = &q
		}
		if oldReq != nil && within(scalar(r, *oldReq), scalar(r, newReq), opts.Tolerance) {
			kept[r] = fmt.Sprintf("request %s is within %g%% of %s", effectiveReq, opts.Tolerance*100, format(r, newReq))
			continue
		}
		ch := ResourceChange{Container: c.Name, Resource: r, OldRequest: oldReqStr, NewRequest: format(r, newReq),
			Recommended: format(r, recQ), OldLimit: oldLimStr}
		switch opts.Limits {
		case LimitsFactor:
			ch.NewLimit = format(r, scaled(r, scalar(r, newReq)*opts.LimitFactor))
		case LimitsRatio:
			if oldLim != nil && oldReq != nil && scalar(r, *oldReq) > 0 {
				ratio := scalar(r, *oldLim) / scalar(r, *oldReq)
				ch.NewLimit = format(r, scaled(r, scalar(r, newReq)*ratio))
			}
		default:
			// The limit stays, unless the new request is above it, or for memory takes
			// more of it than MaxMemoryLimitUse.
			switch {
			case oldLim == nil:
			case r == "memory" && scalar(r, newReq) > scalar(r, *oldLim)*MaxMemoryLimitUse:
				ch.NewLimit, ch.Note = raisedMemoryLimit(newReq, rec)
			case scalar(r, newReq) > scalar(r, *oldLim):
				ch.NewLimit = format(r, newReq)
				ch.Note = fmt.Sprintf("limit raised to %s, the new request", ch.NewLimit)
			}
		}
		// A memory limit is not lowered below the VPA's upper bound: memory is not
		// compressible, and the upper bound is how much the recommender thinks the
		// container may need.
		if ub, ok := rec.UpperBound[r]; ok && r == "memory" && ch.NewLimit != "" && oldLim != nil {
			if q, err := roundUp(r, ub); err == nil {
				floor := math.Min(scalar(r, q), scalar(r, *oldLim))
				if scalar(r, parseFormatted(r, ch.NewLimit)) < floor {
					ch.NewLimit = format(r, scaled(r, floor))
					ch.Note = fmt.Sprintf("limit kept at %s, the VPA's upper bound or the old limit, whichever is lower", ch.NewLimit)
				}
			}
		}
		if heap := javaHeapOf(c); r == "memory" && heap != nil && (ch.NewLimit != "" || oldLim != nil) {
			limit := ch.NewLimit
			if limit == "" {
				limit = oldLimStr
			}
			floor := parseFormatted(r, format(r, scaled(r, JavaMemoryFloor(heap.Value))))
			if scalar(r, parseFormatted(r, limit)) < scalar(r, floor) {
				ch.NewLimit = format(r, floor)
				ch.Note = fmt.Sprintf("limit kept at %s, so the JVM's %s heap (%s) is at most %g%% of it", ch.NewLimit, heap.Raw, heap.Source, JavaHeapFraction*100)
			}
		}
		changes = append(changes, ch)
	}
	return changes, kept, nil
}

// NoteFor says what a change to the request the autoscaler measures
// utilization against does to where it scales.
func (s UtilizationScaling) NoteFor(ch ResourceChange) string {
	old := ch.OldRequest
	if old == "" || s.Percent <= 0 {
		return fmt.Sprintf("%s, so where it scales moves with the request", s.Describe())
	}
	at := func(req string) string {
		return format(ch.Resource, scaled(ch.Resource, scalar(ch.Resource, parseFormatted(ch.Resource, req))*float64(s.Percent)/100))
	}
	return fmt.Sprintf("%s, so it now scales out at %s of %s a pod from this container, where it did at %s", s.Describe(), at(ch.NewRequest), ch.Resource, at(old))
}

func javaHeapOf(c Container) *Setting {
	if c.Runtime == nil {
		return nil
	}
	return c.Runtime.JavaHeap
}

// scalar is a quantity in millicores for cpu, and in bytes otherwise.
func scalar(r string, q resource.Quantity) float64 {
	if r == "cpu" {
		return float64(q.MilliValue())
	}
	return float64(q.Value())
}

func scaled(r string, v float64) resource.Quantity {
	if r == "cpu" {
		return *resource.NewMilliQuantity(int64(math.Ceil(v)), resource.DecimalSI)
	}
	return *resource.NewQuantity(int64(math.Ceil(v)), resource.BinarySI)
}

func within(old, new, tolerance float64) bool {
	if old == 0 {
		return new == 0
	}
	return math.Abs(new-old)/old <= tolerance
}

// roundUp parses a recommended quantity and rounds it up to what format writes.
func roundUp(r, s string) (resource.Quantity, error) {
	q, err := resource.ParseQuantity(s)
	if err != nil {
		return q, err
	}
	return parseFormatted(r, format(r, q)), nil
}

func parseFormatted(r, s string) resource.Quantity {
	q := resource.MustParse(s)
	if r != "cpu" {
		q = *resource.NewQuantity(q.Value(), resource.BinarySI)
	}
	return q
}

const mebi = 1 << 20

// format writes a quantity as people write them: cpu in whole millicores, or
// whole cores when it is a whole number of them; memory, and anything else, in
// whole Mi, or Gi when it is a whole number of them. Both round up, so a request
// never falls below what was recommended.
func format(r string, q resource.Quantity) string {
	if r == "cpu" {
		m := q.MilliValue()
		if m%1000 == 0 {
			return fmt.Sprintf("%d", m/1000)
		}
		return fmt.Sprintf("%dm", m)
	}
	mi := (q.Value() + mebi - 1) / mebi
	if mi%1024 == 0 {
		return fmt.Sprintf("%dGi", mi/1024)
	}
	return fmt.Sprintf("%dMi", mi)
}

// SortChanges orders changes by container, then cpu before memory.
func SortChanges(changes []ResourceChange) {
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].Container != changes[j].Container {
			return changes[i].Container < changes[j].Container
		}
		return changes[i].Resource < changes[j].Resource
	})
}
