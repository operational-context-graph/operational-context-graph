package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
)

// TestErrorCatalogProducesStableSafeEnvelopes verifies every cataloged code has stable status, safe JSON content, no-cache headers, and appropriate retry advice.
func TestErrorCatalogProducesStableSafeEnvelopes(t *testing.T) {
	// Resolve each public definition before exercising status, safe message, cache policy, and retry-header serialization.
	for _, code := range errorCodes() {
		definition, ok := errorDefinitionFor(code)
		require.True(t, ok)
		t.Run(string(code), func(t *testing.T) {
			response := httptest.NewRecorder()
			WriteError(response, httptest.NewRequest(http.MethodGet, "/", nil), code, "/v1/releases/1.0.0", nil, time.Second)
			assert.Equal(t, definition.status, response.Code)
			assert.Equal(t, "application/json", response.Header().Get("Content-Type"))
			assert.Equal(t, "no-cache", response.Header().Get("Cache-Control"))
			if definition.status == http.StatusTooManyRequests || definition.status == http.StatusServiceUnavailable {
				assert.Equal(t, "1", response.Header().Get("Retry-After"))
			}
			// Decode the public envelope and ensure internal diagnostic vocabulary never appears in its serialized body.
			var envelope errorEnvelope
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &envelope))
			assert.Equal(t, code, envelope.Error.Code)
			assert.Equal(t, definition.message, envelope.Error.Message)
			assert.NotContains(t, response.Body.String(), "password")
			assert.NotContains(t, response.Body.String(), "stack")
		})
	}
}

// TestErrorResponsesNegotiateCoding verifies middleware and resolved errors share GET and HEAD representation semantics.
func TestErrorResponsesNegotiateCoding(t *testing.T) {
	// Build real release routes so selected errors resolve both versions before media negotiation fails.
	manifest := mustTestManifest(t)
	current := model.Release{SchemaVersion: "1.0.0", ActivationSequence: 1, ManifestBytes: manifest, ManifestDigest: digest(manifest)}
	for _, scenario := range []struct {
		name     string
		code     ErrorCode
		status   int
		resolved bool
		prepare  func(*Server, *http.Request)
	}{
		{
			"draining",
			RegistryUnavailable,
			http.StatusServiceUnavailable,
			false,
			func(s *Server, _ *http.Request) { s.Drain() },
		},
		{
			"saturated",
			ReadLimitExceeded,
			http.StatusTooManyRequests,
			false,
			func(s *Server, _ *http.Request) {
				for range cap(s.admission) {
					s.admission <- struct{}{}
				}
			},
		},
		{
			"invalid metadata",
			InvalidRequest,
			http.StatusBadRequest,
			false,
			func(_ *Server, r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
		},
		{
			"resolved media error",
			NotAcceptable,
			http.StatusNotAcceptable,
			true,
			func(_ *Server, r *http.Request) { r.Header.Set("Accept", "text/plain") },
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			// Install a read sentinel; pre-admission failures MUST NOT enter registry-dependent handlers.
			server := releaseTestServer(&releaseTestSnapshot{
				current:  model.CurrentState{SchemaVersion: current.SchemaVersion, ActivationSequence: 1, SnapshotSequence: 1},
				releases: []model.Release{current},
			})
			handlerCalls := 0
			server.api.Use(func(c *gin.Context) { handlerCalls++; c.Next() })
			server.api.GET("/error-sentinel", func(c *gin.Context) { c.Status(http.StatusNoContent) })
			server.api.HEAD("/error-sentinel", func(c *gin.Context) { c.Status(http.StatusNoContent) })
			path := "/v1/error-sentinel"
			if scenario.resolved {
				path = "/v1/releases/1.0.0"
			}
			// Prepare server state once, then apply request-specific metadata to every representation request.
			scenario.prepare(server, httptest.NewRequest(http.MethodGet, path, nil))
			var identity []byte
			for _, coding := range []string{"identity", "gzip; q=1, identity; q=0", "identity;q=0, gzip;q=0"} {
				var get *httptest.ResponseRecorder
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					request := httptest.NewRequest(method, path, nil)
					request.Header.Set("Accept-Encoding", coding)
					// Only metadata scenarios need per-request preparation; admission state is already configured.
					if scenario.code == InvalidRequest || scenario.resolved {
						scenario.prepare(server, request)
					}
					response := httptest.NewRecorder()
					server.Handler().ServeHTTP(response, request)

					// Verify error status, snapshot boundaries, and absence of success validators before inspecting bytes.
					status := scenario.status
					if coding == "identity;q=0, gzip;q=0" {
						status = http.StatusNotAcceptable
					}
					require.Equal(t, status, response.Code)
					assert.Equal(t, "no-cache", response.Header().Get("Cache-Control"))
					assert.Empty(t, response.Header().Get("ETag"))
					assert.Empty(t, response.Header().Get("Artifact-Digest"))
					if scenario.resolved {
						assert.Equal(t, current.SchemaVersion, response.Header().Get("Schema-Version"))
						assert.Equal(t, current.SchemaVersion, response.Header().Get("Selected-Schema-Version"))
					} else {
						assert.Empty(t, response.Header().Get("Schema-Version"))
						assert.Empty(t, response.Header().Get("Selected-Schema-Version"))
					}
					if coding == "identity;q=0, gzip;q=0" {
						assert.Empty(t, response.Body.Bytes())
						assert.Empty(t, response.Header().Get("Content-Encoding"))
						assert.Empty(t, response.Header().Get("Content-Type"))
						assert.Empty(t, response.Header().Get("Content-Length"))
						assert.Empty(t, response.Header().Get("Retry-After"))
						continue
					}

					// HEAD MUST describe exactly the GET representation without emitting its identity or gzip bytes.
					if method == http.MethodHead {
						assert.Equal(t, get.Header(), response.Header())
						assert.Empty(t, response.Body.Bytes())
						continue
					}
					get = response
					assert.Equal(t, "Accept-Encoding", response.Header().Get("Vary"))
					assert.Equal(t, "application/json", response.Header().Get("Content-Type"))
					assert.Equal(t, strconv.Itoa(response.Body.Len()), response.Header().Get("Content-Length"))
					body := response.Body.Bytes()
					if coding != "identity" {
						require.Equal(t, "gzip", response.Header().Get("Content-Encoding"))
						var err error
						body, err = decompress(body)
						require.NoError(t, err)
						assert.Equal(t, identity, body)
						// Repeat gzip GET to detect timestamps or other unstable compression metadata.
						repeated := httptest.NewRecorder()
						server.Handler().ServeHTTP(repeated, request.Clone(request.Context()))
						assert.Equal(t, response.Body.Bytes(), repeated.Body.Bytes())
					} else {
						assert.Empty(t, response.Header().Get("Content-Encoding"))
						identity = append([]byte(nil), body...)
					}
					var envelope errorEnvelope
					require.NoError(t, json.Unmarshal(body, &envelope))
					assert.Equal(t, scenario.code, envelope.Error.Code)
					if scenario.status == http.StatusTooManyRequests || scenario.status == http.StatusServiceUnavailable {
						assert.Equal(t, "1", response.Header().Get("Retry-After"))
					}
				}
			}
			// Neither rejection nor encoding may leak admission slots or invoke the downstream sentinel.
			assert.Zero(t, handlerCalls)
			if scenario.code != ReadLimitExceeded {
				assert.Empty(t, server.admission)
			}
		})
	}
}

