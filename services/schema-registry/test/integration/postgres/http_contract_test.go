package postgres_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/httpapi"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/pagination"
	storage "github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
)

// networkResult retains complete network response evidence after the response body closes.
type networkResult struct {
	status int
	header http.Header
	body   []byte
}

// requestNetwork captures a complete optionally conditional response and closes its body for protocol contract assertions.
func requestNetwork(t *testing.T, client *http.Client, method, target, tag string) networkResult {
	t.Helper()
	// Build a request with the test's context and optionally reuse a validator from an earlier response.
	request, err := http.NewRequestWithContext(t.Context(), method, target, nil)
	require.NoError(t, err)
	if tag != "" {
		request.Header.Set("If-None-Match", tag)
	}

	// Capture status, headers, and exact bytes before closing the network response body.
	response, err := client.Do(request)
	require.NoError(t, err)
	defer func() { require.NoError(t, response.Body.Close()) }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)

	return networkResult{status: response.StatusCode, header: response.Header, body: body}
}

// boundaryServer connects the production router and use cases to a real PostgreSQL read store with bounded admission.
func boundaryServer(store *storage.Store, checker storage.ReadinessChecker) *httpapi.Server {
	// Share the production read adapter across both services while retaining finite request, probe, and admission budgets.
	reader := release.NewPostgresReader(store)
	return httpapi.NewWithServices(introspection.Config{
		Server: introspection.ServerConfig{
			MaxRequestTargetBytes: 16 * 1024,
			MaxHeaderFieldBytes:   8 * 1024,
			MaxHeaderBytes:        32 * 1024,
			MaxQueryValueBytes:    8 * 1024,
		},
		Database:  introspection.DatabaseConfig{QueryTimeout: 5 * time.Second},
		Admission: introspection.AdmissionConfig{MaxInFlight: 3},
	}, checker, release.New(reader), artifact.New(reader))
}

// runtimeHTTPServer loads isolated activated fixtures and serves production HTTP routes through the runtime-role pool.
func (s *runtimePoolSuite) runtimeHTTPServer(fixtures ...registryFixture) (*sql.DB, *httptest.Server, *http.Client) {
	// Use an administrative handle for fixture setup while keeping request reads on the runtime-role pool.
	t := s.T()
	t.Helper()
	require.NotEmpty(t, fixtures)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	database, err := sql.Open("pgx", s.config.URL)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })

	// Restore an empty registry so other runtime-pool tests do not depend on execution order.
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, goose.DownContext(cleanup, database, migrationDirectory()))
		require.NoError(t, goose.UpContext(cleanup, database, migrationDirectory()))
	})

	// Load complete fixtures, then supply their visibility coordinates and final current pointer without implementing activation transitions.
	sequences := make(map[string]int64, len(fixtures))
	for index, fixture := range fixtures {
		_, loadErr := loadValidatedFixture(t, ctx, database, fixture)
		require.NoError(t, loadErr)
		sequences[fixture.version] = int64(index + 1)
	}
	require.NoError(t, prepopulateReadModelState(ctx, database, fixtures[len(fixtures)-1].version, sequences))

	// Wire production services to the runtime pool and expose them through a real HTTP server.
	pool, err := storage.Open(ctx, s.config)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store, err := pool.Store(storage.Timeouts{
		Acquire:           5 * time.Second,
		Query:             5 * time.Second,
		Statement:         5 * time.Second,
		Lock:              time.Second,
		IdleInTransaction: 5 * time.Second,
	})
	require.NoError(t, err)
	server := httptest.NewServer(boundaryServer(store, pool).Handler())
	t.Cleanup(server.Close)

	// Preserve exact response bytes and observe redirects instead of following them automatically.
	transport := &http.Transport{DisableCompression: true}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{
		Transport:     transport,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return database, server, client
}

