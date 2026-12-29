package postgres_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	storage "github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	"github.com/stretchr/testify/require"
)

// TestReadStoreSuite runs visibility, integrity, pagination, ancestry, and concurrent snapshot checks against migrated PostgreSQL.
func TestReadStoreSuite(t *testing.T) {
	// Run all store contract methods with shared container setup and per-test migration isolation.
	runPostgreSQLSuite(t, new(readStoreSuite))
}

// readStoreSuite owns isolated PostgreSQL fixtures for production read-store contract tests.
type readStoreSuite struct {
	PostgreSQLSuite
}

// newReadStore connects production readers to the suite's already populated, complete fixture state.
func (suite *readStoreSuite) newReadStore() *storage.Store {
	// Give this test its own pool and register cleanup before constructing the production read boundary.
	pool, err := pgxpool.New(suite.Context, suite.DatabaseURL)
	suite.Require().NoError(err)
	suite.T().Cleanup(pool.Close)
	// Use finite acquisition and transaction budgets while reading the suite's already populated fixture state.
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire: 5 * time.Second, Query: 5 * time.Second, Statement: 5 * time.Second,
		Lock: time.Second, IdleInTransaction: 5 * time.Second,
	})
	suite.Require().NoError(err)
	return store
}

// candidateStore persists a complete activated candidate release and supplies a bounded production read store with test-owned cleanup.
func (suite *readStoreSuite) candidateStore() *storage.Store {
	// Persist complete mapping candidates and explicitly supply their activated visibility state.
	t := suite.T()
	_, err := loadValidatedFixture(t, suite.Context, suite.Database, candidateFixture(t))
	require.NoError(t, err)
	require.NoError(t, prepopulateReadModelState(suite.Context, suite.Database, "8.0.0", map[string]int64{"8.0.0": 1}))
	// Give each caller a production pool with bounded operations and test-owned cleanup.
	pool, err := pgxpool.New(suite.Context, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           5 * time.Second,
		Query:             5 * time.Second,
		Statement:         5 * time.Second,
		Lock:              5 * time.Second,
		IdleInTransaction: 5 * time.Second,
	})
	require.NoError(t, err)
	return store
}

// requireReleaseProjectionFailure verifies valid release reads before introducing one release-family integrity defect.
func (suite *readStoreSuite) requireReleaseProjectionFailure(statement string, args ...any) {
	// Share the same integrity expectations between direct release reads and release collection reads.
	store := suite.candidateStore()
	reads := []struct {
		name string
		read func(context.Context, *storage.Snapshot) error
	}{
		{name: "release", read: func(ctx context.Context, snapshot *storage.Snapshot) error {
			release, err := snapshot.Release(ctx, "8.0.0")
			if err == nil {
				suite.Equal("8.0.0", release.SchemaVersion)
				suite.Equal(int64(1), release.ActivationSequence)
			}
			return err
		}},
		{name: "release page", read: func(ctx context.Context, snapshot *storage.Snapshot) error {
			releases, err := snapshot.ReleasesAt(ctx, nil, snapshot.CurrentState().SnapshotSequence, 1)
			if err == nil {
				suite.Require().Len(releases, 1)
				suite.Equal("8.0.0", releases[0].SchemaVersion)
				suite.Equal(int64(1), releases[0].ActivationSequence)
			}
			return err
		}},
	}
	// Prove both paths work before the caller's mutation introduces a projection defect.
	for _, read := range reads {
		suite.Require().NoError(store.Read(suite.Context, read.read), read.name)
	}
	// Apply the defect outside the read store, then require both paths to reject inconsistent state.
	_, err := suite.Database.ExecContext(suite.Context, statement, args...)
	suite.Require().NoError(err)
	for _, read := range reads {
		suite.ErrorIs(store.Read(suite.Context, read.read), storage.ErrInconsistentState, read.name)
	}
}

// TestReleaseMetadataDrift verifies release columns cannot diverge from the authoritative manifest.
func (suite *readStoreSuite) TestReleaseMetadataDrift() {
	// Change projected source metadata; the helper checks valid baselines and both release read paths afterward.
	suite.requireReleaseProjectionFailure(
		`UPDATE schema_registry.releases SET source_commit = $1 WHERE schema_version = $2`,
		strings.Repeat("b", 40),
		"8.0.0",
	)
}

// TestImmutableArtifactIdentityDrift rejects changes to artifact coordinates while release selections remain unchanged.
func (suite *readStoreSuite) TestImmutableArtifactIdentityDrift() {
	// Build a complete candidate release and enumerate selected, collection, and immutable storage reads.
	store := suite.candidateStore()
	reads := []struct {
		name string
		read func(context.Context, *storage.Snapshot) error
	}{
		{"selected", func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, err := snapshot.ReleaseArtifact(ctx, "8.0.0", "schema", "candidate-entity")
			return err
		}},
		{"metadata", func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, err := snapshot.ReleaseArtifactMetadata(ctx, "8.0.0", "schema", "candidate-entity")
			return err
		}},
		{"collection", func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, err := snapshot.ReleaseArtifacts(ctx, "8.0.0", model.ArtifactFilter{}, nil, nil, 1)
			return err
		}},
		{"immutable", func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, err := snapshot.Artifact(ctx, "candidate-entity-r1")
			return err
		}},
	}
	// Establish successful storage baselines so failures cannot come from an invalid fixture.
	for _, read := range reads {
		suite.Require().NoError(store.Read(suite.Context, read.read), read.name)
	}
	// Change only the immutable row's logical type, without bypassing any PostgreSQL constraint.
	_, err := suite.Database.ExecContext(suite.Context, `UPDATE schema_registry.artifacts SET artifact_type = 'changed-entity' WHERE artifact_revision = 'candidate-entity-r1'`)
	suite.Require().NoError(err)
	// Every affected read must detect the mismatch between immutable identity and authoritative selection coordinates.
	for _, read := range reads {
		suite.ErrorIs(store.Read(suite.Context, read.read), storage.ErrInconsistentState, read.name)
	}
}

