---
name: rbac-edit
description: 'Change one Unit''s RBAC: add or remove a verb, resource or subject, or narrow a ClusterRole, such as taking away cluster-wide Secret read and granting it in one namespace, in each of its variants. Not for many different Units at once (rbac-fleet) or finding what to change (rbac-findings).'
phase: act
allowed-tools: Bash(cub manage rbac --help) Bash(cub manage rbac * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage rbac snapshot *) Bash(cub manage rbac list *) Bash(cub manage rbac objects) Bash(cub manage rbac objects *) Bash(cub function get *) Bash(cub unit diff *) Bash(cub unit data *) Bash(cub unit get *) Bash(cub manage profile list *) Bash(cub manage profile install *) Bash(cub manage profile apply *) Bash(cub manage rbac fleet-edit *) Bash(cub function set *) Bash(cub resource list *) Bash(cub unit create *)
---

# rbac-edit

Apply a single structured change to one RBAC Unit — add/remove a verb or a resource on a role rule, or add/remove a subject on a binding. Each change is an `rbac-*` profile in the shared profile library: a parameterized server-side `set-yq` Invocation that modifies the literal YAML in place (comments and formatting preserved), applied with `cub manage profile apply`, which supplies only the variable values as `--param`s. `--dry-run` previews the change; it is written when you run it with a `--change-desc`.

## Why this matters

This is the safe write path for RBAC: structured edits instead of hand-editing YAML, a diff preview before any write, a recorded change description for provenance, and no gate-bypassing. The edit only changes ConfigHub's stored config (a new revision); rolling it out to a cluster is a separate, deliberate step.

## When to use

- "Give the `viewer` ClusterRole `get` on pods" → `rbac-add-verb`.
- "Remove the wildcard verb / drop `deletecollection` from this role" → `rbac-remove-verb`.
- "Stop this ClusterRole reading Secrets" → `rbac-remove-resource` with `resource=secrets`; "let it read ConfigMaps too" → `rbac-add-resource`. Before removing a resource, check what uses the role: a component that still reads it gets 403s (Grafana's sidecars, for example, read Secrets unless their `RESOURCE` env var is `configmap`). If something still needs the access in one namespace, grant it there (below).
- "Add the `oncall` group to the `admins` binding" → `rbac-add-subject`.
- "Revoke `alice` from `breakglass`" → `rbac-remove-subject`; "remove the `ci` service account" → `rbac-remove-service-account`.

## Do not load for

- Finding/inspecting RBAC — use **rbac-audit** (`list`) or **rbac-whocan**.
- Installing/enforcing policy guardrails — use **rbac-guardrails**.
- Publishing or rolling out the change — that's `cub release publish <space>` (the **release-publish** skill); this skill only edits stored config.
- The same edit across many different Units, such as every binding that names a group — use **rbac-fleet**. One Unit's variants in several Spaces stay here (**Every variant in one command**).
- Whole-Unit rewrites or non-RBAC fields — use `cub`/cub-mutate directly.

## Preflight gates

1. `cub manage preflight` succeeds (cub installed, ConfigHub session valid). If not, ask the user to run `cub auth login` and retry.
2. The profile library exists. It is seeded once per organization with `cub manage profile install` (re-running it brings every profile up to date). If an apply fails because the profile is not found, run `cub manage profile install` and retry; `cub manage profile list` shows each profile's parameters.
3. The user has Edit permission on the target Unit, and Use on the profile's Invocation (UseChildren on the library's Space grants every profile). The write fails server-side otherwise: an error naming the Invocation and the grant it needs is for the user to act on, so report it; don't retry it, or work around it by hand-editing the YAML.

## The loop

1. **Locate the resource.** Find the Unit (`<space>/<unit>`) and the exact role/binding name with **rbac-audit** (`cub manage rbac list --kind ... --cluster ...`). For a verb or resource edit you also need the **rule index** within the role, in every variant you will edit. One command reads it from all of them:
   ```bash
   cub function get --space '*' --where "Slug = '<unit>' AND Space.Slug LIKE '<prefix>-%'" \
     get-yq 'select(.kind == "ClusterRole") | .rules | to_entries | .[] | "rule " + (.key | tostring) + ": " + (.value.resources // [] | join(",")) + " [" + (.value.verbs | join(",")) + "]"'
   ```
   See **Reading configuration** below for reading other values.
