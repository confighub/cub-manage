---
name: rbac-audit
description: 'List the Roles, ClusterRoles, bindings and ServiceAccounts in ConfigHub, per cluster. Not for who-can questions (rbac-whocan) or risks (rbac-findings).'
phase: verify
allowed-tools: Bash(cub manage rbac --help) Bash(cub manage rbac * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage rbac snapshot) Bash(cub manage rbac snapshot *) Bash(cub manage rbac list) Bash(cub manage rbac list *) Bash(cub manage rbac objects) Bash(cub manage rbac objects *)
---

# rbac-audit

Inventory and browse the Kubernetes RBAC config (Role, ClusterRole, RoleBinding, ClusterRoleBinding, ServiceAccount) that ConfigHub holds across the fleet. This is the "what do we have / show me" surface; it never mutates.

## Why this matters

ConfigHub stores RBAC as data, so the whole fleet's RBAC is queryable like a database instead of `kubectl get` against each cluster. `cub manage rbac` loads a fleet snapshot (every Kubernetes/YAML Unit's RBAC resources, joined with Space/Target metadata) and answers inventory questions over it. Clusters are ConfigHub Targets, named by Target slug, or `<space>/<slug>` where Targets in more than one Space share the slug; Units whose Space has no release Target are under `None`. Output is a table; `-o json` gives JSON to parse.

## When to use

- "What RBAC do we have across the fleet?" / "audit our RBAC footprint."
- "List every ClusterRoleBinding" / "show all Roles in namespace X" / "all ServiceAccounts on cluster Y."
- "How many roles/bindings/service accounts per cluster?" / "which clusters carry RBAC?"
- "How many Units are gated or unapplied?" (per-cluster, from `snapshot`).

## Do not load for

- "Who can VERB RESOURCE?" or "what can SUBJECT do?" — effective-access (use **rbac-whocan**).
- "Is our RBAC risky / any wildcards / cluster-admin / orphans?" — hygiene (use **rbac-findings**).
- Live cluster RBAC not in ConfigHub — `kubectl get clusterrolebindings`. Objects other resources create on the cluster (the Secret of an ExternalSecret, SealedSecret or cert-manager Certificate) are not in ConfigHub either; their generators are, and `cub manage rbac objects` lists what they create (below).
- ConfigHub's own per-entity permissions — out of scope for cub manage rbac.

## Preflight gates

1. `cub manage preflight` succeeds — it confirms the `cub` CLI is installed and the ConfigHub session is valid against the server. If it fails, ask the user to run `cub auth login` (an interactive browser sign-in an agent cannot complete), then retry.

## The toolkit

### Fleet inventory — `cub manage rbac snapshot`

Per-cluster counts of Roles / ClusterRoles / RoleBindings / ClusterRoleBindings / ServiceAccounts, plus Units, gated Units, and unapplied Units. Canonical base/policy Spaces are excluded.

```bash
cub manage rbac snapshot -o json         # JSON
cub manage rbac snapshot                 # table + totals line
```

### Explorer — `cub manage rbac list`

Every RBAC resource across the fleet with its cluster, Space, and Unit. Canonical definitions are included and flagged.

```bash
cub manage rbac list                                   # all resources
cub manage rbac list --kind ClusterRoleBinding         # one kind
cub manage rbac list --cluster prod-use2-oci           # one cluster
cub manage rbac list --kind Role --namespace payments  # kind + namespace
```

Client-side display filters on `list`: `--kind` (Role | ClusterRole | RoleBinding | ClusterRoleBinding | ServiceAccount), `--cluster` (a Target slug, `<space>/<slug>` where Targets in several Spaces share the slug, or `None`), `--namespace`. These narrow the printed rows, not the server query.

### Secrets and ConfigMaps, and what reads them — `cub manage rbac objects`

Every cluster's Secrets and ConfigMaps, including the Secrets an ExternalSecret, SealedSecret or cert-manager Certificate creates on the cluster (CREATED BY), with the workloads that read each: API READERS, which find it by label through the Kubernetes API and so need RBAC access (k8s-sidecar containers), and POD REFERENCES, which name it in a volume or env and need none. Objects of one namespace that the same containers find by label are one line with their number; `--all` lists each. It never shows data. For what one ServiceAccount's workloads read, use `cub manage rbac uses` (**rbac-whocan**).

```bash
cub manage rbac objects --kind Secret                              # every Secret, and its readers
cub manage rbac objects --kind Secret --label team=payments         # by label
cub manage rbac objects --kind Secret --unread                     # read by nothing in ConfigHub
```

### Scoping the fleet

Both commands scope the fleet server-side with a single ConfigHub Unit `--where` filter. Because one Unit filter can reference Unit, Space, and Target attributes, there is no separate Space/Target filter:

- `--where "Unreleasable = false"` — by any Unit/Space/Target attribute (Slug, Labels.*, Space.*, Target.*).
- `--where "Slug = 'rbac'"` — by Unit slug across the fleet.
- `--component <slug>` (compiles to `Space.ComponentID = '<id>'`), and label shorthands over `Space.Labels.*`: `--environment`, `--region`, `--owner`, `--layer`, `--variant` (e.g. `--environment prod`).

ConfigHub `where` is flat AND-only — no parentheses, no OR (a parenthesized clause fails with `invalid attribute name`); the shorthands AND onto any `--where`. Prefer scoping server-side with `--where` over filtering a long report afterwards.

> Base/template Units live in Spaces with no release Target, so they group under `None`.

## Working with output

`-o json` gives JSON to pipe into `jq` for counts, grouping, and extraction. Examples:

```bash
# Clusters sorted by binding count
cub manage rbac snapshot -o json | jq -r '.clusters | sort_by(-.roleBindings-.clusterRoleBindings)[] | "\(.cluster)\t\(.roleBindings+.clusterRoleBindings)"'

# Every ClusterRoleBinding name on one cluster
cub manage rbac list --kind ClusterRoleBinding --cluster prod-use2-oci -o json | jq -r '.[].name'
```

## Stop conditions

- Snapshot is empty (no Kubernetes/YAML Units in scope) — report that and suggest widening scope or checking `cub auth status` / org context.
- The question is about effective access or risk — hand off to **rbac-whocan** / **rbac-findings**.

## Tool boundary

Read-only. `cub manage rbac` here is inventory/explorer only; it makes no changes. Mutations are a separate (future) write skill. Never reach for `kubectl` to answer a ConfigHub-state question.

## References

- `cub manage rbac snapshot --help`, `cub manage rbac list --help` — full flag reference.
- Companion skills: **rbac-whocan** (effective access), **rbac-findings** (hygiene).
