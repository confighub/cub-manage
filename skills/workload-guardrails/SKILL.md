---
name: workload-guardrails
description: 'Install and check the workload guardrail rules (memory limits, non-root, read-only root filesystem, image tags, PDB coverage). Not for scoring (workload-audit/findings) or fixes (workload-harden).'
phase: act
allowed-tools: Bash(cub manage workload --help) Bash(cub manage workload * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage workload guardrails) Bash(cub manage workload guardrails *) Bash(cub manage guardrails status *) Bash(cub manage guardrails exception list *)
---

# workload-guardrails

Turn workload-readiness policy into **enforcement** — advisory ValidationWarnings (promotable to blocking ValidationErrors) that fire in the normal apply pipeline. Two subcommands:

- **`guardrails install`** — creates the `common` Space, seven `Warn=true` Triggers, labeled `Pack: workload`, then adds the `workload` group to each in-scope Space's `WhereTrigger`. `--dry-run` previews it.
- **`cub manage guardrails status`** — lists Units carrying workload-readiness ValidationWarnings or ValidationErrors.

## Why this matters

The manager can't set ValidationWarnings directly — only a failed Trigger can. The pack's rules are grouped by area — Pod Security, hardening, resources, reliability and images — and `cub manage workload guardrails --help` lists them all; `cub manage guardrails status --by-rule` shows where each stands. Beyond the rules described here, it checks container runtime sockets and sensitive host paths, writable hostPath mounts, NET_RAW, group 0, the default ServiceAccount, port 22, CPU and memory requests, emptyDir size limits, readiness probes, identical liveness and readiness probes, PodDisruptionBudgets' unhealthy pod eviction, replicas in prod Spaces, rolling updates, bare Pods, Job cleanup, allowed registries (given with `--param allowed-registries.registries=...`) and frozen registries; `high-uid`, `ephemeral-storage`, `memory-request-equals-limit`, `liveness-probe`, `priority-class` and `image-digest` are optional (`--check` or `--all`). Six of the rules are plain **per-resource** checks (a single Unit answers them): `workload-has-limits`, `workload-runs-nonroot`, `workload-readonly-root-filesystem` (each container sets `securityContext.readOnlyRootFilesystem: true`), `workload-termination-message-policy` and `workload-database-statefulset` (a Deployment or ReplicaSet running a database image such as postgres, mysql or mongo) are `vet-cel`, and `workload-explicit-image-tag` is `vet-images`, warning on an image with no image tag or digest, or the `latest` image tag. Two more run `vet-pod-security-standard` on Pods and every resource with a pod template: `workload-pod-security-baseline` (11 checks, such as `privileged` and `host-path-volumes`) and `workload-pod-security-restricted` (5 checks, such as `allow-privilege-escalation` and `run-as-user`; `run-as-non-root` is optional, since `workload-runs-nonroot` checks the same; the rule skips the resources excepted from `workload-runs-nonroot`, which cannot meet restricted). Each finding names the Pod Security check it fails, and `cub manage guardrails update <rule> --separate <check>` moves one check into a rule of its own, to enforce or except it apart from its level. **`workload-pdb-coverage`** depends on another Unit — whether a *matching* PDB exists there — so its Trigger reads the PodDisruptionBudgets of the Units released to the same Target, which each Space selects for itself; adding a budget re-runs it on the workloads that read it. `install` is conservative: it skips Spaces that already select Triggers their own way (their own Triggers, a custom WhereTrigger, or a TriggerFilterID) rather than clobbering them.

## When to use

- "Enforce workload readiness across the fleet." → `guardrails install --dry-run`, then without `--dry-run`.
- "Block / warn on workloads with no memory limit or running as root." → the `install`ed vet-cel Triggers.
- "Require a read-only root filesystem." → the `install`ed `workload-readonly-root-filesystem` Trigger; a container that must write to its root filesystem gets an emptyDir where it writes, or an exception.
- "Warn on images with no image tag or the `latest` image tag." → the `install`ed vet-images Trigger.
- "Flag databases deployed as a Deployment instead of a StatefulSet." → the `install`ed `workload-database-statefulset` Trigger.
- "Warn on workloads with no PDB." → the `install`ed `workload-pdb-coverage` Trigger, which reads the PodDisruptionBudgets of the Units released to the same Target. A Unit with no Target passes it.
- "Which workloads are flagged?" → `cub manage guardrails status`.

