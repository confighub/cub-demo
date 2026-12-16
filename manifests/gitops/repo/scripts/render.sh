#!/usr/bin/env bash
# Render what Argo CD applies: scripts/render.sh [clusters/<cluster>/<component>...]
# With no argument, every cluster directory, each preceded by a comment line.
set -euo pipefail
cd "$(dirname "$0")/.."
if [ $# -eq 0 ]; then set -- clusters/*/*/; fi
for dir in "$@"; do
  dir="${dir%/}"
  echo "# ${dir}"
  kustomize build --enable-helm --load-restrictor LoadRestrictionsNone "${dir}"
done
