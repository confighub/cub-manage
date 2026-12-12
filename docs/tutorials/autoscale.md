# Tutorial: managing autoscaling with `cub manage autoscale`

This walks `cub manage autoscale` end to end against a live ConfigHub fleet: see what
autoscales, find the anti-patterns, edit an HPA as data, convert it to KEDA, and
stand up enforcement. Every command and block of output below is real.

`cub manage autoscale` reads and writes ConfigHub Units — it never touches a cluster. Its
writes create new Unit revisions; rolling those out is a separate `cub unit
apply`. Commands print tables, as shown here; add `-o json` for output a program parses.

## Prerequisites

- A ConfigHub session — `cub auth login`.
- The binary: `make build` produces `cub manage autoscale`. It also runs as a `cub`
  plugin (`cub autoscale …`); this tutorial uses the `cub manage autoscale` form.

## 1. Verify the session

```console
$ cub manage preflight
cub manage autoscale: ready (ConfigHub session valid)
```

## 2. Inventory the fleet

`snapshot` gives per-cluster counts: HPAs, KEDA ScaledObjects, scalable workloads
(and how many are actually autoscaled), and PodDisruptionBudgets.

```console
$ cub manage autoscale snapshot
CLUSTER                                 HPAS  SCALEDOBJECTS  WORKLOADS  AUTOSCALED  PDBS  UNITS
cluster-worker-kubernetes-yaml-cluster  0     0              1          0           0     6
dev-cluster                             0     0              19         0           0     33
nsmgr-proto-apptique                    0     0              1          0           1     8
nsmgr-proto-m3                          1     1              1          1           0     9
prod-cluster                            0     0              19         0           0     38

5 clusters, 1 HPAs, 1 ScaledObjects, 41 workloads (1 autoscaled), 1 PDBs
```

