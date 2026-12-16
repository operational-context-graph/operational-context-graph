# schema-registry/artifact-discovery Specification

## Purpose

Let consumers discover release-selected artifacts and retrieve immutable artifact metadata, payloads, resources, canonical paths, and selection history.

## Requirements

### Requirement: Common artifact descriptor representation
An API artifact descriptor MUST contain `kind`, `artifactType`, `artifactRevision`, `createdUnderSchemaVersion`, `canonicalUri`, `payload`, `resources`, `dependencies`, and `links`. It MUST conditionally contain `schemaClass` or `targetSchemaVersion` and MAY contain `extensions`.

#### Scenario: Schema descriptor
- **WHEN** the API represents a schema revision
- **THEN** the descriptor contains its schema class and omits target schema version

#### Scenario: Source-mapping descriptor
- **WHEN** the API represents a source-mapping revision
- **THEN** the descriptor contains its target schema version and omits schema class

#### Scenario: Descriptor differs from manifest identity
- **WHEN** any revision-bound API field differs from the validated manifest and artifact model
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: API byte and dependency descriptors
An API payload descriptor MUST contain `mediaType`, `digest`, `size`, and `href` without `bundlePath`. A resource adds `name` and `role`. A dependency adds kind, artifact type, revision, and an appropriate metadata `href`.

#### Scenario: Payload link
- **WHEN** the API represents a primary payload
- **THEN** `href` identifies its immutable byte endpoint and no bundle path is exposed

#### Scenario: Resource link
- **WHEN** the API represents an additional resource
- **THEN** its exact name, role, media type, digest, size, and immutable retrieval link are present

#### Scenario: Release-scoped dependency link
- **WHEN** a dependency appears in a release-scoped descriptor
- **THEN** its link identifies the selected dependency descriptor in that release

#### Scenario: Immutable dependency link
- **WHEN** a dependency appears in revision metadata
- **THEN** its link identifies immutable revision metadata

### Requirement: Artifact navigation links
Every artifact descriptor MUST link to `self`, `content`, and logical `history`. Release-scoped schema descriptors MUST add `contexts`, `package`, `sourceMappings`, and `stores`. Release-scoped source-mapping descriptors MUST use direct mapping-identity `self` and `package` links, including generic artifact responses. Immutable revision metadata MUST omit release-dependent relationships.

#### Scenario: Common links
- **WHEN** any artifact descriptor is returned
- **THEN** clients can navigate to metadata, exact content, and logical history without constructing paths

#### Scenario: Schema links
- **WHEN** a release-scoped schema descriptor is returned
- **THEN** relationship links identify contexts, package, source mappings, and stores resources
- **AND** `sourceMappings` points to `/v1/releases/{schemaVersion}/source-mappings?sourceArtifactType={artifactType}`

#### Scenario: Source-mapping links
- **WHEN** a release-scoped source-mapping descriptor is returned
- **THEN** `self` identifies `/v1/releases/{schemaVersion}/source-mappings/{artifactType}`
- **AND** `package` identifies `/v1/releases/{schemaVersion}/source-mappings/{artifactType}/package`
- **AND** both links use the mapping's own logical type, not its source schema's type

#### Scenario: Generic artifact endpoint returns a source mapping
- **WHEN** a source mapping appears in a generic release artifact collection or selected-artifact response
- **THEN** its direct `self` and `package` links return that mapping and package as single objects

#### Scenario: Immutable schema descriptor
- **WHEN** immutable revision metadata represents a schema reused by several releases
- **THEN** it omits contexts, package, source mappings, and stores links because those relationships can differ by release

#### Scenario: Immutable source-mapping descriptor
- **WHEN** immutable revision metadata represents a source mapping reused by several releases
- **THEN** it omits the release-consistent package link
- **AND** its metadata and dependency links remain revision-addressed without a selected release

### Requirement: Release artifact collection
`GET /v1/releases/{schemaVersion}/artifacts` MUST return complete descriptors sorted by kind and artifact type. It MUST support exact `kind`, `artifactType`, `schemaClass`, and `dependsOnRevision` filters combined with logical AND.

#### Scenario: Unfiltered artifact list
- **WHEN** a client lists artifacts for an activated release
- **THEN** the API returns complete descriptors ordered by kind and artifact type

#### Scenario: Filters match one artifact
- **WHEN** valid filters match exactly one selected artifact
- **THEN** the API returns that one descriptor and no next cursor

#### Scenario: Well-formed artifact type has no match
- **WHEN** a well-formed `artifactType` filter matches no selected artifact
- **THEN** the API returns `200 OK` with an empty collection

