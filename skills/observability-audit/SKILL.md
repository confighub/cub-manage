---
name: observability-audit
description: 'List ServiceMonitors, Services that expose metrics, and telemetry sidecars in ConfigHub. Not for gaps (observability-findings) or fixes (observability-instrument).'
phase: verify
allowed-tools: Bash(cub manage observability --help) Bash(cub manage observability * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage observability snapshot) Bash(cub manage observability snapshot *) Bash(cub manage observability list) Bash(cub manage observability list *) Bash(cub manage observability coverage) Bash(cub manage observability coverage *) Bash(cub manage observability sidecars) Bash(cub manage observability sidecars *)
---

# observability-audit

Inventory the observability resources ConfigHub holds across the fleet — ServiceMonitors, Services, and telemetry sidecars — and see which metrics-exposing Services are actually scraped. Read-only.

## Why this matters

Prometheus **ServiceMonitor coverage** is a cross-Unit property: the ServiceMonitor and the Service it selects live in separate Units, so a per-Unit validator can't tell whether a metrics Service is scraped. `cub manage observability` loads a fleet snapshot and joins them. Analysis is over **ConfigHub-managed Units only**. A Service is considered metrics-exposing if it has a port named metrics/http-metrics/monitoring/prometheus/telemetry or a `prometheus.io/scrape=true` annotation. Output is a table; `-o json` gives JSON to parse.

## When to use

- "What ServiceMonitors / Services do we have?" → `snapshot`, `list`.
- "Which Services expose metrics, and are they scraped?" → `coverage` (`--issues-only` for gaps).
- "Which workloads have an otel sidecar?" → `sidecars` (`--issues-only`, `--sidecar`).
- "Per-cluster observability counts." → `snapshot`.

## Do not load for

- The ranked gap list — use **observability-findings**.
- Adding a ServiceMonitor or sidecar — use **observability-instrument**.
- Enforcement — use **observability-guardrails**.
- Live cluster state — `kubectl`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.

## The toolkit

- `cub manage observability snapshot` — per-cluster ServiceMonitor / Service / metrics-Service / workload counts.
- `cub manage observability coverage` — per metrics-Service, the covering ServiceMonitor (or MISSING).
- `cub manage observability sidecars` — per workload, telemetry-sidecar presence.
- `cub manage observability list` — ServiceMonitor + Service explorer.

Scope server-side with `--where` + `--component` and the label shorthands (`--environment`, …); `--cluster` / `--namespace` are client-side.

## Stop conditions

- Snapshot empty — report it; suggest widening scope or checking `cub auth status`.
- The question is the ranked gap list or a fix — hand off to **observability-findings** / **observability-instrument**.

## Tool boundary

Read-only. Never use `kubectl` to answer a ConfigHub-state question.

## References

- `cub manage observability snapshot --help`, `… coverage --help`, `… sidecars --help`, `… list --help`.
- Companion skills: **observability-findings**, **observability-instrument**.
