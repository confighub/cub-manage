---
name: autoscale-rightsize
description: 'Set containers'' cpu and memory requests from their VPAs'' recommendations, which ConfigHub records from the clusters. Use for "rightsize", "apply the VPA recommendations", "we''re over-provisioned". Not for adding a VPA (autoscale-edit) or fixed sizes (workload-harden).'
phase: act
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale list *) Bash(cub manage autoscale findings *) Bash(cub manage autoscale rightsize) Bash(cub manage autoscale rightsize *) Bash(cub manage autoscale cost) Bash(cub manage autoscale cost *) Bash(cub unit list *) Bash(cub unit data *) Bash(cub unit get *)
---

# autoscale-rightsize

Set containers' requests from what their VerticalPodAutoscalers recommend — usage-based rightsizing, as data. `--dry-run` previews; a write needs `--change-desc`.

- **`cub manage autoscale rightsize [--where …] [--cluster C] [--namespace N]`** — for each VPA with a recommendation, set the cpu and memory requests of its target's containers to the recommendation. With no scope it covers every cluster, each from its own VPAs, in one command.
  - **Scope** with `--cluster` (a cluster's name, or the Space holding its Target), `--namespace`, and the label flags (`--environment`, `--region`, …) or `--where`, which select Spaces by their labels exactly as they are written: `cub space list` shows them. When a scope leaves out every VPA, the output lists the Spaces that declare them, with their labels and namespaces, so correct the scope from that rather than guessing.
  - `--use target` (default) or `--use upperBound` (more headroom). `--memory-use upperBound` sizes memory alone from the upper bound and leaves cpu at `--use`'s.
  - **Memory gets headroom**: the target is the usage the recommender expects, and memory is not compressible, so memory requests are the target plus `--memory-headroom` percent (20 by default; none when memory is sized from the upper bound, which has its margin already). CPU requests are the target.
  - **Minimums**: no request is set below `--min-cpu` (10m) or `--min-memory` (64Mi). The RECOMMENDED column shows the VPA's value next to the request made from it, and the first line of the output says the headroom and minimums used.
  - `--resources cpu,memory` (default both) narrows what changes.
  - `--tolerance 10` (percent, the default) leaves a request close to the new request (after headroom and minimums) as it is, so small drifts do not each make a change.
  - **Limits are left as they are** (`--limits keep`, the default): what a container reserves, and costs, is its requests, and a lower limit buys only OOM kills and throttling. A limit below the new request is raised to it, and a memory limit the new request would take more than 80% of is raised so that it takes 80%, or to the VPA's upper bound when that is higher (at most twice the target, since a higher one rests on little history), with a note under the table. The summary counts the limits raised. `--limits ratio` keeps each limit's ratio to its request, as the VPA itself does, and `--limit-factor F` sets every limit to request × F; with either, a memory limit is not lowered below the VPA's upper bound. A container with no limit gets none.
  - Values round **up** to whole millicores and whole Mi, so a request never falls below the recommendation.
  - **Autoscalers measure utilization against the requests.** An HPA or ScaledObject scaling a workload on cpu or memory **utilization** (not an AverageValue) would scale out sooner if the request were lowered (at 70% of 500m it scales at 350m a pod; at 70% of 40m, at 28m), so that resource is **left as it is** and reported. `--include-scaled` sizes it anyway and notes where the autoscaler now scales; retune its target with `set-hpa` in the same change, or move it to an AverageValue target.
  - **Each change is priced**: SAVING/MONTH is the request's difference × the workload's minimum replicas × its region's rates (as `cost` prices, from the Space's `Region` label; `--rates`, `--provider`), and the summary totals it. A resource left for an autoscaler says what sizing it would have saved. Report savings as estimates of reserved capacity, not the bill.
  - **Runtimes told their own size** are read from each container's env and command line, since they do not follow the limits. A JVM with `-Xmx` or `-XX:MaxHeapSize` (in `JAVA_TOOL_OPTIONS`, `JDK_JAVA_OPTIONS`, `JAVA_OPTS` or the command line) keeps a memory limit its heap is at most 75% of, because usage at normal load says nothing of how far the heap grows; the heap itself is reported, not changed (it suggests `-XX:MaxRAMPercentage=75`). `GOMEMLIMIT` keeps its ratio to the memory limit (90% if it had none), and a `GOMAXPROCS` that was the CPU limit rounded up stays so; both are rewritten in the same Revision. A variable set from a ConfigMap or Secret is not seen.
- Each workload Unit's changes are **one Revision**. In a Unit with an upstream (a variant's), the new values are guarded `Override=Upstream`, so a later promotion from the base does not overwrite them — the base's change to those fields is reported as a withheld conflict instead. `--guard` records other reasons.
- A request **held by a guard** the change is not cleared for (any key but `Override`, such as `Owner=SRE`, which records that another team sizes the workload) is not written. It is listed under "Held by guards" with the guard, on the dry run as on the commit, and its saving is not counted.
- **How much history the recommendations rest on**: the recommender widens its upper bound while it has seen little usage, to about twice the target after a day. Changed containers whose upper bound is more than twice their target are listed under "Resting on little history", by the resource it is true of, cpu or memory, and the summary counts them. A container listed for cpu says nothing against its memory recommendation.

