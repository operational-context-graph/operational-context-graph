package postgres_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/stretchr/testify/require"

	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

const fixtureOrigin = "https://registry.example.test"

// registryFixture is a complete fixture release with optional schema-context bindings.
type registryFixture struct {
	name      string
	version   string
	previous  *manifest.Release
	artifacts []artifact.Artifact
	bindings  []manifest.Binding
	uris      []manifest.URIEntry
}

// TestFixtureLoadSuite runs database fixture-fidelity checks using migrated PostgreSQL tables.
func TestFixtureLoadSuite(t *testing.T) {
	// Run fixture-fidelity checks under the shared container and migration lifecycle.
	runPostgreSQLSuite(t, new(fixtureLoadSuite))
}

// fixtureLoadSuite verifies validated release fixtures retain their declared selections and exact content after persistence.
type fixtureLoadSuite struct {
	PostgreSQLSuite
}

// TestLoadFixture verifies all catalog releases persist complete selections, including boolean, empty-byte, exact-size, and over-page-length fixtures.
func (suite *fixtureLoadSuite) TestLoadFixture() {
	// Persist each catalog release in order so predecessor and reused-revision references already exist.
	for _, fixture := range fixtureCatalog(suite.T()) {
		parsed, loadErr := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
		suite.Require().NoError(loadErr, fixture.name)
		// Compare complete selection counts, then check the fixture's byte or size boundary directly in storage.
		var count int
		suite.Require().NoError(suite.Database.QueryRowContext(suite.Context, `SELECT count(*) FROM schema_registry.release_artifacts WHERE schema_version = $1`, parsed.SchemaVersion).Scan(&count), fixture.name)
		suite.Require().Len(fixture.artifacts, count, fixture.name)
		verifyLoadedFixture(suite.T(), suite.Context, suite.Database, fixture)
	}
}

// verifyLoadedFixture checks fixture-specific stored byte fidelity, inclusive artifact limits, and full collection cardinality.
func verifyLoadedFixture(t *testing.T, ctx context.Context, database *sql.DB, fixture registryFixture) {
	t.Helper()
	// Select the storage assertion that distinguishes this fixture from ordinary releases.
	switch fixture.name {
	case "boolean-schema":
		// Preserve a boolean schema as literal JSON bytes rather than coercing it into an object.
		var payload []byte
		require.NoError(t, database.QueryRowContext(ctx, `SELECT payload_bytes FROM schema_registry.artifacts WHERE artifact_revision = 'rev-boolean-v1'`).Scan(&payload))
		require.Equal(t, []byte("false"), payload)
	case "empty-byte-resource":
		// Empty resources retain both a declared zero size and zero stored bytes.
		var size int64
		var length int
		require.NoError(t, database.QueryRowContext(ctx, `SELECT size, octet_length(bytes) FROM schema_registry.artifact_resources WHERE artifact_revision = 'rev-empty-resource-v1' AND name = 'empty'`).Scan(&size, &length))
		require.Zero(t, size)
		require.Zero(t, length)
	case "exact-size":
		// The inclusive payload boundary must survive persistence without truncation.
		var size int64
		require.NoError(t, database.QueryRowContext(ctx, `SELECT payload_size FROM schema_registry.artifacts WHERE artifact_revision = 'rev-exact-size-v1'`).Scan(&size))
		require.EqualValues(t, schemaartifacts.MaxArtifactBytes, size)
	case "1001-items":
		// Verify the loader persists more entries than a single maximum-size API page.
		var count int
		require.NoError(t, database.QueryRowContext(ctx, `SELECT count(*) FROM schema_registry.release_artifacts WHERE schema_version = '6.0.0'`).Scan(&count))
		require.Equal(t, 1001, count)
	case "maximum-serviceable":
		// Resource content, like payload content, may reach the inclusive artifact byte limit.
		var size int64
		require.NoError(t, database.QueryRowContext(ctx, `SELECT size FROM schema_registry.artifact_resources WHERE artifact_revision = 'rev-maximum-resource-v1' AND name = 'maximum'`).Scan(&size))
		require.EqualValues(t, schemaartifacts.MaxArtifactBytes, size)
	}
}

