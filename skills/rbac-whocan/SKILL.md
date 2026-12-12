---
name: rbac-whocan
description: 'Who can do VERB on RESOURCE, what a subject can do, through its bindings and roles as ConfigHub stores them, or what a ServiceAccount uses its access for. Not for the inventory (rbac-audit) or risks (rbac-findings).'
phase: verify
allowed-tools: Bash(cub manage rbac --help) Bash(cub manage rbac * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage rbac who-can *) Bash(cub manage rbac access *) Bash(cub manage rbac uses *)
---

# rbac-whocan

Effective-access queries over the fleet's Kubernetes RBAC, computed from the config ConfigHub holds — no cluster access required. Three questions:

- **who-can** — "who can VERB RESOURCE?" → every subject, on which cluster, granted by which rule and binding, in what namespace scope.
- **access** — "what can SUBJECT do?" → every role a subject holds, fleet-wide.
- **uses** — "what does this ServiceAccount use its access for?" → what its workloads are known to read through the Kubernetes API.

This is analysis-only; it never mutates.

## Why this matters

`cub manage rbac` mirrors the Kubernetes API server's authorization rules over stored config: verb/resource/apiGroup wildcards, resource vs. subresource (`pods/exec`), `resourceNames`, `nonResourceURLs`, RoleBinding→ClusterRole resolution, namespace scoping, and ClusterRole aggregation to a fixed point. So "who can delete secrets in prod" is answered the way the cluster would, but across every cluster at once.

Only `cluster-admin` is credited among Kubernetes built-in ClusterRoles (its rules are known without a manifest). Bindings to `admin`/`edit`/`view`/`system:*` are surfaced by **rbac-findings**, not invented as matches here.

## When to use

- "Who can {get,list,create,update,delete,deletecollection} RESOURCE [in NAMESPACE]?"
- "Who can exec into pods?" → `who-can create pods/exec`.
- "Who can bind/escalate/impersonate?" / "who can create clusterrolebindings?"
- "What can SUBJECT do?" / "what roles does the ci-deployer service account hold?"
- "Which subjects can reach secrets in payments?"
- "Does anything running as this service account need that access?"

## Do not load for

- Inventory / "list every binding" / "how many roles per cluster" (use **rbac-audit**).
- "Is this risky / any wildcards / orphans / cluster-admin?" (use **rbac-findings**).
- Live-cluster authorization checks — `kubectl auth can-i`.

## Preflight gates

1. `cub manage preflight` succeeds (cub installed, ConfigHub session valid). If not, ask the user to run `cub auth login` and retry.

## who-can — "who can VERB RESOURCE?"

```bash
cub manage rbac who-can <verb> <resource> [flags]

cub manage rbac who-can get secrets                         # core group, anywhere
cub manage rbac who-can create pods/exec --namespace payments
cub manage rbac who-can update deployments --api-group apps
cub manage rbac who-can create clusterrolebindings --api-group rbac.authorization.k8s.io
```

- `<resource>` is the plural name, optionally with a subresource (`pods/log`, `*/scale`).
- `--api-group` — omit for the core group; set for named groups (`apps`, `rbac.authorization.k8s.io`, …). A core-group rule will NOT match a named-group query and vice versa, so get the group right.
- `--cluster` — restrict to one cluster (a Target slug, or `<space>/<slug>` where Targets in several Spaces share the slug).
- `--namespace` — restrict to grants effective in that namespace (ClusterRoleBindings still apply; RoleBindings only in their own namespace).
- `--name` — honor `resourceNames` restrictions for a specific object.

Each result row: cluster, subject, scope (namespace or `cluster-wide`), the role, GRANTED BY, and the binding's Unit. GRANTED BY is the rule that grants the access: the Unit of the role that has it, the rule's index, and its resources and verbs, which is what an edit needs (**rbac-edit**). `cluster-admin` matches show `(builtin)`.

## access — "what can SUBJECT do?"

```bash
cub manage rbac access <subject>

cub manage rbac access User:alice@example.com
cub manage rbac access Group:oidc:developers
cub manage rbac access ServiceAccount:apps/ci-deployer    # ServiceAccount:namespace/name
```

Subject format is `Kind:Name`, or `ServiceAccount:namespace/name` for a ServiceAccount. ServiceAccounts are matched by namespace + name. `--cluster` restricts to one cluster, and `--namespace` to the grants effective in a namespace (its own and the cluster-wide ones). To discover subject names first, use **rbac-audit** (`cub manage rbac list`).

## uses — "what does this ServiceAccount use its access for?"

```bash
cub manage rbac uses <namespace>/<service account>
```

For each cluster, the workloads that run as it, and the Secrets and ConfigMaps their containers are known to look for through the Kubernetes API: where, by which setting, and what is there to find. Only containers whose settings say what they read (a k8s-sidecar's) are known; a workload without one is `not known`, which does not mean it reads nothing.

## Scoping & output

- Narrow the fleet with a single Unit `--where` filter (may reference Unit, Space, and Target attributes, e.g. `--where "Unreleasable = false"`), or the label shorthands `--component` / `--environment` / `--region` / `--owner` / `--layer` / `--variant` (each expands to `Space.Labels.<Key> = '<value>'`, e.g. `--environment prod`). ConfigHub `where` is flat AND-only — no parentheses, no OR; the shorthands AND onto any `--where`.
- `--cluster` and `--namespace` on `who-can` and `access` are client-side display filters (`--namespace` restricts to grants effective in that namespace), not part of the server query.
- A table by default; `-o json` for a program, such as `jq` for grouping and counting.

## Interpreting results

- Empty result = no stored grant matches — but note this reflects ConfigHub config, not necessarily the live cluster, and excludes uncredited builtins (`admin`/`edit`/`view`). Say so when it matters.
- A `(builtin)` row means access via `cluster-admin`.
- An `access` row marked `(unresolved)` means the bound role isn't in the snapshot (possibly a builtin or an orphan — see **rbac-findings**).

## Stop conditions

- The user wants inventory or risk analysis — hand off to **rbac-audit** / **rbac-findings**.
- The user needs live cluster truth — point to `kubectl auth can-i`.

## Tool boundary

Read-only analysis. No mutations, no `kubectl`.

## References

- `cub manage rbac who-can --help`, `cub manage rbac access --help`, `cub manage rbac uses --help`.
- Companion skills: **rbac-audit** (inventory), **rbac-findings** (hygiene).