2. **Preview** with `--dry-run`; it prints the exact mutation diff and writes nothing. The same edit to the Unit in several Spaces, such as each cluster's variant, is one command (see **Every variant in one command**):
   ```bash
   cub manage profile apply rbac-add-verb <space>/<unit> --param roleKind=ClusterRole --param role=viewer --param rule=0 --param verb=get --dry-run
   cub manage profile apply rbac-remove-verb <space>/<unit> --param roleKind=ClusterRole --param role=admin --param rule=0 --param 'verb=*' --dry-run
   cub manage profile apply rbac-remove-resource <space>/<unit> --param roleKind=ClusterRole --param role=grafana --param rule=0 --param resource=secrets --dry-run
   cub manage profile apply rbac-add-subject <space>/<unit> --param bindingKind=ClusterRoleBinding --param binding=viewers --param subjectKind=Group --param subject=oncall --dry-run
   cub manage profile apply rbac-remove-service-account <space>/<unit> --param bindingKind=RoleBinding --param binding=rb --param namespace=apps --param serviceAccount=ci --dry-run
   ```
3. **Confirm the diff** with the user (or against the stated intent). If it's not what was asked, adjust the parameters — don't write a wrong diff.
4. **Commit** with a real change description that captures the user's request and any clarifications:
   ```bash
   cub manage profile apply rbac-add-verb <space>/<unit> --param roleKind=ClusterRole --param role=viewer --param rule=0 --param verb=get \
     --change-desc "grant viewer get on pods (ticket OPS-12)"
   ```
5. **Stop.** The edit created a new revision; it is NOT released (the report ends by saying so). If the user wants it live, hand off to **release-publish** (`cub release publish`), which respects ValidationErrors.

## Narrowing a cluster-wide grant to one namespace

To replace a ClusterRole's cluster-wide access with access in one namespace:

1. Find what depends on it. **`cub manage rbac objects --kind Secret`** (or `ConfigMap`) lists every cluster's objects of that kind in one request, with the workloads that read each: by name, in a volume or env, or by label, through a k8s-sidecar container (READ BY). Narrow it with `--cluster`, `--namespace`, `--label KEY=VALUE`; `--unread` lists what nothing in ConfigHub reads. Reading each Unit's data in turn takes far longer.
   - **ConfigHub holds what is declared, not everything on the cluster.** Some objects are created on the cluster by another resource, and only that resource is in ConfigHub: an ExternalSecret creates a Secret with the labels of `spec.target.template.metadata.labels`, a SealedSecret one with `spec.template.metadata.labels`, a cert-manager Certificate one with `spec.secretTemplate.labels`. `rbac objects` lists those too, with CREATED BY naming the generator. Generators of other kinds it does not know; `cub resource list --where "<condition>"` searches every Unit's resources for them.
   - Programs other than k8s-sidecar that read objects through the API are not seen; `cub manage rbac who-can list secrets` lists who may.
2. Remove the resource from the ClusterRole with `rbac-remove-resource`, in every variant at once with `fleet-edit --where`. Change what read it, such as a sidecar's `RESOURCE` env var, with `cub function set --where` in the same way.
3. Grant it in the namespace with a Role and a RoleBinding to the same subject, as a new Unit in the Space holding the ClusterRole: `cub unit create --space <space> <unit> role.yaml --change-desc "…"`. Like an edit, it is not released: a release of the Space delivers it to the Space's release Target, which the command names.
4. Write both with the same `--change-desc`, and check each variant: a namespace or label that differs between clusters needs its own grant.

## Every variant in one command

When the same edit goes to a Unit in several Spaces, such as each cluster's variant, make it once, with a `--where` that selects the Unit in each of them, rather than once per Space. One command is one change to review, with one change description, and it takes a single step:

- **A profile**: `cub manage rbac fleet-edit --profile <profile> --where …` applies it to every Unit `--where` selects:
  ```bash
  cub manage rbac fleet-edit --profile rbac-remove-resource --where "Slug = '<unit>' AND Space.Slug LIKE '<prefix>-%'" \
    --param roleKind=ClusterRole --param role=<role> --param rule=0 --param resource=secrets --dry-run
  ```
  then the same with `--change-desc "…"` in place of `--dry-run`. Its parameters are the same for every Unit, so check first that the rule index is too (the rule index read in step 1 of **The loop** shows it for each variant); a variant where it differs gets its own `profile apply`.
