---
name: autoscale-guardrails
description: 'Install and check the autoscaling guardrail rules (pinned HPAs, VPA/HPA conflicts, workloads without a VPA) and schema validation of every change. Not for one-off findings (autoscale-findings) or fixes (autoscale-edit).'
phase: act
allowed-tools: Bash(cub manage autoscale --help) Bash(cub manage autoscale * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage autoscale guardrails) Bash(cub manage autoscale guardrails *) Bash(cub manage guardrails install *) Bash(cub manage guardrails status *) Bash(cub manage guardrails exception list *)
---

# autoscale-guardrails

Turn the autoscaling anti-patterns into **enforcement** — advisory ValidationWarnings (promotable to blocking ValidationErrors) that fire in the normal apply pipeline.

- **`cub manage autoscale guardrails install`** — creates the `common` Space and a `Warn=true` Trigger, labeled `Pack: autoscale`, then adds the `autoscale` group to each in-scope Space's `WhereTrigger`. `--dry-run` previews it.
  - `autoscale-not-pinned` (`vet-cel`) — an HPA/ScaledObject must not have `min == max`.
  - `autoscale-min-replicas` (`vet-cel`) — an HPA keeps at least 2 replicas (`minReplicas` unset is 1).
  - `autoscale-target` (`vet-cel`) — the scale target is on the cluster, does not set `replicas` (each apply would reset the scale), and its containers request the CPU or memory a utilization metric measures. It reads the workloads of the Units released to the same Target; a Unit with no Target passes.
  - `autoscale-vpa-hpa-conflict` (`vet-cel`) — a VerticalPodAutoscaler whose update mode is not `Off` does not size a workload an HPA or ScaledObject on its cluster scales on the same resource (cpu or memory).
  - `autoscale-runtime-memory` (`vet-cel`, **optional**: `install --check autoscale-runtime-memory`) — a container's process fits its memory limit: a JVM maximum heap (`-Xmx`/`-XX:MaxHeapSize` in `JAVA_TOOL_OPTIONS`, `JDK_JAVA_OPTIONS`, `JAVA_OPTS` or the command line) is at most 75% of the limit, and a `GOMEMLIMIT` is no more than it. Otherwise the container is killed when its heap grows under load. Fix: raise the limit or lower the setting; `rightsize` keeps them in step.
  - `autoscale-vpa-coverage` (`vet-cel`, **optional**: `install --check autoscale-vpa-coverage`) — a Deployment or StatefulSet has a VerticalPodAutoscaler on its cluster, so something recommends its requests. Fix: `ensure-vpa`, then `rightsize`. A Unit with no Target passes.
- **`cub manage guardrails install`** — the tool-level `basic` group, opted into on its own. Among its rules:
  - `validate` (`vet-schemas`) — a resource must pass Kubernetes/CRD schema validation. This is the **post-convert check** for `convert-keda`: a committed ScaledObject fires the Mutation Trigger and is validated against `keda.sh`'s schema.
- **`cub manage guardrails status`** — lists Units carrying autoscaling ValidationWarnings or ValidationErrors.

## Why this matters

`autoscale-not-pinned` and `autoscale-min-replicas` check one resource each; `autoscale-target` also reads the workloads on the autoscaler's cluster, `autoscale-vpa-hpa-conflict` the HPAs and ScaledObjects on a VPA's, and `autoscale-vpa-coverage` the VPAs on a workload's, and each re-runs when one of those changes. The manager can't set warnings directly; only a failed Trigger can. `install` is conservative: it skips Spaces that already select Triggers their own way (their own Triggers, a custom WhereTrigger, or a TriggerFilterID) rather than clobbering them — those are reported with the reason.

## When to use

- "Enforce that no HPA is ever pinned." → `guardrails install --dry-run`, then without `--dry-run`.
- "Make sure converted ScaledObjects pass schema validation." → the `validate` Trigger: `cub manage guardrails install --dry-run`, then without `--dry-run`.
- "Flag every workload without a VPA (cost optimization)." → `guardrails install --check autoscale-vpa-coverage`.
- "Catch Java services whose heap doesn't fit their limit." → `guardrails install --check autoscale-runtime-memory`.
- "Which autoscalers are flagged?" → `cub manage guardrails status`.

## Do not load for

- Read-only findings — use **autoscale-findings**.
- Fixing autoscaling — use **autoscale-edit**.
- General Trigger/ValidationError mechanics beyond this pack — use `triggers-and-applygates`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. The user has permission to create the policy Space and Triggers, and to update in-scope Spaces' WhereTrigger.

## The loop

1. **Preview** with `--dry-run`: `cub manage autoscale guardrails install --dry-run` — prints the Triggers, which Spaces it would wire, which are already wired, and which it skips (with the reason).
2. **Install** by running it without `--dry-run`: `cub manage autoscale guardrails install` (and `cub manage guardrails install --where-target <filter>` for schema validation; the basic pack has rules for Targets, so it needs `--where-target`, `''` for none). The Triggers are `Warn=true` (advisory). Promote one to blocking with `cub manage guardrails update <slug> --enforce`. Re-running `install` keeps each rule's priority and enforcement date unless it is given `--priority` or `--enforced-by`, which set them on every rule of the group, including rules changed since with `guardrails update`. Leave them off a re-run; change one rule with `cub manage guardrails update <rule> --priority <p>`.
3. **Check** what's flagged: `cub manage guardrails status`.
4. **Fix** flagged autoscalers via **autoscale-edit**, then re-check.

## Exceptions

A resource that is meant to break one rule is excepted from it with an annotation naming the rule, whose value says why:

```yaml
metadata:
  annotations:
    exceptions.guardrails.confighub.com/autoscale-not-pinned: "batch queue: fixed size by design"
```

That rule's Trigger skips the resources carrying it; the other rules still check them. Adding one is a config change for the user to make deliberately (`cub manage guardrails exception add <space>/<unit> --rule <rule> --reason "<why>"`, with `--resource <type>/[<namespace>/]<name>`, as in `apps/v1/Deployment/shop/web`, when the Unit holds more than one resource), not a way to silence a warning. `cub manage guardrails exception list` shows every resource excepted from a rule and the reason recorded; `exception remove` takes one away.

## Stop conditions

- A Space is skipped (its own Triggers, a custom WhereTrigger, or a TriggerFilterID) — report it; wiring it means adding the `autoscale` group to that Space's existing selection, not overwriting it.
- The user wants a blocking gate now — install advisory first, verify, then `cub manage guardrails update <rule> --enforce`.

## Tool boundary

Allowed: `cub manage autoscale guardrails install` and `cub manage guardrails install` (`--dry-run` previews), `status`. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release. Fixing flagged autoscalers is **autoscale-edit**.

## References

- `cub manage autoscale guardrails install --help`, `cub manage guardrails install --help`, `cub manage guardrails status --help`.
- Companion skills: **autoscale-edit**, **autoscale-findings**, `triggers-and-applygates`.
