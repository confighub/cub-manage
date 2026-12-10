# Tutorial: managing workload posture with `cub manage workload`

This walks through `cub manage workload` end to end against a live ConfigHub fleet: find
the workloads that aren't production-ready, fix them as data, apply a fix across a
whole environment, and stand up enforcement. Every command and every block of
output below is real.

`cub manage workload` **reads and writes ConfigHub Units** — it never touches a cluster.
Its writes create new Unit revisions; rolling those out is a separate, deliberate
`cub release publish <space>`. Commands print tables, as shown here; add `-o json` for output a
program parses.

## Prerequisites

- A ConfigHub session — `cub auth login` (an interactive browser sign-in).
- The binary: `make build` produces `cub manage workload`. It also runs as a `cub`
  plugin (`cub workload …`); this tutorial uses the `cub manage workload` form.
- Some Kubernetes/YAML workload Units in your org. (The output here is from a
  five-cluster demo fleet.)

## 1. Verify the session

Every command that talks to ConfigHub runs this gate first; you can run it alone:

```console
$ cub manage preflight
cub manage workload: ready (ConfigHub session valid)
```

If it fails, run `cub auth login` and retry.

## 2. See the fleet

`snapshot` is the per-cluster inventory — workloads, PodDisruptionBudgets, and how
many Units are gated or unapplied. Clusters are ConfigHub Targets; Units whose
Space has no release Target group under a single `None` cluster, and canonical
base/policy Spaces are excluded.

```console
$ cub manage workload snapshot
CLUSTER                                 WORKLOADS  PDBS  UNITS  GATED  UNAPPLIED
cluster-worker-kubernetes-yaml-cluster  1          0     6      0      1
dev-cluster                             19         0     33     0      20
nsmgr-proto-apptique                    1          1     8      0      8
nsmgr-proto-m3                          1          0     7      0      7
prod-cluster                            19         0     38     0      24

5 clusters, 41 workloads, 1 pdbs, 92 units (0 gated, 60 unapplied)
```

## 3. Score readiness

`readiness` scores every workload across five dimensions — **security**,
**resources**, **probes**, **hygiene**, **availability** — as pass / warn / fail,
with the worst as the overall. In table mode, warn+fail workloads list their exact
issues underneath.

```console
$ cub manage workload readiness --cluster dev-cluster --namespace appvote
CLUSTER      NAMESPACE  KIND        NAME    SECURITY  RESOURCES  PROBES  HYGIENE  AVAILABILITY  OVERALL
dev-cluster  appvote    Deployment  db      fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  redis   fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  result  fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  vote    fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  worker  fail      pass       fail    warn     pass          fail

5 workloads (0 pass, 0 warn, 5 fail)
  dev-cluster/appvote Deployment/db:
    [hygiene] container "postgres" terminationMessagePolicy is not FallbackToLogsOnError
    [probes] container "postgres" no liveness probe
    [probes] container "postgres" no readiness probe
    [security] automountServiceAccountToken is not false
    [security] container "postgres" allowPrivilegeEscalation is not false
    [security] container "postgres" does not drop ALL capabilities
    [security] container "postgres" does not set runAsNonRoot: true
    [security] container "postgres" readOnlyRootFilesystem is not true
    [security] container "postgres" seccompProfile is not RuntimeDefault
  ...
```

Narrow to one dimension with `--dimension security|resources|probes|hygiene|availability`,
or show only problems with `--issues-only`.

## 4. Triage with findings

`findings` flattens the whole scorecard into one severity-ranked list — the "what
to fix first" view. A failing security / resources / availability check is `high`;
a failing probe is `medium`; warnings are one step down; hygiene is `low`.

```console
$ cub manage workload findings --cluster dev-cluster --namespace appvote --severity high
SEVERITY  ANALYZER                      CLUSTER      NAMESPACE  KIND        NAME    MESSAGE
High      missing-run-as-non-root       dev-cluster  appvote    Deployment  db      container "postgres" does not set runAsNonRoot: true
High      privilege-escalation-allowed  dev-cluster  appvote    Deployment  db      container "postgres" allowPrivilegeEscalation is not false
High      missing-run-as-non-root       dev-cluster  appvote    Deployment  redis   container "redis" does not set runAsNonRoot: true
High      privilege-escalation-allowed  dev-cluster  appvote    Deployment  redis   container "redis" allowPrivilegeEscalation is not false
High      missing-run-as-non-root       dev-cluster  appvote    Deployment  result  container "result" does not set runAsNonRoot: true
High      privilege-escalation-allowed  dev-cluster  appvote    Deployment  result  container "result" allowPrivilegeEscalation is not false
High      missing-run-as-non-root       dev-cluster  appvote    Deployment  vote    container "vote" does not set runAsNonRoot: true
High      privilege-escalation-allowed  dev-cluster  appvote    Deployment  vote    container "vote" allowPrivilegeEscalation is not false
High      missing-run-as-non-root       dev-cluster  appvote    Deployment  worker  container "worker" does not set runAsNonRoot: true
High      privilege-escalation-allowed  dev-cluster  appvote    Deployment  worker  container "worker" allowPrivilegeEscalation is not false

10 findings: 10 high
```