- **A function**, such as setting a container's env var: `cub function set --where …` runs it on every Unit `--where` selects, in every Space when `--space` is left out:
  ```bash
  cub function set --where "Slug = '<unit>' AND Space.Slug LIKE '<prefix>-%'" --dry-run -o mutations set-env <container> RESOURCE=configmap
  ```
  then with `--change-desc "…"` in place of `--dry-run -o mutations`.

A variant that needs something different is left out with another clause, `AND Space.Slug != '<space>'`, or the ones to change are named with `Space.Slug IN ('<space>', '<space>')`. Give it its own command.

## Reading configuration

Read the values a decision needs, not whole Units:

- **`cub function get … get-yq '<expr>'`** runs a yq expression on every Unit `--where` selects, across Spaces with `--space '*'`, and prints each answer under its `<space>/<unit>`: one command for every cluster's variant, as in the rule index above. A sidecar's settings, for example: `get-yq '.spec.template.spec.containers[] | select(.name | test("^grafana-sc")) | .name + ": " + ([.env[] | .name + "=" + (.value // "")] | join(" "))'`.
- **`cub unit diff --space <space> <unit> --with-unit <other-space>/<unit> -o mutations`** says how one variant differs from another, field by field.
- **`cub unit data`** prints a whole Unit. Keep it for a small Unit you need whole, such as the Role you are about to create from.

## Least privilege

Least privilege is the narrowest scope that still works, not only the fewest resources:

- **Namespace.** When everything a binding's subjects use is in one namespace, a RoleBinding there (to a Role, or to the ClusterRole) grants it, and a ClusterRoleBinding grants it in every namespace. Narrow the binding, not only the rules.
- **Resources and names.** A rule can name the objects it covers (`resourceNames`) when they are known and fixed; verbs a component does not use (`list`, `watch` for one that only `get`s by name) can go.
- **Per cluster.** Variants differ: grant each cluster what its own workloads use, and say which clusters kept wider access, and why.

Report what scope remains and why it could not be narrower.

## Profiles & parameters

- `rbac-add-verb` / `rbac-remove-verb`: `roleKind` (Role|ClusterRole), `role`, `rule` (index), `verb`.
- `rbac-add-resource` / `rbac-remove-resource`: `roleKind`, `role`, `rule` (index), `resource` (e.g. `secrets`). A removal leaves a rule with no `resources` (a `nonResourceURLs` rule) unchanged.
- `rbac-add-subject` / `rbac-remove-subject`: `bindingKind` (RoleBinding|ClusterRoleBinding), `binding`, `subjectKind` (User|Group), `subject`.
- `rbac-add-service-account` / `rbac-remove-service-account`: `bindingKind`, `binding`, `namespace`, `serviceAccount`.
- Every parameter is required. The adds are idempotent (no duplicates).
- A write needs `--change-desc`; `--dry-run` previews without one.

## Tool boundary

- Allowed: `cub manage profile apply` and `cub manage rbac fleet-edit` with an `rbac-*` profile (preview and write), `cub function set` for a setting of what used the access (preview and write), `cub unit create` for a namespaced Role and RoleBinding, `cub resource list`, `cub manage profile install` / `list`, read-only inspection (`cub manage rbac list/snapshot/objects`, `cub function get`, `cub unit diff`, `cub unit data/get`).
- Not allowed: bypassing gates, publishing a Release, deleting Units, raw `kubectl`/hand-edited YAML.

## Stop conditions

- The previewed diff doesn't match the intent — fix the parameters, never write a wrong change.
- The write fails on permission or a gate — report the server message; do not try to bypass it.
- The user wants the change live — hand off to **release-publish**.

## Safety

RBAC edits are high-stakes. Be especially careful with edits that touch `cluster-admin`, wildcard verbs/resources, or privilege-escalation verbs (escalate/bind/impersonate), and with removing a subject that could lock the operator out. Surface these in the confirmation step.

## References

- `cub manage profile apply --help`, `cub manage profile list`.
- Companion skills: **rbac-fleet**, **rbac-audit**, **rbac-whocan**, **rbac-findings**, **rbac-guardrails**, and **release-publish** (to roll out).
