package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// ETag returns the strong opaque validator for a selected representation.
func ETag(value []byte) string {
	// Hash the exact selected bytes and quote the digest as a strong entity tag.
	sum := sha256.Sum256(value)
	return `"sha-256:` + hex.EncodeToString(sum[:]) + `"`
}

// ETagForRepresentation returns the validator for the selected bytes. Exact
// identity resources retain their stored digest when it is a valid SHA-256
// descriptor. All other representations use their selected bytes.
func ETagForRepresentation(value []byte, coding ContentCoding, digest string) string {
	// Stored integrity identifies identity bytes only; compressed representations require their own exact-byte validator.
	if coding == Identity && validDigest(digest) {
		return `"` + digest + `"`
	}
	return ETag(value)
}

// RedirectETag returns the validator for a server-owned redirect target and
// the selected catalog entry that produced it.
func RedirectETag(location string, catalogEntry []byte) string {
	// Hash each framed part directly to avoid overflowing a combined allocation size.
	// SHA-256 writes always succeed and preserve the existing redirect validator bytes.
	hash := sha256.New()
	_, _ = io.WriteString(hash, "ocg-redirect-v1\x00")
	_, _ = io.WriteString(hash, strconv.Itoa(len(catalogEntry)))
	_, _ = io.WriteString(hash, "\x00")
	_, _ = hash.Write(catalogEntry)
	_, _ = io.WriteString(hash, "\x00")
	_, _ = io.WriteString(hash, location)
	return `"sha-256:` + hex.EncodeToString(hash.Sum(nil)) + `"`
}

// MatchesIfNoneMatch evaluates a comma-separated If-None-Match field using
// weak comparison, as required for safe GET and HEAD revalidation.
func MatchesIfNoneMatch(header, tag string) bool {
	// Evaluate wildcard and weak validators across the full list without accepting malformed quoted candidates.
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}
		candidate = strings.TrimPrefix(candidate, "W/")
		if validETag(candidate) && candidate == tag {
			return true
		}
	}
	return false
}

// validETag accepts quoted validators without embedded quotes or line breaks.
func validETag(tag string) bool {
	// Reject malformed quoting and header-breaking characters before comparing an opaque validator.
	return len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' && !strings.ContainsAny(tag[1:len(tag)-1], "\r\n\"")
}

// validDigest accepts only the registry's lowercase, prefixed SHA-256 digest format.
func validDigest(digest string) bool {
	// Require the canonical algorithm prefix and exact hexadecimal length before inspecting characters.
	if len(digest) != len("sha-256:")+64 || !strings.HasPrefix(digest, "sha-256:") {
		return false
	}
	// Accept lowercase hexadecimal only so stored identity validators use one stable spelling.
	for _, value := range digest[len("sha-256:"):] {
		if value < '0' || value > '9' && value < 'a' || value > 'f' {
			return false
		}
	}
	return true
}

// ErrUnsafeResponseMetadata identifies metadata that cannot safely form a supported response or redirect.
var ErrUnsafeResponseMetadata = errors.New("unsafe response metadata")

// Representation is a completely assembled response. WriteRepresentation
// never starts a successful response until encoding and validation finish.
type Representation struct {
	Status    int
	MediaType string
	Body      []byte
	Schema    string
	Selected  string
	Digest    string
	// DigestHeader selects the integrity header name. Empty uses Artifact-Digest.
	DigestHeader string
	Method       string
	AcceptCoding string
	Context      context.Context
	IfNoneMatch  string
}

// Redirect is a fully resolved server-owned redirect response.
type Redirect struct {
	Status       int
	Location     string
	Schema       string
	Selected     string
	IfNoneMatch  string
	CatalogEntry []byte
}

// RelativeLink creates a server-owned path from unescaped path segments.
// Callers MUST NOT provide a host, scheme, query, or already escaped segment.
func RelativeLink(segments ...string) (string, error) {
	// Validate individual unescaped segments before joining, preventing path traversal and control-character injection.
	escaped := make([]string, len(segments))
	for index, segment := range segments {
		if segment == "" || segment == "." || segment == ".." || containsControl(segment) {
			return "", ErrUnsafeResponseMetadata
		}
		escaped[index] = escapePathSegment(segment)
	}
	// Join escaped segments beneath the server root without incorporating request authority.
	return "/" + strings.Join(escaped, "/"), nil
}

// escapePathSegment percent-encodes every byte except unreserved URI characters, including slashes and existing percent signs.
func escapePathSegment(segment string) string {
	// Encode bytes rather than runes so Unicode follows its original UTF-8 byte sequence.
	var builder strings.Builder
	for _, value := range []byte(segment) {
		if value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' || strings.ContainsRune("-._~", rune(value)) {
			builder.WriteByte(value)
			continue
		}
		_, _ = fmt.Fprintf(&builder, "%%%02X", value)
	}
	return builder.String()
}

// containsControl detects Unicode control characters that cannot safely appear in response metadata.
func containsControl(value string) bool {
	// Check Unicode control categories, not only ASCII carriage returns and line feeds.
	return strings.IndexFunc(value, unicode.IsControl) >= 0
}

