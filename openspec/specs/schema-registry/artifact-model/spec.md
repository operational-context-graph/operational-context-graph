# schema-registry/artifact-model Specification

## Purpose

Define the shared identity, versioning, immutability, payload, resource, and dependency rules for every artifact governed by the Schema Registry.

## Requirements

### Requirement: Distinct version identifiers
The Schema Registry MUST distinguish API versions, schema versions, artifact revisions, and content digests. It MUST NOT use any one identifier as a substitute for another.

#### Scenario: Complete identity set
- **WHEN** a client inspects an artifact selected by a release
- **THEN** the API version, schema version, artifact revision, and content digest retain distinct values and meanings

#### Scenario: Same revision appears in several releases
- **WHEN** several schema versions select one artifact revision
- **THEN** the revision and content digest remain unchanged while each release selection remains separately identifiable

#### Scenario: Digest is used as approval metadata
- **WHEN** a producer attempts to infer publication approval, compatibility intent, or publication time from a content digest
- **THEN** the Registry rejects that interpretation because the digest identifies bytes only

### Requirement: Schema version semantics
A schema version MUST use `MAJOR.MINOR.PATCH` without leading zeroes, prerelease identifiers, or build metadata. Each published version MUST resolve to exactly one immutable release manifest, including rollback releases.

#### Scenario: Valid published version
- **WHEN** a release uses `2.4.0`
- **THEN** the version is accepted and resolves to one immutable manifest

#### Scenario: Invalid published version
- **WHEN** a release uses an empty version, leading zero, missing segment, prerelease suffix, build metadata, or numeric overflow
- **THEN** validation rejects the release

#### Scenario: Version reassignment
- **WHEN** a schema version already identifies one manifest and another manifest claims that version
- **THEN** validation rejects the second manifest

#### Scenario: Rollback release
- **WHEN** a release restores earlier artifact revisions
- **THEN** it uses a new schema version and remains a new immutable release

### Requirement: Logical artifact identity
Every artifact MUST have a case-sensitive logical type unique within its kind. The complete logical identity is `(kind, artifactType)`. Under the Registry acceptance profile, logical types MUST NOT exceed 255 UTF-8 bytes. A retired logical identity MUST NOT be reused, including for the same concept.

#### Scenario: Same type in different kinds
- **WHEN** `(schema, device)` and `(context, device)` occur
- **THEN** they identify distinct logical artifacts

#### Scenario: Duplicate identity in one release
- **WHEN** two selected artifacts have the same kind and artifact type
- **THEN** validation rejects the release

#### Scenario: Invalid logical type
- **WHEN** an artifact type is empty, exceeds 255 UTF-8 bytes, or does not match `[a-z0-9]+(?:-[a-z0-9]+)*`
- **THEN** validation rejects the artifact

#### Scenario: Retired type is reused
- **WHEN** any concept claims a previously retired logical identity
- **THEN** validation rejects the reuse

#### Scenario: Retired type is revived for the same concept
- **WHEN** a producer attempts to revive a retired logical identity with new or earlier content for the original concept
- **THEN** validation rejects the reuse

### Requirement: Immutable artifact revision
An artifact revision MUST bind its kind, logical type, classification, target schema version, canonical URI, creation version, payload media type and bytes, resources, dependencies, and artifact-entry extensions. Every reuse MUST preserve those values. Bundle paths are release packaging metadata and are not revision-bound.

#### Scenario: Revision is reused unchanged
- **WHEN** a later release selects an existing revision with identical bound metadata and bytes
- **THEN** validation accepts the reuse and preserves its original creation version

#### Scenario: Revision metadata changes
- **WHEN** a reused revision changes any bound field, resource, dependency, media type, or byte
- **THEN** validation rejects the release

#### Scenario: Historical revision changes logical type
- **WHEN** a candidate assigns a historical revision to another logical type, even after removing its original selection
- **THEN** validation rejects the rebinding before treating it as a new artifact

#### Scenario: Historical revision changes kind
- **WHEN** a candidate assigns a historical schema revision to a context or source-mapping artifact
- **THEN** validation rejects the changed kind regardless of the candidate's other selections

