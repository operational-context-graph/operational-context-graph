#!/usr/bin/env bash
# Test the OCM bundle scripts end to end, with no real images, no GHCR and no
# secrets.
#
# What it does:
#   1. Writes synthetic OCI image layouts and a throwaway signing key.
#   2. Starts an in-memory OCI registry on 127.0.0.1 (scripts/ocm-test/registry.py).
#   3. Runs the real scripts: build and sign a dev bundle, publish it, re-version
#      it to a release, publish the release.
#   4. Checks the result, including that Helm renders every service image by digest.
#   5. Breaks the inputs on purpose and checks that each gate fails.
#
# Everything runs in a temporary copy of the files the scripts need. The test
# changes nothing in the working tree.
#
# Usage:
#   scripts/ocm-test.sh        (or: make ocm-test)
#
# Requires: ocm (the version that ci.yml pins), helm, yq, jq,
#           python3, openssl, curl, tar, git, shasum.
# Optional: shellcheck, actionlint. The test skips a missing optional tool.
#
# Env:
#   OCM_TEST_ALLOW_ANY_VERSION=1   run with an ocm version other than the pin
#
# The signing configuration in .ocm/config reads the private key from
# /tmp/ocg-signing-key.pem. The test writes its throwaway key there and removes
# it on exit. It refuses to run when that file already exists.

set -uo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
COMPONENT="github.com/operational-context-graph/operational-context-graph"
KEY=/tmp/ocg-signing-key.pem
DEV_INPUT="dev.20260101-abc1234"
DEV_VERSION="0.0.0-${DEV_INPUT}"
RELEASE_VERSION="1.2.3"

# Variables from the caller change what the scripts under test do. OCM_CONFIG
# and SIGN_KEY would also pull in the caller's real configuration and key.
unset OCM_CONFIG SIGN_KEY SKIP_SIGN SOURCE_CTF OCM_SERVICES
# Keep the fixture repository independent of the caller's Git hooks and templates.
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null

for tool in ocm helm yq jq python3 openssl curl tar git shasum; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool: not found" >&2; exit 2; }
done

# The services are the ociImage resources of the constructor, as for the scripts.
SERVICES=$(cd "$ROOT" && scripts/ocm-services.sh | tr '\n' ' ') || exit 2
SERVICES="${SERVICES% }"

