package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

// serviceSnapshot supplies controlled artifacts and dependencies and records read and resource-load counts.
// Unimplemented snapshot methods panic, exposing unexpected calls rather than returning misleading zero values.
type serviceSnapshot struct {
	release.Snapshot
	current        model.CurrentState
	artifacts      map[string]model.Artifact
	resources      map[string][]model.Resource
	dependencies   map[string][]model.Dependency
	bindings       []model.SchemaContextBinding
	stores         map[string][]model.StorageEntry
	detail         model.SourceMappingDetail
	failures       map[string]error
	loadedResource *model.Resource
	reads          int
	resourceReads  int
	history        []model.ReleaseArtifact
	historyMaximum int64
}

// Read counts snapshot invocations and injects optional boundary failures before callback execution.
func (s *serviceSnapshot) Read(ctx context.Context, fn func(context.Context, release.Snapshot) error) error {
	// Count every attempted read, including failures before the callback can resolve request metadata.
	s.reads++
	if err := s.failures["read"]; err != nil {
		return err
	}

	// Run the service operation against this controlled snapshot without opening a database transaction.
	return fn(ctx, s)
}

// CurrentState returns the fixture's current pointer and activation ceiling.
func (s *serviceSnapshot) CurrentState() model.CurrentState {
	// Expose the fixture's captured pointer and ceiling without performing another read or mutating snapshot state.
	return s.current
}

// CurrentRelease supplies the current version or a controlled current-release failure.
func (s *serviceSnapshot) CurrentRelease(context.Context) (model.Release, error) {
	// Model current-release resolution while allowing the pointer to remain available when this lookup fails.
	return model.Release{SchemaVersion: s.current.SchemaVersion}, s.failures["current"]
}

// Release supplies selected-release identity or its injected failure without consulting a database.
func (s *serviceSnapshot) Release(_ context.Context, version string) (model.Release, error) {
	// Pair the requested version with an independently controlled selected-release lookup error.
	return model.Release{SchemaVersion: version, ActivationSequence: 1}, s.failures["release"]
}

// ReleaseArtifact finds a fixture selection by kind and logical type, with operation-specific failure injection.
func (s *serviceSnapshot) ReleaseArtifact(_ context.Context, _, kind, name string) (model.Artifact, error) {
	// Give a selection-specific failure precedence over matching fixture artifacts.
	if err := s.failures["artifact/"+kind+"/"+name]; err != nil {
		return model.Artifact{}, err
	}

	// Match logical kind and type; release selection itself is controlled by the separate Release fixture method.
	for _, value := range s.artifacts {
		if value.Kind == kind && value.Type == name {
			return value, nil
		}
	}

	// Distinguish an absent selection from a successful lookup returning an empty artifact.
	return model.Artifact{}, postgres.ErrNotFound
}

// Artifact resolves fixture revisions or injects lookup failures for dependency and immutable-artifact checks.
func (s *serviceSnapshot) Artifact(_ context.Context, revision string) (model.Artifact, error) {
	// Inject revision-specific failures before resolving immutable artifact evidence.
	if err := s.failures["revision/"+revision]; err != nil {
		return model.Artifact{}, err
	}

	// Resolve the exact revision and preserve the storage not-found classification for missing fixture entries.
	value, ok := s.artifacts[revision]
	if !ok {
		return model.Artifact{}, postgres.ErrNotFound
	}
	return value, nil
}

// Resources returns an independent metadata slice so service normalization cannot alter the fixture's resource list.
func (s *serviceSnapshot) Resources(_ context.Context, revision string) ([]model.Resource, error) {
	// Copy the metadata slice so clearing returned resource fields does not overwrite fixture entries.
	// Content byte slices remain shared; this helper does not deep-copy payloads.
	return append([]model.Resource(nil), s.resources[revision]...), s.failures["resources/"+revision]
}

// Dependencies supplies controlled exact-revision dependency evidence and optional lookup failures.
func (s *serviceSnapshot) Dependencies(_ context.Context, revision string) ([]model.Dependency, error) {
	// Supply exact-revision dependency evidence and independently control failure of this enrichment step.
	return s.dependencies[revision], s.failures["dependencies/"+revision]
}

// ContextBindings supplies the fixture's context selections or an injected binding-query failure.
func (s *serviceSnapshot) ContextBindings(context.Context, string, string) ([]model.SchemaContextBinding, error) {
	// Return the configured binding set without implementing release or schema filtering in this fixture.
	return s.bindings, s.failures["bindings"]
}

// StorageEntries supplies copied logical placements or a schema-specific storage failure.
func (s *serviceSnapshot) StorageEntries(_ context.Context, _, name string) ([]model.StorageEntry, error) {
	// Copy placements for the logical schema type while preserving any schema-specific query failure.
	return append([]model.StorageEntry(nil), s.stores[name]...), s.failures["stores/"+name]
}

// SourceMappingByRevision supplies mutable projection evidence for descriptor-agreement and dependency-failure cases.
func (s *serviceSnapshot) SourceMappingByRevision(context.Context, string, string) (model.SourceMappingDetail, error) {
	// Keep projected mapping details independently mutable so tests can create disagreement with the mapping document.
	return s.detail, s.failures["mapping"]
}

