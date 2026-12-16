# Trace a production problem to its fix

The same fleet twice: once as the GitOps repository `cub demo gitops export` writes, once as
the org `cub demo up` seeds. The two hold the same configuration, which `cub demo gitops
verify` checks. What differs is what you can ask of it. This walkthrough asks four questions
an on-call engineer asks, in the order they come up, and answers each one both ways with the
real commands and their real output.

The situation: catalog-api on `eu-west-prod1` is restarting. The pod events say `OOMKilled`.

Set up the two sides:

```bash
cub demo install starter && cub demo up            # the org
cub demo gitops export ~/meridian-fleet            # the repository
cd ~/meridian-fleet
```

## 1. What memory limit is it running with?

### The repository

The cluster directory for catalog-api on eu-west-prod1 names no memory at all:

```console
$ cat clusters/eu-west-prod1/catalog-api/kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
helmGlobals:
  chartHome: ../../../charts
helmCharts:
  - name: meridian-service
    releaseName: catalog-api
    namespace: catalog-api
    valuesFile: ../../../apps/catalog-api/values.yaml
    additionalValuesFiles:
      - ../../../apps/catalog-api/values-prod.yaml
      - ../values.yaml
```

A chart and three values files, merged in an order you have to know. Grep for the word:

```console
$ grep -rn memory apps/catalog-api charts/meridian-service/values.yaml
apps/catalog-api/values-dev.yaml:8:    memory: 512Mi
apps/catalog-api/values-prod.yaml:8:    memory: 512Mi
charts/meridian-service/values.yaml:26:    memory: 128Mi
charts/meridian-service/values.yaml:28:    memory: 512Mi
```

Four lines. One is a request, one is for dev, and two happen to agree. You believe the answer
is 512Mi. To know it, render the directory the way Argo CD does:

```console
$ scripts/render.sh clusters/eu-west-prod1/catalog-api \
    | yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].resources.limits'
cpu: 1000m
memory: 512Mi
```

### ConfigHub

The unit is the literal form. There is nothing to render:

```console
$ cub unit data --space catalog-api-eu-west-prod1 api \
    | yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].resources.limits'
cpu: 1000m
memory: 512Mi
```

## 2. Is every cluster at 512Mi, or has someone been here before?

### The repository

Grep the cluster directories:

```console
$ grep -rln memory clusters/
clusters/us-east-prod1/catalog-api/kustomization.yaml
```

One hit, and you were lucky to get it: it is a Kustomize patch, so the value is in a file
under `clusters/`. An override that lived in a values file, a chart default or a Helm template
would not be found this way. To compare what the clusters actually run you render each one:

```console
$ for d in clusters/*/catalog-api; do printf '%-40s' "$d"; \
    scripts/render.sh "$d" | yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].resources.limits.memory'; done
clusters/eu-west-dev1/catalog-api       512Mi
clusters/eu-west-prod1/catalog-api      512Mi
clusters/us-east-dev1/catalog-api       512Mi
clusters/us-east-prod1/catalog-api      2Gi
clusters/us-east-prod2/catalog-api      512Mi
clusters/us-east-retail-prod1/catalog-api 512Mi
```

So us-east-prod1 runs four times the memory of its siblings. Nothing in the files for
eu-west-prod1 pointed at that.

### ConfigHub

Ask the org for every Deployment whose limit is 2Gi, whoever owns it and wherever it runs:

```console
$ cub unit list --resource-type apps/v1/Deployment \
    --where-data "spec.template.spec.containers.*.resources.limits.memory = '2Gi'"
NAME    SPACE                        ...
api     catalog-api-us-east-prod1
```

Or read the value off every catalog-api unit in one call:

```console
$ cub function get --where "Slug = 'api' AND Labels.Component = 'catalog-api'" --show output \
    -o 'jq=.SpaceSlug + "\t" + (.Output.Payload|rtrimstr("\n"))' \
    get-yq '.spec.template.spec.containers[0].resources.limits.memory'
catalog-api-base	512Mi
catalog-api-dev	512Mi
catalog-api-prod	512Mi
catalog-api-eu-west-prod1	512Mi
catalog-api-eu-west-dev1	512Mi
catalog-api-us-east-retail-prod1	512Mi
catalog-api-us-east-prod1	2Gi
catalog-api-us-east-prod2	512Mi
catalog-api-us-east-dev1	512Mi
```

