package pointer

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mustParse parses text and fails the test when the target is rejected.
func mustParse(t *testing.T, text string) *Target {
	t.Helper()
	target, err := Parse(text)
	require.NoError(t, err, "target %q must be accepted", text)
	return target
}

// names returns the decoded token names of a target in order, so tests compare tokens in one assertion.
func names(target *Target) []string {
	result := make([]string, len(target.tokens))
	for i, tok := range target.tokens {
		result[i] = tok.name
	}
	return result
}

// requireAssignError asserts that err is an *AssignError at the given token position whose message contains reason.
// The engine reports every *AssignError with diagnostic category target, so this type is the category contract of the
// package.
func requireAssignError(t *testing.T, err error, token int, reason string) {
	t.Helper()
	var assignErr *AssignError
	require.True(t, errors.As(err, &assignErr), "error %v must be an *AssignError", err)
	assert.Equal(t, token, assignErr.Token)
	assert.Contains(t, assignErr.Message, reason)
	assert.Contains(t, err.Error(), fmt.Sprintf("at token %d", token))
}

// TestParseAcceptsTargets verifies that valid target pointers parse into their decoded reference tokens. Targets are
// RFC 6901 JSON Pointers, so "~1" decodes to "/" and "~0" to "~", and the token "-" is an ordinary token.
func TestParseAcceptsTargets(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		tokens []string
	}{
		{name: "single token", text: "/name", tokens: []string{"name"}},
		{name: "nested tokens", text: "/identifiers/0/value", tokens: []string{"identifiers", "0", "value"}},
		{name: "escaped slash and tilde", text: "/a~1b/~0key", tokens: []string{"a/b", "~key"}},
		{name: "escape order", text: "/~01", tokens: []string{"~1"}},
		{name: "dash token", text: "/-", tokens: []string{"-"}},
		{name: "space in token", text: "/a b", tokens: []string{"a b"}},
		{name: "non-ASCII token", text: "/größe/😀", tokens: []string{"größe", "😀"}},
		{name: "replacement character", text: "/\ufffd", tokens: []string{"\ufffd"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse the text and compare the decoded tokens and the preserved original text.
			target := mustParse(t, tt.text)
			assert.Equal(t, tt.tokens, names(target))
			assert.Equal(t, tt.text, target.String())
		})
	}
}

// TestParseRejectsInvalidTargets verifies that compilation input outside the target rules fails with a *ParseError.
// The language forbids the empty pointer and empty tokens, and RFC 6901 forbids a "~" not followed by "0" or "1".
func TestParseRejectsInvalidTargets(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		token  int
		reason string
	}{
		{name: "empty pointer", text: "", token: -1, reason: "empty pointer"},
		{name: "root token only", text: "/", token: 0, reason: "empty reference token"},
		{name: "trailing slash", text: "/a/", token: 1, reason: "empty reference token"},
		{name: "leading empty token", text: "//a", token: 0, reason: "empty reference token"},
		{name: "inner empty token", text: "/a//b", token: 1, reason: "empty reference token"},
		{name: "invalid escape digit", text: "/a~2", token: -1, reason: "~ that is not followed"},
		{name: "invalid escape letter", text: "/~a", token: -1, reason: "~ that is not followed"},
		{name: "tilde at end", text: "/a~", token: -1, reason: "~ that is not followed"},
		{name: "invalid escape in later token", text: "/a/b~", token: -1, reason: "~ that is not followed"},
		{name: "missing leading slash", text: "a", token: -1, reason: "start with /"},
		{name: "leading space", text: " /a", token: -1, reason: "start with /"},
		{name: "invalid UTF-8", text: "/a\xff", token: -1, reason: "UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse the text and assert a typed error that names the problem and, when it applies, the token.
			target, err := Parse(tt.text)
			require.Error(t, err)
			assert.Nil(t, target)
			var parseErr *ParseError
			require.True(t, errors.As(err, &parseErr))
			assert.Equal(t, tt.token, parseErr.Token)
			assert.Contains(t, parseErr.Message, tt.reason)
			if tt.token >= 0 {
				assert.Contains(t, err.Error(), fmt.Sprintf("at token %d", tt.token))
			} else {
				assert.Equal(t, parseErr.Message, err.Error())
			}
		})
	}
}

