---
name: workload-harden
description: 'Fix one workload: security-context defaults, requests and limits, probes, or a PodDisruptionBudget. Not for many workloads at once (workload-fleet), requests from VPA recommendations (autoscale-rightsize), or spread (scheduling-spread).'
phase: act
allowed-tools: Bash(cub manage workload --help) Bash(cub manage workload * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage workload readiness *) Bash(cub manage workload availability *) Bash(cub manage workload findings *) Bash(cub manage workload harden *) Bash(cub manage workload set-resources *) Bash(cub manage workload set-probes *) Bash(cub manage workload ensure-pdb *) Bash(cub unit get *)
---

# workload-harden

Fix the gaps `workload-findings` / `workload-audit` / `workload-availability` surface on **one workload** — as data, so the cluster converges through the normal apply pipeline with no drift. Four commands, all targeting a single `<space>/<unit>`:

- **`harden`** — `set-pod-container-security-context-defaults` + `set-automount-service-account-token-false` (fixes security findings).
- **`set-resources`** — `set-container-resources` by `--tier small|medium|large` or explicit `--cpu/--memory/--limit-factor` (fixes missing requests/limits).
- **`set-probes`** — `set-container-probe-defaults` (fixes missing probes).
- **`ensure-pdb`** — derives the PDB selector from the workload's pod labels and makes a PDB Unit, `<workload>-pdb`, creating it or bringing an existing one up to date (fixes uncovered availability).

All **create/edit Units but do not publish them** — rolling out is a separate, deliberate `cub release publish <space>`, which bundles the Space's Units for its release Target.

## Why this matters

Per-object validators return pass/fail and a human then `kubectl edit`s the cluster, drifting from the source of record. `cub manage workload` fixes the **data** with hermetic, idempotent functions (or, for `ensure-pdb`, authors a new Unit whose selector matches the workload). Every command writes with `--change-desc`; `--dry-run` previews.

## When to use

- "Harden the checkout deployment." → `harden checkout-prod/checkout`.
- "Set medium resources on workload X." → `set-resources <space>/<unit> --tier medium` (or `--cpu/--memory`).
- "Add probes." → `set-probes <space>/<unit>`.
- "Add a PDB for this workload." → `ensure-pdb <space>/<unit>` (`--min-available` / `--max-unavailable`).

## Do not load for

- Read-only checks — use **workload-audit** / **workload-availability** / **workload-findings**.
- The same fix across *many* workloads, or the reusable profile library — use **workload-fleet**.
- Enforcement Triggers / guardrails — use **workload-guardrails**.
- Spreading replicas across zones / nodes (topology spread, pod anti-affinity; fixes `missing-spread`) — use **scheduling-spread** (`cub manage scheduling set-topology-spread <space>/<unit>`).
- Publishing the Space's Release — that is `cub release publish <space>` (a separate step).

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. The user has write permission on the target Space.

## The loop

1. **See the gap** (read-only): `cub manage workload readiness --issues-only` / `cub manage workload availability --issues-only` / `cub manage workload findings --severity high`.
2. **Preview** the fix (dry-run — the default), e.g.:
   ```bash
   cub manage workload harden apptique-prod/frontend
   cub manage workload set-resources apptique-prod/frontend --tier medium
   cub manage workload ensure-pdb apptique-prod/frontend
   ```
   Each reports whether the Unit *would* change (a no-op where the fix is already present) and, for an edit to an existing Unit, the diff: every path it would set, with the value before and after. Read the diff before committing, and show it to the user — it is what they are agreeing to.
3. **Write** by running it again with `--change-desc` in place of `--dry-run` (compose the description: summary, verbatim user prompt, condensed clarifications):
   ```bash
   cub manage workload harden apptique-prod/frontend \
     --change-desc "Apply security-context + automount defaults. User prompt: ..."
   ```
   Re-runs are idempotent.
4. **Verify**: `cub manage workload readiness --cluster <c> --namespace <ns>` / `availability` shows the dimension now passes.
5. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
6. **Roll out** is a separate step — hand off to `release-publish` (Units are created/edited, not released).

## Safety

- `harden` fills security-context fields only where the Unit leaves them unset, so a value already chosen (`readOnlyRootFilesystem: false` for a container that writes to its filesystem, `automountServiceAccountToken: true` for one that calls the Kubernetes API) is kept. Where it fills `readOnlyRootFilesystem: true`, `runAsUser: 1000` or `runAsGroup: 3000`, check the diff against what the image needs — the image's `USER`, and the paths it writes — before committing.
- `harden`, `set-resources` and `set-probes` change every workload in the Unit. When the Unit holds more than the one to change -- a CSI driver's controller Deployment beside its node DaemonSet, say -- pass `--where-resource "ConfigHub.ResourceName = '<namespace>/<name>'"`, and check the diff names only that resource.
- Check the diff for a container that stays `privileged: true`: `harden` keeps an explicit `privileged: true` but may add `allowPrivilegeEscalation: false`, a combination Kubernetes rejects, so the pods would not start. Stop and tell the user rather than committing.
- Warn before a `set-resources` whose limits are low enough to risk OOMKill/throttle on a running workload.

## Stop conditions

- A ValidationError attaches (a validating Trigger failed). **Do not bypass** — diagnose and fix the data (or the Trigger), via **triggers-and-applygates**.
- The fix would apply to many workloads — hand off to **workload-fleet**.
- The user wants the change deployed — hand off to `release-publish`.

## Tool boundary

Allowed: `harden`, `set-resources`, `set-probes`, `ensure-pdb` (`--dry-run` previews; a write needs `--change-desc`), and the read commands. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release.

## References

- `cub manage workload harden --help`, `… set-resources --help`, `… set-probes --help`, `… ensure-pdb --help`.
- Companion skills: **workload-audit**, **workload-availability**, **workload-findings**, **workload-fleet**, **scheduling-spread**, `kubernetes-resources`, `triggers-and-applygates`, `release-publish`.
