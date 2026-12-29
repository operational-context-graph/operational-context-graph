package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

// projectionMappingFixture builds fresh inputs with one condition and transformation sharing an opaque program resource.
// Each caller owns its slices and pointers, so mutation cases remain independent.
func projectionMappingFixture() (manifest.Manifest, artifact.Artifact, sourcemapping.Descriptor) {
	// Give source and canonical target schemas distinct identities while sharing one opaque program binding.
	program := sourcemapping.ProgramReference{
		ProgramRef:    "shared.bin",
		ProgramDigest: manifestDigest([]byte("opaque")),
	}
	source := artifact.Artifact{
		Kind:        artifact.KindSchema,
		Type:        "incoming",
		Revision:    "source-r1",
		SchemaClass: artifact.SchemaClassSource,
	}
	target := artifact.Artifact{
		Kind:        artifact.KindSchema,
		Type:        "device",
		Revision:    "target-r1",
		SchemaClass: artifact.SchemaClassEntity,
	}

	// Declare exact schema dependencies and the program resource selected by both descriptor execution phases.
	item := artifact.Artifact{
		Kind:         artifact.KindSourceMapping,
		Type:         "device-mapping",
		Revision:     "mapping-r1",
		TargetSchema: "1.0.0",
		Dependencies: []artifact.Dependency{
			{
				Kind:     source.Kind,
				Type:     source.Type,
				Revision: source.Revision,
			},
			{
				Kind:     target.Kind,
				Type:     target.Type,
				Revision: target.Revision,
			},
		},
		Resources: []artifact.Resource{
			{
				Name:   program.ProgramRef,
				Role:   "program",
				Digest: program.ProgramDigest,
			},
		},
	}

	// Align descriptor identity, engine, source, condition, and target references with the selected artifact metadata.
	descriptor := sourcemapping.Descriptor{
		ID:           item.Type,
		SourceSchema: sourcemapping.SchemaReference{ID: source.Type, Revision: source.Revision},
		Engine:       sourcemapping.Engine{Language: "opaque", LanguageVersion: "1.0.0", ExecutionProfile: "publisher"},
		Programs: sourcemapping.Programs{
			Condition: &program,
			Transformations: []sourcemapping.Transformation{
				{
					ProgramReference: program,
					TargetSchema:     sourcemapping.SchemaReference{ID: target.Type, Version: item.TargetSchema},
					Cardinality:      sourcemapping.CardinalityOne,
				},
			},
		},
	}
	return manifest.Manifest{SchemaVersion: "1.0.0", Artifacts: []artifact.Artifact{source, target, item}}, item, descriptor
}

// TestMappingProjectionPreservesSharedBindings verifies exact projection rows for shared condition and transformation resources.
// Removing the optional condition clears only its projected binding fields.
func TestMappingProjectionPreservesSharedBindings(t *testing.T) {
	// Derive projection rows for one program shared by a condition and transformation.
	t.Parallel()
	value, item, descriptor := projectionMappingFixture()
	rows, err := mappingDescriptorProjection(value, item, descriptor)
	require.NoError(t, err)

	// Assert every projected coordinate, including the semantic transformation ordinal and both copies of the shared digest.
	digest := item.Resources[0].Digest
	require.Equal(t, []string{
		projectionRow("mapping", "mapping-r1", "incoming", "source-r1", "1.0.0", "opaque", "1.0.0", "publisher", "shared.bin", digest),
		projectionRow("transformation", "mapping-r1", "0", "device", "target-r1", "one", "shared.bin", digest, "", ""),
	}, rows)

	// Remove only the optional condition; its empty projected fields must not invalidate the still-referenced program.
	descriptor.Programs.Condition = nil
	rows, err = mappingDescriptorProjection(value, item, descriptor)
	require.NoError(t, err)
	require.Equal(t, projectionRow("mapping", "mapping-r1", "incoming", "source-r1", "1.0.0", "opaque", "1.0.0", "publisher", "", ""), rows[0])
}

