package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWriteRepresentationEncodesGzipAndSuppressesHeadBody verifies gzip integrity headers and HEAD parity
// for encoded length and validators without a body.
func TestWriteRepresentationEncodesGzipAndSuppressesHeadBody(t *testing.T) {
	// Build gzip from exact identity bytes while retaining their separate resource integrity digest.
	identity := []byte(`{"ok":true}`)
	digestSum := sha256.Sum256(identity)
	digest := "sha-256:" + hex.EncodeToString(digestSum[:])
	response := httptest.NewRecorder()
	err := WriteRepresentation(response, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         identity,
		Schema:       "1.0.0",
		Digest:       digest,
		Method:       http.MethodGet,
		AcceptCoding: "gzip"},
	)

	require.NoError(t, err)
	assert.Equal(t, "gzip", response.Header().Get("Content-Encoding"))
	assert.Equal(t, "Accept-Encoding", response.Header().Get("Vary"))
	assert.Equal(t, "1.0.0", response.Header().Get("Schema-Version"))
	assert.Equal(t, digest, response.Header().Get("Artifact-Digest"))
	assert.NotEmpty(t, response.Header().Get("ETag"))
	assert.Equal(t, strconv.Itoa(response.Body.Len()), response.Header().Get("Content-Length"))

	// Decode the selected representation before comparing HEAD with a matching gzip GET baseline.
	plain, err := decompress(response.Body.Bytes())
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(plain))

	head := httptest.NewRecorder()
	require.NoError(t, WriteRepresentation(head, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         []byte(`{}`),
		Method:       http.MethodHead,
		AcceptCoding: "gzip",
	}))
	assert.Empty(t, head.Body.String())
	assert.Equal(t, "gzip", head.Header().Get("Content-Encoding"))

	get := httptest.NewRecorder()
	require.NoError(t, WriteRepresentation(get, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         []byte(`{}`),
		Method:       http.MethodGet,
		AcceptCoding: "gzip",
	}))
	assert.Equal(t, get.Header().Get("Content-Length"), head.Header().Get("Content-Length"))
	assert.Equal(t, get.Header().Get("ETag"), head.Header().Get("ETag"))
}

// TestWriteRepresentationReturnsBodyless406ForForbiddenCodings verifies explicit exclusion of supported codings
// returns no content or coding metadata.
func TestWriteRepresentationReturnsBodyless406ForForbiddenCodings(t *testing.T) {
	// Exclude both supported codings and require a bodyless error without successful representation metadata.
	response := httptest.NewRecorder()
	err := WriteRepresentation(response, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         []byte(`{"ok":true}`),
		Method:       http.MethodGet,
		AcceptCoding: "identity;q=0, gzip;q=0",
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotAcceptable, response.Code)
	assert.Empty(t, response.Body.String())
	assert.Equal(t, "no-cache", response.Header().Get("Cache-Control"))
	assert.Empty(t, response.Header().Get("Content-Encoding"))
	assert.Empty(t, response.Header().Get("Vary"))
}

// TestWriteRepresentationDoesNotCommitAfterClientCancellation verifies canceled encoding returns context.Canceled
// without setting headers or writing content.
func TestWriteRepresentationDoesNotCommitAfterClientCancellation(t *testing.T) {
	// Cancel before encoding so the writer must remain untouched and available for a replacement error response.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := httptest.NewRecorder()
	err := WriteRepresentation(response, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         []byte(`{"ok":true}`),
		Method:       http.MethodGet,
		AcceptCoding: "gzip",
		Context:      ctx,
	})
	require.ErrorIs(t, err, context.Canceled)

	// The recorder's default status is not proof of commitment; empty headers and body establish no response was written.
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Empty(t, response.Header())
	assert.Empty(t, response.Body.String())
}

