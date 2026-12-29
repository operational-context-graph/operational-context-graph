# OCM Bundle

This directory holds all OCM-related artifacts for the Operational Context Graph (OCG).

## Contents

| File | Committed | Purpose |
| --- | --- | --- |
| `config` | Yes | OCM v2 config — signing, credentials (key path, not material), transfer settings |
| `ocg.pub.pem` | Yes | RSA public key used to verify OCG bundle signatures |
| `component-constructor.yaml` | Yes | OCM component constructor — 7 resources (4 images + chart + bundle-manifest + image-values) |
| `README.md` | Yes | This file |
| `ocg.key` | **No** (gitignored) | RSA private key — never committed; registered as CI secret `OCM_SIGNING_KEY` |

## Local build

```bash
# Prerequisites: ocm v2 at the CI version (0.26.0; digests differ between CLI versions), helm, jq, docker with buildx, yq, python3, openssl
# Private key must be at /tmp/ocg-signing-key.pem (or set SIGN_KEY=<path>)

# Build the service images, then run the whole pipeline
# (preflight → build → package → inspect → sign → verify):
SIGN_KEY=/path/to/ocg.key make ocm-dev

# Unsigned test bundle, no key needed:
SKIP_SIGN=1 make ocm-dev

# Only the pipeline, from OCI tarballs already in bin/images/:
VERSION=1.2.3 SIGN_KEY=/path/to/ocg.key make ocm-build
```

`make ocm-dev` uses the dev version `0.0.0` unless you set `DEV_VERSION`.
`make ocm-release-preflight VERSION=1.2.3` checks that `HEAD` carries the tag `v1.2.3` and that the working tree is clean.

## Deploy

```bash
# Prerequisites: ocm v2 (CI pins 0.26.0), helm, envsubst (gettext), yq

# 1. Verify bundle signature
ocm verify component-version --signature ocg-sig <registry-ref>

# 2. Download image-values.yaml from the bundle
ocm download resource <registry-ref> --identity name=image-values -O bin/image-values.yaml

# 3. Substitute IMAGE_REPOSITORY placeholder. OCM stores every image of the bundle in
#    one repository, <registry>/<path>/component-descriptors/<component name>,
#    and only the digest tells the images apart.
IMAGE_REPOSITORY=<registry>/<path>/component-descriptors/github.com/operational-context-graph/operational-context-graph envsubst '${IMAGE_REPOSITORY}' \
  < bin/image-values.yaml > /tmp/image-values-subst.yaml

# 4. Install
helm install ocg helm/ --namespace ocg --create-namespace \
  --values /tmp/image-values-subst.yaml
```

`image-values.yaml` sets `<service>.image.repository` and `<service>.image.digest` for each service, the keys the umbrella chart reads. The inspect stage fails the build if a service chart lacks one of these keys.

The release workflow copies `image-values.yaml` unchanged from the dev bundle. Releases from a dev bundle built before this format change carry the old, ineffective file. Release from a commit whose dev bundle was built after the change.

Local builds are for testing only. CI is the only path that publishes to the registry.

## Adding a service

The bundle's service list is the set of `ociImage` resources in `.ocm/component-constructor.yaml`. `scripts/ocm-services.sh` prints it. The OCM scripts, the Makefile, the image pull in `ci.yml`, and the release labels script read the list from there.

To add a service, add one `ociImage` resource named after the service. The service name must also name its image, its bake target in `docker-bake.hcl`, and its Helm subchart under `helm/charts/`. The release PR workflow still takes one version input per service, and `make ocm-test` checks that each service has a subchart and a bake target.

## Bundle checks

`scripts/ocm-check-bundle.sh <ref> [<dev-ref>]` runs in the inspect stage of every build and in the release re-versioning. It fails when:

- a resource is missing,
- an image is not an embedded OCI artifact (`LocalBlob/v1`, an OCI manifest or index media type, `ociArtifactDigest/v1` digest),
- a version in the bundle differs from the component version: a resource version, the bundle manifest `version`, or the chart `version` or `appVersion`. A release bundle never shows a dev version.
- or, with `<dev-ref>`, the content differs from the dev bundle apart from those version fields.

An image added without the media type `application/vnd.ocm.software.oci.layout.v1+tar` becomes an opaque `application/x-tar` blob. `ocm verify` accepts such a bundle.

## Publish

CI publishes with `scripts/ocm-publish.sh <version> <target-repository>`. The script runs five stages:

