# ocm-bundle/ci-integration Specification

## Purpose

Defines the observable behavior of the CI/CD pipeline extension that runs the OCM build pipeline, gates publishing on verification, and ensures the deployment step checks resource integrity before applying the bundle.

## Requirements

### Requirement: Dev CI builds OCM bundle via make ocm-build

The dev CI workflow SHALL build and sign the OCM bundle using `VERSION="${VERSION}" SIGN_KEY=/tmp/ocg-signing-key.pem make ocm-build` with a dev version string (`0.0.0-dev.YYYYMMDD-SHA`). The `ocm-build` target does NOT enforce git-tag or clean-tree guards — these are reserved for `ocm-release-preflight`. The dev build runs on every push to `main`.

#### Scenario: Dev CI builds and publishes bundle on push to main

- **WHEN** a push to `main` triggers the CI pipeline and all prior jobs succeed
- **THEN** `build-ocm-bundle` runs `make ocm-build` and signs the CTF at version `0.0.0-dev.YYYYMMDD-SHA`; then `publish-ocm-bundle` runs `scripts/ocm-publish.sh`, which pushes to `oci::${REGISTRY}/ocm`

#### Scenario: All six stages succeed end to end

- **WHEN** the CI pipeline runs with a valid `VERSION`, all four service images built (`data-ingestion`, `telemetry-store`, `inventory-store`, `inventory-connector`), and the signing key secret populated
- **THEN** all six stages complete with exit 0 and `bin/ocg-<version>.ctf.tgz` is produced as the pipeline artifact

#### Scenario: Package stage fails (corrupt OCI tarball)

- **WHEN** `bin/images/telemetry-store.oci.tar` is corrupt and the package stage detects it
- **THEN** the CI pipeline fails at the package stage; inspect, sign, and verify do not run; no CTF artifact is uploaded

### Requirement: Release workflow re-versions dev CTF via ocm-reversion.sh

The release workflow SHALL NOT rebuild the OCM bundle from source. Instead it SHALL: resolve the dev bundle version from the merge commit SHA (`0.0.0-dev.YYYYMMDD-SHA`); run `make ocm-release-preflight` to verify HEAD is tagged `v${VERSION}` and the working tree is clean; then run `scripts/ocm-reversion.sh "${DEV_VERSION}" "${VERSION}" "${REGISTRY}"`.

#### Scenario: Release workflow does not rebuild from source

- **WHEN** the release workflow triggers on a `v1.2.3` tag push
- **THEN** no `make ocm-build` or Docker build runs; the workflow calls `scripts/ocm-reversion.sh` with the dev version resolved from the merge commit SHA

### Requirement: ocm-reversion.sh produces a release bundle that never shows a dev version

`scripts/ocm-reversion.sh` SHALL fetch the dev CTF, verify its signature, extract resources, build a new CTF at `${VERSION}`, sign, and verify. The component version, every resource version, the `version` in `bundle-manifest.yaml`, and the `version` and `appVersion` of the chart SHALL be the release version. Image digests, image values, and all other chart and manifest content SHALL stay identical to the dev bundle.

#### Scenario: Release re-versions dev CTF successfully

- **WHEN** `scripts/ocm-reversion.sh "0.0.0-dev.20260118-abc1234" "1.2.3" "ghcr.io/my-org"` runs with the dev CTF present in GHCR
- **THEN** all six stages complete; `bin/ctf/` contains component version `1.2.3`; every resource version is `1.2.3`; no field of the descriptor, the bundle manifest, or `Chart.yaml` contains the dev version; `bin/ocg-1.2.3.ctf.tgz` is produced

#### Scenario: The dev bundle carries no placeholder version

- **WHEN** a dev bundle is built at `0.0.0-dev.DATE-SHA`
- **THEN** the chart `version` and `appVersion` equal that dev version, so no placeholder version appears in any bundle

#### Scenario: Release preflight fails on untagged HEAD

- **WHEN** `make ocm-release-preflight VERSION=1.2.3` runs and HEAD is not tagged `v1.2.3`
- **THEN** `ocm-release-preflight` exits 1 naming the missing tag; `ocm-reversion.sh` does not run

#### Scenario: Dev CTF signature verification fails