// fixtureCatalog supplies release reuse, rollback selection, inactive visibility, byte boundaries, large collections, and mapping candidate fixtures.
func fixtureCatalog(t *testing.T) []registryFixture {
	t.Helper()
	// Build related releases that reuse revisions, roll back selections, and include an inactive branch.
	initial := registryFixture{
		name:    "initial",
		version: "1.0.0",
		artifacts: []artifact.Artifact{
			fixtureSchema("device", "rev-device-v1", "1.0.0", []byte("true"), nil),
		},
	}
	initialRelease := fixtureRelease(t, initial)
	multi := registryFixture{
		name:     "multi-release",
		version:  "1.1.0",
		previous: &initialRelease,
		artifacts: []artifact.Artifact{
			fixtureSchema("device", "rev-device-v1", "1.0.0", []byte("true"), nil),
			fixtureSchema("location", "rev-location-v1", "1.1.0", []byte(`{"type":"object"}`), nil),
		},
	}
	multiRelease := fixtureRelease(t, multi)
	rollback := registryFixture{
		name:      "rollback",
		version:   "2.0.0",
		previous:  &multiRelease,
		artifacts: []artifact.Artifact{fixtureSchema("device", "rev-device-v1", "1.0.0", []byte("true"), nil)},
	}
	inactive := registryFixture{
		name:      "inactive",
		version:   "2.1.0",
		previous:  &multiRelease,
		artifacts: []artifact.Artifact{fixtureSchema("inactive", "rev-inactive-v1", "2.1.0", []byte("true"), nil)},
	}
	// Add independent fixtures for boolean schemas, empty resources, and the exact payload byte limit.
	booleanSchema := registryFixture{
		name:      "boolean-schema",
		version:   "3.0.0",
		artifacts: []artifact.Artifact{fixtureSchema("boolean", "rev-boolean-v1", "3.0.0", []byte("false"), nil)},
	}
	emptyByte := registryFixture{
		name:    "empty-byte-resource",
		version: "4.0.0",
		artifacts: []artifact.Artifact{
			fixtureSchema(
				"empty-resource",
				"rev-empty-resource-v1",
				"4.0.0",
				[]byte("true"),
				[]artifact.Resource{fixtureResource("empty", "auxiliary", "application/octet-stream", nil)},
			),
		},
	}
	exactSize := registryFixture{
		name:    "exact-size",
		version: "5.0.0",
		artifacts: []artifact.Artifact{
			fixtureSchema(
				"exact-size",
				"rev-exact-size-v1",
				"5.0.0",
				append([]byte("true"), []byte(strings.Repeat(" ", schemaartifacts.MaxArtifactBytes-4))...),
				nil,
			),
		},
	}
	// Exceed one API page while keeping artifact identities deterministic and lexically ordered.
	many := registryFixture{name: "1001-items", version: "6.0.0", artifacts: make([]artifact.Artifact, 0, 1001)}
	for number := range 1001 {
		artifactType := fmt.Sprintf("item-%04d", number)
		many.artifacts = append(many.artifacts, fixtureSchema(artifactType, "rev-"+artifactType, "6.0.0", []byte("true"), nil))
	}
	// Finish with the maximum resource size and the richer source-mapping candidate release.
	maximumServiceable := registryFixture{
		name:    "maximum-serviceable",
		version: "7.0.0",
		artifacts: []artifact.Artifact{
			fixtureSchema(
				"maximum-resource",
				"rev-maximum-resource-v1",
				"7.0.0",
				[]byte("true"),
				[]artifact.Resource{
					fixtureResource("maximum", "auxiliary", "application/octet-stream", make([]byte, schemaartifacts.MaxArtifactBytes)),
				},
			),
		},
	}
	return []registryFixture{initial, multi, rollback, inactive, booleanSchema, emptyByte, exactSize, many, maximumServiceable, candidateFixture(t)}
}