// TestCandidateMappingsAndParameterizedFilters verifies exact resolved filters, shared source candidates, unique
// mapping results, and ordered transformation/cardinality metadata.
func (suite *readStoreSuite) TestCandidateMappingsAndParameterizedFilters() {
	// Load two mappings sharing one source and run all filter checks within a single snapshot.
	store := suite.candidateStore()
	require.NoError(suite.T(), store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		// Source filtering retains both candidates; target filtering distinguishes edge and repeated entity targets.
		items, err := snapshot.ReleaseArtifacts(
			ctx,
			"8.0.0",
			model.ArtifactFilter{Kind: "source-mapping", SourceArtifactType: "candidate-source"},
			nil,
			nil,
			1000,
		)
		if err != nil {
			return err
		}
		suite.Require().Len(items, 2)

		filtered, err := snapshot.ReleaseArtifacts(
			ctx,
			"8.0.0",
			model.ArtifactFilter{Kind: "source-mapping", TargetArtifactType: "candidate-edge"},
			nil,
			nil,
			1000,
		)
		if err != nil {
			return err
		}
		suite.Require().Len(filtered, 1)

		filtered, err = snapshot.ReleaseArtifacts(
			ctx,
			"8.0.0",
			model.ArtifactFilter{Kind: "source-mapping", TargetArtifactType: "candidate-entity"},
			nil,
			nil,
			1000,
		)
		if err != nil {
			return err
		}
		suite.Require().Len(filtered, 2, "repeated target references must not duplicate mappings")

		// Combine exact source, identity, engine, and profile filters to select one candidate.
		filtered, err = snapshot.ReleaseArtifacts(
			ctx,
			"8.0.0",
			model.ArtifactFilter{
				Kind:               "source-mapping",
				SourceArtifactType: "candidate-source",
				ArtifactType:       "candidate-mapping-1",
				EngineLanguage:     "publisher-engine",
				ExecutionProfile:   "publisher-profile",
			},
			nil,
			nil,
			1,
		)
		if err != nil {
			return err
		}
		suite.Require().Len(filtered, 1)
		suite.Equal("candidate-mapping-1", filtered[0].Type)

		// Resolve full mapping details and verify optional conditions, transformation order, and cardinality.
		detail, err := snapshot.SourceMappingByRevision(ctx, "8.0.0", "candidate-mapping-0-r1")
		if err != nil {
			return err
		}
		suite.Require().NotNil(detail.Condition)
		suite.Require().Len(detail.Transformations, 3)
		suite.Equal("many", detail.Transformations[1].Cardinality)
		suite.Equal("candidate-edge", detail.Transformations[1].TargetArtifactType)
		detail, err = snapshot.SourceMapping(ctx, "8.0.0", "candidate-mapping-1")
		if err != nil {
			return err
		}
		suite.Nil(detail.Condition)

		// Treat hostile-looking filter strings as literal values: they must neither broaden results nor break queries.
		for _, hostile := range []string{"missing", "x' OR true --", "%", "/* query */", "SELECT", "\n", "é", strings.Repeat("x", 256)} {
			values, err := snapshot.ReleaseArtifacts(ctx, "8.0.0", model.ArtifactFilter{Kind: "source-mapping", SourceArtifactType: hostile, EngineLanguage: hostile}, nil, nil, 1)
			if err != nil {
				return err
			}
			suite.Empty(values)
		}
		return nil
	}))
}

// TestOrderedMappingProjectionDrift verifies a changed transformation cardinality
// disagrees with the authoritative descriptor and returns storage.ErrInconsistentState.
func (suite *readStoreSuite) TestOrderedMappingProjectionDrift() {
	// Change one stored transformation while leaving the authoritative descriptor unchanged.
	store := suite.candidateStore()
	_, err := suite.Database.ExecContext(
		suite.Context,
		`UPDATE schema_registry.source_mapping_transformations SET cardinality = 'many' WHERE mapping_revision = 'candidate-mapping-0-r1' AND ordinal = 0`,
	)
	suite.Require().NoError(err)
	// Read through the production boundary and require integrity verification to reject the altered projection.
	err = store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		_, mappingErr := snapshot.SourceMappingByRevision(ctx, "8.0.0", "candidate-mapping-0-r1")
		return mappingErr
	})
	suite.ErrorIs(err, storage.ErrInconsistentState)
}

// TestCandidateAncillaryResources verifies ancillary metadata coexists with exact program bindings, dependencies,
// and separately retrievable ancillary bytes.
func (suite *readStoreSuite) TestCandidateAncillaryResources() {
	// Add a nonprogram resource before the mapping's existing program bindings.
	fixture := candidateFixture(suite.T())
	data := []byte(`{"code":"value"}`)
	ancillary := fixtureResource("lookup.json", "metadata", "application/json", data)
	mapping := &fixture.artifacts[3]
	mapping.Resources = append([]artifact.Resource{ancillary}, mapping.Resources...)

	// Persist the enriched release and connect a bounded production store to its visible state.
	_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
	suite.Require().NoError(err)
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "8.0.0", map[string]int64{"8.0.0": 1}))
	pool, err := pgxpool.New(suite.Context, suite.DatabaseURL)
	suite.Require().NoError(err)
	suite.T().Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	suite.Require().NoError(err)
	suite.Require().NoError(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		// Resource lists expose metadata only, including the ancillary resource's name and role.
		resources, err := snapshot.Resources(ctx, mapping.Revision)
		if err != nil {
			return err
		}
		suite.Require().Len(resources, 3)
		suite.Equal("lookup.json", resources[0].Name)
		suite.Equal("metadata", resources[0].Role)
		for _, resource := range resources {
			suite.Nil(resource.Bytes, "resource lists must remain metadata-only")
		}
		// Ancillary metadata must not disturb condition bindings, ordered transformations, or schema dependencies.
		detail, err := snapshot.SourceMappingByRevision(ctx, fixture.version, mapping.Revision)
		if err != nil {
			return err
		}
		suite.Require().NotNil(detail.Condition)
		suite.Equal("condition.bin", detail.Condition.ProgramName)
		suite.Require().Len(detail.Transformations, 3)
		dependencies, err := snapshot.Dependencies(ctx, mapping.Revision)
		if err != nil {
			return err
		}
		suite.Len(dependencies, 3)
		// A direct resource read separately returns the exact ancillary bytes and their declared digest.
		resource, err := snapshot.Resource(ctx, mapping.Revision, ancillary.Name)
		if err != nil {
			return err
		}
		suite.Equal(data, resource.Bytes)
		suite.Equal(ancillary.Digest, resource.Digest)
		return nil
	}))
}

