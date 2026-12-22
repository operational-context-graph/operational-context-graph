#!/usr/bin/env bash
# Check that a built OCM bundle contains what the design requires.
#
# Checks, for the component version in <ref>:
#   - the chart, bundle-manifest, image-values, and one image per service exist
#   - every service image is an embedded OCI artifact: access type LocalBlob/v1,
#     an OCI manifest or index media type, and the ociArtifactDigest/v1 digest.
#     An image added without the OCI layout media type becomes an opaque
#     application/x-tar blob that no registry or runtime can pull.
#   - every version in the bundle is the component version: each resource
#     version, the version in the bundle manifest, and the chart's version and
#     appVersion. A release bundle never shows a dev version.
#   - when <dev-ref> is given, the content equals the dev bundle: equal digests
#     for images and image-values, an equal bundle manifest apart from its
#     version, and an equal chart apart from its version and appVersion.
#
# `ocm verify` does not catch any of this. It checks the descriptor signature
# only and passes when blobs are missing or stored in the wrong form.
#
# Usage:
#   scripts/ocm-check-bundle.sh <ref> [<dev-ref>]
#
# Env:
#   OCM_SERVICES  — space-separated service names (default: the ociImage resources of the constructor)
#   OCM_CONFIG    — OCM configuration file (default: .ocm/config)

set -euo pipefail

REF="${1:?component version reference required}"
DEV_REF="${2:-}"

for tool in ocm jq yq tar diff shasum; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool: not found" >&2; exit 1; }
done

# shellcheck source=scripts/ocm-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/ocm-lib.sh"

WORK=$(mktemp -d)
trap 'rm -rf "${WORK}"' EXIT

descriptor() {
  ocm get component-version "$1" -o json | jq -e '.[0]'
}

DESC=$(descriptor "$REF") || { echo "error: cannot read component version ${REF}" >&2; exit 1; }
VERSION=$(jq -r '.component.version' <<<"$DESC")

fail=0
err() { echo "error: $*" >&2; fail=1; }

res() { # <name> <jq path>
  jq -r --arg n "$1" ".component.resources[] | select(.name == \$n) | $2 // empty" <<<"$DESC"
}

# Download a resource to a fresh directory and print the path of its only file.
fetch() { # <ref> <name> <extra ocm flags...>
  local ref="$1" name="$2" key out
  shift 2
  key=$(printf '%s%s' "$ref" "$name" | shasum -a 256 | cut -c1-12)
  out="${WORK}/${key}"
  ocm download resource "$ref" --identity "name=${name}" "$@" --output "$out" >/dev/null
  if [ -d "$out" ]; then find "$out" -type f | head -1; else echo "$out"; fi
}

chart_yaml() { # <chart archive> -> Chart.yaml on stdout
  tar -xzOf "$1" "$(tar -tzf "$1" | grep -E '^(\./)?[^/]+/Chart\.yaml$' | head -1)"
}

EXPECTED="chart bundle-manifest image-values $OCM_SERVICES"
for name in $EXPECTED; do
  [ -n "$(res "$name" .name)" ] || err "resource '${name}' is missing"
done
# The bundle holds exactly the expected resources. An extra resource would
# escape every check below.
while IFS= read -r name; do
  case " $EXPECTED " in
    *" $name "*) ;;
    *) err "unexpected resource '${name}'" ;;
  esac
done < <(jq -r '.component.resources[].name' <<<"$DESC")

for svc in $OCM_SERVICES; do
  [ -n "$(res "$svc" .name)" ] || continue
  access=$(res "$svc" .access.type)
  media=$(res "$svc" .access.mediaType)
  algo=$(res "$svc" .digest.normalisationAlgorithm)
  [ "$access" = "LocalBlob/v1" ] \
    || err "$svc: access type is '${access}', expected LocalBlob/v1"
  case "$media" in
    application/vnd.oci.image.manifest.v1+json | application/vnd.oci.image.index.v1+json) ;;
    *) err "$svc: media type is '${media}', expected an OCI manifest or index; the image is not stored as an OCI artifact" ;;
  esac
  [ "$algo" = "ociArtifactDigest/v1" ] \
    || err "$svc: digest algorithm is '${algo}', expected ociArtifactDigest/v1"