The query is over the configuration as it is, so it finds the override however it was made.
The three base rows say where the 512Mi comes from.

## 3. Why is us-east-prod1 different?

### The repository

Git answers this one well, once you know which file to ask about:

```console
$ git log --format='%h %ad %an  %s' --date=short -- clusters/us-east-prod1/catalog-api/kustomization.yaml
d017b8a 2026-07-19 platform-team  catalog-api on us-east-prod1: raise the memory limit to 2Gi: OOMKilled under peak traffic (INC-2311)
51947d8 2025-06-04 retail-platform  catalog-api: onboard on the meridian-service chart
```

Someone hit this five months ago on the busiest cluster and fixed that cluster.

### ConfigHub

The unit's own history says the same:

```console
$ cub revision list --space catalog-api-us-east-prod1 api
NUM    UNIT    SOURCE       CHANGESET    CHANGEORDERS    TAGS         DESCRIPTION
4      api     SetGuard                                  release-2    Set path protection
3      api     Invoke                                                 catalog-api on us-east-prod1: raise the memory ...
2      api     CloneUnit                                              Cloned from 439fceb7-4bd6-4766-a865-2408eaccd80...
1      api     CloneUnit                                              Empty revision preceding the unit's first content
```

Revision 4 is the part the repository has no word for: the override is protected, so a change
from upstream will not silently flatten it. Keep that in mind for the next step.

## 4. Where do I make the fix, and what else changes when I do?

The fix is to raise the prod limit for catalog-api to 1Gi everywhere, and leave us-east-prod1
at its 2Gi.

### The repository

There are three places the value could go, and the README says which to prefer. What it
cannot say is what each one changes:

- **Another cluster patch** on eu-west-prod1. Fastest, and now two clusters disagree with `values-prod.yaml` for reasons recorded in two commit messages.
- **`apps/catalog-api/values-prod.yaml`.** The right place. The us-east-prod1 patch still wins there, which is what you want, provided you remembered the patch exists.
- **The chart default** in `charts/meridian-service/values.yaml`. Tempting if you think of 512Mi as the fleet default. It does not touch catalog-api at all, because both of its environment files set the value, and it changes storefront on six clusters, because storefront's values never mention memory.

The only way to see any of that is to render all 29 cluster directories before and after and
compare:

```console
$ for d in clusters/*/*/; do scripts/render.sh "$d" > "/tmp/before-${d//\//_}"; done
$ sed -i '' 's/memory: 512Mi/memory: 1Gi/' apps/catalog-api/values-prod.yaml
$ for d in clusters/*/*/; do scripts/render.sh "$d" | cmp -s - "/tmp/before-${d//\//_}" || echo "$d"; done
clusters/eu-west-prod1/catalog-api/
clusters/us-east-prod2/catalog-api/
clusters/us-east-retail-prod1/catalog-api/
```

Done for each candidate, that gives:

| Change | Cluster directories that render differently |
|---|---|
| `values-prod.yaml` 512Mi → 1Gi | `eu-west-prod1/catalog-api`, `us-east-prod2/catalog-api`, `us-east-retail-prod1/catalog-api` |
| chart default 512Mi → 1Gi | `storefront` on all six of its clusters, and no catalog-api directory |

In the starter fleet the full render takes a second. The cost is knowing that it is the only
way to answer the question, and reading a diff over 29 documents for one line.

### ConfigHub

The unit on eu-west-prod1 says where it comes from:

```console
$ cub unit get --space catalog-api-eu-west-prod1 api | grep Upstream
Upstream Space                catalog-api-prod
Upstream Unit                 api
Upstream Revision Num         3
```

So the fix goes in the prod base, with its reason:

```console
$ cub function set --space catalog-api-prod --where "Slug = 'api'" \
    --change-desc "raise the prod memory limit to 1Gi: catalog-api OOMKilled on eu-west-prod1 (INC-2598)" \
    set-string-path apps/v1/Deployment spec.template.spec.containers.0.resources.limits.memory 1Gi
```

Open a change order for it. Headed nowhere in particular, it is headed wherever the prod
base's links go:

```console
$ cub changeorder create --space catalog-api-prod catalog-api-memory-1gi \
    --description "raise the prod memory limit to 1Gi: catalog-api OOMKilled on eu-west-prod1 (INC-2598)"
$ cub changeorder get --space catalog-api-prod catalog-api-memory-1gi | grep In-Scope
In-Scope Spaces    catalog-api-eu-west-prod1, catalog-api-prod, catalog-api-us-east-prod1, catalog-api-us-east-prod2, catalog-api-us-east-retail-prod1
```

