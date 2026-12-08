package postgres_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
	usecase "github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/httpapi"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	storage "github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
)

// readTraceKey separates request-specific driver and boundary evidence in context values.
type readTraceKey struct{}

// requestReadTrace records statements and read-boundary entries for one request.
// Nil barrier channels let sequential baseline requests complete without waiting.
type requestReadTrace struct {
	mu      sync.Mutex
	queries []string
	reads   int
	entered chan<- struct{}
	resume  <-chan struct{}
}

// readQueryTracer records driver statements without changing query arguments or execution.
type readQueryTracer struct{}

// TraceQueryStart records statements for the assigned request without changing execution or query arguments.
func (readQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// Record only request-tagged statements and lock the shared trace while concurrent callbacks append evidence.
	if trace, ok := ctx.Value(readTraceKey{}).(*requestReadTrace); ok {
		trace.mu.Lock()
		trace.queries = append(trace.queries, strings.TrimSpace(data.SQL))
		trace.mu.Unlock()
	}
	return ctx
}

// TraceQueryEnd completes driver tracing without introducing state changes or additional queries.
func (readQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
	// Keep completion observational: query-start records already provide the statement evidence required by these tests.
}

// observedReadBoundary holds requests after PostgreSQL establishes their read
// snapshots. No fixture or release state changes while the requests run.
type observedReadBoundary struct{ release.Reader }

