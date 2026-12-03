#!/usr/bin/env bash
# Install yq and verify its SHA256 checksum.
#
# Usage: install-yq.sh <version> <sha256>
# Example: install-yq.sh v4.44.6 0c2b24e645b57d8e7c0566d18643a6d4f5580feeea3878127354a46f2a1e4598
#
# The caller pins both the version and the expected SHA256 of yq_linux_amd64,
# so the pin lives next to the version at each call site and no per-version
# map goes stale here.
#
# Installs the yq binary to /usr/local/bin.
# Requires curl and sha256sum.

set -euo pipefail

VERSION="${1:?version required}"
SHA256="${2:?sha256 required}"

URL="https://github.com/mikefarah/yq/releases/download/${VERSION}/yq_linux_amd64"
TMP="$(mktemp)"
trap 'rm -f "${TMP}"' EXIT

echo "Downloading yq ${VERSION}..."
curl -fsSL -o "${TMP}" "${URL}"

echo "Verifying SHA256..."
echo "${SHA256}  ${TMP}" | sha256sum -c -

echo "Installing yq to /usr/local/bin..."
install -m 0755 "${TMP}" /usr/local/bin/yq

yq --version
