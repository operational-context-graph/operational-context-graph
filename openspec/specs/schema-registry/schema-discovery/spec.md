# schema-registry/schema-discovery Specification

## Purpose

Let consumers retrieve release-consistent schemas, semantic contexts, source-mapping metadata, opaque program bytes, retrieval packages, and target-store assignments.

## Requirements

### Requirement: Release schema collection
`GET /v1/releases/{schemaVersion}/schemas` MUST list complete schema descriptors ordered by artifact type. It MUST support exact `schemaClass` and `dependsOnRevision` filters combined with logical AND.

#### Scenario: Schemas are listed
- **WHEN** a client lists schemas for an activated release
- **THEN** the API returns complete schema descriptors ordered by artifact type
- **AND** each descriptor links to its release-scoped relationships

#### Scenario: Supported class has no schemas
- **WHEN** a supported schema class matches no selected schema
- **THEN** the API returns `200 OK` with an empty collection

#### Scenario: Unsupported schema class
- **WHEN** `schemaClass` names an unregistered classification
- **THEN** the API returns `400 Bad Request` with code `unsupported-schema-class`

#### Scenario: Empty dependency filter
- **WHEN** `dependsOnRevision` is empty or malformed
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Maximum-size schema page
- **WHEN** more than 1000 schemas match and the client requests `limit=1000`
- **THEN** the API returns 1000 ordered items and a next cursor

#### Scenario: Concurrent release activation
- **WHEN** a new release activates during a release-scoped schema query
- **THEN** all returned descriptors and links remain scoped to the requested release

### Requirement: Release schema metadata and content
`GET /v1/releases/{schemaVersion}/schemas/{artifactType}` MUST return one selected schema descriptor and relationship links. `GET /v1/releases/{schemaVersion}/schemas/{artifactType}/content` MUST return its exact Draft 2020-12 `application/schema+json` bytes and integrity headers.

#### Scenario: Schema metadata exists
- **WHEN** the selected release contains the requested schema
- **THEN** the API returns its complete descriptor and links for content, contexts, package, source mappings, stores, and history
- **AND** `links.sourceMappings` targets `/v1/releases/{schemaVersion}/source-mappings?sourceArtifactType={artifactType}`

#### Scenario: Schema content exists
- **WHEN** a client requests content for a selected schema
- **THEN** the API returns exact bytes for the selected revision
- **AND** `Artifact-Revision`, `Artifact-Digest`, and `Selected-Schema-Version` match that selection

#### Scenario: Schema is absent
- **WHEN** the selected release does not contain the requested schema
- **THEN** metadata and content endpoints return `404 Not Found` with code `schema-not-in-release`

#### Scenario: Schema content has wrong media type
- **WHEN** persisted schema metadata declares a media type other than `application/schema+json`
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Schema content fails integrity validation
- **WHEN** stored schema bytes do not match the selected descriptor's size or digest
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state` before committing success headers

#### Scenario: Concurrent content requests
- **WHEN** concurrent callers retrieve a historical schema while another release activates
- **THEN** every response returns the historical release's selected immutable revision

### Requirement: Bound context discovery
`GET /v1/releases/{schemaVersion}/schemas/{artifactType}/contexts` MUST return non-paginated generated JSON with top-level `schemaVersion`, a schema reference, complete context descriptors in `items`, and `links`. Contexts sort by revision; a missing binding yields an empty array.

#### Scenario: Several contexts are bound
- **WHEN** a selected schema revision has several bound contexts
- **THEN** the API returns all context descriptors in ascending revision order

#### Scenario: No context is bound
- **WHEN** the selected schema has no context binding
- **THEN** the API returns `200 OK` with an empty `items` array

#### Scenario: Schema is not selected
- **WHEN** the release does not select the requested schema
- **THEN** the API returns `404 Not Found` with code `schema-not-in-release`

#### Scenario: Binding references a missing context
- **WHEN** stored binding data references a context revision absent from the selected release
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Concurrent context lookup
- **WHEN** concurrent clients read one immutable schema binding
- **THEN** they receive the same complete context set without duplicated entries

#### Scenario: Pagination parameter is supplied
- **WHEN** a contexts request contains `limit` or `cursor`
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

### Requirement: Schema package
`GET /v1/releases/{schemaVersion}/schemas/{artifactType}/package` MUST return `schemaVersion`, `schema`, `contexts`, and `links`. Schema and contexts contain complete `metadata` and parsed `document`; links contain `self` and exact schema content. Contexts sort by revision.

#### Scenario: Object schema and contexts
- **WHEN** a schema and its contexts contain JSON objects
- **THEN** the package embeds their parsed values with complete descriptors

#### Scenario: Boolean schema
- **WHEN** the selected JSON Schema payload is `true` or `false`
- **THEN** the package preserves that boolean value as `document`

#### Scenario: No contexts
- **WHEN** the selected schema has no bound contexts
- **THEN** the package returns an empty `contexts` array

#### Scenario: Invalid stored JSON
- **WHEN** a selected schema or context payload cannot be parsed as its required JSON representation
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`
- **AND** it returns no partial package