// candidateFixture supplies two mappings sharing a source, repeated target references, opaque programs, and optional condition metadata.
func candidateFixture(t testing.TB) registryFixture {
	t.Helper()
	// Supply source, entity, and edge schemas that every mapping reference can resolve within this release.
	version := "8.0.0"
	source := fixtureSchema("candidate-source", "candidate-source-r1", version, []byte("true"), nil)
	source.SchemaClass = artifact.SchemaClassSource
	entity := fixtureSchema("candidate-entity", "candidate-entity-r1", version, []byte(`{"type":"object"}`), nil)
	edge := fixtureSchema("candidate-edge", "candidate-edge-r1", version, []byte("false"), nil)
	edge.SchemaClass = artifact.SchemaClassEdge
	result := registryFixture{
		name:      "multi-candidate",
		version:   version,
		artifacts: []artifact.Artifact{edge, entity, source},
	}

	// Give both mappings the same source and opaque program bytes, but distinct artifact identities.
	for index := range 2 {
		name := fmt.Sprintf("candidate-mapping-%d", index)
		program := fixtureResource("shared.bin", "program", "application/vnd.example.program", []byte{0, 255, 1})
		program.BundlePath = "mappings/" + name + "/shared.bin"
		transformations := []any{map[string]any{
			"programRef":    program.Name,
			"programDigest": program.Digest,
			"cardinality":   "one",
			"targetSchema":  map[string]any{"id": entity.Type, "revision": entity.Revision},
		}}
		resources := []artifact.Resource{program}
		programs := map[string]any{"transformations": transformations}

		if index == 0 {
			// Enrich the first mapping with a condition, mixed cardinality, and a repeated target transformation.
			condition := fixtureResource("condition.bin", "program", "application/octet-stream", []byte("opaque condition"))
			condition.BundlePath = "mappings/" + name + "/condition.bin"
			resources = []artifact.Resource{condition, program}
			programs["condition"] = map[string]any{"programRef": condition.Name, "programDigest": condition.Digest}
			programs["transformations"] = append(
				transformations,
				map[string]any{
					"programRef":    program.Name,
					"programDigest": program.Digest,
					"cardinality":   "many",
					"targetSchema":  map[string]any{"id": edge.Type, "revision": edge.Revision},
				},
				transformations[0],
			)
		}

		data, err := json.Marshal(map[string]any{
			"$schema":       "https://example.test/mapping-1.0.0",
			"formatVersion": sourcemapping.FormatVersion,
			"id":            name,
			"sourceSchema": map[string]any{
				"id":       source.Type,
				"revision": source.Revision,
			},
			"engine": map[string]any{
				"language":         "publisher-engine",
				"languageVersion":  "1.0.0",
				"executionProfile": "publisher-profile",
			},
			"programs": programs,
		})
		require.NoError(t, err)

		// Declare each referenced schema as a dependency, deduplicating repeated transformation targets.
		dependencies := []artifact.Dependency{
			{Kind: artifact.KindSchema, Type: entity.Type, Revision: entity.Revision},
			{Kind: artifact.KindSchema, Type: source.Type, Revision: source.Revision},
		}
		if index == 0 {
			dependencies = append(
				[]artifact.Dependency{{Kind: artifact.KindSchema, Type: edge.Type, Revision: edge.Revision}},
				dependencies...,
			)
		}
		result.artifacts = append(
			result.artifacts,
			artifact.Artifact{
				Kind:                      artifact.KindSourceMapping,
				Type:                      name,
				Revision:                  name + "-r1",
				CreatedUnderSchemaVersion: version,
				TargetSchema:              version,
				CanonicalURI:              fixtureOrigin + "/v1/resources/source-mapping/" + name + "/" + name + "-r1",
				Payload:                   fixtureDescriptor(data, sourcemapping.DescriptorMediaType, "mappings/"+name+"/descriptor.json"),
				PayloadBytes:              data,
				Resources:                 resources,
				Dependencies:              dependencies,
			},
		)
		if index == 0 {
			result.artifacts[len(result.artifacts)-1].Extensions = map[string]any{
				"org.example.test": map[string]any{
					"approved": true,
					"note":     "<accepted>",
					"nested":   []any{"first", "second"},
				},
			}
		}
	}
	return result
}

// fixtureSchema creates a canonical entity schema with synchronized payload integrity and optional named resources.
func fixtureSchema(artifactType, revision, created string, payload []byte, resources []artifact.Resource) artifact.Artifact {
	// Bind a canonical entity identity to its immutable URL and exact payload metadata without parsing the supplied bytes.
	return artifact.Artifact{
		Kind: artifact.KindSchema, Type: artifactType, Revision: revision, CreatedUnderSchemaVersion: created,
		SchemaClass:  artifact.SchemaClassEntity,
		CanonicalURI: fixtureOrigin + "/v1/resources/schema/" + artifactType + "/" + revision,
		Payload:      fixtureDescriptor(payload, artifact.SchemaMediaType, "schemas/"+artifactType+".json"),
		PayloadBytes: payload,
		Resources:    resources,
	}
}

