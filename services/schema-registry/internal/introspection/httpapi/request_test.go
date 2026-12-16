package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
)

// TestValidateRequestMetadata verifies bodyless GET requests pass and unsupported methods, bodies, codings, and exceeded target/header budgets fail.
func TestValidateRequestMetadata(t *testing.T) {
	// Establish a valid bodyless request before isolating unsupported framing, coding, method, and metadata-budget cases.
	valid := httptest.NewRequest(http.MethodGet, "/v1/releases", nil)
	cfg := testConfig().Server
	assert.NoError(t, ValidateRequestMetadata(valid, cfg))

	aggregateHeaders := httptest.NewRequest(http.MethodGet, "/", nil)
	// Each field remains valid while the aggregate crosses the request budget.
	for range cfg.MaxHeaderBytes/cfg.MaxHeaderFieldBytes + 2 {
		aggregateHeaders.Header.Add("X-Test", strings.Repeat("a", cfg.MaxHeaderFieldBytes-len("X-Test")))
	}

	cases := []struct {
		name    string
		request *http.Request
	}{
		{"nil request", nil},
		{"target one over", httptest.NewRequest(http.MethodGet, "/"+strings.Repeat("a", cfg.MaxRequestTargetBytes), nil)},
		{"body", httptest.NewRequest(http.MethodGet, "/v1/releases", strings.NewReader("x"))},
		{"transfer coding", requestWithTransferCoding()},
		{"content coding", requestWithHeader("Content-Encoding", "gzip")},
		{"unknown length body", requestWithUnknownLengthBody()},
		{"second content coding", requestWithSecondContentCoding()},
		{"field one over", requestWithHeader("X-Test", strings.Repeat("a", cfg.MaxHeaderFieldBytes))},
		{"unsupported method", httptest.NewRequest(http.MethodPost, "/", nil)},
		{"aggregate headers over budget", aggregateHeaders},
	}
	// All malformed metadata variants share the same sentinel rather than leaking parser-specific diagnostics.
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) { assert.ErrorIs(t, ValidateRequestMetadata(test.request, cfg), errInvalidRequest) })
	}
}

// TestValidateQueryAndIdentifiers verifies inclusive value limits, allowed enums, and identifier rules while rejecting duplicates, unknowns, malformed escapes, and traversal.
func TestValidateQueryAndIdentifiers(t *testing.T) {
	// Check the inclusive decoded-value boundary before rejecting unknown names, duplicates, and oversized cursor values.
	maxQueryValueBytes := testConfig().Server.MaxQueryValueBytes
	assert.NoError(t, ValidateQuery(url.Values{"limit": {"1000"}, "cursor": {strings.Repeat("a", maxQueryValueBytes)}}, maxQueryValueBytes, "limit", "cursor"))
	assert.Error(t, ValidateQuery(url.Values{"unknown": {"x"}}, maxQueryValueBytes, "limit"))
	assert.Error(t, ValidateQuery(url.Values{"limit": {"", "1"}}, maxQueryValueBytes, "limit"))
	assert.Error(t, ValidateQuery(url.Values{"cursor": {strings.Repeat("a", maxQueryValueBytes+1)}}, maxQueryValueBytes, "cursor"))
	_, err := ParseAndValidateQuery("cursor=%zz", maxQueryValueBytes, "cursor")
	assert.ErrorIs(t, err, errInvalidRequest)

	// Identifier and enum checks enforce exact contract syntax independently from query decoding.
	assert.NoError(t, ValidateEnum("schema", "schema", "context"))
	assert.ErrorIs(t, ValidateEnum("unknown", "schema", "context"), errInvalidRequest)
	assert.NoError(t, ValidateIdentifier(strings.Repeat("a", 255)))
	assert.Error(t, ValidateIdentifier(".."))
	assert.Error(t, ValidateResourceName("a/b"))
}