// TestCursorSnapshotValidationOverHTTP checks unsigned cursor domains through production services and real PostgreSQL reads.
func (s *runtimePoolSuite) TestCursorSnapshotValidationOverHTTP() {
	// Arrange two activated releases with enough schemas and history selections to paginate every affected collection.
	t := s.T()
	initial := registryFixture{
		version: "1.0.0",
		artifacts: []artifactmodel.Artifact{
			fixtureSchema("device", "device-r1", "1.0.0", []byte("true"), nil),
			fixtureSchema("other", "other-r1", "1.0.0", []byte("true"), nil),
		},
	}
	previous := fixtureRelease(t, initial)
	next := registryFixture{version: "1.1.0", previous: &previous, artifacts: initial.artifacts}
	database, server, client := s.runtimeHTTPServer(initial, next)
	type continuation struct {
		path     string
		payload  pagination.Payload
		mutable  bool
		baseline networkResult
	}
	collections := []continuation{
		{path: "/v1/releases", mutable: true},
		{path: "/v1/artifact-kinds/schema/device/history", mutable: true},
		{path: "/v1/releases/1.1.0/artifacts"},
		{path: "/v1/releases/1.1.0/schemas"},
	}
	for index := range collections {
		// Capture genuine first-page coordinates, then decode them as an unsigned caller can.
		collection := &collections[index]
		response := requestNetwork(t, client, http.MethodGet, server.URL+collection.path+"?limit=1", "")
		require.Equal(t, http.StatusOK, response.status, string(response.body))
		var page v1.Page[json.RawMessage]
		require.NoError(t, json.Unmarshal(response.body, &page))
		require.NotNil(t, page.NextCursor)
		raw, err := base64.RawURLEncoding.DecodeString(*page.NextCursor)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &collection.payload))
		// Save the continuation representation before activation to detect body or validator drift afterward.
		collection.baseline = requestNetwork(t, client, http.MethodGet,
			server.URL+collection.path+"?limit=1&cursor="+url.QueryEscape(*page.NextCursor), "")
		require.Equal(t, http.StatusOK, collection.baseline.status, string(collection.baseline.body))
	}

	// Advance current state after cursor capture and persist a further release without activating it.
	previous = fixtureRelease(t, next)
	later := registryFixture{version: "1.2.0", previous: &previous, artifacts: initial.artifacts}
	_, err := loadValidatedFixture(t, t.Context(), database, later)
	require.NoError(t, err)
	// Rebuild fixture-owned lineage because the population helper inserts the complete activated chain.
	_, err = database.ExecContext(t.Context(), `DELETE FROM schema_registry.release_lineage`)
	require.NoError(t, err)
	require.NoError(t, prepopulateReadModelState(t.Context(), database, later.version, map[string]int64{
		initial.version: 1, next.version: 2, later.version: 3,
	}))
	previous = fixtureRelease(t, later)
	inactive := registryFixture{version: "1.3.0", previous: &previous, artifacts: initial.artifacts}
	_, err = loadValidatedFixture(t, t.Context(), database, inactive)
	require.NoError(t, err)

	// Re-encode caller-controlled state and verify GET, conditional GET, and HEAD share error and validator semantics.
	check := func(t *testing.T, path string, payload pagination.Payload, want int, code string) {
		t.Helper()
		token, encodeErr := pagination.New().Encode(payload)
		require.NoError(t, encodeErr)
		target := server.URL + path + "?limit=1&cursor=" + url.QueryEscape(token)
		for _, request := range []struct{ method, tag string }{
			{http.MethodGet, ""}, {http.MethodGet, "*"}, {http.MethodHead, ""},
		} {
			response := requestNetwork(t, client, request.method, target, request.tag)
			require.Equal(t, want, response.status, "%s %s: %s", request.method, path, response.body)
			assert.Equal(t, later.version, response.header.Get("Schema-Version"))
			if code != "" {
				assert.Empty(t, response.header.Get("ETag"))
				assert.Empty(t, response.header.Get("Content-Digest"))
				if request.method != http.MethodHead {
					assert.Contains(t, string(response.body), `"code":"`+code+`"`)
					assert.NotContains(t, string(response.body), `"items"`)
				}
			}
			if request.method == http.MethodHead {
				assert.Empty(t, response.body)
			}
		}
	}
	for _, collection := range collections {
		t.Run(collection.path, func(t *testing.T) {
			// Confirm genuine and independently re-encoded valid state remains usable after a later activation.
			token, encodeErr := pagination.New().Encode(collection.payload)
			require.NoError(t, encodeErr)
			response := requestNetwork(t, client, http.MethodGet, server.URL+collection.path+"?limit=1&cursor="+url.QueryEscape(token), "")
			require.Equal(t, http.StatusOK, response.status, string(response.body))
			var page v1.Page[json.RawMessage]
			require.NoError(t, json.Unmarshal(response.body, &page))
			require.Len(t, page.Items, 1)
			assert.Nil(t, page.NextCursor, "later activation must not enter the captured page")
			// Body labels remain first-page-bound; response headers describe this request's current pointer.
			assert.Equal(t, next.version, page.SchemaVersion)
			assert.Equal(t, later.version, response.header.Get("Schema-Version"))
			assert.Equal(t, collection.baseline.body, response.body)
			assert.Equal(t, collection.baseline.header.Get("ETag"), response.header.Get("ETag"))

			// HEAD and conditional GET retain representation validators but expose request-current version headers.
			target := server.URL + collection.path + "?limit=1&cursor=" + url.QueryEscape(token)
			for _, request := range []struct {
				method, tag string
				status      int
			}{
				{http.MethodHead, "", http.StatusOK},
				{http.MethodGet, collection.baseline.header.Get("ETag"), http.StatusNotModified},
			} {
				cached := requestNetwork(t, client, request.method, target, request.tag)
				assert.Equal(t, request.status, cached.status)
				assert.Empty(t, cached.body)
				assert.Equal(t, later.version, cached.header.Get("Schema-Version"))
				assert.Equal(t, collection.baseline.header.Get("ETag"), cached.header.Get("ETag"))
				assert.Equal(t, collection.baseline.header.Get("Selected-Schema-Version"), cached.header.Get("Selected-Schema-Version"))
			}
			if collection.mutable {
				// Accept a caller-selected available ceiling without authenticating the token's origin.
				payload := collection.payload
				payload.Snapshot = "3:" + later.version
				token, encodeErr = pagination.New().Encode(payload)
				require.NoError(t, encodeErr)
				response = requestNetwork(t, client, http.MethodGet, server.URL+collection.path+"?limit=1&cursor="+url.QueryEscape(token), "")
				require.Equal(t, http.StatusOK, response.status, string(response.body))
				require.NoError(t, json.Unmarshal(response.body, &page))
				require.Len(t, page.Items, 1)
				assert.Nil(t, page.NextCursor)
				assert.Equal(t, later.version, page.SchemaVersion)
			}

			// Mutate only the snapshot coordinate, preserving valid resource, filter, limit, sort, and last-position bindings.
			invalidSnapshots := []string{"garbage", "0", "-1", "4", "9223372036854775808"}
			if collection.mutable {
				// Reject malformed, missing, inactive, or above-ceiling versions independently of valid numeric coordinates.
				invalidSnapshots = append(invalidSnapshots,
					"2:", "2:garbage", "2:9.9.9", "2:"+inactive.version, "2:"+later.version,
					"4:"+next.version, "0:"+next.version, "-1:"+next.version, "9223372036854775808:"+next.version,
				)
			} else {
				invalidSnapshots = append(invalidSnapshots, initial.version, later.version, inactive.version, "9.9.9")
			}
			for _, invalid := range invalidSnapshots {
				payload := collection.payload
				payload.Snapshot = invalid
				check(t, collection.path, payload, http.StatusBadRequest, "invalid-cursor")
			}
			if collection.mutable {
				// Reject a valid activated last position above the snapshot, not merely malformed numeric input.
				payload := collection.payload
				payload.Last = "3"
				check(t, collection.path, payload, http.StatusBadRequest, "invalid-cursor")
				return
			}

			// Bind both immutable coordinates to unavailable or inactive releases; equality alone must not establish visibility.
			for _, version := range []string{inactive.version, "9.9.9"} {
				payload := collection.payload
				payload.Filters = make(map[string]string, len(collection.payload.Filters))
				for key, value := range collection.payload.Filters {
					payload.Filters[key] = value
				}
				payload.Filters["version"], payload.Snapshot = version, version
				path := strings.Replace(collection.path, next.version, version, 1)
				check(t, path, payload, http.StatusBadRequest, "invalid-cursor")
			}
		})
	}

	// Remove an activation below the request-current ceiling to distinguish unavailable coordinates from future numeric values.
	_, err = database.ExecContext(t.Context(), `UPDATE schema_registry.releases SET activated_sequence = NULL WHERE schema_version = $1`, next.version)
	require.NoError(t, err)
	for _, collection := range collections[:2] {
		check(t, collection.path, collection.payload, http.StatusBadRequest, "invalid-cursor")
		payload := collection.payload
		payload.Snapshot = "3:" + later.version
		check(t, collection.path, payload, http.StatusBadRequest, "invalid-cursor")
	}
	// Restore fixture state before shared runtime-suite cleanup and prove valid continuations recover.
	_, err = database.ExecContext(t.Context(), `UPDATE schema_registry.releases SET activated_sequence = 2 WHERE schema_version = $1`, next.version)
	require.NoError(t, err)
	for _, collection := range collections[:2] {
		token, encodeErr := pagination.New().Encode(collection.payload)
		require.NoError(t, encodeErr)
		response := requestNetwork(t, client, http.MethodGet, server.URL+collection.path+"?limit=1&cursor="+url.QueryEscape(token), "")
		require.Equal(t, http.StatusOK, response.status, string(response.body))
	}
}

