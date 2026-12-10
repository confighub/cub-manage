---
name: autoscale-findings
description: 'Ranked autoscaling problems in ConfigHub: pinned autoscalers, workloads with none, PDBs that block scale-down, a VPA fighting an HPA. Not for the inventory (autoscale-audit) or fixes (autoscale-edit).'
phase: verify
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale findings) Bash(cub manage autoscale findings *)
---

# autoscale-findings

Report autoscaling anti-patterns across the fleet, most-severe first. Read-only.

## Why this matters

High-signal checks that need no live cluster facts, over **ConfigHub-managed Units only**:

- **pinned-autoscaler** (medium) — an HPA/ScaledObject with `min == max`: it's an autoscaler that can't scale.
- **pdb-blocks-min-scale** (medium) — the cross-resource case: a PodDisruptionBudget whose `minAvailable` is `>=` the autoscaler's `minReplicas` (or `100%`), so at minimum scale no pod may be voluntarily evicted (node drains stall). This join of HPA `minReplicas` against PDB `minAvailable` is the check no single-resource validator makes.
- **vpa-hpa-conflict** (medium) — a VerticalPodAutoscaler whose update mode is not `Off` sizes a workload that an HPA or ScaledObject scales on the same resource (cpu or memory): the VPA raises requests, utilization falls, the HPA scales in, and the two chase each other. Fix: `set-vpa --mode Off` (and `rightsize` to take its recommendations).
- **vpa-no-target** (medium) — a VerticalPodAutoscaler whose target is not on its cluster.
- **missing-autoscaler** (low) — a Deployment/StatefulSet no HPA or ScaledObject targets.

## When to use

- "What autoscaling problems do we have?" → `findings`.
- "Which HPAs can't actually scale?" → `findings` (pinned-autoscaler).
- "Is a PDB blocking scale-down anywhere?" → `findings` (pdb-blocks-min-scale).
- "Which workloads lack an autoscaler?" → `findings` (missing-autoscaler).
- "Does any VPA fight an HPA?" → `findings --analyzer vpa-hpa-conflict`.
- "Autoscaling findings for prod / the ml component." → `findings --environment prod` / `--component ml`.

## Do not load for

- The raw autoscaler inventory — use **autoscale-audit** (`list`, `snapshot`).
- Fixing autoscaling — use **autoscale-edit**.
- Live cluster state — `kubectl`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.

## The toolkit

- `cub manage autoscale findings` — severity-ranked findings (`--severity`, `--analyzer pinned-autoscaler|pdb-blocks-min-scale|vpa-hpa-conflict|vpa-no-target|missing-autoscaler`, `--cluster`, `--namespace`). `--severity` is an exact match: `--severity high` shows only high findings.

Server-side `--where` + label shorthands scope the fleet.

## Stop conditions

- Zero findings — report the fleet is clean for that scope.
- The user wants to fix something — hand off to **autoscale-edit**.

## Tool boundary

Read-only. Never use `kubectl` to answer a ConfigHub-state question.

## References

- `cub manage autoscale findings --help`.
- Companion skills: **autoscale-audit**, **autoscale-edit**, **autoscale-guardrails**.
