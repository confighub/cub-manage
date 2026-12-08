// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package autoscale

// Runtime settings that size a process by its own numbers rather than by its
// container's limits: a JVM's maximum heap, and Go's GOMEMLIMIT and GOMAXPROCS.
// A JVM given no heap size, and Go from 1.25 given no GOMAXPROCS, follow the
// limits themselves; given one, they keep it whatever the limit becomes.

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

// The environment variables a JVM reads its options from: the two the JVM itself
// reads, and the one launcher scripts conventionally pass to it.
var javaOptionsEnv = []string{"JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS", "JAVA_OPTS"}

// The Go runtime's environment variables.
const (
	EnvGoMemLimit = "GOMEMLIMIT"
	EnvGoMaxProcs = "GOMAXPROCS"
)

// JavaHeapFraction is the share of a container's memory limit a JVM's maximum
// heap may take: the rest is for metaspace, code, thread stacks and buffers.
// It is the -XX:MaxRAMPercentage commonly given to containerized JVMs.
const JavaHeapFraction = 0.75

// goMemLimitFraction is the share of the memory limit GOMEMLIMIT is set to when
// it had no ratio to keep: what Go's documentation suggests leaving for memory
// the Go runtime does not manage.
const goMemLimitFraction = 0.9

// Runtime is what a container's process is told of its own memory and CPU.
type Runtime struct {
	// JavaHeap is a JVM's maximum heap, from -Xmx or -XX:MaxHeapSize.
	JavaHeap *Setting `json:"javaHeap,omitempty"`
	// GoMemLimit is GOMEMLIMIT, when it is set to a size.
	GoMemLimit *Setting `json:"goMemLimit,omitempty"`
	// GoMaxProcs is GOMAXPROCS.
	GoMaxProcs *Setting `json:"goMaxProcs,omitempty"`
}

// Setting is one runtime setting, as written, and its value: bytes for a size,
// a count for GOMAXPROCS.
type Setting struct {
	// Source is where it is set: an environment variable, or the command line.
	Source string  `json:"source"`
	Raw    string  `json:"raw"`
	Value  float64 `json:"value"`
}

// The Source of a setting on the container's command line.
const sourceCommandLine = "command line"

// parseRuntime reads a container's runtime settings from its environment
// variables' own values, and its command and args. A variable set from a
// ConfigMap or Secret is not seen.
func parseRuntime(cr map[string]any) *Runtime {
	env := map[string]string{}
	for _, e := range asArray(cr["env"]) {
		er, ok := asRecord(e)
		if !ok {
			continue
		}
		name, _ := asString(er["name"])
		if v, ok := er["value"]; ok {
			env[name] = asScalarString(v)
		}
	}
	rt := &Runtime{}
	// The JVM reads JAVA_TOOL_OPTIONS, then JDK_JAVA_OPTIONS, then its command
	// line, and the last heap size given wins.
	for _, name := range javaOptionsEnv {
		if heap := javaHeap(strings.Fields(env[name]), "env "+name); heap != nil {
			rt.JavaHeap = heap
		}
	}
	var cmdline []string
	for _, k := range []string{"command", "args"} {
		for _, a := range asArray(cr[k]) {
			cmdline = append(cmdline, strings.Fields(asScalarString(a))...)
		}
	}
	if heap := javaHeap(cmdline, sourceCommandLine); heap != nil {
		rt.JavaHeap = heap
	}
	if raw, ok := env[EnvGoMemLimit]; ok {
		if v, ok := parseGoSize(raw); ok {
			rt.GoMemLimit = &Setting{Source: "env " + EnvGoMemLimit, Raw: raw, Value: v}
		}
	}
	if raw, ok := env[EnvGoMaxProcs]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			rt.GoMaxProcs = &Setting{Source: "env " + EnvGoMaxProcs, Raw: raw, Value: float64(n)}
		}
	}
	if rt.JavaHeap == nil && rt.GoMemLimit == nil && rt.GoMaxProcs == nil {
		return nil
	}
	return rt
}

// javaHeap is the last maximum heap size among JVM options.
func javaHeap(options []string, source string) *Setting {
	var heap *Setting
	for _, o := range options {
		var size string
		switch {
		case strings.HasPrefix(o, "-Xmx"):
			size = strings.TrimPrefix(o, "-Xmx")
		case strings.HasPrefix(o, "-XX:MaxHeapSize="):
			size = strings.TrimPrefix(o, "-XX:MaxHeapSize=")
		default:
			continue
		}
		if v, ok := parseJavaSize(size); ok {
			heap = &Setting{Source: source, Raw: o, Value: v}
		}
	}
	return heap
}