// TestMappingProjectionRejectsInconsistentBindings changes one identity, dependency, target, or program binding per case.
// Every inconsistency returns the stable error without exposing partial projection rows.
func TestMappingProjectionRejectsInconsistentBindings(t *testing.T) {
	// Define isolated identity, dependency, target-class, and program-reference violations against a consistent baseline.
	t.Parallel()
	for _, test := range []struct {
		name   string
		mutate func(*manifest.Manifest, *artifact.Artifact, *sourcemapping.Descriptor)
	}{
		{
			name: "mapping identity",
			mutate: func(_ *manifest.Manifest, _ *artifact.Artifact, descriptor *sourcemapping.Descriptor) {
				// Make descriptor identity disagree with its selected mapping type.
				descriptor.ID = "other"
			},
		},
		{
			name: "missing source dependency",
			mutate: func(_ *manifest.Manifest, item *artifact.Artifact, _ *sourcemapping.Descriptor) {
				// Leave the source selected but remove the mapping's declaration of that dependency.
				item.Dependencies = item.Dependencies[1:]
			},
		},
		{
			name: "source revision mismatch",
			mutate: func(_ *manifest.Manifest, _ *artifact.Artifact, descriptor *sourcemapping.Descriptor) {
				// Retain the source type while pointing the descriptor at an undeclared revision.
				descriptor.SourceSchema.Revision = "other-r1"
			},
		},
		{
			name: "source not selected",
			mutate: func(value *manifest.Manifest, _ *artifact.Artifact, _ *sourcemapping.Descriptor) {
				// Keep the declared dependency but remove its source revision from release selections.
				value.Artifacts = value.Artifacts[1:]
			},
		},
		{
			name: "target not canonical",
			mutate: func(value *manifest.Manifest, _ *artifact.Artifact, _ *sourcemapping.Descriptor) {
				// Change the selected target to a source class that cannot serve as a canonical transformation target.
				value.Artifacts[1].SchemaClass = artifact.SchemaClassSource
			},
		},
		{
			name: "target version mismatch",
			mutate: func(_ *manifest.Manifest, _ *artifact.Artifact, descriptor *sourcemapping.Descriptor) {
				// Explicitly request a target version different from the mapping artifact's target release.
				descriptor.Programs.Transformations[0].TargetSchema.Version = "2.0.0"
			},
		},
		{
			name: "missing target dependency",
			mutate: func(_ *manifest.Manifest, item *artifact.Artifact, _ *sourcemapping.Descriptor) {
				// Retain source evidence while removing the transformation target dependency.
				item.Dependencies = item.Dependencies[:1]
			},
		},
		{
			name: "condition name mismatch",
			mutate: func(_ *manifest.Manifest, _ *artifact.Artifact, descriptor *sourcemapping.Descriptor) {
				// Point the condition at a program name absent from declared resources.
				descriptor.Programs.Condition.ProgramRef = "missing.bin"
			},
		},
		{
			name: "condition digest mismatch",
			mutate: func(_ *manifest.Manifest, _ *artifact.Artifact, descriptor *sourcemapping.Descriptor) {
				// Keep the resource name but break its exact digest binding.
				descriptor.Programs.Condition.ProgramDigest = manifestDigest(nil)
			},
		},
		{
			name: "resource role mismatch",
			mutate: func(_ *manifest.Manifest, item *artifact.Artifact, _ *sourcemapping.Descriptor) {
				// A matching name and digest cannot authorize a resource without the program role.
				item.Resources[0].Role = "metadata"
			},
		},
		{
			name: "transformation program mismatch",
			mutate: func(_ *manifest.Manifest, _ *artifact.Artifact, descriptor *sourcemapping.Descriptor) {
				// Leave condition binding valid while breaking the transformation's program reference.
				descriptor.Programs.Transformations[0].ProgramRef = "missing.bin"
			},
		},
		{
			name: "unreferenced program",
			mutate: func(_ *manifest.Manifest, item *artifact.Artifact, _ *sourcemapping.Descriptor) {
				// Add otherwise valid program metadata that no descriptor phase references.
				extra := item.Resources[0]
				extra.Name = "unused.bin"
				item.Resources = append(item.Resources, extra)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Mutate fresh caller-owned inputs so each rejection exercises only its designated inconsistency.
			value, item, descriptor := projectionMappingFixture()
			test.mutate(&value, &item, &descriptor)

			// Reject the complete projection rather than returning rows derived before the invalid reference was encountered.
			rows, err := mappingDescriptorProjection(value, item, descriptor)
			require.ErrorIs(t, err, ErrInconsistentState)
			require.Nil(t, rows, "invalid projections must not expose partial rows")
		})
	}
}

