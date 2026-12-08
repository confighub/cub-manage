// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"strings"

	"github.com/confighub/sdk/managerkit/guardrails"

	"github.com/confighub/cub-manage/internal/autoscale"
	"github.com/confighub/cub-manage/internal/celrule"
)

// The CEL of autoscale-runtime-memory. vet-cel has no quantity type and no let,
// so sizes are parsed from strings here, and a value is bound by mapping a
// one-element list.
var (
	// quantityPattern is a Kubernetes quantity in a form parsed here: a decimal
	// with a binary or decimal suffix. Others, such as exponents, are not checked.
	quantityPattern = `^[0-9]+([.][0-9]+)?([KMGTPE]i|[kMGTPE])?$`
	javaHeapPattern = `^(-Xmx|-XX:MaxHeapSize=)[0-9]+[kKmMgGtT]?$`
	goSizePattern   = `^[0-9]+([.][0-9]+)?(B|KiB|MiB|GiB|TiB)?$`
)

// suffixed is the bytes of the string s, a number with one of the suffixes, each
// of the given multiple, or none.
func suffixed(s string, suffixes [][2]string) string {
	out := "double(" + s + ")"
	for i := len(suffixes) - 1; i >= 0; i-- {
		sfx, mult := suffixes[i][0], suffixes[i][1]
		out = fmt.Sprintf("(%s.endsWith('%s') ? double(%s.substring(0, size(%s) - %d)) * %s : %s)", s, sfx, s, s, len(sfx), mult, out)
	}
	return out
}

var (
	binary = [][2]string{{"Ki", "1024.0"}, {"Mi", "1048576.0"}, {"Gi", "1073741824.0"}, {"Ti", "1099511627776.0"},
		{"Pi", "1125899906842624.0"}, {"Ei", "1152921504606846976.0"}}
	decimal = [][2]string{{"k", "1e3"}, {"M", "1e6"}, {"G", "1e9"}, {"T", "1e12"}, {"P", "1e15"}, {"E", "1e18"}}
	// The two-letter suffixes come first, so Mi is not read as M.
	quantitySuffixes = append(append([][2]string{}, binary...), decimal...)
	javaSuffixes     = [][2]string{{"k", "1024.0"}, {"K", "1024.0"}, {"m", "1048576.0"}, {"M", "1048576.0"},
		{"g", "1073741824.0"}, {"G", "1073741824.0"}, {"t", "1099511627776.0"}, {"T", "1099511627776.0"}}
	goSuffixes = [][2]string{{"KiB", "1024.0"}, {"MiB", "1048576.0"}, {"GiB", "1073741824.0"}, {"TiB", "1099511627776.0"}, {"B", "1.0"}}
)

// envValues are the own values of the container c's environment variable name.
func envValues(name string) string {
	return "c.?env.orValue([]).filter(e, e.?name.orValue('') == '" + name + "' && has(e.value)).map(e, string(e.value))"
}

var (
	runtimeContainers = orEmpty("r.?spec.?template.?spec.?containers")

	// A memory limit is a quantity string, or a number of bytes.
	memoryLimitValue = "c.resources.limits.memory"
	memoryLimit      = "string(" + memoryLimitValue + ")"
	limitIsString    = "type(" + memoryLimitValue + ") == string"
	hasMemoryLimit   = "has(c.resources) && has(c.resources.limits) && 'memory' in c.resources.limits && (" +
		limitIsString + " ? " + memoryLimit + ".matches('" + quantityPattern + "') : type(" + memoryLimitValue + ") in [int, uint, double])"
	memoryLimitB = "(" + limitIsString + " ? " + suffixed(memoryLimit, quantitySuffixes) + " : double(" + memoryLimitValue + "))"

	// javaHeapOptions are the container's heap options in the order the JVM reads
	// them, so the last one is the heap it gets.
	javaHeapOptions = "(" + strings.Join([]string{envValues("JAVA_TOOL_OPTIONS"), envValues("JDK_JAVA_OPTIONS"), envValues("JAVA_OPTS"),
		"c.?command.orValue([]).map(a, string(a))", "c.?args.orValue([]).map(a, string(a))"}, " + ") +
		").join(' ').split(' ').filter(t, t.matches('" + javaHeapPattern + "'))"
	// javaHeap is the heap option, or ''.
	javaHeap = "[" + javaHeapOptions + "].map(o, size(o) == 0 ? '' : o[size(o) - 1])[0]"
	// javaHeapB is the bytes of the heap option h.
	javaHeapB = "[h.startsWith('-Xmx') ? h.substring(4) : h.substring(16)].map(s, " + suffixed("s", javaSuffixes) + ")[0]"

	goMemLimits = envValues(autoscale.EnvGoMemLimit) + ".filter(v, v.matches('" + goSizePattern + "'))"
	goMemLimit  = "[" + goMemLimits + "].map(g, size(g) == 0 ? '' : g[size(g) - 1])[0]"

	javaOverLimit = runtimeContainers + ".filter(c, " + hasMemoryLimit + " && [" + javaHeap + "].exists(h, h != '' && " +
		javaHeapB + fmt.Sprintf(" / %g > ", autoscale.JavaHeapFraction) + memoryLimitB + "))"
	goOverLimit = runtimeContainers + ".filter(c, " + hasMemoryLimit + " && [" + goMemLimit + "].exists(g, g != '' && " +
		suffixed("g", goSuffixes) + " > " + memoryLimitB + "))"

	// celRuntimeMemory fails a container whose process is told it may use more
	// memory than its limit leaves it: a JVM heap over three quarters of the limit,
	// or a GOMEMLIMIT over the limit.
	celRuntimeMemory = javaOverLimit + ".map(c, " + celrule.Failure(celrule.ContainerPath("resources.limits.memory"), celrule.Some("c.resources.limits.memory"),
		"'container ' + c.name + '\\'s memory limit ' + "+memoryLimit+" + ' leaves less than a quarter of it beyond the JVM\\'s heap, ' + "+javaHeap) + ") + " +
		goOverLimit + ".map(c, " + celrule.Failure(celrule.ContainerPath("resources.limits.memory"), celrule.Some("c.resources.limits.memory"),
		"'container ' + c.name + ' sets GOMEMLIMIT ' + "+goMemLimit+" + ', more than its memory limit ' + "+memoryLimit) + ")"
)

var runtimeMemory = guardrails.Check{Control: "CH-1206", Name: "autoscale-runtime-memory", Rule: "autoscale-runtime-memory",
	DisplayName: "Runtimes fit their memory limits",
	Description: "Optional. Warns on a container whose process is told it may use more memory than its limit leaves it: a JVM maximum heap (-Xmx or -XX:MaxHeapSize, in JAVA_TOOL_OPTIONS, JDK_JAVA_OPTIONS, JAVA_OPTS or the command line) over 75% of the memory limit, which leaves too little for the rest of the JVM, or a GOMEMLIMIT over the limit. Such a container is killed when its heap grows, under load, not when it is sized. Fix: raise the limit, or lower the setting; `cub manage autoscale rightsize` keeps them in step.",
	Engine:      guardrails.EngineCEL, Priority: guardrails.PriorityMedium, Optional: true,
	ResourceTypes: celrule.Controllers, Failures: celRuntimeMemory,
	Fix: "cub manage autoscale rightsize"}