#### Scenario: Package schema is absent
- **WHEN** the release does not select the requested schema
- **THEN** the API returns `404 Not Found` with code `schema-not-in-release`

#### Scenario: Package representation is unacceptable
- **WHEN** `Accept` excludes `application/json`
- **THEN** the API returns `406 Not Acceptable` with code `not-acceptable`

### Requirement: Source mapping collection
`GET /v1/releases/{schemaVersion}/source-mappings` MUST paginate complete enriched mappings ordered by mapping `artifactType`. Exact `sourceArtifactType`, `targetArtifactType`, `engineLanguage`, and `executionProfile` filters MUST combine with AND. Schema filters MUST use resolved dependencies. A target filter MUST match any transformation and return each whole mapping once. Engine filters MUST compare publisher-declared metadata without implying execution support.

#### Scenario: Source filter resolves one mapping
- **WHEN** `sourceArtifactType` names a selected source schema with a mapping
- **THEN** the collection returns its complete enriched mapping with source, engine, optional condition, and all transformations

#### Scenario: Source filter resolves several mappings
- **WHEN** several selected mappings accept the same selected source schema revision
- **THEN** discovery returns all candidates in mapping-type order across every page
- **AND** it does not evaluate conditions or reject shared source schemas

#### Scenario: Existing source has no mapping
- **WHEN** the source schema exists but no mapping accepts it
- **THEN** the collection returns `200 OK` with an empty collection

#### Scenario: Source or target schema is unknown
- **WHEN** `sourceArtifactType` or `targetArtifactType` names a schema absent from the selected release
- **THEN** the API returns `404 Not Found` with code `schema-not-in-release`

#### Scenario: Empty engine filter
- **WHEN** `engineLanguage` or `executionProfile` is empty
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Unknown engine metadata filter
- **WHEN** a non-empty engine filter names a value unknown to the Registry
- **THEN** the API applies exact metadata matching and returns an empty collection when no descriptor matches

#### Scenario: Several transformations match the target filter
- **WHEN** several transformations in one mapping target the filtered schema
- **THEN** that mapping appears once with every transformation, including targets that did not match the filter

#### Scenario: Source record values could select different conditions
- **WHEN** candidate mappings have distinct or overlapping condition programs
- **THEN** the collection exposes all metadata matches without evaluating source-record values or selecting a winner

#### Scenario: Concurrent mapping collection requests
- **WHEN** concurrent callers query mappings in the same selected release
- **THEN** they observe the same resolved dependencies and program metadata

#### Scenario: Descriptor text and resolved dependency differ
- **WHEN** a filter value matches unvalidated descriptor text but not the resolved source or target dependency
- **THEN** that mapping does not match the schema filter

### Requirement: Enriched source-mapping representation
Every enriched mapping MUST contain selected `schemaVersion`, the complete common artifact descriptor, `sourceSchema`, `engine`, and `programs`. `programs` MUST contain optional `condition` and non-empty ordered `transformations`. The same model MUST serve direct metadata, both metadata collections, and package `mapping` fields. It MUST NOT expose top-level `targetSchema`, `cardinality`, or singular `program`.