// Read counts boundary entries and pauses after the production reader establishes a snapshot to overlap independent requests deterministically.
func (r observedReadBoundary) Read(ctx context.Context, fn func(context.Context, release.Snapshot) error) error {
	// Count request-boundary entry separately from the driver's transaction statement trace.
	trace := ctx.Value(readTraceKey{}).(*requestReadTrace)
	trace.mu.Lock()
	trace.reads++
	trace.mu.Unlock()
	return r.Reader.Read(ctx, func(ctx context.Context, snapshot release.Snapshot) error {
		if trace.entered != nil {
			// Signal only after snapshot creation, then hold the callback until every caller reaches this point.
			select {
			case trace.entered <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case <-trace.resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return fn(ctx, snapshot)
	})
}

// TestConcurrentRequestsUseReadOnlySnapshots overlaps a number of requests against complete, pre-populated PostgreSQL
// candidate fixtures. It covers current discovery, candidate filters, direct packages, and both nested package pages.
// Every request must use one read-only repeatable-read transaction and read the current pointer once.
// Full responses match sequential baselines, and all registry rows retain their values and row versions.
func (suite *readStoreSuite) TestConcurrentRequestsUseReadOnlySnapshots() {
	// Load complete candidate state and capture every table's values and row versions before issuing requests.
	t := suite.T()
	fixture := candidateFixture(t)
	value, err := loadValidatedFixture(t, suite.Context, suite.Database, fixture)
	require.NoError(t, err)
	require.NoError(t, prepopulateReadModelState(suite.Context, suite.Database, fixture.version, map[string]int64{fixture.version: 1}))
	before := suite.registryRows()

	// Give all callers pool capacity and attach request-scoped driver tracing to the production store.
	config, err := pgxpool.ParseConfig(suite.DatabaseURL)
	require.NoError(t, err)
	config.MaxConns = 20
	config.ConnConfig.Tracer = readQueryTracer{}
	pool, err := pgxpool.NewWithConfig(suite.Context, config)
	require.NoError(t, err)
	defer pool.Close()
	store, err := storage.NewStore(pool, storage.Timeouts{
		Acquire:           15 * time.Second,
		Query:             15 * time.Second,
		Statement:         15 * time.Second,
		Lock:              15 * time.Second,
		IdleInTransaction: 15 * time.Second,
	})
	require.NoError(t, err)
	reader := observedReadBoundary{release.NewPostgresReader(store)}
	server := httpapi.NewWithServices(introspection.Config{
		Server: introspection.ServerConfig{
			MaxRequestTargetBytes: 16 * 1024,
			MaxHeaderFieldBytes:   8 * 1024,
			MaxHeaderBytes:        32 * 1024,
			MaxQueryValueBytes:    8 * 1024,
		},
		Database:  introspection.DatabaseConfig{QueryTimeout: 15 * time.Second},
		Admission: introspection.AdmissionConfig{MaxInFlight: 20},
	}, nil, release.New(reader), usecase.New(reader))
	handler := server.Handler()
	// Carry each request's trace and optional barrier through the real handler's context.
	request := func(ctx context.Context, method, path string, trace *requestReadTrace) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil).WithContext(context.WithValue(ctx, readTraceKey{}, trace))
		handler.ServeHTTP(response, req)
		return response
	}

	// Cover discovery, filtered candidates, direct packages, and both nested package pages.
	const base = "/v1/releases/8.0.0"
	const packages = base + "/schemas/candidate-source/source-mappings/packages?limit=1"
	paths := []string{
		"/v1/registry",
		base + "/source-mappings?sourceArtifactType=candidate-source&limit=1",
		base + "/source-mappings?targetArtifactType=candidate-entity",
		base + "/schemas/candidate-source/source-mappings?limit=1",
		base + "/source-mappings/candidate-mapping-0/package",
		base + "/source-mappings/candidate-mapping-1/package",
		packages,
	}
	// Resolve the first package page sequentially to obtain its cursor and verify its richer mapping content.
	first := request(suite.Context, http.MethodGet, packages, &requestReadTrace{})
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	var page v1.Page[v1.SourceMappingPackage]
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &page))
	require.Len(t, page.Items, 1)
	require.NotNil(t, page.NextCursor)
	require.Equal(t, "candidate-mapping-0", page.Items[0].Mapping.ArtifactType)
	require.Len(t, page.Items[0].Mapping.Programs.Transformations, 3)
	require.Equal(t, "candidate-edge", page.Items[0].Mapping.Programs.Transformations[1].TargetSchema.ArtifactType)
	require.NotNil(t, page.Items[0].Mapping.Programs.Condition)
	require.Len(t, page.Items[0].Schemas, 3)
	require.Len(t, page.Items[0].Programs, 2)
	paths = append(paths, packages+"&cursor="+url.QueryEscape(*page.NextCursor))

	// Record complete sequential baselines without a barrier for comparison with concurrent responses.
	expected := make(map[string]*httptest.ResponseRecorder, len(paths))
	for _, path := range paths {
		expected[path] = request(suite.Context, http.MethodGet, path, &requestReadTrace{})
		require.Equal(t, http.StatusOK, expected[path].Code, expected[path].Body.String())
		require.Equal(t, fixture.version, expected[path].Header().Get("Schema-Version"))
		require.Equal(t, "no-cache", expected[path].Header().Get("Cache-Control"))
		require.NotEmpty(t, expected[path].Header().Get("ETag"))
		if path != "/v1/registry" {
			require.Equal(t, fixture.version, expected[path].Header().Get("Selected-Schema-Version"))
		}
	}
	// Verify baseline discovery integrity and the second package page before using them as reference responses.
	var registry v1.Registry
	require.NoError(t, json.Unmarshal(expected["/v1/registry"].Body.Bytes(), &registry))
	require.Equal(t, fixture.version, registry.SchemaVersion)
	require.Equal(t, fixtureDigest(value.Raw), registry.ManifestDigest)
	page = v1.Page[v1.SourceMappingPackage]{}
	require.NoError(t, json.Unmarshal(expected[paths[len(paths)-1]].Body.Bytes(), &page))
	require.Len(t, page.Items, 1)
	require.Equal(t, "candidate-mapping-1", page.Items[0].Mapping.ArtifactType)
	require.Nil(t, page.Items[0].Mapping.Programs.Condition)
	require.Nil(t, page.NextCursor)

	const callers = 16
	// The barrier holds established snapshots, not connections awaiting pool acquisition.
	entered, resume := make(chan struct{}, callers), make(chan struct{})
	ctx, cancel := context.WithTimeout(suite.Context, 15*time.Second)
	defer cancel()
	// result joins each complete response with its request coordinates and database trace evidence.
	type result struct {
		path, method string
		response     *httptest.ResponseRecorder
		trace        *requestReadTrace
	}
	results := make(chan result, callers)
	var group sync.WaitGroup
	// Start one GET and one HEAD request for each path, each with its own trace and snapshot.
	for index := range callers {
		path, method := paths[index%len(paths)], http.MethodGet
		if index >= len(paths) {
			method = http.MethodHead
		}
		group.Go(func() {
			trace := &requestReadTrace{entered: entered, resume: resume}
			results <- result{path: path, method: method, response: request(ctx, method, path, trace), trace: trace}
		})
	}
	// Wait until all snapshots overlap before releasing the callbacks together.
	for range callers {
		select {
		case <-entered:
		case <-ctx.Done():
			cancel()
			group.Wait()
			require.FailNow(t, "concurrent requests did not establish all snapshots before the deadline")
		}
	}
	close(resume)
	group.Wait()
	close(results)
	// Compare only after every worker finishes, so assertions cannot interrupt sibling cleanup.
	for result := range results {
		require.Equal(t, http.StatusOK, result.response.Code, result.path, result.response.Body.String())
		require.Equal(t, expected[result.path].Header(), result.response.Header(), result.path)
		if result.method == http.MethodHead {
			require.Empty(t, result.response.Body.Bytes())
		} else {
			require.Equal(t, expected[result.path].Body.Bytes(), result.response.Body.Bytes(), result.path)
		}
		// Require one read boundary, one read-only repeatable-read transaction, and one current-pointer lookup per request.
		require.Equal(t, 1, result.trace.reads, result.path)
		queries := result.trace.queries
		require.NotEmpty(t, queries)
		require.Equal(t, "begin isolation level repeatable read read only", queries[0])
		require.Equal(t, "commit", queries[len(queries)-1])
		pointerReads := 0
		for _, query := range queries[1 : len(queries)-1] {
			require.True(t, strings.HasPrefix(query, "SELECT") || strings.HasPrefix(query, "WITH"), "unexpected statement: %s", query)
			if strings.Contains(query, "FROM schema_registry.registry_state AS state") {
				pointerReads++
			}
		}
		require.Equal(t, 1, pointerReads, result.path)
	}
	// Neither concurrent execution nor response assembly may leak connections or modify any registry row.
	require.Zero(t, pool.Stat().AcquiredConns())
	require.Equal(t, before, suite.registryRows(), "requests must not change any registry row")
}

