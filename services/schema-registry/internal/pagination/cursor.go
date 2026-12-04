// Package pagination provides unsigned stateless keyset cursors.
//
// Pagination cursors are opaque, unsigned, unpadded Base64url-encoded JSON. They do not expire and
// have no signing-key or rotation configuration. The service validates every decoded value, request
// binding, and activated snapshot before use. A valid caller-constructed cursor receives the same
// visibility and service limits as a server-issued cursor. Tokens provide no cryptographic tamper
// detection.
package pagination

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"strconv"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

const (
	maxTokenBytes = 8 * 1024
	cursorVersion = 1
)

// ErrInvalid identifies malformed cursors and mismatched request bindings.
var ErrInvalid = errors.New("invalid cursor")

// Payload contains complete untrusted keyset state. The calling service MUST
// validate its snapshot against visible read-model data before using it.
type Payload struct {
	Version  int               `json:"v"`
	Resource string            `json:"r"`
	Filters  map[string]string `json:"f"`
	Limit    int               `json:"l"`
	Sort     string            `json:"s"`
	Last     string            `json:"a"`
	Snapshot string            `json:"n"`
}

// Codec is safe for concurrent Encode and Decode calls.
type Codec struct{}

// New creates an unsigned cursor codec.
func New() *Codec {
	// Keep codec instances stateless; encoding and decoding need no shared mutable configuration.
	return &Codec{}
}

// Encode creates a canonical versioned JSON cursor with unpadded Base64url.
func (c *Codec) Encode(value Payload) (string, error) {
	// Reject unavailable codecs and incomplete bindings or continuation coordinates before serializing caller input.
	if c == nil || !validPayloadInput(value) {
		return "", ErrInvalid
	}

	// Always emit the supported format version, regardless of the caller's supplied version.
	value.Version = cursorVersion
	// Copy filters so normalization does not mutate the caller's map.
	value.Filters = cloneFilters(value.Filters)

	// Serialize normalized state and bound its JSON size before allocating the encoded representation.
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxTokenBytes {
		return "", ErrInvalid
	}

	// Enforce the public token limit after Base64url expansion, without adding padding or authentication.
	token := base64.RawURLEncoding.EncodeToString(data)
	if len(token) > maxTokenBytes {
		return "", ErrInvalid
	}
	return token, nil
}

// Decode validates a cursor and binds it to effective request parameters.
func (c *Codec) Decode(token string, expected Payload) (Payload, error) {
	// Validate the token envelope and effective request bindings before processing untrusted encoded state.
	if c == nil || token == "" || len(token) > maxTokenBytes || !validExpected(expected) {
		return Payload{}, ErrInvalid
	}

	// Decode unpadded Base64url and reject empty or oversized JSON documents.
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(data) == 0 || len(data) > maxTokenBytes {
		return Payload{}, ErrInvalid
	}

	// Require the complete typed payload and supported version before checking its canonical JSON representation.
	value, err := parsePayload(data)
	if err != nil || value.Version != cursorVersion {
		return Payload{}, ErrInvalid
	}

	canonical, err := json.Marshal(value)
	// One canonical spelling excludes alternate JSON encodings of the same cursor state.
	if err != nil || !bytes.Equal(data, canonical) {
		return Payload{}, ErrInvalid
	}

	// Bind continuation to the effective resource, page size, ordering, and filters, not expected continuation coordinates.
	if value.Resource != expected.Resource || value.Limit != expected.Limit || value.Sort != expected.Sort || !sameFilters(value.Filters, expected.Filters) {
		return Payload{}, ErrInvalid
	}

	// Return independent filter state; the calling service still validates snapshot visibility before using the continuation.
	value.Filters = cloneFilters(value.Filters)
	return value, nil
}

// validPayloadInput requires request bindings and nonempty continuation coordinates.
func validPayloadInput(value Payload) bool {
	// Encoding and parsed payloads require both request bindings and explicit keyset and snapshot coordinates.
	return validExpected(value) && value.Last != "" && value.Snapshot != ""
}

