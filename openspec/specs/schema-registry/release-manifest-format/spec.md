# schema-registry/release-manifest-format Specification

## Purpose

Define Schema Release Manifest format 0.1.0 as the immutable, canonical, complete runtime closure for one published schema version.
The JSON Schema defines manifest structure; the requirements below supplement it with semantic, integrity, and Registry constraints.

Format references:

- Structure: `services/schema-registry/docs/specifications/schema-release-manifest-v0.1.0.json`.
- Format semantics: `services/schema-registry/docs/specifications/schema-release-manifest-v0.1.0.md`.

## Requirements

### Requirement: Manifest JSON Schema conformance
A release manifest MUST conform to `services/schema-registry/docs/specifications/schema-release-manifest-v0.1.0.json`.
Validators MUST enable `uri` and `iri` format assertions.

#### Scenario: Schema-conforming manifest
- **WHEN** a manifest satisfies the referenced JSON Schema
- **THEN** structural validation accepts it for supplemental validation

#### Scenario: Schema violation
- **WHEN** a manifest violates any assertion in the referenced JSON Schema
- **THEN** structural validation rejects it before cross-field validation

#### Scenario: Structural validity is insufficient
- **WHEN** a manifest satisfies the JSON Schema but violates a supplemental requirement below
- **THEN** validation rejects the manifest

### Requirement: Manifest media type and schema identity
Version `0.1.0` MUST use media type `application/vnd.apeiro.ocg.schema-release-manifest.v1+json`.
`$schema` MUST identify an immutable JSON Schema implementing the declared format.
Consumers MAY accept newer minor or patch formats only when they implement every added field and rule.

#### Scenario: Supported declaration
- **WHEN** the manifest uses the required media type and identifies its immutable format schema
- **THEN** validation accepts the declaration

#### Scenario: Schema identity is invalid
- **WHEN** the schema URI identifies mutable content or a schema for another format
- **THEN** validation rejects the declaration

#### Scenario: Incorrect media type
- **WHEN** the manifest media type differs from the required media type
- **THEN** validation rejects the declaration

#### Scenario: Consumer does not fully implement a newer format
- **WHEN** a consumer encounters a newer minor or patch format without implementing its complete contract
- **THEN** the consumer rejects it

### Requirement: Complete unsharded runtime closure
Manifest version 0.1.0 MUST contain the complete runtime closure in one unsharded document.
Runtime interpretation MUST NOT require the authoring repository.

#### Scenario: Complete referenced closure
- **WHEN** every runtime reference resolves through selected artifacts, owned resources, dependencies, bindings, or catalogs
- **THEN** consumers can interpret the release without contacting the authoring repository

#### Scenario: Manifest is sharded
- **WHEN** version 0.1.0 requires another manifest shard to obtain release metadata
- **THEN** validation rejects the release

#### Scenario: Authoring repository dependency
- **WHEN** runtime interpretation requires reading files from the authoring repository
- **THEN** validation rejects the release closure

### Requirement: I-JSON parsing
The manifest MUST satisfy RFC 7493 Internet JSON (I-JSON), including extension values.
Parsing MUST reject duplicate member names before canonicalization.

#### Scenario: Valid I-JSON document
- **WHEN** the manifest bytes satisfy I-JSON
- **THEN** parsing accepts them for structural validation

#### Scenario: Duplicate JSON member
- **WHEN** any parsed object contains duplicate member names
- **THEN** parsing rejects the manifest before canonicalization

#### Scenario: I-JSON violation
- **WHEN** the document contains a non-I-JSON number, encoding, or incompatible value
- **THEN** validation rejects it

### Requirement: Extension ownership and semantics
Extension producers MUST control their reverse-domain namespaces.
Extensions MUST NOT change core semantics, whether attached to the manifest or an artifact entry.

#### Scenario: Valid extension
- **WHEN** a producer-controlled extension adds metadata without changing format-defined meanings
- **THEN** validation accepts and preserves it

#### Scenario: Uncontrolled extension namespace
- **WHEN** an extension name has valid syntax but its producer does not control the namespace
- **THEN** validation rejects the extension

#### Scenario: Extension changes core semantics
- **WHEN** a manifest or artifact extension overrides a format-defined meaning
- **THEN** validation rejects the manifest