// TestCanonicalIndex verifies the canonical array index rule of the language: "0" or ASCII digits without a leading
// zero and without a sign. Indexes beyond int saturate to math.MaxInt, so they exceed every array length.
func TestCanonicalIndex(t *testing.T) {
	tests := []struct {
		name      string
		token     string
		index     int
		canonical bool
	}{
		{name: "zero", token: "0", index: 0, canonical: true},
		{name: "single digit", token: "7", index: 7, canonical: true},
		{name: "multi digit", token: "80", index: 80, canonical: true},
		{name: "largest int", token: "9223372036854775807", index: math.MaxInt, canonical: true},
		{name: "overflow", token: "99999999999999999999", index: math.MaxInt, canonical: true},
		{name: "leading zero", token: "01", canonical: false},
		{name: "double zero", token: "00", canonical: false},
		{name: "negative", token: "-1", canonical: false},
		{name: "plus sign", token: "+1", canonical: false},
		{name: "dash", token: "-", canonical: false},
		{name: "fraction", token: "1.0", canonical: false},
		{name: "exponent", token: "1e2", canonical: false},
		{name: "trailing letter", token: "1a", canonical: false},
		{name: "space", token: " 1", canonical: false},
		{name: "non-ASCII digit", token: "١", canonical: false},
		{name: "empty", token: "", canonical: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Classify the token and compare both results.
			index, canonical := canonicalIndex(tt.token)
			assert.Equal(t, tt.canonical, canonical)
			if tt.canonical {
				assert.Equal(t, tt.index, index)
			}
		})
	}
}

// TestAssignConstructionTable verifies the construction table of the language specification. Each row applies to the
// record that the previous rows built, so the test runs the rows in order against one record.
func TestAssignConstructionTable(t *testing.T) {
	// Start with the empty canonical record, as every evaluation does.
	record := map[string]any{}
	rows := []struct {
		target string
		value  any
		want   map[string]any
	}{
		{
			target: "/identifiers",
			value:  []any{map[string]any{"type": "serial-number"}},
			want:   map[string]any{"identifiers": []any{map[string]any{"type": "serial-number"}}},
		},
		{
			target: "/identifiers/0/value",
			value:  "SN-42",
			want: map[string]any{
				"identifiers": []any{map[string]any{"type": "serial-number", "value": "SN-42"}},
			},
		},
		{
			target: "/tags/0",
			value:  "prod",
			want: map[string]any{
				"identifiers": []any{map[string]any{"type": "serial-number", "value": "SN-42"}},
				"tags":        []any{"prod"},
			},
		},
		{
			target: "/a~1b/~0key",
			value:  1,
			want: map[string]any{
				"identifiers": []any{map[string]any{"type": "serial-number", "value": "SN-42"}},
				"tags":        []any{"prod"},
				"a/b":         map[string]any{"~key": 1},
			},
		},
	}
	for _, row := range rows {
		// Assign the row and compare the whole record after it.
		require.NoError(t, mustParse(t, row.target).Assign(record, row.value), "target %q", row.target)
		assert.Equal(t, row.want, record, "record after target %q", row.target)
	}
}