// TestWriteRepresentationStopsOnClientDisconnect verifies a real transport disconnect cancels in-progress compression
// within the test deadline.
func TestWriteRepresentationStopsOnClientDisconnect(t *testing.T) {
	// Start a large gzip representation on a real transport and signal handler entry before closing the client connection.
	body := bytes.Repeat([]byte("x"), 16*1024*1024)
	started := make(chan struct{})
	finished := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(started)
		finished <- WriteRepresentation(writer, Representation{
			Status:       http.StatusOK,
			MediaType:    "application/json",
			Body:         body,
			Method:       request.Method,
			AcceptCoding: request.Header.Get("Accept-Encoding"),
			Context:      request.Context(),
		})
	}))
	defer server.Close()

	connection, err := net.Dial("tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	_, err = connection.Write([]byte("GET / HTTP/1.1\r\nHost: test\r\nAccept-Encoding: gzip\r\n\r\n"))
	require.NoError(t, err)
	<-started
	require.NoError(t, connection.Close())

	// Bound the wait for cancellation to stop representation work after the transport disappears.
	select {
	case err := <-finished:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("representation work did not stop after client disconnect")
	}
}

// TestValidatorsAreRepresentationSpecific verifies identity and gzip validators differ and conditional
// matching accepts lists and wildcards, not malformed tags.
func TestValidatorsAreRepresentationSpecific(t *testing.T) {
	// Encode the same identity content in both supported forms before evaluating list and wildcard revalidation.
	identity, err := EncodeRepresentation([]byte("body"), Identity)
	require.NoError(t, err)
	gzip, err := EncodeRepresentation([]byte("body"), Gzip)
	require.NoError(t, err)
	assert.NotEqual(t, ETag(identity), ETag(gzip))
	assert.True(t, MatchesIfNoneMatch(`"other", `+ETag(identity), ETag(identity)))
	assert.True(t, MatchesIfNoneMatch("*", ETag(identity)))
	assert.False(t, MatchesIfNoneMatch("malformed", ETag(identity)))
}

// TestETagUsesSelectedRepresentationAndExactIdentityDigest verifies valid stored identity digests
// remain validators while gzip and changed catalog evidence produce different tags.
func TestETagUsesSelectedRepresentationAndExactIdentityDigest(t *testing.T) {
	// Compare stored identity digest reuse with compressed-byte hashing and catalog-dependent redirect validators.
	identity := []byte(`{"items":[],"nextCursor":"opaque"}`)
	gzip, err := EncodeRepresentation(identity, Gzip)
	require.NoError(t, err)
	digestSum := sha256.Sum256(identity)
	digest := "sha-256:" + hex.EncodeToString(digestSum[:])

	identityTag := ETagForRepresentation(identity, Identity, digest)
	assert.Equal(t, `"`+digest+`"`, identityTag)
	assert.Equal(t, ETag(identity), ETagForRepresentation(identity, Identity, "not-a-digest"))
	assert.NotEqual(t, identityTag, ETagForRepresentation(gzip, Gzip, digest))
	assert.NotEqual(t, RedirectETag("/v1/releases/1.0.0", []byte("first")), RedirectETag("/v1/releases/1.0.0", []byte("second")))
}

// TestRedirectETagPreservesFraming verifies streaming hashes match the existing exact-byte validator format.
func TestRedirectETagPreservesFraming(t *testing.T) {
	for _, test := range []struct {
		name     string
		location string
		catalog  []byte
	}{
		{name: "empty"},
		{name: "location only", location: "/v1/releases/1.0.0"},
		{name: "catalog only", catalog: []byte("entry")},
		{name: "single digit length", location: "/v1/artifacts/a", catalog: bytes.Repeat([]byte("x"), 9)},
		{name: "two digit length", location: "/v1/artifacts/a", catalog: bytes.Repeat([]byte("x"), 10)},
		{name: "three digit length", location: "/v1/artifacts/a", catalog: bytes.Repeat([]byte("x"), 100)},
		{name: "binary catalog", location: "/v1/artifacts/a", catalog: []byte{'a', 0, 0xff, 'b'}},
		{name: "large catalog", location: "/v1/artifacts/a", catalog: bytes.Repeat([]byte("catalog"), 1024*1024)},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Construct the legacy frame independently using bounded test inputs.
			frame := bytes.NewBufferString("ocg-redirect-v1\x00")
			frame.WriteString(strconv.Itoa(len(test.catalog)))
			frame.WriteByte(0)
			frame.Write(test.catalog)
			frame.WriteByte(0)
			frame.WriteString(test.location)
			assert.Equal(t, ETag(frame.Bytes()), RedirectETag(test.location, test.catalog))
		})
	}

	// Length framing distinguishes inputs with otherwise identical concatenated bytes.
	assert.NotEqual(t, RedirectETag("b\x00c", []byte("a")), RedirectETag("c", []byte("a\x00b")))
}