### Requirement: Bounded manifest profile
The Registry acceptance profile MUST limit exact manifest bytes to 16777216 bytes and each format-defined array to 10000 entries.
Manifest JSON MUST satisfy the artifact model's bounded processing, naming, and URI profiles.
Profile constraints MUST remain distinct from general manifest format validity.

#### Scenario: Manifest boundary
- **WHEN** manifest bytes or collection counts reach their Registry limits while satisfying every other schema and supplemental constraint
- **THEN** profile validation accepts the boundary values

#### Scenario: Manifest bytes exceed the limit
- **WHEN** exact manifest bytes exceed 16777216 bytes
- **THEN** validation rejects the manifest before persistence

#### Scenario: Manifest collection exceeds the limit
- **WHEN** any format-defined array contains more than 10000 entries
- **THEN** validation rejects the manifest before cross-field validation

#### Scenario: Format-valid release exceeds the profile
- **WHEN** a manifest satisfies the general format but exceeds a Registry acceptance limit
- **THEN** Registry acceptance rejects it without changing the general format's permitted size range

#### Scenario: Format URI differs from the Registry route
- **WHEN** an immutable canonical URI satisfies the format but not the configured Registry origin or route
- **THEN** Registry-profile validation rejects it as outside the acceptance profile

### Requirement: Previous release binding
`previousRelease` MUST match the supplied publication history.
The first release MUST use null.
Later releases MUST bind their immediate predecessor's schema version and exact manifest digest, including operational rollback releases.

#### Scenario: Initial release
- **WHEN** no predecessor exists
- **THEN** `previousRelease` is null

#### Scenario: Later release
- **WHEN** a release follows an active predecessor
- **THEN** `previousRelease.schemaVersion` and `manifestDigest` identify that exact predecessor

#### Scenario: Wrong predecessor digest
- **WHEN** the version exists but its manifest digest differs
- **THEN** validation rejects the history link

#### Scenario: Predecessor disagrees with history
- **WHEN** a later release supplies null or identifies a release other than its immediate predecessor
- **THEN** validation rejects the history link

#### Scenario: Concurrent predecessor validation
- **WHEN** concurrent validators inspect identical immutable manifests against the same supplied predecessor history
- **THEN** they produce the same predecessor-binding result without changing release state

### Requirement: Release source provenance
`source` MUST identify the authoritative publication snapshot.
Publication validation MUST establish that the commit exists in the named repository and contains the release source.
Read-only Registry validation MUST NOT query the authoring repository.

#### Scenario: Authoritative source
- **WHEN** publication establishes that the named commit contains the release source in the authoritative repository
- **THEN** publication validation accepts the provenance

#### Scenario: Commit does not exist
- **WHEN** the named commit does not exist in the authoritative repository or does not contain the release source
- **THEN** publication validation rejects the candidate

#### Scenario: Offline provenance validation
- **WHEN** the Registry validates stored provenance without access to the authoring repository
- **THEN** it performs offline checks without claiming proof of repository contents

### Requirement: Artifact selection identity
Each `(kind, artifactType)` MUST select exactly one revision.
Every revision-bound value MUST match the immutable artifact model.
Consumers MUST reject unsupported schema classifications rather than infer their semantics.

#### Scenario: Consistent artifact selection
- **WHEN** logical selections are unique and all selected revisions preserve their bound metadata and supported classifications
- **THEN** validation accepts the artifact selection

#### Scenario: Unsupported schema classification
- **WHEN** a schema entry uses a structurally valid but unsupported classification
- **THEN** validation rejects the entry as unsupported

#### Scenario: Duplicate logical selection
- **WHEN** distinct artifact entries share kind and artifact type but select different revisions
- **THEN** validation rejects the manifest

#### Scenario: Reused revision changes extensions
- **WHEN** an artifact entry reuses a revision with different extensions
- **THEN** validation rejects the entry as an immutable-revision conflict

### Requirement: Creation version and revision reuse
`createdUnderSchemaVersion` MUST equal the earliest release selecting the exact revision and MUST remain unchanged on reuse.
Source-mapping target versions and dependencies MUST remain compatible with each reusing release.

#### Scenario: First selection
- **WHEN** a revision first appears in the containing release
- **THEN** creation version equals the containing schema version

