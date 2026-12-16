# cub-demo

A `cub` plugin that seeds a ConfigHub organization with a realistic, fleet-scale demo dataset:
**Meridian Group**, a fictional global retail / payments / logistics company with 99 Kubernetes
clusters across 8 regions, 4 environment classes and 3 departments; a platform component
catalog (cert-manager, traefik, kube-prometheus-stack, …) deployed across the fleet; 11
business workloads placed sparsely by department; their cloud resources as Crossplane managed
resources; releases, Argo-style live status with believable failures; and change workflows with
rollouts in flight. Nothing is provisioned — a cluster is a Target with nothing behind it.

It also doubles as a scale test of ConfigHub itself.

## Install

```
cub plugin install confighub/cub-demo
cub demo version
```

`cub plugin upgrade demo` picks up new releases. To work from source instead:
`make plugin` builds and installs the local build in place.

The tool pairs with recent server behavior: it needs a server at v0.8.4 or later (Component
entities, live status on Releases, worker-less Targets) and a `cub` of the same minor version,
which plays shell out to. An org seeded by an earlier version of the tool converges to the
current data model on the next `cub demo up`.

## Seed an org

`cub demo` acts as the **active cub context** — check `cub context get` first, and use a
dedicated org: the default scenario creates ~1,200 spaces and ~4,300 units, far beyond the
default entity quotas (the tool reports a quota error clearly and does not shrink the demo).
Ask ConfigHub to raise the org's quotas before the first full-scale run cub demo gitops export | verify  # the same fleet as a GitOps repository, and the proof it is the same (see below)
— roughly Space 2500,
Unit 10000, Link 10000 for the default scenario; on a self-hosted server, that is
`confighub admin quota set --slug <org> --entity-type Space --max 2500` and the same for
`Unit` and `Link`.

Then:

```
cub demo scenario list         # the embedded sample scenarios
cub demo plan meridian         # what a scenario expands to; offline
cub demo install meridian      # store the definition in the org (a <name>-scenario space)
cub demo up                    # converge the org to the installed definition (idempotent; re-run to resume)
cub demo status                # compare the org with the installed scenario
cub demo down                  # delete everything the scenario created
cub demo play [<play>]         # run one of the scenario's plays (presenting)
cub demo agents up | run | down  # the scenario's autonomous agents: create their accounts, let them act, remove them
```

The split mirrors ConfigHub's own model: `install` writes the demo's *desired state* into the
org as config data, and `up` reconciles the org to it. A scenario name or file appears only on
`plan` and `install`; every other verb reads the definition back from the org, so any machine
with this plugin can operate a demo its org holds. To change a running demo, edit an exported
copy, `install` it again (the bundle units take new revisions), and `up`. If the org holds
several demos, `--demo <name>` says which one a verb operates on.

`up` runs phases in order (home, clusters, bases, deployments, releases, livestatus, views,
workflows, stories); `--phase` limits a run, `--dry-run` previews. Everything the tool creates
carries the `DemoName=<scenario>` label, which is also the teardown key.

## A short tour of the seeded org

- **The fleet**: `cub space list --where "Labels.DemoName = 'meridian' AND Labels.Layer = 'cluster'"`,
  or filter targets by facts: `cub target list --where "Facts.Cluster.KubernetesVersion = '1.32'"`.
- **Components**: `cub component list` — 19 Component entities, each a tree of root base →
  class bases (dev/test/uat/prod policy applied as real revisions) → per-cluster deployments;
  `cub space list --component cert-manager` lists one tree. Open one in the UI for the flow
  graph with live-status chips.
- **Sparse placement**: `payment-gateway` runs on 19 clusters, `fraud-scoring` on 14; payments
  never lands on retail clusters or in South America.
- **Cloud resources**: RDS/S3/SQS/ElastiCache as Crossplane units next to their workloads, with
  per-deployment `spec.forProvider.region` and per-class instance classes.
- **Live status**: Argo vocabulary on the latest Release of every deployment
  (`cub release list --space cert-manager-us-east-prod2`), with a few Degraded / OutOfSync /
  Progressing exceptions and deliberately unreleased spaces
  (`cub unit list --view meridian-platform/meridian-never-released`).
- **Rollouts**: three change orders in flight — `cert-manager-1-17-0` ready to advance to uat,
  `shipment-tracker-6-5-0` blocked at prod by a degraded uat variant, `kyverno-pinned-digests`
  fully released. `cub changeorder get cert-manager-1-17-0 --space cert-manager-base`.

## Scenarios

`scenarios/meridian.yaml` is the embedded default; `scenarios/starter.yaml` is the same company
at starter size (7 clusters, 52 spaces, seeds in seconds, fits the default quotas), shaped for
the first-experience story of a platform change landing in every team's config;
`scenarios/e2e.yaml` is the small one the e2e test uses. To customize: `cub demo scenario export meridian <dir>`, edit, then
`cub demo install <dir>/meridian.yaml` — component directories you delete fall back to the
embedded copies.
Scenario names are org-global: two scenarios must not share cluster or component names, and the
seeder refuses to adopt spaces owned by another scenario.

## The same fleet as a GitOps repository

For a before-and-after, `cub demo gitops export starter <dir>` writes the fleet the way a
platform team keeps it today: Helm charts for the app teams' services with values per
environment, Kustomize bases and overlays for the platform stack, one directory per cluster
for Argo CD's ApplicationSet, and a two-year commit history ending at the scenario's opening
state. `cub demo gitops verify <dir>` renders every cluster directory as Argo CD would and
compares it with that cluster's deployment spaces in the org: 29 of 29 the same for the
starter scenario at its opening state. Design and the four things the repository is shaped to
show: [docs/gitops-export.md](docs/gitops-export.md). Needs `helm`, `kustomize` and `git` on
PATH.

## Docs

- [docs/authoring-scenarios.md](docs/authoring-scenarios.md) — how to write a scenario: schema, component.yaml, templates, plays
- [docs/DESIGN.md](docs/DESIGN.md) — decisions, the product facts the seeder relies on, the pipeline
- [docs/DATA-MODEL.md](docs/DATA-MODEL.md) — what gets created: spaces, labels, slugs, facts, queries
- [docs/ROADMAP.md](docs/ROADMAP.md) — milestone history and follow-ups
- [docs/gitops-export.md](docs/gitops-export.md) — the fleet as a GitOps repository: layout, how components map, the verify invariant
- [docs/before-after/trace-a-production-problem.md](docs/before-after/trace-a-production-problem.md) — the same OOM traced to its fix in the repository and in ConfigHub, with real output

## Development

```
make check         # fmt-check + vet + test (the CI gate)
CUB_DEMO_E2E_CONTEXT=<context> make e2e    # full up/status/down of the e2e scenario against the active context
```

The e2e test creates and deletes real entities in the active context's org; the guard variable
must name that context exactly.