// TestPopulatedRuntimeHTTPContract verifies runtime-role reads expose exact content, version headers,
// GET/HEAD validators, redirects, and cross-kind/history pagination over HTTP.
func (s *runtimePoolSuite) TestPopulatedRuntimeHTTPContract() {
	// Build a connected three-release history with revision reuse and a complete candidate mapping release.
	t := s.T()
	initial := registryFixture{
		version: "1.0.0",
		artifacts: []artifactmodel.Artifact{
			fixtureSchema("device", "device-r1", "1.0.0", []byte("true"), nil),
		},
	}
	previous := fixtureRelease(t, initial)
	next := registryFixture{
		version:  "1.1.0",
		previous: &previous,
		artifacts: []artifactmodel.Artifact{
			initial.artifacts[0],
			fixtureSchema("location", "location-r1", "1.1.0", []byte("false"), nil),
		},
	}
	previousNext := fixtureRelease(t, next)
	candidate := candidateFixture(t)
	candidate.previous = &previousNext
	_, server, client := s.runtimeHTTPServer(initial, next, candidate)

	// Exercise discovery, release metadata, packages, raw content, and change summaries through the same protocol checks.
	for _, path := range []string{
		"/v1/registry", "/v1/releases", "/v1/releases/1.1.0", "/v1/releases/1.1.0/manifest",
		"/v1/releases/8.0.0/artifacts", "/v1/releases/8.0.0/schemas/candidate-entity/package",
		"/v1/releases/8.0.0/source-mappings/candidate-mapping-0/package",
		"/v1/artifacts/candidate-mapping-0-r1/resources/shared.bin",
		"/v1/artifacts/device-r1", "/v1/changes?from=1.0.0&to=1.1.0",
	} {
		t.Run(path, func(t *testing.T) {
			// Establish a successful GET baseline with current-version evidence and a cache validator.
			baseline := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
			require.Equal(t, http.StatusOK, baseline.status, string(baseline.body))
			assert.Equal(t, "8.0.0", baseline.header.Get("Schema-Version"))
			require.NotEmpty(t, baseline.header.Get("ETag"))
			if strings.HasPrefix(path, "/v1/releases/8.0.0/") {
				assert.Equal(t, "8.0.0", baseline.header.Get("Selected-Schema-Version"))
			}

			// HEAD must retain the GET validator without sending a response body.
			head := requestNetwork(t, client, http.MethodHead, server.URL+path, "")
			assert.Equal(t, http.StatusOK, head.status)
			assert.Empty(t, head.body)
			assert.Equal(t, baseline.header.Get("ETag"), head.header.Get("ETag"))

			// A matching conditional GET returns not-modified without repeating content.
			conditional := requestNetwork(t, client, http.MethodGet, server.URL+path, baseline.header.Get("ETag"))
			assert.Equal(t, http.StatusNotModified, conditional.status)
			assert.Empty(t, conditional.body)

			// Raw schema and binary resource endpoints must preserve their exact stored bytes.
			if path == "/v1/artifacts/device-r1" {
				assert.Equal(t, []byte("true"), baseline.body)
			}
			if strings.HasSuffix(path, "/resources/shared.bin") {
				assert.Equal(t, []byte{0, 255, 1}, baseline.body)
			}
		})
	}

	// URI resolution returns a revision redirect and honors its own conditional validator.
	resolve := server.URL + "/v1/releases/8.0.0/resolve?uri=" + url.QueryEscape(candidate.artifacts[0].CanonicalURI)
	redirect := requestNetwork(t, client, http.MethodGet, resolve, "")
	require.Equal(t, http.StatusTemporaryRedirect, redirect.status)
	assert.Equal(t, "/v1/artifacts/candidate-edge-r1", redirect.header.Get("Location"))
	assert.Equal(t, http.StatusNotModified, requestNetwork(t, client, http.MethodGet, resolve, redirect.header.Get("ETag")).status)

	// Traverse every artifact, including the schema-to-mapping kind boundary.
	path := "/v1/releases/8.0.0/artifacts?limit=1"
	var identities []string
	for index := 0; ; index++ {
		require.Less(t, index, len(candidate.artifacts))
		response := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
		require.Equal(t, http.StatusOK, response.status, string(response.body))
		var page v1.Page[v1.ArtifactDescriptor]
		require.NoError(t, json.Unmarshal(response.body, &page))
		require.Len(t, page.Items, 1)
		identities = append(identities, page.Items[0].ArtifactRevision)
		if page.NextCursor == nil {
			break
		}
		path = "/v1/releases/8.0.0/artifacts?limit=1&cursor=" + url.QueryEscape(*page.NextCursor)
	}
	assert.Equal(t, []string{"candidate-edge-r1", "candidate-entity-r1", "candidate-source-r1", "candidate-mapping-0-r1", "candidate-mapping-1-r1"}, identities)

	// Follow the history cursor across both releases selecting the reused device revision.
	first := requestNetwork(t, client, http.MethodGet, server.URL+"/v1/artifact-kinds/schema/device/history?limit=1", "")
	require.Equal(t, http.StatusOK, first.status, string(first.body))
	var history v1.Page[v1.ArtifactHistoryItem]
	require.NoError(t, json.Unmarshal(first.body, &history))
	require.Len(t, history.Items, 1)
	assert.Equal(t, "1.1.0", history.Items[0].SchemaVersion)
	require.NotNil(t, history.NextCursor)
	last := requestNetwork(t, client, http.MethodGet, server.URL+"/v1/artifact-kinds/schema/device/history?limit=1&cursor="+url.QueryEscape(*history.NextCursor), "")
	require.Equal(t, http.StatusOK, last.status, string(last.body))
	require.NoError(t, json.Unmarshal(last.body, &history))
	require.Len(t, history.Items, 1)
	assert.Equal(t, "1.0.0", history.Items[0].SchemaVersion)
	assert.Nil(t, history.NextCursor)
}