// TestWriteRepresentationAppliesConditionalResponse verifies unchanged selected content returns bodiless 304 while
// updating current-version headers and omitting content length.
func TestWriteRepresentationAppliesConditionalResponse(t *testing.T) {
	// Capture a gzip validator, then reuse identical selected bytes after the current pointer's version changes.
	body := []byte(`{"items":[],"nextCursor":"stable-cursor"}`)
	first := httptest.NewRecorder()
	require.NoError(t, WriteRepresentation(first, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         body,
		Schema:       "1.0.0",
		Method:       http.MethodGet,
		AcceptCoding: "gzip",
	}))

	// The validator follows representation bytes, while version headers may reflect a newer resolved request snapshot.
	conditional := httptest.NewRecorder()
	require.NoError(t, WriteRepresentation(conditional, Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         body,
		Schema:       "2.0.0",
		Selected:     "1.0.0",
		Method:       http.MethodGet,
		AcceptCoding: "gzip",
		IfNoneMatch:  first.Header().Get("ETag"),
	}))
	assert.Equal(t, http.StatusNotModified, conditional.Code)
	assert.Empty(t, conditional.Body.String())
	assert.Equal(t, first.Header().Get("ETag"), conditional.Header().Get("ETag"))
	assert.Equal(t, "2.0.0", conditional.Header().Get("Schema-Version"))
	assert.Equal(t, "1.0.0", conditional.Header().Get("Selected-Schema-Version"))
	assert.Equal(t, "Accept-Encoding", conditional.Header().Get("Vary"))
	assert.Equal(t, "no-cache", conditional.Header().Get("Cache-Control"))
	assert.Empty(t, conditional.Header().Get("Content-Length"))
}

// TestIfNoneMatchAcceptsListsWildcardsAndRejectsMalformedTags verifies weak comparison works within lists and
// malformed quoting never matches.
func TestIfNoneMatchAcceptsListsWildcardsAndRejectsMalformedTags(t *testing.T) {
	// Require syntactically valid quoted tags even when using weak comparison for safe-method revalidation.
	tag := `"sha-256:abc"`
	assert.True(t, MatchesIfNoneMatch(`"other", W/`+tag, tag))
	assert.True(t, MatchesIfNoneMatch("*", tag))
	assert.False(t, MatchesIfNoneMatch(`W/sha-256:abc`, tag))
	assert.False(t, MatchesIfNoneMatch(`"unterminated`, tag))
}

// TestRelativeLinkIsServerOwnedAndEscapesEachSegmentOnce verifies slashes, percent sequences, and Unicode remain
// escaped data inside server-owned path segments.
func TestRelativeLinkIsServerOwnedAndEscapesEachSegmentOnce(t *testing.T) {
	// Treat slashes and existing percent text as segment data, including each UTF-8 byte of Unicode input.
	link, err := RelativeLink("v1", "releases", "1.0.0", "resources", "name/%2f/%2e/✓")
	require.NoError(t, err)
	assert.Equal(t, "/v1/releases/1.0.0/resources/name%2F%252f%2F%252e%2F%E2%9C%93", link)
}

// TestRelativeLinkRejectsUnsafeSegments verifies empty, traversal, and Unicode-control-containing segments cannot
// become response links.
func TestRelativeLinkRejectsUnsafeSegments(t *testing.T) {
	// Reject empty identities, traversal markers, and control characters before a response link can be produced.
	for _, segment := range []string{"", ".", "..", "name\r\nLocation: https://invalid", "name\u0085"} {
		_, err := RelativeLink("v1", segment)
		assert.ErrorIs(t, err, ErrUnsafeResponseMetadata)
	}
}