// Resource counts content loads and supports corrupt loaded-resource overrides independent of declared metadata.
func (s *serviceSnapshot) Resource(_ context.Context, revision, name string) (model.Resource, error) {
	// Track content loads separately from metadata reads, even when the content lookup fails.
	s.resourceReads++
	if err := s.failures["resource"]; err != nil {
		return model.Resource{}, err
	}

	// Allow loaded content or metadata to disagree with the previously returned resource descriptor.
	if s.loadedResource != nil {
		return *s.loadedResource, nil
	}

	// Otherwise, resolve the resource by owning revision and exact name from the shared fixture catalog.
	for _, value := range s.resources[revision] {
		if value.Name == name {
			return value, nil
		}
	}

	// Report absent content with the same sentinel used by storage-backed reads.
	return model.Resource{}, postgres.ErrNotFound
}

// ReleaseArtifacts supplies the fixture mapping collection or a controlled list-query failure.
func (s *serviceSnapshot) ReleaseArtifacts(context.Context, string, model.ArtifactFilter, *string, *string, int) ([]model.Artifact, error) {
	// Supply one mapping candidate; service tests control sentinel behavior through the requested limit.
	// This fixture does not implement query filtering or cursor positioning.
	return []model.Artifact{s.artifacts["mapping-r1"]}, s.failures["list"]
}

// ArtifactHistory records the requested activation ceiling and supplies configured logical history or its failure.
func (s *serviceSnapshot) ArtifactHistory(_ context.Context, _, _ string, _ *int64, maximum int64, _ int) ([]model.ReleaseArtifact, error) {
	// Record the effective activation ceiling so tests can distinguish continuation bounds from current snapshot state.
	s.historyMaximum = maximum

	// Return configured history directly without applying storage-side pagination or filtering.
	return s.history, s.failures["history"]
}

// URIEntry supplies a release-scoped source-schema resolution or a controlled catalog failure.
func (s *serviceSnapshot) URIEntry(_ context.Context, version, uri string) (model.URIEntry, error) {
	// Echo request coordinates into a source-schema entry, with an optional catalog lookup failure.
	return model.URIEntry{SchemaVersion: version, URI: uri, ArtifactRevision: "source-r1"}, s.failures["uri"]
}

// testBytes creates payload metadata whose declared digest and size match the fixture content.
func testBytes(raw []byte, mediaType string) model.ByteDescriptor {
	// Hash the exact fixture bytes rather than a parsed or reformatted representation.
	digest := sha256.Sum256(raw)

	// Bind matching size and digest metadata to the supplied content and media type.
	return model.ByteDescriptor{
		Bytes:     raw,
		Size:      int64(len(raw)),
		Digest:    "sha-256:" + hex.EncodeToString(digest[:]),
		MediaType: mediaType,
	}
}

// newServiceSnapshot creates a consistent mapping closure with boolean schemas,
// opaque program bytes, and a canonical target store.
func newServiceSnapshot() *serviceSnapshot {
	// Define a source-record schema, a canonical target schema, and their shared release coordinates.
	sourceClass, targetClass, version := "source-record", "entity-type", "1.0.0"

	// Use opaque program bytes and embed their exact digest in the mapping's transformation reference.
	program := model.Resource{
		ArtifactRevision: "mapping-r1",
		Name:             "program.bin",
		Role:             "program",
		ByteDescriptor:   testBytes([]byte("opaque\x00program"), "application/octet-stream"),
	}
	mappingBytes := []byte(fmt.Sprintf(`{"$schema":"https://example.test/mapping","formatVersion":%q,"id":"mapping","sourceSchema":{"id":"source","revision":"source-r1"},"engine":{"language":"opaque","languageVersion":"1.0.0","executionProfile":"test"},"programs":{"transformations":[{"programRef":"program.bin","programDigest":%q,"cardinality":"one","targetSchema":{"id":"target","revision":"target-r1"}}]}}`, sourcemapping.FormatVersion, program.Digest))

	// Assemble consistent artifacts, relationship projections, and storage assignments as the baseline for each test.
	return &serviceSnapshot{
		current: model.CurrentState{
			SchemaVersion:      version,
			ActivationSequence: 1,
			SnapshotSequence:   1,
		},
		// Boolean schema documents exercise valid JSON Schema content without requiring object-shaped payloads.
		artifacts: map[string]model.Artifact{
			"source-r1": {
				CanonicalURI: "https://example.test/source-r1",
				Kind:         "schema",
				Type:         "source",
				Revision:     "source-r1",
				SchemaClass:  &sourceClass,
				Payload:      testBytes([]byte("true"), "application/schema+json"),
			},
			"target-r1": {
				CanonicalURI: "https://example.test/target-r1",
				Kind:         "schema",
				Type:         "target",
				Revision:     "target-r1",
				SchemaClass:  &targetClass,
				Payload:      testBytes([]byte("false"), "application/schema+json"),
			},
			"mapping-r1": {
				Kind:                "source-mapping",
				Type:                "mapping",
				Revision:            "mapping-r1",
				TargetSchemaVersion: &version,
				Payload:             testBytes(mappingBytes, "application/vnd.apeiro.ocg.source-mapping.v1+json"),
			},
		},
		// Declare the same program and schema revisions referenced by the mapping document.
		resources: map[string][]model.Resource{"mapping-r1": {program}},
		dependencies: map[string][]model.Dependency{"mapping-r1": {
			{Kind: "schema", ArtifactType: "source", Revision: "source-r1"},
			{Kind: "schema", ArtifactType: "target", Revision: "target-r1"},
		}},
		// Keep target placement and projected engine, schema, and program coordinates aligned with the selected release.
		stores: map[string][]model.StorageEntry{
			"target": {{SchemaVersion: version, ArtifactType: "target", Store: "data-center-inventory"}},
		},
		detail: model.SourceMappingDetail{
			SchemaVersion:         version,
			MappingRevision:       "mapping-r1",
			SourceArtifactType:    "source",
			SourceRevision:        "source-r1",
			TargetSchemaVersion:   version,
			EngineLanguage:        "opaque",
			EngineLanguageVersion: "1.0.0",
			ExecutionProfile:      "test",
			Transformations: []model.SourceMappingTransformation{
				{
					ProgramName:        program.Name,
					ProgramDigest:      program.Digest,
					TargetArtifactType: "target",
					TargetRevision:     "target-r1",
					Cardinality:        "one",
				},
			},
		},
		// Give each fixture an independent failure map so injected errors cannot leak across test cases.
		failures: make(map[string]error),
	}
}