// TestVerifyProjectionRows verifies indexed rows against authoritative manifest content.
func TestVerifyProjectionRows(t *testing.T) {
	// Cover valid empty and populated families alongside missing, duplicate, altered, and unexpected indexed rows.
	t.Parallel()
	for _, test := range []struct {
		name   string
		family model.ProjectionFamily
		mutate func(*queryTestRows)
		want   error
	}{
		{name: "single release row", family: model.ProjectionRelease},
		{name: "empty bindings", family: model.ProjectionBinding},
		{name: "empty resources", family: model.ProjectionResource},
		{name: "empty dependencies", family: model.ProjectionDependency},
		{name: "empty mappings", family: model.ProjectionSourceMapping},
		{
			name:   "missing release row",
			family: model.ProjectionRelease,
			mutate: func(rows *queryTestRows) {
				// Remove required release evidence while keeping the authoritative manifest unchanged.
				rows.values = nil
			},
			want: ErrInconsistentState,
		},
		{
			name:   "extra release row",
			family: model.ProjectionRelease,
			mutate: func(rows *queryTestRows) {
				// Duplicate a matching row to prove comparison checks complete multiplicity, not only row membership.
				rows.values = append(rows.values, rows.values[0])
			},
			want: ErrInconsistentState,
		},
		{
			name:   "altered release row",
			family: model.ProjectionRelease,
			mutate: func(rows *queryTestRows) {
				// Replace a valid indexed value without modifying authoritative release bytes.
				rows.values[0][0] = projectionRow("altered")
			},
			want: ErrInconsistentState,
		},
		{
			name:   "unexpected binding",
			family: model.ProjectionBinding,
			mutate: func(rows *queryTestRows) {
				// Add a relationship absent from the authoritative initial manifest.
				rows.values = [][]any{{projectionRow("unexpected-schema", "unexpected-context")}}
			},
			want: ErrInconsistentState,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Arrange matching authority and indexed rows before applying the optional disagreement.
			tx := new(queryTestTx)
			tx.Test(t)
			rows := expectVerifiedProjection(t, tx, test.family)
			if test.mutate != nil {
				test.mutate(rows)
			}

			// Verify the expected integrity classification, complete mock usage, and row-cursor cleanup.
			err := (&Snapshot{tx: tx}).VerifyProjection(t.Context(), "1.0.0", test.family)
			require.ErrorIs(t, err, test.want)
			tx.AssertExpectations(t)
			require.True(t, rows.closed)
		})
	}
}

// TestProjectionRowsNormalizesPrefixIdentifiers verifies encoded ordering across collection families.
func TestProjectionRowsNormalizesPrefixIdentifiers(t *testing.T) {
	t.Parallel()
	for _, family := range []model.ProjectionFamily{
		model.ProjectionArtifact,
		model.ProjectionResource,
		model.ProjectionDependency,
		model.ProjectionBinding,
		model.ProjectionURI,
		model.ProjectionStorage,
		model.ProjectionSourceMapping,
	} {
		t.Run(string(family), func(t *testing.T) {
			// Arrange a transaction that returns rows in SQL tuple order rather than encoded comparison order.
			tx := new(queryTestTx)
			tx.Test(t)
			query, err := projectionQuery(family)
			require.NoError(t, err)
			// SQL tuple order differs from encoded order when one field prefixes another.
			short := []string{"a", "", "", "", "", "", "", "", "", "", ""}
			if family == model.ProjectionArtifact {
				// Artifact rows include three independent immutable-coordinate and reachability fields beyond the shared prefix.
				short = append(short, "", "", "")
			}
			long := append([]string(nil), short...)
			long[0] = "aa"
			values := [][]any{{projectionRow(short...)}, {projectionRow(long...)}}
			if family == model.ProjectionSourceMapping {
				// Mapping queries return field arrays; other queries return already encoded rows.
				values = [][]any{{short}, {long}}
			}
			rows := &queryTestRows{values: values}
			tx.On("Query", mock.Anything, query, []any{"1.0.0"}).Return(rows, nil).Once()

			// Read through production normalization and require the same order used by authoritative projection rows.
			actual, err := projectionRows(t.Context(), tx, "1.0.0", family)
			require.NoError(t, err)
			require.Equal(t, []string{projectionRow(long...), projectionRow(short...)}, actual)
			// Confirm normalization consumes the expected query and closes its cursor.
			require.True(t, rows.closed)
			tx.AssertExpectations(t)
		})
	}
}