// TestAssignConstruction verifies the individual construction rules of the language specification: container
// creation by the next token, appending at the array length, replacement at the last token, descent into earlier
// values, and "-" as a plain member name in objects.
func TestAssignConstruction(t *testing.T) {
	// assignment is one rule of a scenario: a target and the value that it assigns.
	type assignment struct {
		target string
		value  any
	}
	tests := []struct {
		name  string
		rules []assignment
		want  map[string]any
	}{
		{
			name:  "single token",
			rules: []assignment{{"/name", "db-01"}},
			want:  map[string]any{"name": "db-01"},
		},
		{
			name:  "null value",
			rules: []assignment{{"/name", nil}},
			want:  map[string]any{"name": nil},
		},
		{
			name:  "creates objects for names",
			rules: []assignment{{"/a/b/c", true}},
			want:  map[string]any{"a": map[string]any{"b": map[string]any{"c": true}}},
		},
		{
			name:  "creates arrays for canonical indexes",
			rules: []assignment{{"/a/0/0", "x"}},
			want:  map[string]any{"a": []any{[]any{"x"}}},
		},
		{
			name:  "creates object for non-canonical index",
			rules: []assignment{{"/a/01", "x"}},
			want:  map[string]any{"a": map[string]any{"01": "x"}},
		},
		{
			name:  "creates object for dash",
			rules: []assignment{{"/a/-", "x"}},
			want:  map[string]any{"a": map[string]any{"-": "x"}},
		},
		{
			name:  "root member that looks like an index",
			rules: []assignment{{"/0", "x"}},
			want:  map[string]any{"0": "x"},
		},
		{
			name:  "appends at the array length",
			rules: []assignment{{"/tags/0", "a"}, {"/tags/1", "b"}, {"/tags/2", "c"}},
			want:  map[string]any{"tags": []any{"a", "b", "c"}},
		},
		{
			name:  "replaces an array element",
			rules: []assignment{{"/tags", []any{"a", "b"}}, {"/tags/0", "z"}},
			want:  map[string]any{"tags": []any{"z", "b"}},
		},
		{
			name:  "descends into an array element",
			rules: []assignment{{"/list", []any{map[string]any{}}}, {"/list/0/x", 1}},
			want:  map[string]any{"list": []any{map[string]any{"x": 1}}},
		},
		{
			name:  "appends a created container",
			rules: []assignment{{"/list", []any{"a"}}, {"/list/1/x", 1}},
			want:  map[string]any{"list": []any{"a", map[string]any{"x": 1}}},
		},
		{
			name:  "replaces a value at the last token",
			rules: []assignment{{"/name", "db-01"}, {"/name", map[string]any{"first": "db"}}},
			want:  map[string]any{"name": map[string]any{"first": "db"}},
		},
		{
			name:  "replaces a container with a scalar",
			rules: []assignment{{"/a/b", 1}, {"/a", "flat"}},
			want:  map[string]any{"a": "flat"},
		},
		{
			name:  "assigns beneath an earlier object",
			rules: []assignment{{"/a", map[string]any{"x": 1}}, {"/a/y", 2}},
			want:  map[string]any{"a": map[string]any{"x": 1, "y": 2}},
		},
		{
			name:  "empty object allows index-like names",
			rules: []assignment{{"/ports", map[string]any{}}, {"/ports/80", "http"}},
			want:  map[string]any{"ports": map[string]any{"80": "http"}},
		},
		{
			name:  "escaped tokens",
			rules: []assignment{{"/a~1b/~0key", 1}},
			want:  map[string]any{"a/b": map[string]any{"~key": 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Apply the rules in order to an empty record and compare the final record.
			record := map[string]any{}
			for _, rule := range tt.rules {
				require.NoError(t, mustParse(t, rule.target).Assign(record, rule.value), "target %q", rule.target)
			}
			assert.Equal(t, tt.want, record)
		})
	}
}

// TestAssignFailures verifies the construction failures and boundaries of the language specification. Each failure is
// an *AssignError, which the engine reports with category target, and leaves the record unchanged, because evaluation
// is all-or-nothing and a failed assignment must not leave partial containers behind.
func TestAssignFailures(t *testing.T) {
	tests := []struct {
		name   string
		record func() map[string]any
		target string
		token  int
		reason string
	}{
		{
			name:   "below a string",
			record: func() map[string]any { return map[string]any{"name": "db-01"} },
			target: "/name/first", token: 1, reason: "not an object or an array",
		},
		{
			name:   "below a number",
			record: func() map[string]any { return map[string]any{"n": 1} },
			target: "/n/x", token: 1, reason: "not an object or an array",
		},
		{
			name:   "below a boolean",
			record: func() map[string]any { return map[string]any{"b": true} },
			target: "/b/0", token: 1, reason: "not an object or an array",
		},
		{
			name:   "below null",
			record: func() map[string]any { return map[string]any{"z": nil} },
			target: "/z/x", token: 1, reason: "not an object or an array",
		},
		{
			name:   "below a scalar array element",
			record: func() map[string]any { return map[string]any{"a": []any{"s"}} },
			target: "/a/0/x", token: 2, reason: "not an object or an array",
		},
		{
			name:   "deep below a scalar",
			record: func() map[string]any { return map[string]any{"a": map[string]any{"b": 1}} },
			target: "/a/b/c/d", token: 2, reason: "not an object or an array",
		},
		{
			name:   "leading zero index",
			record: func() map[string]any { return map[string]any{"a": []any{"x", "y"}} },
			target: "/a/01", token: 1, reason: "canonical",
		},
		{
			name:   "dash in an array",
			record: func() map[string]any { return map[string]any{"a": []any{"x"}} },
			target: "/a/-", token: 1, reason: "canonical",
		},
		{
			name:   "member name in an array",
			record: func() map[string]any { return map[string]any{"a": []any{}} },
			target: "/a/name", token: 1, reason: "canonical",
		},
		{
			name:   "index one above the length",
			record: func() map[string]any { return map[string]any{"a": []any{"x"}} },
			target: "/a/2", token: 1, reason: "larger than the array length",
		},
		{
			name:   "index one above an empty array",
			record: func() map[string]any { return map[string]any{"a": []any{}} },
			target: "/a/1", token: 1, reason: "larger than the array length",
		},
		{
			name:   "index above a created array",
			record: func() map[string]any { return map[string]any{} },
			target: "/ports/80", token: 1, reason: "larger than the array length",
		},
		{
			name:   "index that overflows int",
			record: func() map[string]any { return map[string]any{"a": []any{}} },
			target: "/a/99999999999999999999", token: 1, reason: "larger than the array length",
		},
		{
			name:   "failure below created containers",
			record: func() map[string]any { return map[string]any{} },
			target: "/x/y/0/5", token: 3, reason: "larger than the array length",
		},
		{
			name:   "failure after existing array append point",
			record: func() map[string]any { return map[string]any{"a": []any{"x"}} },
			target: "/a/1/3", token: 2, reason: "larger than the array length",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Build the record twice, so one copy stays the untouched reference.
			record, want := tt.record(), tt.record()

			// Assign and assert the typed failure at the expected token.
			err := mustParse(t, tt.target).Assign(record, "secret-marker")
			require.Error(t, err)
			requireAssignError(t, err, tt.token, tt.reason)

			// The message is engine-authored and never contains the assigned or existing values.
			assert.NotContains(t, err.Error(), "secret-marker")
			assert.NotContains(t, err.Error(), "db-01")

			// A failed assignment leaves the record unchanged.
			assert.Equal(t, want, record)
		})
	}
}