done

# --- versions ---------------------------------------------------------------

for name in chart bundle-manifest image-values $OCM_SERVICES; do
  v=$(res "$name" .version)
  [ -z "$v" ] || [ "$v" = "$VERSION" ] \
    || err "$name: resource version '${v}' differs from component version '${VERSION}'"
done

NEW_CHART=""
NEW_MANIFEST=""
if [ -n "$(res chart .name)" ]; then
  NEW_CHART=$(fetch "$REF" chart --transformer helm)
  chart_version=$(chart_yaml "$NEW_CHART" | yq '.version')
  chart_app_version=$(chart_yaml "$NEW_CHART" | yq '.appVersion')
  [ "$chart_version" = "$VERSION" ] \
    || err "chart: version '${chart_version}' differs from component version '${VERSION}'"
  [ "$chart_app_version" = "$VERSION" ] \
    || err "chart: appVersion '${chart_app_version}' differs from component version '${VERSION}'"
fi
if [ -n "$(res bundle-manifest .name)" ]; then
  NEW_MANIFEST=$(fetch "$REF" bundle-manifest)
  manifest_version=$(yq '.version' "$NEW_MANIFEST")
  [ "$manifest_version" = "$VERSION" ] \
    || err "bundle-manifest: version '${manifest_version}' differs from component version '${VERSION}'"
fi

# --- content equals the dev bundle -------------------------------------------

if [ -n "$DEV_REF" ]; then
  DEV_DESC=$(descriptor "$DEV_REF") || { echo "error: cannot read dev component version ${DEV_REF}" >&2; exit 1; }
  # Provider and labels are part of the release, so they must match the dev bundle.
  for field in .component.provider '.component.labels // []'; do
    [ "$(jq -S -c "$field" <<<"$DESC")" = "$(jq -S -c "$field" <<<"$DEV_DESC")" ] \
      || err "descriptor field '${field}' differs from the dev bundle"
  done
  for name in image-values $OCM_SERVICES; do
    new=$(res "$name" .digest.value)
    old=$(jq -r --arg n "$name" '.component.resources[] | select(.name == $n) | .digest.value // empty' <<<"$DEV_DESC")
    [ -n "$old" ] && [ "$new" = "$old" ] \
      || err "$name: digest '${new}' differs from dev bundle digest '${old}'"
  done

  # Re-adding a resource can rewrite its OCI manifest, and the version fields
  # change on purpose. Compare the content apart from the version fields.
  if [ -n "$NEW_MANIFEST" ]; then
    dev_manifest=$(fetch "$DEV_REF" bundle-manifest)
    if ! diff <(yq 'del(.version)' "$dev_manifest") <(yq 'del(.version)' "$NEW_MANIFEST") >/dev/null; then
      err "bundle-manifest: content differs from the dev bundle apart from its version"
    fi
  fi
  if [ -n "$NEW_CHART" ]; then
    dev_chart=$(fetch "$DEV_REF" chart --transformer helm)
    mkdir -p "${WORK}/chart-dev" "${WORK}/chart-new"
    safe_untar "$dev_chart" "${WORK}/chart-dev"
    safe_untar "$NEW_CHART" "${WORK}/chart-new"
    for d in chart-dev chart-new; do
      for f in "${WORK}/${d}"/*/Chart.yaml; do
        yq -i 'del(.version) | del(.appVersion)' "$f"
      done
    done
    diff -r "${WORK}/chart-dev" "${WORK}/chart-new" >/dev/null \
      || err "chart: content differs from the dev bundle apart from its version and appVersion"
  fi
fi

[ "$fail" = 0 ] || exit 1
echo "check-bundle: OK (${REF})"
