// Package selector parses and evaluates the restricted JSONPath selectors of the source mapping language.
//
// A selector is an RFC 9535 JSONPath query that uses only the root identifier, dot names, quoted names, non-negative
// indexes, and wildcards. [Parse] checks the text once and returns an immutable [Selector]. [Selector.Select] evaluates
// it against a decoded JSON value and returns each selected value with its JSON Pointer location.
//
// Evaluation never fails. A selector that does not apply to the type of a value selects nothing. Wildcards visit object
// members in ascending order of their names, compared as sequences of Unicode scalar values, which is the byte order of
// their UTF-8 encoding.
//
// A decoded JSON value uses the types of the standard library: map[string]any for objects, []any for arrays, and any
// other type for scalars. A [Selector] is safe for concurrent use. [Selector.Select] returns references into the value
// that it evaluates and never modifies that value, so callers MUST copy a selected value before they change it.
package selector
