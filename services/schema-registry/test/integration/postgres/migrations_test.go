package postgres_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// TestMigrationsSuite runs schema constraints and runtime privilege checks against a disposable migrated PostgreSQL database.
func TestMigrationsSuite(t *testing.T) {
	// Run database-only constraints and grants under the shared container and migration lifecycle.
	runPostgreSQLSuite(t, new(migrationsSuite))
}

// migrationsSuite verifies storage boundaries independently of application-level manifest validation.
type migrationsSuite struct {
	PostgreSQLSuite
}

// TestMigrationsAndBoundaries verifies row constraints, uniqueness, reference integrity, shared mapping sources, and
// read-only runtime privileges. It also verifies migrations provide no release-state transition routines or user-defined
// triggers.
func (suite *migrationsSuite) TestMigrationsAndBoundaries() {
	// Create an ephemeral login that inherits only the migrated API role for later privilege checks.
	t := suite.T()
	ctx := suite.Context
	conn := suite.Database
	databaseURL := suite.DatabaseURL
	runtimePassword := randomPassword(t)
	_, err := conn.ExecContext(ctx, "CREATE ROLE schema_registry_runtime_test LOGIN PASSWORD "+quoteLiteral(runtimePassword))
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, `GRANT schema_introspection_api TO schema_registry_runtime_test`)
	require.NoError(t, err)

	// Storage accepts structurally valid release metadata without interpreting its manifest payload.
	t.Run("valid boundary row", func(t *testing.T) {
		// Establish a release row that later artifact and uniqueness cases can reference.
		_, insertErr := conn.ExecContext(ctx, `
INSERT INTO schema_registry.releases (
    schema_version, manifest_digest, manifest_bytes, source_repository,
    source_commit
) VALUES ($1, $2, $3, $4, $5)`,
			"1.0.0", digest('a'), []byte("{}"), "https://example.test/repository",
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		require.NoError(t, insertErr)
	})

	// Submit invalid rows directly, without application validators, to exercise database-enforced boundaries.
	for _, test := range []struct {
		name  string
		query string
		args  []any
	}{
		{
			name:  "empty logical type",
			query: `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('empty-type', 'schema', '', '1.0.0', 'entity-type', 'https://registry.test/v1/resources/schema/empty-type/empty-type', 'application/schema+json', $1, 0, '')`,
			args:  []any{digest('a')},
		},
		{
			name:  "logical type exceeds 255 bytes",
			query: `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ($1, 'schema', $2, '1.0.0', 'entity-type', $3, 'application/schema+json', $4, 0, '')`,
			args:  []any{"r1", strings.Repeat("a", 256), "https://registry.test/v1/resources/schema/a/r1", digest('b')},
		},
		{
			name:  "dot segment revision",
			query: `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('.', 'schema', 'device', '1.0.0', 'entity-type', 'https://registry.test/v1/resources/schema/device/x', 'application/schema+json', $1, 0, '')`,
			args:  []any{digest('c')},
		},
		{
			name:  "negative payload size",
			query: `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('r2', 'schema', 'device', '1.0.0', 'entity-type', 'https://registry.test/v1/resources/schema/device/r2', 'application/schema+json', $1, -1, '')`,
			args:  []any{digest('d')},
		},
		{
			name:  "over profile payload size",
			query: `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('too-large', 'schema', 'large', '1.0.0', 'entity-type', 'https://registry.test/v1/resources/schema/large/too-large', 'application/schema+json', $1, 16777217, repeat('x', 16777217)::bytea)`,
			args:  []any{digest('d')},
		},
		{
			name:  "unsafe resource name",
			query: `INSERT INTO schema_registry.artifact_resources (artifact_revision, name, role, media_type, digest, size, bytes) VALUES ('r3', '../resource', 'program', 'application/octet-stream', $1, 0, '')`,
			args:  []any{digest('e')},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Each malformed insert must fail at the storage boundary.
			_, insertErr := conn.ExecContext(ctx, test.query, test.args...)
			require.Error(t, insertErr)
		})
	}

	// A release cannot select the same logical artifact identity twice.
	t.Run("duplicate release selection is rejected", func(t *testing.T) {
		// Insert a valid selection first, then repeat its complete logical identity.
		insertArtifact(t, ctx, conn, "selection-revision", "selection", "https://registry.test/v1/resources/schema/selection/selection-revision")
		_, insertErr := conn.ExecContext(ctx, `INSERT INTO schema_registry.release_artifacts (schema_version, kind, artifact_type, artifact_revision) VALUES ('1.0.0', 'schema', 'selection', 'selection-revision')`)
		require.NoError(t, insertErr)
		_, err = conn.ExecContext(ctx, `INSERT INTO schema_registry.release_artifacts (schema_version, kind, artifact_type, artifact_revision) VALUES ('1.0.0', 'schema', 'selection', 'selection-revision')`)
		require.Error(t, err)
	})

	// Canonical artifact locations and activation sequences each identify only one stored record.
	t.Run("canonical URI and stored sequence are unique", func(t *testing.T) {
		// Reuse an existing canonical URI on a distinct revision to isolate URI uniqueness.
		insertArtifact(t, ctx, conn, "canonical-one", "canonical-one", "https://registry.test/v1/resources/schema/canonical-one/canonical")
		_, insertErr := conn.ExecContext(ctx, `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('canonical-two', 'schema', 'canonical-two', '1.0.0', 'entity-type', 'https://registry.test/v1/resources/schema/canonical-one/canonical', 'application/schema+json', $1, 0, '')`, digest('e'))
		require.Error(t, insertErr)
		// Assign one activation sequence successfully, then reject another release claiming that sequence.
		_, insertErr = conn.ExecContext(ctx, `UPDATE schema_registry.releases SET activated_sequence = 1 WHERE schema_version = '1.0.0'`)
		require.NoError(t, insertErr)
		_, insertErr = conn.ExecContext(ctx, `INSERT INTO schema_registry.releases (schema_version, manifest_digest, manifest_bytes, source_repository, source_commit, activated_sequence) VALUES ('1.0.1', $1, '{}', 'https://example.test/repository', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 1)`, "sha-256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee")
		require.Error(t, insertErr)
	})

	// The storage pointer accepts a stored release; application reads separately enforce activated visibility.
	t.Run("pre-populated current state accepts a stored release", func(t *testing.T) {
		// Point storage at a release without an activation sequence to separate foreign keys from reader visibility rules.
		_, insertErr := conn.ExecContext(ctx, `INSERT INTO schema_registry.releases (schema_version, manifest_digest, manifest_bytes, source_repository, source_commit) VALUES ('9.0.0', $1, '{}', 'https://example.test/repository', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')`, "sha-256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
		require.NoError(t, insertErr)
		_, insertErr = conn.ExecContext(ctx, `UPDATE schema_registry.registry_state SET current_schema_version = '9.0.0' WHERE singleton = true`)
		require.NoError(t, insertErr)
	})

	// Migrations establish read-model storage without implementing activation workflows inside the database.
	t.Run("migration has no state-transition routines or triggers", func(t *testing.T) {
		// Inspect PostgreSQL's catalogs rather than inferring behavior from the migration source text.
		var routineCount int
		require.NoError(t, conn.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_catalog.pg_proc AS procedure
JOIN pg_catalog.pg_namespace AS namespace ON namespace.oid = procedure.pronamespace
WHERE namespace.nspname = 'schema_registry'`).Scan(&routineCount))
		require.Zero(t, routineCount)

		// Exclude internal constraint triggers while rejecting user-defined triggers in the registry schema.
		var triggerCount int
		require.NoError(t, conn.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_catalog.pg_trigger AS trigger
JOIN pg_catalog.pg_class AS relation ON relation.oid = trigger.tgrelid
JOIN pg_catalog.pg_namespace AS namespace ON namespace.oid = relation.relnamespace
WHERE namespace.nspname = 'schema_registry'
  AND NOT trigger.tgisinternal`).Scan(&triggerCount))
		require.Zero(t, triggerCount)
	})

	// A declared zero-length bytea value satisfies storage constraints independently of artifact format validation.
	t.Run("zero length payload is valid", func(t *testing.T) {
		// Pair a zero declared size with empty bytes so the row satisfies size consistency constraints.
		_, insertErr := conn.ExecContext(ctx, `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('empty-payload', 'schema', 'empty-payload', '1.0.0', 'entity-type', 'https://registry.test/v1/resources/schema/empty-payload/empty-payload', 'application/schema+json', $1, 0, '')`, digest('a'))
		require.NoError(t, insertErr)
	})

	// Mapping references must exist, but distinct mappings may share sources and repeat targets at different ordinals.
	t.Run("missing references fail and shared mapping sources are accepted", func(t *testing.T) {
		// Reject a missing selected revision before creating all rows needed for valid mapping references.
		_, queryErr := conn.ExecContext(ctx, `INSERT INTO schema_registry.release_artifacts (schema_version, kind, artifact_type, artifact_revision) VALUES ('9.0.0', 'schema', 'missing', 'unknown-revision')`)
		require.Error(t, queryErr)
		insertArtifact(t, ctx, conn, "mapping-one", "mapping-one", "https://registry.test/v1/resources/schema/mapping-one/mapping-one")
		insertArtifact(t, ctx, conn, "mapping-two", "mapping-two", "https://registry.test/v1/resources/schema/mapping-two/mapping-two")
		insertArtifact(t, ctx, conn, "mapping-source", "mapping-source", "https://registry.test/v1/resources/schema/mapping-source/mapping-source")
		insertArtifact(t, ctx, conn, "mapping-target", "mapping-target", "https://registry.test/v1/resources/schema/mapping-target/mapping-target")
		insertResource(t, ctx, conn, "mapping-one", "program-one")
		insertResource(t, ctx, conn, "mapping-two", "program-two")
		for _, revision := range []string{"mapping-one", "mapping-two", "mapping-source", "mapping-target"} {
			_, queryErr = conn.ExecContext(ctx, `INSERT INTO schema_registry.release_artifacts (schema_version,kind,artifact_type,artifact_revision) VALUES ('9.0.0','schema',$1,$1)`, revision)
			require.NoError(t, queryErr)
		}
		// Two mapping identities may resolve to the same selected source revision.
		for _, revision := range []string{"mapping-one", "mapping-two"} {
			_, queryErr = conn.ExecContext(ctx, `INSERT INTO schema_registry.source_mapping_details (schema_version,mapping_revision,source_artifact_type,source_revision,target_schema_version,engine_language,engine_language_version,execution_profile) VALUES ('9.0.0',$1,'mapping-source','mapping-source','9.0.0','language','1.0.0','profile')`, revision)
			require.NoError(t, queryErr)
		}
		// Repeating a target is valid when transformations occupy distinct ordinals.
		for ordinal := range 2 {
			_, queryErr = conn.ExecContext(ctx, `INSERT INTO schema_registry.source_mapping_transformations (schema_version,mapping_revision,ordinal,target_artifact_type,target_revision,cardinality,program_name,program_digest) VALUES ('9.0.0','mapping-one',$1,'mapping-target','mapping-target','one','program-one',$2)`, ordinal, digest('a'))
			require.NoError(t, queryErr)
		}
		// Duplicate mapping details and condition references to missing programs must fail.
		_, queryErr = conn.ExecContext(ctx, `INSERT INTO schema_registry.source_mapping_details (schema_version,mapping_revision,source_artifact_type,source_revision,target_schema_version,engine_language,engine_language_version,execution_profile) VALUES ('9.0.0','mapping-one','mapping-source','mapping-source','9.0.0','language','1.0.0','profile')`)
		require.Error(t, queryErr)
		_, queryErr = conn.ExecContext(ctx, `UPDATE schema_registry.source_mapping_details SET condition_program_name = 'missing', condition_program_digest = $1 WHERE schema_version = '9.0.0' AND mapping_revision = 'mapping-two'`, digest('a'))
		require.Error(t, queryErr)
		// Vary ordinals, target references, cardinality, and program references to cover transformation constraints.
		for _, invalid := range []struct {
			ordinal                      int
			target, cardinality, program string
		}{
			{0, "mapping-target", "one", "program-one"},
			{2, "missing", "one", "program-one"},
			{2, "mapping-target", "zero", "program-one"},
			{2, "mapping-target", "one", "missing"},
			{-1, "mapping-target", "one", "program-one"},
			{10000, "mapping-target", "one", "program-one"},
		} {
			_, queryErr = conn.ExecContext(ctx, `INSERT INTO schema_registry.source_mapping_transformations (schema_version,mapping_revision,ordinal,target_artifact_type,target_revision,cardinality,program_name,program_digest) VALUES ('9.0.0','mapping-one',$1,'mapping-target',$2,$3,$4,$5)`, invalid.ordinal, invalid.target, invalid.cardinality, invalid.program, digest('a'))
			require.Error(t, queryErr)
		}
	})

	// The API role reads projected mapping tables but cannot mutate mapping or singleton state rows.
	t.Run("runtime role is read only", func(t *testing.T) {
		// Assume the API role on the administrative handle and compare allowed reads with denied mutations.
		_, roleErr := conn.ExecContext(ctx, "SET ROLE schema_introspection_api")
		require.NoError(t, roleErr)
		for _, table := range []string{"source_mapping_details", "source_mapping_transformations"} {
			// These identifiers are a fixed test-owned allowlist, not external input.
			// #nosec G202 -- table values come from the fixed test-owned allowlist.
			_, roleErr = conn.ExecContext(ctx, "SELECT * FROM schema_registry."+table+" LIMIT 0")
			require.NoError(t, roleErr)
			// #nosec G202 -- table values come from the fixed test-owned allowlist.
			_, roleErr = conn.ExecContext(ctx, "DELETE FROM schema_registry."+table+" WHERE false")
			require.Error(t, roleErr)
		}
		_, roleErr = conn.ExecContext(ctx, "INSERT INTO schema_registry.registry_state (singleton) VALUES (false)")
		require.Error(t, roleErr)
		// Restore administrative privileges for subsequent fixture and cleanup operations.
		_, roleErr = conn.ExecContext(ctx, "RESET ROLE")
		require.NoError(t, roleErr)
	})

	// A runtime login cannot create temporary, registry, or migration tables or perform any registry mutation.
	t.Run("runtime login assumes only read role", func(t *testing.T) {
		// Connect as the restricted login so administrative privileges cannot mask missing grant restrictions.
		runtimeURL := replaceDatabaseUser(databaseURL, "schema_registry_runtime_test", runtimePassword)
		runtimeConn, openErr := sql.Open("pgx", runtimeURL)
		require.NoError(t, openErr)
		t.Cleanup(func() { require.NoError(t, runtimeConn.Close()) })
		_, roleErr := runtimeConn.ExecContext(ctx, "SET ROLE schema_introspection_api")
		require.NoError(t, roleErr)
		// Attempt temporary-table creation, schema changes, and each form of registry state mutation.
		for _, operation := range []string{
			"CREATE TEMPORARY TABLE denied_temp (id integer)",
			"CREATE TABLE schema_registry.denied_ddl (id integer)",
			"CREATE TABLE goose_db_version (id integer)",
			"INSERT INTO schema_registry.registry_state (singleton) VALUES (false)",
			"UPDATE schema_registry.registry_state SET current_schema_version = NULL",
			"DELETE FROM schema_registry.registry_state",
			"TRUNCATE schema_registry.registry_state",
		} {
			_, operationErr := runtimeConn.ExecContext(ctx, operation)
			require.Error(t, operationErr, operation)
		}
	})

	// Remove the cluster-level test login, which migration rollback does not own.
	_, err = conn.ExecContext(ctx, `DROP ROLE schema_registry_runtime_test`)
	require.NoError(t, err)
}

