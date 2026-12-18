#!/usr/bin/env bash
# Publish a signed OCM bundle from the local CTF to a target repository.
#
# Stages: verify-source → check-absent → transfer → verify-target → verify-content
#
# - verify-source:  the local CTF must carry a valid signature before it ships.
# - check-absent:   fail if the component version already exists in the target
#                   with a different descriptor. `ocm transfer` overwrites an
#                   existing version without warning, so published versions
#                   need this guard. A version that exists with exactly the
#                   signed descriptor is a finished or interrupted publish of
#                   the same bundle; the script skips the transfer and verifies.
# - transfer:       copy the CTF to the target repository.
# - verify-target:  re-verify the signature against the copy in the target.
#                   This checks the descriptor signature only.
# - verify-content: download every resource from the target and discard it.
#                   `ocm verify` passes when blobs are missing, so only a
#                   download proves that the push is complete.
#
# Usage:
#   scripts/ocm-publish.sh <version> <target-repository>
#
# Args:
#   version             — component version to publish (e.g. 1.2.3). A dev.* version
#                         is normalized to 0.0.0-dev.*, as in ocm-bundle.sh.
#   target-repository   — OCM repository spec (e.g. oci::ghcr.io/my-org/ocm)
#
# Env:
#   SOURCE_CTF          — local CTF repository spec (default: ctf::./bin/ctf//)
#   OCM_CONFIG          — OCM configuration file (default: .ocm/config)
#
# Run from the repository root.

set -euo pipefail

VERSION="${1:?version argument required}"
TARGET="${2:?target-repository argument required}"
case "$TARGET" in -*) echo "error: target-repository must not start with '-'" >&2; exit 1 ;; esac
# Drop trailing slashes; the component reference adds its own //.
while [[ "$TARGET" == */ ]]; do TARGET="${TARGET%/}"; done
# Same normalization as scripts/ocm-bundle.sh: CI passes dev.YYYYMMDD-sha.
if [[ "$VERSION" == dev.* ]]; then
  VERSION="0.0.0-${VERSION}"
