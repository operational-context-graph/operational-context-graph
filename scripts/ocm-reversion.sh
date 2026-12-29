#!/usr/bin/env bash
# Re-version a signed OCM bundle from a source CTF to a new release version.
#
# Downloads the dev CTF from an OCI registry, verifies its signature, extracts
# all resources, builds a new CTF at the release version from the extracted
# artifacts, signs, and verifies.
#
# The release bundle never shows a dev version. The component version, every
# resource version, the version in the bundle manifest, and the version and
# appVersion of the chart all become the release version. Image and blob content
# stays identical to the dev bundle, and scripts/ocm-check-bundle.sh checks that.
#
# Stages: fetch → verify-source → extract → build → sign → verify
#
# Usage:
#   scripts/ocm-reversion.sh <dev-version> <release-version> <source-registry>
#
# Args:
#   dev-version       — version of the source dev bundle (e.g. 0.0.0-dev.20260118-abc1234)
#   release-version   — release version to produce (e.g. 1.2.3)
#   source-registry   — OCI registry base URL (e.g. ghcr.io/my-org)
#
# Env:
#   SIGN_KEY          — path to RSA private key PEM (default: /tmp/ocg-signing-key.pem)
#
# Outputs:
#   bin/ctf/          — new CTF at release-version
#   bin/ocg-<release-version>.ctf.tgz

set -euo pipefail

DEV_VERSION="${1:?dev-version argument required}"
RELEASE_VERSION="${2:?release-version argument required}"
SOURCE_REGISTRY="${3:?source-registry argument required}"

SIGN_KEY="${SIGN_KEY:-/tmp/ocg-signing-key.pem}"
OCM_COMPONENT="github.com/operational-context-graph/operational-context-graph"
WORKSPACE="bin/reversion-workspace"

# ---------------------------------------------------------------------------
# Prerequisites
# ---------------------------------------------------------------------------

for tool in ocm helm yq jq tar; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool: not found" >&2; exit 1; }
done

# shellcheck source=scripts/ocm-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/ocm-lib.sh"

require_version DEV_VERSION "$DEV_VERSION"
require_version RELEASE_VERSION "$RELEASE_VERSION"

if [ ! -s "$SIGN_KEY" ]; then
  echo "error: SIGN_KEY='$SIGN_KEY' does not exist or is empty" >&2
  exit 1
fi

if [ ! -s .ocm/ocg.pub.pem ]; then
  echo "error: .ocm/ocg.pub.pem: missing or empty" >&2
  exit 1
fi

echo "preflight: OK (DEV_VERSION=${DEV_VERSION} RELEASE_VERSION=${RELEASE_VERSION})"

# ---------------------------------------------------------------------------
# Stage 1: fetch — transfer dev CTF from OCI registry to local CTF
# ---------------------------------------------------------------------------

SOURCE_REF="oci::${SOURCE_REGISTRY}/ocm"
DEV_CTF_DIR="bin/dev-ctf"
DEV_CTF="ctf::./bin/dev-ctf//"

echo "fetch: transferring ${SOURCE_REF} (${DEV_VERSION}) → ${DEV_CTF_DIR}/ ..."
rm -rf "${DEV_CTF_DIR:?}/"
ocm transfer component-version \
  "${SOURCE_REF}//${OCM_COMPONENT}:${DEV_VERSION}" \
  "ctf::./bin/dev-ctf/"
echo "fetch: OK"

# ---------------------------------------------------------------------------
# Stage 2: verify-source — confirm dev CTF signature before trusting content
# ---------------------------------------------------------------------------

# Pin the reference to the signed digest of the descriptor. Every later read of
# the dev bundle then fails unless the descriptor is the one the signature
# covers, and every resource download is checked against the digest recorded in
# that descriptor. The signature does not cover access.localReference, so an
# unpinned download could be redirected to other content.
DEV_REF=$(pin_ref "${DEV_CTF}${OCM_COMPONENT}:${DEV_VERSION}" ocg-sig) \
  || { echo "error: dev bundle has no ocg-sig signature" >&2; exit 1; }

echo "verify-source: verifying dev CTF signature..."
ocm verify component-version \
  --signature ocg-sig \
  "${DEV_REF}"
echo "verify-source: OK (pinned to the signed descriptor digest)"

# ---------------------------------------------------------------------------
# Stage 3: extract — read resource versions from descriptor, download artifacts
# ---------------------------------------------------------------------------

rm -rf "${WORKSPACE}"
mkdir -p "${WORKSPACE}"

echo "extract: reading the dev descriptor..."
DESCRIPTOR_JSON=$(ocm get component-version "${DEV_REF}" -o json | jq -e '.[0]') || {
  echo "error: unexpected 'ocm get component-version' output; expected a non-empty array" >&2
  exit 1
}

for name in $OCM_SERVICES chart bundle-manifest image-values; do
  if ! jq -e --arg name "$name" '.component.resources[] | select(.name == $name)' \
      <<<"$DESCRIPTOR_JSON" >/dev/null; then
    echo "error: resource '${name}' not found in dev descriptor" >&2
    exit 1
  fi
done

echo "extract: downloading resources from dev CTF..."

for svc in $OCM_SERVICES; do
  echo "  ${svc} (OCI image → ${WORKSPACE}/${svc}-oci/)"
  ocm download resource "${DEV_REF}" \
    --identity "name=${svc}" \
    --output "${WORKSPACE}/${svc}-oci"
done

echo "  chart (Helm → ${WORKSPACE}/chart/)"
ocm download resource "${DEV_REF}" \
  --identity "name=chart" \
  --transformer helm \
  --output "${WORKSPACE}/chart"

