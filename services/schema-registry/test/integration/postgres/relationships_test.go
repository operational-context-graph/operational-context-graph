package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	storage "github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
)

// TestContextAndURIReadRelationships loads a format-validated schema and context into freshly migrated PostgreSQL tables.
// It verifies exact context bindings and Uniform Resource Identifier (URI) mappings within one read snapshot.
// Unbound revisions return empty bindings; missing URI entries and unknown releases return not-found errors.
func (suite *readStoreSuite) TestContextAndURIReadRelationships() {
	// Construct a schema and context artifact with an explicit schema-to-context binding.
	t := suite.T()
	const version = "1.0.0"
	schema := fixtureSchema("device", "device-r1", version, []byte("true"), nil)
	contextBytes := []byte(`{"@context":{"name":"https://schema.org/name"}}`)
	contextArtifact := artifact.Artifact{
		Kind:                      artifact.KindContext,
		Type:                      "device",
		Revision:                  "context-r1",
		CreatedUnderSchemaVersion: version,
		CanonicalURI:              fixtureOrigin + "/v1/resources/context/device/context-r1",
		Payload:                   fixtureDescriptor(contextBytes, artifact.ContextMediaType, "contexts/device.jsonld"),
		PayloadBytes:              contextBytes,
	}
	fixture := registryFixture{
		version:   version,
		artifacts: []artifact.Artifact{contextArtifact, schema},
		bindings: []manifest.Binding{
			{
				SchemaRevision:   schema.Revision,
				ContextRevisions: []string{contextArtifact.Revision},
			},
		},
	}

	// Validate the complete fixture before persisting its bytes, relationship rows, and visible release state.
	parsed, validation := fixtureManifest(t, fixture)
	_, validationErr := manifest.Validate(parsed.Raw, validation)
	require.NoError(t, validationErr)
	_, err := loadValidatedFixture(t, suite.Context, suite.Database, fixture)
	require.NoError(t, err)
	require.NoError(t, prepopulateReadModelState(suite.Context, suite.Database, version, map[string]int64{version: 1}))

	// Use the production store so every relationship assertion shares one request snapshot.
	pool, err := pgxpool.New(suite.Context, suite.DatabaseURL)
	require.NoError(t, err)
	defer pool.Close()

	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           time.Second,
		Query:             time.Second,
		Statement:         time.Second,
		Lock:              time.Second,
		IdleInTransaction: time.Second,
	})
	require.NoError(t, err)
	require.NoError(t, store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		// Resolve the declared binding exactly; a revision with no binding yields an empty collection.
		bindings, err := snapshot.ContextBindings(ctx, version, schema.Revision)
		require.NoError(t, err)
		require.Equal(
			t,
			[]model.SchemaContextBinding{
				{SchemaVersion: version, SchemaRevision: schema.Revision, ContextRevision: contextArtifact.Revision},
			},
			bindings,
		)
		empty, err := snapshot.ContextBindings(ctx, version, "unbound-revision")
		require.NoError(t, err)
		require.Empty(t, empty)

		// Resolve every declared canonical URI to its exact release-scoped artifact revision.
		for _, item := range fixture.artifacts {
			entry, uriErr := snapshot.URIEntry(ctx, version, item.CanonicalURI)
			require.NoError(t, uriErr)
			require.Equal(t, model.URIEntry{
				SchemaVersion:    version,
				URI:              item.CanonicalURI,
				ArtifactRevision: item.Revision,
			}, entry)
		}

		// Distinguish missing URI entries and unknown releases from valid but empty bindings.
		_, err = snapshot.URIEntry(ctx, version, "https://missing.example.test/schema")
		require.ErrorIs(t, err, storage.ErrNotFound)
		_, err = snapshot.ContextBindings(ctx, "2.0.0", schema.Revision)
		require.ErrorIs(t, err, storage.ErrNotFound)
		return nil
	}))

	// Completing the read boundary must return its connection to the pool.
	require.Zero(t, pool.Stat().AcquiredConns())
}

// TestMaximumURIExactLookup verifies incompressible URI keys retain the inclusive byte boundary and exact lookup semantics.
func (suite *readStoreSuite) TestMaximumURIExactLookup() {
	// Build an incompressible URI at the inclusive byte boundary instead of relying on compressible repeated characters.
	bytes := make([]byte, 8192)
	_, err := rand.Read(bytes)
	suite.Require().NoError(err)
	uri := "https://example.test/" + base64.RawURLEncoding.EncodeToString(bytes)
	uri = uri[:8192]
	fixture := registryFixture{
		version: "1.0.0",
		artifacts: []artifact.Artifact{
			fixtureSchema("device", "device-r1", "1.0.0", []byte("true"), nil),
		},
		uris: []manifest.URIEntry{{URI: uri, ArtifactRevision: "device-r1"}},
	}

	// Validate the full release before loading its exact URI alias and externally supplied visibility state.
	parsed, validation := fixtureManifest(suite.T(), fixture)
	_, err = manifest.Validate(parsed.Raw, validation)
	suite.Require().NoError(err)
	_, err = loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
	suite.Require().NoError(err)
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "1.0.0", map[string]int64{"1.0.0": 1}))
	store := suite.newReadStore()

	// A production snapshot must recover the unchanged exact key and its selected immutable target.
	suite.Require().NoError(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
		entry, err := snapshot.URIEntry(ctx, "1.0.0", uri)
		if err != nil {
			return err
		}
		suite.Equal(uri, entry.URI)
		suite.Equal("device-r1", entry.ArtifactRevision)
		return nil
	}))

	// Case changes, truncation, and a final-character change remain distinct keys despite sharing almost all bytes.
	for _, different := range []string{
		strings.Replace(uri, "example.test", "EXAMPLE.test", 1),
		uri[:8191],
		uri[:8191] + ".",
	} {
		suite.ErrorIs(store.Read(suite.Context, func(ctx context.Context, snapshot *storage.Snapshot) error {
			_, err := snapshot.URIEntry(ctx, "1.0.0", different)
			return err
		}), storage.ErrNotFound)
	}
}
