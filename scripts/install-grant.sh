#!/usr/bin/env bash
# Install grant (anchore/grant) and verify its SHA256 checksum.
#
# Usage: install-grant.sh <version> <sha256>
# Example: install-grant.sh v0.8.0 d0e545dd4ce42566c1a0fc97c355777a4ad0375f67508359ade40d1d80a11074
#
# The caller pins both the version and the expected SHA256 of
# grant_<version>_linux_amd64.tar.gz, so the pin lives next to the
# version at each call site and no per-version map goes stale here.
#
# Installs the grant binary to ~/.local/bin and prints its path on the last line.
# Requires curl, sha256sum, and tar.

set -euo pipefail

VERSION="${1:?version required}"
SHA256="${2:?sha256 required}"

ARCHIVE="grant_${VERSION#v}_linux_amd64.tar.gz"
URL="https://github.com/anchore/grant/releases/download/${VERSION}/${ARCHIVE}"
TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT

echo "Downloading grant ${VERSION}..."
curl -fsSL -o "${TMP}/${ARCHIVE}" "${URL}"

echo "Verifying SHA256..."
echo "${SHA256}  ${TMP}/${ARCHIVE}" | sha256sum -c -

echo "Installing grant to ~/.local/bin..."
mkdir -p "${HOME}/.local/bin"
tar -xzf "${TMP}/${ARCHIVE}" -C "${HOME}/.local/bin" grant

echo "Installed $("${HOME}/.local/bin/grant" --version 2>/dev/null || echo "grant ${VERSION}")"
echo "${HOME}/.local/bin/grant"
