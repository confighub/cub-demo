# Records the repository side of trace-a-production-problem.md.
# vhs trace-a-production-problem.before.tape, with MERIDIAN_FLEET pointing at
# a "cub demo gitops export" of the starter scenario (default ~/meridian-fleet).
Output trace-a-production-problem.before.mp4

Require kustomize
Require helm
Require yq

Set Shell bash
Set FontSize 14
Set Width 1720
Set Height 860
Set Padding 20
Set TypingSpeed 20ms
Set WaitTimeout 120s

Hide
Type `export PATH=/opt/homebrew/bin:/usr/local/bin:$PATH; cd "${MERIDIAN_FLEET:-$HOME/meridian-fleet}" && git checkout -q -- . && clear`
Enter
Wait
Show

Type `# THE REPOSITORY. catalog-api on eu-west-prod1 is OOMKilled. What limit is it running with?`
Enter
Sleep 2s
Type `cat clusters/eu-west-prod1/catalog-api/kustomization.yaml`
Enter
Wait
Sleep 4s
Type `# No memory in there. Grep the values and the chart:`
Enter
Sleep 1s
Type `grep -rn memory apps/catalog-api charts/meridian-service/values.yaml`
Enter
Wait
Sleep 4s
Type `# Four lines, three files. To know, render it the way Argo CD does:`
Enter
Sleep 1s
Type `scripts/render.sh clusters/eu-west-prod1/catalog-api | yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].resources.limits'`
Enter
Wait
Sleep 4s
Type `clear`
Enter
Type `# Is every cluster at 512Mi? Render each one:`
Enter
Sleep 1s
Type `for d in clusters/*/catalog-api; do printf '%-42s' "$d"; scripts/render.sh "$d" | yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].resources.limits.memory'; done`
Enter
Wait
Sleep 5s
Type `# us-east-prod1 runs 2Gi. Why? Ask git about that file:`
Enter
Sleep 1s
Type `git log --format='%h %ad %an  %s' --date=short -- clusters/us-east-prod1/catalog-api/kustomization.yaml`
Enter
Wait
Sleep 5s
Type `clear`
Enter
Type `# Fix: 1Gi for prod in apps/catalog-api/values-prod.yaml. What else changes? Render all 29 directories, twice.`
Enter
Sleep 2s
Type `for d in clusters/*/*/; do scripts/render.sh "$d" > "/tmp/before-${d//\//_}"; done`
Enter
Wait
Type `sed -i '' 's/memory: 512Mi/memory: 1Gi/' apps/catalog-api/values-prod.yaml`
Enter
Wait
Type `for d in clusters/*/*/; do scripts/render.sh "$d" | cmp -s - "/tmp/before-${d//\//_}" || echo "$d"; done`
Enter
Wait
Sleep 5s
Type `# Three prod clusters change. us-east-prod1 keeps its 2Gi because its patch wins, which you had to remember.`
Enter
Sleep 5s
Hide
Type `git checkout -q -- . && rm -f /tmp/before-clusters_*`
Enter
Wait
Show