// TestRevisionProjectionReadsVerifyAllSelections verifies revision-scoped reads detect row drift in every
// activated release selecting the revision.
func (suite *readStoreSuite) TestRevisionProjectionReadsVerifyAllSelections() {
	// Load three activated releases that reuse the same device revision.
	fixtures := fixtureCatalog(suite.T())
	for _, fixture := range fixtures[:3] {
		_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
		suite.Require().NoError(err)
	}
	versions := map[string]int64{"1.0.0": 1, "1.1.0": 2, "2.0.0": 3}
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "2.0.0", versions))
	pool, err := pgxpool.New(suite.Context, suite.DatabaseURL)
	suite.Require().NoError(err)
	suite.T().Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	suite.Require().NoError(err)
	// An unselected artifact does not affect valid reads. Selecting it introduces
	// extra resource and dependency rows in exactly one release's projection.
	insertArtifact(suite.T(), suite.Context, suite.Database, "unexpected-r1", "unexpected", fixtureOrigin+"/v1/resources/schema/unexpected/unexpected-r1")
	_, err = suite.Database.ExecContext(suite.Context, `INSERT INTO schema_registry.artifact_resources (artifact_revision, name, role, media_type, digest, size, bytes) VALUES ('unexpected-r1', 'extra', 'auxiliary', 'application/octet-stream', $1, 0, '')`, fixtureDigest(nil))
	suite.Require().NoError(err)
	_, err = suite.Database.ExecContext(suite.Context, `INSERT INTO schema_registry.artifact_dependencies (artifact_revision, dependency_kind, dependency_artifact_type, dependency_revision) VALUES ('unexpected-r1', 'schema', 'device', 'rev-device-v1')`)
	suite.Require().NoError(err)
	// Exercise artifact, resource, and dependency reads against every activated release selecting the reused revision.
	for _, family := range []model.ProjectionFamily{model.ProjectionArtifact, model.ProjectionResource, model.ProjectionDependency} {
		read := func(ctx context.Context, snapshot *storage.Snapshot) error {
			if family == model.ProjectionArtifact {
				// Immutable metadata must retain authoritative checks beyond the current release's selection.
				value, err := snapshot.Artifact(ctx, "rev-device-v1")
				if err != nil {
					suite.Empty(value, "failed verification must not expose artifact metadata or bytes")
				}
				return err
			}
			if family == model.ProjectionResource {
				_, err := snapshot.Resources(ctx, "rev-device-v1")
				return err
			}
			_, err := snapshot.Dependencies(ctx, "rev-device-v1")
			return err
		}
		suite.Require().NoError(store.Read(suite.Context, read))
		// Introduce an extra selection in one release at a time, require rejection, then restore valid reads.
		for _, version := range []string{"1.0.0", "1.1.0", "2.0.0"} {
			_, err := suite.Database.ExecContext(suite.Context, `INSERT INTO schema_registry.release_artifacts (schema_version, kind, artifact_type, artifact_revision) VALUES ($1, 'schema', 'unexpected', 'unexpected-r1')`, version)
			suite.Require().NoError(err)
			suite.ErrorIs(store.Read(suite.Context, read), storage.ErrInconsistentState, "family %s in release %s must remain verified", family, version)
			_, err = suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.release_artifacts WHERE schema_version = $1 AND artifact_revision = 'unexpected-r1'`, version)
			suite.Require().NoError(err)
			suite.Require().NoError(store.Read(suite.Context, read))
		}
	}
}

// requireMappingProjectionFailure introduces a controlled projection defect and requires the production read boundary to reject it.
func (suite *readStoreSuite) requireMappingProjectionFailure(statement string) {
	// Load a complete mapping, then introduce the caller's defect through the administrative handle.
	store := suite.candidateStore()
	_, err := suite.Database.ExecContext(suite.Context, statement)
	suite.Require().NoError(err)
	// Require the public read boundary to reject the whole mapping rather than returning partial details.
	err = store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		_, mappingErr := snapshot.SourceMappingByRevision(ctx, "8.0.0", "candidate-mapping-0-r1")
		return mappingErr
	})
	suite.ErrorIs(err, storage.ErrInconsistentState)
}

// TestMissingMappingConditionProjection verifies a missing declared condition binding fails projection integrity checks.
func (suite *readStoreSuite) TestMissingMappingConditionProjection() {
	// Remove a declared condition's projected binding; the helper loads the fixture and checks read rejection.
	suite.requireMappingProjectionFailure(`UPDATE schema_registry.source_mapping_details SET condition_program_name = NULL, condition_program_digest = NULL WHERE mapping_revision = 'candidate-mapping-0-r1'`)
}

// TestExtraMappingTransformationProjection verifies a projected transformation absent from the descriptor invalidates the complete mapping.
func (suite *readStoreSuite) TestExtraMappingTransformationProjection() {
	// Copy a valid transformation into an undeclared ordinal and require the complete mapping read to fail.
	suite.requireMappingProjectionFailure(`INSERT INTO schema_registry.source_mapping_transformations SELECT schema_version,mapping_revision,3,target_artifact_type,target_revision,cardinality,program_name,program_digest FROM schema_registry.source_mapping_transformations WHERE mapping_revision = 'candidate-mapping-0-r1' AND ordinal = 0`)
}

// TestMissingMappingTransformationProjection verifies a dropped declared transformation cannot produce a truncated successful mapping.
func (suite *readStoreSuite) TestMissingMappingTransformationProjection() {
	// Delete a declared transformation and verify the helper rejects the resulting truncated projection.
	suite.requireMappingProjectionFailure(`DELETE FROM schema_registry.source_mapping_transformations WHERE mapping_revision = 'candidate-mapping-0-r1' AND ordinal = 2`)
}

// TestReorderedMappingTransformationProjection verifies ordinal changes fail even when transformation values otherwise remain valid.
func (suite *readStoreSuite) TestReorderedMappingTransformationProjection() {
	// Shift all ordinals without changing transformation content; descriptor order must still govern acceptance.
	suite.requireMappingProjectionFailure(`UPDATE schema_registry.source_mapping_transformations SET ordinal = ordinal + 10 WHERE mapping_revision = 'candidate-mapping-0-r1'`)
}

// TestMappingDescriptorDigestMismatch verifies altered authoritative descriptor bytes invalidate otherwise readable mapping projections.
func (suite *readStoreSuite) TestMappingDescriptorDigestMismatch() {
	// Alter one payload byte without changing its declared integrity metadata, then require read rejection.
	suite.requireMappingProjectionFailure(`UPDATE schema_registry.artifacts SET payload_bytes = set_byte(payload_bytes, 0, 32) WHERE artifact_revision = 'candidate-mapping-0-r1'`)
}

// TestMappingDescriptorSizeMismatch verifies a descriptor's manifest-bound size remains authoritative.
func (suite *readStoreSuite) TestMappingDescriptorSizeMismatch() {
	// Keep the row's byte count consistent while violating the manifest's authoritative descriptor size and digest.
	suite.requireMappingProjectionFailure(`UPDATE schema_registry.artifacts SET payload_bytes = payload_bytes || decode('20','hex'), payload_size = payload_size + 1 WHERE artifact_revision = 'candidate-mapping-0-r1'`)
}

// TestDirectVerificationUsesIndependentSnapshots verifies overlapping reads observe their own authoritative rows during external corruption.
func (suite *readStoreSuite) TestDirectVerificationUsesIndependentSnapshots() {
	// Prepare a bounded read and channels that hold its established snapshot before release verification.
	store := suite.candidateStore()
	ctx, cancel := context.WithTimeout(suite.Context, 5*time.Second)
	defer cancel()
	ready := make(chan struct{})
	resume := make(chan struct{})
	result := make(chan error, 1)
	var first model.Release
	// The first reader waits inside its transaction, retaining the original database snapshot.
	go func() {
		result <- store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
			close(ready)
			select {
			case <-resume:
			case <-readCtx.Done():
				return readCtx.Err()
			}
			var err error
			first, err = snapshot.CurrentRelease(readCtx)
			return err
		})
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		suite.T().Fatal("first read did not establish its snapshot")
	}
	// Corrupt release metadata after the first snapshot exists, then require a new snapshot to detect it.
	_, err := suite.Database.ExecContext(ctx, `UPDATE schema_registry.releases SET source_commit = $1 WHERE schema_version = $2`, strings.Repeat("b", 40), "8.0.0")
	suite.Require().NoError(err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, releaseErr := snapshot.CurrentRelease(readCtx)
		return releaseErr
	})
	suite.Require().ErrorIs(err, storage.ErrInconsistentState)
	// Resume the older snapshot and confirm it still verifies the original, uncorrupted release metadata.
	close(resume)
	select {
	case firstErr := <-result:
		suite.Require().NoError(firstErr)
	case <-ctx.Done():
		suite.T().Fatal("first read did not finish")
	}
	suite.Equal("8.0.0", first.SchemaVersion)
	suite.Equal(strings.Repeat("a", 40), first.SourceCommit)
}

// TestConcurrentCandidateSnapshots verifies simultaneous bounded read transactions can independently resolve complete candidate selections without failures.
func (suite *readStoreSuite) TestConcurrentCandidateSnapshots() {
	// Share one production store across eight independent bounded read transactions.
	store := suite.candidateStore()
	var group sync.WaitGroup
	results := make(chan error, 8)
	for range 8 {
		group.Go(func() {
			// Each snapshot must resolve a candidate page and the same visible current release.
			results <- store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
				items, err := snapshot.ReleaseArtifacts(
					ctx,
					"8.0.0",
					model.ArtifactFilter{Kind: "source-mapping", SourceArtifactType: "candidate-source"},
					nil,
					nil,
					1,
				)
				if err != nil {
					return err
				}
				if len(items) != 1 || snapshot.CurrentState().SchemaVersion != "8.0.0" {
					return storage.ErrInconsistentState
				}
				return nil
			})
		})
	}
	// Join all workers before making assertions so a failure cannot interrupt sibling cleanup.
	group.Wait()
	close(results)
	for err := range results {
		suite.NoError(err)
	}
}

// TestReleasesRejectsMissingInitialActivationSequence verifies an activation chain starting above sequence one is inconsistent.
func (suite *readStoreSuite) TestReleasesRejectsMissingInitialActivationSequence() {
	// Make the only visible release start at sequence two, leaving the initial activation absent.
	t := suite.T()
	ctx := suite.Context
	fixture := fixtureCatalog(t)[0]
	_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
	require.NoError(t, err)
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "1.0.0", map[string]int64{"1.0.0": 2}))

	// Ask a fresh production store for one release; chain validation must reject the missing initial sequence.
	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, releasesErr := snapshot.Releases(readCtx, nil, 1)
		return releasesErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)
}

// TestReleasesRejectsMissingActivationSequence verifies gaps between activated releases invalidate release listing.
func (suite *readStoreSuite) TestReleasesRejectsMissingActivationSequence() {
	// Persist connected release fixtures but leave a gap between their supplied activation sequences.
	t := suite.T()
	ctx := suite.Context
	fixtures := fixtureCatalog(t)
	for _, fixture := range fixtures[:3] {
		_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
		require.NoError(t, err)
	}
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 3,
		"2.0.0": 4,
	}))

	// Even a one-item page must validate the complete activation sequence before returning results.
	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, releasesErr := snapshot.Releases(readCtx, nil, 1)
		return releasesErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)
}

// TestReleasesRejectsCorruptionOutsideReturnedPage verifies chain validation covers the snapshot ceiling's full
// history, not only rows returned by pagination.
func (suite *readStoreSuite) TestReleasesRejectsCorruptionOutsideReturnedPage() {
	// Load a complete, contiguous three-release activation history.
	t := suite.T()
	ctx := suite.Context
	fixtures := fixtureCatalog(t)
	for _, fixture := range fixtures[:3] {
		_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
		require.NoError(t, err)
	}
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 2,
		"2.0.0": 3,
	}))
	// Break the middle release's predecessor digest while leaving the newest page item untouched.
	_, err := suite.Database.ExecContext(ctx, `
UPDATE schema_registry.releases
SET previous_manifest_digest = 'sha-256:0000000000000000000000000000000000000000000000000000000000000000'
WHERE schema_version = '1.1.0'`)
	require.NoError(t, err)

	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		// Only the newest item belongs to this page. The corrupt middle release
		// MUST still invalidate the complete externally supplied activation chain.
		items, releasesErr := snapshot.Releases(readCtx, nil, 1)
		require.Empty(t, items)
		return releasesErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)
}

// TestIsAncestorRejectsPredecessorMismatch verifies endpoint predecessor evidence must agree with the authoritative
// release before ancestry is accepted.
func (suite *readStoreSuite) TestIsAncestorRejectsPredecessorMismatch() {
	// Establish a valid connected history before changing only its indexed predecessor evidence.
	t := suite.T()
	ctx := suite.Context
	for _, fixture := range fixtureCatalog(t)[:3] {
		_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
		require.NoError(t, err)
	}
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 2,
		"2.0.0": 3,
	}))
	// The indexed digest now disagrees with the authoritative release's predecessor digest.
	_, err := suite.Database.ExecContext(ctx, `
UPDATE schema_registry.release_lineage
SET predecessor_manifest_digest = 'sha-256:0000000000000000000000000000000000000000000000000000000000000000'
WHERE schema_version = '2.0.0'`)
	require.NoError(t, err)

	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		// Reject inconsistent endpoint evidence instead of accepting an otherwise plausible ancestry relation.
		_, ancestryErr := snapshot.IsAncestor(readCtx, "1.0.0", "2.0.0")
		return ancestryErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)
}

// TestIsAncestorRejectsMissingLineageEvidence verifies absent indexed endpoint lineage returns inconsistent state
// rather than an unproven ancestry result.
func (suite *readStoreSuite) TestIsAncestorRejectsMissingLineageEvidence() {
	// Build a visible three-release history with complete lineage evidence initially present.
	t := suite.T()
	ctx := suite.Context
	for _, fixture := range fixtureCatalog(t)[:3] {
		_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
		require.NoError(t, err)
	}
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 2,
		"2.0.0": 3,
	}))
	// Remove the descendant endpoint's index row without changing its stored release.
	_, err := suite.Database.ExecContext(ctx, `DELETE FROM schema_registry.release_lineage WHERE schema_version = '2.0.0'`)
	require.NoError(t, err)

	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, ancestryErr := snapshot.IsAncestor(readCtx, "1.0.0", "2.0.0")
		return ancestryErr
	})
	// Missing lineage is inconsistent state, not evidence that the releases are unrelated.
	require.ErrorIs(t, err, storage.ErrInconsistentState)
}

// TestIsAncestorRejectsDisconnectedBranchWithAscendingActivationSequence verifies valid disconnected lineage returns
// false despite increasing activation numbers.
func (suite *readStoreSuite) TestIsAncestorRejectsDisconnectedBranchWithAscendingActivationSequence() {
	// Begin with activated releases whose sequence numbers increase across a connected history.
	t := suite.T()
	ctx := suite.Context
	for _, fixture := range fixtureCatalog(t)[:3] {
		_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
		require.NoError(t, err)
	}
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 2,
		"2.0.0": 3,
	}))
	// Move the latest release to a separate root in both release metadata and the lineage index.
	_, err := suite.Database.ExecContext(ctx, `
UPDATE schema_registry.releases
SET previous_schema_version = NULL, previous_manifest_digest = NULL
WHERE schema_version = '2.0.0'`)
	require.NoError(t, err)
	_, err = suite.Database.ExecContext(ctx, `
UPDATE schema_registry.release_lineage
SET chain_id = '00000000-0000-0000-0000-000000000002', chain_position = 1,
    predecessor_schema_version = NULL, predecessor_manifest_digest = NULL
WHERE schema_version = '2.0.0'`)
	require.NoError(t, err)

	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		// Increasing activation numbers alone cannot establish ancestry between disconnected chains.
		isAncestor, ancestryErr := snapshot.IsAncestor(readCtx, "1.0.0", "2.0.0")
		require.NoError(t, ancestryErr)
		require.False(t, isAncestor)
		return nil
	})
	require.NoError(t, err)
}

// TestMissingReachabilityIsInconsistent distinguishes missing required evidence from unknown and inactive-only revisions.
func (suite *readStoreSuite) TestMissingReachabilityIsInconsistent() {
	// Add an inactive-only artifact beside the complete activated fixture to distinguish hiding from corruption.
	store := suite.candidateStore()
	inactive := registryFixture{version: "9.0.0", artifacts: []artifact.Artifact{
		fixtureSchema("inactive", "inactive-r1", "9.0.0", []byte("true"), nil),
	}}
	_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, inactive)
	suite.Require().NoError(err)
	// Apply identical visibility expectations to primary content and each revision-owned relationship query.
	reads := []func(context.Context, *storage.Snapshot, string) error{
		func(ctx context.Context, snapshot *storage.Snapshot, revision string) error {
			_, readErr := snapshot.Artifact(ctx, revision)
			return readErr
		},
		func(ctx context.Context, snapshot *storage.Snapshot, revision string) error {
			_, readErr := snapshot.Resources(ctx, revision)
			return readErr
		},
		func(ctx context.Context, snapshot *storage.Snapshot, revision string) error {
			_, readErr := snapshot.Resource(ctx, revision, "shared.bin")
			return readErr
		},
		func(ctx context.Context, snapshot *storage.Snapshot, revision string) error {
			_, readErr := snapshot.Dependencies(ctx, revision)
			return readErr
		},
	}
	// Activated data succeeds initially, while unknown and inactive-only revisions remain indistinguishable as not found.
	for _, read := range reads {
		suite.Require().NoError(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
			return read(ctx, snapshot, "candidate-mapping-0-r1")
		}))
		for _, revision := range []string{"inactive-r1", "unknown-r1"} {
			suite.ErrorIs(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
				return read(ctx, snapshot, revision)
			}), storage.ErrNotFound)
		}
	}
	// Remove only required reachability; leave the active selections and authoritative manifests unchanged.
	_, err = suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.activated_revision_reachability WHERE artifact_revision = 'candidate-mapping-0-r1'`)
	suite.Require().NoError(err)
	for _, read := range reads {
		suite.ErrorIs(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
			return read(ctx, snapshot, "candidate-mapping-0-r1")
		}), storage.ErrInconsistentState)
	}
}

