# schema-registry/release-discovery Specification

## Purpose

Let consumers detect schema advancement, inspect activated release history, retrieve exact manifests, and compare related immutable releases.

## Requirements

### Requirement: Registry discovery
`GET /v1/registry` MUST return `schemaVersion`, `manifestDigest`, and links named `self`, `release`, `manifest`, `artifacts`, `schemas`, `sourceMappings`, and `releases`. Current-resource links MUST contain the discovered schema version.

#### Scenario: Current release exists
- **WHEN** a client requests `/v1/registry` after a release is active
- **THEN** the API returns `200 OK` with that release's schema version and manifest digest
- **AND** every current-resource link contains the same explicit schema version

#### Scenario: Conditional change detection
- **WHEN** a client supplies the entity tag from an unchanged registry representation
- **THEN** the API returns `304 Not Modified` without a body

#### Scenario: Discovery representation changes
- **WHEN** the current schema version or a discovery link changes
- **THEN** the API returns `200 OK` with a new complete representation and entity tag

#### Scenario: Only a discovery link changes
- **WHEN** a discovery link changes while the current schema version remains unchanged
- **THEN** the complete representation receives a different entity tag

#### Scenario: No release is active
- **WHEN** a client requests `/v1/registry` before any release is active
- **THEN** the API returns `503 Service Unavailable` with code `no-active-release`

#### Scenario: Concurrent activation
- **WHEN** activation changes the current pointer while discovery is evaluated
- **THEN** the response's schema version, digest, and links all describe one current release

### Requirement: Activated release listing
`GET /v1/releases` MUST list only activated releases newest first by immutable activation sequence. Activated releases MUST form one linear predecessor chain. The endpoint supports cursor pagination and no filters. Each item MUST contain `schemaVersion`, `manifestDigest`, `previousRelease`, `source`, optional `compatibility`, and navigation links.

#### Scenario: Several activated releases
- **WHEN** the registry contains several activated releases
- **THEN** the API returns them newest first in activation-chain order

#### Scenario: Single release
- **WHEN** exactly one activated release exists
- **THEN** the API returns one item with a null predecessor and no next cursor

#### Scenario: Imported inactive release exists
- **WHEN** PostgreSQL contains an imported but inactive release
- **THEN** the release list does not expose it

#### Scenario: Concurrent activation during pagination
- **WHEN** another release activates after a client obtains the first releases page
- **THEN** the client's cursor continues through the original history snapshot without duplicates or omissions

#### Scenario: Activation sequence is inconsistent
- **WHEN** activated rows have a duplicate, missing, or predecessor-inconsistent activation sequence
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Storage read fails
- **WHEN** PostgreSQL cannot supply a consistent release-history snapshot
- **THEN** the API returns `503 Service Unavailable` with code `registry-unavailable`
- **AND** it returns no partial release list

#### Scenario: Release item contains predecessor
- **WHEN** a listed release has a predecessor
- **THEN** `previousRelease` contains its schema version and exact manifest digest

#### Scenario: Release item contains source
- **WHEN** a release item is returned
- **THEN** `source` contains the authoritative repository URI and full Git commit identifier

#### Scenario: Unknown filter is supplied
- **WHEN** a client supplies a release-list filter other than `limit` or `cursor`
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

### Requirement: Activated release descriptor
`GET /v1/releases/{schemaVersion}` MUST return top-level `schemaVersion`, `manifestDigest`, `previousRelease`, `source`, optional `compatibility`, complete optional `changes`, and links named `self`, `manifest`, `artifacts`, `schemas`, and `sourceMappings`. It MUST NOT resolve inactive releases.

#### Scenario: Release has a change summary
- **WHEN** a client requests an activated release whose manifest contains `changes`
- **THEN** the descriptor includes the complete stored change summary

#### Scenario: Release omits a change summary
- **WHEN** a client requests an activated release without `changes`
- **THEN** the descriptor omits compatibility and the complete change summary

#### Scenario: Release contains a change summary
- **WHEN** a manifest contains `changes`
- **THEN** the descriptor's compatibility and artifact, binding, URI, and storage arrays retain the manifest shapes and deterministic order

#### Scenario: Release is unknown or inactive
- **WHEN** the requested schema version does not identify an activated release
- **THEN** the API returns `404 Not Found` with code `release-not-found`