// TestImmutableArtifactMetadataDriftOverHTTP rejects metadata-only corruption through runtime-role immutable reads.
func (s *runtimePoolSuite) TestImmutableArtifactMetadataDriftOverHTTP() {
	// Activate a historical artifact and a successor that no longer selects it, independently of other test cases.
	t := s.T()
	ctx := t.Context()
	initial := registryFixture{
		version: "1.0.0",
		artifacts: []artifactmodel.Artifact{
			fixtureSchema("device", "device-r1", "1.0.0", []byte("true"), nil),
		},
	}
	previous := fixtureRelease(t, initial)
	current := registryFixture{
		version: "1.1.0", previous: &previous,
		artifacts: []artifactmodel.Artifact{
			fixtureSchema("location", "location-r1", "1.1.0", []byte("false"), nil),
		},
	}
	database, server, client := s.runtimeHTTPServer(initial, current)

	// Capture immutable route baselines for a historical revision absent from the current release.
	immutablePaths := []string{
		"/v1/artifacts/device-r1/metadata",
		"/v1/artifacts/device-r1",
		"/v1/resources/schema/device/device-r1",
	}
	baselines := make(map[string]networkResult, len(immutablePaths))
	for _, path := range immutablePaths {
		baseline := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
		require.Equal(t, http.StatusOK, baseline.status, string(baseline.body))
		require.NotEmpty(t, baseline.header.Get("ETag"))
		baselines[path] = baseline
	}

	// Alter metadata alone so valid payload bytes, size, and digest cannot mask manifest conflicts.
	for _, mutation := range []struct {
		name      string
		statement string
		altered   string
		original  any
	}{
		{
			name: "media type", statement: `UPDATE schema_registry.artifacts SET payload_media_type = $1 WHERE artifact_revision = 'device-r1'`,
			altered: "application/json", original: initial.artifacts[0].Payload.MediaType,
		},
		{
			name: "schema class", statement: `UPDATE schema_registry.artifacts SET schema_class = $1 WHERE artifact_revision = 'device-r1'`,
			altered: "identifier-type", original: string(initial.artifacts[0].SchemaClass),
		},
		{
			name: "canonical URI", statement: `UPDATE schema_registry.artifacts SET canonical_uri = $1 WHERE artifact_revision = 'device-r1'`,
			altered: fixtureOrigin + "/v1/resources/schema/other/device-r1", original: initial.artifacts[0].CanonicalURI,
		},
		{
			name: "extensions", statement: `UPDATE schema_registry.artifacts SET extensions = $1::jsonb WHERE artifact_revision = 'device-r1'`,
			altered: `{"example.test/drift":true}`, original: nil,
		},
	} {
		t.Run("immutable metadata drift/"+mutation.name, func(t *testing.T) {
			// Restore metadata even after an assertion failure, keeping each mutation independent.
			t.Cleanup(func() {
				_, restoreErr := database.ExecContext(ctx, mutation.statement, mutation.original)
				require.NoError(t, restoreErr)
			})
			result, err := database.ExecContext(ctx, mutation.statement, mutation.altered)
			require.NoError(t, err)
			count, err := result.RowsAffected()
			require.NoError(t, err)
			require.EqualValues(t, 1, count)

			// Confirm the corruption leaves every stored byte-integrity input unchanged.
			var payload []byte
			var digest string
			var size int64
			require.NoError(t, database.QueryRowContext(ctx, `SELECT payload_bytes, payload_digest, payload_size FROM schema_registry.artifacts WHERE artifact_revision = 'device-r1'`).Scan(&payload, &digest, &size))
			require.Equal(t, initial.artifacts[0].PayloadBytes, payload)
			require.Equal(t, initial.artifacts[0].Payload.Digest, digest)
			require.Equal(t, initial.artifacts[0].Payload.Size, size)

			// GET and HEAD must reject drift before an old validator can produce conditional success.
			for _, path := range immutablePaths {
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					response := requestNetwork(t, client, method, server.URL+path, baselines[path].header.Get("ETag"))
					assert.Equal(t, http.StatusInternalServerError, response.status, "%s %s: %s", method, path, response.body)
					assert.Equal(t, current.version, response.header.Get("Schema-Version"))
					assert.Empty(t, response.header.Get("Selected-Schema-Version"))
					assert.Empty(t, response.header.Get("ETag"))
					if method == http.MethodHead {
						assert.Empty(t, response.body)
						continue
					}
					// Failed GET responses carry only the integrity error, never successful artifact content.
					var envelope struct {
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
					}
					require.NoError(t, json.Unmarshal(response.body, &envelope))
					assert.Equal(t, "inconsistent-registry-state", envelope.Error.Code)
				}
			}
		})
	}

	// Restored metadata must recover the original representations and validators after failed reads.
	for _, path := range immutablePaths {
		response := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
		assert.Equal(t, http.StatusOK, response.status, string(response.body))
		assert.Equal(t, baselines[path].body, response.body)
		assert.Equal(t, baselines[path].header.Get("ETag"), response.header.Get("ETag"))
	}
}