// TestArtifactVerifiesImmutableContent verifies artifact metadata, activated selections, and exact payload bytes.
func TestArtifactVerifiesImmutableContent(t *testing.T) {
	t.Parallel()
	selectionErr := errors.New("selection query failed")
	for _, test := range []struct {
		name             string
		metadataDrift    bool
		payloadDrift     bool
		missingSelection bool
		selectionErr     error
		want             error
	}{
		{name: "valid"},
		{name: "metadata drift", metadataDrift: true, want: ErrInconsistentState},
		{name: "missing selection", missingSelection: true, want: ErrNotFound},
		{name: "selection query failure", selectionErr: selectionErr, want: selectionErr},
		{name: "payload drift", payloadDrift: true, want: ErrInconsistentState},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Arrange visible content from the initial manifest, with independent metadata and payload mutations.
			tx := new(queryTestTx)
			tx.Test(t)
			payload := []byte("true")
			schemaClass := "entity-type"
			mediaType := "application/schema+json"
			if test.metadataDrift {
				mediaType = "application/json"
			}
			digest := manifestDigest(payload)
			if test.payloadDrift {
				// Keep the stored digest and size unchanged while altering bytes independently.
				payload = []byte("fals")
			}
			tx.On("QueryRow", mock.Anything, sqlContains("SELECT a.artifact_revision"), []any{"rev-1"}).Return(valueRow(
				"rev-1", "schema", "device", "1.0.0", &schemaClass, nil,
				"https://registry.example.test/v1/resources/schema/device/rev-1",
				mediaType, digest, int64(4), payload, nil,
			)).Once()

			// Discover activated selections before checking the artifact family against manifest authority.
			selections := &queryTestRows{values: [][]any{{"1.0.0"}}}
			if test.missingSelection {
				selections.values = nil
			}
			if !test.missingSelection && test.selectionErr == nil {
				rows := expectVerifiedProjection(t, tx, model.ProjectionArtifact)
				if test.metadataDrift {
					// Metadata disagreement must fail even when exact-byte integrity remains valid.
					fields := strings.Split(rows.values[0][0].(string), ":")
					fields[7] = hex.EncodeToString([]byte(mediaType))
					rows.values[0][0] = strings.Join(fields, ":")
				}
			}
			tx.On("Query", mock.Anything, sqlContains("SELECT DISTINCT selection.schema_version"), []any{"rev-1"}).Return(selections, test.selectionErr).Once()

			// Require complete failure without leaked content, or exact content after successful verification.
			if test.want == nil || test.payloadDrift {
				tx.On("QueryRow", mock.Anything, sqlContains("SELECT EXISTS (SELECT 1 FROM schema_registry.activated_revision_reachability"), []any{"rev-1"}).Return(valueRow(true)).Once()
			}
			value, err := (&Snapshot{tx: tx}).Artifact(t.Context(), "rev-1")
			require.ErrorIs(t, err, test.want)
			if test.want != nil {
				require.Empty(t, value)
			} else {
				require.Equal(t, payload, value.Payload.Bytes)
				require.Equal(t, "rev-1", value.Revision)
			}
			// Verify selection cursor cleanup and complete use of the arranged database phases.
			if test.selectionErr == nil {
				require.True(t, selections.closed)
			}
			tx.AssertExpectations(t)
		})
	}
}

