---
name: observability-instrument
description: 'Add a ServiceMonitor for a Service, or inject a telemetry sidecar such as an OpenTelemetry collector, into one workload or many. Not for checks (observability-audit/findings).'
phase: act
allowed-tools: Bash(cub manage observability --help) Bash(cub manage observability * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage observability coverage *) Bash(cub manage observability sidecars *) Bash(cub manage observability findings *) Bash(cub manage observability ensure-servicemonitor *) Bash(cub manage observability inject-sidecar *) Bash(cub manage profile) Bash(cub manage profile *) Bash(cub manage observability fleet-edit *) Bash(cub unit get *)
---

# observability-instrument

Instrument workloads — as data; `--dry-run` previews. One workload, or across a selector via a profile.

- **`ensure-servicemonitor <space>/<service-unit>`** — make a ServiceMonitor Unit, `<service>-sm`, whose selector is derived from the Service's labels (fixes uncovered metrics Services); creates it, or brings an existing one up to date.
- **`inject-sidecar <space>/<unit> --image <img>`** — inject/replace an otel-collector sidecar via `set-path` (find-or-append the container by name).
- **`cub manage profile install | list | apply`** — the profile library (e.g. `otel-sidecar`, a parameterized `set-path` Invocation, `--param image=…`).
- **`fleet-edit --profile <slug> [--where …]`** — apply a profile across a selector in one operation.

All **edit/create Units but do not release them** — rolling out is a separate `cub release publish <space>`, which bundles the Space's Units for its release Target.

## Why this matters

ServiceMonitor coverage is a cross-Unit property, and a sidecar must be find-or-appended into a pod template by name — `cub manage observability` does both as data: `ensure-servicemonitor` makes a Unit derived from the Service (idempotent); `inject-sidecar` uses `set-path`'s associative find-or-append so a re-run replaces rather than duplicates. A write needs `--change-desc`, and `--dry-run` previews it; ValidationErrors are never bypassed.

## When to use

- "Add a ServiceMonitor for the checkout service." → `ensure-servicemonitor <space>/checkout`.
- "Inject an otel sidecar into web." → `inject-sidecar <space>/web --image otel/opentelemetry-collector:0.100` (or `cub manage profile apply otel-sidecar … --param image=…`).
- "Add the otel collector to every prod workload." → `fleet-edit --profile otel-sidecar --environment prod --param image=…`.

## Do not load for

- Read-only checks — use **observability-audit** / **observability-findings**.
- Enforcement Triggers — use **observability-guardrails**.
- Publishing the Space's Release — that is `cub release publish <space>`.

## Preflight gates

1. `cub manage preflight` succeeds. If it fails, ask the user to run `cub auth login` (interactive) and retry.
2. For `cub manage profile apply` / `fleet-edit`, the library exists — run `cub manage profile install` once if `cub manage profile list` is empty.
3. The user has write permission on the target Space(s).

## The loop

1. **See the gap**: `cub manage observability findings` / `coverage --issues-only` / `sidecars --issues-only`.
2. **Preview** (dry-run — the default):
   ```bash
   cub manage observability ensure-servicemonitor apptique-dev/frontend
   cub manage observability inject-sidecar apptique-dev/frontend --image otel/opentelemetry-collector:0.100
   ```
3. **Write** by running it again with `--change-desc` in place of `--dry-run` (summary + verbatim user prompt).
4. **Verify**: `cub manage observability coverage --namespace <ns>` / `sidecars --namespace <ns>`.
5. **Read the end of the write's report.** After a write it lists, per Unit, what the change withheld (`Withheld ... change(s)`: paths whose guards it was not cleared for), what the Link resolves it set off withheld after it (`After the write, ... withheld`), and the Unit's validation once its Triggers finish (`Validation of ... after the change`), each finding marked `(new)`, `(was there before)`, or `(new or there before: not known)` when the Revision before the write could not be read, which counts as new until a look at the Unit says otherwise; with `-o json`, `withheld`, `withheldAfterWrite` and `validation` on each outcome (a finding's `new` is null when not known), and `validationUnread` naming any read that failed. A rule in Warn mode does not block a Release, so a new finding (a label value the correctness rules refuse, say) goes out, and can fail the sync, unless it is read here: fix it before rolling out. A withheld path is part of the fix that did not land: tell the user the path and the guard, and leave applying it (`cub unit conflicts --apply --clearance ...`) or dismissing it to them, since the guard was set for a reason.
6. **Roll out** is a separate step — hand off to `release-publish`.

## Stop conditions

- `ensure-servicemonitor` refuses (Service has no labels, or no metrics port and no `--port`) — supply `--port`, or fix the Service.
- A ValidationError attaches. **Do not bypass** — fix via **triggers-and-applygates**.
- The user wants the change deployed — hand off to `release-publish`.

## Tool boundary

Allowed: `ensure-servicemonitor`, `inject-sidecar`, `cub manage profile`, `fleet-edit` (`--dry-run` previews; a write needs `--change-desc`), and the read commands. Not allowed: bypassing gates, `kubectl` mutations, publishing a Release.

## References

- `cub manage observability ensure-servicemonitor --help`, `… inject-sidecar --help`, `… profile --help`, `… fleet-edit --help`.
- Companion skills: **observability-audit**, **observability-findings**, `kubernetes-resources`, `triggers-and-applygates`, `release-publish`.
