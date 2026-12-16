# The fleet as a GitOps repository

`cub demo gitops export` writes the scenario's fleet the way a platform team keeps it today: a
Git repository of Helm charts and Kustomize overlays that Argo CD applies. It is the "before" to
the org `cub demo up` seeds, built from the same scenario, so a customer can see one fleet in
both forms. `cub demo gitops verify` proves they are the same fleet.

## Why

Customers asked to see before and after. A GitOps repository written by hand for the comparison
rots the moment the scenario changes, and nothing proves it matches. Generating it from the
scenario keeps the two in step, and the invariant below keeps the comparison honest: the
repository is not a strawman, because every cluster directory renders to exactly the manifests
that cluster's deployment spaces hold.

The repository is shaped to show four things a platform engineer lives with, none of them
contrived:

- **The literal form is not in the repository.** The issuer every Ingress names appears in
  three places by three mechanisms: the shared chart's default values, one team's own values
  (copied in when it onboarded) and another team's chart template (`| default "letsencrypt"`).
  `grep` finds the sources; nothing in the repository says how many Ingresses carry it or on
  which clusters.
- **A literal value cannot be queried.** Answering "which clusters run cert-manager 1.17.2"
  means rendering every cluster directory with the right Helm and Kustomize and grepping the
  output (`scripts/render.sh` does it). That is a build, and it says nothing about what a
  cluster is actually running.
- **A shared layer reaches every cluster at once.** Changing the chart default or the platform
  base flips dev and prod on the next sync. Staging it means a commit per overlay, ordered by
  hand, with nothing gating prod on dev.
- **A production problem is hard to trace to its setting.** `catalog-api` on `us-east-prod1`
  runs with a 2Gi memory limit set by a Kustomize patch in the cluster directory, while the
  environment values say 512Mi and the chart default says 512Mi. Finding which file to edit
  means walking the precedence chain: chart defaults, app values, environment values, cluster
  values, then patches. `git log -S 2Gi` finds the incident commit.

## The invariant

For every deployment space `<component>-<cluster>` the org holds, the directory
`clusters/<cluster>/<component>` renders, with

```
kustomize build --enable-helm --load-restrictor LoadRestrictionsNone
```

(the options `argocd/argocd-cm.yaml` sets), to the same set of resources as the space's units:
same resources by apiVersion, kind, namespace and name, same content by value. Key order and
formatting are not compared. `cub demo gitops verify <dir>` checks it against the installed
org and prints a table and, for any difference, the paths that differ. Run it on an org at the
scenario's opening state (`cub demo reset --yes`); plays and promotions move the org away from
what the repository holds, which is the point of the demo and not a defect of the export.

Bases are not deployed, so they are not compared. The in-flight change order that the org
holds in its root and dev bases is a dev-overlay image in the repository, the way a GitOps
repository stages a version bump; the base files stay at the released version.

## Layout of the repository

```
charts/<chart>/              the charts, copied from manifests/gitops/charts/<chart>/chart
apps/<app>/values.yaml       the app on its chart: name, image, host, config, database
apps/<app>/values-<env>.yaml the class policy, bound to chart values
platform/<c>/base/           the root-base manifests of a Kustomize component, verbatim
platform/<c>/overlays/<env>/ the class policy as JSON 6902 patches and an images: entry
clusters/<cluster>/values.yaml   cluster facts: global.cluster, global.environment, global.region
clusters/<cluster>/<c>/kustomization.yaml
                             what Argo CD points at: the overlay, or the chart release with its
                             values files; perVariant overrides as patches, with the note
argocd/applicationset.yaml   clusters/*/* → one Application per directory, destination by name
argocd/argocd-cm.yaml        the build options
scripts/render.sh            render one directory or all of them
README.md                    the platform team's README
```

## How a component maps

Each layer of the component tree the seeder builds has a place in the repository:

| ConfigHub | Helm component | Kustomize component |
|---|---|---|
| Root base (rendered manifests) | the chart with `apps/<app>/values.yaml` | `platform/<c>/base/` |
| Class base (`perClass` functions) | `apps/<app>/values-<class>.yaml` | `platform/<c>/overlays/<class>/` patches |
| Deployment, per region (`perRegion` and the generated cloud-region call) | `clusters/<cluster>/values.yaml` for `global.*` keys, else `clusters/<cluster>/<app>/values.yaml` | patches in the cluster kustomization |
| Deployment, per cluster (`perCluster`) | as per region | as per region |
| One cluster's override (`perVariant`) | a patch in the cluster kustomization | a patch in the cluster kustomization |
| In-flight change order landed through a class | the function bound at the class layer | `images:` in the overlays of the classes it reached |

A component says which it is in `component.yaml`:

```yaml
gitops:
  chart: meridian-service        # a chart under manifests/gitops/charts
  values: {...}                  # app values; strings are templates over .Scenario, .Values, .Component
# or
gitops: {kustomize: true}
```

The component's `notes:` map (beside `perVariant`, see `authoring-scenarios.md`) gives each
cluster override its reason. The export writes it as the commit message that introduces the
override and as a comment above the patch; the seeder puts the same text on the revision in
ConfigHub.

A chart directory holds the chart (`chart/`) and `bindings.yaml`, which says which value each
function the scenarios use sets, matched on the function name and its leading arguments:

```yaml
bindings:
  - {function: set-replicas, key: replicaCount, as: int}
  - {function: set-env-var, args: ["*", "LOG_LEVEL"], key: logLevel}
  - {function: set-string-path, args: ["apps/v1/Deployment", "spec.template.spec.containers.0.resources.limits.memory"], key: resources.limits.memory}
```

The functions are translated, not re-implemented: `set-replicas`, `set-env-var`,
`set-string-path` and `set-image-reference` become values through the bindings or JSON 6902
patches against the rendered root manifests (`set-image-reference` becomes an `images:`
entry). A call no binding covers, a function outside those four, or a `where` other than
`Slug = '…'` and `Slug IN (…)` is refused by name, so a scenario author sees what to add. A
scenario with a component that has no `gitops:` section cannot be exported.

Chart content comes from the plugin binary, not from the bundle stored in the org: an
exported scenario file that changes a component's manifests still exports against the
embedded charts, and `verify` is what tells you whether they still agree.

## History

Without `--no-history` the export is a Git repository whose history is laid out from the
scenario: the platform stack on the first class's clusters, the other clusters, each workload
onboarded three patch versions ago and bumped since, the cluster overrides with their notes as
the commit message, and finally the in-flight change orders, dated three days before the
export. Authors are the owning teams. The last commit is the opening state, byte for byte what
`--no-history` writes. The history is there for the trace-back story (`git log -S`, `git
blame`) and to make the repository read as two years old; its dates are relative to the
export time and its intermediate versions are counted back from the scenario's.

## Walkthroughs

Each page under `docs/before-after/` takes one question a platform team gets and answers it
in the repository and in the org, with the real commands and their real output:

- [trace-a-production-problem.md](before-after/trace-a-production-problem.md): an OOMKilled pod on one prod cluster, traced to its memory limit, to the one cluster that already differs and why, and to the fix and its blast radius.

## What it is not

The repository is not deployable as is: the charts are the in-house charts the units imply,
not the upstream cert-manager and traefik charts, and no cluster Secrets are included. It is a
reading artifact and the input to a comparison, and a reviewer who lives in Argo CD and Helm
should read it before it goes in front of a customer.