// TestSourceMappingPackageUsesOneSnapshotAndExactBytes verifies one read boundary,
// exact programs, unique schemas, target stores, and unchanged stored bytes.
func TestSourceMappingPackageUsesOneSnapshotAndExactBytes(t *testing.T) {
	// Arrange a complete mapping with matching program, schema, dependency, and target-store evidence.
	snapshot := newServiceSnapshot()

	// Assemble the package through the public service entry point.
	result, err := New(snapshot).SourceMappingPackage(t.Context(), "1.0.0", "mapping")
	require.NoError(t, err)

	// Verify one snapshot and one program-content read supply the selected-release response.
	assert.Equal(t, 1, snapshot.reads)
	assert.Equal(t, 1, snapshot.resourceReads)
	assert.Equal(t, snapshot.current, result.Current)
	assert.Equal(t, "1.0.0", result.Selected)

	// Verify exact program content, source-first schema ordering, and the target's storage assignments.
	require.Len(t, result.Value.Programs, 1)
	assert.Equal(t, snapshot.resources["mapping-r1"][0], result.Value.Programs[0])
	require.Len(t, result.Value.Schemas, 2)
	assert.Equal(t, "source", result.Value.Schemas[0].Artifact.Type)
	assert.Equal(t, "target", result.Value.Schemas[1].Artifact.Type)
	assert.Equal(t, snapshot.stores["target"], result.Value.Stores)

	// Verify the mapping descriptor omits content bytes without clearing the stored mapping payload.
	assert.Empty(t, result.Value.Mapping.Artifact.Payload.Bytes)
	assert.Empty(t, result.Value.Mapping.Resources[0].Bytes)
	assert.NotEmpty(t, snapshot.artifacts["mapping-r1"].Payload.Bytes, "metadata projection must not mutate stored bytes")
}

// TestDocumentValidationRejectsInvalidStoredValues checks formats and strict syntax before publishing package values.
func TestDocumentValidationRejectsInvalidStoredValues(t *testing.T) {
	// Cover invalid schema semantics, duplicate members, unsafe numbers, and excessive nesting independently.
	for _, raw := range []string{
		`{"type":17}`,
		`{"type":"object","type":"string"}`,
		`{"minimum":9007199254740992}`,
		`{"minimum":1e400}`,
		`{"examples":[` + strings.Repeat("[", schemaartifacts.MaxJSONDepth) + "0" + strings.Repeat("]", schemaartifacts.MaxJSONDepth) + `]}`,
	} {
		t.Run(raw[:min(len(raw), 50)], func(t *testing.T) {
			// Replace one source document and refresh integrity metadata so format validation receives the defect.
			snapshot := newServiceSnapshot()
			value := snapshot.artifacts["source-r1"]
			value.Payload = testBytes([]byte(raw), "application/schema+json")
			snapshot.artifacts[value.Revision] = value
			service := New(snapshot)
			// Direct content must reject the document without publishing a successful value.
			selected, err := service.GetReleaseArtifact(t.Context(), "1.0.0", "schema", "source")
			require.ErrorIs(t, err, postgres.ErrInconsistentState)
			assert.Empty(t, selected.Value)
			// Both package assembly paths must reject the same stored defect without returning partial aggregates.
			schema, err := service.SchemaPackage(t.Context(), "1.0.0", "source")
			require.ErrorIs(t, err, postgres.ErrInconsistentState)
			assert.Empty(t, schema.Value)
			mapping, err := service.SourceMappingPackage(t.Context(), "1.0.0", "mapping")
			require.ErrorIs(t, err, postgres.ErrInconsistentState)
			assert.Empty(t, mapping.Value)
		})
	}
}

// TestMappingPackagePreservesValidatedRawDocuments keeps precise accepted numbers and original digest semantics.
func TestMappingPackagePreservesValidatedRawDocuments(t *testing.T) {
	// Arrange accepted boundary integers, precise decimals, and whitespace in a byte-backed source schema.
	snapshot := newServiceSnapshot()
	value := snapshot.artifacts["source-r1"]
	value.Payload = testBytes([]byte(" { \"minimum\": 9007199254740991, \"multipleOf\": 0.000000000000000000000001 } \n"), "application/schema+json")
	snapshot.artifacts[value.Revision] = value
	// Assemble through the service, then compare the complete payload descriptor and original immutable fixture.
	result, err := New(snapshot).SourceMappingPackage(t.Context(), "1.0.0", "mapping")
	require.NoError(t, err)
	assert.Equal(t, value.Payload, result.Value.Schemas[0].Artifact.Payload)
	assert.Equal(t, value.Payload, snapshot.artifacts[value.Revision].Payload)
}