#### Scenario: Later reuse
- **WHEN** a later release reuses an earlier revision
- **THEN** creation version remains the earliest selecting version

#### Scenario: Revision identity is rebound across history
- **WHEN** a candidate reuses a historical revision under another kind or logical type
- **THEN** validation rejects it regardless of whether the historical identity remains selected

#### Scenario: One reused transformation target changes
- **WHEN** a later release reuses a mapping revision but changes any selected transformation target revision
- **THEN** validation rejects reuse even if the remaining target dependencies are unchanged

#### Scenario: Incorrect creation version
- **WHEN** creation version is later than the earliest selection or does not exist in the history chain
- **THEN** validation rejects the manifest

### Requirement: Schema-context bindings
Binding references MUST resolve to selected schema and context revisions of the required kinds.
A schema revision MUST occur in at most one binding.
Context order MUST have no semantic meaning.

#### Scenario: Valid binding
- **WHEN** all revisions resolve to selected artifacts of the required kinds
- **THEN** validation accepts the binding

#### Scenario: Schema has no contexts
- **WHEN** no context applies to a selected schema
- **THEN** the manifest omits a binding for that schema

#### Scenario: Duplicate or wrong-kind revision
- **WHEN** distinct bindings share a schema revision or any referenced revision has the wrong kind or is absent
- **THEN** validation rejects the manifest

#### Scenario: Context is reused across schemas
- **WHEN** one selected context revision applies to several selected schema revisions
- **THEN** each schema binding may contain that context revision

### Requirement: URI and IRI catalog
Each catalog key MUST resolve to its exact selected payload or owned resource.
The catalog MUST cover every canonical URI, schema `$id`, context IRI, and external identifier required for release resolution.
An artifact's canonical URI MUST resolve to its primary payload.
Each URI or Internationalized Resource Identifier (IRI) key MUST have one target per release.
Historical immutable URI assignments MUST NOT change content.

#### Scenario: Payload mapping
- **WHEN** an entry omits `resource` and references a selected revision
- **THEN** it resolves to that artifact's primary payload

#### Scenario: Resource mapping
- **WHEN** an entry names a resource owned by the selected revision
- **THEN** it resolves to that exact additional resource

#### Scenario: Canonical URI targets the wrong content
- **WHEN** an artifact's canonical URI maps to another artifact or an additional resource
- **THEN** validation rejects the catalog mapping

#### Scenario: Named resource satisfies a schema reference
- **WHEN** a schema reference resolves through the catalog to a valid JSON Schema resource with matching bytes
- **THEN** offline validation uses that resource without requiring a primary-payload target or external fetch

#### Scenario: Named resource satisfies a context reference
- **WHEN** a JSON-LD context reference resolves through the catalog to an owned valid context resource
- **THEN** offline validation uses that exact resource without external retrieval

#### Scenario: Nested schema identifier lacks coverage
- **WHEN** a nested schema declares an externally resolvable `$id` absent from the catalog
- **THEN** validation rejects the release after resolving the identifier against its applicable base

#### Scenario: Context array reference lacks coverage
- **WHEN** a context array or nested context references an external document absent from the catalog
- **THEN** validation rejects the incomplete runtime closure

#### Scenario: Identifier maps to another document
- **WHEN** a catalog entry for a parsed document identifier targets another artifact or resource
- **THEN** validation rejects the ownership mismatch even when both targets are selected

#### Scenario: Missing closure entry
- **WHEN** an externally expressed required identifier has no catalog entry
- **THEN** validation rejects the release closure

#### Scenario: Conflicting catalog targets
- **WHEN** distinct catalog entries map the same URI to different revisions or resources
- **THEN** validation rejects the manifest

#### Scenario: Historical canonical URI becomes an alias
- **WHEN** a current catalog maps a historical canonical URI to a different revision or resource with different content
- **THEN** validation rejects the alias reassignment even when every current canonical URI is otherwise valid

#### Scenario: Stable IRI changes between releases
- **WHEN** a stable requested IRI maps to one immutable revision in an earlier release and another immutable revision in a later release
- **THEN** each release retains its own valid release-scoped mapping