#### Scenario: Complete enriched mapping
- **WHEN** a selected format-valid mapping resolves all dependencies and programs
- **THEN** every model occurrence includes the complete common descriptor, selected version, source, engine, and programs
- **AND** it includes creation version, target version, canonical URI, payload, resources, dependencies, extensions when present, and navigation links

#### Scenario: Program representation
- **WHEN** program metadata is returned
- **THEN** it contains exact name, role, media type, digest, size, and immutable retrieval link matching descriptor and manifest
- **AND** transformations also contain their own cardinality and resolved target schema

#### Scenario: Engine representation
- **WHEN** enriched mapping metadata is returned
- **THEN** `engine` contains the unchanged publisher-declared `language`, `languageVersion`, and `executionProfile`

#### Scenario: Representation does not certify execution support
- **WHEN** enriched mapping metadata is returned
- **THEN** the representation does not state that the Registry parsed, validated, compiled, executed, or supports the declared program language

#### Scenario: Reference differs from selected release
- **WHEN** a source or target revision is not selected by the requested release
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: Resolved mapping schema references
`sourceSchema` and each transformation's `targetSchema` MUST contain `artifactType`, exact `artifactRevision`, and a release-scoped `content` link. Every reference MUST match the selected release and exact mapping dependencies. The common descriptor's `targetSchemaVersion` MUST identify the canonical release targeted by all transformations.

#### Scenario: Distinct source and mapping identities
- **WHEN** a mapping has a different logical type from its source schema
- **THEN** `sourceSchema.artifactType` identifies the schema while the common descriptor identifies the mapping

#### Scenario: Several transformation targets
- **WHEN** one mapping targets entity and edge schemas
- **THEN** each transformation contains its own exact target reference and requested-release content link

#### Scenario: Unresolved target in a later transformation
- **WHEN** any transformation target disagrees with dependencies, target version, or selected release
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: Enriched program resource metadata
Every condition and transformation MUST contain `name`, `role`, `mediaType`, `digest`, `size`, and `href`. All six fields MUST match its common-descriptor resource entry. `name` and `digest` MUST equal stored `programRef` and `programDigest`. Each transformation MUST add `cardinality` and resolved `targetSchema`. The array MUST preserve descriptor order.

#### Scenario: Condition is present
- **WHEN** the descriptor contains a valid condition
- **THEN** `programs.condition` contains all six matching resource descriptor fields

#### Scenario: Condition is absent
- **WHEN** the descriptor omits a condition
- **THEN** the enriched model omits `programs.condition` rather than returning null or a synthetic program

#### Scenario: Transformations share program bytes
- **WHEN** several transformations reference the same resource
- **THEN** all transformation entries remain present in descriptor order with their own cardinality and target
- **AND** each uses the same immutable resource link and integrity metadata

#### Scenario: Program metadata disagrees
- **WHEN** any condition or transformation disagrees with its descriptor or resource metadata
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: Direct source mapping metadata
`GET /v1/releases/{schemaVersion}/source-mappings/{artifactType}` MUST select a mapping by its own logical artifact type. It MUST return one complete enriched object without a collection envelope. The body MUST equal its corresponding item in either metadata collection for the same release. An absent mapping MUST return `404 artifact-not-in-release`.

#### Scenario: Mapping type differs from source type
- **WHEN** the requested mapping type is selected and differs from its source schema type
- **THEN** the endpoint returns that mapping, not a source-schema lookup or filtered collection

#### Scenario: Mapping is absent
- **WHEN** the release does not select the requested mapping logical type
- **THEN** the endpoint returns `404 Not Found` with code `artifact-not-in-release`

#### Scenario: Direct and collection models agree
- **WHEN** a client retrieves a mapping directly and through either metadata collection in one selected release
- **THEN** the direct body equals the corresponding item, including selected version and all descriptor fields