// TestHistoryMembershipUsesAuthoritativeManifests detects deleted selections independently of returned history rows.
func TestHistoryMembershipUsesAuthoritativeManifests(t *testing.T) {
	// Load and canonicalize an independent authoritative fixture before arranging any simulated database rows.
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "fixtures", "manifest", "valid-initial.json"))
	require.NoError(t, err)
	raw, err = jcs.Transform(raw)
	require.NoError(t, err)
	revision, different := "rev-1", "other-r1"
	cause := errors.New("history read failed")
	for _, test := range []struct {
		name     string
		typeName string
		selected *string
		phase    string
		want     error
	}{
		// Valid membership and legitimate absence establish successful baselines before introducing projection defects.
		{name: "matching membership", typeName: "device", selected: &revision},
		{name: "genuinely absent", typeName: "missing"},
		// Missing, extra, and changed selections must disagree with the manifest-derived revision.
		{name: "missing selection", typeName: "device", want: ErrInconsistentState},
		{name: "extra selection", typeName: "missing", selected: &revision, want: ErrInconsistentState},
		{name: "changed selection", typeName: "device", selected: &different, want: ErrInconsistentState},
		// Parsing, query, scan, and terminal iteration failures exercise separate failure phases.
		{name: "malformed manifest", typeName: "device", selected: &revision, phase: "manifest", want: ErrInconsistentState},
		{name: "query failure", phase: "query", want: cause},
		{name: "scan failure", phase: "scan", want: cause},
		{name: "terminal failure", phase: "iteration", want: cause},
		// Correct requested membership must not conceal corruption elsewhere in the artifact family.
		{name: "other artifact drift", typeName: "device", selected: &revision, phase: "projection", want: ErrInconsistentState},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Start from one valid manifest-backed history row, then inject only the selected phase's defect.
			tx := new(queryTestTx)
			tx.Test(t)
			rows := &queryTestRows{values: [][]any{{"1.0.0", raw, test.selected}}}
			switch test.phase {
			case "manifest":
				rows.values[0][1] = []byte("{}")
			case "scan":
				rows.scanErr = cause
			case "iteration":
				rows.values = nil
				rows.rowErr = cause
			}
			// Configure query delivery separately from later parsing and row-iteration behavior.
			if test.phase == "query" {
				tx.On(
					"Query",
					mock.Anything,
					sqlContains("SELECT release.schema_version, release.manifest_bytes"),
					mock.Anything,
				).Return(nil, cause).Once()
			} else {
				tx.On(
					"Query",
					mock.Anything,
					sqlContains("SELECT release.schema_version, release.manifest_bytes"),
					[]any{"schema", test.typeName, int64(1)},
				).Return(rows, nil).Once()
			}
			// Only matched memberships proceed to full artifact projection verification after the history cursor closes.
			if test.name == "matching membership" || test.phase == "projection" {
				projection := expectVerifiedProjection(t, tx, model.ProjectionArtifact)
				if test.phase == "projection" {
					projection.values = nil
				}
			}
			// Require the intended classification, cursor cleanup, and complete consumption of mocked database calls.
			err := (&Snapshot{tx: tx}).verifyHistoryMembership(t.Context(), "schema", test.typeName, 1)
			require.ErrorIs(t, err, test.want)
			if test.phase != "query" {
				require.True(t, rows.closed)
			}
			tx.AssertExpectations(t)
		})
	}
}

