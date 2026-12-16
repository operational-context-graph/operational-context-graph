# schema-registry/source-mapping-format Specification

## Purpose

Define source-mapping descriptor format 0.1.0 with optional conditions, ordered transformations, exact program-resource bindings, and release dependencies.
The JSON Schema defines descriptor structure; the requirements below supplement it with semantic, integrity, and Registry constraints.

Format references:

- Structure: `services/schema-registry/docs/specifications/source-mapping-descriptor-v0.1.0.json`.
- Format semantics: `services/schema-registry/docs/specifications/source-mapping-descriptor-v0.1.0.md`.

Registry acceptance uses the artifact model's separate processing, resource-name, and URI profiles.
Mapping behavior changes follow the release-manifest capability's breaking-change policy, without accepting external equivalence evidence.

## Requirements

### Requirement: Descriptor JSON Schema conformance
A source mapping descriptor MUST conform to `services/schema-registry/docs/specifications/source-mapping-descriptor-v0.1.0.json`.
Validators MUST enable `uri` format assertions.

#### Scenario: Schema-conforming descriptor
- **WHEN** a descriptor satisfies the referenced JSON Schema
- **THEN** structural validation accepts it for supplemental validation

#### Scenario: Schema violation
- **WHEN** a descriptor violates any assertion in the referenced JSON Schema
- **THEN** structural validation rejects it before cross-field validation

#### Scenario: Structural validity is insufficient
- **WHEN** a descriptor satisfies the JSON Schema but violates a supplemental requirement below
- **THEN** validation rejects the source mapping

### Requirement: Source mapping revision composition
A source-mapping revision MUST contain one descriptor payload using `application/vnd.apeiro.ocg.source-mapping.v1+json`.
Program resources MUST declare syntactically valid, non-empty media types.
The descriptor and all resources MUST form one immutable revision.

#### Scenario: Complete mapping revision
- **WHEN** a revision contains one descriptor payload and one program resource
- **THEN** validation treats both files as one immutable source-mapping revision

#### Scenario: Descriptor media type differs
- **WHEN** the descriptor payload uses another media type
- **THEN** validation rejects the source-mapping revision

#### Scenario: Program media type differs
- **WHEN** the program resource has an empty or malformed media type
- **THEN** metadata validation rejects the source-mapping revision

#### Scenario: Program uses a publisher-declared media type
- **WHEN** the program resource declares a syntactically valid non-empty media type
- **THEN** metadata validation preserves it without inferring program syntax, semantics, or executability

#### Scenario: Concurrent reuse
- **WHEN** concurrent releases reuse one valid source-mapping revision
- **THEN** its descriptor, every program, dependencies, and target version remain identical

#### Scenario: Condition or transformation changes
- **WHEN** a producer changes a condition, transformation, target reference, transformation order, or program bytes
- **THEN** it creates a new mapping revision instead of changing the existing revision

### Requirement: Descriptor I-JSON parsing
Descriptor bytes MUST use UTF-8 and satisfy RFC 7493 Internet JSON (I-JSON).
Parsing MUST reject malformed JSON and duplicate member names before structural or semantic validation.

#### Scenario: Valid I-JSON descriptor
- **WHEN** descriptor bytes satisfy I-JSON without duplicate member names
- **THEN** parsing accepts them for structural validation

#### Scenario: Malformed JSON
- **WHEN** descriptor bytes do not form valid JSON
- **THEN** parsing rejects them before structural validation

#### Scenario: Duplicate descriptor member
- **WHEN** the descriptor or a nested object repeats a member name
- **THEN** parsing rejects the descriptor before semantic validation

#### Scenario: Descriptor violates I-JSON
- **WHEN** the descriptor contains malformed UTF-8, an incompatible number, or another I-JSON violation
- **THEN** parsing rejects the descriptor

### Requirement: Registry descriptor acceptance profile
Registry acceptance MUST apply the artifact model's bounded processing, resource-name, and URI profiles to source mappings.
Profile constraints MUST remain distinct from general descriptor format validity.

#### Scenario: Transformation count boundary
- **WHEN** transformations contains exactly 10000 valid entries and every other serviceability limit is satisfied
- **THEN** profile validation accepts the array without reordering it

#### Scenario: Transformation count overflow
- **WHEN** transformations contains more than 10000 entries
- **THEN** profile validation rejects the descriptor before reference resolution

#### Scenario: Descriptor byte boundary
- **WHEN** descriptor bytes reach the artifact model's exact-byte limit and satisfy every other constraint
- **THEN** Registry acceptance permits the boundary without reserializing the descriptor