#### Scenario: Malformed schema version
- **WHEN** `{schemaVersion}` is not `MAJOR.MINOR.PATCH` without leading zeroes
- **THEN** the API returns `400 Bad Request` with code `invalid-request`

### Requirement: Exact release manifest retrieval
`GET /v1/releases/{schemaVersion}/manifest` MUST return the exact stored, validated Schema Release Manifest 0.1.0 JSON Canonicalization Scheme bytes with the manifest media type, digest, selected version, and a validator for those bytes.

#### Scenario: Identity manifest retrieval
- **WHEN** a client requests an activated release manifest using identity coding
- **THEN** the API returns the exact stored bytes and `Manifest-Digest`
- **AND** hashing the bytes with SHA-256 matches that digest
- **AND** the strong entity tag equals the quoted manifest digest when supported

#### Scenario: Gzip manifest retrieval
- **WHEN** a client requests an activated release manifest and gzip is selected
- **THEN** decompression yields the exact stored manifest bytes
- **AND** `Manifest-Digest` still describes the decompressed bytes

#### Scenario: Empty manifest bytes in storage
- **WHEN** an activated release has missing or empty stored manifest bytes
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Newer release activates
- **WHEN** a newer release activates after a historical manifest was stored
- **THEN** the historical manifest bytes remain available and unchanged

#### Scenario: Concurrent manifest requests
- **WHEN** concurrent callers retrieve the same activated manifest
- **THEN** every identity response contains identical stored bytes and digest

