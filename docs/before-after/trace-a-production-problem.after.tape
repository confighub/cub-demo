# Records the ConfigHub side of trace-a-production-problem.md against the
# active cub context, which must hold the starter demo at its opening state
# ("cub demo reset --yes"). It changes the org: reset it again afterwards.
Output trace-a-production-problem.after.mp4

Require cub
Require yq

Set Shell bash
Set FontSize 14
Set Width 1720
Set Height 860
Set Padding 20
Set TypingSpeed 20ms
Set WaitTimeout 180s

Hide
Type `export PATH=/opt/homebrew/bin:/usr/local/bin:$PATH; cd ~ && clear`
Enter
Wait
Show

Type `# CONFIGHUB. The same fleet, the same question: what limit is catalog-api running with on eu-west-prod1?`
Enter
Sleep 2s
Type `cub unit data --space catalog-api-eu-west-prod1 api | yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].resources.limits'`
Enter
Wait
Sleep 4s
Type `# Is every cluster at 512Mi? Ask the whole org for any Deployment at 2Gi:`
Enter
Sleep 1s
Type `cub unit list --resource-type apps/v1/Deployment --where-data "spec.template.spec.containers.*.resources.limits.memory = '2Gi'"`
Enter
Wait
Sleep 4s
Type `# Or read the value off every catalog-api unit, bases included:`
Enter
Sleep 1s
Type `cub function get --where "Slug = 'api' AND Labels.Component = 'catalog-api'" --show output -o 'jq=.SpaceSlug + ": " + .Output.Payload[:-1]' get-yq '.spec.template.spec.containers[0].resources.limits.memory'`
Enter
Wait
Sleep 5s
Type `clear`
Enter
Type `# Why is us-east-prod1 different? The unit's own history:`
Enter
Sleep 1s
Type `cub revision list --space catalog-api-us-east-prod1 api --columns Revision.RevisionNum,Revision.Source,ChangeOrders,Revision.Description`
Enter
Wait
Sleep 5s
Type `# Fix: 1Gi for prod. The unit says where it comes from:`
Enter
Sleep 1s
Type `cub unit get --space catalog-api-eu-west-prod1 api | grep Upstream`
Enter
Wait
Sleep 4s
Type `cub function set --space catalog-api-prod --where "Slug = 'api'" --change-desc 'raise the prod memory limit to 1Gi: catalog-api OOMKilled on eu-west-prod1 (INC-2598)' set-string-path apps/v1/Deployment spec.template.spec.containers.0.resources.limits.memory 1Gi`
Enter
Wait
Sleep 2s
Type `cub changeorder create --space catalog-api-prod catalog-api-memory-1gi --description 'raise the prod memory limit to 1Gi: catalog-api OOMKilled on eu-west-prod1 (INC-2598)'`
Enter
Wait
Sleep 2s
Type `clear`
Enter
Type `# What would promoting it change? Ask before it does anything:`
Enter
Sleep 1s
Type `cub variant promote --change-order catalog-api-prod/catalog-api-memory-1gi --dry-run -o mutations`
Enter
Wait
Sleep 7s
Type `# Three clusters move to 1Gi. us-east-prod1 is withheld, by name: the override is guarded. Promote:`
Enter
Sleep 3s
Type `clear`
Enter
Type `cub variant promote --change-order catalog-api-prod/catalog-api-memory-1gi`
Enter
Wait
Sleep 5s
Type `clear`
Enter
Type `# And the same question afterwards:`
Enter
Sleep 1s
Type `cub function get --where "Slug = 'api' AND Labels.Component = 'catalog-api' AND Labels.Environment = 'prod'" --show output -o 'jq=.SpaceSlug + ": " + .Output.Payload[:-1]' get-yq '.spec.template.spec.containers[0].resources.limits.memory'`
Enter
Wait
Sleep 4s
Type `cub revision list --space catalog-api-eu-west-prod1 api --columns Revision.RevisionNum,Revision.Source,ChangeOrders,Revision.Description`
Enter
Wait
Sleep 6s