### Requirement: Storage catalog
Every storage entry MUST resolve to a selected canonical-record schema by logical identity.
Each canonical-record schema MUST have exactly one entry.
A `source-record` schema MUST have none.

#### Scenario: Canonical schema placement
- **WHEN** a canonical schema has one or more registered stores
- **THEN** validation accepts its unique storage entry

#### Scenario: Source-record omission
- **WHEN** a source-record schema has no storage entry
- **THEN** validation accepts the omission

#### Scenario: Source record has a store
- **WHEN** a storage entry identifies a source-record schema
- **THEN** validation rejects the manifest

#### Scenario: Missing or duplicate canonical placement
- **WHEN** a canonical schema lacks an entry or has several entries
- **THEN** validation rejects the manifest

#### Scenario: Storage target is absent
- **WHEN** a storage entry names a logical schema absent from the release selection
- **THEN** validation rejects the manifest

### Requirement: Deployment-independent metadata
The manifest MUST NOT contain physical database names, connection data, or deployment-specific credentials, including within descriptive or extension metadata.

#### Scenario: Logical placement only
- **WHEN** metadata describes logical store placement without physical deployment details
- **THEN** validation accepts its deployment-independent semantics

#### Scenario: Deployment detail in descriptive metadata
- **WHEN** a schema-conforming textual summary contains a physical database name, host, connection string, or deployment-specific credential
- **THEN** validation rejects the manifest

#### Scenario: Deployment detail in extensions
- **WHEN** a schema-conforming extension contains physical database names, connection data, or deployment-specific credentials
- **THEN** validation rejects the manifest

### Requirement: Optional deterministic change summary
When present, machine-readable `changes` MUST equal the exact deterministic difference from the bound predecessor.
Comparison MUST ignore the textual summary.
When `changes` is absent, consumers MUST derive differences when needed.

#### Scenario: Summary is omitted
- **WHEN** a release has no `changes` object
- **THEN** the manifest remains valid and consumers derive differences when needed

#### Scenario: Later summary matches
- **WHEN** every change entry equals the deterministic predecessor comparison
- **THEN** validation accepts the summary

#### Scenario: Summary differs
- **WHEN** a machine-readable entry is missing, extra, or different from the predecessor comparison
- **THEN** validation rejects the manifest

#### Scenario: Textual summary differs
- **WHEN** descriptive text changes but all machine-readable changes match the predecessor comparison
- **THEN** validation accepts the change summary without treating the text as an effective release difference

### Requirement: Change coordinates and association differences
Change entries MUST identify the actual predecessor and current selections.
Artifact updates MUST select different revisions.
URI updates MUST change the revision, resource selector, or both.
Resource selectors MUST match each side's actual payload or resource target.
Comparison MUST expand bindings and storage placements into individual association changes.

#### Scenario: Artifact revision changes
- **WHEN** a logical artifact selects a different revision than its predecessor
- **THEN** its update identifies the exact predecessor and current revisions

#### Scenario: Artifact revision is unchanged
- **WHEN** an artifact update declares equal before and after revisions
- **THEN** validation rejects the update as having no revision change

#### Scenario: Binding pair change
- **WHEN** a binding gains or loses several context revisions
- **THEN** comparison records one change per added or removed schema-context pair

#### Scenario: Storage pair change
- **WHEN** a storage entry gains or loses several stores
- **THEN** comparison records one change per added or removed schema-store pair

#### Scenario: URI update
- **WHEN** an existing URI changes revision or resource target
- **THEN** one update identifies the exact predecessor and current target coordinates

#### Scenario: URI changes only its resource name
- **WHEN** a URI changes from one owned resource to another within the same selected revision
- **THEN** its update preserves equal before and after revisions and identifies both resources

#### Scenario: URI changes between payload and resource
- **WHEN** a URI changes between a payload and an owned resource within the same selected revision
- **THEN** its update omits the payload-side resource field and includes the resource-side name

#### Scenario: URI target coordinates are identical
- **WHEN** a URI update has identical before and after revisions and identical optional resource selectors
- **THEN** validation rejects the update because no target change occurred

#### Scenario: Change target disagrees with its catalog
- **WHEN** a URI change uses a valid revision or resource selector that differs from the corresponding release catalog
- **THEN** validation rejects the change

