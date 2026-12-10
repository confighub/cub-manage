# Tutorial: managing observability posture with `cub manage observability`

This walks `cub manage observability` end to end against a live ConfigHub fleet: audit
ServiceMonitor coverage, author a ServiceMonitor, inject an OpenTelemetry sidecar,
and stand up enforcement. Every command and block of output below is real.

`cub manage observability` reads and writes ConfigHub Units — it never touches a cluster.
Its writes create new Unit revisions; rolling those out is a separate `cub unit
apply`. Commands print tables, as shown here; add `-o json` for output a
program parses.

## Prerequisites

- A ConfigHub session — `cub auth login`.
- The binary: `make build` produces `cub manage observability`. It also runs as a
  `cub` plugin (`cub observability …`); this tutorial uses the
  `cub manage observability` form.

## 1. Verify the session

```console
$ cub manage preflight
cub manage observability: ready (ConfigHub session valid)
```

## 2. See the fleet

`snapshot` is the per-cluster inventory — ServiceMonitors, Services (and how many
expose metrics), and workloads:

```console
$ cub manage observability snapshot
...
5 clusters, 0 ServiceMonitors, 38 Services (0 expose metrics), 41 workloads, 92 units (0 gated, 60 unapplied)
```

`coverage` reports, for each **metrics-exposing** Service (a port named
metrics/http-metrics/monitoring/prometheus/telemetry, or a `prometheus.io/scrape=true`
annotation), whether a ServiceMonitor selects it — the cross-Unit join a per-Unit
validator can't do. `findings` ranks the gaps (uncovered metrics Service = medium;
dangling ServiceMonitor = low).

## 3. Author a ServiceMonitor from a Service

`ensure-servicemonitor` reads a Service Unit's labels, namespace, and metrics port
and makes a matching ServiceMonitor Unit, `<service>-sm`. It creates the Unit, or
brings an existing one up to date, so a re-run changes nothing. `--dry-run` shows
exactly what it would create:

```console
$ cub manage observability ensure-servicemonitor apptique-dev/frontend --port metrics --dry-run
UNIT         MUTATED  ERROR
frontend-sm  yes      -

ensure-servicemonitor: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)

Changes to unit apptique-dev/frontend-sm from ensure-servicemonitor:
Resource: monitoring.coreos.com/v1/ServiceMonitor apptique/frontend-sm  (added)
    apiVersion: monitoring.coreos.com/v1
    kind: ServiceMonitor
    metadata:
      name: frontend-sm
      namespace: apptique
    spec:
      selector:
        matchLabels:
          app: frontend
      endpoints:
      - port: metrics
```

The selector (`app: frontend`) is derived from the Service's own labels, so it
matches by construction. Run it again without `--dry-run`, with `--change-desc "…"`,
to create the Unit; the report then ends by noting it is not released until
`cub release publish apptique-dev`. `ensure-servicemonitor`
refuses when the Service has no labels or no metrics port and no `--port` — it
won't guess.

## 4. Inject an OpenTelemetry sidecar

`inject-sidecar` adds a collector container to a workload's pod template using the
`set-path` function to **find-or-append** the container by name. First, `frontend`
has no sidecar:

```console
$ cub manage observability sidecars --cluster dev-cluster --namespace apptique
CLUSTER      NAMESPACE  KIND        NAME      SIDECAR
dev-cluster  apptique   Deployment  frontend  -
```

Inject it (`--dry-run` would preview it; this writes it):

```console
$ cub manage observability inject-sidecar apptique-dev/frontend --image otel/opentelemetry-collector:0.100 \
    --change-desc "Inject otel sidecar"
inject-sidecar: 1 of 1 Unit(s) changed
```

Now the sidecar is present — and because `set-path` finds-or-appends by container
name, re-running replaces it rather than adding a duplicate:

```console
$ cub manage observability sidecars --cluster dev-cluster --namespace apptique
CLUSTER      NAMESPACE  KIND        NAME      SIDECAR
dev-cluster  apptique   Deployment  frontend  otel-collector
```

## 5. Fleet-wide, with a profile

Profiles are named edits stored as ConfigHub Invocations. Seed the library once,
then list it:

```console
$ cub manage profile install
Space common ready
Profile common/otel-sidecar ready

$ cub manage profile list
PROFILE       FUNCTION  PARAMS  DESCRIPTION
otel-sidecar  set-path  image   set-path: inject/replace an otel-collector sidecar container (param: image)
```

`fleet-edit` applies a profile across a `--where` selector in one operation
(preview with `--dry-run` first to see the blast radius):

```console
$ cub manage observability fleet-edit --profile otel-sidecar --environment prod \
    --param image=otel/opentelemetry-collector:0.100 --dry-run
fleet-edit otel-sidecar: N of N Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)
```

Carrying that change on to the Spaces cloned from a base is variant
promotion, which lives in `cub` and the **promote-release** skill rather than in
this tool.

## 6. Enforce with guardrails

ServiceMonitor coverage depends on two Units: the Service, and the ServiceMonitor
that scrapes it. `guardrails install` stands up a `Warn=true` `vet-cel` rule that
reads the ServiceMonitors on each Service's cluster -- those of the Units released
to the same Target -- and wires in-scope Spaces; `--dry-run` previews it. Adding
or changing a ServiceMonitor re-runs the rule on the Services that read it:

```console
$ cub manage observability guardrails install --dry-run    # preview
$ cub manage observability guardrails install              # apply the pack
$ cub manage guardrails status                             # Units now carrying warnings
```

Promote the rule to blocking later with
`cub manage guardrails update observability-servicemonitor-coverage --enforce`.

## Reference

- **Scoping** any command: `--where "<expr>"` (Unit / `Space.*` / `Target.*`,
  flat `AND`-only) plus shorthands `--component` / `--environment` / `--region` /
  `--owner` / `--layer` / `--variant`. `--cluster` / `--namespace` are client-side
  display filters.
- **Discipline**: output is a table (`-o json` for a program); writes require
  `--change-desc` (`--dry-run` previews them); nothing is published (roll it out with
  `cub release publish <space>` separately); ValidationErrors are never bypassed.
