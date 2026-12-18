---
name: scheduling-spread
description: 'Spread a workload''s replicas across zones or nodes with topology spread constraints or pod anti-affinity, one workload or many. Not for placement (scheduling-place) or PodDisruptionBudgets (workload-harden).'
phase: act
allowed-tools: Bash(cub manage scheduling --help) Bash(cub manage scheduling * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage scheduling spread) Bash(cub manage scheduling spread *) Bash(cub manage scheduling findings *) Bash(cub manage scheduling set-topology-spread *) Bash(cub manage scheduling set-pod-anti-affinity *) Bash(cub manage profile) Bash(cub manage profile *) Bash(cub manage scheduling fleet-edit *) Bash(cub unit get *)
---

# scheduling-spread

Set how a workload's replicas spread across zones and nodes — as data; `--dry-run` previews. One workload, or across a `--where` selector via a spread profile.

- **`spread`** (read first) — per cluster, the default topology spread constraints its scheduler gives a Pod with none of its own; per workload, the constraints that apply and their source (`explicit` | `cluster-default` | `none`), and its pod anti-affinity terms. `--issues-only` shows the workloads with no constraints of their own.
- **`set-topology-spread <space>/<unit>`** — set the constraint for one topology key, replacing any on that key and keeping the others. Defaults: `--topology-key topology.kubernetes.io/zone`, `--max-skew 1`, `--when-unsatisfiable ScheduleAnyway`, `--match-label-keys pod-template-hash`. `--remove` takes the constraint on `--topology-key` away.
- **`set-pod-anti-affinity <space>/<unit>`** — set a pod anti-affinity term on one topology key (default preferred, per node: `kubernetes.io/hostname`). `--required` makes it `requiredDuringScheduling`; `--remove` takes the term away.
- **`cub manage profile install | list | apply`** — the spread profiles in the shared library (stored Invocations): `topology-spread-soft` (zones then nodes, maxSkew 1, ScheduleAnyway, per Deployment revision) and `anti-affinity-soft` (preferred pod anti-affinity across nodes).
- **`fleet-edit --profile <slug> [--where …]`** — apply a profile across a selector in one operation.

Both constraint kinds select the workload's own Pods (its pod-template labels), so they count toward the skew. All writes **edit Units but do not publish them** — rolling out is a separate `cub release publish <space>`, which bundles the Space's Units for its release Target.

## Why this matters

A Deployment, ReplicaSet or StatefulSet with no spread constraints of its own gets its cluster's defaults. A cluster's defaults are its kube-scheduler configuration, which cannot be read from the cluster: `spread` takes them from the Target's `Scheduling.DefaultTopologySpread` fact when an operator recorded one, and otherwise assumes Kubernetes' built-in defaults (hostname maxSkew 3, zone maxSkew 5, both ScheduleAnyway), which is what EKS, GKE and AKS run (`defaultSource`: `target-fact` | `managed-distribution` | `assumed`). Those defaults are soft and loose — a zone may hold five more replicas than another — so a workload that must survive a zone loss needs a constraint of its own. On a managed cluster, whose scheduler configuration cannot be changed, `topology-spread-soft` applied with `fleet-edit` is the explicit, fleet-wide substitute for a cluster-level default.

`cub manage scheduling` edits the source of record with `set-yq` under the hood; a write needs `--change-desc`, and `--dry-run` previews it, and never bypasses ValidationErrors.

## When to use

- "Spread this deployment across zones." → `set-topology-spread <space>/<unit>`.
- "Spread the replicas across nodes so one node loss doesn't take them all." → `set-topology-spread <space>/<unit> --topology-key kubernetes.io/hostname` (or `set-pod-anti-affinity <space>/<unit>`).
- "Add pod anti-affinity." → `set-pod-anti-affinity <space>/<unit>` (preferred, per node).
- "Remove the hard anti-affinity that blocks scaling." → `set-pod-anti-affinity <space>/<unit> --remove`, then usually `set-topology-spread … --topology-key kubernetes.io/hostname`.
- "Spread every prod workload across zones." → `fleet-edit --profile topology-spread-soft --environment prod`.
- "What spread does workload X get today?" → `spread --cluster <c> --namespace <ns>` before changing anything.

## Do not load for

- nodeSelector / tolerations / node affinity (which nodes a workload may land on) — use **scheduling-place**.
- Read-only checks — use **scheduling-audit** (`spread`, `placement`) / **scheduling-findings**.
- PodDisruptionBudgets — use **workload-harden** (`cub manage workload ensure-pdb`).
- Enforcement Triggers — use **scheduling-guardrails**.
- Publishing the Space's Release — that is `cub release publish <space>`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. For `cub manage profile apply` / `fleet-edit`, the library exists — run `cub manage profile install` once if `cub manage profile list` is empty.
3. The user has write permission on the target Space(s).

## The loop

1. **See what applies now**: `cub manage scheduling spread` (cluster defaults and each workload's source), `--issues-only` for the workloads with no constraints of their own; `cub manage scheduling findings` for constraints that cannot work as written.
2. **Preview** (dry-run — the default):
   ```bash
   cub manage scheduling set-topology-spread web-prod/web                                  # zones, soft
   cub manage scheduling set-topology-spread web-prod/web --topology-key kubernetes.io/hostname
   cub manage scheduling set-pod-anti-affinity web-prod/web                                # preferred, per node
   cub manage scheduling fleet-edit --profile topology-spread-soft --environment prod
   ```
   Each reports whether the Unit *would* change and the diff. Read the diff before committing, and show it to the user — it is what they are agreeing to.
3. **Write** by running it again with `--change-desc` in place of `--dry-run` (summary + verbatim user prompt).
4. **Verify**: `cub manage scheduling spread --cluster <c> --namespace <ns>` shows the workload's source as `explicit`, with the constraint you set; `findings` clears.
5. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
6. **Roll out** is a separate step — hand off to `release-publish`.

## Safety

- Prefer `--when-unsatisfiable ScheduleAnyway` (the default): `DoNotSchedule` leaves replicas `Pending` when a domain has no room.
- Prefer preferred anti-affinity (the default) or a topology spread constraint over `--required`: required anti-affinity per node leaves a replica `Pending` once every node has one, which blocks scaling past the node count and a rollout's surge.
- `--min-domains` needs `--when-unsatisfiable DoNotSchedule`; the API server rejects `minDomains` without it.
- Keep `--match-label-keys pod-template-hash` (the default) on Deployments, so a rollout spreads each revision on its own rather than counting both revisions' Pods together.
- Scope `fleet-edit` narrowly first (dry-run shows the count) before a fleet-wide commit.

## Stop conditions

- A ValidationError attaches (a validating Trigger failed). **Do not bypass** — fix the data (or the rule), via **triggers-and-applygates**.
- The user wants placement changed rather than spread — hand off to **scheduling-place**.
- The user wants the change deployed — hand off to `release-publish`.

## Tool boundary

Allowed: `set-topology-spread`, `set-pod-anti-affinity`, `cub manage profile`, `fleet-edit` (`--dry-run` previews; a write needs `--change-desc`), and the read commands `spread` / `findings`. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release.

## References

- `cub manage scheduling spread --help`, `… set-topology-spread --help`, `… set-pod-anti-affinity --help`, `… fleet-edit --help`, `cub manage profile --help`.
- Companion skills: **scheduling-audit**, **scheduling-findings**, **scheduling-place**, **workload-availability**, `promote-release`, `triggers-and-applygates`, `release-publish`.