1. **verify-source**: verifies the signature of the local CTF.
2. **check-absent**: fails if the component version already exists in the target with a different descriptor. `ocm transfer` overwrites silently, so published versions need this guard. A version that exists with exactly the signed descriptor skips the transfer and runs the verify stages. Any lookup error other than "component version not found" also fails the publish.
3. **transfer**: copies the CTF to the target.
4. **verify-target**: verifies the signature of the copy in the target, through a reference pinned to the signed digest of the source descriptor.
5. **verify-content**: downloads every resource from the target and discards it. `ocm verify` checks only the descriptor signature and passes when blobs are missing, so only a download proves that the push is complete.

The script publishes only to `oci::ghcr.io/…` targets, accepts only strict semver versions, and reads the target through references pinned to the signed descriptor digest. Local test registries set `OCM_PUBLISH_ALLOW_ANY_TARGET=1`.

## Tests

`make ocm-test` tests the OCM scripts end to end. It needs no Docker, no GHCR access and no secrets. It takes about 40 seconds.

The test writes synthetic OCI image layouts and a throwaway signing key, starts an in-memory registry on `127.0.0.1`, and runs the real scripts in a temporary copy of the files they need. It requires the OCM CLI version that `ci.yml` pins, and it writes the throwaway key to `/tmp/ocg-signing-key.pem`. It refuses to run when that file exists.

The test covers:

- **Happy path:** build and sign a dev bundle, publish it, re-version it to a release, and publish the release. Every bundle has the seven resources, every image is an OCI artifact, and every version matches. One fixture image is a multi-arch index, and one has `./`-prefixed tar entries. Helm renders every service image by digest from the published `image-values`, and the registry serves each rendered reference. A second publish of the same bundle takes the resume path.
- **Gates that must fail:**
  - **Inputs:** versions that are not strict semver, a non-GHCR target or a lookalike, an unsigned bundle, a tar that is not an OCI layout, a chart that ignores `image.digest` or `image.repository`, and an archive with a symlink or an unsafe path.
  - **Content:** images without the OCI layout media type, a resource that keeps a dev version, and wrong chart or bundle-manifest versions. An extra or missing resource also fails. So does a release whose image, source commit, chart, provider or labels differ from the dev bundle.
  - **Sources:** a dev bundle that is unsigned, signed with another key, or missing a blob.
  - **Registry:** an unreachable registry, a version that exists with a different descriptor, a descriptor with the signed digest but another `localReference`, and a blob missing from the registry.
  - **Release guard:** `make ocm-release-preflight` refuses a missing version, an untagged commit, another version than the tag, and a dirty tree.
- **Recovery:** deleting a partial version and publishing again passes every stage.
- **Consistency:** `ci.yml`, `release-system.yml` and `ocm-test.yml` install the OCM CLI with the same setup-action ref and version, every `setup-helm` step pins the same Helm version, and `shellcheck` passes on `scripts/ocm-*.sh`.

The `OCM Bundle Tests` workflow runs the test on pull requests and pushes to `main` that change OCM files. A pull request that bumps the OCM CLI pin runs it too, because `ci.yml` and `release-system.yml` are in its path filter.

The test registry is a stand-in. It does not model GHCR authentication or package permissions, so the first real publish still checks those.

## Recovery: partial registry push

**Symptom:** `ocm transfer` was interrupted and the component version in the registry is incomplete.

**Diagnosis:** Run `ocm verify component-version --signature ocg-sig <registry-ref>`. If it exits non-zero, the push is incomplete or corrupt.

**Recovery:**

1. Manually delete the partial component version from the registry using the registry's UI or API. The component version identifier is `github.com/operational-context-graph/operational-context-graph:<version>`.
2. Re-run the failed CI jobs (the `release-system.yml` workflow run for a release, or the `ci.yml` run for a dev bundle). Re-run all jobs only after you delete the version.
3. Verify `ocm verify component-version --signature ocg-sig <registry-ref>` exits 0 after re-publish.

**Re-runs:** CI builds and signs the bundle in one job and publishes it in another. The build job uploads the signed CTF as an artifact. Use "Re-run failed jobs" after an interrupted publish. The publish job then downloads the same CTF, finds the same signed descriptor in the registry, skips the transfer, and verifies the copy. "Re-run all jobs" rebuilds the bundle. The creation time is signed, so the new descriptor differs, and the script refuses to overwrite the existing version. Delete the published version (step 1) before you re-run all jobs. The artifact stays for seven days.

**Note:** `scripts/ocm-publish.sh` refuses to publish a version that already exists in the target, so it cannot overwrite a partial push. Delete the partial version first (step 1). The `verify-content` stage fails the publish job when the copy in the registry is incomplete.