// fixtureResource creates named resource content with matching digest, size, and bundle location.
func fixtureResource(name, role, mediaType string, bytes []byte) artifact.Resource {
	// Keep resource identity separate from byte integrity while deriving its unique offline bundle location.
	return artifact.Resource{
		Name:       name,
		Role:       artifact.ResourceRole(role),
		Descriptor: fixtureDescriptor(bytes, mediaType, "resources/"+name),
		Bytes:      bytes,
	}
}

// fixtureDescriptor supplies exact-byte metadata used consistently by manifest declarations and stored fixture content.
func fixtureDescriptor(bytes []byte, mediaType, bundlePath string) artifact.Descriptor {
	// Hash the original bytes and retain their exact size, declared media type, and caller-selected bundle path.
	sum := sha256.Sum256(bytes)
	return artifact.Descriptor{
		MediaType:  mediaType,
		Digest:     "sha-256:" + hex.EncodeToString(sum[:]),
		Size:       int64(len(bytes)),
		BundlePath: bundlePath,
	}
}

// fixtureRelease supplies validated predecessor identity and digest for constructing a connected fixture chain.
func fixtureRelease(t *testing.T, fixture registryFixture) manifest.Release {
	t.Helper()
	// Build canonical predecessor bytes first, then bind their digest to the release value consumed by later fixtures.
	parsed, _ := fixtureManifest(t, fixture)
	return manifest.Release{Manifest: parsed, Digest: fixtureDigest(parsed.Raw)}
}

// fixtureManifest creates canonical release bytes and complete artifact context with sorted catalogs and derived change evidence.
func fixtureManifest(t testing.TB, fixture registryFixture) (manifest.Manifest, manifest.Context) {
	t.Helper()
	// Derive manifest selections, catalogs, and validation context from the same complete artifact set.
	entries := make([]map[string]any, 0, len(fixture.artifacts))
	uris := make([]map[string]any, 0, len(fixture.artifacts))
	storage := make([]map[string]any, 0, len(fixture.artifacts))
	bound := make(map[artifact.Dependency]artifact.Artifact, len(fixture.artifacts))

	for _, item := range fixture.artifacts {
		resourceEntries := make([]map[string]any, 0, len(item.Resources))
		for _, resource := range item.Resources {
			resourceEntries = append(
				resourceEntries,
				descriptorMap(resource.Descriptor, map[string]any{"name": resource.Name, "role": resource.Role}),
			)
		}

		dependencies := make([]map[string]any, 0, len(item.Dependencies))
		for _, dependency := range item.Dependencies {
			dependencies = append(
				dependencies,
				map[string]any{
					"kind":             dependency.Kind,
					"artifactType":     dependency.Type,
					"artifactRevision": dependency.Revision,
				},
			)
		}

		entry := map[string]any{
			"kind":                      item.Kind,
			"artifactType":              item.Type,
			"artifactRevision":          item.Revision,
			"createdUnderSchemaVersion": item.CreatedUnderSchemaVersion,
			"canonicalUri":              item.CanonicalURI,
			"payload":                   descriptorMap(item.Payload, nil),
			"resources":                 resourceEntries,
			"dependencies":              dependencies,
		}
		if item.Kind == artifact.KindSchema {
			entry["schemaClass"] = item.SchemaClass
		}
		if item.Kind == artifact.KindSourceMapping {
			entry["targetSchemaVersion"] = item.TargetSchema
		}
		if item.Extensions != nil {
			entry["extensions"] = item.Extensions
		}
		entries = append(entries, entry)
		uris = append(uris, map[string]any{"uri": item.CanonicalURI, "artifactRevision": item.Revision})

		if item.Kind == artifact.KindSchema && item.SchemaClass != artifact.SchemaClassSource {
			storage = append(
				storage,
				map[string]any{
					"kind":         item.Kind,
					"artifactType": item.Type,
					"stores":       []string{"data-center-inventory"},
				},
			)
		}
		bound[artifact.Dependency{Kind: item.Kind, Type: item.Type, Revision: item.Revision}] = item
	}

	// Sort collections by their format-defined keys before canonicalizing JSON object members.
	for _, entry := range fixture.uris {
		// Carry additional exact aliases into the authoritative manifest before collection sorting and canonicalization.
		value := map[string]any{"uri": entry.URI, "artifactRevision": entry.ArtifactRevision}
		if entry.Resource != "" {
			value["resource"] = entry.Resource
		}
		uris = append(uris, value)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := fmt.Sprint(entries[i]["kind"])+"/"+fmt.Sprint(entries[i]["artifactType"]), fmt.Sprint(entries[j]["kind"])+"/"+fmt.Sprint(entries[j]["artifactType"])
		return a < b
	})
	sort.Slice(uris, func(i, j int) bool { return uris[i]["uri"].(string) < uris[j]["uri"].(string) })
	sort.Slice(storage, func(i, j int) bool { return storage[i]["artifactType"].(string) < storage[j]["artifactType"].(string) })
	root := map[string]any{
		"$schema":       "https://example.test/manifest-1.0.0",
		"formatVersion": manifest.FormatVersion,
		"schemaVersion": fixture.version,
		"source": map[string]any{
			"repository": "https://git.example.test/schema-model",
			"commit":     strings.Repeat("a", 40),
		},
		"artifacts":             entries,
		"schemaContextBindings": []any{},
		"uriCatalog":            uris,
		"storageCatalog":        storage,
	}
	// Include optional context bindings and enough predecessor evidence to resolve the fixture's history.
	for _, binding := range fixture.bindings {
		root["schemaContextBindings"] = append(
			root["schemaContextBindings"].([]any),
			map[string]any{
				"schemaRevision":   binding.SchemaRevision,
				"contextRevisions": binding.ContextRevisions,
			},
		)
	}
	history := make([]manifest.Release, 0)
	if fixture.previous == nil {
		root["previousRelease"] = nil
	} else {
		root["previousRelease"] = map[string]any{
			"schemaVersion":  fixture.previous.Manifest.SchemaVersion,
			"manifestDigest": fixture.previous.Digest,
		}
		history = append(history, *fixture.previous)
	}
	// Produce canonical bytes and parse them through the production manifest API.
	encoded, err := json.Marshal(root)
	require.NoError(t, err)
	canonical, err := jcs.Transform(encoded)
	require.NoError(t, err)
	parsed, err := manifest.Parse(canonical)
	require.NoError(t, err)
	return parsed, manifest.Context{RegistryOrigin: fixtureOrigin, Artifacts: bound, History: history}
}