// TestDependencyFilterRejectsHiddenMatchesOverHTTP rejects corruption that removes every dependency-filtered match.
func (s *runtimePoolSuite) TestDependencyFilterRejectsHiddenMatchesOverHTTP() {
	// Activate two schema owners sharing one dependency, plus an alternative target for the alteration case.
	t := s.T()
	fixture := registryFixture{version: "1.0.0"}
	for _, name := range []string{"device", "location", "shared", "spare"} {
		item := fixtureSchema(name, name+"-r1", fixture.version, []byte("true"), nil)
		if name == "device" || name == "location" {
			item.Dependencies = []artifactmodel.Dependency{{Kind: artifactmodel.KindSchema, Type: "shared", Revision: "shared-r1"}}
		}
		fixture.artifacts = append(fixture.artifacts, item)
	}
	database, server, client := s.runtimeHTTPServer(fixture)
	ctx := t.Context()

	// Capture first and continuation pages for both collection routes before introducing any corruption.
	baselines := make(map[string]networkResult)
	for _, collection := range []string{"artifacts", "schemas"} {
		path := "/v1/releases/1.0.0/" + collection + "?dependsOnRevision=shared-r1&limit=1"
		first := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
		require.Equal(t, http.StatusOK, first.status, string(first.body))
		var page v1.Page[v1.ArtifactDescriptor]
		require.NoError(t, json.Unmarshal(first.body, &page))
		require.Len(t, page.Items, 1)
		require.Equal(t, "device-r1", page.Items[0].ArtifactRevision)
		require.NotNil(t, page.NextCursor)
		baselines[path] = first

		// Prove the captured cursor selects the second expected owner in the same dependency-filtered collection.
		path += "&cursor=" + url.QueryEscape(*page.NextCursor)
		last := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
		require.Equal(t, http.StatusOK, last.status, string(last.body))
		var lastPage v1.Page[v1.ArtifactDescriptor]
		require.NoError(t, json.Unmarshal(last.body, &lastPage))
		require.Len(t, lastPage.Items, 1)
		require.Equal(t, "location-r1", lastPage.Items[0].ArtifactRevision)
		require.Nil(t, lastPage.NextCursor)
		baselines[path] = last
	}

	for _, mutation := range []struct {
		name      string
		statement string
	}{
		{name: "deleted", statement: `DELETE FROM schema_registry.artifact_dependencies WHERE dependency_revision = 'shared-r1'`},
		{name: "altered", statement: `UPDATE schema_registry.artifact_dependencies SET dependency_artifact_type = 'spare', dependency_revision = 'spare-r1' WHERE dependency_revision = 'shared-r1'`},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			// Restore authoritative relationships even after failure so each mutation starts from the same valid state.
			t.Cleanup(func() {
				_, err := database.ExecContext(ctx, `DELETE FROM schema_registry.artifact_dependencies WHERE artifact_revision IN ('device-r1', 'location-r1')`)
				require.NoError(t, err)
				_, err = database.ExecContext(ctx, `INSERT INTO schema_registry.artifact_dependencies (artifact_revision, dependency_kind, dependency_artifact_type, dependency_revision) VALUES ('device-r1', 'schema', 'shared', 'shared-r1'), ('location-r1', 'schema', 'shared', 'shared-r1')`)
				require.NoError(t, err)
			})
			result, err := database.ExecContext(ctx, mutation.statement)
			require.NoError(t, err)
			count, err := result.RowsAffected()
			require.NoError(t, err)
			require.EqualValues(t, 2, count)

			// Confirm no projected dependency can match, reproducing the previously concealed empty-success condition.
			var remaining int
			require.NoError(t, database.QueryRowContext(ctx, `SELECT count(*) FROM schema_registry.artifact_dependencies WHERE dependency_revision = 'shared-r1'`).Scan(&remaining))
			require.Zero(t, remaining)

			// Both pages must reject corruption before conditional GET or HEAD can return successful collection metadata.
			for path, baseline := range baselines {
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					response := requestNetwork(t, client, method, server.URL+path, baseline.header.Get("ETag"))
					assert.Equal(t, http.StatusInternalServerError, response.status, "%s %s: %s", method, path, response.body)
					assert.Empty(t, response.header.Get("ETag"))
					if method == http.MethodHead {
						assert.Empty(t, response.body)
						continue
					}
					var envelope struct {
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
						Items json.RawMessage `json:"items"`
					}
					require.NoError(t, json.Unmarshal(response.body, &envelope))
					assert.Equal(t, "inconsistent-registry-state", envelope.Error.Code)
					assert.Nil(t, envelope.Items, "corrupt membership must not expose a successful or partial page")
				}
			}
		})
	}

	// Restoring the dependency projection must recover the original pages and validators without changing authoritative bytes.
	for path, baseline := range baselines {
		response := requestNetwork(t, client, http.MethodGet, server.URL+path, "")
		assert.Equal(t, http.StatusOK, response.status, string(response.body))
		assert.Equal(t, baseline.body, response.body)
		assert.Equal(t, baseline.header.Get("ETag"), response.header.Get("ETag"))
	}
}