#### Scenario: Schema class lacks schema kind
- **WHEN** `schemaClass` is present without `kind=schema`
- **THEN** the API returns `400 Bad Request` with code `invalid-filter-combination`

#### Scenario: Unsupported kind or schema class
- **WHEN** a filter names an unsupported artifact kind or schema class
- **THEN** the API returns `400 Bad Request` with code `unsupported-artifact-kind` or `unsupported-schema-class`

#### Scenario: Dependency filter uses an empty revision
- **WHEN** `dependsOnRevision` is empty or not a valid artifact revision
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Maximum-size page
- **WHEN** more than 1000 artifacts match and the client requests `limit=1000`
- **THEN** the API returns the first 1000 ordered descriptors and a next cursor

#### Scenario: Concurrent release activation
- **WHEN** a new release activates while a historical artifact collection is read
- **THEN** the response remains scoped to the explicitly requested release

### Requirement: Release-selected artifact descriptor
`GET /v1/releases/{schemaVersion}/artifacts/{kind}/{artifactType}` MUST resolve one logical identity through the selected manifest and return its complete release-scoped descriptor. Revision-bound values MUST match the artifact model and manifest entry.

#### Scenario: Artifact is selected
- **WHEN** the release selects the requested kind and artifact type
- **THEN** the API returns metadata that matches the manifest entry
- **AND** dependency links resolve inside the selected release

#### Scenario: Artifact is absent from the release
- **WHEN** the logical identity is valid but not selected by the release
- **THEN** the API returns `404 Not Found` with code `artifact-not-in-release`

#### Scenario: Artifact type is malformed
- **WHEN** the decoded artifact type is empty or violates its lexical form
- **THEN** the API returns `400 Bad Request` with code `invalid-request`

#### Scenario: Stored descriptor conflicts with manifest
- **WHEN** persisted descriptor metadata differs from the selected manifest entry
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: Immutable revision metadata
`GET /v1/artifacts/{artifactRevision}/metadata` MUST return the artifact-model revision-bound descriptor only when at least one activated release selects the revision. It MUST omit release-level associations, and its values and links remain independent of current state.

#### Scenario: Revision exists
- **WHEN** a client requests a stored immutable revision
- **THEN** the API returns its complete common descriptor with immutable metadata and content links
- **AND** it omits release-level context and storage associations

#### Scenario: Revision is unknown
- **WHEN** the revision does not exist or is selected only by inactive releases
- **THEN** the API returns `404 Not Found` with code `artifact-not-found`

#### Scenario: Revision is dot segment
- **WHEN** the revision is `.` or `..` after decoding
- **THEN** the API returns `400 Bad Request` with code `invalid-request`

#### Scenario: Revision appears in several releases
- **WHEN** concurrent callers request metadata for a revision reused by several releases
- **THEN** they receive the same immutable descriptor without a mutable release association

### Requirement: Exact artifact byte retrieval
`GET /v1/artifacts/{artifactRevision}` and `GET /v1/artifacts/{artifactRevision}/resources/{resourceName}` MUST return exact stored bytes only for revisions selected by an activated release. They retain declared media type, revision, digest, size, and resource metadata without transcoding. Exact stored bytes MUST NOT exceed 16777216 bytes.

#### Scenario: Primary payload identity bytes
- **WHEN** a client retrieves an existing artifact payload with identity coding
- **THEN** the body equals the stored bytes
- **AND** `Artifact-Digest` and `Artifact-Revision` match the descriptor

#### Scenario: Additional resource gzip bytes
- **WHEN** a client retrieves an existing resource and gzip is selected
- **THEN** decompression yields the exact stored resource bytes
- **AND** `Resource-Name` and `Artifact-Digest` identify that resource

#### Scenario: Empty stored payload
- **WHEN** a valid descriptor declares a zero-size payload and the stored bytes are empty
- **THEN** the API returns `200 OK` with an empty body and matching digest

#### Scenario: Resource name is absent
- **WHEN** the revision exists but its resources do not contain the decoded name
- **THEN** the API returns `404 Not Found` with code `resource-not-found`

#### Scenario: Revision belongs only to an inactive release
- **WHEN** a payload or resource revision is selected only by inactive releases
- **THEN** the API returns `404 Not Found` with code `artifact-not-found`

#### Scenario: Stored size or digest mismatches
- **WHEN** stored bytes do not match their descriptor size or digest
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`
- **AND** it does not return corrupt bytes

#### Scenario: Concurrent byte requests
- **WHEN** concurrent callers retrieve the same payload while releases activate
- **THEN** every response uses the same immutable bytes, digest, and media type

#### Scenario: Exact byte boundary
- **WHEN** an activated payload or resource contains exactly 16777216 valid bytes
- **THEN** the API can return its complete representation

#### Scenario: Persisted bytes exceed the profile
- **WHEN** an activated payload or resource exceeds 16777216 bytes
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state` and no partial bytes

