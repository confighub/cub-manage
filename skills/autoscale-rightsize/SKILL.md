---
name: autoscale-rightsize
description: 'Rightsize Kubernetes containers in ConfigHub from VerticalPodAutoscaler recommendations with the cub manage autoscale CLI: set each container''s cpu and memory requests (and limits, in proportion) to what its VPA recommends, as reviewed changes, across a fleet. The recommendations are read from ConfigHub, where k8sbot copies each VPA''s status; nothing reads a live cluster. Use for "rightsize our workloads", "apply the VPA recommendations", "we are over-provisioned in prod, cut the requests", "set requests from actual usage", "why is web requesting 2 cores?". Dry-run by default; requires --commit --change-desc. Not for adding a VPA to a workload (use autoscale-edit: ensure-vpa), fixed tiers or explicit values (use workload-harden / cub manage workload set-resources), or rolling out (use release-publish).'
phase: act
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale list *) Bash(cub manage autoscale findings *) Bash(cub manage autoscale rightsize) Bash(cub manage autoscale rightsize *) Bash(cub unit list *) Bash(cub unit data *)
---

# autoscale-rightsize

Set containers' requests from what their VerticalPodAutoscalers recommend — usage-based rightsizing, as data, dry-run by default.

- **`cub manage autoscale rightsize [--where …] [--cluster C] [--namespace N]`** — for each VPA with a recommendation, set the cpu and memory requests of its target's containers to the recommendation.
  - `--use target` (default) or `--use upperBound` (more headroom).
  - `--resources cpu,memory` (default both) narrows what changes.
  - `--tolerance 10` (percent, the default) leaves a request close to the recommendation as it is, so small drifts do not each make a change.
  - A **limit keeps its ratio to its request**, as the VPA itself does; a container with no limit gets none; `--limit-factor F` sets every limit to request × F instead.
  - Values round **up** to whole millicores and whole Mi, so a request never falls below the recommendation.
- Each workload Unit's changes are **one Revision**. In a Unit with an upstream (a variant's), the new values are guarded `Override=Upstream`, so a later promotion from the base does not overwrite them — the base's change to those fields is reported as a withheld conflict instead. `--guard` records other reasons.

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
   The table shows each container's request and limit, before → after, and the Unit, marked `(guarded)` when it is a variant's. "Left as they are" lists what was skipped and why: within the tolerance, no recommendation yet, a container the configuration does not have (one injected on the cluster, such as a service-mesh proxy), or a VPA whose target is not in the configuration.
2. **Review** the changes with the user. Look hard at large cuts to memory requests: memory is not compressible, and a request below what a container needs at its peak gets it evicted or OOM-killed under pressure. `--use upperBound` or `--resources cpu` are the cautious choices.
3. **Commit** with `--commit --change-desc` (summary + the user's request).
4. **Verify**: running `rightsize` again reports 0 requests to change for that scope.
5. **Roll out** separately — hand off to **release-publish**.

## Stop conditions

- A ValidationError attaches (a validating Trigger failed). **Do not bypass** — fix the data or the rule.
- A VPA's update mode is not `Off` and an HPA scales the same workload on cpu or memory (`findings` reports `vpa-hpa-conflict`): fix that first with `set-vpa --mode Off`.

## Tool boundary

Allowed: `rightsize` (dry-run by default; `--commit` with `--change-desc`), the autoscale read commands, `cub unit list/data` to inspect observed Units. Not allowed: `kubectl`, bypassing gates, publishing a Release, editing observed Units (k8sbot owns them).

## References

- `cub manage autoscale rightsize --help`, `… ensure-vpa --help`.
- Companion skills: **autoscale-edit**, **autoscale-findings**, **autoscale-guardrails** (`autoscale-vpa-coverage`), **release-publish**, **promote-release**.
