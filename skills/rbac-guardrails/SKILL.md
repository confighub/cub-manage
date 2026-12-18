---
name: rbac-guardrails
description: 'Install and check the RBAC guardrail rules (wildcards, privilege escalation, cluster-admin bindings). Not for one-off findings (rbac-findings) or edits (rbac-edit).'
phase: act
allowed-tools: Bash(cub manage rbac --help) Bash(cub manage rbac * --help) Bash(cub auth status) Bash(cub manage preflight) Bash(cub manage rbac findings *) Bash(cub manage rbac guardrails *) Bash(cub manage guardrails status *) Bash(cub manage guardrails exception list *)
---

# rbac-guardrails

Install and inspect a small pack of RBAC validation policies, defined once in a policy Space and enforced in each Space that opts into the `rbac` group. `--dry-run` previews the installation.

## The pack

| trigger | blocks |
|---|---|
| `rbac-no-wildcards` | wildcard verbs / resources / apiGroups in a Role/ClusterRole |
| `rbac-no-privilege-escalation` | `escalate` / `bind` / `impersonate` verbs |
| `rbac-no-cluster-admin-binding` | ClusterRoleBindings to `cluster-admin` |
| `rbac-secrets-cluster-wide` | a ClusterRole rule that can read Secrets (or every core resource), without resourceNames, granted by a ClusterRoleBinding: every Secret in every namespace. It reads the ClusterRoleBindings in the Unit and on the same Target |
| `rbac-binding-role-exists` | a binding whose role is not on its cluster: no such Role in its namespace, or ClusterRole (the built-in ones count). It reads the roles of the Units released to the same Target; a Unit with no Target passes |

These are some of the pack's rules; `cub manage rbac guardrails --help` lists them all.

Triggers are created with **Warn=true** → they produce advisory **ValidationWarnings**, never blocking **ValidationErrors**. Installing on an existing fleet never blocks anyone. Promote one to blocking later (a single change, fleet-wide):

```bash
cub manage guardrails update rbac-no-wildcards --policy-space <policy-space> --enforce
```

## Why this matters

This is the *enforcement* complement to **rbac-findings** (which only reports). The policies are defined once in a policy Space and labeled `Pack: rbac`. Each wired Space's `WhereTrigger` lists the groups it has opted into, from that one policy Space:

```
Space.Slug = 'common' AND Labels.Pack IN ('namespace', 'rbac') AND Labels.AppliedTo != 'Target'
```

So the rules run on every Mutation in those Spaces, another tool's group is added to a Space only when that tool's install wires it, and a Trigger labeled into the group in any other Space is never selected.

## When to use

- "Set up / install RBAC guardrails" / "enforce RBAC policy across the fleet."
- "Block wildcard roles / privilege escalation / cluster-admin bindings."
- "Are our RBAC policies installed / which Spaces are wired?"
- "Which Units have RBAC warnings or gates right now?" → `cub manage guardrails status`.

## Do not load for

- One-off, non-installed validation of current config — use **rbac-findings**.
- Editing RBAC config to fix a violation — use **rbac-edit**.
- Promoting a guardrail to blocking (`cub manage guardrails update <rule> --enforce`) or applying Units — those are done deliberately by the user.

## Preflight gates

1. `cub manage preflight` succeeds (cub installed, ConfigHub session valid). If not, ask the user to run `cub auth login` and retry.
2. Installing requires permission to create Triggers in the policy Space and to update in-scope Spaces.

## The loop

1. **Plan (dry-run).** Always start here; it changes nothing:
   ```bash
   cub manage rbac guardrails install --dry-run
   cub manage rbac guardrails install --where-space "Labels.Environment = 'prod'" --dry-run   # narrow scope
   ```
   The plan lists the policy Space and group, which Spaces would be wired, which are already wired, and which are skipped (with the reason — a custom WhereTrigger, a TriggerFilterID, or their own Triggers). Spaces that select Triggers another way are **reported, not modified**.
2. **Review** the wire list and skips with the user. Skipped Spaces need the `rbac` group added to whatever they already select — call that out.
3. **Apply** once the plan looks right:
   ```bash
   cub manage rbac guardrails install
   cub manage rbac guardrails install --where-space "Labels.Environment = 'prod'"
   ```
   Install is idempotent; re-running updates the Triggers to this version of the rules and re-lists the Triggers of Spaces already wired. Re-running `install` keeps each rule's priority and enforcement date unless it is given `--priority` or `--enforced-by`, which set them on every rule of the group, including rules changed since with `guardrails update`. Leave them off a re-run; change one rule with `cub manage guardrails update <rule> --priority <p>`.
4. **Verify** what the guardrails now flag:
   ```bash
   cub manage guardrails status     # Units with ValidationWarnings / ValidationErrors
   ```
   To resolve a warning, hand off to **rbac-edit** (fix the config) or **rbac-findings** (understand it).

## Exceptions

A resource that is meant to break a rule — an operator that needs a wildcard ClusterRole, say — is excepted from that one rule with an annotation naming the rule, whose value says why:

```yaml
metadata:
  annotations:
    exceptions.guardrails.confighub.com/rbac-no-wildcards: "argocd manages every resource type"
```

Each rule's Trigger skips the resources carrying its exception annotation; the other rules still check them. Adding one is a config change for the user to make deliberately (`cub manage guardrails exception add <space>/<unit> --rule <rule> --reason "<why>"`, with `--resource <type>/[<namespace>/]<name>`, as in `apps/v1/Deployment/shop/web`, when the Unit holds more than one resource), not something to add to silence a warning. `cub manage guardrails exception list` shows every resource excepted from a rule and the reason recorded; `exception remove` takes one away.

## Flags

- `--policy-space` (default `common`) — where the Triggers live.
- `--where-space` — ConfigHub filter to narrow which Spaces get wired.
- `--dry-run` — show the plan without applying it. `-o json` for a program to parse.

## Tool boundary

- Allowed: `cub manage rbac guardrails install` (`--dry-run`, then without it), `cub manage guardrails status`, `cub manage rbac findings`.
- Not allowed: promoting to blocking, applying Units, deleting policy objects, raw `kubectl`. Those are deliberate `cub` actions for the user.

## Stop conditions

- Dry-run shows nothing to wire and everything already wired — report that the pack is installed; offer `cub manage guardrails status`.
- Spaces are skipped for custom trigger wiring — report them so the user can fold the `rbac` group into their existing selection.
- The user wants a guardrail to actually block (not warn) — point to `cub manage guardrails update <rule> --policy-space <policy-space> --enforce`, after `cub manage guardrails rollout` shows how many Units it would block.

## References

- `cub manage rbac guardrails install --help`, `cub manage guardrails status --help`.
- Companion skills: **rbac-findings** (advisory analysis), **rbac-edit** (fix violations), **triggers-and-applygates** (general Trigger/ValidationError mechanics).