// TestSourceMappingPropagatesDependencyFailures verifies lookup causes retain
// resolved versions and missing required dependencies become inconsistent state.
func TestSourceMappingPropagatesDependencyFailures(t *testing.T) {
	// Exercise lookup failures across mapping validation, program loading, schema enrichment, and target-store assembly.
	for _, operation := range []string{
		"artifact/source-mapping/mapping",
		"resources/mapping-r1",
		"dependencies/mapping-r1",
		"mapping",
		"artifact/schema/source",
		"artifact/schema/target",
		"resource",
		"resources/source-r1",
		"dependencies/target-r1",
		"stores/target",
	} {
		t.Run(operation, func(t *testing.T) {
			// Inject one failure into a fresh, otherwise consistent mapping fixture.
			snapshot := newServiceSnapshot()
			cause := errors.New("controlled dependency failure")
			snapshot.failures[operation] = cause

			// Verify package assembly preserves the original dependency failure as its cause.
			_, err := New(snapshot).SourceMappingPackage(t.Context(), "1.0.0", "mapping")
			require.ErrorIs(t, err, cause)

			// Verify errors retain both the resolved current pointer and the selected release version.
			current, selected, ok := release.RequestMetadata(err)
			require.True(t, ok)
			assert.Equal(t, snapshot.current, current)
			assert.Equal(t, "1.0.0", selected)
		})
	}

	// Missing required evidence makes an existing mapping inconsistent rather than making the mapping itself absent.
	for _, operation := range []string{"mapping", "artifact/schema/source", "resource"} {
		t.Run("missing/"+operation, func(t *testing.T) {
			// Model a missing projection, schema selection, or program-content dependency.
			snapshot := newServiceSnapshot()
			snapshot.failures[operation] = postgres.ErrNotFound

			// Verify the service translates dependency absence to inconsistent state and removes the not-found classification.
			_, err := New(snapshot).SourceMappingPackage(t.Context(), "1.0.0", "mapping")
			require.ErrorIs(t, err, postgres.ErrInconsistentState)
			assert.NotErrorIs(t, err, postgres.ErrNotFound)
		})
	}
}

// TestSourceMappingRejectsDescriptorAndProjectionDisagreement verifies identity, engine,
// schema, store, program, and content mismatches fail as inconsistent state.
func TestSourceMappingRejectsDescriptorAndProjectionDisagreement(t *testing.T) {
	// Define isolated disagreements between the mapping document, projected metadata, and package dependencies.
	for _, test := range []struct {
		name   string
		mutate func(*serviceSnapshot)
	}{
		{name: "mapping revision", mutate: func(s *serviceSnapshot) { s.detail.MappingRevision = "wrong" }},
		{name: "selected release", mutate: func(s *serviceSnapshot) { s.detail.SchemaVersion = "2.0.0" }},
		{name: "engine", mutate: func(s *serviceSnapshot) { s.detail.EngineLanguage = "wrong" }},
		{name: "transformations", mutate: func(s *serviceSnapshot) { s.detail.Transformations = nil }},
		{name: "source revision", mutate: func(s *serviceSnapshot) { s.detail.SourceRevision = "wrong" }},
		{name: "missing dependency", mutate: func(s *serviceSnapshot) { s.dependencies["mapping-r1"] = nil }},
		{name: "no target stores", mutate: func(s *serviceSnapshot) { s.stores["target"] = nil }},
		{name: "wrong store owner", mutate: func(s *serviceSnapshot) { s.stores["target"][0].ArtifactType = "wrong" }},
		{name: "wrong store release", mutate: func(s *serviceSnapshot) { s.stores["target"][0].SchemaVersion = "2.0.0" }},
		{name: "program metadata", mutate: func(s *serviceSnapshot) {
			// Alter only the content-load result so the declared program metadata still passes initial validation.
			value := s.resources["mapping-r1"][0]
			value.Role = "wrong"
			s.loadedResource = &value
		}},
		{name: "program bytes", mutate: func(s *serviceSnapshot) {
			// Change loaded bytes without updating the declared digest or size.
			value := s.resources["mapping-r1"][0]
			value.Bytes = []byte("corrupt")
			s.loadedResource = &value
		}},
		{name: "invalid source media", mutate: func(s *serviceSnapshot) {
			// Preserve source content integrity while making its media type unsuitable for a schema document.
			value := s.artifacts["source-r1"]
			value.Payload.MediaType = "text/plain"
			s.artifacts["source-r1"] = value
		}},
		{name: "invalid target media", mutate: func(s *serviceSnapshot) {
			// Preserve target content integrity while making its media type unsuitable for a schema document.
			value := s.artifacts["target-r1"]
			value.Payload.MediaType = "text/plain"
			s.artifacts["target-r1"] = value
		}},
		{name: "invalid source JSON", mutate: func(s *serviceSnapshot) {
			// Keep digest and size valid so source rejection exercises JSON parsing rather than payload integrity checks.
			value := s.artifacts["source-r1"]
			value.Payload = testBytes([]byte("{"), "application/schema+json")
			s.artifacts["source-r1"] = value
		}},
		{name: "invalid target JSON", mutate: func(s *serviceSnapshot) {
			// Keep digest and size valid so target rejection exercises JSON parsing rather than payload integrity checks.
			value := s.artifacts["target-r1"]
			value.Payload = testBytes([]byte("{"), "application/schema+json")
			s.artifacts["target-r1"] = value
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Apply only this case's mutation to avoid masking its failure with another inconsistency.
			snapshot := newServiceSnapshot()
			test.mutate(snapshot)

			// Verify package assembly rejects the disagreement as corrupted stored state.
			_, err := New(snapshot).SourceMappingPackage(t.Context(), "1.0.0", "mapping")
			require.ErrorIs(t, err, postgres.ErrInconsistentState)
		})
	}
}