// TestAssignArrayBoundaries verifies the array index boundaries: an index equal to the length appends, a smaller index
// replaces, and an index one above the length fails. The boundary rule prevents gaps in arrays.
func TestAssignArrayBoundaries(t *testing.T) {
	tests := []struct {
		name  string
		array []any
		index string
		want  []any
		fails bool
	}{
		{name: "empty array index zero appends", array: []any{}, index: "0", want: []any{"v"}},
		{name: "empty array index one fails", array: []any{}, index: "1", fails: true},
		{name: "single element index zero replaces", array: []any{"a"}, index: "0", want: []any{"v"}},
		{name: "single element index one appends", array: []any{"a"}, index: "1", want: []any{"a", "v"}},
		{name: "single element index two fails", array: []any{"a"}, index: "2", fails: true},
		{name: "last index replaces", array: []any{"a", "b"}, index: "1", want: []any{"a", "v"}},
		{name: "length appends", array: []any{"a", "b"}, index: "2", want: []any{"a", "b", "v"}},
		{name: "length plus one fails", array: []any{"a", "b"}, index: "3", fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Assign at the index inside an array member of the root object.
			record := map[string]any{"a": tt.array}
			err := mustParse(t, "/a/"+tt.index).Assign(record, "v")

			// Assert either the failure at the index token or the resulting array.
			if tt.fails {
				requireAssignError(t, err, 1, "larger than the array length")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, record["a"])
		})
	}
}

// TestAssignNilRecord verifies that a nil record fails with an *AssignError instead of a panic. The engine always
// passes a new empty object, so this guards against a programming error only.
func TestAssignNilRecord(t *testing.T) {
	// Assign into a nil map and assert the typed failure at the first token.
	err := mustParse(t, "/a").Assign(nil, 1)
	requireAssignError(t, err, 0, "must not be nil")
}