Filter with `--severity`, `--analyzer`, and the scope flags below.

## 5. Availability — PodDisruptionBudget coverage

`availability` is the disruption-survival view for **multi-replica** workloads: is
there a PodDisruptionBudget whose selector matches the workload's pods (a *cross-Unit*
join — the PDB and the workload are separate Units), does that PDB block all
evictions, and is pod anti-affinity / topology spread present?

```console
$ cub manage workload availability --cluster nsmgr-proto-apptique
CLUSTER               NAMESPACE  KIND        NAME  REPLICAS  PDB      BLOCKS-EVICT  SPREAD
nsmgr-proto-apptique  apptique   Deployment  web   2         web-pdb  no            yes

1 multi-replica workloads: 0 uncovered (no PDB), 0 block all evictions, 0 without spread
```

This is the check a per-object validator can't do inside ConfigHub: wired as a
per-Unit Trigger under one-resource-per-Unit, it would see the workload Unit alone
and couldn't tell whether a matching PDB exists elsewhere.

## 6. Fix one workload

Every write command requires `--change-desc`, and writes nothing without it. Preview it
with `--dry-run`, read the plan, then run it again without `--dry-run`, with
`--change-desc`, to write the revision.

Preview hardening the `vote` deployment (security-context + automount defaults):

```console
$ cub manage workload harden appvote-dev/vote --dry-run
UNIT  MUTATED  ERROR
vote  yes      -

harden: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)
```

Write it. The change description should carry a summary and the verbatim user
request:

```console
$ cub manage workload harden appvote-dev/vote \
    --change-desc "Apply security-context + automount defaults to vote

Tutorial walkthrough."
UNIT  MUTATED  ERROR
vote  yes      -

harden: 1 of 1 Unit(s) changed
```

Verify — `vote`'s **security** dimension is now `pass`, while its unhardened
siblings still fail:

```console
$ cub manage workload readiness --cluster dev-cluster --namespace appvote
CLUSTER      NAMESPACE  KIND        NAME    SECURITY  RESOURCES  PROBES  HYGIENE  AVAILABILITY  OVERALL
dev-cluster  appvote    Deployment  db      fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  redis   fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  result  fail      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  vote    pass      pass       fail    warn     pass          fail
dev-cluster  appvote    Deployment  worker  fail      pass       fail    warn     pass          fail
```

`vote` is still `fail` overall because it has no probes — keep going with the other
per-workload fixes, each previewed with `--dry-run`, then written with `--change-desc`:

```console
$ cub manage workload set-resources appvote-dev/vote --tier medium --dry-run  # cpu/memory requests + limits
$ cub manage workload set-probes    appvote-dev/vote --dry-run                # liveness/readiness/startup
$ cub manage workload ensure-pdb    appvote-dev/vote --dry-run                # make a matching PDB Unit
$ cub manage scheduling set-topology-spread appvote-dev/vote --dry-run        # spread replicas across zones
```