// validExpected checks request bindings that do not depend on a continuation position.
func validExpected(value Payload) bool {
	// Validate only request-level requirements; expected state need not specify a version, keyset position, or snapshot.
	return value.Resource != "" && value.Limit >= 1 && value.Limit <= 1000 && value.Sort != ""
}

// parsePayload accepts only the complete cursor field set with exact JSON value types.
func parsePayload(data []byte) (Payload, error) {
	// Reject invalid objects and require all seven allowed fields before interpreting their individual values.
	object, err := strictObject(data)
	if err != nil || len(object) != 7 {
		return Payload{}, ErrInvalid
	}

	// Require integer literals for the format version and page size instead of accepting numeric coercion.
	version, ok := integer(object["v"])
	if !ok {
		return Payload{}, ErrInvalid
	}
	limit, ok := integer(object["l"])
	if !ok {
		return Payload{}, ErrInvalid
	}

	// Require nonempty resource and ordering bindings before extracting continuation coordinates.
	resource, ok := object["r"].(string)
	if !ok || resource == "" {
		return Payload{}, ErrInvalid
	}
	sort, ok := object["s"].(string)
	if !ok || sort == "" {
		return Payload{}, ErrInvalid
	}

	// Treat keyset and snapshot coordinates as nonempty strings;
	// their domain-specific meaning belongs to the calling service.
	last, ok := object["a"].(string)
	if !ok || last == "" {
		return Payload{}, ErrInvalid
	}
	snapshot, ok := object["n"].(string)
	if !ok || snapshot == "" {
		return Payload{}, ErrInvalid
	}

	// Accept only object-shaped filters containing string values, including an empty filter object.
	filters, ok := stringMap(object["f"])
	if !ok {
		return Payload{}, ErrInvalid
	}

	// Apply shared semantic requirements, including page-size bounds, after every field passes its shape check.
	value := Payload{
		Version:  version,
		Resource: resource,
		Filters:  filters,
		Limit:    limit,
		Sort:     sort,
		Last:     last,
		Snapshot: snapshot,
	}
	if !validPayloadInput(value) {
		return Payload{}, ErrInvalid
	}
	return value, nil
}

// strictObject rejects duplicate keys, invalid JSON, and fields outside the cursor contract.
func strictObject(data []byte) (map[string]any, error) {
	// Delegate strict JSON parsing and field allowlisting, then expose a single cursor error classification.
	object, err := strictjson.Object(data)
	if err != nil || strictjson.RejectUnknownFields(object, "v", "r", "f", "l", "s", "a", "n") != nil {
		return nil, ErrInvalid
	}
	return object, nil
}

// integer accepts a JSON number only when its literal fits a native integer without coercion.
func integer(value any) (int, bool) {
	// Preserve the distinction between JSON numbers and strings or other decoded value types.
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}

	// Reject fractional, exponent, or overflowing literals rather than rounding or truncating them.
	parsed, err := strconv.Atoi(number.String())
	return parsed, err == nil
}

// stringMap accepts an object whose filter values are all strings, including an empty object.
func stringMap(value any) (map[string]string, bool) {
	// Reject null, arrays, and scalar values before allocating the typed filter map.
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}

	// Copy each string value into independent storage; any nonstring entry invalidates the entire filter object.
	filters := make(map[string]string, len(object))
	for key, entry := range object {
		text, ok := entry.(string)
		if !ok {
			return nil, false
		}
		filters[key] = text
	}
	return filters, true
}

// cloneFilters returns an independent, nonnil map so empty filters encode as an object rather than null.
func cloneFilters(filters map[string]string) map[string]string {
	// Allocate even for nil input so canonical serialization emits an empty object, never null.
	clone := make(map[string]string, len(filters))
	maps.Copy(clone, filters)
	return clone
}

// sameFilters compares filter counts and values using the cursor's effective request-binding rules.
func sameFilters(first, second map[string]string) bool {
	// Reject different filter counts before comparing values; nil and empty maps both represent zero filters.
	if len(first) != len(second) {
		return false
	}

	// Compare through ordinary map lookup; a missing key yields the empty string under these binding rules.
	for key, value := range first {
		if second[key] != value {
			return false
		}
	}
	return true
}