### Requirement: Canonical artifact resource path
`GET /v1/resources/{kind}/{artifactType}/{artifactRevision}` MUST return the same primary bytes as the revision endpoint only when all coordinates match and an activated release selects the revision. Registry-controlled canonical paths MUST remain available for the deployment lifetime.

#### Scenario: Coordinates match
- **WHEN** kind, artifact type, and revision identify one stored artifact
- **THEN** the API returns the same bytes and integrity headers as the revision payload endpoint

#### Scenario: Coordinate mismatch
- **WHEN** the revision exists but kind or artifact type differs
- **THEN** the API returns `404 Not Found` with code `artifact-not-found`

#### Scenario: Unsupported kind
- **WHEN** the path names an unsupported artifact kind
- **THEN** the API returns `400 Bad Request` with code `unsupported-artifact-kind`

#### Scenario: Coordinates identify inactive-only content
- **WHEN** the coordinates match a revision selected only by inactive releases
- **THEN** the API returns `404 Not Found` with code `artifact-not-found`

#### Scenario: Historical canonical path
- **WHEN** a newer release activates or the logical artifact retires
- **THEN** a canonical path for a previously activated revision continues to return the same bytes

### Requirement: Release-scoped URI resolution
`GET /v1/releases/{schemaVersion}/resolve?uri={uri}` MUST require exactly one non-empty `uri`, compare its decoded value exactly with the release catalog, and conditionally redirect to a server-owned relative immutable path. Each target path segment MUST be encoded exactly once. The redirect ETag MUST cover the catalog entry and target.

#### Scenario: URI resolves to a payload
- **WHEN** the catalog maps the exact URI to a primary payload
- **THEN** the API returns `307 Temporary Redirect` to the immutable artifact path

#### Scenario: URI resolves to a resource
- **WHEN** the catalog maps the exact URI to an additional resource
- **THEN** the API returns `307 Temporary Redirect` to that immutable resource path

#### Scenario: Equivalent-looking URI differs
- **WHEN** a URI differs by case, Unicode normalization, path normalization, or another textual change
- **THEN** the API does not normalize it
- **AND** it returns `404 Not Found` with code `uri-not-in-release` when the exact key is absent

#### Scenario: URI is empty or omitted
- **WHEN** the required `uri` parameter is empty or absent
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: URI parameter is duplicated
- **WHEN** a request supplies more than one `uri` value
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Redirect validator matches
- **WHEN** `If-None-Match` matches the selected catalog mapping and redirect target
- **THEN** the API returns `304 Not Modified` instead of a redirect

#### Scenario: Concurrent current release change
- **WHEN** the current release changes while a historical release-scoped URI is resolved
- **THEN** the selected catalog and target remain those of the requested historical release

#### Scenario: Catalog key contains redirect syntax
- **WHEN** a catalog URI contains control characters, an authority, or path syntax
- **THEN** it is used only as an exact lookup key and never copied into `Location`

#### Scenario: Resource target needs encoding
- **WHEN** a resolved resource name contains an allowed character requiring path encoding
- **THEN** `Location` contains one server-owned relative path with each segment encoded exactly once

### Requirement: Logical artifact history
`GET /v1/artifact-kinds/{kind}/{artifactType}/history` MUST list every activated selection newest first with pagination and no filters. Each item MUST contain `schemaVersion`, `artifactRevision`, `createdUnderSchemaVersion`, a release-selected descriptor link, and immutable metadata link.

#### Scenario: Revision is reused
- **WHEN** several activated releases select the same artifact revision
- **THEN** history contains one item for each release selection

#### Scenario: Artifact was retired
- **WHEN** no current release selects a previously published logical artifact
- **THEN** its activated selection history remains queryable

#### Scenario: Logical artifact never existed
- **WHEN** no activated release selected the requested kind and artifact type
- **THEN** the API returns `404 Not Found` with code `logical-artifact-not-found`

#### Scenario: Single-entry history
- **WHEN** exactly one activated release selected the logical artifact
- **THEN** the API returns one item and a null next cursor

#### Scenario: History item is returned
- **WHEN** one activated selection appears in history
- **THEN** the item links to both its release-selected descriptor and immutable revision metadata

#### Scenario: Unknown history filter
- **WHEN** a request supplies a history filter other than `limit` or `cursor`
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Concurrent activation during history paging
- **WHEN** a release selecting that logical artifact activates during pagination
- **THEN** the existing cursor retains its initial history snapshot