- **WHEN** the dev CTF has a tampered signature or was not signed
- **THEN** `ocm-reversion.sh` exits non-zero at the verify-source stage; no release CTF is produced

### Requirement: Re-versioning reads the dev bundle through a pinned reference

`scripts/ocm-reversion.sh` SHALL pin the dev bundle reference to the normalized digest of the `ocg-sig` signature (`<ref>@jsonNormalisation.v4alpha3+sha256:<hex>`). It SHALL use the pinned reference for verification, for reading the descriptor, and for every `ocm download resource`, because the signature does not cover `access.localReference`.

#### Scenario: Descriptor differs from the signed digest

- **WHEN** the descriptor in the fetched CTF does not match the signed normalized digest
- **THEN** `ocm verify` and every read through the pinned reference fail, and no release CTF is produced

### Requirement: Re-versioning does not trust unsigned or unsafe content

`scripts/ocm-reversion.sh` SHALL take component labels from the committed `.ocm/component-constructor.yaml`, because the signature does not cover labels. It SHALL refuse to extract a chart archive that contains links or absolute or parent paths.

#### Scenario: Chart archive contains a symbolic link

- **WHEN** the downloaded chart archive contains a symbolic link or hard link
- **THEN** the script exits non-zero before extraction

### Requirement: Re-versioning uses documented v2 input types

The constructor that `scripts/ocm-reversion.sh` generates SHALL use only input types that the OCM v2 CLI documents. Images SHALL use `Dir/v1` with `mediaType: application/vnd.ocm.software.oci.layout.v1+tar`, the chart SHALL use `Helm/v1`, and the two blobs SHALL use `File/v1`.

#### Scenario: Images are added with the OCI layout media type

- **WHEN** the generated constructor adds the image of a service
- **THEN** the resource uses input type `Dir/v1` with the OCI layout media type, so OCM stores it as an OCI artifact and not as an opaque tar blob

### Requirement: The new bundle is checked before it is signed

After the build, `scripts/ocm-check-bundle.sh` SHALL confirm that every image is stored as an OCI artifact, that every version equals the component version, and that the content equals the dev bundle apart from the version fields.

#### Scenario: Images are not OCI artifacts

- **WHEN** an image resource in the new CTF has a media type other than an OCI manifest or index
- **THEN** `scripts/ocm-check-bundle.sh` exits non-zero and names the service

#### Scenario: A dev version remains in the release bundle

- **WHEN** a resource version, the bundle manifest version, or the chart version or appVersion differs from the component version
- **THEN** `scripts/ocm-check-bundle.sh` exits non-zero and names the resource

#### Scenario: Release content differs from the dev bundle

- **WHEN** an image digest, the image values, the bundle manifest apart from its version, or the chart apart from its version fields differs from the dev bundle
- **THEN** `scripts/ocm-check-bundle.sh` exits non-zero and the release build fails before signing

### Requirement: ocm-release-preflight target gates release-only checks

A dedicated `ocm-release-preflight` Makefile target SHALL enforce release-specific guards separately from `ocm-build`:

1. `VERSION` is set and non-empty
2. HEAD is tagged exactly `v${VERSION}` (strict match)
3. Git working tree is clean

`ocm-build` SHALL NOT contain these guards — it SHALL accept any `VERSION` from the caller.

#### Scenario: ocm-release-preflight passes on tagged clean HEAD

- **WHEN** HEAD is tagged `v1.2.3`, working tree is clean, and `VERSION=1.2.3 make ocm-release-preflight` runs
- **THEN** exits 0 with message `ocm-release-preflight: OK (VERSION=1.2.3, HEAD tagged v1.2.3, tree clean)`

#### Scenario: ocm-build accepts dev version without git tag

- **WHEN** `VERSION=0.0.0-dev.20260118-abc1234 SIGN_KEY=/tmp/key.pem make ocm-build` runs on an untagged HEAD
- **THEN** `ocm-build` proceeds without a tag check; `scripts/ocm-bundle.sh` runs with the dev version

### Requirement: CI writes private key from secret to a path outside the checkout

The CI workflow SHALL write the OCM signing private key from a CI secret to a filesystem path that is NOT inside the repository checkout directory. The path SHALL be passed to the `sign` stage as a Make variable or environment variable.

#### Scenario: Private key injected from CI secret