// TestReleaseArtifactsVerifiesDependencyMembership checks dependency evidence before filtered page selection.
func TestReleaseArtifactsVerifiesDependencyMembership(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("dependency projection unavailable")
	for _, test := range []struct {
		name    string
		filter  model.ArtifactFilter
		corrupt bool
		want    error
	}{
		{name: "unfiltered"},
		{name: "valid empty membership", filter: model.ArtifactFilter{DependsOnRevision: "rev-1"}},
		{name: "unexpected dependency", filter: model.ArtifactFilter{DependsOnRevision: "rev-1"}, corrupt: true, want: ErrInconsistentState},
		{name: "dependency query failure", filter: model.ArtifactFilter{DependsOnRevision: "rev-1"}, want: queryErr},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Arrange valid artifact selections and verify dependencies only when they determine collection membership.
			tx := new(queryTestTx)
			tx.Test(t)
			expectVerifiedProjection(t, tx, model.ProjectionArtifact)
			if errors.Is(test.want, queryErr) {
				// Preserve operational causes and stop before selection when dependency evidence cannot be read.
				query, err := projectionQuery(model.ProjectionDependency)
				require.NoError(t, err)
				tx.On(
					"QueryRow",
					mock.Anything,
					sqlContains("SELECT EXISTS (SELECT 1 FROM schema_registry.releases"),
					[]any{"1.0.0"},
				).Return(valueRow(true)).Once()
				tx.On(
					"Query",
					mock.Anything,
					query,
					[]any{"1.0.0"},
				).Return(nil, queryErr).Once()
			} else if test.filter.DependsOnRevision != "" {
				rows := expectVerifiedProjection(t, tx, model.ProjectionDependency)
				if test.corrupt {
					// Add a relationship absent from the authoritative manifest without changing artifact selections.
					rows.values = [][]any{{projectionRow("rev-1", "schema", "device", "rev-1")}}
				}
			}
			if test.want == nil {
				// Only verified membership may reach the filtered metadata query, which returns an empty page here.
				tx.On("Query", mock.Anything, sqlContains("SELECT a.artifact_revision"), []any{
					"1.0.0", (*string)(nil), (*string)(nil), "", "", "", test.filter.DependsOnRevision, "", "", "", "", 1,
				}).Return(&queryTestRows{}, nil).Once()
			}

			// Reject corrupt membership without running selection or exposing a partial artifact page.
			items, err := (&Snapshot{tx: tx}).ReleaseArtifacts(t.Context(), "1.0.0", test.filter, nil, nil, 1)
			require.ErrorIs(t, err, test.want)
			if test.want != nil {
				require.Nil(t, items)
			} else {
				require.NotNil(t, items)
				require.Empty(t, items)
			}
			tx.AssertExpectations(t)
		})
	}
}

// TestDirectProjectionRejectsWriterFingerprint verifies producer metadata cannot authorize rows that disagree with the manifest.
func TestDirectProjectionRejectsWriterFingerprint(t *testing.T) {
	// Construct an unauthorized relationship and a producer-controlled fingerprint that claims to endorse it.
	t.Parallel()
	wrongRow := projectionRow("unexpected-schema", "unexpected-context")
	fingerprint := sha256.Sum256([]byte(wrongRow))
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "fixtures", "manifest", "valid-initial.json"))
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(raw, &document))
	// Namespaced extensions are producer-controlled data, not verification authority.
	document["extensions"] = map[string]any{"org.example.writer-fingerprint": hex.EncodeToString(fingerprint[:])}
	raw, err = json.Marshal(document)
	require.NoError(t, err)
	// Keep the modified manifest canonical and valid so rejection specifically concerns unauthorized projected relationship rows.
	raw, err = jcs.Transform(raw)
	require.NoError(t, err)
	_, err = manifest.Parse(raw)
	require.NoError(t, err)

	// Return the claimed relationship from storage while retaining authoritative manifest bindings that do not include it.
	tx := new(queryTestTx)
	tx.Test(t)
	query, err := projectionQuery(model.ProjectionBinding)
	require.NoError(t, err)
	tx.On("QueryRow", mock.Anything, sqlContains("SELECT EXISTS"), []any{"1.0.0"}).Return(valueRow(true)).Once()
	tx.On("Query", mock.Anything, query, []any{"1.0.0"}).Return(&queryTestRows{values: [][]any{{wrongRow}}}, nil).Once()
	tx.On("QueryRow", mock.Anything, sqlContains("SELECT manifest_bytes"), []any{"1.0.0"}).Return(valueRow(raw)).Once()

	// Producer metadata cannot replace direct comparison against authoritative relationship content.
	err = (&Snapshot{tx: tx}).VerifyProjection(t.Context(), "1.0.0", model.ProjectionBinding)
	require.ErrorIs(t, err, ErrInconsistentState)
	tx.AssertExpectations(t)
}

