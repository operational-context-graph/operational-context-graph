#!/usr/bin/env bash
# Write component version labels into .ocm/component-constructor.yaml.
#
# Reads the resolved component versions from the environment and upserts a
# labels block on the first component entry. Any existing labels are replaced.
# The services are the ociImage resources of the constructor (see
# scripts/ocm-services.sh). Each service needs a variable V_<NAME>, where <NAME>
# is the service name in upper case with "-" replaced by "_".
#
# Usage:
#   V_DATA_INGESTION=1.2.3 \
#   V_INVENTORY_CONNECTOR=0.4.1 \
#   V_INVENTORY_STORE=0.4.1 \
#   V_TELEMETRY_STORE=0.3.0 \
#   scripts/update-ocm-component-labels.sh
#
# Stages the modified file with git add; caller is responsible for committing.

set -euo pipefail

CONSTRUCTOR=".ocm/component-constructor.yaml"

[ -f "$CONSTRUCTOR" ] || { echo "error: $CONSTRUCTOR not found" >&2; exit 1; }

# Replace (or insert) the labels block under components[0], one label per service.
yq -i '.components[0].labels = []' "$CONSTRUCTOR"
while IFS= read -r svc; do
  var="V_$(printf '%s' "$svc" | tr 'a-z-' 'A-Z_')"
  value="${!var:-}"
  [ -n "$value" ] || { echo "error: ${var} is required for service ${svc}" >&2; git checkout -- "$CONSTRUCTOR" 2>/dev/null || true; exit 1; }
  NAME="component.version/${svc}" VALUE="$value" yq -i \
    '.components[0].labels += [{"name": strenv(NAME), "value": strenv(VALUE)}]' "$CONSTRUCTOR"
done < <("$(dirname "${BASH_SOURCE[0]}")/ocm-services.sh")

echo "OCM labels updated:"
yq '.components[0].labels' "$CONSTRUCTOR"

git add "$CONSTRUCTOR"