// parseJavaSize reads a JVM size: bytes, or a number with k, m, g or t, in
// either case, for powers of 1024.
func parseJavaSize(s string) (float64, bool) {
	mult := 1.0
	if s != "" {
		switch s[len(s)-1] {
		case 'k', 'K':
			mult = 1 << 10
		case 'm', 'M':
			mult = 1 << 20
		case 'g', 'G':
			mult = 1 << 30
		case 't', 'T':
			mult = 1 << 40
		}
		if mult != 1 {
			s = s[:len(s)-1]
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return float64(n) * mult, true
}

// parseGoSize reads GOMEMLIMIT: bytes, with an optional B, KiB, MiB, GiB or TiB.
// "off" and anything else unreadable is no limit.
func parseGoSize(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	mult := 1.0
	for _, u := range []struct {
		suffix string
		mult   float64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40}, {"B", 1}} {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSuffix(s, u.suffix), u.mult
			break
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n <= 0 || math.IsInf(n, 0) {
		return 0, false
	}
	return n * mult, true
}

// formatGoSize writes a GOMEMLIMIT in whole MiB, rounded down, so it stays
// under the size it was computed from.
func formatGoSize(bytes float64) string {
	return fmt.Sprintf("%dMiB", int64(math.Floor(bytes/(1<<20))))
}

// JavaMemoryFloor is the least memory limit a JVM with a maximum heap of heap
// bytes needs: the heap, at JavaHeapFraction of the limit.
func JavaMemoryFloor(heap float64) float64 {
	return heap / JavaHeapFraction
}

// RuntimeChange is a runtime setting to bring in step with a container's new
// limits, or, with no New, one to look at, and why.
type RuntimeChange struct {
	Container string `json:"container"`
	// Setting is the environment variable, or the JVM option, such as -Xmx.
	Setting string `json:"setting"`
	Source  string `json:"source"`
	Old     string `json:"old"`
	New     string `json:"new,omitempty"`
	Note    string `json:"note,omitempty"`
}

// RuntimeChanges returns what a container's resource changes mean for its
// runtime settings. GOMEMLIMIT keeps its ratio to the memory limit, and
// GOMAXPROCS, when it was the CPU limit rounded up, stays so. A JVM's heap is
// not rewritten, which is its owners' decision, but reported: Size already keeps
// the memory limit above it.
func RuntimeChanges(c Container, changes []ResourceChange) []RuntimeChange {
	rt := c.Runtime
	if rt == nil {
		return nil
	}
	var out []RuntimeChange
	for _, ch := range changes {
		if ch.NewLimit == "" || ch.NewLimit == ch.OldLimit {
			continue
		}
		newLim := parseFormatted(ch.Resource, ch.NewLimit)
		switch ch.Resource {
		case "memory":
			if s := rt.JavaHeap; s != nil {
				out = append(out, RuntimeChange{Container: c.Name, Setting: "-Xmx", Source: s.Source, Old: s.Raw,
					Note: fmt.Sprintf("the heap stays %s whatever the limit; -XX:MaxRAMPercentage=%g in place of %s would size it from the limit",
						format("memory", *resource.NewQuantity(int64(s.Value), resource.BinarySI)), JavaHeapFraction*100, s.Raw)})
			}
			if s := rt.GoMemLimit; s != nil {
				fraction := goMemLimitFraction
				if ch.OldLimit != "" {
					if old := scalar("memory", parseFormatted("memory", ch.OldLimit)); old > 0 && s.Value/old <= 1 {
						fraction = s.Value / old
					}
				}
				if want := formatGoSize(scalar("memory", newLim) * fraction); want != s.Raw {
					out = append(out, RuntimeChange{Container: c.Name, Setting: EnvGoMemLimit, Source: s.Source, Old: s.Raw, New: want})
				}
			}
		case "cpu":
			if s := rt.GoMaxProcs; s != nil {
				rc := RuntimeChange{Container: c.Name, Setting: EnvGoMaxProcs, Source: s.Source, Old: s.Raw}
				want := strconv.Itoa(cores(newLim))
				if ch.OldLimit == "" || float64(cores(parseFormatted("cpu", ch.OldLimit))) != s.Value {
					rc.Note = fmt.Sprintf("left as it is, since it was not the CPU limit rounded up; the new limit, %s, rounds up to %s", ch.NewLimit, want)
				} else if want != rc.Old {
					rc.New = want
				} else {
					continue
				}
				out = append(out, rc)
			}
		}
	}
	return out
}

// cores is a CPU quantity rounded up to whole cores, and at least one.
func cores(q resource.Quantity) int {
	return max(1, int(math.Ceil(float64(q.MilliValue())/1000)))
}
