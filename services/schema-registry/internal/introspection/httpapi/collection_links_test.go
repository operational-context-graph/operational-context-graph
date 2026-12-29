package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
)

// assertCollectionSelf follows server-owned navigation and compares the complete page and validator.
func assertCollectionSelf(t *testing.T, server *Server, path string) (string, *string) {
	t.Helper()
	// Supply hostile authority headers to prove navigation links use only server-owned paths and validated query values.
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Host = "attacker.example"
	request.Header.Set("Forwarded", "host=attacker.example;proto=https")
	request.Header.Set("X-Forwarded-Host", "attacker.example")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	// Decode navigation independently of item types and require a relative self-link for the original collection.
	var page struct {
		NextCursor *string           `json:"nextCursor"`
		Links      map[string]string `json:"links"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
	self, err := url.Parse(page.Links["self"])
	require.NoError(t, err)
	require.Empty(t, self.Host)
	require.Empty(t, self.Scheme)
	assert.Equal(t, request.URL.Path, self.Path)
	// Compare effective queries, including an explicit default page size when the original request omits it.
	wantQuery := request.URL.Query()
	if wantQuery.Get("limit") == "" {
		wantQuery.Set("limit", "100")
	}
	assert.Equal(t, wantQuery, self.Query())
	// Follow the supplied link and compare the entire representation, snapshot header, and entity tag.
	followed := serveArtifactRequest(server, http.MethodGet, self.String())
	require.Equal(t, http.StatusOK, followed.Code)
	assert.Equal(t, response.Body.String(), followed.Body.String(), "self preserves items, snapshot, and pagination")
	assert.Equal(t, response.Header().Get("ETag"), followed.Header().Get("ETag"))
	assert.Equal(t, response.Header().Get("Schema-Version"), followed.Header().Get("Schema-Version"))
	return self.String(), page.NextCursor
}

// TestCollectionSelfLinksPreserveFilteredContinuations covers all seven paginated collection types.
func TestCollectionSelfLinksPreserveFilteredContinuations(t *testing.T) {
	// Exercise every release-selected collection, including both nested mapping collection representations.
	for _, path := range []string{
		"/v1/releases/1.0.0/artifacts?kind=schema&schemaClass=entity-type&dependsOnRevision=rev-context",
		"/v1/releases/1.0.0/schemas?schemaClass=entity-type&dependsOnRevision=rev-context",
		"/v1/releases/1.0.0/source-mappings?sourceArtifactType=incoming&engineLanguage=arbitrary-engine",
		candidateBase,
		candidateBase + "/packages",
	} {
		t.Run(path, func(t *testing.T) {
			fixture := multiMappingFixture()
			// Use two matching schemas so class and dependency filters also continue.
			device := fixture.selections["schema/device"]
			second := device
			second.Type, second.Revision = "device-two", "rev-device-two"
			fixture.collections["1.0.0"] = append(fixture.collections["1.0.0"], second)
			fixture.dependencies[device.Revision] = []model.Dependency{{Revision: "rev-context"}}
			fixture.dependencies[second.Revision] = []model.Dependency{{Revision: "rev-context"}}
			server := artifactTestServer(fixture)
			// Default and explicit effective defaults identify identical representations.
			assertCollectionSelf(t, server, path)
			// Force a one-item page, then follow a continuation with the same filters and effective limit.
			parsed, err := url.Parse(path)
			require.NoError(t, err)
			query := parsed.Query()
			query.Set("limit", "1")
			parsed.RawQuery = query.Encode()
			_, next := assertCollectionSelf(t, server, parsed.String())
			require.NotNil(t, next)
			query.Set("cursor", *next)
			parsed.RawQuery = query.Encode()
			assertCollectionSelf(t, server, parsed.String())
		})
	}
	// Exact mapping-identity filters keep their collection self-links even when they produce a single final item.
	for _, path := range []string{
		candidateBase + "?sourceMappingArtifactType=device-mapping",
		candidateBase + "/packages?sourceMappingArtifactType=device-mapping",
	} {
		t.Run(path, func(t *testing.T) {
			_, next := assertCollectionSelf(t, artifactTestServer(multiMappingFixture()), path)
			assert.Nil(t, next)
		})
	}

	t.Run("releases", func(t *testing.T) {
		// Capture default and one-item release pages from a complete two-release snapshot.
		snapshot := &releaseTestSnapshot{
			current:  model.CurrentState{SchemaVersion: "2.0.0", ActivationSequence: 2, SnapshotSequence: 2},
			releases: []model.Release{{SchemaVersion: "2.0.0", ActivationSequence: 2}, {SchemaVersion: "1.0.0", ActivationSequence: 1}},
		}
		server := releaseTestServer(snapshot)
		assertCollectionSelf(t, server, "/v1/releases")
		_, next := assertCollectionSelf(t, server, "/v1/releases?limit=1")
		require.NotNil(t, next)
		// Advance only the supplied read state; the captured continuation must keep its original page snapshot.
		snapshot.current = model.CurrentState{SchemaVersion: "3.0.0", ActivationSequence: 3, SnapshotSequence: 3}
		snapshot.releases = append([]model.Release{{SchemaVersion: "3.0.0", ActivationSequence: 3}}, snapshot.releases...)
		assertCollectionSelf(t, server, "/v1/releases?limit=1&cursor="+url.QueryEscape(*next))
	})

	t.Run("logical history", func(t *testing.T) {
		// Reuse a revision across two selections so history exposes a real continuation rather than deduplicating releases.
		fixture := schemaFixture()
		fixture.current.SnapshotSequence = 2
		fixture.history = []model.ReleaseArtifact{
			{Kind: "schema", ArtifactType: "device", ArtifactRevision: "rev-schema", SchemaVersion: "1.0.0", ActivationSequence: 2},
			{Kind: "schema", ArtifactType: "device", ArtifactRevision: "rev-schema", SchemaVersion: "1.0.0", ActivationSequence: 1},
		}
		server := artifactTestServer(fixture)
		path := "/v1/artifact-kinds/schema/device/history"
		assertCollectionSelf(t, server, path)
		_, next := assertCollectionSelf(t, server, path+"?limit=1")
		require.NotNil(t, next)
		// Changing the current ceiling must not change the snapshot encoded in the history continuation's self-link.
		fixture.current.SnapshotSequence = 3
		assertCollectionSelf(t, server, path+"?limit=1&cursor="+url.QueryEscape(*next))
	})
}

// TestCollectionSelfLinkEscapesQueryValues prevents filter data from introducing query parameters.
func TestCollectionSelfLinkEscapesQueryValues(t *testing.T) {
	// Put query delimiters and non-URL-safe cursor characters inside values rather than trusted query syntax.
	values := url.Values{"engineLanguage": {"opaque&limit=1000#fragment"}, "cursor": {"a+b/c="}}
	self := collectionSelfLink("/v1/releases/1.0.0/source-mappings", values, 100)
	// Parse the result independently and verify exact value recovery without extra parameters, fragments, or input mutation.
	parsed, err := url.Parse(self)
	require.NoError(t, err)
	assert.Empty(t, parsed.Fragment)
	assert.Equal(t, "opaque&limit=1000#fragment", parsed.Query().Get("engineLanguage"))
	assert.Equal(t, "a+b/c=", parsed.Query().Get("cursor"))
	assert.Equal(t, []string{"100"}, parsed.Query()["limit"])
	assert.NotContains(t, values, "limit", "link building does not mutate validated input")
}