`list` is the autoscaler explorer — kind, scale target, bounds, and whether it's
**pinned** (`min == max`, so it can't scale). Narrow it with `--kind`
(`HorizontalPodAutoscaler` or `ScaledObject`), `--cluster` and `--namespace`:

```console
$ cub manage autoscale list --where "Slug LIKE '%hpa%'"
CLUSTER         NAMESPACE  KIND          NAME  TARGET          MIN  MAX  PINNED  UNIT
nsmgr-proto-m3  m3app      HPA           web   Deployment/web  5    15   no      nsmgr-proto-m3/autoscale-test-hpa
nsmgr-proto-m3  m3app      ScaledObject  web   web             2    10   no      nsmgr-proto-m3/web-hpa

2 resources
```

## 3. Find the anti-patterns

`findings` ranks issues most-severe first, over ConfigHub Units only:

- **pinned-autoscaler** — an HPA/ScaledObject with `min == max`.
- **pdb-blocks-min-scale** — the cross-resource check: a PodDisruptionBudget whose
  `minAvailable` is `>=` the autoscaler's `minReplicas`, so at minimum scale no pod
  may be voluntarily evicted (node drains stall).
- **missing-autoscaler** — a Deployment/StatefulSet nothing autoscales.

```console
$ cub manage autoscale findings --severity medium
No findings.

$ cub manage autoscale findings --cluster dev-cluster | head -4
SEVERITY  ANALYZER            CLUSTER      NAMESPACE  KIND        NAME      MESSAGE
Low       missing-autoscaler  dev-cluster  appchat    Deployment  backend   no HorizontalPodAutoscaler or ScaledObject targets this workload
Low       missing-autoscaler  dev-cluster  appchat    Deployment  frontend  no HorizontalPodAutoscaler or ScaledObject targets this workload
```

## 4. Edit an HPA as data

`set-hpa` edits an HPA's replica bounds and cpu/memory targets. `--dry-run`
previews a write; `--change-desc` writes the revision:

```console
$ cub manage autoscale set-hpa nsmgr-proto-m3/autoscale-test-hpa --min 3 --max 20 --cpu 65 --dry-run
UNIT                MUTATED  ERROR
autoscale-test-hpa  yes      -

set-hpa: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)

$ cub manage autoscale set-hpa nsmgr-proto-m3/autoscale-test-hpa --min 3 --max 20 --cpu 65 \
    --change-desc "raise bounds to 3-20, cpu 65%"
UNIT                MUTATED  ERROR
autoscale-test-hpa  yes      -

set-hpa: 1 of 1 Unit(s) changed

Not released: 'cub release publish nsmgr-proto-m3' releases a Space's Units to its Target.
```

For reusable edits, the profile library stores named, parameterized set-yq
Invocations:

```console
$ cub manage profile install
Space common ready
Profile common/hpa-conservative ready
Profile common/hpa-aggressive ready
Profile common/hpa-range ready

$ cub manage profile list
PROFILE           FUNCTION  PARAMS   DESCRIPTION
hpa-aggressive    set-yq    -        set-yq: pack tighter — cpu target 85% average Utilization (fewer replicas)
hpa-conservative  set-yq    -        set-yq: scale out early — cpu target 60% average Utilization (more headroom)
hpa-range         set-yq    min,max  set-yq: set minReplicas/maxReplicas (params: min, max)

$ cub manage profile apply hpa-range nsmgr-proto-m3/autoscale-test-hpa \
    --param min=5 --param max=15 --change-desc "apply hpa-range 5-15"
UNIT                MUTATED  ERROR
autoscale-test-hpa  yes      -

profile apply hpa-range: 1 of 1 Unit(s) changed

Not released: 'cub release publish nsmgr-proto-m3' releases a Space's Units to its Target.
```

## 5. Convert HPA → KEDA

`convert-keda` rewrites an HPA as an equivalent KEDA ScaledObject — preserving
`min`/`max` and cpu/memory metrics — by running the `convert-hpa-to-keda` function
in an embedded executor **in-process** (no server-side function). It reports
like every other write: `--dry-run` shows what the conversion would change, the
HorizontalPodAutoscaler deleted and the ScaledObject added. A Unit with no
HorizontalPodAutoscaler is reported unchanged.

```console
$ cub manage autoscale convert-keda nsmgr-proto-m3/autoscale-test-hpa --dry-run
UNIT                MUTATED  ERROR
autoscale-test-hpa  yes      -

convert-keda: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)

Changes to unit nsmgr-proto-m3/autoscale-test-hpa from convert-keda:
Resource: autoscaling/v2/HorizontalPodAutoscaler m3app/web  (deleted)
    ...
Resource: keda.sh/v1alpha1/ScaledObject m3app/web  (added)
    apiVersion: keda.sh/v1alpha1
    kind: ScaledObject
    metadata:
      name: web
      namespace: m3app
    spec:
      scaleTargetRef:
        name: web
      minReplicaCount: 5
      maxReplicaCount: 15
      triggers:
      - type: cpu
        metricType: Utilization
        metadata:
          value: "65"
```

The Unit is edited, not applied; deploying a KEDA ScaledObject also requires the
KEDA operator installed in the target cluster. Only cpu/memory Resource metrics are
translated — Pods/Object/External metrics need a matching KEDA scaler and are left
for you to add.

## 6. Fleet-wide

To change many autoscalers at once, `fleet-edit` applies a profile across a
`--where` selector in one operation (preview with `--dry-run` first to see the
blast radius):

```console
$ cub manage autoscale fleet-edit --profile hpa-conservative --where "Slug = 'autoscale-test-hpa'" --dry-run
SPACE           UNIT                MUTATED  ERROR
nsmgr-proto-m3  autoscale-test-hpa  yes      -

fleet-edit hpa-conservative: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)
```

Carrying that change on to the Spaces cloned from a base is variant
promotion, which lives in `cub` and the **promote-release** skill rather than in
this tool.

## 7. Rightsize from VerticalPodAutoscaler recommendations

`ensure-vpa` adds a VerticalPodAutoscaler for a workload, in update mode `Off`:
it only recommends, and the requests stay ConfigHub's to set. Add it where the
workload is defined, a base, and promote it to the variants:

```console
$ cub manage autoscale ensure-vpa vpabase/web --change-desc "add a VPA"
```

With the VPA recommender on each cluster, and k8sbot observing
`VerticalPodAutoscaler` `status.recommendation` into an observed Space per
cluster, `rightsize` sets each container's requests from the recommendation's
target: the target for cpu, and 20% more for memory (`--memory-headroom`),
since the target is the usage the recommender expects and memory is not
compressible. No request is set below 10m cpu or 64Mi memory (`--min-cpu`,
`--min-memory`). Limits are left as they are, since what a container reserves,
and costs, is its requests, and a lower limit buys only OOM kills and
throttling; a limit below the new request is raised to it, and a memory limit
the new request would take more than 80% of is raised so that it takes 80%, or
to the VPA's upper bound when that is higher, up to twice the target. A
request within `--tolerance` (10%) of the new request is left as it is; a
container the configuration does not have is skipped. `--dry-run` previews it:

```console
$ cub manage autoscale rightsize --where "Space.Slug = 'vpa-prod'" --dry-run
Requests are the VPA's target, plus 20% for memory, and at least 10m cpu and 64Mi memory (RECOMMENDED is the VPA's target).

prod-1, namespace shop, Space vpa-prod (a variant: the new values are guarded Override=Upstream):
  WORKLOAD  CONTAINER  RESOURCE  RECOMMENDED  REQUEST        LIMIT  SAVING/MONTH  UNIT
  web       app        cpu       163m         500m → 163m    1      $7.63         web
  web       app        memory    260Mi        512Mi → 312Mi  1Gi    $0.57         web
  web       sidecar    cpu       11m          100m → 11m     -      $2.01         web

Resting on little history (the upper bound is over 2 times the target, as it is while the recommender
has seen a day of usage or less): check these again later, or size memory from the upper bound with --memory-use upperBound:
  prod-1, namespace shop (cpu upper bound 6.1x the target): web/app
  prod-1, namespace shop (memory upper bound 3.9x the target): web/app

Left as they are:
  prod-1 shop/web-vpa container sidecar memory: request 64Mi is within 10% of 70Mi
  prod-1 shop/web-vpa container istio-proxy: Deployment web's configuration has no such container

3 request(s) to change, saving $10.21 a month at the minimum replicas; 1 container(s) recommended from little history
rightsize: 1 of 1 Unit(s) would change (dry run: run it without --dry-run, with --change-desc, to write it)
```

The recommender widens its upper bound while it has seen little usage, to about
twice the target after a day, so a changed container whose cpu or memory upper
bound is more than twice its target is listed, under that resource, as resting
on little history. Check those again after a few days, or, when it is memory,
size memory from the upper bound with `--memory-use upperBound`, which adds no memory headroom of its own: the upper bound already
has its margin. CPU stays at the target: it is compressible, and a container
short of it is throttled, not killed. `--use upperBound` sizes both from the
upper bound.

`--limits ratio` lowers each limit with its request instead, keeping their ratio
as the VPA itself does (`1 → 326m`, `1Gi → 624Mi` above), and `--limit-factor`
sets every limit to the request times the factor. Either way, a memory limit is
not lowered below the VPA's upper bound.

A process told its own size does not follow its limits, so `rightsize` reads
each container's env and command line. A JVM with `-Xmx` keeps a memory limit
its heap is at most 75% of, since the usage the VPA saw at normal load says
nothing of how far the heap grows; `GOMEMLIMIT` keeps its ratio to the memory
limit, and a `GOMAXPROCS` that was the CPU limit rounded up stays so. For a JVM
at `-Xmx384m` whose memory the VPA puts at 200Mi, with `--limits ratio`:

```console
prod-1, namespace shop, Space vpa-prod (a variant: the new values are guarded Override=Upstream):
  WORKLOAD   CONTAINER  RESOURCE  RECOMMENDED  REQUEST        LIMIT          SAVING/MONTH  UNIT
  adservice  server     memory    200Mi        400Mi → 240Mi  600Mi → 512Mi  $0.46         adservice

prod-1 shop/adservice container server memory: limit kept at 512Mi, so the JVM's -Xmx384m heap (env JAVA_TOOL_OPTIONS) is at most 75% of it

Runtime settings:
  prod-1 shop/adservice container server -Xmx384m (env JAVA_TOOL_OPTIONS): the heap stays 384Mi whatever the limit; -XX:MaxRAMPercentage=75 in place of -Xmx384m would size it from the limit
```

An HPA or ScaledObject scaling a workload on cpu or memory utilization measures
it against the requests, so a lower request makes it scale out sooner. Such a
resource is left as it is, and reported; `--include-scaled` sizes it anyway, with
a note of where the autoscaler now scales:

```console
Left as they are:
  prod-1 shop/frontend container server cpu: HorizontalPodAutoscaler frontend scales it on cpu utilization at 70% of the pod's requests, so a new request would move where it scales (--include-scaled sizes it anyway)
```

`vpa-prod/web` is a variant, so the new requests are guarded `Override=Upstream`:
a later change to them in the base is withheld from it, as a conflict, rather
than overwriting the cluster's own size. A VPA in any mode but `Off` beside an
HPA scaling on cpu or memory makes the two chase each other; `findings` reports
it as `vpa-hpa-conflict`.

### What it costs

`cost` estimates what the requests reserve a month: each workload's requests,
times its replicas (an autoscaler's minimum, and its maximum beside it), at the
rates of the region in its Space's `Region` label. It is not the bill, which
depends on how pods pack onto nodes:

```console
$ cub manage autoscale cost --where "Space.Slug LIKE 'vpa-prod%'"
CLUSTER  NAMESPACE  WORKLOAD             REPLICAS  CPU/POD  MEMORY/POD  MONTHLY                   UNIT
prod-1   shop       Deployment/web       2         1        1Gi         $51.10                    vpa-prod/web
prod-1   shop       Deployment/frontend  3-10      0.5      0.25Gi      $36.13 ($120.45 at most)  vpa-prod/frontend

vpa-prod: no Region label: priced at aws us-east-1

prod-1: $87.23 ($171.55 at most) a month for 2 workload(s)
Total: $87.23 ($171.55 at most) a month, for what the requests reserve
```

`rightsize` prices its changes the same way, in a SAVING/MONTH column and a
total, and says what a resource it leaves for an autoscaler would have saved.
The built-in rates are rounded list prices for a few aws and gcp regions;
`--rates` gives your own.

## 8. Enforce with guardrails

`guardrails install` stands up a `Warn=true` Trigger in the `common`
Space, labeled `Pack: autoscale`, and adds the `autoscale` group to each
in-scope Space's `WhereTrigger`; `--dry-run` previews it. It's conservative — it
skips Spaces that already select Triggers their own way:

```console
$ cub manage autoscale guardrails install
Guardrail group "autoscale" ready in common.
  ...
Applied — guardrail group "autoscale" in policy Space "common"
  triggers: autoscale-not-pinned
  ...
```

`autoscale-not-pinned` (`vet-cel`) flags any HPA/ScaledObject with `min == max`;
`autoscale-vpa-hpa-conflict` a VPA that fights an HPA. The optional
`autoscale-vpa-coverage`, installed with `--check autoscale-vpa-coverage`, flags
a Deployment or StatefulSet that no VPA on its cluster sizes. The optional
`autoscale-runtime-memory` flags a container whose JVM heap is over 75% of its
memory limit, or whose `GOMEMLIMIT` is over it, however the limit got there.

Schema validation is not autoscaling's: the tool-level `basic` group's
`validate` rule (`vet-schemas`) validates every mutation against the
Kubernetes/CRD schema catalog — the **post-convert check** for `convert-keda`,
since `keda.sh` is in the catalog. Install it on its own with
`cub manage guardrails install --where-target ''`: the group has rules for
Targets, and `--where-target` names the Targets to wire, `''` for none. A
written ScaledObject passes:

```console
$ cub function do --space nsmgr-proto-m3 --where "Slug = 'web-hpa'" vet-schemas
  Passed: true  Function: vet-schemas
```

`cub manage guardrails status` lists Units now carrying warnings. Promote a rule to
blocking later with
`cub manage guardrails update autoscale-not-pinned --enforce`.

## Reference

- **Scoping** any command: `--where "<expr>"` (Unit / `Space.*` / `Target.*`,
  flat `AND`-only) plus shorthands `--component` / `--environment` / `--region` /
  `--owner` / `--layer` / `--variant`. `--cluster` / `--namespace` (on read
  commands) are client-side display filters.
- **Discipline**: output is a table (`-o json` for a program); writes require
  `--change-desc` (`--dry-run` previews them); nothing is released (roll it out with
  `cub release publish <space>` separately); ValidationErrors are never bypassed.
- **HPA → KEDA** runs client-side in an embedded executor; deploying ScaledObjects
  needs the KEDA operator in the target cluster.
