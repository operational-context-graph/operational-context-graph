#!/usr/bin/env bash
# Print the services of the OCM bundle, one per line.
#
# The list is every `ociImage` resource in the component constructor. The
# constructor is the only place to add a service to the bundle. Each service
# name is also the name of its image, its Helm subchart, its bake target and its
# key in image-values.yaml.
#
# Usage:
#   scripts/ocm-services.sh
#
# Env:
#   OCM_CONSTRUCTOR  — constructor file (default: .ocm/component-constructor.yaml)
#
# Run from the repository root.

set -euo pipefail

CONSTRUCTOR="${OCM_CONSTRUCTOR:-.ocm/component-constructor.yaml}"

command -v yq >/dev/null 2>&1 || { echo "error: yq: not found" >&2; exit 1; }
[ -s "$CONSTRUCTOR" ] || { echo "error: ${CONSTRUCTOR}: missing or empty" >&2; exit 1; }

services=$(yq '.components[0].resources[] | select(.type == "ociImage") | .name' "$CONSTRUCTOR")
[ -n "$services" ] || { echo "error: no ociImage resource in ${CONSTRUCTOR}" >&2; exit 1; }

# A name becomes a file name, a shell word, a Helm value key and an image name.
seen=" "
while IFS= read -r name; do
  if ! [[ "$name" =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
    echo "error: service name '${name}' in ${CONSTRUCTOR} must match ^[a-z0-9][a-z0-9-]*\$" >&2
    exit 1
  fi
  case "$seen" in
    *" $name "*) echo "error: service '${name}' appears twice in ${CONSTRUCTOR}" >&2; exit 1 ;;
  esac
  seen="${seen}${name} "
done <<<"$services"

printf '%s\n' "$services"