// TestPackagePageRejectsCorruptLaterProgramOverHTTP verifies a later corrupt program defeats conditional success and
// rejects the whole page without items or validators. The unaffected first mapping remains readable after the failed
// transaction.
func (s *readStoreSuite) TestPackagePageRejectsCorruptLaterProgramOverHTTP() {
	// Establish a valid two-package response and retain its validator before introducing corruption.
	t := s.T()
	store := s.candidateStore()
	server := httptest.NewServer(boundaryServer(store, nil).Handler())
	t.Cleanup(server.Close)
	client := &http.Client{Timeout: 5 * time.Second}
	target := server.URL + "/v1/releases/8.0.0/schemas/candidate-source/source-mappings/packages?limit=2"
	baseline := requestNetwork(t, client, http.MethodGet, target, "")
	require.Equal(t, http.StatusOK, baseline.status, string(baseline.body))
	var page v1.Page[v1.SourceMappingPackage]
	require.NoError(t, json.Unmarshal(baseline.body, &page))
	require.Len(t, page.Items, 2)

	// Bypass constraints only within this transaction to corrupt the second mapping's stored program bytes.
	tx, err := s.Database.BeginTx(s.Context, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(s.Context, "SET LOCAL session_replication_role = replica")
	require.NoError(t, err)
	result, err := tx.ExecContext(
		s.Context,
		`UPDATE schema_registry.artifact_resources SET bytes = $1 WHERE artifact_revision = $2 AND name = $3`,
		[]byte{9, 9, 9},
		"candidate-mapping-1-r1",
		"shared.bin",
	)
	require.NoError(t, err)
	count, err := result.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.NoError(t, tx.Commit())

	// Reuse the old validator: integrity verification must fail before conditional success can hide corruption.
	response := requestNetwork(t, client, http.MethodGet, target, baseline.header.Get("ETag"))
	require.Equal(t, http.StatusInternalServerError, response.status, string(response.body))
	assert.Equal(t, "8.0.0", response.header.Get("Schema-Version"))
	assert.Equal(t, "8.0.0", response.header.Get("Selected-Schema-Version"))

	// Require an error envelope, no partial package items, and no success validator.
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(response.body, &envelope))
	assert.Equal(t, "inconsistent-registry-state", envelope.Error.Code)
	assert.NotContains(t, string(response.body), `"items"`)
	assert.NotContains(t, string(response.body), "candidate-mapping-0")
	assert.Empty(t, response.header.Get("ETag"))

	// The unaffected first mapping still works after the failed multi-package read.
	first := requestNetwork(t, client, http.MethodGet, server.URL+"/v1/releases/8.0.0/source-mappings/candidate-mapping-0/package", "")
	assert.Equal(t, http.StatusOK, first.status, string(first.body))
}

