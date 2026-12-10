---
name: autoscale-rightsize
description: 'Rightsize Kubernetes containers in ConfigHub from VerticalPodAutoscaler recommendations with the cub manage autoscale CLI: set each container''s cpu and memory requests (and limits, in proportion) to what its VPA recommends, as reviewed changes, across a fleet. The recommendations are read from ConfigHub, where k8sbot copies each VPA''s status; nothing reads a live cluster. Use for "rightsize our workloads", "apply the VPA recommendations", "we are over-provisioned in prod, cut the requests", "set requests from actual usage", "why is web requesting 2 cores?". Dry-run by default; requires --commit --change-desc. Not for adding a VPA to a workload (use autoscale-edit: ensure-vpa), fixed tiers or explicit values (use workload-harden / cub manage workload set-resources), or rolling out (use release-publish).'
phase: act
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale list *) Bash(cub manage autoscale findings *) Bash(cub manage autoscale rightsize) Bash(cub manage autoscale rightsize *) Bash(cub manage autoscale cost) Bash(cub manage autoscale cost *) Bash(cub unit list *) Bash(cub unit data *)
---

# autoscale-rightsize

Set containers' requests from what their VerticalPodAutoscalers recommend — usage-based rightsizing, as data, dry-run by default.

- **`cub manage autoscale rightsize [--where …] [--cluster C] [--namespace N]`** — for each VPA with a recommendation, set the cpu and memory requests of its target's containers to the recommendation.
  - `--use target` (default) or `--use upperBound` (more headroom).
  - `--resources cpu,memory` (default both) narrows what changes.
  - `--tolerance 10` (percent, the default) leaves a request close to the recommendation as it is, so small drifts do not each make a change.
  - **Limits are left as they are** (`--limits keep`, the default): what a container reserves, and costs, is its requests, and a lower limit buys only OOM kills and throttling. A limit below the new request is raised to it. `--limits ratio` keeps each limit's ratio to its request, as the VPA itself does, and `--limit-factor F` sets every limit to request × F; with either, a memory limit is not lowered below the VPA's upper bound. A container with no limit gets none.
  - Values round **up** to whole millicores and whole Mi, so a request never falls below the recommendation.
  - **Autoscalers measure utilization against the requests.** An HPA or ScaledObject scaling a workload on cpu or memory **utilization** (not an AverageValue) would scale out sooner if the request were lowered (at 70% of 500m it scales at 350m a pod; at 70% of 40m, at 28m), so that resource is **left as it is** and reported. `--include-scaled` sizes it anyway and notes where the autoscaler now scales; retune its target with `set-hpa` in the same change, or move it to an AverageValue target.
  - **Each change is priced**: SAVING/MONTH is the request's difference × the workload's minimum replicas × its region's rates (as `cost` prices, from the Space's `Region` label; `--rates`, `--provider`), and the summary totals it. A resource left for an autoscaler says what sizing it would have saved. Report savings as estimates of reserved capacity, not the bill.
  - **Runtimes told their own size** are read from each container's env and command line, since they do not follow the limits. A JVM with `-Xmx` or `-XX:MaxHeapSize` (in `JAVA_TOOL_OPTIONS`, `JDK_JAVA_OPTIONS`, `JAVA_OPTS` or the command line) keeps a memory limit its heap is at most 75% of, because usage at normal load says nothing of how far the heap grows; the heap itself is reported, not changed (it suggests `-XX:MaxRAMPercentage=75`). `GOMEMLIMIT` keeps its ratio to the memory limit (90% if it had none), and a `GOMAXPROCS` that was the CPU limit rounded up stays so; both are rewritten in the same Revision. A variable set from a ConfigMap or Secret is not seen.
- Each workload Unit's changes are **one Revision**. In a Unit with an upstream (a variant's), the new values are guarded `Override=Upstream`, so a later promotion from the base does not overwrite them — the base's change to those fields is reported as a withheld conflict instead. `--guard` records other reasons.
- A request **held by a guard** the change is not cleared for (any key but `Override`, such as `Owner=SRE`, which records that another team sizes the workload) is not written. It is listed under "Held by guards" with the guard, on the dry run as on the commit, and its saving is not counted.

It edits Units but does not publish them — rolling out is `cub release publish <space>`.

## How the data gets there

Nothing in this flow reads a cluster:

