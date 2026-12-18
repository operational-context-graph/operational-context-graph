#!/usr/bin/env bash
# Build and optionally sign an OCM bundle from pre-built OCI image tarballs.
#
# Stages: build → package → inspect → [sign → verify].
# Assumes OCI tarballs are already present in bin/images/. Use make ocm-dev
# to build them locally first, or make ocm-build in CI where they are pulled.
#
# Usage:
#   scripts/ocm-bundle.sh <version>
#
# Env:
#   SIGN_KEY   — path to RSA private key PEM; copied to /tmp/ocg-signing-key.pem
#                so the .ocm/config credential lookup resolves it.
#                Required unless SKIP_SIGN=1.
#   SKIP_SIGN  — set to 1 to skip stages 4+5 (sign/verify). Produces an
#                unsigned bundle. Useful when signing happens separately.
#
# Examples:
#   SIGN_KEY=.ocm/ocg.key scripts/ocm-bundle.sh 1.2.3
#   SIGN_KEY=.ocm/ocg.key scripts/ocm-bundle.sh dev.20260101-abc1234   # normalized to 0.0.0-dev.*
#   SKIP_SIGN=1 scripts/ocm-bundle.sh 0.0.0-dev.20260101-abc1234

set -euo pipefail

VERSION="${1:?version argument required}"
# OCM and helm both require strict semver. CI dev builds pass dev.YYYYMMDD-sha;
# normalize to 0.0.0-dev.YYYYMMDD-sha so both tools accept it.
if [[ "$VERSION" == dev.* ]]; then
  VERSION="0.0.0-${VERSION}"
fi
SIGN_KEY="${SIGN_KEY:-/tmp/ocg-signing-key.pem}"
SKIP_SIGN="${SKIP_SIGN:-0}"
OCM_COMPONENT="github.com/operational-context-graph/operational-context-graph"
OCM_CTF="ctf::./bin/ctf//"

# ---------------------------------------------------------------------------
# Prerequisites
# ---------------------------------------------------------------------------

for tool in ocm helm yq jq python3; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool: not found" >&2; exit 1; }
done

# shellcheck source=scripts/ocm-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/ocm-lib.sh"

require_version VERSION "$VERSION"

if [ "$SKIP_SIGN" != "1" ]; then
  if [ ! -s "$SIGN_KEY" ]; then
    echo "error: SIGN_KEY='$SIGN_KEY' does not exist or is empty" >&2
    exit 1
  fi
  if [ ! -s .ocm/ocg.pub.pem ]; then
    echo "error: .ocm/ocg.pub.pem: missing or empty" >&2
    exit 1
  fi
fi

for svc in $OCM_SERVICES; do
  tar="bin/images/${svc}.oci.tar"
  if [ ! -s "$tar" ]; then
    echo "error: $tar: missing or empty — run 'make ocm-dev-images' or pull images first" >&2
    exit 1
  fi
  listing=$(tar -tf "$tar" 2>/dev/null || true)
  for entry in oci-layout index.json; do
    grep -qxE "(\./)?${entry}" <<<"$listing" \
      || { echo "error: $svc: $tar has no ${entry} at its root; it is not an OCI image layout" >&2; exit 1; }
  done
  count=$(tar -xOf "$tar" index.json 2>/dev/null \
    | python3 -c 'import sys,json; d=json.load(sys.stdin); print(len(d["manifests"]))' 2>/dev/null \
    || echo "ERR")
  if [ "$count" = "ERR" ]; then
    echo "error: $svc: index.json unreadable in $tar" >&2; exit 1
  fi
  if [ "$count" != "1" ]; then
    echo "error: $svc: expected 1 manifest in $tar, found $count" >&2; exit 1
  fi
done

echo "preflight: OK (VERSION=${VERSION} SKIP_SIGN=${SKIP_SIGN})"

# ---------------------------------------------------------------------------
# Stage 1: build — Helm chart + bundle-manifest.yaml + image-values.yaml
# ---------------------------------------------------------------------------

helm dependency update helm/
helm package helm/ -d bin/ --version "$VERSION" --app-version "$VERSION"

{
  echo "version: \"${VERSION}\""
  echo "sourceCommit: \"$(git rev-parse HEAD)\""
  echo "imageDigests:"
  for svc in $OCM_SERVICES; do
    digest=$(tar -xOf "bin/images/${svc}.oci.tar" index.json 2>/dev/null \
      | python3 -c 'import sys,json; m=json.load(sys.stdin)["manifests"][0]; print(m["digest"])' 2>/dev/null)
    echo "  ${svc}: \"${digest}\""
  done
} > bin/bundle-manifest.yaml

yq . bin/bundle-manifest.yaml >/dev/null
echo "build: bundle-manifest.yaml OK"