// TestSchemaStoresRejectsInvalidAssignments verifies missing classification and source-record
// placements fail integrity checks while lookup failures retain their causes.
func TestSchemaStoresRejectsInvalidAssignments(t *testing.T) {
	// Model missing classification and forbidden storage assignments for a source-record schema.
	for _, test := range []struct {
		name   string
		mutate func(*serviceSnapshot)
	}{
		{
			name: "missing class",
			mutate: func(s *serviceSnapshot) {
				// Remove classification while keeping the schema artifact and content otherwise valid.
				value := s.artifacts["source-r1"]
				value.SchemaClass = nil
				s.artifacts["source-r1"] = value
			},
		},
		{
			name:   "source record stores",
			mutate: func(s *serviceSnapshot) { s.stores["source"] = s.stores["target"] },
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Apply the invalid assignment to an independent baseline fixture.
			snapshot := newServiceSnapshot()
			test.mutate(snapshot)

			// Verify storage discovery rejects the invalid schema state instead of returning placements.
			_, err := New(snapshot).SchemaStores(t.Context(), "1.0.0", "source")
			require.ErrorIs(t, err, postgres.ErrInconsistentState)
		})
	}

	// Check lookup failures separately from integrity violations so their original causes remain distinguishable.
	for _, operation := range []string{"artifact/schema/source", "stores/source"} {
		// Fail either schema resolution or placement retrieval after arranging a valid source-record schema.
		snapshot := newServiceSnapshot()
		cause := errors.New("store lookup failed")
		snapshot.failures[operation] = cause

		// Verify the service does not reclassify an ordinary lookup failure as inconsistent state.
		_, err := New(snapshot).SchemaStores(t.Context(), "1.0.0", "source")
		require.ErrorIs(t, err, cause)
	}
}

// TestSchemaPackageRejectsInvalidMediaAndLookupFailures verifies invalid schema/context
// media and relationship failures return no partial context package.
func TestSchemaPackageRejectsInvalidMediaAndLookupFailures(t *testing.T) {
	// Cover invalid document media types and failures at each context-relationship enrichment step.
	for _, test := range []struct {
		name   string
		mutate func(*serviceSnapshot)
		want   error
	}{
		{
			name: "schema media",
			mutate: func(s *serviceSnapshot) {
				// Make the selected schema's media type invalid without changing its bytes or digest.
				value := s.artifacts["source-r1"]
				value.Payload.MediaType = "text/plain"
				s.artifacts["source-r1"] = value
			},
			want: postgres.ErrInconsistentState,
		},
		{
			name: "context media",
			mutate: func(s *serviceSnapshot) {
				// Remove the JSON-LD context media type and profile required for a bound context artifact.
				value := s.artifacts["context-r1"]
				value.Payload.MediaType = "application/json"
				s.artifacts["context-r1"] = value
			},
			want: postgres.ErrInconsistentState,
		},
		{
			name: "context kind",
			mutate: func(s *serviceSnapshot) {
				// Keep the referenced revision present but give it the wrong artifact kind.
				value := s.artifacts["context-r1"]
				value.Kind = "schema"
				s.artifacts["context-r1"] = value
			},
			want: postgres.ErrInconsistentState,
		},
		{
			// Deadline failures remain operational rather than becoming corruption errors.
			name:   "context deadline",
			mutate: func(s *serviceSnapshot) { s.failures["revision/context-r1"] = context.DeadlineExceeded },
			want:   context.DeadlineExceeded,
		},
		{
			// Cancellation preserves its original cause for request-level classification.
			name:   "context cancellation",
			mutate: func(s *serviceSnapshot) { s.failures["revision/context-r1"] = context.Canceled },
			want:   context.Canceled,
		},
		{
			// A missing required context contradicts the binding even though ordinary absence uses a not-found sentinel.
			name:   "context missing",
			mutate: func(s *serviceSnapshot) { s.failures["revision/context-r1"] = postgres.ErrNotFound },
			want:   postgres.ErrInconsistentState,
		},
		{
			name:   "bindings",
			mutate: func(s *serviceSnapshot) { s.failures["bindings"] = context.DeadlineExceeded },
			want:   context.DeadlineExceeded,
		},
		{
			name:   "resources",
			mutate: func(s *serviceSnapshot) { s.failures["resources/context-r1"] = context.DeadlineExceeded },
			want:   context.DeadlineExceeded,
		},
		{
			name:   "dependencies",
			mutate: func(s *serviceSnapshot) { s.failures["dependencies/context-r1"] = context.DeadlineExceeded },
			want:   context.DeadlineExceeded,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Add a valid context artifact and binding before injecting the case-specific defect.
			snapshot := newServiceSnapshot()
			snapshot.artifacts["context-r1"] = model.Artifact{
				CanonicalURI: "https://example.test/context-r1",
				Kind:         "context",
				Revision:     "context-r1",
				Payload:      testBytes([]byte(`{"@context":{}}`), artifactmodel.ContextMediaType),
			}
			snapshot.bindings = []model.SchemaContextBinding{{ContextRevision: "context-r1"}}
			test.mutate(snapshot)

			// Verify package assembly preserves the expected classification without exposing a partial context list.
			result, err := New(snapshot).SchemaPackage(t.Context(), "1.0.0", "source")
			require.ErrorIs(t, err, test.want)
			assert.Empty(t, result.Value.Contexts)
			// Error metadata must still identify the current snapshot and successfully selected historical release.
			current, selected, ok := release.RequestMetadata(err)
			require.True(t, ok)
			assert.Equal(t, snapshot.current, current)
			assert.Equal(t, "1.0.0", selected)
		})
	}
}

