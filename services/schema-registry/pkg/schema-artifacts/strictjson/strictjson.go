package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"unicode/utf8"

	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
)

// maxSafeInteger bounds the contiguous interoperable integer range of IEEE 754 binary64.
const maxSafeInteger = 9007199254740991

var (
	// ErrTooLarge identifies a document that exceeds [Options].MaxBytes.
	ErrTooLarge = errors.New("JSON input exceeds the byte limit")
	// ErrMalformed identifies invalid syntax, encoding, or an unexpected JSON value shape.
	ErrMalformed = errors.New("malformed JSON")
	// ErrUnicode identifies invalid I-JSON Unicode and also matches ErrMalformed.
	ErrUnicode = fmt.Errorf("%w: invalid I-JSON Unicode", ErrMalformed)
	// ErrDuplicate identifies repeated member names within one JSON object.
	ErrDuplicate = errors.New("duplicate JSON object member")
	// ErrDepth identifies a value traversal that exceeds [Options].MaxDepth.
	ErrDepth = errors.New("JSON nesting exceeds the limit")
	// ErrObjectMembers identifies an object that exceeds [Options].MaxObjectMembers.
	ErrObjectMembers = errors.New("JSON object has too many members")
	// ErrArrayEntries identifies an array that exceeds [Options].MaxArrayEntries.
	ErrArrayEntries = errors.New("JSON array has too many entries")
	// ErrStringTooLarge identifies a string or member name that exceeds [Options].MaxStringBytes.
	ErrStringTooLarge = errors.New("JSON string exceeds the byte limit")
	// ErrNumber identifies a number outside the supported finite, interoperable numeric range.
	ErrNumber = errors.New("value is not an I-JSON number")
	// ErrInvalidOptions identifies an [Options] value that [ParseWithOptions] cannot apply.
	ErrInvalidOptions = errors.New("invalid JSON parse options")
)

// NoLimit disables one numeric limit of [Options].
const NoLimit = -1

// Options configures [ParseWithOptions] and [ObjectWithOptions].
//
// Start from [DefaultOptions] and relax single fields. The zero value is invalid, so an unset field never turns
// into an unlimited parse. Options are passed by value and never stored, so concurrent calls share no state.
//
// Relaxed options are not I-JSON (RFC 7493) and MUST NOT be used for Schema Registry artifacts. The options never relax
// these checks: empty input, byte order mark, invalid UTF-8, lone surrogate escapes, duplicate member names, syntax
// errors, and trailing data.
type Options struct {
	// MaxBytes bounds the input size in bytes. It takes a positive value or [NoLimit].
	MaxBytes int
	// MaxDepth bounds value nesting, counted from 0 at the root. It takes 0 or more, or [NoLimit].
	// With [NoLimit], the nesting limit of encoding/json of 10,000 levels still applies and fails with [ErrMalformed].
	MaxDepth int
	// MaxObjectMembers bounds the members of each object. It takes a positive value or [NoLimit].
	MaxObjectMembers int
	// MaxArrayEntries bounds the entries of each array. It takes a positive value or [NoLimit].
	MaxArrayEntries int
	// MaxStringBytes bounds each decoded string or member name in bytes. It takes a positive value or [NoLimit].
	MaxStringBytes int
	// AllowNoncharacters accepts Unicode noncharacters. Lone surrogate escapes and invalid UTF-8 stay rejected.
	AllowNoncharacters bool
	// AllowUnboundedNumbers skips the I-JSON numeric range checks only. Numbers keep their original token.
	AllowUnboundedNumbers bool
}

// DefaultOptions returns the Schema Registry artifact profile that [Parse] and [Object] apply.
// It uses the limits of the parent [schemaartifacts] package and keeps every I-JSON check.
func DefaultOptions() Options {
	// Mirror the shared Schema Registry artifact limits, and leave both relaxing switches off.
	return Options{
		MaxBytes:         schemaartifacts.MaxArtifactBytes,
		MaxDepth:         schemaartifacts.MaxJSONDepth,
		MaxObjectMembers: schemaartifacts.MaxObjectMembers,
		MaxArrayEntries:  schemaartifacts.MaxArrayEntries,
		MaxStringBytes:   schemaartifacts.MaxJSONStringBytes,
	}
}