// TestMaximumURIStorageAndHashCollisions verifies index-safe URI keys without treating colliding hashes as duplicate URIs.
func (suite *migrationsSuite) TestMaximumURIStorageAndHashCollisions() {
	// Create the owning release and confirm the server uses the ordinary page size underlying B-tree limits.
	_, err := suite.Database.ExecContext(
		suite.Context,
		`
INSERT INTO schema_registry.releases (schema_version, manifest_digest, manifest_bytes, source_repository, source_commit)
VALUES ('1.0.0', $1, '{}', 'https://example.test/repository', $2)`,
		digest('a'),
		strings.Repeat("a", 40),
	)
	suite.Require().NoError(err)
	var blockSize string
	suite.Require().NoError(suite.Database.QueryRowContext(suite.Context, `SHOW block_size`).Scan(&blockSize))
	suite.Equal("8192", blockSize)

	// Generate an incompressible identifier at the accepted byte boundary and insert both canonical and catalog keys.
	bytes := make([]byte, 8192)
	_, err = rand.Read(bytes)
	suite.Require().NoError(err)
	uri := ("https://example.test/" + base64.RawURLEncoding.EncodeToString(bytes))[:8192]
	insertArtifact(suite.T(), suite.Context, suite.Database, "boundary-r1", "boundary", uri)
	_, err = suite.Database.ExecContext(
		suite.Context,
		`INSERT INTO schema_registry.uri_catalog_entries (schema_version, uri, artifact_revision) VALUES ('1.0.0', $1, 'boundary-r1')`,
		uri,
	)
	suite.Require().NoError(err)

	// Verify exact retention and prove compression cannot shrink the fixture below the former B-tree tuple limit.
	var stored string
	var storedSize int
	suite.Require().NoError(suite.Database.QueryRowContext(suite.Context, `SELECT canonical_uri, pg_column_size(canonical_uri) FROM schema_registry.artifacts WHERE artifact_revision = 'boundary-r1'`).Scan(&stored, &storedSize))
	suite.Equal(uri, stored)
	suite.Greater(storedSize, 2704, "the fixture must exceed the ordinary B-tree tuple limit after compression")

	// Exact duplicate canonical URIs and release catalog keys must still violate their exclusion constraints.
	for _, duplicate := range []struct {
		query string
		args  []any
	}{
		{
			query: `INSERT INTO schema_registry.artifacts (artifact_revision, kind, artifact_type, created_under_schema_version, schema_class, canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes) VALUES ('duplicate-r1', 'schema', 'duplicate', '1.0.0', 'entity-type', $1, 'application/schema+json', $2, 0, '')`,
			args:  []any{uri, digest('a')},
		},
		{
			query: `INSERT INTO schema_registry.uri_catalog_entries (schema_version, uri, artifact_revision) VALUES ('1.0.0', $1, 'boundary-r1')`,
			args:  []any{uri},
		},
	} {
		_, err = suite.Database.ExecContext(suite.Context, duplicate.query, duplicate.args...)
		var databaseErr *pgconn.PgError
		suite.Require().ErrorAs(err, &databaseErr)
		suite.Equal("23P01", databaseErr.Code, "exact duplicate keys must violate the exclusion constraint")
	}

	// PostgreSQL hashes are not unique identities. Exercise real collisions and require exact equality rechecks.
	for index, prefix := range []string{"", "1.0.0:"} {
		// Find distinct identifiers with the same native hash for each constraint's actual indexed expression.
		var first, second string
		suite.Require().NoError(suite.Database.QueryRowContext(suite.Context, `
SELECT min(uri), max(uri) FROM (
  SELECT 'https://collision.example/' || number AS uri,
         hashtext($1 || 'https://collision.example/' || number) AS hash
  FROM generate_series(1, 500000) AS number
) AS candidates GROUP BY hash HAVING count(*) > 1 LIMIT 1`, prefix).Scan(&first, &second))
		suite.Require().NotEqual(first, second)
		if index == 0 {
			// Canonical URI uniqueness compares the full strings, so both colliding artifact identifiers remain insertable.
			insertArtifact(suite.T(), suite.Context, suite.Database, "collision-a", "collision-a", first)
			insertArtifact(suite.T(), suite.Context, suite.Database, "collision-b", "collision-b", second)
			continue
		}
		for _, key := range []string{first, second} {
			// The compound catalog constraint also admits both keys, and exact lookup must recover the requested string.
			_, err := suite.Database.ExecContext(suite.Context, `INSERT INTO schema_registry.uri_catalog_entries (schema_version, uri, artifact_revision) VALUES ('1.0.0', $1, 'boundary-r1')`, key)
			suite.Require().NoError(err, "distinct exact keys with identical hashes remain valid")
			var value string
			suite.Require().NoError(suite.Database.QueryRowContext(suite.Context, `SELECT uri FROM schema_registry.uri_catalog_entries WHERE (schema_version || ':' || uri) = ('1.0.0:' || $1)`, key).Scan(&value))
			suite.Equal(key, value)
		}
	}
}