## Do not load for

- Read-only scoring — use **workload-audit** / **workload-findings** / **workload-availability**.
- Fixing a workload — use **workload-harden** (single) / **workload-fleet** (bulk).
- General Trigger/ValidationError mechanics beyond this pack — use `triggers-and-applygates`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. The user has permission to create the policy Space and Triggers, and to update in-scope Spaces' WhereTrigger.

## The loop

1. **Preview** the pack and wiring (dry-run — the default):
   ```bash
   cub manage workload guardrails install --dry-run
   ```
   It prints the Triggers, which Spaces it would wire, which are already wired, and which it skips (with the reason), and which Targets it would wire for the rules that run at Release.
2. **Install** by running it without `--dry-run`:
   ```bash
   cub manage workload guardrails install --where-target "Slug = 'prod-oci'"
   ```
   The pack has rules for Targets, so `install` needs `--where-target`: without it every Target that selects no Triggers would be wired, and `--where-target ''` wires none. Read the Targets the dry run lists before choosing the filter. Triggers are `Warn=true` (advisory). Promote one to blocking later with `cub manage guardrails update <slug> --enforce`. Re-running `install` keeps each rule's priority and enforcement date unless it is given `--priority` or `--enforced-by`, which set them on every rule of the group, including rules changed since with `guardrails update`. Leave them off a re-run; change one rule with `cub manage guardrails update <rule> --priority <p>`.
3. **Check** what's flagged: `cub manage guardrails status`.
4. **Fix** flagged workloads via **workload-harden** / **workload-fleet**, then re-check.

## Exceptions

A resource that is meant to break one rule is excepted from it with an annotation naming the rule, whose value says why:

```yaml
metadata:
  annotations:
    exceptions.guardrails.confighub.com/workload-runs-nonroot: "vendor image needs root; tracked in SEC-123"
```

That rule's Trigger skips the resources carrying it; the other rules still check them. Adding one is a config change for the user to make deliberately (`cub manage guardrails exception add <space>/<unit> --rule <rule> --reason "<why>"`, with `--resource <type>/[<namespace>/]<name>`, as in `apps/v1/Deployment/shop/web`, when the Unit holds more than one resource), not a way to silence a warning. `cub manage guardrails exception list` shows every resource excepted from a rule and the reason recorded; `exception remove` takes one away.

A resource can instead declare what it is for, with an intent that several rules honor: `intent.guardrails.confighub.com/minimize-cost` on a workload deliberately run with a single replica and no resource requests or limits excepts it from `replicas`, `requests`, `workload-has-limits` and `workload-pdb-coverage`, and from `replicas-spread` in the scheduling group; on a HorizontalPodAutoscaler, from `autoscale-min-replicas`. Declaring one is likewise the user's decision (`cub manage guardrails intent add <space>/<unit> --intent <intent> --reason "<why>"`); `cub manage guardrails intent list` shows which resources declare which intents, and the rules honoring each.

## Stop conditions

- A Space is skipped (its own Triggers, a custom WhereTrigger, or a TriggerFilterID) — report it; wiring it means adding the `workload` group to that Space's existing selection (a `triggers-and-applygates` task), not overwriting it.
- The user wants a blocking gate now — install advisory first, verify, then `cub manage guardrails update <rule> --enforce` for the specific rule.

## Tool boundary

Allowed: `guardrails install` (`--dry-run` previews), `status`. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release. Fixing flagged workloads is **workload-harden** / **workload-fleet**.

## References

- `cub manage workload guardrails --help`, `… install --help`, `… status --help`.
- Companion skills: **workload-harden**, **workload-fleet**, **workload-availability**, `triggers-and-applygates`.