#### Scenario: Stored bytes are noncanonical
- **WHEN** stored manifest bytes do not reproduce their validated RFC 8785 canonical form
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Stored manifest exceeds the profile
- **WHEN** stored manifest bytes exceed 16777216 bytes
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state` before committing success headers

### Requirement: Activated release retention
The Registry MUST retain every activated release, exact manifest, descriptor, payload, resource, and revision-reachability record for its deployment lifetime. Historical release resources and controlled canonical paths remain available after newer releases activate. Inactive releases remain hidden.

#### Scenario: New release activates
- **WHEN** a newer release becomes current
- **THEN** every historical activated release and referenced immutable byte remains retrievable

#### Scenario: Inactive release is stored
- **WHEN** a complete imported release has not been activated
- **THEN** release-scoped API resources do not resolve it

#### Scenario: Historical byte is missing
- **WHEN** an activated release references a descriptor, payload, resource, or reachability record no longer present in storage
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Concurrent historical and current reads
- **WHEN** callers retrieve historical resources while another release activates
- **THEN** historical bytes remain unchanged and current discovery uses the new pointer atomically

#### Scenario: Service deployment rolls back
- **WHEN** the API deployment is rolled back or disabled and later resumes
- **THEN** all activated historical release data remains available

### Requirement: Release comparison
`GET /v1/changes?from={oldVersion}&to={newVersion}` MUST require exactly one `from` and `to`, with `from` earlier in the immutable linear activation chain. The response MUST contain `fromSchemaVersion`, `toSchemaVersion`, `compatibility`, artifact, binding, URI, and storage arrays in canonical order, plus links to both releases.

#### Scenario: Comparable releases contain changes
- **WHEN** `from` is an ancestor of `to` and their manifests differ
- **THEN** the API returns the deterministic net difference between the endpoints
- **AND** it does not concatenate intermediate summaries

#### Scenario: Adjacent releases have no effective difference
- **WHEN** stored activated releases violate the rule that a release must have an effective difference
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Same release at both endpoints
- **WHEN** `from` and `to` identify the same activated release
- **THEN** the API returns `400 Bad Request` with code `versions-not-comparable`

#### Scenario: Versions are reversed or on different chains
- **WHEN** `from` is not an ancestor of `to`
- **THEN** the API returns `400 Bad Request` with code `versions-not-comparable`

#### Scenario: One endpoint is missing
- **WHEN** either version does not identify an activated release
- **THEN** the API returns `404 Not Found` with code `release-not-found`

#### Scenario: Comparison parameter is missing or duplicated
- **WHEN** `from` or `to` is absent, empty, duplicated, or malformed
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Unknown impact cannot be proven safe
- **WHEN** the comparison cannot prove a change is additive or operational
- **THEN** the API classifies that change and overall compatibility as `breaking`

#### Scenario: Proven optional property addition
- **WHEN** schema comparison proves an optional property addition backward-compatible
- **THEN** the artifact update has additive impact and overall compatibility includes every independent association change

#### Scenario: Property name resembles a schema annotation
- **WHEN** a property named `title` changes from accepting strings to accepting integers
- **THEN** the API reports breaking artifact impact rather than ignoring that property

#### Scenario: URI changes resources within one revision
- **WHEN** a URI's target changes between resources owned by the same selected revision
- **THEN** the API returns one breaking update with equal revision fields and distinct resource selectors

#### Scenario: Equivalent mapping descriptor serialization
- **WHEN** only descriptor serialization changes while parsed fields, program resources, and dependencies remain identical
- **THEN** the API reports operational artifact impact without downgrading independent breaking association changes

#### Scenario: Authoring environment claims equivalence for changed behavior
- **WHEN** a mapping's behavior-bearing fields or program bytes change despite claimed equivalent outputs
- **THEN** the API reports breaking artifact impact without retrieving proof or executing programs

#### Scenario: Another mapping accepts an existing source schema
- **WHEN** a net comparison adds a mapping for a source schema already selected by the earlier release
- **THEN** unproven combined output makes the mapping addition and overall compatibility `breaking`
- **AND** the API does not classify the addition as additive merely because its mapping identity is new

#### Scenario: Condition changes without target schema changes
- **WHEN** a mapping revision changes its condition while all target schemas remain unchanged
- **THEN** the comparison classifies the change as `breaking` without evaluating the condition

#### Scenario: Transformation set changes
- **WHEN** a mapping revision adds, removes, reorders, or changes transformations
- **THEN** comparison classifies that changed mapping behavior as breaking using the shared classifier
- **AND** it does not compile programs or compare language-specific outputs

#### Scenario: Mapping addition is absent from the net difference
- **WHEN** an intermediate release adds a mapping and a later release removes it before the comparison endpoint
- **THEN** the comparison omits that mapping from the net artifact difference rather than concatenating intermediate behavior changes

#### Scenario: Concurrent release activation
- **WHEN** a new release activates while two historical releases are compared
- **THEN** the comparison result remains based only on the requested immutable manifests

#### Scenario: Distant releases are compared
- **WHEN** many activated releases occur between `from` and `to`
- **THEN** indexed immutable lineage evidence establishes same-chain ancestry without an unbounded predecessor walk

#### Scenario: Endpoint lineage evidence is inconsistent
- **WHEN** an endpoint's immutable lineage evidence does not match its predecessor metadata
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: External lineage certification
The externally supplied read model MUST contain one immutable lineage record for every activated release. Each record MUST contain a chain identifier, a positive per-chain position, and the immediate predecessor version and manifest digest when one exists. The API MUST only read lineage evidence. It MUST use indexed endpoint evidence to establish same-chain ancestry without walking intervening history.

#### Scenario: Certified endpoints belong to one chain
- **WHEN** `from` and `to` have matching certified chain identifiers and `from` has an earlier certified chain position
- **THEN** the API may compare their immutable manifests

#### Scenario: Required endpoint certification is missing
- **WHEN** either activated comparison endpoint lacks its required lineage record
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`
- **AND** it does not create or repair lineage evidence

#### Scenario: Certified chain positions are reversed
- **WHEN** valid endpoints share a certified chain but `from` has a later chain position than `to`
- **THEN** the API returns `400 Bad Request` with code `versions-not-comparable`
- **AND** it does not walk intervening history or change release state

### Requirement: Importer lineage certification
The future importer MUST certify lineage evidence atomically with release visibility. Roots MUST use position one with no predecessor. Descendants MUST inherit their direct predecessor's chain identifier, use the next chain position, and match the release manifest predecessor binding.

#### Scenario: Certified lineage position is reused
- **WHEN** the importer would assign an existing `(chain_id, chain_position)` pair
- **THEN** it rejects the supplied release state before making it visible

#### Scenario: Certified endpoints belong to different chains
- **WHEN** `from` and `to` have valid but different certified chain identifiers
- **THEN** the API returns `400 Bad Request` with code `versions-not-comparable`

#### Scenario: Certified endpoint evidence is absent
- **WHEN** either comparison endpoint lacks required immutable lineage evidence
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Direct lineage proof contradicts storage
- **WHEN** an endpoint's certified predecessor does not match its release metadata, predecessor digest, chain identifier, or immediately preceding chain position
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`