// TestDirectProjectionReadFailures preserves deadline causes from both projection-row and authoritative-manifest reads.
func TestDirectProjectionReadFailures(t *testing.T) {
	// Fail indexed rows and authoritative manifest reads separately after successful activated visibility checks.
	t.Parallel()
	for _, stage := range []string{"projection rows", "manifest bytes"} {
		t.Run(stage, func(t *testing.T) {
			// Expect only reads reachable before the selected failure stage.
			tx := new(queryTestTx)
			tx.Test(t)
			query, err := projectionQuery(model.ProjectionBinding)
			require.NoError(t, err)
			tx.On("QueryRow", mock.Anything, sqlContains("SELECT EXISTS"), []any{"1.0.0"}).Return(valueRow(true)).Once()
			if stage == "projection rows" {
				tx.On("Query", mock.Anything, query, []any{"1.0.0"}).Return(nil, context.DeadlineExceeded).Once()
			} else {
				tx.On("Query", mock.Anything, query, []any{"1.0.0"}).Return(&queryTestRows{}, nil).Once()
				tx.On("QueryRow", mock.Anything, sqlContains("SELECT manifest_bytes"), []any{"1.0.0"}).Return(failingRow(context.DeadlineExceeded)).Once()
			}

			// Preserve deadline causes instead of misclassifying unavailable evidence as corrupt projection content.
			err = (&Snapshot{tx: tx}).VerifyProjection(t.Context(), "1.0.0", model.ProjectionBinding)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			tx.AssertExpectations(t)
		})
	}
}

// TestMappingDescriptorByteIntegrity verifies digest and size mismatches fail before parsing or returning projection rows.
func TestMappingDescriptorByteIntegrity(t *testing.T) {
	// Compare a valid descriptor with isolated manifest-declared digest and size mismatches.
	t.Parallel()
	for _, mismatch := range []string{"none", "digest", "size"} {
		t.Run(mismatch, func(t *testing.T) {
			// Serialize a valid descriptor whose schema and program references match the selected manifest artifacts.
			value, item, _ := projectionMappingFixture()
			payload, err := json.Marshal(map[string]any{
				"$schema": "https://example.test/source-mapping", "formatVersion": "0.1.0", "id": item.Type,
				"sourceSchema": map[string]any{"id": "incoming", "revision": "source-r1"},
				"engine":       map[string]any{"language": "opaque", "languageVersion": "1.0.0", "executionProfile": "publisher"},
				"programs": map[string]any{"transformations": []any{map[string]any{
					"programRef": "shared.bin", "programDigest": item.Resources[0].Digest, "cardinality": "one",
					"targetSchema": map[string]any{"id": "device", "version": "1.0.0"},
				}}},
			})
			require.NoError(t, err)

			// Bind the exact payload first, then corrupt only the declared coordinate selected by this case.
			item.Payload.Digest = manifestDigest(payload)
			item.Payload.Size = int64(len(payload))
			switch mismatch {
			case "digest":
				item.Payload.Digest = manifestDigest(nil)
			case "size":
				item.Payload.Size--
			}
			value.Artifacts[2] = item
			tx := new(queryTestTx)
			tx.Test(t)
			tx.On("QueryRow", mock.Anything, sqlContains("SELECT payload_bytes"), []any{"mapping-r1"}).Return(valueRow(payload)).Once()

			// Accept complete mapping and transformation rows only when exact stored bytes match the authoritative descriptor metadata.
			rows, err := sourceMappingProjectionRows(t.Context(), tx, value)
			if mismatch == "none" {
				require.NoError(t, err)
				require.Len(t, rows, 2)
			} else {
				require.ErrorIs(t, err, ErrInconsistentState)
				require.Nil(t, rows)
			}
			tx.AssertExpectations(t)
		})
	}
}