1. A **VPA per workload** in ConfigHub, made with `cub manage autoscale ensure-vpa` (**autoscale-edit**). Its update mode is `Off`: the VPA only recommends, so ConfigHub stays the source of the requests and applies don't fight the VPA.
2. The **VPA recommender** runs on each cluster and writes `status.recommendation`.
3. **k8sbot** with an observe rule for `VerticalPodAutoscaler` (path `status.recommendation`) copies each VPA's status into a Unit of its cluster's observed Space, named `verticalpodautoscaler.<namespace>.<name>`, labeled `ObservedKind: VerticalPodAutoscaler`, and annotated `confighub.com/observed-unit-id` with the Unit that declares the VPA.
4. **`rightsize`** follows that annotation to the VPA's Unit, the VPA's `targetRef` to the workload, and writes the workload's Unit.

If `rightsize` reports nothing to change and no VPAs, check step 3: `cub unit list --where "Labels.ObservedKind = 'VerticalPodAutoscaler'"`.

## When to use

- "Rightsize prod." → `rightsize --environment prod` (preview), then `--commit --change-desc`.
- "Apply the VPA recommendations for web, cpu only." → `rightsize --where "Space.Slug = 'web-prod'" --resources cpu`.
- "Be conservative." → `--use upperBound`.
- "Why does web request 2 cores?" → `rightsize` dry-run for its Space shows the recommendation next to the current request.

## Do not load for

- Adding a VPA, or changing its mode or bounds — **autoscale-edit** (`ensure-vpa`, `set-vpa`).
- Requests from a fixed tier or explicit values — `cub manage workload set-resources` (**workload-harden**).
- Changing the base for every variant — rightsizing is per cluster, by design; edit the base only when every cluster should get the same size.
- Rolling out — **release-publish**.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. The VPAs exist and have recommendations in ConfigHub (above). A VPA reported "has no recommendation yet" needs the recommender to have watched its pods for a while.
3. The user has Edit permission on the workload Units.

## The loop

1. **Preview** (dry-run — the default), scoped:
   ```bash
   cub manage autoscale rightsize --environment prod -o table
   ```
   The table shows each container's request and limit, before → after, and the Unit, marked `(guarded)` when it is a variant's. "Left as they are" lists what was skipped and why: within the tolerance, no recommendation yet, a container the configuration does not have (one injected on the cluster, such as a service-mesh proxy), or a VPA whose target is not in the configuration. "Held by guards" lists the requests a guard keeps as they are, and names the guard.
2. **Review** the changes with the user. Look hard at large cuts to memory requests: memory is not compressible, and a request below what a container needs at its peak gets it evicted or OOM-killed under pressure. `--use upperBound` or `--resources cpu` are the cautious choices. Read the notes under the table and the **Runtime settings** section: a memory limit kept up for a JVM heap, and `GOMEMLIMIT`/`GOMAXPROCS` brought in step, or a `GOMAXPROCS` left as it is because it was chosen rather than following the limit. A resource "Left as it is" because an HPA or ScaledObject scales on its utilization is deliberate: see below.
3. **Commit** with `--commit --change-desc` (summary + the user's request).
4. **Verify**: running `rightsize` again reports 0 requests to change for that scope.
5. **Roll out** separately — hand off to **release-publish**.

## Stop conditions

- A ValidationError attaches (a validating Trigger failed). **Do not bypass** — fix the data or the rule.
- A request is **held by a guard**. The guard is a recorded reason the value is what it is, so leave it: do not rerun with the `--clearance` the output suggests. Report it to the user with the guard, and who to ask (the guard's value, or the change description of the Revision that set it, says why).
- A VPA's update mode is not `Off` and an HPA scales the same workload on cpu or memory (`findings` reports `vpa-hpa-conflict`): fix that first with `set-vpa --mode Off`.

## Tool boundary

Allowed: `rightsize` (dry-run by default; `--commit` with `--change-desc`), the autoscale read commands, `cub unit list/data` to inspect observed Units. Not allowed: `kubectl`, bypassing gates, publishing a Release, editing observed Units (k8sbot owns them).

## References

- `cub manage autoscale rightsize --help`, `… ensure-vpa --help`.
- Companion skills: **autoscale-edit**, **autoscale-findings**, **autoscale-guardrails** (`autoscale-vpa-coverage`, `autoscale-runtime-memory`), **release-publish**, **promote-release**.