echo "  bundle-manifest"
ocm download resource "${DEV_REF}" \
  --identity "name=bundle-manifest" \
  --output "${WORKSPACE}/bundle-manifest.yaml"

echo "  image-values"
ocm download resource "${DEV_REF}" \
  --identity "name=image-values" \
  --output "${WORKSPACE}/image-values.yaml"

echo "extract: OK"

# ---------------------------------------------------------------------------
# Stage 4: build — assemble new CTF at release version
# ---------------------------------------------------------------------------

HELM_TGZ=$(find "${WORKSPACE}/chart" -name "*.tgz" | head -1)
if [ -z "$HELM_TGZ" ]; then
  echo "error: no .tgz found under ${WORKSPACE}/chart after helm extraction" >&2
  exit 1
fi

# The chart carries its version in Chart.yaml. Repackage it at the release
# version. Only version and appVersion change.
CHART_SRC="${WORKSPACE}/chart-src"
rm -rf "$CHART_SRC" "${WORKSPACE}/chart-release"
mkdir -p "$CHART_SRC" "${WORKSPACE}/chart-release"
safe_untar "$HELM_TGZ" "$CHART_SRC"
CHART_ROOT=$(find "$CHART_SRC" -mindepth 1 -maxdepth 1 -type d | head -1)
helm package "$CHART_ROOT" \
  --version "$RELEASE_VERSION" --app-version "$RELEASE_VERSION" \
  -d "${WORKSPACE}/chart-release" >/dev/null
HELM_TGZ=$(find "${WORKSPACE}/chart-release" -name "*.tgz" | head -1)
[ -n "$HELM_TGZ" ] || { echo "error: helm package produced no chart archive" >&2; exit 1; }

# The bundle manifest records the bundle version.
RELEASE_VERSION="$RELEASE_VERSION" yq -i '.version = strenv(RELEASE_VERSION)' "${WORKSPACE}/bundle-manifest.yaml"

CONSTRUCTOR="${WORKSPACE}/component-constructor.yaml"
cat > "$CONSTRUCTOR" <<YAML
components:
  - name: ${OCM_COMPONENT}
    version: "${RELEASE_VERSION}"
    provider:
      name: operational-context-graph
    labels: []
    resources:
YAML

for svc in $OCM_SERVICES; do
  cat >> "$CONSTRUCTOR" <<YAML
      - name: ${svc}
        type: ociImage
        version: "${RELEASE_VERSION}"
        input:
          type: Dir/v1
          mediaType: application/vnd.ocm.software.oci.layout.v1+tar
          path: ${WORKSPACE}/${svc}-oci
YAML
done

cat >> "$CONSTRUCTOR" <<YAML
      - name: chart
        type: helmChart
        version: "${RELEASE_VERSION}"
        input:
          type: Helm/v1
          path: ${HELM_TGZ}
      - name: bundle-manifest
        type: blob
        version: "${RELEASE_VERSION}"
        input:
          type: File/v1
          mediaType: application/yaml
          path: ${WORKSPACE}/bundle-manifest.yaml
      - name: image-values
        type: blob
        version: "${RELEASE_VERSION}"
        input:
          type: File/v1
          mediaType: application/yaml
          path: ${WORKSPACE}/image-values.yaml
YAML

# Component labels come from the committed constructor, not from the dev
# descriptor. The signature does not cover labels unless they are marked as
# signing labels, so the dev descriptor is not a trusted source for them.
CONSTRUCTOR_LABELS=$(yq -o=json '.components[0].labels // []' .ocm/component-constructor.yaml)
if [ "$CONSTRUCTOR_LABELS" != "[]" ]; then
  LABELS_JSON="$CONSTRUCTOR_LABELS" yq -i \
    '.components[0].labels = (strenv(LABELS_JSON) | fromjson)' \
    "$CONSTRUCTOR"
  echo "build: labels taken from .ocm/component-constructor.yaml"
fi

rm -rf bin/ctf/
VERSION="$RELEASE_VERSION" ocm add component-version \
  --working-directory . \
  --constructor "$CONSTRUCTOR" \
  --repository "ctf::./bin/ctf/"
echo "build: OK"

# `ocm verify` passes when images are missing or stored as opaque tar blobs, so
# check the content explicitly: every image must be an OCI artifact, and every
# content must match the dev bundle, except for the version fields.
scripts/ocm-check-bundle.sh \
  "ctf::./bin/ctf//${OCM_COMPONENT}:${RELEASE_VERSION}" \
  "${DEV_REF}"

# ---------------------------------------------------------------------------
# Stage 5: sign
# ---------------------------------------------------------------------------

[ "$(realpath "$SIGN_KEY")" != "/tmp/ocg-signing-key.pem" ] && cp "$SIGN_KEY" /tmp/ocg-signing-key.pem || true
ocm sign component-version \
  --signature ocg-sig \
  "ctf::./bin/ctf//${OCM_COMPONENT}:${RELEASE_VERSION}"
echo "sign: OK"

# ---------------------------------------------------------------------------
# Stage 6: verify
# ---------------------------------------------------------------------------

ocm verify component-version \
  --signature ocg-sig \
  "ctf::./bin/ctf//${OCM_COMPONENT}:${RELEASE_VERSION}"

tar -czf "bin/ocg-${RELEASE_VERSION}.ctf.tgz" -C bin ctf/
echo "verify: OK — bin/ocg-${RELEASE_VERSION}.ctf.tgz"