// TestImmutableArtifactIdentityDriftOverHTTP rejects changed immutable coordinates across selected, immutable, and canonical routes.
func (suite *readStoreSuite) TestImmutableArtifactIdentityDriftOverHTTP() {
	// Exercise a complete candidate fixture through real metadata, byte, and canonical-resource endpoints.
	store := suite.candidateStore()
	server := httptest.NewServer(boundaryServer(store, nil).Handler())
	defer server.Close()
	paths := []string{
		"/v1/releases/8.0.0/artifacts/schema/candidate-entity",
		"/v1/releases/8.0.0/artifacts",
		"/v1/artifacts/candidate-entity-r1/metadata",
		"/v1/artifacts/candidate-entity-r1",
		"/v1/resources/schema/candidate-entity/candidate-entity-r1",
	}
	// Establish successful responses before changing only the immutable row's logical type.
	for _, path := range paths {
		response := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+path, "")
		suite.Require().Equal(http.StatusOK, response.status, "%s: %s", path, response.body)
	}
	_, err := suite.Database.ExecContext(suite.Context, `UPDATE schema_registry.artifacts SET artifact_type = 'changed-entity' WHERE artifact_revision = 'candidate-entity-r1'`)
	suite.Require().NoError(err)
	// GET returns a classified error and HEAD suppresses its body on every affected route.
	for _, path := range paths {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			response := requestNetwork(suite.T(), server.Client(), method, server.URL+path, "")
			suite.Equal(http.StatusInternalServerError, response.status, "%s %s: %s", method, path, response.body)
			if method == http.MethodGet {
				suite.Contains(string(response.body), "inconsistent-registry-state")
			}
		}
	}
}

// TestMissingReachabilityIsInconsistentOverHTTP distinguishes corrupt active revisions from hidden inactive or unknown content.
func (suite *readStoreSuite) TestMissingReachabilityIsInconsistentOverHTTP() {
	// Add an inactive-only artifact beside the complete activated fixture to keep absence assertions independent of corruption.
	store := suite.candidateStore()
	inactive := registryFixture{version: "9.0.0", artifacts: []artifactmodel.Artifact{
		fixtureSchema("inactive", "inactive-r1", "9.0.0", []byte("true"), nil),
	}}
	_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, inactive)
	suite.Require().NoError(err)
	server := httptest.NewServer(boundaryServer(store, nil).Handler())
	defer server.Close()
	paths := []string{
		"/v1/artifacts/candidate-mapping-0-r1",
		"/v1/artifacts/candidate-mapping-0-r1/metadata",
		"/v1/artifacts/candidate-mapping-0-r1/resources/shared.bin",
		"/v1/resources/source-mapping/candidate-mapping-0/candidate-mapping-0-r1",
	}
	// Each affected route must succeed before removing only its required reachability evidence.
	for _, path := range paths {
		response := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+path, "")
		suite.Require().Equal(http.StatusOK, response.status, "%s: %s", path, response.body)
	}
	_, err = suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.activated_revision_reachability WHERE artifact_revision = 'candidate-mapping-0-r1'`)
	suite.Require().NoError(err)
	// Missing evidence for selected active content must produce classified integrity errors, not ordinary absence.
	for _, path := range paths {
		response := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+path, "")
		suite.Equal(http.StatusInternalServerError, response.status, "%s: %s", path, response.body)
		suite.Contains(string(response.body), "inconsistent-registry-state")
	}
	// The same corruption must not reveal otherwise hidden inactive or unknown revisions.
	for _, path := range []string{
		"/v1/artifacts/inactive-r1",
		"/v1/artifacts/inactive-r1/metadata",
		"/v1/resources/schema/inactive/inactive-r1",
		"/v1/artifacts/unknown-r1",
	} {
		response := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+path, "")
		suite.Equal(http.StatusNotFound, response.status, "%s: %s", path, response.body)
	}
}

// TestSelectedBooleanSchemaRequiresReachabilityOverHTTP rejects missing evidence without returning success bytes or validators.
func (suite *readStoreSuite) TestSelectedBooleanSchemaRequiresReachabilityOverHTTP() {
	// A reference-free boolean document cannot rely on dependency or resource lookups to detect missing selected reachability.
	fixture := registryFixture{version: "1.0.0", artifacts: []artifactmodel.Artifact{
		fixtureSchema("boolean", "boolean-r1", "1.0.0", []byte("true"), nil),
	}}
	_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
	suite.Require().NoError(err)
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "1.0.0", map[string]int64{"1.0.0": 1}))
	store := suite.newReadStore()
	server := httptest.NewServer(boundaryServer(store, nil).Handler())
	defer server.Close()
	// Prove the fixture serves exact boolean content and a validator before removing any evidence.
	path := server.URL + "/v1/releases/1.0.0/schemas/boolean/content"
	response := requestNetwork(suite.T(), server.Client(), http.MethodGet, path, "")
	suite.Require().Equal(http.StatusOK, response.status, string(response.body))
	suite.Equal("true", string(response.body))
	suite.NotEmpty(response.header.Get("ETag"))
	_, err = suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.activated_revision_reachability WHERE artifact_revision = 'boolean-r1'`)
	suite.Require().NoError(err)
	// Failed GET and HEAD requests must never retain success validators or return the valid payload as a partial success.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		failedResponse := requestNetwork(suite.T(), server.Client(), method, path, "")
		suite.Equal(http.StatusInternalServerError, failedResponse.status, string(failedResponse.body))
		suite.Empty(failedResponse.header.Get("ETag"))
		if method == http.MethodGet {
			suite.Contains(string(failedResponse.body), "inconsistent-registry-state")
			suite.NotEqual("true", string(failedResponse.body))
		}
	}
}