### Requirement: Compatibility classification and version increment
Validation MUST derive impacts from actual release differences rather than trust declared classifications.
Proven optional model additions MUST be additive.
Proven annotation-only or equivalent mapping metadata changes MUST be operational.
Removals, mapping behavior changes, and unknown effects MUST be breaking.
Added associations MUST preserve existing interpretation and destinations to be additive.
When `changes` is present, validation MUST enforce the corresponding version increment.

#### Scenario: Breaking change
- **WHEN** any change removes an artifact or association, changes mapping behavior, or has unproven safety
- **THEN** compatibility is breaking and the version becomes `(major+1).0.0`

#### Scenario: Additive change
- **WHEN** additions do not change existing interpretation or destination and mappings only accept newly added source schemas
- **THEN** compatibility is additive and the version becomes `major.(minor+1).0`

#### Scenario: Operational change
- **WHEN** every machine-readable change has proven operational impact and `changes` is present
- **THEN** compatibility is operational and the version becomes `major.minor.(patch+1)`

#### Scenario: Optional property is added compatibly
- **WHEN** a schema revision adds an optional property and comparison establishes backward compatibility without changed existing interpretation
- **THEN** its artifact update has additive impact rather than automatically breaking impact

#### Scenario: Optional property safety is unproven
- **WHEN** a nominally optional addition changes other constraints or comparison cannot establish backward compatibility
- **THEN** its artifact update has breaking impact

#### Scenario: Operational artifact has a breaking association change
- **WHEN** an annotation-only artifact update also removes a URI mapping or changes an existing destination
- **THEN** overall compatibility remains breaking despite the artifact update's operational impact

#### Scenario: Version increment with omitted summary
- **WHEN** a release omits `changes` but has an effective difference and valid lineage
- **THEN** absence of a stored compatibility value does not trigger compatibility-based version-increment enforcement

#### Scenario: Source mapping behavior changes
- **WHEN** a source-mapping condition, transformation, target reference, or program bytes change
- **THEN** compatibility is breaking without parsing or comparing language-specific program semantics

#### Scenario: Additional mapping accepts an existing source schema
- **WHEN** a new mapping accepts a source schema already selected by the predecessor, with or without prior mappings
- **THEN** the conservative classifier treats its unproven combined output as breaking rather than automatically additive

#### Scenario: Condition changes with unchanged target schemas
- **WHEN** a mapping condition changes but every target schema revision remains unchanged
- **THEN** compatibility remains breaking because candidate applicability can change canonical output

#### Scenario: New source schema and mapping
- **WHEN** a new source schema and its mapping are added without changing existing interpretation or destination
- **THEN** the conservative classifier classifies those additions as additive

#### Scenario: Several mappings contribute output
- **WHEN** the classifier compares source mappings for an existing source schema
- **THEN** it treats condition selection and combined outputs of all applicable mappings and transformations as behavior
- **AND** it does not execute programs or infer equivalence from unchanged target schemas

#### Scenario: Annotation-only exception
- **WHEN** only schema annotation keywords `title`, `description`, `$comment`, or `examples` change and all other semantics remain identical
- **THEN** the schema revision update is operational rather than breaking

#### Scenario: Property name resembles an annotation
- **WHEN** a property named `title`, `description`, `$comment`, or `examples` changes its accepted type
- **THEN** comparison treats the shape change as breaking rather than ignoring the property

#### Scenario: Definition name resembles an annotation
- **WHEN** a referenced definition named `title` changes from accepting strings to accepting integers
- **THEN** comparison treats the definition's semantic change as breaking rather than ignoring its name

#### Scenario: Literal data resembles annotations
- **WHEN** objects inside `const` or `enum` change a member named `title`, `description`, `$comment`, or `examples`
- **THEN** comparison treats those literal changes as semantic rather than annotation-only

#### Scenario: Annotation metadata changes beside a semantic change
- **WHEN** an annotation changes alongside a removed property or another breaking constraint
- **THEN** the annotation-only exception does not hide the breaking impact

#### Scenario: Binding addition changes existing interpretation
- **WHEN** adding a context binding changes how existing canonical data is interpreted
- **THEN** the binding addition has breaking impact rather than automatically additive impact