### Requirement: Source-schema mapping metadata collection
`GET /v1/releases/{schemaVersion}/schemas/{artifactType}/source-mappings` MUST list complete enriched mappings for the exact selected source schema revision. It MUST use the common paginated envelope and ascending mapping `artifactType` order. Optional `sourceMappingArtifactType` MUST filter by mapping identity without changing the response shape.

#### Scenario: Several candidates share a source
- **WHEN** the selected source schema has several candidate mappings
- **THEN** the endpoint lists all candidates across pages without evaluating conditions

#### Scenario: One mapping matches the filter
- **WHEN** `sourceMappingArtifactType` identifies a candidate for the selected source revision
- **THEN** the response contains exactly one complete item and `nextCursor: null`
- **AND** it retains `schemaVersion`, `items`, `nextCursor`, and collection `links.self`

#### Scenario: Existing source has no matching candidates
- **WHEN** the source exists but has no candidates or the filter names an unknown well-formed mapping type
- **THEN** the endpoint returns `200 OK`, empty `items`, and `nextCursor: null`

#### Scenario: Filter names a mapping for another source
- **WHEN** the filtered mapping is selected but accepts another source schema
- **THEN** the response contains no items rather than returning the unrelated mapping

#### Scenario: Source schema is absent
- **WHEN** the release does not select the requested source schema
- **THEN** the endpoint returns `404 Not Found` with code `schema-not-in-release`

#### Scenario: Mapping filter is malformed
- **WHEN** `sourceMappingArtifactType` is empty, malformed, duplicated, or exceeds the logical-type limit
- **THEN** the endpoint returns `400 Bad Request` with code `invalid-query-parameter`

### Requirement: Source mapping navigation identity
Every release-scoped source-mapping descriptor MUST use direct mapping-identity `self` and `package` links. Every package MUST link to those resources through `links.self` and `links.mapping`. Its `links.descriptor` MUST retrieve exact descriptor bytes. Collection links MUST identify the requested collection, including filters and pagination. Revision metadata MUST remain release-independent without package links.

#### Scenario: Mapping appears through a nested collection or generic artifact resource
- **WHEN** any release-scoped representation contains a source-mapping descriptor
- **THEN** its `self` uses `/v1/releases/{schemaVersion}/source-mappings/{artifactType}`
- **AND** its `package` appends `/package`, using the mapping's own type and selected release

#### Scenario: Package appears in a collection
- **WHEN** a source-schema package collection contains a package
- **THEN** package `links.self` points to its direct package endpoint and `links.mapping` to its direct metadata endpoint
- **AND** the embedded mapping retains its direct `self` and `package` links

#### Scenario: Filtered collection self link
- **WHEN** a filtered metadata or package collection returns a page
- **THEN** collection `links.self` identifies the effective collection request rather than an individual mapping

#### Scenario: Exact descriptor bytes remain available
- **WHEN** a package embeds parsed mapping metadata
- **THEN** `links.descriptor` identifies the mapping's exact immutable primary payload rather than reserialized metadata

### Requirement: Direct source mapping package
`GET /v1/releases/{schemaVersion}/source-mappings/{artifactType}/package` MUST return one shared package object for the mapping's own logical type. It MUST NOT return collection fields. Its body MUST equal the corresponding nested package-collection item. An absent mapping MUST return `404 artifact-not-in-release`. Its entity tag MUST identify the complete package.

#### Scenario: Direct package exists
- **WHEN** the release selects the requested source mapping
- **THEN** the endpoint returns its complete package with selected `schemaVersion` and no collection envelope

#### Scenario: Direct package mapping is absent
- **WHEN** the release does not select the requested mapping
- **THEN** the endpoint returns `404 Not Found` with code `artifact-not-in-release`

#### Scenario: Package models agree
- **WHEN** the same selected mapping is retrieved directly and through the nested package collection
- **THEN** the direct body equals the collection item, including embedded metadata and direct links

#### Scenario: Package representation is unacceptable
- **WHEN** `Accept` excludes `application/json`
- **THEN** the API returns `406 Not Acceptable` with code `not-acceptable`