// WriteRepresentation validates and encodes a response before committing success headers.
// It applies representation-specific validators, suppresses HEAD bodies, and returns bodyless 406 for unacceptable codings.
// Errors before commitment leave the writer available for an error response; write failures may follow commitment.
func WriteRepresentation(writer http.ResponseWriter, value Representation) error {
	// Reject unsafe status, method, and metadata before touching response headers.
	if err := validateRepresentation(value); err != nil {
		return err
	}

	// Unsupported coding preferences produce a bodyless error while retaining safely resolved version headers.
	coding, ok := NegotiateCoding(value.AcceptCoding)
	if !ok {
		writer.Header().Set("Cache-Control", "no-cache")
		if value.Schema != "" {
			writer.Header().Set("Schema-Version", value.Schema)
		}
		if value.Selected != "" {
			writer.Header().Set("Selected-Schema-Version", value.Selected)
		}
		writer.WriteHeader(http.StatusNotAcceptable)
		return nil
	}

	// Finish encoding under request cancellation before publishing success metadata or selecting a validator.
	ctx := value.Context
	if ctx == nil {
		ctx = context.Background()
	}
	body, err := EncodeRepresentationContext(ctx, value.Body, coding)
	// Encoding must finish before commitment so cancellation cannot produce partial success responses.
	if err != nil {
		return err
	}

	// Describe the selected encoded bytes while keeping any integrity digest tied to the original resource content.
	tag := ETagForRepresentation(body, coding, value.Digest)
	writer.Header().Set("Cache-Control", "no-cache")
	if value.Schema != "" {
		writer.Header().Set("Schema-Version", value.Schema)
	}
	if value.Selected != "" {
		writer.Header().Set("Selected-Schema-Version", value.Selected)
	}
	writer.Header().Set("Vary", "Accept-Encoding")
	writer.Header().Set("ETag", tag)
	writer.Header().Set("Content-Type", value.MediaType)
	if value.Digest != "" {
		header := value.DigestHeader
		if header == "" {
			header = "Artifact-Digest"
		}
		writer.Header().Set(header, value.Digest)
	}
	if coding == Gzip {
		writer.Header().Set("Content-Encoding", "gzip")
	}
	writer.Header().Set("Content-Length", strconv.Itoa(len(body)))

	// Conditional revalidation precedes HEAD handling and never sends representation bytes or their content length.
	if MatchesIfNoneMatch(value.IfNoneMatch, tag) {
		writer.Header().Del("Content-Length")
		writer.WriteHeader(http.StatusNotModified)
		return nil
	}
	if value.Method == http.MethodHead {
		writer.WriteHeader(value.Status)
		return nil
	}

	// Body-write errors occur after commitment and cannot be replaced with a fresh error representation.
	writer.WriteHeader(value.Status)
	_, err = writer.Write(body)
	return err
}

// WriteRedirect writes a validated temporary redirect after all representation
// metadata has been assembled. It never derives Location from request headers.
func WriteRedirect(writer http.ResponseWriter, value Redirect) error {
	// Default to a temporary redirect, then validate destination and status before setting headers.
	if value.Status == 0 {
		value.Status = http.StatusTemporaryRedirect
	}
	if value.Status != http.StatusTemporaryRedirect || !validRedirectLocation(value.Location) {
		return ErrUnsafeResponseMetadata
	}

	// Revalidation depends on the selected catalog entry as well as the resolved relative destination.
	tag := RedirectETag(value.Location, value.CatalogEntry)
	writer.Header().Set("Cache-Control", "no-cache")
	writer.Header().Set("ETag", tag)
	if value.Schema != "" {
		writer.Header().Set("Schema-Version", value.Schema)
	}
	if value.Selected != "" {
		writer.Header().Set("Selected-Schema-Version", value.Selected)
	}
	if MatchesIfNoneMatch(value.IfNoneMatch, tag) {
		writer.WriteHeader(http.StatusNotModified)
		return nil
	}

	// Emit Location only for an actual redirect, never for a not-modified response.
	writer.Header().Set("Location", value.Location)
	writer.WriteHeader(value.Status)
	return nil
}

// validateRepresentation requires a body-capable success status, GET or HEAD, and syntactically safe metadata.
func validateRepresentation(value Representation) error {
	// Require a body-capable success status and prevent control characters from entering response metadata.
	if value.Status < http.StatusOK || value.Status > 299 || value.Status == http.StatusNoContent || value.Status == http.StatusResetContent || value.MediaType == "" || containsControl(value.MediaType) || containsControl(value.Schema) || containsControl(value.Selected) || containsControl(value.Digest) {
		return ErrUnsafeResponseMetadata
	}

	// Confirm media syntax separately from the supported safe request methods.
	if _, _, err := mime.ParseMediaType(value.MediaType); err != nil {
		return ErrUnsafeResponseMetadata
	}
	if value.Method != http.MethodGet && value.Method != http.MethodHead {
		return ErrUnsafeResponseMetadata
	}

	return nil
}

// validRedirectLocation accepts absolute-path request URIs without authority,
// credentials, control characters, backslashes, or nonempty parsed queries.
// url.ParseRequestURI treats raw '#' text as path content and allows a trailing '?' with an empty query.
// This check therefore does not guarantee fragment-free or query-marker-free redirect destinations.
func validRedirectLocation(location string) bool {
	// Reject authority-like prefixes and unsafe literal characters before parsing the request URI.
	if location == "" || containsControl(location) || strings.HasPrefix(location, "//") || strings.Contains(location, "\\") {
		return false
	}
	// Inspect parsed coordinates without promising stricter raw query-marker or fragment-marker rejection than the parser provides.
	parsed, err := url.ParseRequestURI(location)
	return err == nil && parsed.Scheme == "" && parsed.Host == "" && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" && strings.HasPrefix(parsed.Path, "/")
}