// TestArtifactReadsPreserveFailureScope verifies current, selected-release,
// and artifact failures retain only versions resolved before the failure.
func TestArtifactReadsPreserveFailureScope(t *testing.T) {
	// Fail successive resolution phases and specify which selected-version metadata is safe to expose afterward.
	for _, test := range []struct {
		operation string
		selected  string
		want      error
	}{
		{operation: "current", want: context.DeadlineExceeded},
		{operation: "release", want: ErrReleaseNotFound},
		{operation: "artifact/schema/source", selected: "1.0.0", want: context.DeadlineExceeded},
	} {
		// Use a missing-release sentinel only for release selection; other phases fail with a deadline error.
		snapshot := newServiceSnapshot()
		cause := error(context.DeadlineExceeded)
		if test.operation == "release" {
			cause = postgres.ErrNotFound
		}
		snapshot.failures[test.operation] = cause

		// Verify the public artifact lookup reports the phase-specific error classification.
		_, err := New(snapshot).GetReleaseArtifact(t.Context(), "1.0.0", "schema", "source")
		require.ErrorIs(t, err, test.want)

		// Verify the current pointer survives while the selected version appears only after successful release resolution.
		current, selected, ok := release.RequestMetadata(err)
		require.True(t, ok)
		assert.Equal(t, snapshot.current, current)
		assert.Equal(t, test.selected, selected)
	}
}

// TestMappingAssemblyRejectsMissingPrograms verifies missing program metadata fails before resource-byte loads.
// Mismatched resource ownership also fails integrity checks.
func TestMappingAssemblyRejectsMissingPrograms(t *testing.T) {
	// Obtain validated mapping metadata before directly exercising the package assembly phase.
	snapshot := newServiceSnapshot()
	mapping, err := loadSourceMapping(t.Context(), snapshot, "1.0.0", "mapping", make(schemaMetadataCache))
	require.NoError(t, err)

	// Remove declared program resources and verify assembly fails before attempting any program-content reads.
	mapping.Descriptor.Resources = nil
	_, err = assembleSourceMappingPackage(t.Context(), snapshot, "1.0.0", mapping)
	require.ErrorIs(t, err, postgres.ErrInconsistentState)
	assert.Zero(t, snapshot.resourceReads)

	// Independently verify the resource ownership guard rejects content returned for a different revision.
	require.ErrorIs(t, EnsureResourceOwner(model.Resource{ArtifactRevision: "other"}, "expected"), postgres.ErrInconsistentState)
}

// TestDescriptorReadsPreserveCompleteMetadata verifies complete selected and immutable
// descriptors, release-scoped links, exact content, URI resolution, and ownership guards.
func TestDescriptorReadsPreserveCompleteMetadata(t *testing.T) {
	// Reuse a consistent fixture to compare selected-release
	// descriptors with immutable reads and related content routes.
	snapshot := newServiceSnapshot()
	service := New(snapshot)

	// Verify the selected descriptor includes exact artifact metadata,
	// resources, dependencies, and the release-scoped source type.
	selected, err := service.ReleaseDescriptor(t.Context(), "1.0.0", "source-mapping", "mapping")
	require.NoError(t, err)
	assert.Equal(t, snapshot.artifacts["mapping-r1"], selected.Value.Artifact)
	assert.Equal(t, snapshot.resources["mapping-r1"], selected.Value.Resources)
	assert.Equal(t, snapshot.dependencies["mapping-r1"], selected.Value.Dependencies)
	assert.Equal(t, "source", selected.Value.SourceArtifactType)

	// Verify immutable lookup preserves artifact identity without exposing release-dependent links or a selected version.
	immutable, err := service.ImmutableDescriptor(t.Context(), "mapping-r1")
	require.NoError(t, err)
	assert.Equal(t, selected.Value.Artifact, immutable.Value.Artifact)
	assert.Empty(t, immutable.Value.SourceArtifactType, "immutable metadata must not contain release-dependent links")
	assert.Empty(t, immutable.Selected)

	// Verify list enrichment produces the same selected descriptor and carries the current snapshot metadata.
	page, err := service.List(t.Context(), "1.0.0", model.ArtifactFilter{}, nil, nil, 2)
	require.NoError(t, err)
	assert.Equal(t, snapshot.current, page.Current)
	assert.Equal(t, []model.Descriptor{selected.Value}, page.Items)

	// Verify direct artifact and named-resource reads return the fixture values without losing content bytes.
	value, err := service.GetArtifact(t.Context(), "source-r1")
	require.NoError(t, err)
	assert.Equal(t, snapshot.artifacts["source-r1"], value.Value)
	resource, err := service.GetResource(t.Context(), "mapping-r1", "program.bin")
	require.NoError(t, err)
	assert.Equal(t, snapshot.resources["mapping-r1"][0], resource.Value)

	// Verify URI resolution retains the selected release and resolves to the expected source revision.
	uri, err := service.ResolveURI(t.Context(), "1.0.0", "https://example.test/schema")
	require.NoError(t, err)
	assert.Equal(t, "source-r1", uri.Value.ArtifactRevision)
	assert.Equal(t, "1.0.0", uri.Selected)

	// Accept matching canonical coordinates and resource ownership, but reject an alternate logical artifact path.
	require.NoError(t, ValidateCanonical(value.Value, "schema", "source", "source-r1"))
	require.ErrorIs(t, ValidateCanonical(value.Value, "schema", "target", "source-r1"), postgres.ErrNotFound)
	require.NoError(t, EnsureResourceOwner(resource.Value, "mapping-r1"))
}