Then ask what promoting it would do, before it does anything:

```console
$ cub variant promote --change-order catalog-api-prod/catalog-api-memory-1gi --dry-run -o mutations
Changes to unit api from promote:
Resource: apps/v1/Deployment catalog-api/catalog-api-api
  ~ [Update] spec.template.spec.containers.?name=api.resources.limits.memory
      512Mi → 1Gi
...
Would withhold 1 change on unit api:
REASON     RESOURCE                       PATH                                                                  CHANGE
Guarded    catalog-api/catalog-api-api    spec.template.spec.containers.?name=api;@0.resources.limits.memory    Update 1Gi
Pass --clearance "Override=Upstream" to clear their guards.
```

Three clusters would move to 1Gi. On us-east-prod1 the change is withheld, by name, with the
reason: the path is guarded. You did not have to remember the override. Promote:

```console
$ cub variant promote --change-order catalog-api-prod/catalog-api-memory-1gi
Skipping catalog-api-prod, a space the change comes from
Promoting catalog-api-us-east-retail-prod1...
Upgraded 1 unit(s) behind their upstream
Promoting catalog-api-us-east-prod2...
Upgraded 1 unit(s) behind their upstream
Promoting catalog-api-us-east-prod1...
Upgraded 1 unit(s) behind their upstream

Withheld 1 change on unit api:
REASON     RESOURCE                       PATH                                                                  CHANGE
Guarded    catalog-api/catalog-api-api    spec.template.spec.containers.?name=api;@0.resources.limits.memory    Update 1Gi
Apply them with: cub unit conflicts --space catalog-api-us-east-prod1 api --apply --clearance "Override=Upstream"
Promoting catalog-api-eu-west-prod1...
Upgraded 1 unit(s) behind their upstream
```

And the same question as in step 2, afterwards:

```console
$ cub function get --where "Slug = 'api' AND Labels.Component = 'catalog-api' AND Labels.Environment = 'prod'" \
    --show output -o 'jq=.SpaceSlug + "\t" + (.Output.Payload|rtrimstr("\n"))' \
    get-yq '.spec.template.spec.containers[0].resources.limits.memory'
catalog-api-us-east-prod2	1Gi
catalog-api-us-east-prod1	2Gi
catalog-api-eu-west-prod1	1Gi
catalog-api-us-east-retail-prod1	1Gi
```

Every prod cluster's unit now carries a revision tagged with the change order, with the
incident in its description, which is where the next on-call engineer will find it:

```console
$ cub revision list --space catalog-api-eu-west-prod1 api
NUM    UNIT    SOURCE         CHANGESET    CHANGEORDERS                        TAGS                                DESCRIPTION
4      api     UpgradeUnit                 catalog-api-prod/catalog-api-...    catalog-api-prod/catalog-api-...    Replayed revision 4 of catalog-api-prod/api: ra...
3      api     Invoke                                                          catalog-api-prod/catalog-api-...    eu-west region settings for catalog-api| Functi...
```

## What the two sides showed

| Question | The repository | ConfigHub |
|---|---|---|
| What is it running with? | Render the directory; the source files do not say | Read the unit |
| Who else differs? | Grep finds overrides only in the form they were written; render every directory to compare | One query over the configuration, across teams |
| Why? | `git log` on the file, once you know the file | `cub revision list` on the unit |
| Where to fix, and what else moves? | Pick a layer; render all 29 directories twice and diff | The unit names its upstream; the dry run lists each space's change and what is withheld |

Both sides hold the same configuration and both can answer every question. In the repository
each answer is a render and a comparison you have to think to make, and the one existing
override is a fact you have to carry in your head. In ConfigHub the answers are reads, and the
override is a fact the system holds and enforces.

## Recording

The two `.tape` files beside this page record each side with [vhs](https://github.com/charmbracelet/vhs):
`trace-a-production-problem.before.tape` in an exported repository (`MERIDIAN_FLEET`, default
`~/meridian-fleet`) and `trace-a-production-problem.after.tape` against the active cub context,
which it changes. Join the two clips with `ffmpeg -f concat`.

To put the org back for another run:

```bash
cub demo reset --yes
```