#### Scenario: Descriptor exceeds the processing profile
- **WHEN** a schema-conforming descriptor exceeds an applicable byte, nesting, member, string, or identifier limit
- **THEN** Registry acceptance rejects it without declaring a general format violation

#### Scenario: Descriptor exceeds the naming or URI profile
- **WHEN** a source mapping satisfies general format rules but violates the Registry resource-name or document-URI profile
- **THEN** Registry acceptance rejects it independently of JSON Schema conformance

### Requirement: Descriptor schema identity and format compatibility
`$schema` MUST identify an immutable JSON Schema implementing the declared format.
Consumers MAY accept newer minor or patch formats only when they implement every added field and rule.

#### Scenario: Supported format
- **WHEN** the descriptor identifies an immutable JSON Schema implementing its declared format
- **THEN** validation accepts the format declaration

#### Scenario: Consumer does not fully implement a newer format
- **WHEN** a consumer encounters a newer minor or patch format without implementing its complete contract
- **THEN** the consumer rejects it

#### Scenario: Invalid schema identity
- **WHEN** the schema URI identifies mutable content or a schema for another format
- **THEN** validation rejects the descriptor

### Requirement: Mapping identifier
The descriptor `id` MUST equal the source-mapping artifact entry's logical artifact type.
The mapping's logical artifact type MAY differ from its source schema's logical artifact type.

#### Scenario: Identifier matches
- **WHEN** descriptor `id` equals the artifact entry's type
- **THEN** validation accepts the identifier

#### Scenario: Identifier differs
- **WHEN** a schema-conforming descriptor `id` differs from the artifact entry's logical type
- **THEN** validation rejects the revision

#### Scenario: Mapping and source identifiers differ
- **WHEN** descriptor `id` matches the mapping artifact type but differs from the resolved source schema type
- **THEN** identity validation accepts their distinct logical identities

### Requirement: Source schema reference
`sourceSchema` MUST resolve to an exact schema dependency selected by the containing release.
A source version selector MUST identify the containing release or an ancestor selecting the same source revision.

#### Scenario: Revision reference resolves
- **WHEN** `sourceSchema` names an artifact type and selected revision
- **THEN** that exact schema revision occurs in mapping dependencies

#### Scenario: Version reference resolves
- **WHEN** `sourceSchema` names an artifact type and schema version
- **THEN** the release history resolves it to an exact selected schema dependency

#### Scenario: Source schema is missing
- **WHEN** the reference does not resolve to a selected schema or matching dependency
- **THEN** validation rejects the source mapping

#### Scenario: Source version is a descendant or unrelated release
- **WHEN** `sourceSchema.version` does not identify the containing release or an ancestor
- **THEN** validation rejects the source mapping

#### Scenario: Source version selects another revision
- **WHEN** the named source version and containing release select different revisions for the source type
- **THEN** validation rejects the source mapping

### Requirement: Target schema reference
Every transformation's `targetSchema` MUST resolve to a canonical schema selected by the mapping's manifest-bound `targetSchemaVersion`.
A target version selector MUST equal `targetSchemaVersion`.
Every resolved target MUST occur at the same revision in dependencies and the containing release.
Each target's registered `schemaClass` MUST define its transformation's output classification.
Consumers MUST reject unsupported target classifications.

#### Scenario: Target version resolves
- **WHEN** `targetSchema.version` equals `targetSchemaVersion` and resolves to an exact dependency
- **THEN** validation accepts the target reference

#### Scenario: Target revision resolves
- **WHEN** `targetSchema.revision` equals the canonical schema selected by `targetSchemaVersion`, the containing release, and the dependency
- **THEN** validation accepts the target reference

#### Scenario: Target version differs
- **WHEN** `targetSchema.version` differs from `targetSchemaVersion`
- **THEN** validation rejects the source mapping

#### Scenario: Target is not canonical
- **WHEN** the target resolves to a `source-record` schema, an unsupported classification, or no selected schema
- **THEN** validation rejects the source mapping

#### Scenario: Target revision differs at target version
- **WHEN** `targetSchemaVersion` selects another revision for the target type
- **THEN** validation rejects the source mapping

#### Scenario: Several distinct targets
- **WHEN** transformations target entity, identifier, and edge schemas selected by the target version and containing release
- **THEN** validation requires each exact dependency and derives each output classification from its target's schema class

#### Scenario: Later transformation has an invalid target
- **WHEN** an earlier target resolves but a later schema-conforming target does not resolve to its exact selected dependency
- **THEN** validation rejects the entire source mapping