// errorCodes enumerates the public catalog so envelope tests cover every supported protocol error.
func errorCodes() []ErrorCode {
	// Keep an explicit catalog inventory so envelope checks cover each supported public identifier.
	return []ErrorCode{
		InvalidRequest,
		InvalidQueryParameter,
		InvalidFilterCombination,
		UnsupportedArtifactKind,
		UnsupportedSchemaClass,
		InvalidCursor,
		VersionsNotComparable,
		ReleaseNotFound,
		ArtifactNotInRelease,
		ArtifactNotFound,
		ResourceNotFound,
		SchemaNotInRelease,
		URINotInRelease,
		LogicalArtifactNotFound,
		NotAcceptable,
		ReadLimitExceeded,
		InconsistentRegistryState,
		InternalError,
		NoActiveRelease,
		RegistryUnavailable,
	}
}

// TestWriteErrorMapsUnknownCodeWithoutCauseDisclosure verifies unknown internal codes become safe InternalError
// responses without exposing the original text.
func TestWriteErrorMapsUnknownCodeWithoutCauseDisclosure(t *testing.T) {
	// Supply diagnostic-looking text as an unknown code and require a generic internal-error representation instead.
	response := httptest.NewRecorder()
	WriteError(response, httptest.NewRequest(http.MethodGet, "/", nil), "database password SELECT stack trace", "", nil, 0)
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), "database password")
	assert.NotContains(t, response.Body.String(), "stack trace")
}

// TestWriteErrorWithMetadataPreservesResolvedVersions verifies error responses retain safely resolved current
// and selected version headers.
func TestWriteErrorWithMetadataPreservesResolvedVersions(t *testing.T) {
	// Contrast current-only metadata with fully resolved current and selected release coordinates.
	t.Parallel()
	response := httptest.NewRecorder()
	WriteErrorWithMetadata(response, httptest.NewRequest(http.MethodGet, "/", nil), ReleaseNotFound, "", nil, 0, ErrorMetadata{SchemaVersion: "2.0.0"})
	assert.Equal(t, "2.0.0", response.Header().Get("Schema-Version"))
	assert.Empty(t, response.Header().Get("Selected-Schema-Version"))

	response = httptest.NewRecorder()
	WriteErrorWithMetadata(response, httptest.NewRequest(http.MethodGet, "/", nil), NotAcceptable, "", nil, 0, ErrorMetadata{SchemaVersion: "2.0.0", SelectedSchemaVersion: "1.0.0"})
	assert.Equal(t, "2.0.0", response.Header().Get("Schema-Version"))
	assert.Equal(t, "1.0.0", response.Header().Get("Selected-Schema-Version"))
}