// descriptorMap converts fixture integrity metadata into manifest JSON and merges resource-specific fields when supplied.
func descriptorMap(descriptor artifact.Descriptor, additions map[string]any) map[string]any {
	// Allocate shared descriptor fields, then merge optional additions into this private map without modifying their source.
	result := map[string]any{
		"mediaType": descriptor.MediaType, "digest": descriptor.Digest, "size": descriptor.Size, "bundlePath": descriptor.BundlePath,
	}
	maps.Copy(result, additions)
	return result
}

// fixtureDigest supplies exact-byte release and projection fixture integrity metadata.
func fixtureDigest(bytes []byte) string {
	// Compute integrity from original bytes, including empty content, using the Registry's required digest prefix.
	sum := sha256.Sum256(bytes)
	return "sha-256:" + hex.EncodeToString(sum[:])
}

// loadValidatedFixture loads a fixture that its caller has already validated.
func loadValidatedFixture(t testing.TB, ctx context.Context, database *sql.DB, fixture registryFixture) (manifest.Manifest, error) {
	t.Helper()
	// Build authoritative manifest bytes and keep all fixture rows in one rollback-protected transaction.
	parsed, _ := fixtureManifest(t, fixture)
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(
		ctx,
		`
INSERT INTO schema_registry.releases
	(schema_version, manifest_digest, manifest_bytes, previous_schema_version,
	 previous_manifest_digest, source_repository, source_commit)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		parsed.SchemaVersion,
		fixtureDigest(parsed.Raw),
		parsed.Raw,
		previousVersion(parsed),
		previousDigest(parsed),
		parsed.Source.Repository,
		parsed.Source.Commit,
	)
	if err != nil {
		return manifest.Manifest{}, err
	}

	// Insert immutable artifact content, release selections, resources,
	// and catalog rows before their dependent projections.
	for _, item := range fixture.artifacts {
		var schemaClass, targetVersion any
		var extensions any
		if item.Extensions != nil {
			raw, marshalErr := json.Marshal(item.Extensions)
			if marshalErr != nil {
				return manifest.Manifest{}, marshalErr
			}
			extensions = string(raw)
		}
		if item.Kind == artifact.KindSchema {
			schemaClass = item.SchemaClass
		}
		if item.Kind == artifact.KindSourceMapping {
			targetVersion = item.TargetSchema
		}
		_, err = tx.ExecContext(
			ctx,
			`
INSERT INTO schema_registry.artifacts
	(artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri,
	 payload_media_type, payload_digest, payload_size, payload_bytes,target_schema_version,extensions)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10,$11,$12)
ON CONFLICT (artifact_revision) DO NOTHING`,
			item.Revision,
			item.Kind,
			item.Type,
			item.CreatedUnderSchemaVersion,
			schemaClass,
			item.CanonicalURI,
			item.Payload.MediaType,
			item.Payload.Digest,
			item.Payload.Size,
			item.PayloadBytes,
			targetVersion,
			extensions,
		)
		if err != nil {
			return manifest.Manifest{}, err
		}

		// Reused revisions keep their existing content but receive a selection in this release.
		_, err = tx.ExecContext(
			ctx,
			`INSERT INTO schema_registry.release_artifacts (schema_version, kind, artifact_type, artifact_revision) VALUES ($1, $2, $3, $4)`,
			parsed.SchemaVersion,
			item.Kind,
			item.Type,
			item.Revision,
		)
		if err != nil {
			return manifest.Manifest{}, err
		}

		for _, resource := range item.Resources {
			_, err = tx.ExecContext(
				ctx,
				`
INSERT INTO schema_registry.artifact_resources (artifact_revision, name, role, media_type, digest, size, bytes)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (artifact_revision, name) DO NOTHING`,
				item.Revision,
				resource.Name,
				resource.Role,
				resource.MediaType,
				resource.Digest,
				resource.Size,
				databaseBytes(resource.Bytes),
			)
			if err != nil {
				return manifest.Manifest{}, err
			}
		}

		_, err = tx.ExecContext(
			ctx,
			`INSERT INTO schema_registry.uri_catalog_entries (schema_version, uri, artifact_revision) VALUES ($1, $2, $3)`,
			parsed.SchemaVersion,
			item.CanonicalURI,
			item.Revision,
		)
		if err != nil {
			return manifest.Manifest{}, err
		}
		if item.Kind == artifact.KindSchema && item.SchemaClass != artifact.SchemaClassSource {
			_, err = tx.ExecContext(
				ctx,
				`INSERT INTO schema_registry.storage_catalog_entries (schema_version, artifact_type, store) VALUES ($1, $2, 'data-center-inventory')`,
				parsed.SchemaVersion,
				item.Type,
			)
			if err != nil {
				return manifest.Manifest{}, err
			}
		}
	}

	// Populate additional exact catalog keys after every artifact and resource exists.
	for _, entry := range fixture.uris {
		// Omitted resource names become SQL NULL; populated names select an already inserted owned resource.
		var resource any
		if entry.Resource != "" {
			resource = entry.Resource
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_registry.uri_catalog_entries (schema_version, uri, artifact_revision, resource_name) VALUES ($1, $2, $3, $4)`, fixture.version, entry.URI, entry.ArtifactRevision, resource); err != nil {
			return manifest.Manifest{}, err
		}
	}

	// Populate references only after every artifact and resource exists, satisfying foreign-key constraints.
	for _, item := range fixture.artifacts {
		for _, dependency := range item.Dependencies {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO schema_registry.artifact_dependencies (artifact_revision,dependency_kind,dependency_artifact_type,dependency_revision) VALUES ($1,$2,$3,$4)`,
				item.Revision,
				dependency.Kind,
				dependency.Type,
				dependency.Revision,
			); err != nil {
				return manifest.Manifest{}, err
			}
		}
		if item.Kind != artifact.KindSourceMapping {
			continue
		}

		// Derive mapping projections from descriptor bytes, retaining optional conditions and transformation order.
		descriptor, err := sourcemapping.Parse(item.PayloadBytes)
		if err != nil {
			return manifest.Manifest{}, err
		}
		var conditionName, conditionDigest any
		if descriptor.Programs.Condition != nil {
			conditionName, conditionDigest = descriptor.Programs.Condition.ProgramRef, descriptor.Programs.Condition.ProgramDigest
		}
		_, err = tx.ExecContext(
			ctx,
			`
INSERT INTO schema_registry.source_mapping_details
	(schema_version,mapping_revision,source_artifact_type,source_revision,target_schema_version,engine_language,
	 engine_language_version,execution_profile,condition_program_name,condition_program_digest)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			fixture.version,
			item.Revision,
			descriptor.SourceSchema.ID,
			descriptor.SourceSchema.Revision,
			item.TargetSchema,
			descriptor.Engine.Language,
			descriptor.Engine.LanguageVersion,
			descriptor.Engine.ExecutionProfile,
			conditionName,
			conditionDigest,
		)
		if err != nil {
			return manifest.Manifest{}, err
		}

		for ordinal, transformation := range descriptor.Programs.Transformations {
			_, err = tx.ExecContext(
				ctx,
				`
INSERT INTO schema_registry.source_mapping_transformations
	(schema_version,mapping_revision,ordinal,target_artifact_type,target_revision,cardinality,program_name,program_digest)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
				fixture.version,
				item.Revision,
				ordinal,
				transformation.TargetSchema.ID,
				transformation.TargetSchema.Revision,
				transformation.Cardinality,
				transformation.ProgramRef,
				transformation.ProgramDigest,
			)
			if err != nil {
				return manifest.Manifest{}, err
			}
		}
	}

	// Complete the binding projection before committing the fixture's authoritative bytes and rows.
	for _, binding := range parsed.SchemaContextBindings {
		for _, revision := range binding.ContextRevisions {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO schema_registry.schema_context_bindings (schema_version, schema_revision, context_revision) VALUES ($1, $2, $3)`,
				fixture.version,
				binding.SchemaRevision,
				revision,
			); err != nil {
				return manifest.Manifest{}, err
			}
		}
	}

	// Publish the complete fixture atomically; deferred rollback covers any earlier failure.
	if err := tx.Commit(); err != nil {
		return manifest.Manifest{}, err
	}
	return parsed, nil
}