// TestAssignNilNestedObject verifies that a nil map below the root fails with an *AssignError instead of a panic, both
// when the target descends through it and when the last token would set a member in it. Decoded and created records
// never contain a nil map, so this guards against a programming error in a caller, such as result conversion.
func TestAssignNilNestedObject(t *testing.T) {
	tests := []struct {
		name   string
		record func() map[string]any
		target string
		token  int
	}{
		{
			name:   "last token in nil object",
			record: func() map[string]any { return map[string]any{"a": map[string]any(nil)} },
			target: "/a/b", token: 1,
		},
		{
			name:   "descend through nil object",
			record: func() map[string]any { return map[string]any{"a": map[string]any(nil)} },
			target: "/a/b/c", token: 1,
		},
		{
			name:   "nil object in array",
			record: func() map[string]any { return map[string]any{"a": []any{map[string]any(nil)}} },
			target: "/a/0/b", token: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Build the record twice, so one copy stays the untouched reference.
			record, want := tt.record(), tt.record()

			// Assign without a panic and assert the typed failure at the token that names the nil object's member.
			var err error
			require.NotPanics(t, func() { err = mustParse(t, tt.target).Assign(record, 1) })
			requireAssignError(t, err, tt.token, "object that is nil")

			// A failed assignment leaves the record unchanged.
			assert.Equal(t, want, record)
		})
	}
}

// TestAssignStoresValueWithoutCopy verifies that Assign stores the given value itself. The engine copies values before
// assignment, so Assign must not copy again, and later rules can assign beneath the stored container.
func TestAssignStoresValueWithoutCopy(t *testing.T) {
	// Assign a container and change it through the record.
	value := map[string]any{}
	record := map[string]any{}
	require.NoError(t, mustParse(t, "/a").Assign(record, value))
	require.NoError(t, mustParse(t, "/a/b").Assign(record, 1))

	// The caller's container received the member, so the record holds the value itself.
	assert.Equal(t, map[string]any{"b": 1}, value)
}

// TestTargetConcurrentAssign verifies that one parsed Target is safe for concurrent use. 64 goroutines assign with one
// shared Target into their own records, as concurrent evaluation calls do, and each outcome must equal the sequential
// outcome. Run with -race to detect writes to the shared Target.
func TestTargetConcurrentAssign(t *testing.T) {
	// Parse one shared target and define the records: even workers succeed, odd workers fail below a scalar.
	target := mustParse(t, "/items/0/name")
	newRecord := func(worker int) map[string]any {
		if worker%2 == 0 {
			return map[string]any{}
		}
		return map[string]any{"items": "scalar"}
	}

	// Compute each outcome sequentially as the reference.
	const workers = 64
	wantRecords := make([]map[string]any, workers)
	wantErrs := make([]error, workers)
	for i := range workers {
		wantRecords[i] = newRecord(i)
		wantErrs[i] = target.Assign(wantRecords[i], fmt.Sprintf("w%d", i))
	}

	// Run all workers concurrently against the shared target.
	gotRecords := make([]map[string]any, workers)
	gotErrs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			gotRecords[i] = newRecord(i)
			gotErrs[i] = target.Assign(gotRecords[i], fmt.Sprintf("w%d", i))
		})
	}
	wg.Wait()

	// Each concurrent outcome equals its sequential outcome, and the target is unchanged.
	for i := range workers {
		assert.Equal(t, wantRecords[i], gotRecords[i], "worker %d record", i)
		assert.Equal(t, wantErrs[i], gotErrs[i], "worker %d error", i)
	}
	assert.Equal(t, []string{"items", "0", "name"}, names(target))
}

// TestAppendToken verifies the shared pointer building rule of the engine: a member name or index becomes exactly one
// reference token, "~" and "/" are escaped as RFC 6901 defines, and the escaped pointer decodes back to the same
// tokens. Program locations, source locations, and lineage all rely on this rule.
func TestAppendToken(t *testing.T) {
	cases := []struct {
		base, token, want string
	}{
		{"", "a", "/a"},
		{"", "", "/"},
		{"/rules", "0", "/rules/0"},
		{"/a", "b/c", "/a/b~1c"},
		{"/a", "~key", "/a/~0key"},
		{"", "~1", "/~01"},
		{"", "/~", "/~1~0"},
		{"/x", "\u00e4 \U0001F600", "/x/\u00e4 \U0001F600"},
	}
	for _, tc := range cases {
		// Append the token and compare the text.
		got := AppendToken(tc.base, tc.token)
		assert.Equal(t, tc.want, got, "base %q token %q", tc.base, tc.token)

		// Decode the result and check that the last token is the original token. Targets reject empty tokens, so the
		// round trip applies to the other cases only.
		target, err := Parse(got)
		if tc.token != "" {
			require.NoError(t, err)
			assert.Equal(t, tc.token, target.tokens[len(target.tokens)-1].name)
		}
	}
}