// validate reports an [ErrInvalidOptions] error that names the first field holding an unusable value.
// It returns nil when every limit is valid, so the zero [Options] value fails.
func (o Options) validate() error {
	// Depth counts from 0, so 0 is valid and only negative values other than NoLimit are not.
	if o.MaxDepth < 0 && o.MaxDepth != NoLimit {
		return fmt.Errorf("%w: MaxDepth", ErrInvalidOptions)
	}
	// Every other limit needs a positive size, so zero and negative values other than NoLimit fail.
	for _, limit := range []struct {
		name  string
		value int
	}{
		{"MaxBytes", o.MaxBytes},
		{"MaxObjectMembers", o.MaxObjectMembers},
		{"MaxArrayEntries", o.MaxArrayEntries},
		{"MaxStringBytes", o.MaxStringBytes},
	} {
		if limit.value == 0 || limit.value < NoLimit {
			return fmt.Errorf("%w: %s", ErrInvalidOptions, limit.name)
		}
	}
	return nil
}

// exceeds reports whether size lies above a limit that is not [NoLimit].
func exceeds(size, limit int) bool {
	return limit != NoLimit && size > limit
}

// reached reports whether count has used up a limit that is not [NoLimit].
// Parsers call it before they add one more member or entry, so a collection at its limit still closes.
func reached(count, limit int) bool {
	return limit != NoLimit && count >= limit
}

// Parse decodes one complete bounded I-JSON document.
//
// Objects use map values, arrays use []any, and numbers retain [json.Number] for exact interpretation.
// Strings, booleans, and null become string, bool, and nil values.
//
// It accepts surrounding JSON whitespace but rejects a byte order mark and additional top-level values.
// Integral numbers MUST lie within the contiguous binary64 safe integer range, even when written with exponents.
//
// Errors match the applicable package sentinel with [errors.Is].
func Parse(input []byte) (any, error) {
	// Apply the Schema Registry artifact profile, so the behavior stays identical to the options-based entry point.
	return ParseWithOptions(input, DefaultOptions())
}

// ParseWithOptions decodes one complete JSON document under the supplied options.
//
// With [DefaultOptions] it equals [Parse]. Relaxed options are not I-JSON and MUST NOT be used for Schema Registry
// artifacts. Numbers retain [json.Number] with their original token, also when AllowUnboundedNumbers is set.
//
// It fails with [ErrInvalidOptions] before reading the input when options holds an unusable value.
// Other errors match the applicable package sentinel with [errors.Is].
func ParseWithOptions(input []byte, options Options) (any, error) {
	// Reject unusable options before looking at the input.
	if err := options.validate(); err != nil {
		return nil, err
	}

	// Check the text rules that no option relaxes, then the configured byte limit.
	if len(input) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrMalformed)
	}
	if exceeds(len(input), options.MaxBytes) {
		return nil, ErrTooLarge
	}
	if !utf8.Valid(input) || bytes.HasPrefix(input, []byte{0xef, 0xbb, 0xbf}) {
		return nil, fmt.Errorf("%w: invalid UTF-8 encoding", ErrMalformed)
	}

	// Check Unicode escapes before decoding replaces invalid ones. Only noncharacters are optional.
	if !validUnicode(input, options.AllowNoncharacters) {
		return nil, ErrUnicode
	}

	// Decode exactly one value and enforce the structural, string, and number limits.
	decoder := json.NewDecoder(bytes.NewReader(input))
	// Preserve numeric spelling so range checks run before any rounding to binary64 can hide an unsafe integer.
	decoder.UseNumber()
	value, err := parseValue(decoder, 0, options)
	if err != nil {
		return nil, err
	}

	// Require the end of the input, so trailing values and trailing syntax errors fail.
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("%w: trailing value", ErrMalformed)
		}
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return value, nil
}

// Object parses a document that must contain a JSON object.
// It applies [Parse]'s limits and returns an error wrapping [ErrMalformed] for any other top-level value.
func Object(input []byte) (map[string]any, error) {
	// Apply the Schema Registry artifact profile, so the behavior stays identical to the options-based entry point.
	return ObjectWithOptions(input, DefaultOptions())
}

// ObjectWithOptions parses a document that must contain a JSON object under the supplied options.
// It applies [ParseWithOptions] and returns an error wrapping [ErrMalformed] for any other top-level value.
func ObjectWithOptions(input []byte, options Options) (map[string]any, error) {
	// Parse the document under the supplied options.
	value, err := ParseWithOptions(input, options)
	if err != nil {
		return nil, err
	}
	// Require an object at the root.
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: expected object", ErrMalformed)
	}
	return object, nil
}