// registryRows compares every registry table, including visibility, lineage,
// exact bytes and PostgreSQL row versions, before and after reads.
func (suite *readStoreSuite) registryRows() map[string]string {
	t := suite.T()
	t.Helper()
	// Discover every registry table so new tables automatically participate in mutation detection.
	rows, err := suite.Database.QueryContext(suite.Context, `SELECT tablename FROM pg_catalog.pg_tables WHERE schemaname = 'schema_registry' ORDER BY tablename`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var table string
		require.NoError(t, rows.Scan(&table))
		tables = append(tables, table)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.NotEmpty(t, tables)
	// Serialize stable row values alongside transaction row versions to detect even otherwise invisible updates.
	result := make(map[string]string, len(tables))
	for _, table := range tables {
		var value string
		// Identifiers come from PostgreSQL's catalog and use driver quoting.
		query := `SELECT COALESCE(jsonb_agg(to_jsonb(row) || jsonb_build_object('_xmin', row.xmin::text) ORDER BY to_jsonb(row)::text), '[]'::jsonb)::text FROM ` + pgx.Identifier{"schema_registry", table}.Sanitize() + ` AS row`
		require.NoError(t, suite.Database.QueryRowContext(suite.Context, query).Scan(&value))
		result[table] = value
	}
	return result
}