#### Scenario: Bundle path changes only
- **WHEN** a later release reuses an identical revision but packages its bound bytes at another valid unique bundle path
- **THEN** revision validation accepts the reuse

#### Scenario: Opaque revision
- **WHEN** an artifact revision uses one or more RFC 3986 unreserved characters and is not `.` or `..`
- **THEN** consumers treat the value as opaque and do not derive time or ordering from it

#### Scenario: Invalid revision
- **WHEN** a revision is empty, exceeds 255 UTF-8 bytes, contains a reserved character, or equals `.` or `..`
- **THEN** Registry acceptance rejects the artifact, with length enforced as a profile restriction

#### Scenario: Entry extensions change on reuse
- **WHEN** a reused revision changes its artifact-entry extensions
- **THEN** validation rejects the release

#### Scenario: Multi-program mapping revision is reused
- **WHEN** releases reuse a mapping descriptor with a condition and several transformation resources
- **THEN** every program's name, role, media type, exact bytes, and dependencies retain their revision-bound values

#### Scenario: One program changes on reuse
- **WHEN** a reused mapping revision changes only its condition or one transformation resource
- **THEN** validation rejects the reuse even when all other resources and schema dependencies remain identical

### Requirement: Registered artifact kinds and schema classifications
Manifest format `0.1.0` MUST accept only the registered kinds `schema`, `context`, and `source-mapping`. A schema artifact MUST declare one registered classification, initially `entity-type`, `identifier-type`, `edge-type`, or `source-record`.

#### Scenario: Registered kind and class
- **WHEN** a schema declares `entity-type`
- **THEN** validation accepts the kind and classification

#### Scenario: Schema lacks a classification
- **WHEN** a schema artifact omits `schemaClass`
- **THEN** validation rejects the artifact

#### Scenario: Non-schema declares a classification
- **WHEN** a context or source mapping declares `schemaClass`
- **THEN** validation rejects the artifact

#### Scenario: Unknown classification
- **WHEN** a consumer encounters an unregistered schema classification
- **THEN** it treats the value as unsupported rather than assigning known semantics

#### Scenario: Unknown artifact kind
- **WHEN** an artifact in a format `0.1.0` manifest declares a kind other than `schema`, `context`, or `source-mapping`
- **THEN** format validation rejects the artifact

### Requirement: JSON Schema artifact format
A schema payload MUST be a JSON Schema Draft 2020-12 document and MUST use `application/schema+json`. An object-form schema SHOULD use an absolute immutable `$id` for its artifact revision. One `$id` MUST NOT identify different content.

#### Scenario: Object-form schema
- **WHEN** a payload is a valid Draft 2020-12 JSON object with an immutable absolute `$id`
- **THEN** validation accepts it as a schema artifact

#### Scenario: Boolean schema
- **WHEN** a payload is the valid Draft 2020-12 value `true` or `false`
- **THEN** validation accepts and preserves the boolean value

#### Scenario: Wrong media type
- **WHEN** a schema payload uses a media type other than `application/schema+json`
- **THEN** validation rejects the artifact

#### Scenario: Invalid JSON Schema
- **WHEN** a schema payload is invalid JSON or violates Draft 2020-12
- **THEN** validation rejects the artifact

#### Scenario: Schema identifier is reassigned
- **WHEN** an object-form schema reuses a historical `$id` for different bytes or another revision
- **THEN** validation rejects the artifact

### Requirement: JSON-LD context artifact format
A context payload MUST be a valid JSON-LD context document. It MUST use `application/ld+json;profile="http://www.w3.org/ns/json-ld#context"`. Its externally expressed context IRIs MUST be represented in the release URI catalog.

#### Scenario: Valid context
- **WHEN** a context payload contains a valid JSON-LD `@context`
- **THEN** validation accepts the context artifact

#### Scenario: Invalid context
- **WHEN** a context payload is empty, invalid JSON, or not a valid JSON-LD context document
- **THEN** validation rejects the artifact

#### Scenario: Context media type differs
- **WHEN** a context payload uses another media type or profile
- **THEN** validation rejects the artifact