#### Scenario: Storage addition changes existing destination
- **WHEN** adding a storage association changes the destination of existing canonical data
- **THEN** the storage addition has breaking impact

#### Scenario: URI addition changes existing interpretation
- **WHEN** an added URI mapping changes existing interpretation or its effect cannot be proven safe
- **THEN** the URI addition has breaking impact

#### Scenario: Context revision changes
- **WHEN** a selected context revision changes
- **THEN** compatibility is breaking

#### Scenario: URI target changes
- **WHEN** an existing URI maps to another revision or resource
- **THEN** compatibility is breaking

#### Scenario: No effective difference
- **WHEN** a later release has no effective manifest difference from its predecessor
- **THEN** validation rejects publication

### Requirement: Mapping behavior policy and metadata equivalence
This change MUST classify mapping behavior changes as breaking without accepting authoring-environment equivalence evidence.
Operational mapping metadata changes MUST require deterministic structural proof of unchanged behavior-bearing fields, resources, and dependencies.
Validation MUST NOT execute programs or infer equivalent behavior from unchanged targets alone.

#### Scenario: Equivalent descriptor serialization
- **WHEN** only descriptor whitespace or object-member ordering changes and parsed fields, programs, and dependencies remain identical
- **THEN** the mapping artifact update has operational impact while independent association changes retain their own impacts

#### Scenario: Program or selector changes
- **WHEN** program bytes, condition references, transformation order, schema selectors, or other behavior-bearing fields change
- **THEN** the mapping artifact update has breaking impact regardless of any claimed output equivalence

#### Scenario: Equivalence cannot be established structurally
- **WHEN** comparison cannot establish identical behavior-bearing metadata and bound resources
- **THEN** the mapping artifact update has breaking impact without interpreting programs

#### Scenario: Authoring environment claims behavioral equivalence
- **WHEN** an author claims that changed mapping behavior produces equivalent canonical outputs
- **THEN** this change retains breaking impact without retrieving evidence or adding manifest evidence fields

### Requirement: Canonical manifest bytes
The publisher MUST apply the defined array ordering before RFC 8785 JSON Canonicalization Scheme (JCS) serialization.
Submitted manifest bytes MUST equal the resulting UTF-8 bytes without a byte order mark or trailing newline.
The manifest digest MUST cover those exact bytes.

#### Scenario: Canonical document
- **WHEN** arrays are sorted and the document uses exact JCS UTF-8 bytes
- **THEN** digest calculation covers those bytes

#### Scenario: Noncanonical bytes
- **WHEN** parsed content reserializes to different JCS bytes, has a byte order mark, or has a trailing newline
- **THEN** validation rejects the submitted manifest bytes

#### Scenario: Unicode normalization
- **WHEN** a producer changes a string through Unicode normalization before serialization
- **THEN** canonical validation rejects the changed bytes or semantics

### Requirement: Deterministic array ordering
Arrays not already ordered by the JSON Schema MUST use UTF-16 code-unit lexical ordering and their defined sort keys.
These rules apply only to format-defined manifest arrays, not opaque extension arrays or descriptor transformation order.

#### Scenario: Artifacts resources and dependencies are ordered
- **WHEN** artifacts sort by kind then artifact type, resources by role then name, and dependencies by kind then artifact type then revision
- **THEN** canonical validation accepts those arrays

#### Scenario: Bindings and catalogs are ordered
- **WHEN** bindings and context revisions sort by revision, URI entries by URI, and storage entries by kind then artifact type
- **THEN** canonical validation accepts those arrays

#### Scenario: Change arrays are ordered
- **WHEN** artifact changes sort by kind, type, operation; binding changes by schema revision, context revision, operation; URI changes by URI, operation; and storage changes by kind, type, store, operation
- **THEN** canonical validation accepts those arrays

#### Scenario: One array is unordered
- **WHEN** an artifact, resource, dependency, binding, context-revision, URI, storage-entry, or change array violates its defined order
- **THEN** canonical validation rejects the manifest

#### Scenario: Single-entry and empty arrays
- **WHEN** an array contains zero or one element where allowed
- **THEN** ordering validation accepts it

