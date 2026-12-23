package selector

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mustParse parses text and fails the test when the selector is rejected.
func mustParse(t *testing.T, text string) *Selector {
	t.Helper()
	s, err := Parse(text)
	require.NoError(t, err, "selector %q must be accepted", text)
	return s
}

// pointers returns the pointers of a selection in order, so tests compare locations in one assertion.
func pointers(selected []Selected) []string {
	result := make([]string, len(selected))
	for i, s := range selected {
		result[i] = s.Pointer
	}
	return result
}

// values returns the values of a selection in order, so tests compare values in one assertion.
func values(selected []Selected) []any {
	result := make([]any, len(selected))
	for i, s := range selected {
		result[i] = s.Value
	}
	return result
}

// TestParseAcceptsRestrictedForms verifies that every accepted form of the language specification parses and that
// the parsed selector reports whether it is singular. The restricted grammar is a compile-time contract of the language.
func TestParseAcceptsRestrictedForms(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		segments int
		singular bool
	}{
		{name: "root only", text: "$", segments: 0, singular: true},
		{name: "dot name", text: "$.serial_no", segments: 1, singular: true},
		{name: "dot name with digits", text: "$._a1.b2", segments: 2, singular: true},
		{name: "dot name non-ASCII", text: "$.größe.名前", segments: 2, singular: true},
		{name: "single quoted name", text: "$['device-type']", segments: 1, singular: true},
		{name: "double quoted name", text: `$["device-type"]`, segments: 1, singular: true},
		{name: "quoted name with space", text: "$['device type']", segments: 1, singular: true},
		{name: "empty quoted name", text: "$['']", segments: 1, singular: true},
		{name: "index zero", text: "$[0]", segments: 1, singular: true},
		{name: "index", text: "$[12]", segments: 1, singular: true},
		{name: "largest index", text: "$[9007199254740991]", segments: 1, singular: true},
		{name: "bracket wildcard", text: "$[*]", segments: 1, singular: false},
		{name: "dot wildcard", text: "$.*", segments: 1, singular: false},
		{name: "mixed segments", text: "$.a['b'][3].*.c", segments: 5, singular: false},
		{name: "unicode escape", text: `$['\u00e9']`, segments: 1, singular: true},
		{name: "upper case hex digits", text: `$['\u00E9']`, segments: 1, singular: true},
		{name: "surrogate pair", text: `$['\ud83d\ude00']`, segments: 1, singular: true},
		{name: "simple escapes", text: `$['\b\f\n\r\t\/\\']`, segments: 1, singular: true},
		{name: "escaped single quote", text: `$['it\'s']`, segments: 1, singular: true},
		{name: "escaped double quote", text: `$["say \"hi\""]`, segments: 1, singular: true},
		{name: "other quote unescaped", text: `$["it's"]`, segments: 1, singular: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse the text and assert that the selector is accepted with the expected shape.
			s := mustParse(t, tt.text)
			assert.Len(t, s.segments, tt.segments)
			assert.Equal(t, tt.singular, s.Singular())
		})
	}
}