// TestSelectedBooleanSchemaRequiresReachability covers selected reads without references or resource lookups.
func (suite *readStoreSuite) TestSelectedBooleanSchemaRequiresReachability() {
	// Use a reference-free boolean document so no dependency or resource lookup can mask a selected-read gap.
	fixture := registryFixture{version: "1.0.0", artifacts: []artifact.Artifact{
		fixtureSchema("boolean", "boolean-r1", "1.0.0", []byte("true"), nil),
	}}
	_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
	suite.Require().NoError(err)
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "1.0.0", map[string]int64{"1.0.0": 1}))
	store := suite.newReadStore()
	// Cover both selected descriptor variants and the selected artifact collection through the shared projection check.
	reads := []func(context.Context, *storage.Snapshot) error{
		func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, readErr := snapshot.ReleaseArtifact(ctx, "1.0.0", "schema", "boolean")
			return readErr
		},
		func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, readErr := snapshot.ReleaseArtifactMetadata(ctx, "1.0.0", "schema", "boolean")
			return readErr
		},
		func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, readErr := snapshot.ReleaseArtifacts(ctx, "1.0.0", model.ArtifactFilter{}, nil, nil, 1)
			return readErr
		},
	}
	// Prove every selected storage path succeeds before removing only its required reachability evidence.
	for _, read := range reads {
		suite.Require().NoError(store.Read(suite.Context, read))
	}
	_, err = suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.activated_revision_reachability WHERE artifact_revision = 'boolean-r1'`)
	suite.Require().NoError(err)
	// Every selected storage path must now report inconsistent state without relying on HTTP relationship enrichment.
	for _, read := range reads {
		suite.ErrorIs(store.Read(suite.Context, read), storage.ErrInconsistentState)
	}
}

// TestReadStoreVisibilityAndSnapshots verifies activated-only visibility, immutable paging ceilings, revision reuse,
// authoritative changes, corruption detection, and connection release.
func (suite *readStoreSuite) TestReadStoreVisibilityAndSnapshots() {
	// Store activated-history candidates and an inactive release without making any release visible yet.
	t := suite.T()
	ctx := suite.Context
	database := suite.Database
	databaseURL := suite.DatabaseURL

	fixtures := fixtureCatalog(t)
	for _, fixture := range fixtures[:4] {
		_, err := loadValidatedFixture(t, ctx, database, fixture)
		require.NoError(t, err)
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)

	// Stored rows alone must not open a successful read boundary without current release state.
	err = store.Read(ctx, func(context.Context, *storage.Snapshot) error { return nil })
	require.ErrorIs(t, err, storage.ErrNoActiveRelease)

	// Select an older current release while retaining a higher activation sequence as the paging ceiling.
	require.NoError(t, prepopulateReadModelState(ctx, database, "1.1.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 2,
		"2.0.0": 3,
	}))

	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		// Current discovery and the snapshot ceiling reflect distinct externally supplied visibility inputs.
		require.Equal(t, "1.1.0", snapshot.Current.SchemaVersion)
		require.EqualValues(t, 3, snapshot.Current.SnapshotSequence)
		current, currentErr := snapshot.CurrentRelease(readCtx)
		require.NoError(t, currentErr)
		require.Equal(t, "1.1.0", current.SchemaVersion)
		releases, releaseErr := snapshot.Releases(readCtx, nil, 10)
		require.NoError(t, releaseErr)
		require.Len(t, releases, 3)
		for _, release := range releases {
			require.NotEqual(t, "2.1.0", release.SchemaVersion)
		}
		_, inactiveReleaseErr := snapshot.Release(readCtx, "2.1.0")
		require.ErrorIs(t, inactiveReleaseErr, storage.ErrNotFound)
		// Page through activated releases using the same fixed ceiling and an exclusive sequence boundary.
		firstPage, pageErr := snapshot.ReleasesAt(readCtx, nil, snapshot.Current.SnapshotSequence, 2)
		require.NoError(t, pageErr)
		require.Len(t, firstPage, 2)
		require.Equal(t, "2.0.0", firstPage[0].SchemaVersion)
		before := firstPage[1].ActivationSequence
		secondPage, pageErr := snapshot.ReleasesAt(readCtx, &before, snapshot.Current.SnapshotSequence, 2)
		require.NoError(t, pageErr)
		require.Len(t, secondPage, 1)
		require.Equal(t, "1.0.0", secondPage[0].SchemaVersion)
		// Release-scoped and revision-scoped reads must resolve the same reused artifact.
		selected, artifactErr := snapshot.ReleaseArtifact(readCtx, "1.1.0", "schema", "device")
		require.NoError(t, artifactErr)
		require.Equal(t, "rev-device-v1", selected.Revision)
		visible, artifactErr := snapshot.Artifact(readCtx, "rev-device-v1")
		require.NoError(t, artifactErr)
		require.Equal(t, selected, visible)
		// Inactive selections remain hidden through artifact, resource, URI, and storage catalog access paths.
		inactive, artifactErr := snapshot.Artifact(readCtx, "rev-inactive-v1")
		require.ErrorIs(t, artifactErr, storage.ErrNotFound)
		require.Empty(t, inactive)
		inactiveResources, resourcesErr := snapshot.Resources(readCtx, "rev-inactive-v1")
		require.ErrorIs(t, resourcesErr, storage.ErrNotFound)
		require.Empty(t, inactiveResources)
		_, uriErr := snapshot.URIEntry(readCtx, "2.1.0", "https://registry.example.test/v1/resources/schema/inactive/rev-inactive-v1")
		require.ErrorIs(t, uriErr, storage.ErrNotFound)
		inactiveStores, storesErr := snapshot.StorageEntries(readCtx, "2.1.0", "inactive")
		require.ErrorIs(t, storesErr, storage.ErrNotFound)
		require.Empty(t, inactiveStores)
		// History includes each activated selection, while a nonexistent mapping remains not found.
		history, historyErr := snapshot.ArtifactHistory(readCtx, "schema", "device", nil, snapshot.Current.SnapshotSequence, 10)
		require.NoError(t, historyErr)
		require.Len(t, history, 3)
		_, mappingErr := snapshot.SourceMappingByRevision(readCtx, "1.1.0", "missing-mapping")
		require.ErrorIs(t, mappingErr, storage.ErrNotFound)
		return nil
	})
	require.NoError(t, err)

	// The manifest is authoritative for change summaries. A stale projected
	// column must not affect a release descriptor or collection item.
	_, err = database.ExecContext(ctx, `UPDATE schema_registry.releases SET changes = '{"compatibility":"breaking"}'::jsonb WHERE schema_version = '1.1.0'`)
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		release, releaseErr := snapshot.Release(readCtx, "1.1.0")
		require.NoError(t, releaseErr)
		require.Empty(t, release.Changes)
		return nil
	})
	require.NoError(t, err)

	// A historical list item must validate its release projection, not only the
	// current release used for the response header.
	_, err = database.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE schema_registry.releases SET source_repository = 'https://invalid.example.test' WHERE schema_version = '1.0.0'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `SET session_replication_role = origin`)
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, releasesErr := snapshot.Releases(readCtx, nil, 10)
		return releasesErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)

	// Corrupt historical authoritative manifest bytes and require release listing to continue rejecting inconsistent state.
	_, err = database.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE schema_registry.releases SET manifest_bytes = '{}'::bytea WHERE schema_version = '1.0.0'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `SET session_replication_role = origin`)
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, releasesErr := snapshot.Releases(readCtx, nil, 10)
		return releasesErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)

	// Alter reused artifact bytes without updating their digest; selected artifact reads must fail integrity verification.
	_, err = database.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE schema_registry.artifacts SET payload_bytes = 'fals'::bytea WHERE artifact_revision = 'rev-device-v1'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `SET session_replication_role = origin`)
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, artifactErr := snapshot.ReleaseArtifact(readCtx, "1.1.0", "schema", "device")
		return artifactErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)

	// Change the storage projection independently of the manifest and reject its catalog read.
	_, err = database.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE schema_registry.storage_catalog_entries SET store = 'telemetry-store' WHERE schema_version = '1.1.0' AND artifact_type = 'device'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `SET session_replication_role = origin`)
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		_, entriesErr := snapshot.StorageEntries(readCtx, "1.1.0", "device")
		return entriesErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)

	// A cancelled request must release its pool connection for later callers.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	err = store.Read(cancelled, func(context.Context, *storage.Snapshot) error { return nil })
	require.Error(t, err)
	require.Eventually(t, func() bool { return pool.Stat().AcquiredConns() == 0 }, time.Second, 10*time.Millisecond)
}

// TestHistoryDetectsDeletedSelections checks older, continuation-only, and entirely missing normalized history memberships.
func (suite *readStoreSuite) TestHistoryDetectsDeletedSelections() {
	// Populate three complete historical snapshots that reuse a logical schema identity.
	for _, fixture := range fixtureCatalog(suite.T())[:3] {
		_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
		suite.Require().NoError(err)
	}
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1, "1.1.0": 2, "2.0.0": 3,
	}))
	store := suite.newReadStore()
	// Verify initial and continuation storage positions before corrupting any normalized history memberships.
	before := int64(3)
	for _, beforeSequence := range []*int64{nil, &before} {
		suite.Require().NoError(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, err := snapshot.ArtifactHistory(ctx, "schema", "device", beforeSequence, 3, 1)
			return err
		}))
	}
	// The newest selection stays valid while the oldest manifest loses its normalized selection.
	_, err := suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.release_artifacts WHERE schema_version = '1.0.0' AND artifact_type = 'device'`)
	suite.Require().NoError(err)
	for _, statement := range []string{
		`DELETE FROM schema_registry.release_artifacts WHERE schema_version = '1.1.0' AND artifact_type = 'device'`,
		`DELETE FROM schema_registry.release_artifacts WHERE artifact_type = 'device'`,
	} {
		// Recheck both storage positions after each progressively larger membership deletion.
		for _, beforeSequence := range []*int64{nil, &before} {
			suite.ErrorIs(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
				items, readErr := snapshot.ArtifactHistory(ctx, "schema", "device", beforeSequence, 3, 1)
				suite.Nil(items)
				return readErr
			}), storage.ErrInconsistentState)
		}
		_, err = suite.Database.ExecContext(suite.Context, statement)
		suite.Require().NoError(err)
	}
	// No normalized selections remain, but the manifests still require all three history memberships.
	suite.ErrorIs(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		items, err := snapshot.ArtifactHistory(ctx, "schema", "device", nil, 3, 1)
		suite.Nil(items)
		return err
	}), storage.ErrInconsistentState)
}

