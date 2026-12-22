#!/usr/bin/env bash
# Shared helpers for the OCM scripts. Source this file; do not run it.
#
#   . "$(dirname "${BASH_SOURCE[0]}")/ocm-lib.sh"
#
# Provides:
#   ocm              wrapper that always passes --config "$OCM_CONFIG"
#   OCM_SERVICES     the services of the bundle, space separated
#   require_version  fail unless a value is a strict semver without build metadata
#   pin_ref          print <ref>@<normalisation>+sha256:<digest> for a signed version
#   safe_untar       extract a .tgz after refusing links and unsafe paths

# The services in the bundle: every ociImage resource of the component
# constructor. Adding a service means adding its resource there and nowhere else
# (see scripts/ocm-services.sh).
if [ -z "${OCM_SERVICES:-}" ]; then
  OCM_SERVICES=$("$(dirname "${BASH_SOURCE[0]}")/ocm-services.sh" | tr '\n' ' ') || exit 1
  OCM_SERVICES="${OCM_SERVICES% }"
fi

OCM_CONFIG="${OCM_CONFIG:-.ocm/config}"
[ -s "$OCM_CONFIG" ] || { echo "error: OCM_CONFIG='$OCM_CONFIG' does not exist or is empty" >&2; exit 1; }

# Always pass the OCM configuration explicitly. Implicit discovery of
# .ocm/config depends on the working directory and the CLI version.
ocm() { command ocm --config "$OCM_CONFIG" "$@"; }

# Strict semver, optionally with a pre-release. Build metadata (+) is not valid
# in an OCI tag. The anchors matter: the values reach YAML heredocs and tags.
require_version() { # <label> <value>
  if ! [[ "$2" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
    echo "error: $1 '$2' must be X.Y.Z semver, optionally with a pre-release" >&2
    exit 1
  fi
}

# Print a reference pinned to the normalized digest of the signature <name>.
# With a pin, `ocm get`, `ocm verify`, and `ocm download resource` fail unless
# the descriptor matches the digest, and they check every resource against the
# digest recorded in that descriptor. Without it, access.localReference, which
# the signature does not cover, can redirect a download to other content.
# The digest comes from the descriptor itself, so verify the pinned reference
# before you trust it.
pin_ref() { # <ref> <signature name>
  local ref="$1" sig="$2" algo value
  local desc
  desc=$(ocm get component-version "$ref" -o json) || return 1
  algo=$(jq -er --arg s "$sig" '.[0].signatures[] | select(.name == $s) | .digest.normalisationAlgorithm' <<<"$desc") || return 1
  value=$(jq -er --arg s "$sig" '.[0].signatures[] | select(.name == $s) | .digest.value' <<<"$desc") || return 1
  [[ "$algo" =~ ^[A-Za-z0-9/]+$ && "$value" =~ ^[0-9a-f]{64}$ ]] || { echo "error: unexpected signature digest in ${ref}" >&2; return 1; }
  printf '%s@%s+sha256:%s\n' "$ref" "${algo//\//.}" "$value"
}

# Extract an archive that came from a registry. Refuse links, devices, FIFOs,
# absolute paths, and parent-directory paths, because a later step
# packages the extracted files while a signing key sits on the runner.
safe_untar() { # <archive> <destination>
  local archive="$1" dest="$2" listing paths
  listing=$(tar -tvzf "$archive") || { echo "error: cannot list ${archive}" >&2; return 1; }
  paths=$(tar -tzf "$archive") || { echo "error: cannot list ${archive}" >&2; return 1; }
  # Only regular files and directories. Links, devices, and FIFOs are refused.
  if grep -qvE '^[-d]' <<<"$listing"; then
    echo "error: ${archive} contains an entry that is not a regular file or directory; refusing to extract" >&2
    return 1
  fi
  if grep -qE '(^/|(^|/)\.\.(/|$))' <<<"$paths"; then
    echo "error: ${archive} contains an absolute or parent path; refusing to extract" >&2
    return 1
  fi
  tar -xzf "$archive" -C "$dest" --no-same-owner
}
