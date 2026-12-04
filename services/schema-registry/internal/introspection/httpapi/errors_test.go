package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestErrorCatalogProducesStableSafeEnvelopes verifies every cataloged code has stable status, safe JSON content, no-cache headers, and appropriate retry advice.
func TestErrorCatalogProducesStableSafeEnvelopes(t *testing.T) {
	// Resolve each public definition before exercising status, safe message, cache policy, and retry-header serialization.
	for _, code := range errorCodes() {
		definition, ok := errorDefinitionFor(code)
		require.True(t, ok)
		t.Run(string(code), func(t *testing.T) {
			response := httptest.NewRecorder()
			WriteError(response, code, "/v1/releases/1.0.0", nil, time.Second)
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

// errorCodes enumerates the public catalog so envelope tests cover every supported protocol error.
func errorCodes() []ErrorCode {
	// Keep an explicit catalog inventory so envelope checks cover each supported public identifier.
	return []ErrorCode{
		InvalidRequest, InvalidQueryParameter, InvalidFilterCombination,
		UnsupportedArtifactKind, UnsupportedSchemaClass, InvalidCursor,
		VersionsNotComparable, ReleaseNotFound, ArtifactNotInRelease,
		ArtifactNotFound, ResourceNotFound, SchemaNotInRelease, URINotInRelease,
		LogicalArtifactNotFound, NotAcceptable, ReadLimitExceeded,
		InconsistentRegistryState, InternalError, NoActiveRelease, RegistryUnavailable,
	}
}

// TestWriteErrorMapsUnknownCodeWithoutCauseDisclosure verifies unknown internal codes become safe InternalError
// responses without exposing the original text.
func TestWriteErrorMapsUnknownCodeWithoutCauseDisclosure(t *testing.T) {
	// Supply diagnostic-looking text as an unknown code and require a generic internal-error representation instead.
	response := httptest.NewRecorder()
	WriteError(response, "database password SELECT stack trace", "", nil, 0)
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
	WriteErrorWithMetadata(response, ReleaseNotFound, "", nil, 0, ErrorMetadata{SchemaVersion: "2.0.0"})
	assert.Equal(t, "2.0.0", response.Header().Get("Schema-Version"))
	assert.Empty(t, response.Header().Get("Selected-Schema-Version"))

	response = httptest.NewRecorder()
	WriteErrorWithMetadata(response, NotAcceptable, "", nil, 0, ErrorMetadata{SchemaVersion: "2.0.0", SelectedSchemaVersion: "1.0.0"})
	assert.Equal(t, "2.0.0", response.Header().Get("Schema-Version"))
	assert.Equal(t, "1.0.0", response.Header().Get("Selected-Schema-Version"))
}
