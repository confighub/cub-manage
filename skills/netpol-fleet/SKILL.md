---
name: netpol-fleet
description: 'Fix NetworkPolicy gaps across the fleet at once: a default-deny for every uncovered namespace, or a netpol profile on every policy in scope. Not for one namespace or policy (netpol-fix).'
phase: act
allowed-tools: Bash(cub manage netpol --help) Bash(cub manage netpol * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage netpol coverage *) Bash(cub manage netpol findings *) Bash(cub manage netpol default-deny *) Bash(cub manage profile list *) Bash(cub manage profile install *) Bash(cub manage netpol fleet-edit *) Bash(cub unit get *)
---

# netpol-fleet

Fleet-wide remediation. Bulk-close coverage gaps across every namespace that lacks a default-deny, or fix every existing policy in scope with a profile. `--dry-run` previews; a write needs `--change-desc`, and Units are created or edited but **not released**.

## Why this matters

`netpol-fix` closes one gap; this closes them all at once, driven directly by the coverage analysis — the fleet-scale version of the same config-as-data, no-drift fix.

## When to use

- "Default-deny every namespace that lacks one." / "remediate all our coverage gaps." → `default-deny` with no namespace.
- "Add the DNS allowance to every egress default-deny" / "except the metadata IP everywhere" → `fleet-edit --profile netpol-allow-dns` / `netpol-except-metadata`.

## Do not load for

- A single namespace or policy — use **netpol-fix**.
- Inventory / findings — **netpol-audit**, **netpol-findings**.
- Installing enforcement Triggers — **netpol-guardrails**.
- Propagating a baseline from a base Space to its variants — **promote-release**.
- Publishing the Space's Release — **release-publish**.

## Preflight gates

1. `cub manage preflight` succeeds. If not, ask the user to run `cub auth login` and retry.

## The toolkit

### Bulk remediation — `cub manage netpol default-deny` (no namespace)

Without a namespace argument, `default-deny` finds every namespace in the fleet scope (`--where`, `--component`, the label shorthands, `--cluster`) with workloads but no default-deny ingress (with `--egress`, no egress default-deny either) and makes a default-deny Unit for each, in its workloads' Space. Idempotent — a namespace that already has a default-deny, under any name, is skipped, and an existing Unit is brought up to date rather than duplicated. A namespace whose Space cannot be inferred is reported with an error row, not guessed; make it with `default-deny <namespace> --cluster <c> --space <space>`.

```bash
cub manage netpol default-deny --dry-run                            # what would be created
cub manage netpol default-deny --egress                              # also deny egress, allowing DNS
cub manage netpol default-deny --cluster prod-cluster \
  --change-desc "Bulk default-deny for uncovered namespaces. User prompt: ..."
```

### Bulk policy fixes — `cub manage netpol fleet-edit --profile`

Applies one profile to every NetworkPolicy Unit the scope selects: `netpol-allow-dns` (the kube-dns `:53` allowance, on policies that restrict egress without it) or `netpol-except-metadata` (except `169.254.169.254/32` from egress ipBlocks that contain it). Each changes only the policies that need it. The profiles come from the shared library (`cub manage profile install`, once per organization).

```bash
cub manage netpol fleet-edit --profile netpol-except-metadata --environment prod --dry-run
```

## The loop

1. **Preview** with `--dry-run` — the report lists each Unit it would create or change, with its diff.
2. **Confirm** the scope (count, clusters, namespaces) with the user — fleet ops have wide blast radius.
3. **Commit** with a `--change-desc` that reads sensibly per Unit (the same description is recorded on every affected Unit).
4. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
5. **Stop.** Units are created or edited, NOT released. Roll out via **release-publish**.

## Stop conditions

- The user hasn't confirmed a wide blast radius — show the dry-run and confirm before writing.
- Propagating the baseline to downstream variants — hand off to **promote-release**.
- Publish/rollout requested — hand off to **release-publish**.

## Tool boundary

Allowed: the dry-run/commit fleet writes above (with `--change-desc`) plus read commands. Not allowed: publishing a Release, `kubectl` mutation, bypassing gates.

## References

- `cub manage netpol default-deny --help`, `cub manage netpol fleet-edit --help`.
- Companion skills: **netpol-audit**, **netpol-fix**, **promote-release**, **release-publish**.
