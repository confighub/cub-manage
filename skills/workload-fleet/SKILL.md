---
name: workload-fleet
description: 'Fix many workloads at once with a workload profile (resource tiers, hardening, probes), and manage the profile library. Not for one workload (workload-harden) or spread profiles (scheduling-spread).'
phase: act
allowed-tools: Bash(cub manage workload --help) Bash(cub manage workload * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage workload readiness *) Bash(cub manage workload findings *) Bash(cub manage profile) Bash(cub manage profile *) Bash(cub manage workload fleet-edit *) Bash(cub unit get *)
---

# workload-fleet

Apply a fix across **many** workloads and manage the reusable **profile library** — as data; `--dry-run` previews. Two surfaces:

- **`cub manage profile install | list | apply`** — the profile library: named, parameterized edits stored as ConfigHub Invocations in the `common` Space (`resources-small/medium/large`, `harden-restricted`, `probes-http`, `termination-message-policy`). `install` seeds them, with every other group's profiles (once per org); `apply <slug> <space>/<unit>` invokes one over a single workload.
- **`fleet-edit --profile <slug> [--where/shorthands] [--param]`** — applies a profile to *every* workload matching a selector in one server-side operation (the bulk analog of `cub manage profile apply`), scoped to workload kinds.

All **edit/create Units but do not publish them**.

## Why this matters

"Remediate the gaps across every prod workload" is a set-scale workflow no per-object validator does. `fleet-edit` runs one `InvokeStoredInvocation` over a `--where` selector (no client loop, comments preserved). A profile is one vocabulary for both a single `cub manage profile apply` and a bulk `fleet-edit`. A write needs `--change-desc`, and `--dry-run` previews it.

## When to use

- "List the available workload profiles." → `cub manage profile list`.
- "Set up the profile library." → `cub manage profile install`.
- "Apply the medium resource tier to workload X." → `cub manage profile apply resources-medium <space>/<unit> --param container=<name>`.
- "Harden every prod workload." → `fleet-edit --profile harden-restricted --environment prod`.
- "Set medium resources across the checkout component." → `fleet-edit --profile resources-medium --component checkout --param container=*`.

## Do not load for

- A single-workload fix — use **workload-harden**.
- Read-only checks — use **workload-audit** / **workload-findings** / **workload-availability**.
- Enforcement Triggers / guardrails — use **workload-guardrails**.
- Spread across zones / nodes, including the `topology-spread-soft` and `anti-affinity-soft` profiles — use **scheduling-spread** (`cub manage scheduling fleet-edit`).
- Propagating a fix from a base Space to its variants — use **promote-release**.
- Publishing the Space's Release — that is `cub release publish <space>`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. For `cub manage profile apply` / `fleet-edit`, the profile library exists — run `cub manage profile install` once if `cub manage profile list` is empty.
3. The user has write permission on the target Spaces.

## The loop

1. **Scope + preview** (dry-run — the default):
   ```bash
   cub manage profile list
   cub manage workload fleet-edit --profile harden-restricted --environment prod
   ```
   `fleet-edit` reports how many of the matched Units *would* change, then each one's diff: every path the profile would set, with the value before and after. Inspect the selector and the diffs carefully — a broad `--where` touches many Units.
2. **Write** by running it again with `--change-desc` in place of `--dry-run`:
   ```bash
   cub manage workload fleet-edit --profile harden-restricted --environment prod \
     --change-desc "Harden prod workloads. User prompt: ..."
   ```
3. **Verify**: `cub manage workload readiness --environment prod --issues-only` shows the dimension cleared.
4. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
5. **Roll out** is a separate step — hand off to `release-publish`.

## Stop conditions

- The selector is broader than intended (dry-run count surprises you) — narrow `--where` / shorthands before committing.
- A ValidationError attaches on a Unit. **Do not bypass** — fix via **triggers-and-applygates**.
- A single workload is the real target — hand off to **workload-harden**.
- Variant propagation requested — hand off to **promote-release**.
- The user wants the change deployed — hand off to `release-publish`.

## Tool boundary

Allowed: `cub manage profile install|list|apply`, `fleet-edit` (`--dry-run` previews; a write needs `--change-desc`), and read commands. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release.

## References

- `cub manage profile --help`, `cub manage workload fleet-edit --help`.
- Companion skills: **workload-harden**, **workload-audit**, `promote-release`, `triggers-and-applygates`, `release-publish`, `rollback-revision`.