- **WHEN** the CI secret `OCM_SIGNING_KEY` is set and the workflow writes it to `/tmp/ocg-signing-key.pem`
- **THEN** preflight succeeds; the sign stage proceeds; the key does not appear in any committed file, log, or artifact

#### Scenario: CI secret is not set (secret absent)

- **WHEN** the CI secret `OCM_SIGNING_KEY` is unset or empty
- **THEN** the key file written to `/tmp/` is empty (zero bytes); the sign stage detects an empty key file and fails with exit code 1 before invoking `ocm sign`

#### Scenario: Key file written inside checkout by mistake

- **WHEN** the workflow accidentally writes the key to a path inside the repository directory
- **THEN** this is a misconfiguration; the spec requires the path to be outside the checkout

### Requirement: CI publish gate re-verifies component version in registry after transfer

After `ocm transfer` pushes the CTF to the registry, `scripts/ocm-publish.sh` SHALL run `ocm verify component-version --signature ocg-sig <registry-ref>` against the registry copy, using a reference pinned to the signed digest of the source descriptor. If verify exits non-zero, the publish step fails.

#### Scenario: Transfer succeeds and registry verify passes

- **WHEN** `ocm transfer` exits 0 and the registry copy is intact
- **THEN** `ocm verify component-version --signature ocg-sig <registry-ref>` exits 0; the publish step succeeds

#### Scenario: Target is not GHCR

- **WHEN** `scripts/ocm-publish.sh` receives a target that does not start with `oci::ghcr.io/` and `OCM_PUBLISH_ALLOW_ANY_TARGET` is not `1`
- **THEN** the script exits non-zero before it reads or writes the target

#### Scenario: Registry copy is missing a blob

- **WHEN** the descriptor in the registry is intact but a blob of a resource is missing
- **THEN** `ocm verify` still exits 0, and the content stage of `scripts/ocm-publish.sh` fails, because it downloads every resource from the target and discards it

#### Scenario: Transfer produces corrupt registry copy

- **WHEN** the registry copy has a mismatching digest after transfer
- **THEN** `ocm verify` exits non-zero; the CI publish step fails with the verify error

### Requirement: Publishing refuses to overwrite an existing component version

CI SHALL publish every OCM bundle with `scripts/ocm-publish.sh <version> <target-repository>` for both the dev bundle and the release bundle. Before `ocm transfer`, the script SHALL check that the component version does not exist in the target. It SHALL proceed only when `ocm get component-version` fails with an error that contains "component version not found". Any other lookup failure SHALL fail the publish, because it does not prove the version is absent.

#### Scenario: Version already exists with a different descriptor

- **WHEN** the component version already exists in the target registry and its descriptor is not the signed descriptor of the local CTF
- **THEN** the script exits non-zero before `ocm transfer` runs, and the existing version stays unchanged

#### Scenario: Version already exists with the signed descriptor

- **WHEN** the component version already exists in the target with exactly the signed descriptor of the local CTF, for example after a publish that failed in a later stage
- **THEN** the script skips `ocm transfer` and runs the verify stages, so a re-run can finish

#### Scenario: Registry lookup fails for another reason

- **WHEN** the lookup fails with an authentication, network, or registry error
- **THEN** the script exits non-zero and prints the error; no transfer happens

#### Scenario: Local CTF is not signed

- **WHEN** `ocm verify component-version --signature ocg-sig` fails on the local CTF
- **THEN** the script exits non-zero before the version check

### Requirement: Building and publishing run in separate jobs

The dev and release workflows SHALL build and sign the CTF in one job and publish it in another. The build job SHALL hold the signing key, SHALL NOT have `packages: write`, and SHALL upload the signed CTF directory as an artifact. The publish job SHALL have `packages: write`, SHALL NOT read the signing key, and SHALL publish the downloaded CTF.

#### Scenario: A late publish failure is re-run

- **WHEN** the publish job fails after a partial transfer and a user re-runs only the failed jobs
- **THEN** the publish job downloads the same signed CTF, the script finds the same signed descriptor in the registry, and it completes without a manual delete

#### Scenario: All jobs are re-run

- **WHEN** a user re-runs all jobs and the build job rebuilds the bundle
- **THEN** the new CTF has a new signed descriptor, and the publish script refuses to overwrite a version that already exists

