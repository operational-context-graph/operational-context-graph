package expression

import (
	"fmt"
	"strings"
)

// ErrorKind classifies an [Error]. The engine maps each kind to one diagnostic category.
type ErrorKind int

// Error kinds. The zero value is not a valid kind, so an Error built without a kind is easy to detect in tests.
const (
	// KindExpression is a CEL parse, type-check, or validation failure at compilation, or a CEL error at evaluation.
	KindExpression ErrorKind = iota + 1

	// KindLimit is an expression whose syntax tree is deeper than the configured limit.
	KindLimit

	// KindNumber is a JSON number that an expression reads and that cannot be converted to a CEL int or double.
	KindNumber

	// KindResultType is an expression result that is not a boolean where one is required, or not a JSON value.
	KindResultType
)

// String returns the lower-case name of the kind, for test output and error text.
func (k ErrorKind) String() string {
	switch k {
	case KindExpression:
		return "expression"
	case KindLimit:
		return "limit"
	case KindNumber:
		return "number"
	case KindResultType:
		return "result-type"
	default:
		return fmt.Sprintf("kind(%d)", int(k))
	}
}

// Error describes a compile or evaluation failure of one expression. It contains only engine-authored text and
// program-derived text, such as CEL compile messages about the expression. It never contains source record values.
type Error struct {
	// Kind classifies the failure.
	Kind ErrorKind

	// Line is the 1-based line inside the expression text. It is 0 when the position is unknown.
	Line int

	// Column is the 1-based column, counted in Unicode code points, inside the expression text. It is 0 when the
	// position is unknown.
	Column int

	// Message describes the failure.
	Message string
}

// Error returns the kind, the message, and the position when it is known.
func (e *Error) Error() string {
	// Start with the kind and the message, which are always present.
	var b strings.Builder
	b.WriteString(e.Kind.String())
	b.WriteString(": ")
	b.WriteString(e.Message)

	// Append the position only when the failure has one.
	if e.Line > 0 {
		fmt.Fprintf(&b, " at line %d, column %d", e.Line, e.Column)
	}
	return b.String()
}