### Requirement: Source-schema mapping package collection
`GET /v1/releases/{schemaVersion}/schemas/{artifactType}/source-mappings/packages` MUST paginate shared packages for the exact selected source schema revision. It MUST use the common envelope and order by `mapping.artifactType`. Its `sourceMappingArtifactType` filter, empty-result behavior, and source-schema errors MUST equal the nested metadata collection's rules.

#### Scenario: Candidate packages are listed
- **WHEN** the selected source schema has several candidate mappings
- **THEN** the client can retrieve every candidate package by following pages without Registry condition evaluation

#### Scenario: One package matches the filter
- **WHEN** `sourceMappingArtifactType` identifies a candidate for the selected source revision
- **THEN** the response contains exactly one complete package item and `nextCursor: null`

#### Scenario: No package matches
- **WHEN** the source exists but no candidate matches, including a mapping selected for another source
- **THEN** the response is `200 OK` with empty `items` and `nextCursor: null`

#### Scenario: Source schema is absent for collection
- **WHEN** the selected release does not contain the requested source schema
- **THEN** the endpoint returns `404 Not Found` with code `schema-not-in-release`

#### Scenario: Package collection filter is invalid
- **WHEN** `sourceMappingArtifactType` is empty, malformed, duplicated, or oversized
- **THEN** the endpoint returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: One-item and maximum-size pages
- **WHEN** a client requests `limit=1` or `limit=1000` for valid selected data
- **THEN** the collection returns at most that many ordered packages with the correct continuation cursor

#### Scenario: Cursor moves between resources or filters
- **WHEN** a client reuses a cursor with another source schema, release, mapping filter, or metadata-versus-package resource
- **THEN** the endpoint returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Concurrent candidate package requests
- **WHEN** concurrent callers retrieve pages while the current release changes
- **THEN** each request uses one snapshot and every cursor retains its selected immutable release

#### Scenario: Package collection representation is unacceptable
- **WHEN** `Accept` excludes `application/json`
- **THEN** the endpoint returns `406 Not Acceptable` with code `not-acceptable`

### Requirement: Shared source mapping package model
Every source-mapping package MUST contain `schemaVersion`, `mapping`, `schemas`, `targetStores`, `programs`, and `links`. `mapping` MUST use the complete enriched model. All components MUST resolve from the selected release and exact mapping dependencies. A listed package's `schemaVersion` MUST equal its collection's version. Packages MUST NOT claim executability.

#### Scenario: Complete multi-target package
- **WHEN** one mapping contains a condition and entity and edge transformations
- **THEN** the package includes complete mapping metadata, all schema documents, every referenced program, and all target stores

#### Scenario: Abbreviated metadata would omit common fields
- **WHEN** the API assembles a package from valid stored data
- **THEN** it includes complete mapping and schema descriptors rather than reproducing abbreviated design examples

#### Scenario: Concurrent release change during assembly
- **WHEN** another release becomes current during package assembly
- **THEN** every schema, resource, reference, and store remains scoped to the explicitly selected release

### Requirement: Package schema set and ordering
`schemas` MUST contain the source and every distinct transformation target revision once. Each item MUST contain complete common artifact `metadata` and parsed JSON Schema `document`. The source MUST appear first, followed by remaining targets sorted by `artifactType`, then `artifactRevision`. Each revision MUST match mapping references and the selected release.

#### Scenario: Distinct target schemas
- **WHEN** transformations target several canonical schemas
- **THEN** the package contains the source first and every distinct target in the required order

#### Scenario: Repeated transformation target
- **WHEN** several transformations reference the same target revision
- **THEN** the package includes that schema once while preserving every transformation in `mapping.programs`

#### Scenario: Boolean source or target schema
- **WHEN** any required schema payload is a valid boolean JSON Schema
- **THEN** its `document` preserves the boolean value