// TestHistoryDetectsDeletedOnlySelection prevents an absent one-release history from becoming a successful empty result.
func (suite *readStoreSuite) TestHistoryDetectsDeletedOnlySelection() {
	// Remove the sole normalized source selection while retaining its authoritative manifest and activated fixture.
	store := suite.candidateStore()
	_, err := suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.release_artifacts WHERE artifact_revision = 'candidate-source-r1'`)
	suite.Require().NoError(err)
	// The history reader must reject the missing membership rather than treating the logical identity as absent.
	suite.ErrorIs(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		items, err := snapshot.ArtifactHistory(ctx, "schema", "candidate-source", nil, 1, 1)
		suite.Nil(items)
		return err
	}), storage.ErrInconsistentState)
}

// TestArtifactHistoryRejectsCorruptHistoricalProjection verifies historical artifact selections receive integrity
// checks even when the current release remains valid.
func (suite *readStoreSuite) TestArtifactHistoryRejectsCorruptHistoricalProjection() {
	// Load three visible releases so device history spans both current and historical selections.
	t := suite.T()
	ctx := suite.Context
	for _, fixture := range fixtureCatalog(t)[:3] {
		_, err := loadValidatedFixture(t, ctx, suite.Database, fixture)
		require.NoError(t, err)
	}
	require.NoError(t, prepopulateReadModelState(ctx, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1,
		"1.1.0": 2,
		"2.0.0": 3,
	}))

	// Bypass constraints to point a historical device selection at a different artifact's revision.
	_, err := suite.Database.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = suite.Database.ExecContext(ctx, `
UPDATE schema_registry.release_artifacts
SET artifact_revision = 'rev-location-v1'
WHERE schema_version = '1.0.0' AND kind = 'schema' AND artifact_type = 'device'`)
	require.NoError(t, err)
	_, err = suite.Database.ExecContext(ctx, `SET session_replication_role = origin`)
	require.NoError(t, err)

	pool, err := pgxpool.New(ctx, suite.DatabaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire: time.Second, Query: time.Second, Statement: time.Second, Lock: time.Second, IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	err = store.Read(ctx, func(readCtx context.Context, snapshot *storage.Snapshot) error {
		// The intact current release must not hide a historical selection that contradicts its manifest.
		_, historyErr := snapshot.ArtifactHistory(readCtx, "schema", "device", nil, snapshot.Current.SnapshotSequence, 10)
		return historyErr
	})
	require.ErrorIs(t, err, storage.ErrInconsistentState)
}

// TestProjectionPrefixIdentifiers verifies real SQL projections accept valid prefix-related identifiers.
func (suite *readStoreSuite) TestProjectionPrefixIdentifiers() {
	// Arrange prefix-related types, revisions, and resource names whose tuple and encoded ordering differ.
	t := suite.T()
	const version = "1.0.0"
	short := fixtureSchema("a", "r", version, []byte("true"), []artifact.Resource{
		fixtureResource("a", "auxiliary", "application/octet-stream", []byte("a")),
		fixtureResource("aa", "auxiliary", "application/octet-stream", []byte("aa")),
	})
	long := fixtureSchema("aa", "ra", version, []byte("true"), nil)
	// Make one owner depend on both prefix-related types to exercise dependency ordering within an artifact.
	owner := fixtureSchema("owner", "owner-r1", version, []byte("true"), nil)
	owner.Dependencies = []artifact.Dependency{
		{Kind: short.Kind, Type: short.Type, Revision: short.Revision},
		{Kind: long.Kind, Type: long.Type, Revision: long.Revision},
	}
	// Bind both prefix-related schema revisions to one context to exercise relationship ordering.
	payload := []byte(`{"@context":{"name":"https://schema.org/name"}}`)
	contextArtifact := artifact.Artifact{
		Kind: artifact.KindContext, Type: "names", Revision: "context-r1", CreatedUnderSchemaVersion: version,
		CanonicalURI: fixtureOrigin + "/v1/resources/context/names/context-r1",
		Payload:      fixtureDescriptor(payload, artifact.ContextMediaType, "contexts/names.jsonld"), PayloadBytes: payload,
	}
	fixture := registryFixture{
		version: version, artifacts: []artifact.Artifact{contextArtifact, short, long, owner},
		bindings: []manifest.Binding{
			{SchemaRevision: short.Revision, ContextRevisions: []string{contextArtifact.Revision}},
			{SchemaRevision: long.Revision, ContextRevisions: []string{contextArtifact.Revision}},
		},
	}
	// Validate the full release before loading it, so failures cannot originate from invalid fixture metadata.
	parsed, validation := fixtureManifest(t, fixture)
	_, err := manifest.Validate(parsed.Raw, validation)
	require.NoError(t, err)
	// Persist authoritative bytes and projections, then establish activated release visibility for production reads.
	_, err = loadValidatedFixture(t, suite.Context, suite.Database, fixture)
	require.NoError(t, err)
	require.NoError(t, prepopulateReadModelState(suite.Context, suite.Database, version, map[string]int64{version: 1}))

	// Open a bounded production read store against the suite's migrated PostgreSQL instance.
	pool, err := pgxpool.New(suite.Context, suite.DatabaseURL)
	require.NoError(t, err)
	defer pool.Close()
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire: time.Second, Query: time.Second, Statement: time.Second,
		Lock: time.Second, IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	// Compare each SQL projection with its authoritative manifest rows inside an isolated read snapshot.
	for _, family := range []model.ProjectionFamily{
		model.ProjectionArtifact, model.ProjectionResource, model.ProjectionDependency,
		model.ProjectionBinding, model.ProjectionURI, model.ProjectionStorage,
	} {
		suite.Run(string(family), func() {
			// Valid prefix-related identifiers must not trigger inconsistent-registry-state errors.
			require.NoError(suite.T(), store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
				return snapshot.VerifyProjection(ctx, version, family)
			}))
		})
	}
}
