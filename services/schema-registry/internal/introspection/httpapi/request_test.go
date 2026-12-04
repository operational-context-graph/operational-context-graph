package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestValidateRequestMetadata verifies bodyless GET requests pass and unsupported methods, bodies, codings, and exceeded target/header budgets fail.
func TestValidateRequestMetadata(t *testing.T) {
	// Establish a valid bodyless request before isolating unsupported framing, coding, method, and metadata-budget cases.
	valid := httptest.NewRequest(http.MethodGet, "/v1/releases", nil)
	assert.NoError(t, ValidateRequestMetadata(valid))

	aggregateHeaders := httptest.NewRequest(http.MethodGet, "/", nil)
	// Each field remains valid while the aggregate crosses the request budget.
	for range maxHeaderBytes/maxHeaderFieldBytes + 2 {
		aggregateHeaders.Header.Add("X-Test", strings.Repeat("a", maxHeaderFieldBytes-len("X-Test")))
	}

	cases := []struct {
		name    string
		request *http.Request
	}{
		{"target one over", httptest.NewRequest(http.MethodGet, "/"+strings.Repeat("a", maxRequestTargetBytes), nil)},
		{"body", httptest.NewRequest(http.MethodGet, "/v1/releases", strings.NewReader("x"))},
		{"transfer coding", requestWithTransferCoding()},
		{"content coding", requestWithHeader("Content-Encoding", "gzip")},
		{"unknown length body", requestWithUnknownLengthBody()},
		{"second content coding", requestWithSecondContentCoding()},
		{"field one over", requestWithHeader("X-Test", strings.Repeat("a", maxHeaderFieldBytes))},
		{"unsupported method", httptest.NewRequest(http.MethodPost, "/", nil)},
		{"aggregate headers over budget", aggregateHeaders},
	}
	// All malformed metadata variants share the same sentinel rather than leaking parser-specific diagnostics.
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) { assert.ErrorIs(t, ValidateRequestMetadata(test.request), errInvalidRequest) })
	}
}

// TestValidateQueryAndIdentifiers verifies inclusive value limits, allowed enums, and identifier rules while rejecting duplicates, unknowns, malformed escapes, and traversal.
func TestValidateQueryAndIdentifiers(t *testing.T) {
	// Check the inclusive decoded-value boundary before rejecting unknown names, duplicates, and oversized cursor values.
	assert.NoError(t, ValidateQuery(url.Values{"limit": {"1000"}, "cursor": {strings.Repeat("a", maxQueryValueBytes)}}, "limit", "cursor"))
	assert.Error(t, ValidateQuery(url.Values{"unknown": {"x"}}, "limit"))
	assert.Error(t, ValidateQuery(url.Values{"limit": {"", "1"}}, "limit"))
	assert.Error(t, ValidateQuery(url.Values{"cursor": {strings.Repeat("a", maxQueryValueBytes+1)}}, "cursor"))
	_, err := ParseAndValidateQuery("cursor=%zz", "cursor")
	assert.ErrorIs(t, err, errInvalidRequest)

	// Identifier and enum checks enforce exact contract syntax independently from query decoding.
	assert.NoError(t, ValidateEnum("schema", "schema", "context"))
	assert.ErrorIs(t, ValidateEnum("unknown", "schema", "context"), errInvalidRequest)
	assert.NoError(t, ValidateIdentifier(strings.Repeat("a", 255)))
	assert.Error(t, ValidateIdentifier(".."))
	assert.Error(t, ValidateResourceName("a/b"))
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

// requestWithUnknownLengthBody supplies a nonempty body whose unknown length MUST NOT bypass the bodyless request contract.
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