### Requirement: Complete cross-field validation
Validation MUST enforce semantic identity uniqueness beyond whole-object equality.
Resource names MUST be unique within their owning revision; bundle paths MUST be unique across all payloads and resources.
Every digest and size MUST match exact bytes.
Parsed artifact references MUST agree with declared dependencies, resources, bindings, and catalogs.
Validators MUST reject the whole release on any supplemental failure without modifying candidate data or supplied history.

#### Scenario: Complete valid closure
- **WHEN** all artifacts, resources, dependencies, bindings, catalogs, summaries, and bytes agree
- **THEN** cross-field validation accepts the release

#### Scenario: Any reference is unresolved
- **WHEN** a dependency, binding, URI entry, storage entry, or mapping reference cannot resolve within the release
- **THEN** validation rejects the release

#### Scenario: Semantic identity conflicts
- **WHEN** distinct artifact, resource, binding, catalog, or change entries share an identity but disagree on metadata
- **THEN** validation rejects the release

#### Scenario: Bundle paths collide
- **WHEN** any payload or resource shares a bundle path with another payload or resource anywhere in the manifest
- **THEN** validation rejects the release even when both descriptors bind identical bytes

#### Scenario: Byte integrity differs
- **WHEN** a payload or resource digest or size differs from its exact bytes
- **THEN** validation rejects the whole release

#### Scenario: Empty bytes match their descriptor
- **WHEN** a payload or resource has zero bytes and its digest and size agree
- **THEN** byte-integrity validation accepts it

#### Scenario: Parsed reference lacks a declared dependency
- **WHEN** a parsed cross-artifact reference resolves through the catalog but has no matching declared dependency
- **THEN** validation rejects the release

#### Scenario: Reference remains within one payload
- **WHEN** a parsed reference resolves entirely within its owning payload
- **THEN** validation requires no additional artifact dependency

#### Scenario: Concurrent validation
- **WHEN** concurrent validators inspect identical immutable candidate bytes and resources
- **THEN** they produce the same result without modifying the candidate

### Requirement: Multi-program source mapping closure
Every source mapping MUST resolve its source and every transformation target to exact selected schema dependencies. All targets MUST have canonical classifications and valid storage entries. Every condition and transformation MUST bind a resource name, role `program`, and digest within the same revision. Declared external program dependencies MUST belong to the release closure.

#### Scenario: Complete multi-target mapping
- **WHEN** a mapping binds a condition and entity and edge transformations with exact resources, dependencies, and stores
- **THEN** validation accepts their complete release closure

#### Scenario: Later program or target fails
- **WHEN** any condition, transformation resource, target dependency, or target store is missing or inconsistent
- **THEN** validation rejects the whole candidate release rather than accepting a valid subset

#### Scenario: Shared program and target references
- **WHEN** several transformations reference the same program resource or target revision
- **THEN** one resource or dependency satisfies repeated references without duplicate manifest entries

#### Scenario: Unreferenced program resource
- **WHEN** a mapping owns a program resource absent from its descriptor's condition and transformation references
- **THEN** validation rejects the candidate release

#### Scenario: Several mappings share a source revision
- **WHEN** differently named mapping entries resolve to one selected source schema revision, including overlapping conditions
- **THEN** validation accepts their distinct logical identities without imposing source-schema uniqueness

### Requirement: Authoritative manifest projections
Exact canonical manifests MUST be authoritative. Affected projected row identities and values MUST directly match manifest-derived rows.
Source-mapping rows MUST also match selected digest-verified descriptors. Verification MUST use one read-only repeatable-read snapshot.
Missing, extra, or altered rows MUST fail as inconsistent state.
Verification MUST NOT persist or require projection commitments or trust writer-generated fingerprints.
Exact-byte integrity checks MUST remain required.

#### Scenario: Projections match the manifest
- **WHEN** every affected projection row equals the projection derived from exact manifest bytes
- **THEN** the Registry may use indexed projections to serve the request

#### Scenario: Projection row is missing
- **WHEN** the exact manifest requires an affected projection row that storage lacks
- **THEN** the Registry returns `inconsistent-registry-state`

#### Scenario: Projection row is extra or altered
- **WHEN** an affected projection contains an extra row or any projected value differs from the exact manifest
- **THEN** the Registry returns `inconsistent-registry-state`

