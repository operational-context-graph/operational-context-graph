#!/usr/bin/env bash
# Install the OCM v2 CLI and verify its SHA256 checksum.
#
# Usage: install-ocm.sh <version> <sha256>
# Example: install-ocm.sh 0.22.1 15532daec120686519dc3d122e078820114f2bd090b1ed3091e9bea6704339ca
#
# The caller pins both the version and the expected SHA256 of the
# ocm-linux-amd64 binary, so the pin lives next to the version at each call
# site and no per-version map goes stale here.
#
# Installs the ocm binary to /usr/local/bin.
# Requires curl and sha256sum.

set -euo pipefail

VERSION="${1:?version required}"
SHA256="${2:?sha256 required}"

URL="https://github.com/open-component-model/open-component-model/releases/download/v${VERSION}/ocm-linux-amd64"
TMP="$(mktemp)"
trap 'rm -f "${TMP}"' EXIT

echo "Downloading OCM CLI v${VERSION}..."
curl -fsSL -o "${TMP}" "${URL}"

echo "Verifying SHA256..."
echo "${SHA256}  ${TMP}" | sha256sum --check --status || {
  echo "ERROR: OCM CLI checksum mismatch"
  sha256sum "${TMP}"
  exit 1
}

echo "Installing OCM CLI to /usr/local/bin..."
install -m 0755 "${TMP}" /usr/local/bin/ocm

ocm version