#### Scenario: Context IRI is absent from the catalog
- **WHEN** an externally expressed context IRI is not represented by a release URI entry
- **THEN** validation rejects the release closure

### Requirement: Strict JSON artifact parsing
Every JSON artifact payload MUST be valid UTF-8 and satisfy RFC 7493 I-JSON. Parsing MUST reject duplicate object member names before semantic validation.

#### Scenario: Valid I-JSON artifact
- **WHEN** a schema or context payload is valid UTF-8 I-JSON without duplicate members
- **THEN** structural parsing can proceed to artifact-specific validation

#### Scenario: Duplicate object member
- **WHEN** a JSON artifact contains the same object member name more than once
- **THEN** parsing rejects the artifact before selecting either value

#### Scenario: I-JSON violation
- **WHEN** a JSON artifact contains malformed UTF-8, an incompatible number, or another I-JSON violation
- **THEN** parsing rejects the artifact

### Requirement: Bounded artifact processing profile
The Registry acceptance profile MUST limit each payload and resource to 16777216 bytes. Parsed JSON MUST have at most 64 nested levels, 256 members per object, 10000 entries per array, and 1048576 UTF-8 bytes per string. Identifiers and media types MUST NOT exceed 255 UTF-8 bytes. URIs and IRIs MUST NOT exceed 8192 UTF-8 bytes. These limits MUST remain separate from general format validity.

#### Scenario: Exact byte limit
- **WHEN** a payload or resource contains exactly 16777216 bytes and satisfies every other rule
- **THEN** size validation accepts it

#### Scenario: Exact byte limit is exceeded
- **WHEN** a payload or resource contains more than 16777216 bytes
- **THEN** validation rejects it before persistence

#### Scenario: JSON structural limit
- **WHEN** parsed JSON exceeds a nesting, object-member, array-entry, string, identifier, media-type, URI, or IRI limit
- **THEN** validation rejects it before standards-specific processing

#### Scenario: JSON structural boundary
- **WHEN** parsed JSON equals every applicable structural limit and satisfies every semantic rule
- **THEN** validation accepts those boundary values

#### Scenario: Format-valid content exceeds the acceptance profile
- **WHEN** content satisfies general format constraints but exceeds a Registry processing limit
- **THEN** Registry acceptance rejects it without declaring the general format's numeric range invalid

### Requirement: Content digest and size
Registry JSON metadata MUST represent a SHA-256 digest as `sha-256:` plus 64 lowercase hexadecimal characters. Every descriptor size MUST equal the exact byte count and be from 0 through 9007199254740991.

#### Scenario: Empty content
- **WHEN** an artifact resource has zero bytes and the digest matches the empty byte sequence
- **THEN** validation accepts size zero

#### Scenario: Digest mismatch
- **WHEN** descriptor bytes do not match the declared digest
- **THEN** validation rejects the artifact

#### Scenario: Size mismatch
- **WHEN** the byte count differs from the declared size
- **THEN** validation rejects the artifact

#### Scenario: Invalid digest or size
- **WHEN** a digest uses uppercase, another prefix, too few digits, or a size is negative or above 9007199254740991
- **THEN** validation rejects the descriptor

### Requirement: Primary payload descriptor
Every artifact MUST contain one primary payload descriptor with non-empty `mediaType`, `digest`, `size`, and `bundlePath`. The path MUST be unique within the release and identify those exact bytes in an offline bundle.

#### Scenario: Valid payload descriptor
- **WHEN** all required fields describe the exact payload bytes and a unique relative bundle path
- **THEN** validation accepts the descriptor

#### Scenario: Missing field
- **WHEN** a payload descriptor omits a required field or uses an empty media type or path
- **THEN** validation rejects the descriptor

#### Scenario: Invalid bundle path
- **WHEN** a path starts with `/`, contains an empty segment, uses a non-`/` separator, or contains `.` or `..` segments
- **THEN** validation rejects the descriptor

#### Scenario: Duplicate bundle path
- **WHEN** two descriptors in one release use the same bundle path
- **THEN** validation rejects the release

