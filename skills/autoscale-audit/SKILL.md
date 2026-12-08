---
name: autoscale-audit
description: 'Inventory and report Kubernetes autoscaling stored in ConfigHub across a fleet with the cub manage autoscale CLI — HorizontalPodAutoscalers, KEDA ScaledObjects and VerticalPodAutoscalers: each one''s target, an HPA''s or ScaledObject''s min/max replicas and whether it is pinned (min == max), and a VPA''s update mode. Use for "what autoscalers do we have?", "list our HPAs / ScaledObjects / VPAs", "which VPAs only recommend?", "which workloads are autoscaled?", "per-cluster autoscaler counts", "is autoscaler X pinned?", "what does prod cost?", "our most expensive workloads". Not for autoscaling findings/anti-patterns (use autoscale-findings), edits or HPA→KEDA conversion (use autoscale-edit), or live cluster state (use kubectl); analysis is over ConfigHub-managed Units only.'
phase: verify
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale snapshot) Bash(cub manage autoscale snapshot *) Bash(cub manage autoscale list) Bash(cub manage autoscale list *) Bash(cub manage autoscale cost) Bash(cub manage autoscale cost *)
---

# autoscale-audit

Report the autoscaling ConfigHub holds — HorizontalPodAutoscalers, KEDA ScaledObjects and VerticalPodAutoscalers — across the fleet. Read-only.

## Why this matters

`cub manage autoscale` loads a fleet snapshot of autoscalers and the workloads they target, so you can see at a glance which workloads scale, what their replica bounds are, and which autoscalers are **pinned** (`min == max`, so they can't actually scale). Clusters are ConfigHub Targets, named by Target slug, or `<space>/<slug>` where Targets in more than one Space share the slug; Units whose Space has no release Target are under `None`. Analysis is over **ConfigHub-managed Units only**. Output is JSON by default; add `-o table` for humans.

## When to use

- "What autoscalers do we have?" / "audit autoscaling." → `list`.
- "List our HPAs / ScaledObjects." → `list` (KIND column).
- "Which workloads are autoscaled / not?" → `snapshot` (AUTOSCALED vs WORKLOADS).
- "Per-cluster autoscaler counts." → `snapshot`.
- "Is autoscaler X pinned?" → `list` (PINNED column).
- "Which VPAs change pods' requests, and which only recommend?" → `list --kind VerticalPodAutoscaler` (MODE column: `Off` only recommends).
- "What does prod cost?" / "Our most expensive workloads." / "Cost per cluster." → `cost`.

## Do not load for

- Autoscaling anti-patterns, ranked (pinned, missing-autoscaler, PDB-vs-minReplicas) — use **autoscale-findings**.
- Editing an HPA, converting HPA→KEDA, applying a profile — use **autoscale-edit**.
- Live cluster state (current replica count, HPA status) — `kubectl`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.

## The toolkit

- `cub manage autoscale snapshot -o table` — per-cluster HPA / ScaledObject / VPA / workload / autoscaled / PDB counts (autoscaled counts workloads an HPA or ScaledObject scales).
- `cub manage autoscale cost -o table` — what each Deployment's and StatefulSet's requests cost a month: requests × replicas (an autoscaler's minimum, with its maximum beside it) × its region's rates, most expensive first, with per-cluster totals. Rates come from the Space's `Region` (and `Provider`) label; a Space with no Region is priced at the default region, and says so. `--rates <file>` replaces the built-in rounded list prices. It is the cost of what the requests reserve, not a bill: say so when reporting it. A container requesting no cpu or memory adds nothing, and is listed.
- `cub manage autoscale list -o table` — per-autoscaler kind, target, min/max, whether it's pinned, and a VPA's update mode (`--kind HorizontalPodAutoscaler|ScaledObject|VerticalPodAutoscaler`, `--cluster`, `--namespace`). JSON is an array of rows (`cluster`, `kind`, `name`, `namespace`, `space`, `unit`, plus `targetKind`, `targetName`, `min`, `max`, `pinned`, `updateMode`).

### Scoping

Server-side `--where` plus `--component` (one Component's variant Spaces) and the label shorthands (`--environment`, `--region`, `--owner`, `--layer`, `--variant`), AND-only.

## Stop conditions

- Snapshot empty — report it; suggest widening scope or checking `cub auth status`.
- The question is about anti-patterns or fixing autoscaling — hand off to **autoscale-findings** / **autoscale-edit**.

## Tool boundary

Read-only. Never use `kubectl` to answer a ConfigHub-state question.

## References

- `cub manage autoscale snapshot --help`, `cub manage autoscale list --help`.
- Companion skills: **autoscale-findings**, **autoscale-edit**.