// TestParseRejectsOutsideSubset verifies that each form outside the accepted subset fails with a *ParseError at the
// expected offset. The language requires compilation to fail for whitespace, descendants, slices, filters, negative
// indexes, selector lists, function extensions, and lone surrogate escapes.
func TestParseRejectsOutsideSubset(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		offset int
		reason string
	}{
		{name: "empty", text: "", offset: 0, reason: "start with $"},
		{name: "no root", text: ".a", offset: 0, reason: "start with $"},
		{name: "current node", text: "@.a", offset: 0, reason: "start with $"},
		{name: "leading space", text: " $.a", offset: 0, reason: "start with $"},
		{name: "trailing space", text: "$.a ", offset: 3, reason: "after a segment"},
		{name: "space before segment", text: "$ .a", offset: 1, reason: "after a segment"},
		{name: "space inside brackets", text: "$[ 0 ]", offset: 2, reason: "in brackets"},
		{name: "space before quoted name", text: "$[ 'a' ]", offset: 2, reason: "in brackets"},
		{name: "space after index", text: "$[0 ]", offset: 3, reason: "expected ]"},
		{name: "trailing newline", text: "$.a\n", offset: 3, reason: "after a segment"},
		{name: "descendant name", text: "$..a", offset: 2, reason: "descendant"},
		{name: "descendant wildcard", text: "$..*", offset: 2, reason: "descendant"},
		{name: "descendant bracket", text: "$..[0]", offset: 2, reason: "descendant"},
		{name: "slice", text: "$[1:3]", offset: 3, reason: "slices"},
		{name: "slice without start", text: "$[:3]", offset: 2, reason: "slices"},
		{name: "filter", text: "$[?@.a == 1]", offset: 2, reason: "filters"},
		{name: "negative index", text: "$[-1]", offset: 2, reason: "negative"},
		{name: "negative zero", text: "$[-0]", offset: 2, reason: "negative"},
		{name: "index list", text: "$[0,1]", offset: 3, reason: "lists"},
		{name: "name list", text: "$['a','b']", offset: 5, reason: "lists"},
		{name: "function extension", text: "$.a.length()", offset: 10, reason: "after a segment"},
		{name: "function in brackets", text: "$[length(@.a)]", offset: 2, reason: "in brackets"},
		{name: "leading zero index", text: "$[01]", offset: 2, reason: "leading zero"},
		{name: "index too large", text: "$[9007199254740992]", offset: 2, reason: "2^53-1"},
		{name: "index overflows int64", text: "$[99999999999999999999]", offset: 2, reason: "2^53-1"},
		{name: "dot digit start", text: "$.0a", offset: 2, reason: "member name"},
		{name: "dot hyphen", text: "$.a-b", offset: 3, reason: "after a segment"},
		{name: "dot without name", text: "$.", offset: 2, reason: "member name"},
		{name: "dot then bracket", text: "$.[0]", offset: 2, reason: "member name"},
		{name: "text after root", text: "$a", offset: 1, reason: "after a segment"},
		{name: "unterminated bracket", text: "$[0", offset: 3, reason: "unterminated"},
		{name: "bracket at end", text: "$[", offset: 2, reason: "unterminated"},
		{name: "empty brackets", text: "$[]", offset: 2, reason: "in brackets"},
		{name: "unterminated name", text: "$['a", offset: 4, reason: "unterminated"},
		{name: "unterminated name before bracket", text: "$['a]", offset: 5, reason: "unterminated"},
		{name: "name without closing bracket", text: "$['a'", offset: 5, reason: "unterminated"},
		{name: "unquoted name in brackets", text: "$[a]", offset: 2, reason: "in brackets"},
		{name: "unescaped tab in name", text: "$['a\tb']", offset: 4, reason: "control character"},
		{name: "unescaped newline in name", text: "$['a\nb']", offset: 4, reason: "control character"},
		{name: "trailing backslash", text: `$['a\`, offset: 5, reason: "unterminated escape"},
		{name: "invalid escape", text: `$['\x']`, offset: 3, reason: "invalid escape"},
		{name: "wrong quote escape single", text: `$['\"']`, offset: 3, reason: "other quote"},
		{name: "wrong quote escape double", text: `$["\'"]`, offset: 3, reason: "other quote"},
		{name: "short unicode escape", text: `$['\u12']`, offset: 3, reason: "invalid \\u"},
		{name: "non-hex unicode escape", text: `$['\u12G4']`, offset: 3, reason: "invalid \\u"},
		{name: "signed unicode escape", text: `$['\u+123']`, offset: 3, reason: "invalid \\u"},
		{name: "lone high surrogate", text: `$['\ud800']`, offset: 3, reason: "lone high"},
		{name: "high surrogate at end", text: `$['\ud83d`, offset: 3, reason: "lone high"},
		{name: "lone low surrogate", text: `$['\ude00']`, offset: 3, reason: "lone low"},
		{name: "first low surrogate", text: `$['\udc00']`, offset: 3, reason: "lone low"},
		{name: "last low surrogate", text: `$['\udfff']`, offset: 3, reason: "lone low"},
		{name: "reversed surrogates", text: `$['\ude00\ud83d']`, offset: 3, reason: "lone low"},
		{name: "high surrogate then non-surrogate", text: `$['\ud83d\u0041']`, offset: 3, reason: "lone high"},
		{name: "high surrogate then literal", text: `$['\ud83dx']`, offset: 3, reason: "lone high"},
		{name: "two high surrogates", text: `$['\ud83d\ud83d']`, offset: 3, reason: "lone high"},
		{name: "invalid UTF-8", text: "$.a\xff", offset: 3, reason: "UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse the text and assert that it fails with a typed error that names the problem and its offset.
			s, err := Parse(tt.text)
			require.Error(t, err)
			assert.Nil(t, s)
			var parseErr *ParseError
			require.True(t, errors.As(err, &parseErr))
			assert.Equal(t, tt.offset, parseErr.Offset)
			assert.Contains(t, parseErr.Message, tt.reason)
			assert.Contains(t, err.Error(), "at offset")
		})
	}
}