// TestWriteRedirectIsConditionalAndDoesNotUseRequestAuthority verifies relative redirect targets,
// version metadata, and bodyless revalidation without request-derived authority.
func TestWriteRedirectIsConditionalAndDoesNotUseRequestAuthority(t *testing.T) {
	// Build a server-owned relative destination and capture its catalog-bound redirect validator.
	location, err := RelativeLink("v1", "releases", "1.0.0")
	require.NoError(t, err)
	response := httptest.NewRecorder()
	require.NoError(t, WriteRedirect(response, Redirect{
		Location:     location,
		Schema:       "2.0.0",
		Selected:     "1.0.0",
		CatalogEntry: []byte("https://catalog.example/schema"),
	}))
	assert.Equal(t, http.StatusTemporaryRedirect, response.Code)
	assert.Equal(t, "/v1/releases/1.0.0", response.Header().Get("Location"))
	assert.Equal(t, "2.0.0", response.Header().Get("Schema-Version"))
	assert.Equal(t, "1.0.0", response.Header().Get("Selected-Schema-Version"))
	assert.Empty(t, response.Body.String())

	// Revalidation omits Location and body while still reporting the request's newly resolved current version.
	conditional := httptest.NewRecorder()
	require.NoError(t, WriteRedirect(conditional, Redirect{
		Location:     location,
		Schema:       "3.0.0",
		CatalogEntry: []byte("https://catalog.example/schema"),
		IfNoneMatch:  response.Header().Get("ETag"),
	}))
	assert.Equal(t, http.StatusNotModified, conditional.Code)
	assert.Empty(t, conditional.Body.String())
	assert.Empty(t, conditional.Header().Get("Location"))
	assert.Equal(t, "3.0.0", conditional.Header().Get("Schema-Version"))
}

// TestWriteRepresentationDoesNotCommitOnLateFailure verifies injected header text fails without headers or partial success bodies.
func TestWriteRepresentationDoesNotCommitOnLateFailure(t *testing.T) {
	// Inject header-breaking media metadata into an otherwise successful representation and require an untouched writer.
	response := httptest.NewRecorder()
	err := WriteRepresentation(response, Representation{
		Status:    http.StatusOK,
		MediaType: "application/json\r\nX-Injected: true",
		Body:      []byte("{}"),
		Method:    http.MethodGet,
	})
	require.ErrorIs(t, err, ErrUnsafeResponseMetadata)
	assert.Empty(t, response.Header())
	assert.Empty(t, response.Body.String())
}

// TestWriteRedirectRejectsUnsafeLocationWithoutCommitting verifies header injection, authority references,
// and backslash targets fail without response commitment.
func TestWriteRedirectRejectsUnsafeLocationWithoutCommitting(t *testing.T) {
	// Exercise header injection and authority-like destination forms without allowing partial redirect headers to escape.
	for _, location := range []string{
		"/v1/releases/1.0.0\r\nLocation: https://invalid",
		"//attacker.example/path",
		"/\\attacker.example/path",
	} {
		response := httptest.NewRecorder()
		err := WriteRedirect(response, Redirect{Location: location})
		require.ErrorIs(t, err, ErrUnsafeResponseMetadata)
		assert.Empty(t, response.Header())
		assert.Empty(t, response.Body.String())
	}
}

// TestWriteRepresentationRejectsBodyForbiddenStatus verifies a body-bearing representation cannot use a no-content
// status or commit metadata.
func TestWriteRepresentationRejectsBodyForbiddenStatus(t *testing.T) {
	// Pair content with a no-content status so validation must fail before publishing metadata or bytes.
	response := httptest.NewRecorder()
	err := WriteRepresentation(response, Representation{
		Status:    http.StatusNoContent,
		MediaType: "application/json",
		Body:      []byte("{}"),
		Method:    http.MethodGet,
	})
	require.ErrorIs(t, err, ErrUnsafeResponseMetadata)
	assert.Empty(t, response.Header())
	assert.Empty(t, response.Body.String())
}

// TestRepresentationRejectsInvalidMediaAndMethod verifies malformed media types and non-read methods fail response validation.
func TestRepresentationRejectsInvalidMediaAndMethod(t *testing.T) {
	// Isolate media syntax and method validation using otherwise body-capable success metadata.
	for _, test := range []struct{ mediaType, method string }{
		{mediaType: "invalid media type", method: http.MethodGet},
		{mediaType: "application/json", method: http.MethodPost},
	} {
		err := validateRepresentation(Representation{
			Status:    http.StatusOK,
			MediaType: test.mediaType,
			Method:    test.method,
		})
		require.ErrorIs(t, err, ErrUnsafeResponseMetadata)
	}
}
