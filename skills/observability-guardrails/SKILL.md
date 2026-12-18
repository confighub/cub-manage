---
name: observability-guardrails
description: 'Install and check the guardrail rule that warns on metrics Services no ServiceMonitor scrapes. Not for one-off findings (observability-findings) or fixes (observability-instrument).'
phase: act
allowed-tools: Bash(cub manage observability --help) Bash(cub manage observability * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage observability guardrails) Bash(cub manage observability guardrails *) Bash(cub manage guardrails status *) Bash(cub manage guardrails exception list *)
---

# observability-guardrails

Turn the ServiceMonitor-coverage gap into **enforcement** — an advisory ValidationWarning (promotable to a blocking ValidationError) that fires in the normal apply pipeline.

- **`guardrails install`** — creates the `common` Space, `Warn=true` `vet-cel` Triggers (`observability-servicemonitor-coverage`, and `servicemonitor-selects`, which warns on a ServiceMonitor selecting no Service on its cluster), labeled `Pack: observability`, then adds the `observability` group to each in-scope Space's `WhereTrigger`. `--dry-run` previews it.
- **`cub manage guardrails status`** — lists Units carrying observability ValidationWarnings or ValidationErrors.

## Why this matters

ServiceMonitor coverage is a **cross-Unit** property: the ServiceMonitor and the Service are separate Units. The Trigger reads the ServiceMonitors of the Units released to the same Target as the Service's Space, which each Space selects for itself, so adding or changing a ServiceMonitor re-runs it on the Services that read it. A Unit with no Target is on no known cluster, so it passes. `install` is conservative — it skips Spaces that already select Triggers their own way rather than clobbering them.

## When to use

- "Enforce that metrics Services are scraped." → `guardrails install --dry-run`, then without `--dry-run`, and the `prometheus` intent on each Service Prometheus is to scrape, which opts it into the coverage rule.
- "Warn on Services with no ServiceMonitor." → the `install`ed Trigger.
- "Which Services are flagged?" → `cub manage guardrails status`.

## Do not load for

- Read-only findings — use **observability-findings**.
- Fixing coverage — use **observability-instrument**.
- General Trigger/ValidationError mechanics beyond this pack — use `triggers-and-applygates`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. The user has permission to create the policy Space and Trigger, and to update in-scope Spaces' WhereTrigger.

## The loop

1. **Preview** with `--dry-run`: `cub manage observability guardrails install --dry-run`.
2. **Install** by running it without `--dry-run`. The Trigger is `Warn=true` (advisory); promote to blocking with `cub manage guardrails update observability-servicemonitor-coverage --enforce`. Re-running `install` keeps each rule's priority and enforcement date unless it is given `--priority` or `--enforced-by`, which set them on every rule of the group, including rules changed since with `guardrails update`. Leave them off a re-run; change one rule with `cub manage guardrails update <rule> --priority <p>`.
3. **Check**: `cub manage guardrails status`.
4. **Fix** flagged Services via **observability-instrument**, then re-check.

## Exceptions

A resource that is meant to break one rule is excepted from it with an annotation naming the rule, whose value says why:

```yaml
metadata:
  annotations:
    exceptions.guardrails.confighub.com/observability-servicemonitor-coverage: "scraped by the sidecar, not a ServiceMonitor"
```

That rule's Trigger skips the resources carrying it; the other rules still check them. Adding one is a config change for the user to make deliberately (`cub manage guardrails exception add <space>/<unit> --rule <rule> --reason "<why>"`, with `--resource <type>/[<namespace>/]<name>`, as in `apps/v1/Deployment/shop/web`, when the Unit holds more than one resource), not a way to silence a warning. `cub manage guardrails exception list` shows every resource excepted from a rule and the reason recorded; `exception remove` takes one away.

`observability-servicemonitor-coverage` is opt-in: it checks only the Services declaring the `prometheus` intent, `intent.guardrails.confighub.com/prometheus`, and no other Service. Declaring it on a Service Prometheus is meant to scrape is the user's decision (`cub manage guardrails intent add <space>/<unit> --resource v1/Service/<namespace>/<name> --intent prometheus`); `cub manage guardrails intent list --intent prometheus` lists the Services declaring it.

## Stop conditions

- A Space is skipped (its own Triggers, a custom WhereTrigger, or a TriggerFilterID) — report it; wiring it means adding the `observability` group to that Space's existing selection, not overwriting it.
- The user wants a blocking gate now — install advisory first, verify, then `cub manage guardrails update <rule> --enforce`.

## Tool boundary

Allowed: `guardrails install` (`--dry-run` previews), `status`. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release. Fixing coverage is **observability-instrument**.

## References

- `cub manage observability guardrails --help`, `… install --help`, `… status --help`.
- Companion skills: **observability-instrument**, **observability-findings**, `triggers-and-applygates`.