# One Helm values block per service, in the shape the umbrella chart reads:
# <service>.image.repository and <service>.image.digest. After a transfer, all
# images of the bundle live in one repository and only the digest tells them
# apart, so every service gets the same repository placeholder.
{
  for svc in $OCM_SERVICES; do
    digest=$(tar -xOf "bin/images/${svc}.oci.tar" index.json 2>/dev/null \
      | python3 -c 'import sys,json; m=json.load(sys.stdin)["manifests"][0]; print(m["digest"])' 2>/dev/null)
    # shellcheck disable=SC2016
    printf '%s:\n  image:\n    repository: ${IMAGE_REPOSITORY}\n    digest: "%s"\n' "$svc" "$digest"
  done
} > bin/image-values.yaml

# Literal placeholder must survive — grep for the unexpanded string
# shellcheck disable=SC2016
grep -F '${IMAGE_REPOSITORY}' bin/image-values.yaml >/dev/null \
  || { echo "error: IMAGE_REPOSITORY placeholder missing from image-values.yaml" >&2; exit 1; }

echo "build: image-values.yaml OK"

# ---------------------------------------------------------------------------
# Stage 2: package — assemble CTF archive
# ---------------------------------------------------------------------------

rm -rf bin/ctf/
VERSION="$VERSION" ocm add component-version \
  --working-directory . \
  --constructor .ocm/component-constructor.yaml \
  --repository ctf::./bin/ctf/

echo "package: OK"

# ---------------------------------------------------------------------------
# Stage 3: inspect — verify digest round-trip
# ---------------------------------------------------------------------------

echo "inspect: checking resource digests..."
for svc in $OCM_SERVICES; do
  expected=$(yq ".imageDigests.${svc}" bin/bundle-manifest.yaml 2>/dev/null | tr -d '"')
  actual=$(tar -xOf "bin/images/${svc}.oci.tar" index.json 2>/dev/null \
    | python3 -c 'import sys,json; m=json.load(sys.stdin)["manifests"][0]; print(m["digest"])' 2>/dev/null)
  if [ "$expected" != "$actual" ]; then
    echo "error: $svc digest mismatch: expected $expected, actual $actual" >&2
    exit 1
  fi
done

# Every key that image-values.yaml sets must exist in the service chart, or Helm
# ignores it silently and the install falls back to the mutable tag.
echo "inspect: checking image-values keys against the packaged chart..."
for svc in $OCM_SERVICES; do
  chart_values=$(tar -xOf "bin/operational-context-graph-${VERSION}.tgz" \
    "operational-context-graph/charts/${svc}/values.yaml")
  for key in repository digest; do
    if [ "$(printf '%s\n' "$chart_values" | yq ".image | has(\"${key}\")")" != "true" ]; then
      echo "error: $svc: chart has no image.${key} value; image-values.yaml cannot set it" >&2
      exit 1
    fi
  done
  if [ "$(yq ".\"${svc}\".image.digest" bin/image-values.yaml)" != "$(yq ".imageDigests.\"${svc}\"" bin/bundle-manifest.yaml)" ]; then
    echo "error: $svc: digest in image-values.yaml differs from bundle-manifest.yaml" >&2
    exit 1
  fi
done

# `ocm verify` passes when images are missing or stored as opaque tar blobs, so
# check the content of the CTF explicitly.
scripts/ocm-check-bundle.sh "${OCM_CTF}${OCM_COMPONENT}:${VERSION}"
echo "inspect: OK"

if [ "$SKIP_SIGN" = "1" ]; then
  tar -czf "bin/ocg-${VERSION}.ctf.tgz" -C bin ctf/
  echo "package: unsigned bundle — bin/ocg-${VERSION}.ctf.tgz"
  exit 0
fi

# ---------------------------------------------------------------------------
# Stage 4: sign — .ocm/config resolves key from /tmp/ocg-signing-key.pem
# ---------------------------------------------------------------------------

[ "$(realpath "$SIGN_KEY")" != "/tmp/ocg-signing-key.pem" ] && cp "$SIGN_KEY" /tmp/ocg-signing-key.pem || true
ocm sign component-version \
  --signature ocg-sig \
  "${OCM_CTF}${OCM_COMPONENT}:${VERSION}"
echo "sign: OK"

# ---------------------------------------------------------------------------
# Stage 5: verify
# ---------------------------------------------------------------------------

ocm verify component-version \
  --signature ocg-sig \
  "${OCM_CTF}${OCM_COMPONENT}:${VERSION}"

tar -czf "bin/ocg-${VERSION}.ctf.tgz" -C bin ctf/
echo "verify: OK — bin/ocg-${VERSION}.ctf.tgz"