# The OCM CLI pin lives in the workflows: the ref of the setup action and its
# "version" input. ci.yml is the reference.
pins() { # <file> -> "<action ref> <version>" of the first ocm-setup-action step
  yq '[.jobs[].steps[] | select((.uses // "") | test("^open-component-model/ocm-setup-action@"))][0] | .uses + " " + .with.version' "$1"
}
ci_pins=$(pins "$ROOT/.github/workflows/ci.yml")
pinned=${ci_pins##* }
{ [ -n "$pinned" ] && [ "$pinned" != null ]; } || { echo "error: no ocm-setup-action step found in .github/workflows/ci.yml" >&2; exit 2; }
actual=$(ocm version 2>/dev/null | awk '/Version:/ {print $2; exit}')
if [ "$actual" != "$pinned" ] && [ "${OCM_TEST_ALLOW_ANY_VERSION:-0}" != "1" ]; then
  echo "error: ocm ${actual:-unknown} found, but ci.yml pins ${pinned}." >&2
  echo "       Install ${pinned}, or set OCM_TEST_ALLOW_ANY_VERSION=1 to run anyway." >&2
  exit 2
fi
if [ -e "$KEY" ] || [ -L "$KEY" ]; then
  echo "error: ${KEY} exists. The test needs that path for its throwaway key." >&2
  echo "       Move or remove the file, then run the test again." >&2
  exit 2
fi

T=$(mktemp -d) || exit 2
# OCM keeps a cache of resolved tags in the temp directory. A private temp directory
# keeps that cache away from the caller's and lets the test clear it.
mkdir "$T/tmp" && export TMPDIR="$T/tmp" || exit 2
REG_PID=""
KEY_MINE=0
cleanup() {
  [ -z "$REG_PID" ] || kill "$REG_PID" 2>/dev/null
  # Remove the key only when this run created it.
  [ "$KEY_MINE" -ne 1 ] || rm -f "$KEY"
  rm -rf "$T"
}
trap cleanup EXIT

# Credentials come from an empty Docker config, not from the user's own.
echo '{}' > "$T/docker-config.json"

# ---------------------------------------------------------------------------
# Harness
# ---------------------------------------------------------------------------

PASS=0
FAIL=0
OUT=""
RC=0

section() { printf '\n== %s\n' "$1"; }
ok()  { PASS=$((PASS + 1)); printf '  ok    %s\n' "$1"; }
bad() { # <name> [detail]
  FAIL=$((FAIL + 1)); printf '  FAIL  %s\n' "$1"
  # OCM logs every step at INFO and WARN. Show the rest, which holds the error.
  [ -z "${2:-}" ] || printf '%s\n' "$2" | { grep -vE 'level=(INFO|WARN)' || true; } | tail -n 12 | cut -c1-300 | sed 's/^/        | /'
}

# Run a command in a directory. Sets OUT and RC.
run_in() { # <dir> <cmd> [args...]
  local dir="$1"; shift
  OUT=$(cd "$dir" && "$@" 2>&1); RC=$?
}

expect_ok() { # <name> <dir> <cmd> [args...]
  local name="$1" dir="$2"; shift 2
  run_in "$dir" "$@"
  if [ "$RC" -eq 0 ]; then ok "$name"; else bad "$name (exit ${RC})" "$OUT"; fi
}

# The command must fail, and its output must match the extended regex.
expect_fail() { # <name> <pattern> <dir> <cmd> [args...]
  local name="$1" pattern="$2" dir="$3"; shift 3
  run_in "$dir" "$@"
  if [ "$RC" -eq 0 ]; then
    bad "$name (the command succeeded)" "$OUT"
  elif ! grep -Eq "$pattern" <<<"$OUT"; then
    bad "$name (failed, but without '${pattern}')" "$OUT"
  else
    ok "$name"
  fi
}

# ok when the command succeeds. The command reads stdin only if it is a here-string.
holds() { # <name> <detail> <cmd> [args...]
  local name="$1" detail="$2"; shift 2
  if "$@" >/dev/null 2>&1; then ok "$name"; else bad "$name" "$detail"; fi
}

# ok when the command fails.
lacks() { # <name> <detail> <cmd> [args...]
  local name="$1" detail="$2"; shift 2
  if "$@" >/dev/null 2>&1; then bad "$name" "$detail"; else ok "$name"; fi
}

# ---------------------------------------------------------------------------
# Fixtures
# ---------------------------------------------------------------------------

section "Setup"

# noclobber makes the redirect fail if the path appeared after the check above.
( umask 077; set -C; openssl genrsa 4096 > "$KEY" 2>/dev/null ) \
  || { echo "error: cannot create ${KEY}" >&2; exit 2; }
KEY_MINE=1

BASE="$T/base"
mkdir -p "$BASE"
cp -R "$ROOT/helm" "$ROOT/.ocm" "$ROOT/scripts" "$ROOT/Makefile" "$ROOT/.gitignore" "$BASE/" || exit 2
# A developer's real private key may sit in .ocm/. The test never needs it.
rm -f "$BASE/.ocm/ocg.key"
rm -rf "$BASE/helm/charts"/*.tgz "$BASE/helm/Chart.lock"
openssl rsa -in "$KEY" -pubout -out "$BASE/.ocm/ocg.pub.pem" 2>/dev/null || exit 2
sed "s#~/.docker/config.json#${T}/docker-config.json#" "$BASE/.ocm/config" > "$T/ocm-config"
mv "$T/ocm-config" "$BASE/.ocm/config"
grep -q "$T/docker-config.json" "$BASE/.ocm/config" \
  || { echo "error: .ocm/config has no Docker config path to replace" >&2; exit 2; }
git -C "$BASE" init -q
git -C "$BASE" -c user.name=ocm-test -c user.email=ocm-test@example.invalid \
  -c commit.gpgsign=false commit -q --allow-empty -m "test fixture"

# shellcheck disable=SC2086
python3 -I "$BASE/scripts/ocm-test/mkimages.py" "$BASE/bin/images" $SERVICES > "$T/digests.json" || exit 2

python3 -I "$BASE/scripts/ocm-test/registry.py" "$T/port" &
REG_PID=$!
for _ in $(seq 1 50); do [ -s "$T/port" ] && break; sleep 0.1; done
[ -s "$T/port" ] || { echo "error: the test registry did not start" >&2; exit 2; }
REG="localhost:$(cat "$T/port")"

# OCM 0.26.0 rejects http:// in repository specs. A plain-HTTP host entry in
# the configuration is the supported way to reach a local registry.
cat >> "$BASE/.ocm/config" <<YAML
  - type: http.config.ocm.software/v1alpha1
    hosts:
      "${REG}":
        plainHTTP: true
YAML

# The publish script refuses non-GHCR targets unless a test sets this.
export OCM_PUBLISH_ALLOW_ANY_TARGET=1

# A fresh working copy of the fixtures.
fresh() { # <name> -> prints the directory
  cp -R "$BASE" "$T/w-$1" || exit 2
  printf '%s\n' "$T/w-$1"
}

echo "  ocm ${actual}, registry ${REG}"

# ---------------------------------------------------------------------------
# Static checks
# ---------------------------------------------------------------------------

section "Static checks"

# One OCM CLI version everywhere. The release and test workflows must use the same
# action ref and version as ci.yml, because each installs the CLI on its own.
for wf in release-system ocm-test; do
  other=$(pins "$ROOT/.github/workflows/${wf}.yml")
  holds "${wf}.yml installs the same OCM action ref and version as ci.yml" "${other} / ${ci_pins}" test "$other" = "$ci_pins"
done

# One Helm version in every job. Helm output goes into the signed bundle, so the
# dev build and the release re-versioning must not drift apart.
helm_pins=$(cd "$ROOT/.github/workflows" && yq '.jobs[].steps[] | select((.uses // "") | test("^azure/setup-helm@")) | .with.version // "unset"' \
  ci.yml release-system.yml ocm-test.yml | grep -vx -e '---' | sort | uniq -c | tr -s ' ')
holds "every setup-helm step pins the same Helm version" "$helm_pins" \
  test "$(grep -c . <<<"$helm_pins")" -eq 1 -a -n "$helm_pins" -a "${helm_pins#* }" != unset

# The job that holds the signing key cannot write packages. The job that writes
# packages has no key and publishes the CTF that the build job uploaded.
for wf in ci release-system; do
  f="$ROOT/.github/workflows/${wf}.yml"
  keyed_writers=$(yq '.jobs | to_entries[] | select((.value | tostring) | test("OCM_SIGNING_KEY"))
    | select(.value.permissions.packages == "write") | .key' "$f")
  holds "${wf}.yml: no job has both the signing key and packages: write" "$keyed_writers" test -z "$keyed_writers"
  publishers=$(yq '.jobs | to_entries[] | select((.value | tostring) | test("ocm-publish[.]sh")) | .key' "$f")
  holds "${wf}.yml: a job publishes the CTF" "$publishers" test -n "$publishers"
  for job in $publishers; do
    holds "${wf}.yml: ${job} has no signing key" "$job" \
      test "$(yq ".jobs.\"${job}\" | tostring | test(\"OCM_SIGNING_KEY\")" "$f")" = false
    holds "${wf}.yml: ${job} downloads the uploaded CTF" "$job" \
      test "$(yq ".jobs.\"${job}\".steps[] | select((.uses // \"\") | test(\"^actions/download-artifact@\")) | .with.name" "$f" | grep -c 'ocg-ctf-dir-')" -eq 1
  done
  uploaders=$(yq '.jobs | to_entries[] | select((.value | tostring) | test("ocg-ctf-dir-")) | select((.value | tostring) | test("upload-artifact")) | .key' "$f")
  holds "${wf}.yml: a job uploads the signed CTF" "$uploaders" test -n "$uploaders"
done

if command -v shellcheck >/dev/null 2>&1; then
  run_in "$ROOT" shellcheck scripts/ocm-*.sh
  holds "shellcheck scripts/ocm-*.sh" "$OUT" test "$RC" -eq 0
else
  echo "  skip  shellcheck: not installed"
fi
if command -v actionlint >/dev/null 2>&1 && [ -f "$ROOT/.github/workflows/ocm-test.yml" ]; then
  run_in "$ROOT" actionlint .github/workflows/ocm-test.yml
  holds "actionlint ocm-test.yml" "$OUT" test "$RC" -eq 0
else
  echo "  skip  actionlint: not installed"
fi

# ---------------------------------------------------------------------------
# Service list
# ---------------------------------------------------------------------------

section "Service list"

# Adding a service to the bundle is one resource in the constructor. These checks
# keep the rest of the repository in step with that list.
for svc in $SERVICES; do
  holds "${svc} has a Helm subchart" "helm/charts/${svc} is missing" test -d "$ROOT/helm/charts/${svc}"
  holds "${svc} has a bake target" "docker-bake.hcl has no target \"${svc}\"" grep -qE "^target \"${svc}\"" "$ROOT/docker-bake.hcl"
done

SL=$(fresh service-list)
expect_ok "ocm-services.sh lists the services of the constructor" "$SL" scripts/ocm-services.sh
holds "the list matches the ociImage resources" "$OUT" test "$(tr '\n' ' ' <<<"$OUT" | sed 's/ $//')" = "$SERVICES"
yq -i '.components[0].resources[0].name = "Bad_Name"' "$SL/.ocm/component-constructor.yaml"
expect_fail "ocm-services.sh rejects a name that is not a plain lowercase word" "must match" "$SL" scripts/ocm-services.sh
SD=$(fresh service-duplicate)
yq -i '.components[0].resources[1].name = .components[0].resources[0].name' "$SD/.ocm/component-constructor.yaml"
expect_fail "ocm-services.sh rejects a duplicate service" "appears twice" "$SD" scripts/ocm-services.sh

# A new service needs nothing but its constructor resource. The bundle script
# then expects its image tarball and no other edit.
SN=$(fresh service-new)
# shellcheck disable=SC2016 # yq gets the literal ${VERSION}, which OCM expands
yq -i '.components[0].resources += [{"name": "extra-service", "type": "ociImage", "version": "${VERSION}",
  "input": {"type": "File/v1", "mediaType": "application/vnd.ocm.software.oci.layout.v1+tar", "path": "./bin/images/extra-service.oci.tar"}}]' \
  "$SN/.ocm/component-constructor.yaml"
expect_fail "a service that only the constructor names is picked up by the build" "extra-service.oci.tar: missing or empty" "$SN" \
  scripts/ocm-bundle.sh "$DEV_INPUT"

# The release PR writes one label per service. The variable name comes from the service name.
LB=$(fresh labels)
git -C "$LB" add -A
git -C "$LB" -c user.name=ocm-test -c user.email=ocm-test@example.invalid -c commit.gpgsign=false commit -q -m "fixture files"
label_env=()
for svc in $SERVICES; do
  label_env+=("V_$(printf '%s' "$svc" | tr 'a-z-' 'A-Z_')=9.${#label_env[@]}.0")
done
expect_ok "the labels script writes one label per service" "$LB" env "${label_env[@]}" scripts/update-ocm-component-labels.sh
label_count=$(yq '.components[0].labels | length' "$LB/.ocm/component-constructor.yaml")
holds "the constructor has one label per service" "${label_count} labels" test "$label_count" -eq "$(wc -w <<<"$SERVICES")"
expect_fail "the labels script names the version that is missing" "V_[A-Z_]+ is required for service" "$LB" \
  env -u "${label_env[0]%%=*}" "${label_env[@]:1}" scripts/update-ocm-component-labels.sh

# ---------------------------------------------------------------------------
# Happy path
# ---------------------------------------------------------------------------

section "Dev build, publish, re-version, publish"

W=$(fresh main)
CFG="$W/.ocm/config"
descriptor() { ocm --config "$CFG" get component-version "$1" -o json | jq '.[0]'; }

# Resources, access types and versions of a bundle.
assert_bundle() { # <label> <ref> <version>
  local label="$1" ref="$2" version="$3" desc names expected bad_images bad_versions
  desc=$(descriptor "$ref") || { bad "${label}: cannot read ${ref}"; return; }
  names=$(jq -r '[.component.resources[].name] | sort | join(" ")' <<<"$desc")
  # shellcheck disable=SC2086
  expected=$(printf '%s\n' chart bundle-manifest image-values $SERVICES | LC_ALL=C sort | tr '\n' ' ' | sed 's/ $//')
  holds "${label}: has exactly the seven resources" "$names" test "$names" = "$expected"
  bad_images=$(jq -r '.component.resources[] | select(.type == "ociImage")
    | select(.access.type != "LocalBlob/v1"
             or (.access.mediaType | IN("application/vnd.oci.image.manifest.v1+json", "application/vnd.oci.image.index.v1+json") | not)
             or .digest.normalisationAlgorithm != "ociArtifactDigest/v1") | .name' <<<"$desc")
  holds "${label}: every image is an OCI artifact" "$bad_images" test -z "$bad_images"
  # The fixture images differ on purpose: inventory-connector is a multi-arch index.
  media=$(jq -r '.component.resources[] | select(.type == "ociImage") | "\(.name)=\(.access.mediaType)"' <<<"$desc" | LC_ALL=C sort | tr '\n' ' ')
  holds "${label}: the multi-arch image keeps its index type" "$media" \
    grep -q 'inventory-connector=application/vnd.oci.image.index.v1+json' <<<"$media"
  bad_versions=$(jq -r --arg v "$version" '.component.version, (.component.resources[] | .version) | select(. != $v)' <<<"$desc")
  holds "${label}: every version is ${version}" "$bad_versions" test -z "$bad_versions"
}

expect_ok "build and sign the dev bundle" "$W" scripts/ocm-bundle.sh "$DEV_INPUT"
assert_bundle "dev bundle" "ctf::$W/bin/ctf//${COMPONENT}:${DEV_VERSION}" "$DEV_VERSION"

expect_ok "publish the dev bundle" "$W" scripts/ocm-publish.sh "$DEV_INPUT" "oci::${REG}/ocm"
holds "publish ran every stage" "$OUT" grep -q 'verify-content: OK' <<<"$OUT"

# The publish job has no signing key. Publishing the same CTF from a copy whose
# configuration points at a missing private key must still work.
cp -R "$W" "$T/w-keyless" || exit 2
sed "s#private_key_pem_file: .*#private_key_pem_file: ${T}/no-such-key.pem#" "$T/w-keyless/.ocm/config" > "$T/keyless-config" \
  && mv "$T/keyless-config" "$T/w-keyless/.ocm/config"
holds "the keyless copy has no private key" "$T/no-such-key.pem" test ! -e "$T/no-such-key.pem"
expect_ok "publish the dev bundle without a signing key" "$T/w-keyless" \
  scripts/ocm-publish.sh "$DEV_INPUT" "oci::${REG}/ocm-keyless"

expect_ok "re-version the dev bundle to ${RELEASE_VERSION}" "$W" \
  scripts/ocm-reversion.sh "$DEV_VERSION" "$RELEASE_VERSION" "$REG"
RELEASE_CTF="ctf::$W/bin/ctf//${COMPONENT}:${RELEASE_VERSION}"
assert_bundle "release bundle" "$RELEASE_CTF" "$RELEASE_VERSION"
release_desc=$(descriptor "$RELEASE_CTF")
holds "release descriptor is readable" "$RELEASE_CTF" test -n "$release_desc"
lacks "release descriptor never mentions a dev version" "$release_desc" grep -q '0\.0\.0-dev' <<<"$release_desc"

expect_ok "publish the release bundle" "$W" scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"

# Helm must render every service image by digest from the published image-values.
RELEASE_REF="oci::${REG}/ocm//${COMPONENT}:${RELEASE_VERSION}"
ocm --config "$CFG" download resource "$RELEASE_REF" --identity name=image-values \
  --output "$T/image-values.yaml" >/dev/null 2>&1
REPO="${REG}/ocm/component-descriptors/${COMPONENT}"
sed "s#\${IMAGE_REPOSITORY}#${REPO}#" "$T/image-values.yaml" > "$T/values.yaml"
# The chart requires the NetBox URL. Any value renders.
run_in "$W" helm template ocg helm/ -f "$T/values.yaml" --set inventory-connector.netbox.baseURL=http://netbox.invalid
holds "helm template renders with the bundle image-values" "$OUT" test "$RC" -eq 0
rendered=$(grep -E '^[[:space:]]*image:' <<<"$OUT" | grep -F "$REPO" || true)
untagged=$(grep -vE "@sha256:[0-9a-f]{64}" <<<"$rendered" || true)
holds "every image from the bundle repository is pinned by digest" "${untagged:-no image from ${REPO} was rendered}" \
  test -n "$rendered" -a -z "$untagged"
for svc in $SERVICES; do
  manifest=$(jq -r --arg s "$svc" '.[$s].manifest' "$T/digests.json")
  holds "helm renders ${svc} at its manifest digest" "$manifest" grep -qF "@${manifest}" <<<"$rendered"
done

# Helm only renders strings. Take each rendered image reference and ask the
# registry whether it resolves: the manifest must exist in the repository that
# image-values names, not in a path the test assumes.
for svc in $SERVICES; do
  manifest=$(jq -r --arg s "$svc" '.[$s].manifest' "$T/digests.json")
  ref=$(grep -oE "[^[:space:]\"']+@${manifest}" <<<"$rendered" | head -1)
  repo_path=${ref%@*}
  repo_path=${repo_path#"${REG}/"}
  status=$(curl -s -o /dev/null -w '%{http_code}' "http://${REG}/v2/${repo_path}/manifests/${manifest}")
  holds "the registry serves the ${svc} reference that helm renders" "HTTP ${status} for '${ref}'" test "$status" = 200
done

expect_ok "publish the same bundle again (resume path)" "$W" scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"
holds "the second publish skips the transfer" "$OUT" grep -q 'skipping the transfer' <<<"$OUT"

# ---------------------------------------------------------------------------
# Gates that must fail
# ---------------------------------------------------------------------------

section "Version rules"

V=$(fresh versions)
for v in 1.2 v1.2.3 "1.2.3+build" 1.2.3-; do
  expect_fail "ocm-bundle.sh rejects '${v}'" "semver" "$V" scripts/ocm-bundle.sh "$v"
done
expect_fail "ocm-publish.sh rejects '1.2'" "semver" "$V" scripts/ocm-publish.sh 1.2 "oci::${REG}/ocm"
expect_fail "ocm-reversion.sh rejects a bad release version" "semver" "$V" \
  scripts/ocm-reversion.sh "$DEV_VERSION" 1.2 "$REG"

section "Publish target and source"

expect_fail "publish refuses a target that is not GHCR" "must start with oci::ghcr.io/" "$V" \
  env OCM_PUBLISH_ALLOW_ANY_TARGET=0 scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"
for lookalike in "oci::ghcr.io.example.invalid/ocm" "oci::http://ghcr.io/ocm" "oci::ghcr.iox/ocm" "ghcr.io/ocm"; do
  expect_fail "publish refuses the lookalike target ${lookalike}" "must start with oci::ghcr.io/" "$V" \
    env OCM_PUBLISH_ALLOW_ANY_TARGET=0 scripts/ocm-publish.sh "$RELEASE_VERSION" "$lookalike"
done
expect_fail "publish refuses a target that starts with a dash" "must not start with" "$V" \
  scripts/ocm-publish.sh "$RELEASE_VERSION" "--help"

U=$(fresh unsigned)
expect_ok "build an unsigned bundle" "$U" env SKIP_SIGN=1 scripts/ocm-bundle.sh 0.0.0-dev.20260102-abc1234
unsigned_sigs=$(ocm --config "$U/.ocm/config" get component-version \
  "ctf::$U/bin/ctf//${COMPONENT}:0.0.0-dev.20260102-abc1234" -o json | jq -c '.[0].signatures // []')
holds "the unsigned bundle is readable and has no signature" "$unsigned_sigs" test "$unsigned_sigs" = "[]"
expect_fail "publish refuses an unsigned bundle" "no ocg-sig signature" "$U" \
  scripts/ocm-publish.sh 0.0.0-dev.20260102-abc1234 "oci::${REG}/ocm"

section "Build gates"

# An image added without the OCI layout media type becomes an opaque tar blob.
# `ocm verify` accepts it, so only the content check catches it.
N=$(fresh no-media-type)
grep -v 'mediaType: application/vnd.ocm.software.oci.layout.v1+tar' "$N/.ocm/component-constructor.yaml" > "$N/c.yaml"
mv "$N/c.yaml" "$N/.ocm/component-constructor.yaml"
expect_fail "images without the OCI layout media type are rejected" "expected an OCI manifest" "$N" \
  scripts/ocm-bundle.sh "$DEV_INPUT"

# A resource that keeps a dev version inside a release.
D=$(fresh dev-version)
# shellcheck disable=SC2016 # the pattern matches the literal ${VERSION}
sed 's/^        version: \${VERSION}$/        version: 0.0.0-dev.20260101-abc1234/' \
  "$D/.ocm/component-constructor.yaml" > "$D/c.yaml"
mv "$D/c.yaml" "$D/.ocm/component-constructor.yaml"
expect_fail "a resource version that differs from the bundle is rejected" "differs from component version" "$D" \
  scripts/ocm-bundle.sh "$RELEASE_VERSION"

# A tar that is not an OCI layout.
L=$(fresh not-a-layout)
echo hello > "$L/hello.txt"
tar -cf "$L/bin/images/data-ingestion.oci.tar" -C "$L" hello.txt
expect_fail "an image tar that is not an OCI layout is rejected" "not an OCI image layout" "$L" \
  scripts/ocm-bundle.sh "$DEV_INPUT"

M=$(fresh missing-image)
rm "$M/bin/images/telemetry-store.oci.tar"
expect_fail "a missing image tar is rejected" "missing or empty" "$M" scripts/ocm-bundle.sh "$DEV_INPUT"

# The chart must read the keys that image-values sets, or Helm falls back to tags.
K=$(fresh chart-keys)
yq -i 'del(.image.digest)' "$K/helm/charts/data-ingestion/values.yaml"
expect_fail "a chart that ignores image.digest is rejected" "has no image.digest" "$K" \
  scripts/ocm-bundle.sh "$DEV_INPUT"

K2=$(fresh chart-repository-key)
yq -i 'del(.image.repository)' "$K2/helm/charts/data-ingestion/values.yaml"
expect_fail "a chart that ignores image.repository is rejected" "has no image.repository" "$K2" \
  scripts/ocm-bundle.sh "$DEV_INPUT"

section "Content checks against the dev bundle"

# `ocm-check-bundle.sh <release> <dev>` must accept a release with the content of
# the dev bundle and reject every other difference. The happy path left the
# inputs of the real re-versioning in bin/reversion-workspace/. Each case copies
# that directory, changes one input, rebuilds the release CTF, and runs the check.
content_check() { # <constructor> -> rebuild bin/ctf-bad, compare with the dev bundle
  rm -rf bin/ctf-bad
  VERSION="$RELEASE_VERSION" ocm --config .ocm/config add component-version --working-directory . \
    --constructor "$1" --repository ctf::./bin/ctf-bad/ >/dev/null || return 1
  scripts/ocm-check-bundle.sh "ctf::./bin/ctf-bad//${COMPONENT}:${RELEASE_VERSION}" \
    "ctf::./bin/dev-ctf//${COMPONENT}:${DEV_VERSION}"
}
WS=bin/reversion-workspace
content_case() { # <name> <pattern> <mutator> ; an empty pattern means the check must pass
  local name="$1" pattern="$2" mutator="$3" dir
  dir="$T/w-content-${name// /-}"
  cp -R "$W" "$dir" || exit 2
  CONSTRUCTOR="${WS}/component-constructor.yaml"
  if ! (cd "$dir" && "$mutator"); then bad "${name}: the mutation failed"; return; fi
  if [ -f "$dir/c2.yaml" ]; then CONSTRUCTOR=c2.yaml; fi
  if [ -z "$pattern" ]; then
    expect_ok "${name}: accepted" "$dir" content_check "$CONSTRUCTOR"
  else
    expect_fail "${name}: rejected" "$pattern" "$dir" content_check "$CONSTRUCTOR"
  fi
}
mut_none() { :; }
mut_image() {
  python3 -I scripts/ocm-test/mkimages.py "$T/other-images" other >/dev/null || return 1
  rm -rf "${WS}/data-ingestion-oci" && mkdir "${WS}/data-ingestion-oci" \
    && tar -xf "$T/other-images/other.oci.tar" -C "${WS}/data-ingestion-oci"
}
mut_commit() { yq -i '.sourceCommit = "0000000"' "${WS}/bundle-manifest.yaml"; }
mut_chart() {
  local chart_dir="$T/chart-mut"
  rm -rf "$chart_dir" && mkdir "$chart_dir" \
    && tar -xzf "${WS}"/chart-release/*.tgz -C "$chart_dir" \
    && echo "extra: true" >> "$chart_dir/operational-context-graph/values.yaml" \
    && rm -f "${WS}"/chart-release/*.tgz \
    && helm package "$chart_dir/operational-context-graph" -d "${WS}/chart-release" \
         --version "$RELEASE_VERSION" --app-version "$RELEASE_VERSION" >/dev/null
}
mut_provider() {
  sed 's/^      name: operational-context-graph$/      name: someone-else/' "${WS}/component-constructor.yaml" > c2.yaml
}
mut_labels() {
  yq '.components[0].labels = [{"name": "example.invalid/label", "value": "x"}]' "${WS}/component-constructor.yaml" > c2.yaml
}
content_case "same content" "" mut_none
content_case "another image" "data-ingestion: digest .* differs from dev bundle digest" mut_image
content_case "another source commit" "bundle-manifest: content differs from the dev bundle" mut_commit
content_case "another chart content" "chart: content differs from the dev bundle" mut_chart
content_case "another provider" "descriptor field '.component.provider' differs" mut_provider
content_case "added labels" "descriptor field '.component.labels // \\[\\]' differs" mut_labels

section "Content checks of a single bundle"

# Rebuild the CTF from doctored inputs, then run the check on the result.
SINGLE=$(fresh content-single)
expect_ok "build the bundle to doctor" "$SINGLE" env SKIP_SIGN=1 scripts/ocm-bundle.sh "$RELEASE_VERSION"
rebuild_and_check() { # <constructor>
  rm -rf bin/ctf-bad
  VERSION="$RELEASE_VERSION" ocm --config .ocm/config add component-version --working-directory . \
    --constructor "$1" --repository ctf::./bin/ctf-bad/ >/dev/null || return 1
  scripts/ocm-check-bundle.sh "ctf::./bin/ctf-bad//${COMPONENT}:${RELEASE_VERSION}"
}
single_case() { # <name> <pattern> <mutator>
  local name="$1" pattern="$2" mutator="$3" dir
  dir="$T/w-single-${name// /-}"
  cp -R "$SINGLE" "$dir" || exit 2
  CONSTRUCTOR=.ocm/component-constructor.yaml
  "$mutator" "$dir" || { bad "${name}: the mutation failed"; return; }
  expect_fail "$name" "$pattern" "$dir" rebuild_and_check "$CONSTRUCTOR"
}
mut_manifest_version() { yq -i '.version = "9.9.9"' "$1/bin/bundle-manifest.yaml"; }
mut_chart_version() {
  helm package "$1/helm" -d "$T/pkg" --version 9.9.9 --app-version "$RELEASE_VERSION" >/dev/null \
    && mv "$T/pkg/operational-context-graph-9.9.9.tgz" "$1/bin/operational-context-graph-${RELEASE_VERSION}.tgz"
}
mut_chart_app_version() {
  helm package "$1/helm" -d "$T/pkg" --version "$RELEASE_VERSION" --app-version 9.9.9 >/dev/null \
    && mv "$T/pkg/operational-context-graph-${RELEASE_VERSION}.tgz" "$1/bin/operational-context-graph-${RELEASE_VERSION}.tgz"
}
mut_extra_resource() {
  # shellcheck disable=SC2016 # yq gets the literal ${VERSION}, which OCM expands
  yq '.components[0].resources += [{"name": "extra", "type": "blob", "version": "${VERSION}",
      "input": {"type": "File/v1", "mediaType": "text/plain", "path": "./bin/bundle-manifest.yaml"}}]' \
    "$1/.ocm/component-constructor.yaml" > "$1/c2.yaml" && CONSTRUCTOR=c2.yaml
}
mut_missing_resource() {
  yq 'del(.components[0].resources[] | select(.name == "image-values"))' \
    "$1/.ocm/component-constructor.yaml" > "$1/c2.yaml" && CONSTRUCTOR=c2.yaml
}
single_case "bundle-manifest version differs" "bundle-manifest: version '9.9.9' differs" mut_manifest_version
single_case "chart version differs" "chart: version '9.9.9' differs" mut_chart_version
single_case "chart appVersion differs" "chart: appVersion '9.9.9' differs" mut_chart_app_version
single_case "an extra resource" "unexpected resource 'extra'" mut_extra_resource
single_case "a missing resource" "resource 'image-values' is missing" mut_missing_resource

section "Release guard"

# make ocm-release-preflight runs before a release build. Give the fixture a
# committed, clean tree, because the guard reads Git.
P=$(fresh preflight)
git -C "$P" add -A
git -C "$P" -c user.name=ocm-test -c user.email=ocm-test@example.invalid -c commit.gpgsign=false commit -q -m "fixture files"
expect_fail "preflight requires a version" "VERSION is required" "$P" make ocm-release-preflight
expect_fail "preflight refuses an untagged commit" "is not tagged v${RELEASE_VERSION}" "$P" \
  make ocm-release-preflight VERSION="$RELEASE_VERSION"
git -C "$P" tag "v${RELEASE_VERSION}"
expect_ok "preflight accepts a tagged commit with a clean tree" "$P" make ocm-release-preflight VERSION="$RELEASE_VERSION"
expect_fail "preflight refuses another version than the tag" "is not tagged v1.2.4" "$P" \
  make ocm-release-preflight VERSION=1.2.4
echo "change" > "$P/untracked.txt"
expect_fail "preflight refuses a dirty tree" "working tree is dirty" "$P" make ocm-release-preflight VERSION="$RELEASE_VERSION"

section "Archive extraction"

A="$T/archives"
mkdir -p "$A/dest"
python3 -I - "$A" <<'PY'
import io, sys, tarfile
out = sys.argv[1]
def make(name, entries):
    with tarfile.open(f"{out}/{name}.tgz", "w:gz") as t:
        for info, data in entries:
            t.addfile(info, io.BytesIO(data) if data is not None else None)
def reg(name, data=b"x"):
    i = tarfile.TarInfo(name); i.size = len(data); return (i, data)
link = tarfile.TarInfo("chart/evil"); link.type = tarfile.SYMTYPE; link.linkname = "/etc/passwd"
def special(kind, **kw):
    i = tarfile.TarInfo("chart/special"); i.type = kind
    for k, v in kw.items(): setattr(i, k, v)
    return (i, None)
make("good", [reg("chart/Chart.yaml")])
make("fifo", [reg("chart/Chart.yaml"), special(tarfile.FIFOTYPE)])
make("hardlink", [reg("chart/Chart.yaml"), special(tarfile.LNKTYPE, linkname="chart/Chart.yaml")])
make("device", [reg("chart/Chart.yaml"), special(tarfile.CHRTYPE, devmajor=1, devminor=3)])
make("symlink", [reg("chart/Chart.yaml"), (link, None)])
make("absolute", [reg("/tmp/ocm-test-absolute")])
make("parent", [reg("../ocm-test-parent")])
PY
extract() { bash -c '. scripts/ocm-lib.sh; safe_untar "$@"' _ "$@"; }
expect_ok "safe_untar extracts a plain archive" "$BASE" extract "$A/good.tgz" "$A/dest"
expect_fail "safe_untar refuses a symlink" "not a regular file" "$BASE" extract "$A/symlink.tgz" "$A/dest"
expect_fail "safe_untar refuses a FIFO" "not a regular file" "$BASE" extract "$A/fifo.tgz" "$A/dest"
expect_fail "safe_untar refuses a hard link" "not a regular file" "$BASE" extract "$A/hardlink.tgz" "$A/dest"
expect_fail "safe_untar refuses a device node" "not a regular file" "$BASE" extract "$A/device.tgz" "$A/dest"
expect_fail "safe_untar refuses an absolute path" "absolute or parent path" "$BASE" extract "$A/absolute.tgz" "$A/dest"
expect_fail "safe_untar refuses a parent path" "absolute or parent path" "$BASE" extract "$A/parent.tgz" "$A/dest"

section "Registry errors"

# Only "component version not found" proves that a version is absent. A registry
# that cannot be reached must stop the publish instead of letting it go ahead.
expect_fail "publish fails closed when the registry is unreachable" "could not determine whether" "$W" \
  scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::localhost:1/ocm"

section "Re-versioning from a bad source"

# The release workflow trusts the dev bundle only after it verifies the signature.
# Put bundles into the registry without the publish script, which refuses them.
# An unsigned dev bundle.
UNSIGNED_DEV="0.0.0-dev.20260102-abc1234"
expect_ok "put an unsigned dev bundle into the registry" "$U" \
  ocm --config .ocm/config transfer component-version "ctf::./bin/ctf//${COMPONENT}:${UNSIGNED_DEV}" "oci::${REG}/ocm"
RU=$(fresh reversion-unsigned)
expect_fail "re-versioning refuses an unsigned dev bundle" "no ocg-sig signature" "$RU" \
  scripts/ocm-reversion.sh "$UNSIGNED_DEV" 1.2.4 "$REG"

# A dev bundle signed with another key.
OTHER_DEV="0.0.0-dev.20260103-abc1234"
OTHER=$(fresh other-key)
openssl genrsa -out "$T/other-key.pem" 4096 2>/dev/null
sed "s#${KEY}#${T}/other-key.pem#" "$OTHER/.ocm/config" > "$T/other-config"
expect_ok "build a dev bundle for another key" "$OTHER" env SKIP_SIGN=1 scripts/ocm-bundle.sh "$OTHER_DEV"
expect_ok "sign it with another key" "$OTHER" \
  ocm --config "$T/other-config" sign component-version --signature ocg-sig "ctf::./bin/ctf//${COMPONENT}:${OTHER_DEV}"
expect_ok "put it into the registry" "$OTHER" \
  ocm --config .ocm/config transfer component-version "ctf::./bin/ctf//${COMPONENT}:${OTHER_DEV}" "oci::${REG}/ocm"
RO=$(fresh reversion-other-key)
run_in "$RO" scripts/ocm-reversion.sh "$OTHER_DEV" 1.2.5 "$REG"
holds "re-versioning fails for a dev bundle signed with another key" "$OUT" test "$RC" -ne 0
holds "it fails at the signature check" "$OUT" grep -q 'verify-source: verifying dev CTF signature' <<<"$OUT"
lacks "it never reports a verified source" "$OUT" grep -q 'verify-source: OK' <<<"$OUT"
lacks "it never reaches the extract stage" "$OUT" grep -q 'extract: reading' <<<"$OUT"

section "Immutable versions"

# Same version, different content. The second build signs a new descriptor,
# because the creation time is part of the signed digest.
sleep 2
R=$(fresh rebuilt-release)
expect_ok "rebuild the release bundle" "$R" scripts/ocm-reversion.sh "$DEV_VERSION" "$RELEASE_VERSION" "$REG"
expect_fail "publish refuses to overwrite a different descriptor" "refusing to overwrite" "$R" \
  scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"

section "Partial push"

# `ocm verify` checks only the descriptor signature. Delete one image layer from
# the registry. The signature check still passes, and only the download fails.
layer=$(jq -r '.["data-ingestion"].layer' "$T/digests.json")
status=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "http://${REG}/v2/test/blobs/${layer}")
holds "delete an image layer from the registry" "HTTP ${status}" test "$status" = 202
run_in "$W" scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"
holds "publish fails when a blob is missing" "$OUT" test "$RC" -ne 0
holds "the signature check alone still passes" "$OUT" grep -q 'verify-target: OK' <<<"$OUT"
holds "the download of data-ingestion is what fails" "$OUT" grep -Eq 'Error: writing resource to .*data-ingestion' <<<"$OUT"
lacks "the content check does not report success" "$OUT" grep -q 'verify-content: OK' <<<"$OUT"

# The same missing blob stops a release from the dev bundle.
RM=$(fresh reversion-missing-blob)
run_in "$RM" scripts/ocm-reversion.sh "$DEV_VERSION" 1.2.6 "$REG"
holds "re-versioning fails when a dev blob is missing" "$OUT" test "$RC" -ne 0
holds "it fails while it fetches the dev bundle" "$OUT" grep -q 'fetch: transferring' <<<"$OUT"
lacks "it never finishes the fetch" "$OUT" grep -q '^fetch: OK' <<<"$OUT"
lacks "it never builds the release" "$OUT" grep -q '^build: OK' <<<"$OUT"

section "Recovery from a partial push"

# README recovery: delete the partial version in the registry, then publish again.
# Deleting only the tag is not enough. The image manifests stay, and the transfer
# then assumes their layers are there. The test registry deletes a whole
# repository, as deleting a package does in GHCR.
status=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE \
  "http://${REG}/v2/ocm/component-descriptors/${COMPONENT}")
holds "delete the component repository from the registry" "HTTP ${status}" test "$status" = 202
expect_ok "publish the release again" "$W" scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"
holds "the version counted as absent" "$OUT" grep -q 'check-absent: OK (version not present)' <<<"$OUT"
holds "every resource downloads again" "$OUT" grep -q 'verify-content: OK' <<<"$OUT"

section "Tampered descriptor"

# The signature leaves out access.localReference. Point the localReference of one
# image at another image in the registry. The signed digest of the descriptor stays
# the same, so a check of the digest alone would call this a finished publish.
python3 -I "$ROOT/scripts/ocm-test/tamper.py" "$REG" "ocm/component-descriptors/${COMPONENT}" "$RELEASE_VERSION"
holds "tamper with the localReference of an image in the registry" "tamper.py failed" test $? -eq 0
# OCM caches the digest that a tag resolved to. Without this, the next read still
# sees the descriptor from before the change.
rm -rf "$TMPDIR/ocm-oci-refcache"
expect_fail "publish refuses a descriptor that has the signed digest but another localReference" \
  "with the signed digest but a different descriptor" "$W" scripts/ocm-publish.sh "$RELEASE_VERSION" "oci::${REG}/ocm"

# ---------------------------------------------------------------------------

printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