// TestMappingCollectionsAndMetadataUseCompleteSnapshots verifies collections share
// enriched metadata and complete packages while lookahead sentinels remain metadata-only.
func TestMappingCollectionsAndMetadataUseCompleteSnapshots(t *testing.T) {
	// Load single-mapping metadata as the reference value for collection enrichment.
	snapshot := newServiceSnapshot()
	service := New(snapshot)
	metadata, err := service.SourceMappingMetadata(t.Context(), "1.0.0", "mapping")
	require.NoError(t, err)

	// Request a filtered continuation page and verify its mapping matches the individually validated metadata.
	last := "before-mapping"
	items, err := service.SourceMappings(
		t.Context(),
		"1.0.0",
		model.ArtifactFilter{Kind: "source-mapping", SourceArtifactType: "source", TargetArtifactType: "target"},
		&last,
		2,
	)
	require.NoError(t, err)
	assert.Equal(t, []model.SourceMapping{metadata.Value}, items.Value)

	// Verify package collection assembly preserves that descriptor and also supplies the referenced program.
	packages, err := service.SourceMappingPackages(
		t.Context(),
		"1.0.0",
		model.ArtifactFilter{SourceArtifactType: "source"},
		&last,
		2,
	)
	require.NoError(t, err)
	require.Len(t, packages.Value, 1)
	assert.Equal(t, metadata.Value.Descriptor, packages.Value[0].Mapping)
	assert.Len(t, packages.Value[0].Programs, 1)

	// The extra keyset item is a lookahead sentinel, not an eagerly assembled package.
	sentinel, err := service.SourceMappingPackages(
		t.Context(),
		"1.0.0",
		model.ArtifactFilter{SourceArtifactType: "source"},
		nil,
		1,
	)
	require.NoError(t, err)
	require.Len(t, sentinel.Value, 1)
	assert.Empty(t, sentinel.Value[0].Programs)
	assert.Equal(t, "mapping-r1", sentinel.Value[0].Mapping.Artifact.Revision)
}

// TestHistoryBindsSnapshotCeilingAndRejectsMissingHistory verifies explicit continuation
// ceilings override current state and absent logical history returns ErrNotFound.
func TestHistoryBindsSnapshotCeilingAndRejectsMissingHistory(t *testing.T) {
	// Arrange one history entry and an explicit caller-supplied activation ceiling distinct from current snapshot state.
	snapshot := newServiceSnapshot()
	snapshot.history = []model.ReleaseArtifact{
		{
			SchemaVersion:      "1.0.0",
			Kind:               "schema",
			ArtifactType:       "source",
			ArtifactRevision:   "source-r1",
			ActivationSequence: 1,
		},
	}
	ceiling := release.PageSnapshot{SchemaVersion: "1.0.0", Sequence: 7}
	snapshot.current.SnapshotSequence = 9

	// Request history using the explicit ceiling and verify the query and response retain that boundary.
	result, err := New(snapshot).History(t.Context(), "schema", "source", nil, &ceiling, 2)
	require.NoError(t, err)
	require.Len(t, result.Value, 1)
	assert.Equal(t, snapshot.history[0], result.Value[0].ReleaseArtifact)
	assert.Equal(t, snapshot.artifacts["source-r1"].CreatedUnderSchemaVersion, result.Value[0].CreatedUnderSchemaVersion)
	assert.Equal(t, ceiling, result.Snapshot)
	assert.Equal(t, snapshot.current, result.Current)
	assert.Equal(t, ceiling.Sequence, snapshot.historyMaximum)

	// Remove history and omit the continuation ceiling to exercise initial-page defaults and the not-found response.
	snapshot.history = nil
	_, err = New(snapshot).History(t.Context(), "schema", "source", nil, nil, 2)
	require.ErrorIs(t, err, postgres.ErrNotFound)
	assert.Equal(t, snapshot.current.SnapshotSequence, snapshot.historyMaximum)
}

// TestHistoryEnrichesOnlyReturnedItems checks atomic enrichment without resolving the pagination sentinel.
func TestHistoryEnrichesOnlyReturnedItems(t *testing.T) {
	// Give two returned selections distinct creation versions and an unreachable lookahead revision.
	snapshot := newServiceSnapshot()
	for revision, version := range map[string]string{"source-r1": "1.0.0", "source-r2": "2.0.0"} {
		value := snapshot.artifacts["source-r1"]
		value.Revision, value.CreatedUnderSchemaVersion = revision, version
		snapshot.artifacts[revision] = value
	}
	snapshot.history = []model.ReleaseArtifact{
		{SchemaVersion: "2.0.0", ArtifactRevision: "source-r2", ActivationSequence: 3},
		{SchemaVersion: "1.0.0", ArtifactRevision: "source-r1", ActivationSequence: 2},
		{SchemaVersion: "0.1.0", ArtifactRevision: "unreachable-sentinel", ActivationSequence: 1},
	}

	// Assemble two response items plus lookahead, then verify every returned creation version uses one snapshot.
	result, err := New(snapshot).History(t.Context(), "schema", "source", nil, nil, 3)
	require.NoError(t, err)
	require.Len(t, result.Value, 3)
	assert.Equal(t, 1, snapshot.reads)
	assert.Equal(t, "2.0.0", result.Value[0].CreatedUnderSchemaVersion)
	assert.Equal(t, "1.0.0", result.Value[1].CreatedUnderSchemaVersion)
	assert.Equal(t, snapshot.history[2], result.Value[2].ReleaseArtifact)
	assert.Empty(t, result.Value[2].CreatedUnderSchemaVersion)

	// Fail enrichment after the first item succeeds and require an empty result with the original error metadata.
	snapshot.failures["revision/source-r1"] = postgres.ErrInconsistentState
	result, err = New(snapshot).History(t.Context(), "schema", "source", nil, nil, 3)
	require.ErrorIs(t, err, postgres.ErrInconsistentState)
	assert.Nil(t, result.Value)
	assert.Equal(t, 2, snapshot.reads)
	current, selected, ok := release.RequestMetadata(err)
	require.True(t, ok)
	assert.Equal(t, snapshot.current, current)
	assert.Empty(t, selected)
}

