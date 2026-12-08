// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

// The monthly cost of the capacity workloads request: requests × replicas ×
// rates. It is what the requests reserve on the cluster's nodes, not a bill:
// how pods pack onto nodes, discounts and idle nodes are not in it.

import (
	_ "embed"
	"fmt"
	"os"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// The Space labels a workload's rates are chosen by. Region is a standard
// Space label; Provider names the cloud.
const (
	RegionLabel   = "Region"
	ProviderLabel = "Provider"
)

//go:embed rates.yaml
var defaultRates []byte

// Rate is what a unit of capacity costs in one region, in US dollars: a core
// of cpu, a GiB of memory and a GPU per hour, and a GiB of storage per month.
type Rate struct {
	Provider string  `json:"provider"`
	Region   string  `json:"region"`
	CPU      float64 `json:"cpu"`
	Memory   float64 `json:"memory"`
	GPU      float64 `json:"gpu"`
	Storage  float64 `json:"storage"`
}

// RateBook is the rates of every region priced, and the one to use for a
// workload whose region is not given.
type RateBook struct {
	DefaultProvider string  `json:"defaultProvider"`
	DefaultRegion   string  `json:"defaultRegion"`
	HoursPerMonth   float64 `json:"hoursPerMonth"`
	Rates           []Rate  `json:"rates"`
}

// DefaultRateBook is the built-in rates: rounded on-demand list prices.
func DefaultRateBook() *RateBook {
	b, err := parseRateBook(defaultRates)
	if err != nil {
		panic(err)
	}
	return b
}

// LoadRateBook reads rates from a file of the built-in rates' shape.
func LoadRateBook(path string) (*RateBook, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := parseRateBook(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return b, nil
}

func parseRateBook(data []byte) (*RateBook, error) {
	var b RateBook
	if err := yaml.UnmarshalStrict(data, &b); err != nil {
		return nil, err
	}
	if b.HoursPerMonth <= 0 {
		b.HoursPerMonth = 730
	}
	if len(b.Rates) == 0 {
		return nil, fmt.Errorf("no rates")
	}
	if _, ok := b.find(b.DefaultProvider, b.DefaultRegion); !ok {
		return nil, fmt.Errorf("no rates for the default region, %s %s", b.DefaultProvider, b.DefaultRegion)
	}
	return &b, nil
}

func (b *RateBook) find(provider, region string) (Rate, bool) {
	for _, r := range b.Rates {
		if strings.EqualFold(r.Provider, provider) && strings.EqualFold(r.Region, region) {
			return r, true
		}
	}
	return Rate{}, false
}

// For returns the rates of a provider's region; with no region, or one not
// priced, the default region's, and why.
func (b *RateBook) For(provider, region string) (Rate, string) {
	if provider == "" {
		provider = b.DefaultProvider
	}
	if region != "" {
		if r, ok := b.find(provider, region); ok {
			return r, ""
		}
	}
	r, _ := b.find(b.DefaultProvider, b.DefaultRegion)
	if region == "" {
		return r, "no " + RegionLabel + " label: priced at " + r.Provider + " " + r.Region
	}
	return r, fmt.Sprintf("no rates for %s %s: priced at %s %s", provider, region, r.Provider, r.Region)
}

// RatesFor returns the rates of a workload's region, from its Space's labels,
// with provider given when the Space names none.
func (b *RateBook) RatesFor(origin ResourceOrigin, provider string) (Rate, string) {
	if p := origin.SpaceLabels[ProviderLabel]; p != "" {
		provider = p
	}
	return b.For(provider, origin.SpaceLabels[RegionLabel])
}

// PodRequests is what one pod of a workload requests: cores, GiB of memory,
// GPUs, and GiB of storage in its volume claims.
type PodRequests struct {
	CPU     float64 `json:"cpu"`
	Memory  float64 `json:"memoryGiB"`
	GPU     float64 `json:"gpu,omitempty"`
	Storage float64 `json:"storageGiB,omitempty"`
	// Unrequested are the containers requesting no cpu or no memory, which the
	// cost leaves out.
	Unrequested []string `json:"unrequested,omitempty"`
}

const gibibyte = 1 << 30

// RequestsOf adds up a pod's requests. A container with a limit and no request
// requests its limit. GPUs, extended resources, are requested by their limit.
func RequestsOf(w *WorkloadEntity) PodRequests {
	var p PodRequests
	for _, c := range w.Containers {
		cpu, okCPU := requested(c, "cpu")
		mem, okMem := requested(c, "memory")
		if !okCPU || !okMem {
			p.Unrequested = append(p.Unrequested, c.Name)
		}
		p.CPU += float64(cpu.MilliValue()) / 1000
		p.Memory += float64(mem.Value()) / gibibyte
		for _, m := range []map[string]string{c.Limits, c.Requests} {
			if n, ok := gpus(m); ok {
				p.GPU += n
				break
			}
		}
	}
	for _, s := range w.ClaimStorage {
		if q, err := resource.ParseQuantity(s); err == nil {
			p.Storage += float64(q.Value()) / gibibyte
		}
	}
	return p
}

func requested(c Container, r string) (resource.Quantity, bool) {
	s := c.Requests[r]
	if s == "" {
		s = c.Limits[r]
	}
	if s == "" {
		return resource.Quantity{}, false
	}
	q, err := resource.ParseQuantity(s)
	return q, err == nil
}

// gpus counts the GPUs in a requests or limits map: resources named <vendor>/gpu.
func gpus(m map[string]string) (float64, bool) {
	var n float64
	found := false
	for k, v := range m {
		if !strings.HasSuffix(k, "/gpu") {
			continue
		}
		if q, err := resource.ParseQuantity(v); err == nil {
			n += float64(q.Value())
			found = true
		}
	}
	return n, found
}

// Monthly is what a pod's requests cost a month.
func (r Rate) Monthly(p PodRequests, hoursPerMonth float64) float64 {
	return (p.CPU*r.CPU+p.Memory*r.Memory+p.GPU*r.GPU)*hoursPerMonth + p.Storage*r.Storage
}

// ReplicaRange is how many pods a workload runs: its replicas, or between its
// autoscaler's minimum and maximum.
type ReplicaRange struct {
	Min int64 `json:"min"`
	Max int64 `json:"max"`
	// Autoscaler names the HPA or ScaledObject that sets the range, if one does.
	Autoscaler string `json:"autoscaler,omitempty"`
}

// ReplicasOf is a workload's replicas: its autoscaler's bounds, with Kubernetes'
// and KEDA's defaults (an HPA's minimum of 1; a ScaledObject's 0 and 100), or
// spec.replicas, which defaults to 1.
func ReplicasOf(w *WorkloadEntity, autoscalers []*Autoscaler) ReplicaRange {
	for _, a := range autoscalers {
		if !a.Targets(w) {
			continue
		}
		rr := ReplicaRange{Min: 1, Max: 1, Autoscaler: string(a.Kind) + " " + a.Name}
		if a.Kind == KindScaledObject {
			rr.Min, rr.Max = 0, 100
		}
		if a.Min != nil {
			rr.Min = *a.Min
		}
		if a.Max != nil {
			rr.Max = *a.Max
		}
		return rr
	}
	n := int64(1)
	if w.Replicas != nil {
		n = *w.Replicas
	}
	return ReplicaRange{Min: n, Max: n}
}

// Targets reports whether the autoscaler scales the workload. A ScaledObject
// targets a Deployment unless it names another kind.
func (a *Autoscaler) Targets(w *WorkloadEntity) bool {
	kind := a.TargetKind
	if kind == "" && a.Kind == KindScaledObject {
		kind = "Deployment"
	}
	return a.Namespace == w.Namespace && a.TargetName == w.Name && (kind == "" || kind == w.Kind)
}

// WorkloadCost is the monthly cost of a workload's requests.
type WorkloadCost struct {
	Cluster   string       `json:"cluster"`
	Namespace string       `json:"namespace,omitempty"`
	Kind      string       `json:"kind"`
	Name      string       `json:"name"`
	Space     string       `json:"space"`
	Unit      string       `json:"unit"`
	Rate      Rate         `json:"rate"`
	RateNote  string       `json:"rateNote,omitempty"`
	Replicas  ReplicaRange `json:"replicas"`
	Pod       PodRequests  `json:"pod"`
	// Monthly is at the minimum replicas, and MonthlyMax at the maximum.
	Monthly    float64 `json:"monthly"`
	MonthlyMax float64 `json:"monthlyMax"`
}

// CostOf prices a workload on its cluster.
func CostOf(c *ClusterAutoscale, w *WorkloadEntity, book *RateBook, provider string) WorkloadCost {
	rate, note := book.RatesFor(w.Origin, provider)
	pod := RequestsOf(w)
	rr := ReplicasOf(w, c.Autoscalers)
	each := rate.Monthly(pod, book.HoursPerMonth)
	return WorkloadCost{
		Cluster: c.Cluster, Namespace: w.Namespace, Kind: w.Kind, Name: w.Name,
		Space: w.Origin.Space, Unit: w.Origin.UnitSlug, Rate: rate, RateNote: note,
		Replicas: rr, Pod: pod, Monthly: each * float64(rr.Min), MonthlyMax: each * float64(rr.Max),
	}
}

// MonthlySaving is what a change to a request saves a month for each pod; a
// negative saving is a cost. A request that was not set is its limit, as when
// the pod is created, or nothing.
func (ch ResourceChange) MonthlySaving(rate Rate, hoursPerMonth float64) float64 {
	unit := func(s string) float64 {
		if s == "" {
			return 0
		}
		q, err := resource.ParseQuantity(s)
		if err != nil {
			return 0
		}
		if ch.Resource == "cpu" {
			return float64(q.MilliValue()) / 1000
		}
		return float64(q.Value()) / gibibyte
	}
	old := ch.OldRequest
	if old == "" {
		old = ch.OldLimit
	}
	delta := unit(old) - unit(ch.NewRequest)
	switch ch.Resource {
	case "cpu":
		return delta * rate.CPU * hoursPerMonth
	case "memory":
		return delta * rate.Memory * hoursPerMonth
	}
	return 0
}