// TestMappingDescriptorReadFailures distinguishes missing required bytes from operational failures without returning partial rows.
func TestMappingDescriptorReadFailures(t *testing.T) {
	// Missing required descriptor content means corruption; cancellation and deadline failures retain their operational classifications.
	t.Parallel()
	for _, test := range []struct {
		name  string
		cause error
		want  error
	}{
		{name: "missing descriptor", cause: pgx.ErrNoRows, want: ErrInconsistentState},
		{name: "descriptor deadline", cause: context.DeadlineExceeded, want: context.DeadlineExceeded},
		{name: "descriptor cancellation", cause: context.Canceled, want: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Inject a failure while fetching the selected mapping's required descriptor bytes.
			value, _, _ := projectionMappingFixture()
			tx := new(queryTestTx)
			tx.Test(t)
			tx.On("QueryRow", mock.Anything, sqlContains("SELECT payload_bytes"), []any{"mapping-r1"}).Return(failingRow(test.cause)).Once()

			// Verify the expected cause and reject all projection rows when authoritative bytes cannot be loaded.
			rows, err := sourceMappingProjectionRows(t.Context(), tx, value)
			require.ErrorIs(t, err, test.want)
			require.Nil(t, rows)
			tx.AssertExpectations(t)
		})
	}
}

// TestValidBytesEnforcesExactSizeDigestAndProfile verifies empty and exact-limit content pass, but size, digest, and over-limit content fail.
func TestValidBytesEnforcesExactSizeDigestAndProfile(t *testing.T) {
	// Accept matching ordinary and empty content, but reject size or digest disagreement independently.
	value := []byte("x")
	assert.True(t, validBytes(value, 1, manifestDigest(value)))
	assert.True(t, validBytes(nil, 0, manifestDigest(nil)))
	assert.False(t, validBytes(value, 2, manifestDigest(value)))
	assert.False(t, validBytes(value, 1, manifestDigest([]byte("other"))))

	// Exercise the inclusive artifact-size boundary and reject content one byte beyond the profile limit.
	exact := make([]byte, 16*1024*1024)
	assert.True(t, validBytes(exact, int64(len(exact)), manifestDigest(exact)))
	over := make([]byte, len(exact)+1)
	assert.False(t, validBytes(over, int64(len(over)), manifestDigest(over)))
}

// TestArtifactProjectionRejectsMalformedExtensionRows verifies invalid projection encoding or extension JSON returns no partial rows and closes the cursor.
func TestArtifactProjectionRejectsMalformedExtensionRows(t *testing.T) {
	// Cover missing encoded fields, invalid hexadecimal extension bytes, and valid hex containing incomplete JSON.
	for _, value := range []string{"missing-fields", strings.Repeat(":", 10) + "zz:::", strings.Repeat(":", 10) + "7b:::"} {
		// Return each malformed value through the real projection-row normalization path.
		tx := new(queryTestTx)
		tx.Test(t)
		rows := &queryTestRows{values: [][]any{{value}}}
		query, err := projectionQuery(model.ProjectionArtifact)
		require.NoError(t, err)
		tx.On("Query", mock.Anything, query, []any{"1.0.0"}).Return(rows, nil).Once()

		// Verify corruption produces no partial rows and still closes the allocated cursor.
		items, err := projectionRows(t.Context(), tx, "1.0.0", model.ProjectionArtifact)
		require.ErrorIs(t, err, ErrInconsistentState)
		assert.Nil(t, items)
		assert.True(t, rows.closed)
		tx.AssertExpectations(t)
	}
}

// TestProjectionRowsRejectsUnknownFamilyBeforeQuery rejects unsupported projection families without executing database queries.
func TestProjectionRowsRejectsUnknownFamilyBeforeQuery(t *testing.T) {
	// Leave the transaction without expectations so any database access would fail immediately.
	t.Parallel()
	tx := new(queryTestTx)
	tx.Test(t)

	// Reject an unsupported family during static query selection, before executing any database operation.
	rows, err := projectionRows(context.Background(), tx, "1.0.0", model.ProjectionFamily("unknown"))
	require.ErrorContains(t, err, "unknown projection family")
	require.Nil(t, rows)
	require.Empty(t, tx.Calls)
}