It edits Units but does not publish them — rolling out is `cub release publish <space>`.

## How the data gets there

Nothing in this flow reads a cluster:

1. A **VPA per workload** in ConfigHub, made with `cub manage autoscale ensure-vpa` (**autoscale-edit**). Its update mode is `Off`: the VPA only recommends, so ConfigHub stays the source of the requests and applies don't fight the VPA.
2. The **VPA recommender** runs on each cluster and writes `status.recommendation`.
3. **k8sbot** with an observe rule for `VerticalPodAutoscaler` (path `status.recommendation`) copies each VPA's status into a Unit of its cluster's observed Space, named `verticalpodautoscaler.<namespace>.<name>`, labeled `ObservedKind: VerticalPodAutoscaler`, and annotated `confighub.com/observed-unit-id` with the Unit that declares the VPA.
4. **`rightsize`** follows that annotation to the VPA's Unit, the VPA's `targetRef` to the workload, and writes the workload's Unit.

If `rightsize` reports nothing to change and no VPAs, check step 3: `cub unit list --where "Labels.ObservedKind = 'VerticalPodAutoscaler'"`.

## When to use

- "Rightsize prod." → `rightsize --environment <the Spaces' Environment label> --dry-run`, then the same with `--change-desc` instead of `--dry-run`.
- "Apply the VPA recommendations for web, cpu only." → `rightsize --where "Space.Slug = 'web-prod'" --resources cpu`.
- "Be conservative." → `--memory-use upperBound`: memory is what a short request gets killed for. `--use upperBound` if they mean cpu too.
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

1. **Preview**, scoped:
   ```bash
   cub manage autoscale rightsize --cluster prod-east --dry-run
   ```
   A table per cluster, namespace and Space shows each container's request and limit, before → after, and its Unit; the heading says when the new values are guarded because the Space is a variant. "Left as they are" lists what was skipped and why: within the tolerance, no recommendation yet, a container the configuration does not have (one injected on the cluster, such as a service-mesh proxy), or a VPA whose target is not in the configuration. "Held by guards" lists the requests a guard keeps as they are, and names the guard.
2. **Review** the changes with the user. Tell them the memory headroom and minimums used (the output's first line), and how much history the recommendations rest on ("Resting on little history"): recommendations from a day of usage miss weekly peaks, so say so, and offer to check again later or, where memory is listed, to size memory from the upper bound with `--memory-use upperBound`. Sizing cpu from the upper bound as well (`--use upperBound`) reserves cpu the containers have not been seen to use; CPU is compressible, so a short cpu request is throttled, not killed. Say which limits were raised, from the LIMIT column and the notes. Look hard at large cuts to memory requests: memory is not compressible, and a request below what a container needs at its peak gets it evicted or OOM-killed under pressure. `--memory-use upperBound` or `--resources cpu` are the cautious choices. Read the notes under the table and the **Runtime settings** section: a memory limit kept up for a JVM heap, and `GOMEMLIMIT`/`GOMAXPROCS` brought in step, or a `GOMAXPROCS` left as it is because it was chosen rather than following the limit. A resource "Left as it is" because an HPA or ScaledObject scales on its utilization is deliberate: see below.
3. **Write** by running it again with `--change-desc` (summary + the user's request) in place of `--dry-run`. It ends by counting the Units changed; the changes are the table above.
4. **Verify**: running `rightsize` again reports 0 requests to change for that scope.
5. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
6. **Roll out** separately — hand off to **release-publish**.

## Stop conditions

- A ValidationError attaches (a validating Trigger failed). **Do not bypass** — fix the data or the rule.
- A request is **held by a guard**. The guard is a recorded reason the value is what it is, so leave it: do not rerun with the `--clearance` the output suggests. Report it to the user with the guard, and who to ask (the guard's value, or the change description of the Revision that set it, says why).
- A VPA's update mode is not `Off` and an HPA scales the same workload on cpu or memory (`findings` reports `vpa-hpa-conflict`): fix that first with `set-vpa --mode Off`.

## Tool boundary

Allowed: `rightsize` (`--dry-run` previews; a write needs `--change-desc`), the autoscale read commands, `cub unit list/data` to inspect observed Units. Not allowed: `kubectl`, bypassing gates, publishing a Release, editing observed Units (k8sbot owns them).

## References

- `cub manage autoscale rightsize --help`, `… ensure-vpa --help`.
- Companion skills: **autoscale-edit**, **autoscale-findings**, **autoscale-guardrails** (`autoscale-vpa-coverage`, `autoscale-runtime-memory`), **release-publish**, **promote-release**.