#### Scenario: The downloaded CTF is not trusted

- **WHEN** the publish job downloads a CTF that has no valid `ocg-sig` signature
- **THEN** the script fails at the verify-source stage before any transfer

### Requirement: Deployment pre-install check validates access.localReference per resource

Before running `helm install` or `helm upgrade`, the deployment step SHALL check every resource in the OCM bundle: `access.localReference` MUST equal `sha256:` concatenated with the resource's `digest.value`. Any mismatch SHALL fail the deployment before Helm runs.

#### Scenario: All resources pass localReference check

- **WHEN** every OCM resource has `access.localReference == "sha256:" + digest.value`
- **THEN** the pre-install check exits 0 and `helm install` runs

#### Scenario: One resource has a mismatching localReference

- **WHEN** the `data-ingestion` resource has `access.localReference: sha256:aaa` but `digest.value: bbb`
- **THEN** the pre-install check exits non-zero, names `data-ingestion` as the mismatching resource with both values, and `helm install` does not run

#### Scenario: image-values.yaml still contains unexpanded IMAGE_REPOSITORY placeholder

- **WHEN** `${IMAGE_REPOSITORY}` was not replaced before the pre-install check runs
- **THEN** the check fails with a message indicating the placeholder was not substituted; `helm install` does not run

### Requirement: CI installs OCM CLI v2 at the required version

The CI workflow SHALL install the `ocm` CLI (OCM v2) at the pinned version `0.26.0` before any OCM stage, with the `open-component-model/ocm-setup-action` action pinned to a commit SHA. The `publish-ocm-bundle`, `ocm-bundle` and OCM test jobs SHALL each install the CLI with the same action ref and version. Local builds SHOULD use the same version, because digests differ between versions.

**Note**: OCM v1 (`open-component-model/ocm`, versions 0.16–0.53) MUST NOT be used.

#### Scenario: OCM CLI v2 installed at correct version

- **WHEN** the setup action installs and verifies OCM CLI v2 at `0.26.0`; the action checks the release asset digest and its build provenance attestation
- **THEN** `ocm version` exits 0 and reports version `0.26.0`; the preflight stage can proceed

#### Scenario: OCM CLI download fails

- **WHEN** the release download fails, or the digest or attestation verification fails
- **THEN** the install step fails; no subsequent OCM stage runs

### Requirement: ocm-reversion.sh stages: fetch → verify-source → extract → build → sign → verify

`scripts/ocm-reversion.sh` SHALL run six sequential stages and fail fast at any error. It SHALL set every version field to the release version and keep all other content identical to the dev bundle.

#### Scenario: ocm-reversion.sh takes labels from the committed constructor

- **WHEN** `.ocm/component-constructor.yaml` has non-empty `components[0].labels`
- **THEN** the script sets them on the release CTF via `yq -i '.components[0].labels = (strenv(LABELS_JSON) | fromjson)'`; labels on the dev descriptor are ignored, because the signature does not cover them

### Requirement: OCM bundle published to ocm OCI base path

Both dev CI and release jobs SHALL publish the OCM CTF to `oci::${REGISTRY}/ocm`. The OCM CLI automatically appends `/component-descriptors/<component-name>:<version>` under that base. The Helm chart publishes separately to `oci://${REGISTRY}/charts`, landing at `ghcr.io/<org>/charts/operational-context-graph:<version>`.

#### Scenario: OCM bundle push path

- **WHEN** `ocm transfer component-version ctf::./bin/ctf// "oci::${REGISTRY}/ocm"` runs
- **THEN** the CTF is accessible at `ghcr.io/<org>/ocm/component-descriptors/github.com/operational-context-graph/operational-context-graph:<version>` in GHCR

#### Scenario: Helm chart push path is distinct

- **WHEN** `helm push operational-context-graph-${VERSION}.tgz oci://${REGISTRY}/charts` runs
- **THEN** the chart is accessible at `ghcr.io/<org>/charts/operational-context-graph:<version>`; it does not collide with the OCM bundle path

## Non-Goals

- Automated key rotation or key re-signing of existing CTF archives
- Multi-registry publishing in a single pipeline run
- GitOps / pull-request-based deployment reconciliation