### Requirement: Target schema version lineage
`targetSchemaVersion` MUST identify the containing release or one of its ancestors.
It MUST apply to all transformations.
Reuse in a later release MUST preserve every target dependency revision and pass compatibility validation against that release.

#### Scenario: Mapping targets containing release
- **WHEN** `targetSchemaVersion` equals the containing schema version
- **THEN** lineage validation accepts it

#### Scenario: Mapping targets ancestor
- **WHEN** `targetSchemaVersion` identifies an ancestor and selected target dependencies are unchanged
- **THEN** validation may accept revision reuse after compatibility succeeds

#### Scenario: Mapping targets descendant or unrelated release
- **WHEN** `targetSchemaVersion` is not the containing release or an ancestor
- **THEN** validation rejects the mapping

#### Scenario: Reused mapping has changed target dependency
- **WHEN** a later release reuses the revision but selects another target dependency revision
- **THEN** validation rejects the reuse

### Requirement: Transformation cardinality
Cardinality `one` MUST mean one canonical record per executed transformation.
Cardinality `many` MUST allow multiple records per transformation.
A skipped mapping MUST produce no records regardless of cardinality.
The Registry MUST validate metadata without executing programs or counting their outputs.

#### Scenario: One output
- **WHEN** a transformation's cardinality is `one`
- **THEN** consumers interpret it as one record per execution without constraining other transformations

#### Scenario: Many outputs
- **WHEN** a transformation's cardinality is `many`
- **THEN** consumers interpret it as allowing multiple records per execution

#### Scenario: Different cardinalities in one mapping
- **WHEN** a mapping contains valid `one` and `many` transformations
- **THEN** validation preserves each cardinality without synthesizing a mapping-wide cardinality

#### Scenario: Condition is not evaluated
- **WHEN** a descriptor contains a condition and transformations with cardinality `one`
- **THEN** Registry validation does not infer that the mapping necessarily produces a record

### Requirement: Execution engine descriptor
The publisher-declared `engine` metadata MUST apply to the condition and every transformation.
Registry validation MUST preserve it without registering an engine, interpreting language semantics, or claiming runtime support.
Consumers lacking the declared engine MUST treat the mapping as unsupported.

#### Scenario: Engine applies to every program
- **WHEN** a mapping binds a condition and several transformations
- **THEN** each uses the same unchanged publisher-declared engine metadata

#### Scenario: Unknown engine metadata
- **WHEN** a descriptor names a language or execution profile unknown to the Registry
- **THEN** metadata validation preserves the values without treating them as supported or unsupported runtime behavior

#### Scenario: Consumer lacks the declared engine
- **WHEN** a descriptor names an engine that a consumer does not implement
- **THEN** that consumer treats the mapping as unsupported and does not guess execution semantics

### Requirement: Program reference and digest binding
Every condition and transformation entry's `programRef` MUST resolve by exact name without path normalization within the same revision.
The resource MUST have role `program`.
Its `programDigest` MUST equal the resource digest and SHA-256 digest of its exact uncompressed bytes.
Resource sizes MUST match those bytes.

#### Scenario: Program binding matches
- **WHEN** name, descriptor digest, resource digest, size, and bytes agree
- **THEN** validation accepts the program binding

#### Scenario: Exact program resource is absent
- **WHEN** no resource in the same revision has a name exactly matching `programRef`
- **THEN** validation rejects the source mapping

#### Scenario: Program digest differs
- **WHEN** `programDigest`, resource digest, or computed byte digest differs
- **THEN** validation rejects the source mapping

#### Scenario: Program size differs
- **WHEN** the resource digest matches but its declared size differs from the exact uncompressed byte count
- **THEN** validation rejects the source mapping

#### Scenario: Empty program bytes
- **WHEN** the opaque program resource is empty and its zero size and digest agree
- **THEN** byte-integrity validation accepts the resource without interpreting its contents

#### Scenario: Program resource role differs
- **WHEN** the bound resource does not use role `program`
- **THEN** validation rejects the source mapping

#### Scenario: Program bytes are opaque
- **WHEN** name, descriptor digest, resource digest, size, and bytes agree
- **THEN** validation does not parse, compile, execute, or otherwise interpret the program bytes

#### Scenario: Condition binding fails
- **WHEN** every transformation binding is valid but the condition name, role, digest, or byte size disagrees
- **THEN** validation rejects the entire mapping revision

### Requirement: Referenced program resource set
Every resource with role `program` MUST be referenced by the condition or a transformation.
Repeated references MUST resolve to one resource, not duplicate resource entries.
Program resources MUST NOT create separate logical artifacts.