Spread belongs to `cub manage scheduling`, which also reports the default spread
each cluster gives a workload with none of its own; see the
[scheduling tutorial](scheduling.md#7-spread).

`ensure-pdb` reads the workload's pod labels and shows the PDB Unit it would make
(it creates `<workload>-pdb`, or brings an existing one up to date):

```console
$ cub manage workload ensure-pdb nsmgr-proto-apptique/web --dry-run
UNIT     MUTATED  ERROR
web-pdb  yes      -

ensure-pdb: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)

Changes to unit nsmgr-proto-apptique/web-pdb from ensure-pdb:
Resource: policy/v1/PodDisruptionBudget apptique/web-pdb  (added)
    apiVersion: policy/v1
    kind: PodDisruptionBudget
    metadata:
      name: web-pdb
      namespace: apptique
    spec:
      maxUnavailable: 1
      selector:
        matchLabels:
          app.kubernetes.io/name: web
```

Re-runs are idempotent: a command that changes nothing reports `0 of 1 Unit(s)
would change`.

## 7. Profiles and fleet-wide remediation

Hardening one workload at a time doesn't scale. **Profiles** are named,
parameterized edits stored as ConfigHub Invocations; `fleet-edit` applies one
across a whole selector in a single server-side operation.

Seed the library once per org, then list it:

```console
$ cub manage profile install
Space common ready
Profile common/resources-small ready
...
Profile common/termination-message-policy ready

$ cub manage profile list
PROFILE                     FUNCTION                                     PARAMS     DESCRIPTION
anti-affinity-soft          set-yq                                       -          set-yq: preferred pod anti-affinity across nodes (selector from pod-template labels)
harden-restricted           set-pod-container-security-context-defaults  -          set-pod-container-security-context-defaults (runAsNonRoot, seccomp, drop ALL, readOnlyRootFilesystem)
probes-http                 set-container-probe-defaults                 -          set-container-probe-defaults (HTTP liveness/readiness/startup on the first port)
resources-large             set-container-resources                      container  set-container-resources requests 500m/512Mi, limits ×2
resources-medium            set-container-resources                      container  set-container-resources requests 250m/256Mi, limits ×2
resources-small             set-container-resources                      container  set-container-resources requests 100m/128Mi, limits ×2
termination-message-policy  set-yq                                       -          set-yq: terminationMessagePolicy: FallbackToLogsOnError on all containers
```

Harden every workload in `dev` in one operation — preview with `--dry-run` first to
see the blast radius (here, `vote` is already hardened, so it's 17 of 19, not 19):

```console
$ cub manage workload fleet-edit --profile harden-restricted --environment dev --dry-run
...
fleet-edit harden-restricted: 17 of 19 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)
```

Write it by running it again without `--dry-run`, with `--change-desc "…"`. A profile
that takes a parameter (the resource tiers take `container`) is supplied with `--param`:

```console
$ cub manage workload fleet-edit --profile resources-medium --environment dev --param container='*' \
    --change-desc "Set medium resource tier across dev"
```

## 8. Enforce with guardrails

`guardrails install` stands up a policy pack — `Warn=true` `vet-cel` Triggers
(memory limits, run-as-non-root, a read-only root filesystem,
terminationMessagePolicy, database images
in a StatefulSet or DaemonSet rather than a Deployment), a `vet-images`
Trigger that warns on an image with no image tag or the `latest` image tag, two
`vet-pod-security-standard` Triggers holding pods to the baseline and restricted
Pod Security Standards check by check, plus a Trigger for PDB coverage that
reads the PodDisruptionBudgets on each workload's cluster — labeled `Pack: workload`,
and adds the `workload` group to each in-scope Space's `WhereTrigger`. `--dry-run`
previews it. It's **conservative**: it skips Spaces that already select
Triggers their own way rather than clobbering them.

```console
$ cub manage workload guardrails install --dry-run
Plan (dry-run) — guardrail group "workload" in policy Space "common"
  triggers: workload-pod-security-baseline, workload-pod-security-restricted, workload-has-limits, workload-runs-nonroot, workload-readonly-root-filesystem, workload-termination-message-policy, workload-explicit-image-tag, workload-database-statefulset, workload-pdb-coverage
  to wire: none
  already wired (1): platform-dev
```

Apply it by running it again without `--dry-run`. The pack has rules for Targets,
so it installs only with `--where-target`, which names the Targets to wire
(`--where-target ''` wires none). The rules fire as Units change. The PDB-coverage
rule reads the PodDisruptionBudgets of the Units released to the same Target, so adding
a budget re-runs it on the workloads that read it:

```console
$ cub manage workload guardrails install --where-target "Space.Slug = 'prod-cluster'"
$ cub manage guardrails status    # Units now carrying ValidationWarnings
```

Triggers install advisory (`Warn=true`); promote one to blocking later with
`cub manage guardrails update <slug> --enforce`.

## Reference

### Scoping any command

- `--where "<expr>"` — a single ConfigHub Unit filter that can reference `Slug`,
  `Labels.*`, `Space.*`, and `Target.*`. `where` is flat `AND`-only (no
  parentheses, no `OR`).
- Label shorthands (compile to `Space.Labels.<Key>`): `--component`,
  `--environment`, `--region`, `--owner`, `--layer`, `--variant`.
- `--cluster` / `--namespace` — client-side display filters over the fetched
  results.

### Discipline

- **Output** is a table; add `-o json` for a program to parse.
- **Writes** require `--change-desc`; `--dry-run` previews them.
- Nothing is published — writes create Unit revisions; roll out with
  `cub release publish <space>` (which your ArgoCD/Flux pipeline consumes) separately.
- Guardrail ValidationErrors are never bypassed — fix the data (or the rule).

### Agent skills

The `skills/` directory ships six ConfigHub agent skills so an agent can drive all
of the above: `workload-audit`, `workload-availability`, `workload-findings`
(read) and `workload-harden`, `workload-fleet`, `workload-guardrails` (write).