// prepopulateReadModelState loads externally supplied visibility inputs for a
// read-only test fixture. It does not model or exercise a release transition.
func prepopulateReadModelState(ctx context.Context, database *sql.DB, current string, sequences map[string]int64) error {
	// Keep visibility, lineage, reachability, and the current pointer consistent within one fixture transaction.
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Assign only caller-supplied activation sequences; other stored releases remain inactive.
	for version, sequence := range sequences {
		if _, err := tx.ExecContext(ctx, `UPDATE schema_registry.releases SET activated_sequence = $2 WHERE schema_version = $1`, version, sequence); err != nil {
			return err
		}
	}
	// Index predecessor evidence for the externally supplied activated release chain.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO schema_registry.release_lineage (
  schema_version, chain_id, chain_position,
  predecessor_schema_version, predecessor_manifest_digest
)
SELECT schema_version, '00000000-0000-0000-0000-000000000001'::uuid,
       activated_sequence, previous_schema_version, previous_manifest_digest
FROM schema_registry.releases
WHERE activated_sequence IS NOT NULL`); err != nil {
		return err
	}

	// Mark selected revisions as reachable without duplicating revisions reused across releases.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO schema_registry.activated_revision_reachability (artifact_revision, first_activated_sequence)
SELECT selection.artifact_revision, release.activated_sequence
FROM schema_registry.release_artifacts AS selection
JOIN schema_registry.releases AS release ON release.schema_version = selection.schema_version
WHERE release.activated_sequence IS NOT NULL
ON CONFLICT (artifact_revision) DO NOTHING`); err != nil {
		return err
	}

	// Set discovery's current release independently of the highest activation sequence, then commit all visibility inputs.
	if _, err := tx.ExecContext(ctx, `UPDATE schema_registry.registry_state SET current_schema_version = $1 WHERE singleton = true`, current); err != nil {
		return err
	}
	return tx.Commit()
}

// previousVersion returns nullable predecessor version metadata for database insertion.
func previousVersion(value manifest.Manifest) *string {
	// Preserve initial-release absence as SQL NULL instead of inventing an empty predecessor version.
	if value.PreviousRelease == nil {
		return nil
	}
	return &value.PreviousRelease.SchemaVersion
}

// databaseBytes represents empty content as a nonnil byte slice so required bytea columns do not receive SQL NULL.
func databaseBytes(value []byte) []byte {
	// Normalize nil to a present zero-length bytea value while preserving nonempty fixture bytes unchanged.
	if value == nil {
		return []byte{}
	}
	return value
}

// previousDigest returns nullable predecessor integrity metadata for database insertion.
func previousDigest(value manifest.Manifest) *string {
	// Mirror predecessor-version nullability while keeping the exact supplied predecessor digest for later releases.
	if value.PreviousRelease == nil {
		return nil
	}
	return &value.PreviousRelease.ManifestDigest
}