#### Scenario: Shared transformation resource
- **WHEN** several transformations reference the same valid resource name and digest
- **THEN** validation accepts one resource while preserving every transformation and its target

#### Scenario: Shared condition and transformation resource
- **WHEN** the condition and a transformation reference one valid resource
- **THEN** integrity validation accepts the shared reference without interpreting its execution semantics

#### Scenario: Unreferenced program resource
- **WHEN** a mapping contains a program resource referenced by no descriptor entry
- **THEN** validation rejects the revision

#### Scenario: Duplicate resource entry
- **WHEN** a mapping repeats one resource name to satisfy several program references
- **THEN** validation rejects the duplicate resource identity

### Requirement: Release dependency closure
Dependencies MUST include declared external condition and transformation dependencies in the release closure.
Shared targets MUST occur once in dependencies.
Validation MUST check declarations against exact selected artifact identities and revisions without inspecting program bytes.

#### Scenario: Repeated target reference
- **WHEN** several transformations resolve to the same target revision
- **THEN** one exact dependency satisfies their references without duplicate dependency entries

#### Scenario: Additional declared program dependency
- **WHEN** a condition or transformation has a declared external dependency beyond its source and target schemas
- **THEN** validation requires its exact selected dependency and release closure without parsing program bytes

#### Scenario: Declared program dependency is unresolved
- **WHEN** an external program dependency is absent from the release or selected under different coordinates
- **THEN** validation rejects the mapping without fetching external data or interpreting program bytes

### Requirement: Descriptor bytes and transformation ordering
Descriptor digests MUST cover exact UTF-8 bytes, not a reserialized JSON value.
Validators MUST NOT require JSON Canonicalization Scheme (JCS) serialization for descriptors.
Consumers MUST preserve transformation order, including repeated program and target references.
Manifest resource and dependency sorting MUST NOT reorder or deduplicate descriptor transformations.

#### Scenario: Noncanonical descriptor serialization
- **WHEN** schema-conforming descriptor bytes differ only in whitespace or object member order and match their declared digest and size
- **THEN** validation accepts those bytes without requiring JCS serialization

#### Scenario: Digest covers reserialized content
- **WHEN** a descriptor digest matches a reserialized value but not the submitted exact bytes
- **THEN** byte-integrity validation rejects the descriptor

#### Scenario: Repeated transformation entries
- **WHEN** transformations repeat a valid program and target reference
- **THEN** consumers preserve every transformation in descriptor order while resources and dependencies remain unique

#### Scenario: Manifest collections are sorted
- **WHEN** canonical manifest processing sorts resource or dependency entries
- **THEN** descriptor bytes and transformation order remain unchanged

### Requirement: Deterministic candidate mapping set
The pair `(schema version, source artifact type)` MUST identify all candidates for that release's selected source schema revision.
A release MAY select zero, one, or several candidates.
Each mapping MUST retain its unique logical artifact type.
Shared source schemas and overlapping conditions MUST NOT cause rejection.

#### Scenario: One mapping for a source
- **WHEN** one selected mapping resolves from a source schema type
- **THEN** the candidate set contains that mapping's own identity and revision

#### Scenario: No mapping for a source
- **WHEN** a selected source schema has no mapping
- **THEN** the release remains valid and candidate discovery returns an empty set

#### Scenario: Two mappings share a source
- **WHEN** differently named mapping artifacts resolve from the same source schema type
- **THEN** validation accepts both candidates when every other invariant holds

#### Scenario: Conditions overlap
- **WHEN** several valid mappings share a source schema and their conditions can overlap
- **THEN** validation does not reject the release or select a winning mapping

#### Scenario: Concurrent lookup
- **WHEN** concurrent consumers discover candidates in one immutable release
- **THEN** they receive the same ordered candidate identities and revisions after following every page

### Requirement: Condition evaluation boundary
The introspection API MUST expose the complete candidate set without evaluating conditions or selecting a winning mapping.
Consumers MUST retrieve every candidate page before evaluating conditions and applying every matching mapping.
Program syntax, condition results, and execution failure handling remain outside this capability.

#### Scenario: Condition program is present
- **WHEN** a candidate has a condition program
- **THEN** discovery exposes its resource metadata without evaluating it against a source record

#### Scenario: Condition is absent
- **WHEN** a candidate has no condition entry
- **THEN** discovery preserves that absence without synthesizing or executing a condition

#### Scenario: Several candidates can apply
- **WHEN** several mappings accept the same selected source schema revision
- **THEN** discovery returns all candidates rather than a first-match result