// RejectUnknownFields rejects object members whose names do not appear in allowed.
//
// It returns an error wrapping [ErrMalformed] for an unknown member.
// It does not require allowed members to exist or check their values; a nil object is accepted.
func RejectUnknownFields(object map[string]any, allowed ...string) error {
	permitted := make(map[string]struct{}, len(allowed))
	for _, field := range allowed {
		permitted[field] = struct{}{}
	}
	for field := range object {
		if _, ok := permitted[field]; !ok {
			return fmt.Errorf("%w: %q", ErrMalformed, field)
		}
	}
	return nil
}

// parseValue reads one JSON value and enforces depth, string, and numeric limits.
func parseValue(decoder *json.Decoder, depth int, options Options) (any, error) {
	// Fail before reading the value when it lies deeper than the configured depth. NoLimit skips this check.
	if exceeds(depth, options.MaxDepth) {
		return nil, ErrDepth
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	switch value := token.(type) {
	case json.Delim:
		switch value {
		case '{':
			return parseObject(decoder, depth+1, options)
		case '[':
			return parseArray(decoder, depth+1, options)
		default:
			return nil, fmt.Errorf("%w: unexpected delimiter", ErrMalformed)
		}
	case string:
		if exceeds(len(value), options.MaxStringBytes) {
			return nil, ErrStringTooLarge
		}
		return value, nil
	case json.Number:
		// The decoder already checked the syntax. The range checks are the only part that the option skips.
		if !options.AllowUnboundedNumbers {
			if err := validateNumber(value); err != nil {
				return nil, err
			}
		}
		return value, nil
	case bool, nil:
		return value, nil
	default:
		return nil, fmt.Errorf("%w: unsupported token", ErrMalformed)
	}
}

// parseObject reads members after an opening brace, rejecting duplicates and oversized names or objects.
func parseObject(decoder *json.Decoder, depth int, options Options) (map[string]any, error) {
	object := make(map[string]any)
	for decoder.More() {
		// Count members before reading the next one, so an object at its limit still closes.
		if reached(len(object), options.MaxObjectMembers) {
			return nil, ErrObjectMembers
		}
		key, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
		}
		name, ok := key.(string)
		if !ok {
			return nil, fmt.Errorf("%w: object member name", ErrMalformed)
		}
		if exceeds(len(name), options.MaxStringBytes) {
			return nil, ErrStringTooLarge
		}
		// Check decoded names, so escaped and literal spellings of the same member cannot bypass duplicate detection.
		if _, exists := object[name]; exists {
			return nil, fmt.Errorf("%w: %q", ErrDuplicate, name)
		}
		value, err := parseValue(decoder, depth, options)
		if err != nil {
			return nil, err
		}
		object[name] = value
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, fmt.Errorf("%w: object closing delimiter", ErrMalformed)
	}
	return object, nil
}

// parseArray reads elements after an opening bracket and enforces the array entry limit.
func parseArray(decoder *json.Decoder, depth int, options Options) ([]any, error) {
	array := make([]any, 0)
	for decoder.More() {
		// Count entries before reading the next one, so an array at its limit still closes.
		if reached(len(array), options.MaxArrayEntries) {
			return nil, ErrArrayEntries
		}
		value, err := parseValue(decoder, depth, options)
		if err != nil {
			return nil, err
		}
		array = append(array, value)
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		return nil, fmt.Errorf("%w: array closing delimiter", ErrMalformed)
	}
	return array, nil
}

// validateNumber requires finite binary64 conversion and restricts integral values to the exactly representable range.
func validateNumber(number json.Number) error {
	// Rational parsing detects integral exponent and decimal spellings without losing precision through float conversion.
	rational, ok := new(big.Rat).SetString(number.String())
	if !ok {
		return fmt.Errorf("%w: %q", ErrNumber, number)
	}
	if _, err := strconv.ParseFloat(number.String(), 64); err != nil {
		return fmt.Errorf("%w: %q", ErrNumber, number)
	}
	if rational.IsInt() {
		integer := rational.Num()
		if integer.Cmp(big.NewInt(maxSafeInteger)) > 0 || integer.Cmp(big.NewInt(-maxSafeInteger)) < 0 {
			return fmt.Errorf("%w: integer %q exceeds exact range", ErrNumber, number)
		}
	}
	return nil
}
