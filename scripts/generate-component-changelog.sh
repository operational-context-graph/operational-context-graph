#!/usr/bin/env bash
# Generate a changelog for a single component and prepend it to the component's CHANGELOG.md.
# Prints the new section to stdout for use as PR body content.
#
# Usage: generate-component-changelog.sh <component-path> <tag>
# Example: generate-component-changelog.sh services/data-ingestion services/data-ingestion/v1.2.0
#
# Requires git-cliff to be installed and a cliff.toml at the repository root.
# Set GITHUB_TOKEN in the environment for PR/commit metadata enrichment.

set -euo pipefail

COMPONENT_PATH="${1:?component path required}"
TAG="${2:?tag required}"
CHANGELOG="${COMPONENT_PATH}/CHANGELOG.md"

if [ ! -d "$COMPONENT_PATH" ]; then
  echo "error: component path '${COMPONENT_PATH}' does not exist" >&2
  exit 1
fi

# Bound the changelog to this component's own history, not the latest tag across
# all components. git-cliff's --unreleased uses the newest tag matching cliff.toml's
# tag_pattern (".*/v[0-9].*"), which spans every component, so --include-path only
# filters commits inside that global window. Compute an explicit range instead.
# Subsequent release: the component's own previous tag..HEAD. First release (no prior
# component tag): the repository root commit..HEAD, which covers all component history
# because the root commit is repository scaffolding only and holds no component source.
# An explicit range is also required because git-cliff rejects --prepend without a range
# or --unreleased/--latest.
PREV_TAG="$(git tag --list "${COMPONENT_PATH}/v*" --sort=-version:refname | head -n1)"
if [ -n "$PREV_TAG" ]; then
  RANGE="${PREV_TAG}..HEAD"
else
  ROOT_COMMIT="$(git rev-list --max-parents=0 HEAD | tail -n1)"
  RANGE="${ROOT_COMMIT}..HEAD"
fi

# Prepend the new section to the component changelog.
git cliff \
  --include-path "${COMPONENT_PATH}/**" \
  --tag "$TAG" \
  "$RANGE" \
  --prepend "$CHANGELOG"

# Strip the component path prefix from version headers in the changelog (e.g. services/data-ingestion/v1.0.0 -> v1.0.0).
sed -i 's|## .*/\(v[0-9][^ )]*\)|## \1|g' "$CHANGELOG"

# Print the new (unreleased) section to stdout for use as the PR body.
# Strip the component path prefix from version headers so the PR body shows v1.0.0, not services/data-ingestion/v1.0.0.
git cliff \
  --include-path "${COMPONENT_PATH}/**" \
  --tag "$TAG" \
  "$RANGE" \
  --strip all \
  | sed 's|## .*/\(v[0-9][^ )]*\)|## \1|g'