#### Scenario: Payload and resource paths collide
- **WHEN** one payload and any resource share a bundle path, including across different artifacts
- **THEN** validation rejects the entire release

#### Scenario: Resource paths collide across artifacts
- **WHEN** resources owned by different revisions use the same bundle path
- **THEN** validation rejects the release despite their distinct resource names and owners

### Requirement: Additional resource descriptor
An additional resource MUST contain byte descriptor fields plus nonempty `name` and registered `role`. The role MUST match `[a-z0-9]+(?:-[a-z0-9]+)*`. The name MUST be unique within its revision. Consumers MUST treat names as exact manifest-local identifiers, not relative paths. Additional character and length restrictions MUST be identified as Registry acceptance-profile rules.

#### Scenario: Valid resource
- **WHEN** a resource has a unique name, registered role, valid byte descriptor, and matching bytes
- **THEN** validation accepts the resource

#### Scenario: Duplicate resource name
- **WHEN** two resources in one revision use the same name
- **THEN** validation rejects the artifact

#### Scenario: Several resources share the program role
- **WHEN** distinct referenced resources in one source mapping all use role `program`
- **THEN** resource validation accepts their unique names without imposing uniqueness on the role

#### Scenario: Several entries reference one resource
- **WHEN** a condition or several transformations reference the same immutable resource
- **THEN** the artifact contains that named resource once rather than duplicating its descriptor or bytes

#### Scenario: Empty resource set
- **WHEN** an artifact kind requires no additional resources
- **THEN** it uses an empty resources array

#### Scenario: Resource name is path-normalized
- **WHEN** a consumer retrieves a named resource
- **THEN** it compares the decoded name exactly and does not resolve it against another URI

#### Scenario: Resource role is malformed
- **WHEN** a resource role is empty, uppercase, or violates `[a-z0-9]+(?:-[a-z0-9]+)*`
- **THEN** validation rejects the resource

### Requirement: Registry resource-name acceptance profile
Registry acceptance MUST restrict resource names to RFC 3986 unreserved characters and 255 UTF-8 bytes. Names MUST NOT equal `.` or `..`. These restrictions MUST NOT redefine the general manifest format's resource-name syntax.

#### Scenario: Profile-safe resource name
- **WHEN** a unique resource name uses unreserved characters and satisfies the length and dot-segment restrictions
- **THEN** Registry acceptance permits the name

#### Scenario: Unsafe resource name
- **WHEN** a resource name contains reserved characters, exceeds 255 UTF-8 bytes, or equals `.` or `..`
- **THEN** Registry acceptance rejects the resource without interpreting its name as a path

#### Scenario: Resource-name boundary
- **WHEN** a valid resource name contains exactly 255 unreserved ASCII characters
- **THEN** Registry acceptance permits it and rejects an otherwise identical 256-character name

### Requirement: Canonical artifact URI
Every artifact revision MUST have one unique absolute immutable canonical URI identifying its exact primary payload. Another revision MUST NOT reuse that URI. General manifest format validity MUST NOT depend on the Registry origin or API route shape. Registry-controlled canonical URIs MUST remain available for the deployment lifetime.

#### Scenario: Unique immutable URI
- **WHEN** a canonical URI identifies exactly one revision payload
- **THEN** validation accepts it

#### Scenario: Mutable alias
- **WHEN** a canonical URI contains a `current` alias or can resolve to changing content
- **THEN** validation rejects it

#### Scenario: Historical URI collision
- **WHEN** another revision already owns the canonical URI
- **THEN** validation rejects the new assignment

#### Scenario: Registry-controlled URI remains available
- **WHEN** a newer release activates or the logical artifact retires
- **THEN** every published canonical URI controlled by the Registry continues to return its immutable payload

### Requirement: Registry canonical-URI acceptance profile
Registry acceptance MUST require the configured origin and exact `/v1/resources/{kind}/{artifactType}/{artifactRevision}` path. Each coordinate MUST be encoded once. The Registry-owned HTTP route MUST remain distinct from the general format's permitted canonical URI shapes.