// TestArtifactOperationsPropagateLateFailures verifies each descriptor, collection,
// history, content, and catalog operation preserves late causes within one snapshot.
func TestArtifactOperationsPropagateLateFailures(t *testing.T) {
	// Pair each public read path with a failure after snapshot entry,
	// including descriptor enrichment and content retrieval.
	for _, test := range []struct {
		name, failure string
		read          func(context.Context, *Service) error
	}{
		{
			name:    "descriptor dependencies",
			failure: "dependencies/mapping-r1",
			read: func(ctx context.Context, s *Service) error {
				// Exercise dependency enrichment after resolving the selected mapping artifact and its resources.
				_, err := s.ReleaseDescriptor(ctx, "1.0.0", "source-mapping", "mapping")
				return err
			},
		},
		{
			name:    "descriptor mapping",
			failure: "mapping",
			read: func(ctx context.Context, s *Service) error {
				// Exercise release-dependent source-type enrichment after the generic descriptor fields load.
				_, err := s.ReleaseDescriptor(ctx, "1.0.0", "source-mapping", "mapping")
				return err
			},
		},
		{
			name:    "immutable resources",
			failure: "resources/source-r1",
			read: func(ctx context.Context, s *Service) error {
				// Exercise resource metadata retrieval for an immutable artifact without selecting a release.
				_, err := s.ImmutableDescriptor(ctx, "source-r1")
				return err
			},
		},
		{
			name:    "list",
			failure: "list",
			read: func(ctx context.Context, s *Service) error {
				// Fail candidate selection before any per-artifact list enrichment occurs.
				_, err := s.List(ctx, "1.0.0", model.ArtifactFilter{}, nil, nil, 2)
				return err
			},
		},
		{
			name:    "list resources",
			failure: "resources/mapping-r1",
			read: func(ctx context.Context, s *Service) error {
				// Fail resource enrichment after the mapping candidate has been selected.
				_, err := s.List(ctx, "1.0.0", model.ArtifactFilter{}, nil, nil, 2)
				return err
			},
		},
		{
			name:    "list dependencies",
			failure: "dependencies/mapping-r1",
			read: func(ctx context.Context, s *Service) error {
				// Fail dependency enrichment after the candidate's resource metadata loads.
				_, err := s.List(ctx, "1.0.0", model.ArtifactFilter{}, nil, nil, 2)
				return err
			},
		},
		{
			name:    "list mapping",
			failure: "mapping",
			read: func(ctx context.Context, s *Service) error {
				// Fail source-type enrichment for a mapping descriptor within the generic artifact list.
				_, err := s.List(ctx, "1.0.0", model.ArtifactFilter{}, nil, nil, 2)
				return err
			},
		},
		{
			name:    "mappings list",
			failure: "list",
			read: func(ctx context.Context, s *Service) error {
				// Fail mapping candidate selection before metadata validation begins.
				_, err := s.SourceMappings(ctx, "1.0.0", model.ArtifactFilter{}, nil, 2)
				return err
			},
		},
		{
			name:    "mappings load",
			failure: "resources/mapping-r1",
			read: func(ctx context.Context, s *Service) error {
				// Fail mapping metadata validation while loading its declared program resources.
				_, err := s.SourceMappings(ctx, "1.0.0", model.ArtifactFilter{}, nil, 2)
				return err
			},
		},
		{
			name:    "packages list",
			failure: "list",
			read: func(ctx context.Context, s *Service) error {
				// Resolve the source schema, then fail package candidate selection before assembling content.
				_, err := s.SourceMappingPackages(ctx, "1.0.0", model.ArtifactFilter{SourceArtifactType: "source"}, nil, 2)
				return err
			},
		},
		{
			name:    "history",
			failure: "history",
			read: func(ctx context.Context, s *Service) error {
				// Fail the bounded history query after current-release visibility resolves.
				_, err := s.History(ctx, "schema", "source", nil, nil, 2)
				return err
			},
		},
		{
			name:    "artifact",
			failure: "revision/source-r1",
			read:    func(ctx context.Context, s *Service) error { _, err := s.GetArtifact(ctx, "source-r1"); return err },
		},
		{
			name:    "resource",
			failure: "resource",
			read: func(ctx context.Context, s *Service) error {
				// Fail named program-content retrieval after entering the immutable read path.
				_, err := s.GetResource(ctx, "mapping-r1", "program.bin")
				return err
			},
		},
		{
			name:    "URI",
			failure: "uri",
			read: func(ctx context.Context, s *Service) error {
				// Fail catalog resolution after the requested release has been selected.
				_, err := s.ResolveURI(ctx, "1.0.0", "https://example.test/schema")
				return err
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Inject a unique cause into one late lookup on an otherwise valid fixture.
			snapshot := newServiceSnapshot()
			cause := errors.New("late operation failure")
			snapshot.failures[test.failure] = cause

			// Verify the selected operation preserves its cause without opening another snapshot.
			err := test.read(t.Context(), New(snapshot))
			require.ErrorIs(t, err, cause)
			assert.Equal(t, 1, snapshot.reads)
		})
	}
}