// TestNonCollectionRoutesRejectQueries verifies every parameterless API resource rejects unsupported query parameters.
func TestNonCollectionRoutesRejectQueries(t *testing.T) {
	// Arrange healthy selections, relationships, and canonical manifest bytes so every queryless route can succeed.
	fixture := mappingFixture()
	current := fixture.releases["1.0.0"]
	current.ManifestBytes = mustTestManifest(t)
	fixture.releases["1.0.0"] = current
	paths := []string{
		"/v1/registry",
		"/v1/releases/1.0.0",
		"/v1/releases/1.0.0/manifest",
		"/v1/releases/1.0.0/artifacts/schema/device",
		"/v1/artifacts/rev-schema/metadata",
		"/v1/artifacts/rev-schema",
		"/v1/artifacts/rev-schema/resources/example",
		"/v1/resources/schema/device/rev-schema",
		"/v1/releases/1.0.0/schemas/device",
		"/v1/releases/1.0.0/schemas/device/content",
		"/v1/releases/1.0.0/schemas/device/contexts",
		"/v1/releases/1.0.0/schemas/device/package",
		"/v1/releases/1.0.0/schemas/device/stores",
		mappingBase,
		mappingBase + "/package",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			server := artifactTestServer(fixture)
			// Establish a successful baseline so missing routes or invalid fixtures cannot masquerade as query rejection.
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				response := serveArtifactRequest(server, method, path)
				require.Equal(t, http.StatusOK, response.Code, "%s: %s", method, response.Body.String())
			}

			// Exercise unknown names, collection-only parameters, empty values, duplicates, encoded names, and malformed syntax.
			for _, query := range []string{
				"unknown=x", "cursor=x", "limit=1", "unknown=", "unknown",
				"unknown=x&unknown=y", "%75nknown=x", "unknown=%zz", "unknown=x;y=z",
			} {
				t.Run(query, func(t *testing.T) {
					for _, variant := range []struct {
						name, method, condition string
					}{
						{"GET", http.MethodGet, ""},
						{"conditional GET", http.MethodGet, "*"},
						{"HEAD", http.MethodHead, ""},
					} {
						t.Run(variant.name, func(t *testing.T) {
							// Execute the full handler stack; wildcard validators MUST NOT hide invalid queries behind a 304 response.
							request := httptest.NewRequest(variant.method, path+"?"+query, nil)
							request.Header.Set("If-None-Match", variant.condition)
							response := httptest.NewRecorder()
							server.Handler().ServeHTTP(response, request)

							// Verify the stable error, resolved current version, and absence of success or selected-resource metadata.
							assert.Equal(t, http.StatusBadRequest, response.Code)
							assert.Equal(t, "1.0.0", response.Header().Get("Schema-Version"))
							for _, header := range []string{
								"Selected-Schema-Version",
								"ETag",
								"Digest",
								"Manifest-Digest",
								"Artifact-Revision",
								"Resource-Name",
							} {
								assert.Empty(t, response.Header().Get(header), header)
							}
							if variant.method == http.MethodHead {
								assert.Empty(t, response.Body.String())
							} else {
								assert.Contains(t, response.Body.String(), `"code":"invalid-query-parameter"`)
							}
						})
					}
				})
			}

			// Remove registry availability and preserve its precedence over application-level query errors for both methods.
			server.releases = release.New(releaseTestReader{err: postgres.ErrNoActiveRelease})
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				response := serveArtifactRequest(server, method, path+"?unknown=x")
				assert.Equal(t, http.StatusServiceUnavailable, response.Code)
				assert.Empty(t, response.Header().Get("Schema-Version"))
				assert.Empty(t, response.Header().Get("Selected-Schema-Version"))
				if method == http.MethodHead {
					assert.Empty(t, response.Body.String())
				} else {
					assert.Contains(t, response.Body.String(), `"code":"no-active-release"`)
				}
			}
		})
	}
}

