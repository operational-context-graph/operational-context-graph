package expression

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stringsRecord is the source record for the string function tests. It holds a null value and strings whose
// characters exercise the edge cases of the language specification.
const stringsRecord = `{"nothing": null, "text": "abc", "emoji": "a\ud83d\ude00b"}`

// TestStringFunctionResults verifies task 6.5: the string functions return the results that the "String functions"
// section of the language specification defines. The cases cover ASCII-only case mapping, the Unicode White_Space
// property of trim, the empty old and sep examples, and characters above U+FFFF, which must count as one scalar
// value each.
func TestStringFunctionResults(t *testing.T) {
	tests := []struct {
		name string
		text string
		want any
	}{
		{name: "lowerAscii ASCII letters", text: "'ABC xyz 09'.lowerAscii()", want: "abc xyz 09"},
		{name: "lowerAscii keeps non-ASCII letters", text: "'ÄÖÜ ÉÈ ẞ Ω'.lowerAscii()", want: "ÄÖÜ ÉÈ ẞ Ω"},
		{name: "lowerAscii mixed", text: "'ÄBC'.lowerAscii()", want: "Äbc"},
		{name: "upperAscii ASCII letters", text: "'abc XYZ 09'.upperAscii()", want: "ABC XYZ 09"},
		{name: "upperAscii keeps non-ASCII letters", text: "'äöü éè ß ω'.upperAscii()", want: "äöü éè ß ω"},
		{name: "upperAscii mixed", text: "'äbc'.upperAscii()", want: "äBC"},
		{name: "upperAscii above U+FFFF", text: "source.emoji.upperAscii()", want: "A\U0001F600B"},
		{name: "trim ASCII whitespace", text: "' \\t\\n a b \\r\\n'.trim()", want: "a b"},
		{name: "trim no-break space", text: "'\\u00a0a\\u00a0'.trim()", want: "a"},
		{name: "trim ideographic space", text: "'\\u3000a\\u3000'.trim()", want: "a"},
		{name: "trim keeps zero-width space", text: "'\\u200ba\\u200b'.trim()", want: "\u200ba\u200b"},
		{name: "trim only whitespace", text: "'\\u00a0 \\u3000'.trim()", want: ""},
		{name: "trim empty", text: "''.trim()", want: ""},
		{name: "replace each occurrence", text: "'a-b-c'.replace('-', '+')", want: "a+b+c"},
		{name: "replace non-overlapping", text: "'aaaa'.replace('aa', 'b')", want: "bb"},
		{name: "replace left to right", text: "'aaa'.replace('aa', 'b')", want: "ba"},
		{name: "replace with empty new", text: "'a-b'.replace('-', '')", want: "ab"},
		{name: "replace without occurrence", text: "'abc'.replace('x', 'y')", want: "abc"},
		{name: "replace empty old", text: "'abc'.replace('', '-')", want: "-a-b-c-"},
		{name: "replace empty old in empty string", text: "''.replace('', '-')", want: "-"},
		{name: "replace empty old above U+FFFF", text: "source.emoji.replace('', '-')", want: "-a-\U0001F600-b-"},
		{name: "split by separator", text: "'a,b,c'.split(',')", want: []any{"a", "b", "c"}},
		{name: "split adjacent separators", text: "'a,,b'.split(',')", want: []any{"a", "", "b"}},
		{name: "split without separator", text: "'abc'.split(',')", want: []any{"abc"}},
		{name: "split empty string", text: "''.split(',')", want: []any{""}},
		{name: "split empty sep", text: "'abc'.split('')", want: []any{"a", "b", "c"}},
		{name: "split empty sep in empty string", text: "''.split('')", want: []any{}},
		{name: "split empty sep above U+FFFF", text: "source.emoji.split('')", want: []any{"a", "\U0001F600", "b"}},
		{name: "size counts scalar values", text: "size(source.emoji)", want: jsonInt(3)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate the function and compare the JSON result with the specification.
			value, err := evalJSON(t, ScopeTransformation, tt.text, decode(t, stringsRecord), nil)
			require.NoError(t, err)
			assert.Equal(t, tt.want, value)
		})
	}
}

// TestStringFunctionNullArguments verifies that a null receiver or argument raises a CEL error for every string
// function. The language specification requires the documented types, and null is not a string, so every call fails
// with kind expression at evaluation.
func TestStringFunctionNullArguments(t *testing.T) {
	for _, text := range []string{
		"source.nothing.lowerAscii()",
		"source.nothing.upperAscii()",
		"source.nothing.trim()",
		"source.nothing.replace('a', 'b')",
		"source.text.replace(source.nothing, 'b')",
		"source.text.replace('a', source.nothing)",
		"source.nothing.split(',')",
		"source.text.split(source.nothing)",
		"string(source.nothing)",
		"source.nothing.startsWith('a')",
		"source.nothing.matches('a')",
	} {
		t.Run(text, func(t *testing.T) {
			// Evaluate the call and expect a CEL error, not a result.
			value, err := evalJSON(t, ScopeTransformation, text, decode(t, stringsRecord), nil)
			requireKind(t, err, KindExpression)
			assert.Nil(t, value)
		})
	}
}