fi
# Publish only to GHCR. A plain-HTTP or arbitrary target would send credentials
# and signed content elsewhere. Local test registries set OCM_PUBLISH_ALLOW_ANY_TARGET=1.
if [[ "$TARGET" != oci::ghcr.io/* && "${OCM_PUBLISH_ALLOW_ANY_TARGET:-0}" != "1" ]]; then
  echo "error: target-repository must start with oci::ghcr.io/ (got '${TARGET}')" >&2
  exit 1
fi

OCM_COMPONENT="github.com/operational-context-graph/operational-context-graph"
SOURCE_CTF="${SOURCE_CTF:-ctf::./bin/ctf//}"
SOURCE_REF="${SOURCE_CTF}${OCM_COMPONENT}:${VERSION}"
# The target spec ends in the repository path; the component follows after //.
TARGET_REF="${TARGET}//${OCM_COMPONENT}:${VERSION}"

command -v ocm >/dev/null 2>&1 || { echo "error: ocm: not found" >&2; exit 1; }

for tool in jq tar; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool: not found" >&2; exit 1; }
done
# shellcheck source=scripts/ocm-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/ocm-lib.sh"
require_version VERSION "$VERSION"

# ---------------------------------------------------------------------------
# Stage 1: verify-source
# ---------------------------------------------------------------------------

echo "verify-source: ${SOURCE_REF}"
# The signed digest of the source descriptor. The target must carry exactly this
# descriptor, so pin every later read of the source and the target to it.
SOURCE_PINNED=$(pin_ref "${SOURCE_REF}" ocg-sig) \
  || { echo "error: ${SOURCE_REF} cannot be read or has no ocg-sig signature" >&2; exit 1; }
PIN_SUFFIX="${SOURCE_PINNED#"${SOURCE_REF}"}"
TARGET_PINNED="${TARGET_REF}${PIN_SUFFIX}"
ocm verify component-version --signature ocg-sig "${SOURCE_PINNED}"
echo "verify-source: OK"

# ---------------------------------------------------------------------------
# Stage 2: check-absent
# ---------------------------------------------------------------------------
# Only a "component version not found" answer proves the version is absent.
# Any other failure (auth, network, registry error) stops the publish, because
# it does not prove that the version is absent.

# A version that exists with exactly the signed descriptor of the source is a
# completed or interrupted publish of the same bundle. Skip the transfer and run
# the verify stages, so a re-run after a late failure can finish. A version that
# exists with any other descriptor is never overwritten.

echo "check-absent: ${TARGET_REF}"
RESUME=0
if ocm get component-version "${TARGET_PINNED}" -o json >/dev/null 2>&1; then
  # The pin covers the signed fields only. Labels and access are not signed, so
  # require the whole descriptor to equal the source before the transfer is skipped.
  if [ "$(ocm get component-version "${SOURCE_PINNED}" -o json | jq -S -c '.[0]')" \
       != "$(ocm get component-version "${TARGET_PINNED}" -o json | jq -S -c '.[0]')" ]; then
    echo "error: ${OCM_COMPONENT}:${VERSION} exists in ${TARGET} with the signed digest but a different descriptor; refusing to overwrite" >&2
    exit 1
  fi
  RESUME=1
  echo "check-absent: version already exists with the same descriptor; skipping the transfer"
elif lookup_err=$(ocm get component-version "${TARGET_REF}" -o json 2>&1 >/dev/null); then
  echo "error: ${OCM_COMPONENT}:${VERSION} already exists in ${TARGET} with a different descriptor; refusing to overwrite" >&2
  echo "       Published versions are immutable. Publish a new version, or delete the" >&2
  echo "       version in the registry first." >&2
  exit 1
elif ! grep -q 'component version not found' <<<"${lookup_err}"; then
  echo "error: could not determine whether ${VERSION} exists in ${TARGET}:" >&2
  printf '%s\n' "${lookup_err}" >&2
  exit 1
else
  echo "check-absent: OK (version not present)"
fi

# ---------------------------------------------------------------------------
# Stage 3: transfer
# ---------------------------------------------------------------------------

if [ "$RESUME" = 1 ]; then
  echo "transfer: skipped"
else
  echo "transfer: ${SOURCE_REF} → ${TARGET}"
  ocm transfer component-version "${SOURCE_PINNED}" "${TARGET}"
  echo "transfer: OK"
fi

# ---------------------------------------------------------------------------
# Stage 4: verify-target
# ---------------------------------------------------------------------------

echo "verify-target: ${TARGET_PINNED}"
ocm verify component-version --signature ocg-sig "${TARGET_PINNED}"
echo "verify-target: OK"

# ---------------------------------------------------------------------------
# Stage 5: verify-content
# ---------------------------------------------------------------------------

WORK=$(mktemp -d)
trap 'rm -rf "${WORK}"' EXIT

RESOURCES=()
while IFS= read -r resource_name; do
  RESOURCES+=("${resource_name}")
done < <(ocm get component-version "${TARGET_PINNED}" -o json | jq -er '.[0].component.resources[].name')
[ "${#RESOURCES[@]}" -gt 0 ] || { echo "error: no resources found in ${TARGET_REF}" >&2; exit 1; }

echo "verify-content: downloading ${#RESOURCES[@]} resources from ${TARGET}"
for name in "${RESOURCES[@]}"; do
  # The name comes from the registry and becomes a path below ${WORK}.
  if ! [[ "$name" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
    echo "error: unexpected resource name '${name}'" >&2
    exit 1
  fi
  ocm download resource "${TARGET_PINNED}" \
    --identity "name=${name}" \
    --extraction-policy disable \
    --output "${WORK}/${name}" >/dev/null
  rm -rf "${WORK:?}/${name}"
  echo "  ${name}: OK"
done
echo "verify-content: OK — published ${OCM_COMPONENT}:${VERSION} to ${TARGET}"
