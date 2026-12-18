---
name: autoscale-edit
description: 'Add or change a workload''s VPA, HPA or KEDA ScaledObject, convert an HPA to KEDA, or apply an autoscaling profile, one Unit or many. Not for setting requests from VPA recommendations (autoscale-rightsize) or checks (autoscale-audit/findings).'
phase: act
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale list *) Bash(cub manage autoscale findings *) Bash(cub manage autoscale ensure-vpa *) Bash(cub manage autoscale ensure-hpa *) Bash(cub manage autoscale ensure-scaledobject *) Bash(cub manage autoscale set-hpa *) Bash(cub manage autoscale set-vpa *) Bash(cub manage autoscale convert-keda *) Bash(cub manage profile) Bash(cub manage profile *) Bash(cub manage autoscale fleet-edit *) Bash(cub unit get *)
---

# autoscale-edit

Set how workloads autoscale — as data; `--dry-run` previews. A new autoscaler for a workload, one HPA or VPA, an HPA→KEDA conversion, or a profile across a `--where` selector.

- **`ensure-vpa <space>/<unit> [--mode Off] [--min-cpu Q] [--min-memory Q] [--max-cpu Q] [--max-memory Q] [--controlled-resources cpu,memory]`** — make a VerticalPodAutoscaler Unit, `<workload>-vpa`, beside the workload's. Its update mode is **Off** unless `--mode` says otherwise: it only recommends, and **autoscale-rightsize** writes the recommendations into the configuration as reviewed changes. In any other mode the VPA changes pods' requests on the cluster, which the next apply of the workload undoes.
- **`ensure-hpa <space>/<unit> --max N [--min 2] [--cpu 70] [--memory PCT]`** — make a HorizontalPodAutoscaler Unit, `<workload>-hpa`.
- **`ensure-scaledobject <space>/<unit> --max N [--min 1] [--cpu 70] [--memory PCT]`** — make a KEDA ScaledObject Unit, `<workload>-scaledobject`, with cpu/memory triggers; add event triggers to it afterwards.
- The three `ensure-*` commands create the Unit or bring it up to date (running one again changes nothing), in the workload's Space — a base's, to reach its variants by promotion. `--workload` names the workload when the Unit holds several. A workload that sets `spec.replicas` has its scale reset by each apply; the HPA/ScaledObject commands say so.
- **`set-vpa <space>/<unit> [--mode M] [--min-cpu Q] … [--controlled-resources …]`** — edit a VPA's update mode and the bounds of its `*` container policy (added if missing).
- **`set-hpa <space>/<unit> [--min N] [--max N] [--cpu PCT] [--memory PCT]`** — edit an HPA's replica bounds and/or cpu/memory utilization targets.
- **`convert-keda <space>/<unit>`** — rewrite an HPA as an equivalent KEDA ScaledObject (preserves min/max and cpu/memory metrics). Runs the `convert-hpa-to-keda` function in an **embedded executor in-process** — no server-side function — and reports like every other write: the dry run shows the HPA deleted and the ScaledObject added; a Unit with no HPA is reported unchanged.
- **`cub manage profile install | list | apply`** — the autoscaling profile library (stored Invocations): `hpa-conservative` (cpu 60%), `hpa-aggressive` (cpu 85%), and parameterized `hpa-range` (`--param min=… --param max=…`).
- **`fleet-edit --profile <slug> [--where …]`** — apply a profile across a selector of autoscaler Units in one operation.

All **edit Units but do not publish them** — rolling out is a separate `cub release publish <space>`, which bundles the Space's Units for its release Target.

## Why this matters

`cub manage autoscale` edits the source of record with `set-yq` under the hood (and the embedded executor for `convert-keda`); a write needs `--change-desc`, and `--dry-run` previews it, and never bypasses ValidationErrors. A pinned autoscaler (`min == max`) can't scale — widen the bounds. KEDA ScaledObjects also need the KEDA operator installed in the target cluster before they'll do anything.

## When to use

- "Add a VPA to web." → `ensure-vpa web-base/web` (Off: recommends only).
- "Autoscale web between 2 and 10 replicas on cpu." → `ensure-hpa web-base/web --max 10`.
- "Stop the VPA changing pods' requests." / "It fights the HPA." → `set-vpa <space>/<unit>-vpa --mode Off`.
- "Raise web's HPA to 3–20 and cpu 60%." → `set-hpa web-prod/web --min 3 --max 20 --cpu 60`.
- "Convert this HPA to KEDA." → `convert-keda <space>/<unit>`.
- "Set every prod HPA to scale out earlier." → `fleet-edit --profile hpa-conservative --environment prod`.
- "Set explicit bounds via a profile." → `cub manage profile apply hpa-range <space>/<unit> --param min=3 --param max=15`.

## Do not load for

- Read-only checks — use **autoscale-audit** / **autoscale-findings**.
- Setting containers' requests from VPA recommendations — use **autoscale-rightsize**.
- Enforcement Triggers (a pinned-autoscaler warning, schema validation) — use **autoscale-guardrails**.
- Publishing the Space's Release — that is `cub release publish <space>`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. For `cub manage profile apply` / `fleet-edit`, the library exists — run `cub manage profile install` once if `cub manage profile list` is empty.
3. The user has write permission on the target Space(s).

## The loop

1. **See the gap**: `cub manage autoscale findings` / `cub manage autoscale list`.
2. **Preview** (dry-run — the default):
   ```bash
   cub manage autoscale ensure-vpa web-base/web --max-memory 4Gi
   cub manage autoscale set-hpa web-prod/web --min 3 --max 20 --cpu 60
   cub manage autoscale convert-keda web-prod/web
   cub manage autoscale fleet-edit --profile hpa-conservative --environment prod
   ```
3. **Write** by running it again with `--change-desc` in place of `--dry-run` (summary + verbatim user prompt).
4. **Verify**: `cub manage autoscale list --where "Slug = '<unit>'"` shows the new bounds/kind; `findings` clears.
5. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
6. **Roll out** is a separate step — hand off to `release-publish`.

## Safety

- Don't pin an autoscaler: keep `min < max`. `set-hpa` rejects `--min > --max`.
- Keep a VPA in **Off** beside an HPA or ScaledObject that scales on cpu or memory: otherwise the VPA raises requests, utilization falls, and the HPA scales in (`vpa-hpa-conflict`). A VPA needs the VPA recommender on the cluster.
- `convert-keda` only translates cpu/memory Resource metrics; Pods/Object/External metrics aren't converted (KEDA needs a matching scaler) — review the dry-run diff.
- Scope `fleet-edit` narrowly (dry-run shows the count) before a fleet-wide commit.

## Stop conditions

- A ValidationError attaches (a validating Trigger failed). **Do not bypass** — fix the data (or the rule), via **triggers-and-applygates**.
- The user wants the change deployed — hand off to `release-publish`.

## Tool boundary

Allowed: `ensure-vpa`, `ensure-hpa`, `ensure-scaledobject`, `set-hpa`, `set-vpa`, `convert-keda`, `cub manage profile`, `fleet-edit` (`--dry-run` previews; a write needs `--change-desc`), and the read commands. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release.

## References

- `cub manage autoscale ensure-vpa --help`, `… set-vpa --help`, `… ensure-hpa --help`, `cub manage autoscale set-hpa --help`, `… convert-keda --help`, `… profile --help`, `… fleet-edit --help`.
- Companion skills: **autoscale-rightsize**, **autoscale-audit**, **autoscale-findings**, **autoscale-guardrails**, `promote-release`, `triggers-and-applygates`, `release-publish`.