#### Scenario: Registry canonical URI
- **WHEN** the URI uses the configured origin and exact matching coordinates
- **THEN** Registry acceptance permits it

#### Scenario: External canonical origin
- **WHEN** a canonical URI uses an origin other than the configured Registry origin
- **THEN** Registry acceptance rejects it independently of general format URI validity

#### Scenario: Canonical path coordinates differ
- **WHEN** the canonical path does not exactly encode the artifact kind, type, and revision once
- **THEN** Registry acceptance rejects the URI

### Requirement: Registry document-URI acceptance profile
Registry acceptance MUST reject nonempty query or fragment components in format-schema, repository, canonical, catalog, and URI-change identifiers. It MUST preserve accepted URI and IRI strings exactly. These restrictions MUST remain separate from general absolute-URI syntax and MUST NOT enable external retrieval.

#### Scenario: Absolute query-free identifier
- **WHEN** an absolute identifier has no query or fragment and satisfies its field's remaining rules
- **THEN** Registry acceptance permits its exact string value

#### Scenario: Query or fragment identifier
- **WHEN** a document identifier contains a nonempty query or fragment
- **THEN** Registry acceptance rejects it without claiming that every such identifier violates general URI syntax

#### Scenario: Empty or relative identifier
- **WHEN** a required document identifier is empty or relative
- **THEN** both format validation and Registry acceptance reject it without external retrieval

### Requirement: Artifact dependencies
Each dependency MUST identify a selected target by kind, artifact type, and exact revision. Dependencies MUST include every external reference affecting validation, expansion, or mapping and MUST exclude duplicate and payload-internal references.

#### Scenario: Complete dependency closure
- **WHEN** every external runtime reference resolves to an exact selected artifact or owned resource
- **THEN** validation accepts the dependency closure

#### Scenario: Missing dependency target
- **WHEN** a dependency target is absent or selected at another revision
- **THEN** validation rejects the release

#### Scenario: Resolvable schema reference lacks its dependency
- **WHEN** a schema reference resolves through the catalog to another artifact but lacks the exact declared dependency
- **THEN** validation rejects the release despite successful document resolution

#### Scenario: Context reference lacks its dependency
- **WHEN** a JSON-LD context uses another selected artifact without declaring its exact dependency
- **THEN** validation rejects the incomplete dependency metadata

#### Scenario: Payload-internal reference
- **WHEN** a reference resolves inside the same payload without crossing an artifact boundary
- **THEN** it requires no artifact dependency entry

#### Scenario: Duplicate dependency
- **WHEN** one artifact declares the same dependency more than once
- **THEN** validation rejects the artifact

#### Scenario: Transformations share a target dependency
- **WHEN** several transformations target the same selected schema revision
- **THEN** one exact dependency represents all references to that schema revision

#### Scenario: Mapping has several target dependencies
- **WHEN** a source mapping targets entity, identifier, and edge schemas
- **THEN** dependencies include the source and every distinct target revision without an exactly-two-dependencies restriction

#### Scenario: Hidden network dependency
- **WHEN** artifact interpretation requires an external reference not represented by a selected artifact, resource, dependency, or URI entry
- **THEN** validation rejects the release closure

#### Scenario: Parser attempts external loading
- **WHEN** a JSON Schema or JSON-LD reference is not available from selected artifacts, owned resources, or the release URI catalog
- **THEN** validation fails closed without reading a network, file, environment, or authoring-repository resource

### Requirement: Concurrent immutable reads
Concurrent consumers MUST observe identical revision-bound metadata and bytes for the same artifact revision, independent of current release changes.

#### Scenario: Concurrent revision reads
- **WHEN** concurrent consumers read one revision while another release activates
- **THEN** every consumer observes identical bound metadata, resources, dependencies, and bytes

#### Scenario: Concurrent validation of one revision
- **WHEN** concurrent validation operations inspect the same immutable artifact
- **THEN** they reach the same result without modifying artifact state

#### Scenario: Stored revision conflict
- **WHEN** storage exposes two bound representations for one revision
- **THEN** consumers reject the state as inconsistent