#### Scenario: Invalid or mismatched schema
- **WHEN** any required schema is missing, invalid, corrupt, or inconsistent with a mapping reference
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state` and no partial package

### Requirement: Package program bytes and ordering
`programs` MUST contain each referenced resource once, sorted by `name`. Each item MUST contain `name`, `role`, `mediaType`, `digest`, `size`, and `content`. Content MUST encode the exact bytes with RFC 4648 section 4 Base64, canonical padding, and no whitespace. Metadata MUST match the immutable resource and decoded bytes. The API MUST NOT interpret program syntax or semantics.

#### Scenario: All referenced programs are embedded
- **WHEN** a mapping has a condition and several transformation resources
- **THEN** the package includes each resource once with all integrity metadata and exact Base64 bytes

#### Scenario: Shared program resource
- **WHEN** several program entries reference one resource
- **THEN** the byte array includes that resource once while every transformation retains its own target and cardinality
- **AND** an optional condition reference retains its condition role without transformation-only fields

#### Scenario: No condition program
- **WHEN** the mapping omits a condition
- **THEN** the package adds no condition byte item

#### Scenario: Empty opaque program bytes
- **WHEN** a valid referenced program has zero bytes
- **THEN** its content is an empty Base64 string with matching zero size and digest

#### Scenario: Opaque binary program
- **WHEN** a resource contains arbitrary bytes and a valid publisher-declared media type
- **THEN** decoding its package content reproduces those bytes without any parser, compiler, or executor invocation

#### Scenario: Condition or transformation bytes are corrupt
- **WHEN** any referenced program's name, role, media type, size, digest, or bytes disagree
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: Package target store union
`targetStores` MUST contain the distinct union of storage identifiers for every transformation target in the selected release. It MUST sort ascending. If any target lacks its required storage entry, the API MUST return `500 inconsistent-registry-state` without a partial package or collection page.

#### Scenario: Targets share a store
- **WHEN** several targets use the same registered store
- **THEN** `targetStores` contains that identifier once

#### Scenario: Targets use different stores
- **WHEN** target schemas have different valid storage assignments
- **THEN** `targetStores` contains their complete sorted union

#### Scenario: A later target lacks storage
- **WHEN** one target has valid placement but another target lacks its required storage entry
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`
- **AND** it returns no earlier package or partial collection page

### Requirement: Atomic package representations
Any dependency, integrity, timeout, or serialization failure MUST return one error before success commitment. The entity tag MUST identify the complete selected object or page.

#### Scenario: Complete package or page is assembled
- **WHEN** every dependency resolves and the selected object or page passes integrity checks and serialization
- **THEN** the API returns the complete representation with an entity tag covering all represented fields

#### Scenario: Later package fails integrity checks
- **WHEN** an earlier package is valid but a later package contains corrupt program bytes
- **THEN** the API returns one `inconsistent-registry-state` error without a partial page

#### Scenario: Dependency query times out
- **WHEN** any mapping, program, schema, or store query fails or times out while assembling an object or page
- **THEN** the API returns one classified error before success headers and no partial representation

#### Scenario: Package or pagination data changes
- **WHEN** any represented program, schema, mapping field, link, or pagination field changes
- **THEN** the object or page receives an entity tag for its complete new representation

### Requirement: Schema store lookup
`GET /v1/releases/{schemaVersion}/schemas/{artifactType}/stores` MUST return `schemaVersion`, a schema reference with artifact type, revision, and class, sorted `stores`, and links named `self` and `schema`. It MUST NOT expose physical deployment details.

#### Scenario: Canonical schema has stores
- **WHEN** a selected canonical schema has one or more storage assignments
- **THEN** the API returns those registered store identifiers in ascending order

#### Scenario: Source-record schema has no stores
- **WHEN** the selected schema has class `source-record`
- **THEN** the API returns `200 OK` with an empty `stores` array

#### Scenario: Canonical schema has no stores
- **WHEN** a selected canonical schema lacks a required storage assignment
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

#### Scenario: Schema is absent
- **WHEN** the release does not select the requested schema
- **THEN** the API returns `404 Not Found` with code `schema-not-in-release`

#### Scenario: Concurrent store lookups
- **WHEN** concurrent callers read the same release-level storage assignment
- **THEN** they receive the same ordered logical identifiers without deployment details