// TestConfiguredMetadataLimits verifies inclusive boundaries for smaller and larger configured limits.
func TestConfiguredMetadataLimits(t *testing.T) {
	// Test both unusually small and larger configured budgets rather than relying on built-in defaults.
	for _, limit := range []int{32, 64 * 1024} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			cfg := testConfig().Server
			cfg.MaxRequestTargetBytes = limit
			cfg.MaxHeaderFieldBytes = limit
			cfg.MaxHeaderBytes = 2 * limit
			// An exact-size request target succeeds; one additional byte fails before route handling.
			request := httptest.NewRequest(http.MethodGet, "/"+strings.Repeat("a", limit-1), nil)
			assert.NoError(t, ValidateRequestMetadata(request, cfg))
			request.RequestURI += "a"
			assert.ErrorIs(t, ValidateRequestMetadata(request, cfg), errInvalidRequest)

			// Repeated fields reach the aggregate boundary independently of each field's inclusive limit.
			request = requestWithHeader("X-Test", strings.Repeat("a", limit-len("X-Test")))
			assert.NoError(t, ValidateRequestMetadata(request, cfg))
			request.Header.Add("X-Test", request.Header.Get("X-Test"))
			assert.NoError(t, ValidateRequestMetadata(request, cfg))
			request.Header.Add("X", "")
			assert.ErrorIs(t, ValidateRequestMetadata(request, cfg), errInvalidRequest)

			// A single oversized field must also fail when the aggregate header budget would otherwise allow it.
			request = requestWithHeader("X-Test", strings.Repeat("a", limit-len("X-Test")+1))
			assert.ErrorIs(t, ValidateRequestMetadata(request, cfg), errInvalidRequest)
		})
	}
}

// TestConfiguredQueryLimits verifies configured limits count decoded bytes rather than encoded characters.
func TestConfiguredQueryLimits(t *testing.T) {
	// Use percent-encoded multibyte text so the validator must count decoded UTF-8 bytes rather than encoded characters.
	for _, limit := range []int{4, 16 * 1024} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			// Accept the exact decoded boundary, then reject one additional decoded byte with the same configured limit.
			values, err := ParseAndValidateQuery("cursor="+strings.Repeat("%C3%A9", limit/2), limit, "cursor")
			assert.NoError(t, err)
			assert.Len(t, values.Get("cursor"), limit)
			_, err = ParseAndValidateQuery("cursor="+strings.Repeat("%C3%A9", limit/2)+"a", limit, "cursor")
			assert.ErrorIs(t, err, errInvalidRequest)
		})
	}
}

// requestWithHeader supplies a bodyless GET with one controlled header for metadata validation cases.
func requestWithHeader(name, value string) *http.Request {
	// Override one field on an otherwise valid read request to isolate header validation behavior.
	request := httptest.NewRequest(http.MethodGet, "/v1/releases", nil)
	request.Header.Set(name, value)
	return request
}

// requestWithTransferCoding supplies unsupported chunked request framing without relying on an actual network exchange.
func requestWithTransferCoding() *http.Request {
	// Set parsed framing metadata directly so the test need not run an actual chunked exchange.
	request := httptest.NewRequest(http.MethodGet, "/v1/releases", nil)
	request.TransferEncoding = []string{"chunked"}
	return request
}

// requestWithUnknownLengthBody supplies a nonempty body whose unknown length MUST NOT bypass the bodiless request contract.
func requestWithUnknownLengthBody() *http.Request {
	// Attach a body after construction and mark its length unknown to prevent Content-Length-only validation from passing.
	request := httptest.NewRequest(http.MethodGet, "/v1/releases", nil)
	request.Body = io.NopCloser(strings.NewReader("body"))
	request.ContentLength = -1
	return request
}

// requestWithSecondContentCoding supplies multiple coding fields so an initial identity value cannot hide a later unsupported coding.
func requestWithSecondContentCoding() *http.Request {
	// Preserve repeated field values so inspecting only the first coding would incorrectly accept this request.
	request := requestWithHeader("Content-Encoding", "identity")
	request.Header.Add("Content-Encoding", "gzip")
	return request
}
