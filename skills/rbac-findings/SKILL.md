---
name: rbac-findings
description: 'RBAC risks in ConfigHub: wildcards, escalation verbs, Secrets readable cluster-wide, cluster-admin bindings, orphaned bindings. Use for "who can read every Secret?" or an RBAC audit. Not for fixing them (rbac-edit) or who-can queries (rbac-whocan).'
phase: verify
allowed-tools: Bash(cub manage rbac --help) Bash(cub manage rbac * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage rbac findings) Bash(cub manage rbac findings *)
---

# rbac-findings

Run RBAC hygiene analyzers over the fleet's stored Kubernetes config and report issues, severity-ranked. Analysis-only: it never mutates and never enforces.

## Why this matters

ConfigHub stores RBAC as data, so hygiene checks run across every cluster at once from one snapshot — no per-cluster scanning. These findings are the *advisory* complement to enforcement: blocking bad RBAC at write time is done server-side with Triggers + ValidationErrors (a separate concern). Canonical base/policy Spaces are excluded so definitions don't produce phantom findings.

## The analyzers

| analyzer | severity | flags |
|---|---|---|
| `wildcard-rule` | high | `*` in a role's verbs, resources, or apiGroups |
| `privilege-escalation-verb` | high | `escalate` / `bind` / `impersonate` |
| `cluster-wide-secrets` | high | a ClusterRole that can read Secrets (or every core resource), without resourceNames, bound by a ClusterRoleBinding: every Secret in every namespace |
| `risky-grant` | medium | secrets, `pods/exec`+`pods/attach`, webhook/CRD writes |
| `cluster-admin-binding` | high (CRB) / medium (RB) | bindings to cluster-admin or an equivalent custom superuser role |
| `orphaned-binding` | medium | binding whose role does not exist on the cluster (builtins excluded) |
| `unbound-service-account` | low | ServiceAccount with no bindings in the snapshot |

## When to use

- "Audit our RBAC hygiene" / "show RBAC risks [in prod]."
- "Any wildcard roles?" / "find privilege escalation" / "who has cluster-admin?"
- "Any orphaned role bindings?" / "unused service accounts?"

## Do not load for

- Inventory / "list bindings" / "counts per cluster" (use **rbac-audit**).
- "Who can VERB RESOURCE?" / "what can SUBJECT do?" (use **rbac-whocan**).
- Actually blocking bad RBAC at write time — that's server-side Triggers/ValidationErrors (a write-side concern), not this read-only analyzer.
- Live cluster scanning — use a dedicated cluster scanner.

## Preflight gates

1. `cub manage preflight` succeeds (cub installed, ConfigHub session valid). If not, ask the user to run `cub auth login` and retry.

## Usage

```bash
cub manage rbac findings                          # all findings, severity-sorted
cub manage rbac findings --severity high          # high only
cub manage rbac findings --analyzer wildcard-rule
cub manage rbac findings --environment prod                    # scope to prod (label shorthand)
cub manage rbac findings --where "Unreleasable = false" # scope by any Unit/Space/Target attribute
```

Filters (client-side): `--severity` (high | medium | low), `--analyzer` (e.g. `cluster-admin-binding`), `--cluster`, `--namespace`. Scope the fleet with a single Unit `--where` filter, or the label shorthands `--component` / `--environment` / `--region` / `--owner` / `--layer` / `--variant` (each expands to `Space.Labels.<Key> = '<value>'`). ConfigHub `where` is flat AND-only — no parentheses, no OR; the shorthands AND onto any `--where`.

Each finding: severity, analyzer, cluster, namespace, kind, name, Space, Unit, and a message explaining the issue and remediation. With `-o json`, the report is `{findings, totals: {total, bySeverity, byAnalyzer}, filter}`.

## Triage workflow

1. Start with `cub manage rbac findings` for the ranked overview, or `-o json` for counts:
   ```bash
   cub manage rbac findings -o json | jq '.totals.bySeverity'
   cub manage rbac findings -o json | jq '.totals.byAnalyzer'
   ```
2. Drill into the highest severity first: `cub manage rbac findings --severity high`.
3. For a flagged binding/role, pivot to **rbac-whocan** to see who it actually grants, and to **rbac-audit** to inspect the resource.
4. Report findings with their Unit so the user knows where to remediate (the edit itself is **rbac-edit** / **rbac-fleet**, the `rbac-*` profiles, not this skill).

## Interpreting results

- Findings reflect ConfigHub's stored config, not live cluster state.
- `cluster-admin-binding` includes custom roles whose effective rules are `*/*/*` (true superusers), not just literal cluster-admin.
- `orphaned-binding` excludes Kubernetes builtins (`admin`/`edit`/`view`/`system:*`) and `cluster-admin`, which exist without a stored manifest.

## Stop conditions

- Zero findings — report a clean bill for the scope analyzed (note the scope).
- The user wants to *fix* a finding — that's a mutation; hand off to the write path (`cub` / future rbac-edit skill), don't edit here.

## Tool boundary

Read-only analysis. No mutations, no enforcement, no `kubectl`.

## References

- `cub manage rbac findings --help`.
- Companion skills: **rbac-audit** (inventory), **rbac-whocan** (effective access).