// TestHistoryDetectsDeletedSelectionsOverHTTP rejects missing history membership on initial and captured continuation pages.
func (suite *readStoreSuite) TestHistoryDetectsDeletedSelectionsOverHTTP() {
	// Populate three complete historical snapshots that reuse a logical schema identity.
	for _, fixture := range fixtureCatalog(suite.T())[:3] {
		_, err := loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
		suite.Require().NoError(err)
	}
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "2.0.0", map[string]int64{
		"1.0.0": 1, "1.1.0": 2, "2.0.0": 3,
	}))
	store := suite.newReadStore()
	server := httptest.NewServer(boundaryServer(store, nil).Handler())
	defer server.Close()
	// Capture a genuine continuation and verify both page positions before changing normalized membership.
	path := "/v1/artifact-kinds/schema/device/history?limit=1"
	response := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+path, "")
	suite.Require().Equal(http.StatusOK, response.status, string(response.body))
	var page v1.Page[json.RawMessage]
	suite.Require().NoError(json.Unmarshal(response.body, &page))
	suite.Require().NotNil(page.NextCursor)
	continuation := path + "&cursor=" + url.QueryEscape(*page.NextCursor)
	baseline := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+continuation, "")
	suite.Require().Equal(http.StatusOK, baseline.status, string(baseline.body))
	// Keep authoritative manifests intact while progressively deleting old, later, and finally all normalized selections.
	_, err := suite.Database.ExecContext(suite.Context, `DELETE FROM schema_registry.release_artifacts WHERE schema_version = '1.0.0' AND artifact_type = 'device'`)
	suite.Require().NoError(err)
	for _, statement := range []string{
		`DELETE FROM schema_registry.release_artifacts WHERE schema_version = '1.1.0' AND artifact_type = 'device'`,
		`DELETE FROM schema_registry.release_artifacts WHERE artifact_type = 'device'`,
	} {
		// Both initial and already issued continuation requests must return classified errors after each deletion.
		for _, target := range []string{path, continuation} {
			failedResponse := requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+target, "")
			suite.Equal(http.StatusInternalServerError, failedResponse.status, string(failedResponse.body))
			suite.Contains(string(failedResponse.body), "inconsistent-registry-state")
		}
		_, err = suite.Database.ExecContext(suite.Context, statement)
		suite.Require().NoError(err)
	}
	// No normalized selections remain, but the authoritative history must still prevent a not-found or empty success response.
	response = requestNetwork(suite.T(), server.Client(), http.MethodGet, server.URL+path, "")
	suite.Equal(http.StatusInternalServerError, response.status, string(response.body))
}

// TestMaximumURIExactLookupOverHTTP preserves the accepted URI boundary and a server-owned immutable redirect destination.
func (suite *readStoreSuite) TestMaximumURIExactLookupOverHTTP() {
	// Use an incompressible exact-boundary URI in a complete validated release rather than bypassing format acceptance.
	bytes := make([]byte, 8192)
	_, err := rand.Read(bytes)
	suite.Require().NoError(err)
	uri := "https://example.test/" + base64.RawURLEncoding.EncodeToString(bytes)
	uri = uri[:8192]
	fixture := registryFixture{version: "1.0.0", artifacts: []artifactmodel.Artifact{
		fixtureSchema("device", "device-r1", "1.0.0", []byte("true"), nil),
	}, uris: []manifest.URIEntry{{URI: uri, ArtifactRevision: "device-r1"}}}
	parsed, validation := fixtureManifest(suite.T(), fixture)
	_, err = manifest.Validate(parsed.Raw, validation)
	suite.Require().NoError(err)
	_, err = loadValidatedFixture(suite.T(), suite.Context, suite.Database, fixture)
	suite.Require().NoError(err)
	suite.Require().NoError(prepopulateReadModelState(suite.Context, suite.Database, "1.0.0", map[string]int64{"1.0.0": 1}))
	store := suite.newReadStore()
	// Disable automatic redirect following so the assertion inspects the exact server-owned destination.
	server := httptest.NewServer(boundaryServer(store, nil).Handler())
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response := requestNetwork(suite.T(), client, http.MethodGet, server.URL+"/v1/releases/1.0.0/resolve?uri="+url.QueryEscape(uri), "")
	suite.Equal(http.StatusTemporaryRedirect, response.status, string(response.body))
	suite.Equal("/v1/artifacts/device-r1", response.header.Get("Location"))
}