#### Scenario: Ordered mapping projection differs
- **WHEN** a projection omits a condition, drops or reorders a transformation, or changes a target or program binding
- **THEN** the Registry reports `inconsistent-registry-state` before serving the affected mapping or collection

#### Scenario: Complete candidate projection
- **WHEN** multiple selected mappings share a source revision and every condition, transformation, and binding projection matches
- **THEN** the Registry serves the complete candidate set without rejecting legitimate shared-source rows

#### Scenario: Valid projections without commitment records
- **WHEN** an activated release has valid authoritative bytes and complete matching projections without separate projection commitment records
- **THEN** the Registry serves affected data without requiring or querying projection commitments

#### Scenario: Matching writer-generated evidence for incorrect rows
- **WHEN** a writer supplies incorrect projected rows and matching fingerprints while leaving authoritative content unchanged
- **THEN** the Registry returns `inconsistent-registry-state` because the rows differ from authoritative content
- **AND** matching writer-generated fingerprints do not bypass direct comparison

#### Scenario: Empty projection family
- **WHEN** authoritative content requires no rows in an affected projection family and storage contains none
- **THEN** verification accepts the empty family without requiring a commitment for an empty set

#### Scenario: Unexpected row in an empty projection family
- **WHEN** authoritative content requires no rows in an affected projection family but storage contains a row
- **THEN** the Registry returns `inconsistent-registry-state` before serving affected data

#### Scenario: Corrupt authoritative descriptor bytes
- **WHEN** selected source-mapping descriptor bytes differ from their manifest-bound digest or size
- **THEN** the Registry returns `inconsistent-registry-state` before comparing or serving the affected mapping projection

#### Scenario: Concurrent direct verification
- **WHEN** concurrent requests verify projections while externally supplied release state changes
- **THEN** each request compares authoritative content and stored rows from its own consistent snapshot
- **AND** requests do not share mutable verification state or repair storage

#### Scenario: Projection verification dependency fails
- **WHEN** a database operation fails or times out while loading authoritative content or affected projection rows
- **THEN** the Registry returns `503 Service Unavailable` with code `registry-unavailable` before committing success headers

#### Scenario: Later affected projection fails
- **WHEN** an earlier affected projection matches but a later affected projection differs from authoritative content
- **THEN** the Registry returns one `inconsistent-registry-state` error without a partial object or collection page

### Requirement: Read-only release visibility
The API MUST consume pre-populated release status, history order, revision reachability, and current-pointer values without changing them. It MUST hide inactive releases and inactive-only revisions. It MUST NOT perform activation or enforce activation transitions.

#### Scenario: Active release data is supplied
- **WHEN** the pre-populated read model contains a consistent active release and its selected revisions
- **THEN** the API serves its resources without changing release status, ordering, reachability, or the current pointer

#### Scenario: Inactive data is requested
- **WHEN** a current release exists and a requested release or revision is visible only in inactive data
- **THEN** release-scoped, global artifact, and canonical-resource endpoints treat the applicable content as not found

#### Scenario: Active release reachability is inconsistent
- **WHEN** an active release references a revision whose required reachability record is absent
- **THEN** the API reports inconsistent registry state without repairing or publishing reachability

#### Scenario: Concurrent release-state reads
- **WHEN** concurrent requests read externally supplied release state
- **THEN** each request uses one consistent snapshot without enforcing activation transitions or mutating stored state

#### Scenario: No active release is supplied
- **WHEN** an admitted registry-dependent request finds no active release in the pre-populated read model
- **THEN** the API returns `503 Service Unavailable` with code `no-active-release` without attempting activation

### Requirement: Activated release retention and visibility
Every activated release, manifest, descriptor, payload, resource, and revision reachability record MUST remain available for the Registry deployment lifetime. Later activation and retirement MUST NOT remove historical visibility.

#### Scenario: Historical activated revision is requested
- **WHEN** a revision was selected by any activated release
- **THEN** global revision endpoints continue to resolve it after later activations and retirement

#### Scenario: Activated release data is missing
- **WHEN** an activated release references a missing descriptor, payload, resource, or reachability record
- **THEN** the Registry reports inconsistent state rather than treating the release as valid

#### Scenario: Deployment rollback occurs
- **WHEN** an API deployment is rolled back or disabled
- **THEN** activated historical release data remains stored and available when service resumes