// digest supplies a syntactically valid fixed digest for constraint tests, not byte-integrity verification.
// The ignored argument keeps fixture call sites distinct without implying different digest values.
func digest(_ byte) string {
	// Supply valid digest syntax only; these migration constraint fixtures do not assert content-integrity agreement.
	return "sha-256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
}

// insertArtifact supplies a structurally valid schema row for uniqueness, reference, and privilege checks.
func insertArtifact(t *testing.T, ctx context.Context, conn *sql.DB, revision, artifactType, uri string) {
	t.Helper()
	// Insert an empty schema row with caller-selected identity coordinates, then fail at the caller if constraints reject it.
	_, err := conn.ExecContext(
		ctx,
		`
INSERT INTO schema_registry.artifacts
	(artifact_revision, kind, artifact_type, created_under_schema_version, schema_class,
	 canonical_uri, payload_media_type, payload_digest, payload_size, payload_bytes)
VALUES ($1, 'schema', $2, '1.0.0', 'entity-type', $3, 'application/schema+json', $4, 0, '')`,
		revision,
		artifactType,
		uri,
		digest('a'),
	)
	require.NoError(t, err)
}

// insertResource supplies an empty program resource so mapping foreign-key tests have an existing target.
func insertResource(t *testing.T, ctx context.Context, conn *sql.DB, revision, name string) {
	t.Helper()
	// Provide a concrete foreign-key target for mapping tests without adding any executable program interpretation.
	_, err := conn.ExecContext(
		ctx,
		`
INSERT INTO schema_registry.artifact_resources (artifact_revision, name, role, media_type, digest, size, bytes)
VALUES ($1, $2, 'program', 'application/octet-stream', $3, 0, '')`,
		revision,
		name,
		digest('a'),
	)
	require.NoError(t, err)
}

// replaceDatabaseUser builds a test login URL while preserving the disposable database's endpoint and options.
// It panics if the test-supplied URL is malformed.
func replaceDatabaseUser(databaseURL, user, password string) string {
	// Parse the test-owned endpoint, replace only login information, and preserve its transport and connection parameters.
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		panic(err)
	}
	parsed.User = url.UserPassword(user, password)
	return parsed.String()
}

// randomPassword generates an ephemeral runtime-test credential instead of embedding a reusable secret.
func randomPassword(t *testing.T) string {
	t.Helper()
	// Generate fresh random bytes per test login, then encode them without storing a reusable plaintext credential in source.
	bytes := make([]byte, 32)
	_, err := rand.Read(bytes)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(bytes)
}

// quoteLiteral escapes a test-generated role password for DDL, where PostgreSQL does not accept parameter placeholders.
func quoteLiteral(value string) string {
	// Escape generated credential literals for administrative test DDL; runtime queries continue to use bound parameters.
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
