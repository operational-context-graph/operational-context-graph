#!/usr/bin/env bash
# Pin a subchart image to a specific component version by tag and digest.
#
# Usage: pin-subchart-versions.sh <slug> <component-path> [version-override]
#
#   slug             Helm chart directory name under helm/charts/
#   component-path   Repo-relative path to the component (e.g. services/data-ingestion)
#   version-override Version string to use; if empty, resolves latest released semver tag
#
# Requires: yq, crane (for digest resolution), and GHCR auth for crane.
#
# Exits non-zero if no version resolves, the chart directory is missing,
# .image.tag is absent, or the digest cannot be resolved.
# Stages the modified values.yaml with git add; caller commits.
#
# If PIN_ROWS_FILE is set, appends one tab-separated row
# "<component-path>\t<version>\t<digest>" per invocation. The system release
# workflow collects these rows into the root CHANGELOG version table. A row is
# emitted on both the pinned and the already-pinned paths, so the table lists
# every component regardless of whether its pin changed.

set -euo pipefail

SLUG="${1:?slug required}"
COMPONENT_PATH="${2:?component-path required}"
OVERRIDE="${3:-}"

CRANE_BIN="${CRANE_BIN:-crane}"

# emit_row records the pinned component, version, and digest for the caller's
# CHANGELOG table. No-op unless PIN_ROWS_FILE is set, so the script stays usable
# standalone.
emit_row() {
  [ -n "${PIN_ROWS_FILE:-}" ] || return 0
  printf '%s\t%s\t%s\n' "${COMPONENT_PATH}" "${VERSION}" "${DIGEST}" >> "${PIN_ROWS_FILE}"
}

resolve_version() {
  if [ -n "${OVERRIDE}" ]; then
    local tag="${COMPONENT_PATH}/v${OVERRIDE}"
    if ! git tag --list | grep -qxF "${tag}"; then
      echo "::error::Override tag '${tag}' does not exist" >&2
      exit 1
    fi
    echo "${OVERRIDE}"
    return
  fi
  git tag --list "${COMPONENT_PATH}/v*" \
    | sed "s|${COMPONENT_PATH}/v||" \
    | sort -V \
    | tail -1
}

VERSION=$(resolve_version)
if [ -z "${VERSION}" ]; then
  echo "::error::No released version found for ${SLUG} (${COMPONENT_PATH}) and no override supplied"
  exit 1
fi

CHART_DIR="helm/charts/${SLUG}"
if [ ! -d "${CHART_DIR}" ]; then
  echo "::error::Helm chart directory ${CHART_DIR} does not exist"
  exit 1
fi

VALUES_FILE="${CHART_DIR}/values.yaml"
if [ "$(yq e '.image.tag // ""' "${VALUES_FILE}")" = "" ]; then
  echo "::error::Field .image.tag not found in ${VALUES_FILE}"
  exit 1
fi

REPOSITORY=$(yq e '.image.repository' "${VALUES_FILE}")
if [ -z "${REPOSITORY}" ] || [ "${REPOSITORY}" = "null" ]; then
  echo "::error::Field .image.repository not found in ${VALUES_FILE}"
  exit 1
fi

# Resolve the immutable digest for the release-version image tag. crane digest
# returns the manifest digest the tag currently points at; we record that so the
# chart no longer depends on the tag staying put.
IMAGE_REF="${REPOSITORY}:${VERSION}"
DIGEST=$("${CRANE_BIN}" digest "${IMAGE_REF}" 2>/dev/null || true)
if [ -z "${DIGEST}" ]; then
  echo "::error::Could not resolve digest for ${IMAGE_REF}. Is the component image published at this version?"
  exit 1
fi
if [[ "${DIGEST}" != sha256:* ]]; then
  echo "::error::Resolved digest '${DIGEST}' for ${IMAGE_REF} is not a sha256 reference"
  exit 1
fi

CURRENT_TAG=$(yq e '.image.tag' "${VALUES_FILE}")
CURRENT_DIGEST=$(yq e '.image.digest // ""' "${VALUES_FILE}")
if [ "${CURRENT_TAG}" = "${VERSION}" ] && [ "${CURRENT_DIGEST}" = "${DIGEST}" ]; then
  echo "${SLUG}: already at ${VERSION} (${DIGEST}), no change"
  emit_row
  exit 0
fi

# Rewrite only the tag and digest scalars inside the image: block. Editing the
# two lines in place preserves blank lines and comments elsewhere in the file;
# `yq -i` would re-emit the whole document and strip them, making release diffs
# unreviewable. awk scopes the match to the image: mapping so a stray tag:/digest:
# elsewhere is never touched.
TMP="$(mktemp)"
awk -v ver="${VERSION}" -v dig="${DIGEST}" '
  # Track whether we are inside the top-level image: mapping. A line with no
  # leading space that is not "image:" ends the block.
  /^image:[[:space:]]*$/ { in_image = 1; print; next }
  /^[^[:space:]]/ && !/^image:[[:space:]]*$/ { in_image = 0 }
  in_image && /^[[:space:]]*tag:/ {
    sub(/tag:.*/, "tag: \"" ver "\""); print; next
  }
  in_image && /^[[:space:]]*digest:/ {
    sub(/digest:.*/, "digest: \"" dig "\""); print; next
  }
  { print }
' "${VALUES_FILE}" > "${TMP}"
mv "${TMP}" "${VALUES_FILE}"

# Fail loudly if the rewrite did not land both values (e.g. the keys were absent
# or indented unexpectedly). Prevents a silently unpinned chart from shipping.
if [ "$(yq e '.image.tag' "${VALUES_FILE}")" != "${VERSION}" ] || \
   [ "$(yq e '.image.digest' "${VALUES_FILE}")" != "${DIGEST}" ]; then
  echo "::error::Failed to pin ${VALUES_FILE}: tag/digest not updated as expected" >&2
  exit 1
fi

echo "${SLUG}: pinned ${CURRENT_TAG} → ${VERSION} @ ${DIGEST}"
emit_row
git add "${VALUES_FILE}"
