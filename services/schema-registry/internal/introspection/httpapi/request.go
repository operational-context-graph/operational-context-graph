package httpapi

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	config "github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
)

var errInvalidRequest = errors.New("invalid request")

// collectionSelfLink retains validated filters and pagination under a server-owned path.
func collectionSelfLink(path string, values url.Values, limit int) string {
	// Clone validated query slices so canonical link construction cannot mutate the request's effective parameters.
	query := make(url.Values, len(values)+1)
	for key, value := range values {
		query[key] = append([]string(nil), value...)
	}
	// Include the effective page size even when the caller relies on its default.
	query.Set("limit", strconv.Itoa(limit))
	// Encode filter and cursor values as data beneath the server-owned relative collection path.
	return path + "?" + query.Encode()
}

// ValidateRequestMetadata rejects malformed and over-budget read requests before
// route-specific parsing or database acquisition, using the configured server limits.
func ValidateRequestMetadata(request *http.Request, cfg config.ServerConfig) error {
	// Bound the request target and restrict methods before inspecting bodies or headers.
	if request == nil || len(request.RequestURI) > cfg.MaxRequestTargetBytes {
		return errInvalidRequest
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		return errInvalidRequest
	}
	if request.Body != nil && request.Body != http.NoBody {
		// Inspect body presence, not only Content-Length; unknown-length bodies still violate the read-only request contract.
		return errInvalidRequest
	}

	// Read-only requests cannot introduce transfer framing or nonidentity content codings.
	if len(request.TransferEncoding) > 0 {
		return errInvalidRequest
	}
	for _, contentEncoding := range request.Header.Values("Content-Encoding") {
		// Check every field value so an initial identity coding cannot conceal another unsupported coding.
		for coding := range strings.SplitSeq(contentEncoding, ",") {
			if coding = strings.TrimSpace(coding); coding != "" && !strings.EqualFold(coding, "identity") {
				return errInvalidRequest
			}
		}
	}
	// Enforce individual field and aggregate decoded-header budgets across repeated field values.
	total := 0
	for name, values := range request.Header {
		for _, value := range values {
			fieldSize := len(name) + len(value)
			if fieldSize > cfg.MaxHeaderFieldBytes {
				return errInvalidRequest
			}
			if fieldSize > cfg.MaxHeaderBytes-total {
				return errInvalidRequest
			}
			total += fieldSize
		}
	}
	return nil
}

// ValidateQuery permits exactly the named parameters and limits each decoded value to the given size limit.
func ValidateQuery(values url.Values, maxQueryValueBytes int, allowed ...string) error {
	// Duplicate and empty values are ambiguous even when the parameter name itself is permitted.
	permitted := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		permitted[name] = struct{}{}
	}
	// Validate the parsed multimap without silently selecting one duplicate value or discarding unknown names.
	for name, entries := range values {
		if _, ok := permitted[name]; !ok || len(entries) != 1 || entries[0] == "" || len(entries[0]) > maxQueryValueBytes {
			return errInvalidRequest
		}
	}
	return nil
}

// ParseAndValidateQuery rejects malformed percent escapes before validating the
// decoded values that route handlers consume against the given size limit.
func ParseAndValidateQuery(raw string, maxQueryValueBytes int, allowed ...string) (url.Values, error) {
	// Reject decoding errors rather than accepting the partial values returned by the URL parser.
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, errInvalidRequest
	}
	// Apply route-specific names and decoded-value bounds only after complete parsing succeeds.
	if err := ValidateQuery(values, maxQueryValueBytes, allowed...); err != nil {
		return nil, err
	}
	return values, nil
}

// ValidateEnum accepts only one of the route-defined values.
func ValidateEnum(value string, allowed ...string) error {
	// Match exact caller-provided contract values without case folding or fallback defaults.
	if slices.Contains(allowed, value) {
		return nil
	}
	return errInvalidRequest
}

// ValidateIdentifier checks a route identifier without accepting dot segments.
func ValidateIdentifier(value string) error {
	// Reuse artifact revision syntax, including its length, character, and dot-segment restrictions.
	if !artifact.ValidRevision(value) {
		return errInvalidRequest
	}
	return nil
}

// ValidateResourceName checks a route resource name.
func ValidateResourceName(value string) error {
	// Delegate resource-specific syntax rather than applying the more restrictive logical-type rules.
	if !artifact.ValidResourceName(value) {
		return errInvalidRequest
	}
	return nil
}