// TestParseDecodesQuotedNames verifies that escapes decode to the names that they denote, so name segments compare
// against decoded member names of the source record.
func TestParseDecodesQuotedNames(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "plain", text: "$['abc']", want: "abc"},
		{name: "space", text: "$['a b']", want: "a b"},
		{name: "unicode escape", text: `$['\u00e9']`, want: "é"},
		{name: "surrogate pair", text: `$['\ud83d\ude00']`, want: "😀"},
		{name: "first surrogate pair", text: `$['\ud800\udc00']`, want: "\U00010000"},
		{name: "last surrogate pair", text: `$['\udbff\udfff']`, want: "\U0010FFFF"},
		{name: "escaped control", text: `$['\t\n\r\b\f']`, want: "\t\n\r\b\f"},
		{name: "escaped slash and backslash", text: `$['\/\\']`, want: `/\`},
		{name: "literal supplementary", text: "$['😀']", want: "😀"},
		{name: "escaped quotes", text: `$['\'']`, want: "'"},
		{name: "null escape", text: `$['\u0000']`, want: "\x00"},
		{name: "noncharacter escape", text: `$['\uffff']`, want: "\uffff"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse the selector and compare the decoded name of its only segment.
			s := mustParse(t, tt.text)
			require.Len(t, s.segments, 1)
			assert.Equal(t, segmentName, s.segments[0].kind)
			assert.Equal(t, tt.want, s.segments[0].name)
		})
	}
}

// TestZeroSelectorSelectsInput verifies that the zero Selector behaves like "$": it is singular and selects its input.
func TestZeroSelectorSelectsInput(t *testing.T) {
	// Evaluate the zero value against a scalar and check the result and the singular flag.
	var s Selector
	assert.True(t, s.Singular())
	assert.Equal(t, []Selected{{Value: "x", Pointer: ""}}, s.Select("x"))
}

// TestSelectNamesIndexesAndNull verifies selection of members and elements, including a selected null, with the
// locations that feed lineage.
func TestSelectNamesIndexesAndNull(t *testing.T) {
	root := map[string]any{
		"a":    map[string]any{"b": "deep"},
		"list": []any{"zero", nil, "two"},
		"nil":  nil,
		"s p":  true,
	}
	tests := []struct {
		name         string
		text         string
		wantValues   []any
		wantPointers []string
	}{
		{name: "member", text: "$.a.b", wantValues: []any{"deep"}, wantPointers: []string{"/a/b"}},
		{name: "quoted member", text: `$["a"]['b']`, wantValues: []any{"deep"}, wantPointers: []string{"/a/b"}},
		{name: "member with space", text: "$['s p']", wantValues: []any{true}, wantPointers: []string{"/s p"}},
		{name: "element", text: "$.list[0]", wantValues: []any{"zero"}, wantPointers: []string{"/list/0"}},
		{name: "null element", text: "$.list[1]", wantValues: []any{nil}, wantPointers: []string{"/list/1"}},
		{name: "null member", text: "$.nil", wantValues: []any{nil}, wantPointers: []string{"/nil"}},
		{name: "missing member", text: "$.missing", wantValues: []any{}, wantPointers: []string{}},
		{name: "missing then deeper", text: "$.missing.b[0]", wantValues: []any{}, wantPointers: []string{}},
		{name: "descend below null", text: "$.nil.x", wantValues: []any{}, wantPointers: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate the selector and compare values and locations, treating an empty selection as an empty list.
			selected := mustParse(t, tt.text).Select(root)
			assert.NotNil(t, selected)
			assert.Equal(t, tt.wantValues, values(selected))
			assert.Equal(t, tt.wantPointers, pointers(selected))
		})
	}
}

// TestSelectTypeMismatchSelectsNothing verifies that a selector never fails at evaluation time: every segment that
// does not apply to the type of its value selects nothing.
func TestSelectTypeMismatchSelectsNothing(t *testing.T) {
	// Each input is a type that does not support the segment kind that the selector applies to it.
	tests := []struct {
		name string
		text string
		root any
	}{
		{name: "name on array", text: "$.a", root: []any{1}},
		{name: "name on string", text: "$.a", root: "a"},
		{name: "name on number", text: "$.a", root: float64(1)},
		{name: "name on bool", text: "$.a", root: true},
		{name: "name on null", text: "$.a", root: nil},
		{name: "index on object", text: "$[0]", root: map[string]any{"0": 1}},
		{name: "index on string", text: "$[0]", root: "abc"},
		{name: "index on null", text: "$[0]", root: nil},
		{name: "wildcard on string", text: "$[*]", root: "abc"},
		{name: "wildcard on number", text: "$[*]", root: float64(1)},
		{name: "wildcard on bool", text: "$.*", root: false},
		{name: "wildcard on null", text: "$.*", root: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate and assert an empty, non-nil selection.
			selected := mustParse(t, tt.text).Select(tt.root)
			assert.NotNil(t, selected)
			assert.Empty(t, selected)
		})
	}
}

// TestSelectEscapesPointerTokens verifies that locations escape "~" as "~0" and "/" as "~1" in member names, as
// RFC 6901 requires, for both name segments and wildcards.
func TestSelectEscapesPointerTokens(t *testing.T) {
	root := map[string]any{"a/b": 1, "c~d": 2, "~/": 3, "~1": 4, "": 5}

	// A name segment reports the escaped token.
	assert.Equal(t, []string{"/a~1b"}, pointers(mustParse(t, "$['a/b']").Select(root)))
	assert.Equal(t, []string{"/c~0d"}, pointers(mustParse(t, "$['c~d']").Select(root)))
	assert.Equal(t, []string{"/~0~1"}, pointers(mustParse(t, "$['~/']").Select(root)))
	assert.Equal(t, []string{"/~01"}, pointers(mustParse(t, "$['~1']").Select(root)))
	assert.Equal(t, []string{"/"}, pointers(mustParse(t, "$['']").Select(root)))

	// A wildcard reports the escaped tokens in ascending name order.
	assert.Equal(t, []string{"/", "/a~1b", "/c~0d", "/~0~1", "/~01"}, pointers(mustParse(t, "$.*").Select(root)))
}

// TestSelectWildcards verifies wildcard order and locations for arrays and objects, including nested wildcards that
// keep selection order.
func TestSelectWildcards(t *testing.T) {
	root := map[string]any{
		"interfaces": []any{
			map[string]any{"name": "eth0"},
			map[string]any{"name": "eth1"},
			map[string]any{"other": 1},
		},
		"obj": map[string]any{"b": 2, "a": 1, "B": 3, "aa": 4},
	}

	// A wildcard over an array selects elements in index order, and a following name skips elements without it.
	selected := mustParse(t, "$.interfaces[*].name").Select(root)
	assert.Equal(t, []any{"eth0", "eth1"}, values(selected))
	assert.Equal(t, []string{"/interfaces/0/name", "/interfaces/1/name"}, pointers(selected))

	// A wildcard over an object selects members in ascending byte order of the names, so upper case sorts first.
	selected = mustParse(t, "$.obj.*").Select(root)
	assert.Equal(t, []any{3, 1, 4, 2}, values(selected))
	assert.Equal(t, []string{"/obj/B", "/obj/a", "/obj/aa", "/obj/b"}, pointers(selected))

	// Nested wildcards expand each parent in order, parent by parent.
	nested := []any{[]any{1, 2}, []any{}, []any{3}}
	selected = mustParse(t, "$[*][*]").Select(nested)
	assert.Equal(t, []any{1, 2, 3}, values(selected))
	assert.Equal(t, []string{"/0/0", "/0/1", "/2/0"}, pointers(selected))
}

// TestSelectWildcardOrderUsesScalarValues verifies the language specification example: U+FF5E sorts before U+1F600
// because 0xFF5E < 0x1F600, although UTF-16 code unit order would put U+1F600 first.
func TestSelectWildcardOrderUsesScalarValues(t *testing.T) {
	// Build an object whose names sit on both sides of the UTF-16 surrogate range.
	root := map[string]any{
		"\U0001F600": "grinning",
		"\uFF5E":     "fullwidth tilde",
		"\uE000":     "private use",
		"z":          "ascii",
		"\U00010000": "linear b",
	}

	// Expect ascending scalar value order, which is the UTF-8 byte order of the names.
	selected := mustParse(t, "$.*").Select(root)
	assert.Equal(t,
		[]string{"/z", "/\uE000", "/\uFF5E", "/\U00010000", "/\U0001F600"},
		pointers(selected))
	assert.Equal(t, []any{"ascii", "private use", "fullwidth tilde", "linear b", "grinning"}, values(selected))

	// Check the specification pair directly on a two-member object, in both insertion orders.
	for range 10 {
		pair := map[string]any{"\U0001F600": 2, "\uFF5E": 1}
		assert.Equal(t, []any{1, 2}, values(mustParse(t, "$[*]").Select(pair)))
	}

	// Parsing a surrogate pair escape finds the same member as the literal name.
	assert.Equal(t, []any{"grinning"}, values(mustParse(t, `$['\ud83d\ude00']`).Select(root)))
}

// TestSelectBoundaries verifies the boundary inputs of selection: the root alone, empty containers, a single
// element, and an index equal to or above the array length.
func TestSelectBoundaries(t *testing.T) {
	tests := []struct {
		name         string
		text         string
		root         any
		wantValues   []any
		wantPointers []string
	}{
		{name: "root object", text: "$", root: map[string]any{"a": 1}, wantValues: []any{map[string]any{"a": 1}}, wantPointers: []string{""}},
		{name: "root array", text: "$", root: []any{1}, wantValues: []any{[]any{1}}, wantPointers: []string{""}},
		{name: "root null", text: "$", root: nil, wantValues: []any{nil}, wantPointers: []string{""}},
		{name: "root scalar", text: "$", root: "s", wantValues: []any{"s"}, wantPointers: []string{""}},
		{name: "empty array wildcard", text: "$[*]", root: []any{}, wantValues: []any{}, wantPointers: []string{}},
		{name: "empty array index", text: "$[0]", root: []any{}, wantValues: []any{}, wantPointers: []string{}},
		{name: "empty object wildcard", text: "$.*", root: map[string]any{}, wantValues: []any{}, wantPointers: []string{}},
		{name: "empty object name", text: "$.a", root: map[string]any{}, wantValues: []any{}, wantPointers: []string{}},
		{name: "single element wildcard", text: "$[*]", root: []any{"x"}, wantValues: []any{"x"}, wantPointers: []string{"/0"}},
		{name: "single element index", text: "$[0]", root: []any{"x"}, wantValues: []any{"x"}, wantPointers: []string{"/0"}},
		{name: "single member wildcard", text: "$.*", root: map[string]any{"k": "v"}, wantValues: []any{"v"}, wantPointers: []string{"/k"}},
		{name: "index equal to length", text: "$[2]", root: []any{1, 2}, wantValues: []any{}, wantPointers: []string{}},
		{name: "index above length", text: "$[3]", root: []any{1, 2}, wantValues: []any{}, wantPointers: []string{}},
		{name: "largest index", text: "$[9007199254740991]", root: []any{1}, wantValues: []any{}, wantPointers: []string{}},
		{name: "last index", text: "$[1]", root: []any{1, 2}, wantValues: []any{2}, wantPointers: []string{"/1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate and compare the selected lists, which are never nil.
			selected := mustParse(t, tt.text).Select(tt.root)
			assert.NotNil(t, selected)
			assert.Equal(t, tt.wantValues, values(selected))
			assert.Equal(t, tt.wantPointers, pointers(selected))
		})
	}
}

// TestSelectDoesNotModifyInput verifies that evaluation leaves the input unchanged and that selected values refer into
// it, which is the contract that callers rely on when they copy selected values.
func TestSelectDoesNotModifyInput(t *testing.T) {
	// Build an input with a nested array and keep a deep expected copy.
	inner := []any{"x", "y"}
	root := map[string]any{"b": inner, "a": map[string]any{"k": 1}}

	// Evaluate wildcards and names against the input.
	selected := mustParse(t, "$.b").Select(root)
	mustParse(t, "$.*").Select(root)
	mustParse(t, "$.a.*").Select(root)

	// The input keeps its content and the selected value is the same slice.
	assert.Equal(t, map[string]any{"b": []any{"x", "y"}, "a": map[string]any{"k": 1}}, root)
	require.Len(t, selected, 1)
	assert.Same(t, &inner[0], &selected[0].Value.([]any)[0])
}

// TestSelectConcurrent verifies that one parsed Selector can evaluate many inputs from many goroutines. Selector is
// immutable after parsing, so every concurrent result must equal the sequential result.
func TestSelectConcurrent(t *testing.T) {
	// Parse once and compute the sequential outcome for each input.
	s := mustParse(t, "$.items[*].name")
	inputs := make([]any, 64)
	want := make([][]Selected, len(inputs))
	for i := range inputs {
		items := make([]any, i%5)
		for j := range items {
			items[j] = map[string]any{"name": strings.Repeat("n", i+j)}
		}
		inputs[i] = map[string]any{"items": items}
		want[i] = s.Select(inputs[i])
	}

	// Evaluate every input from its own goroutine against the shared selector.
	got := make([][]Selected, len(inputs))
	done := make(chan struct{})
	for i := range inputs {
		go func() {
			got[i] = s.Select(inputs[i])
			done <- struct{}{}
		}()
	}
	for range inputs {
		<-done
	}

	// Compare the concurrent results with the sequential results.
	assert.Equal(t, want, got)
}
