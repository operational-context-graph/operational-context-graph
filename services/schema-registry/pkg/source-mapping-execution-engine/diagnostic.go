package sourcemappingexecutionengine

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
)

// Category classifies a [Diagnostic] by the kind of failure it reports. Callers branch on a category with [errors.Is]
// and the matching Err sentinel, not by comparing strings.
type Category string

// [Diagnostic] categories. Each constant is the value of [Diagnostic.Category] for one kind of failure.
const (
	CategoryInvalidArgument Category = "invalid-argument"
	CategoryCanceled        Category = "canceled"
	CategoryUnsupported     Category = "unsupported"
	CategoryLimit           Category = "limit"
	CategoryMalformed       Category = "malformed"
	CategoryStructure       Category = "structure"
	CategorySelector        Category = "selector"
	CategoryTarget          Category = "target"
	CategoryExpression      Category = "expression"
	CategoryFunction        Category = "function"
	CategorySourceRecord    Category = "source-record"
	CategoryMissing         Category = "missing"
	CategoryCardinality     Category = "cardinality"
	CategoryResultType      Category = "result-type"
	CategoryNumber          Category = "number"
)

// categoryError is the type of the category sentinels. It carries only a category, so [Diagnostic.Is] can match a
// diagnostic against a sentinel by category and ignore locations and messages.
type categoryError struct {
	// category is the category that the sentinel stands for.
	category Category
}

// Error returns the sentinel text "source mapping <category>". The text is distinct for every category.
func (e *categoryError) Error() string {
	return "source mapping " + string(e.category)
}

// Category sentinels, one per [Category]. errors.Is(err, ErrX) reports true for a [Diagnostic] of category X and false
// for every other category. Callers MUST NOT assign to these variables.
var (
	ErrInvalidArgument error = &categoryError{CategoryInvalidArgument}
	ErrCanceled        error = &categoryError{CategoryCanceled}
	ErrUnsupported     error = &categoryError{CategoryUnsupported}
	ErrLimit           error = &categoryError{CategoryLimit}
	ErrMalformed       error = &categoryError{CategoryMalformed}
	ErrStructure       error = &categoryError{CategoryStructure}
	ErrSelector        error = &categoryError{CategorySelector}
	ErrTarget          error = &categoryError{CategoryTarget}
	ErrExpression      error = &categoryError{CategoryExpression}
	ErrFunction        error = &categoryError{CategoryFunction}
	ErrSourceRecord    error = &categoryError{CategorySourceRecord}
	ErrMissing         error = &categoryError{CategoryMissing}
	ErrCardinality     error = &categoryError{CategoryCardinality}
	ErrResultType      error = &categoryError{CategoryResultType}
	ErrNumber          error = &categoryError{CategoryNumber}
)

// Location is a position inside a transformation program or condition program.
type Location struct {
	// Pointer is a JSON Pointer into the program document, such as "/rules/2/from". As in RFC 6901, the empty pointer
	// is the document root, for example for a transformation program that is not an object or that misses a required
	// member. It is also empty when no program member applies: for an invalid argument, a canceled call before
	// decoding, an unsupported engine selection, a malformed program, a program above the size or JSON depth limit,
	// and every location in a condition program.
	Pointer string

	// Line is the 1-based line inside an expression. It is 0 when the position does not point into an expression.
	Line int

	// Column is the 1-based column inside an expression. It is 0 when the position does not point into an expression.
	Column int
}

// Diagnostic describes one compile, parse, or evaluation failure of the source mapping execution engine. It implements
// error and is the only error type that the engine's exported methods return. A diagnostic carries a category for
// branching with errors.Is, a program location, and, during evaluation, the location of the source record item that
// failed. Messages are engine-authored and never contain source record values.
type Diagnostic struct {
	// Category is the kind of failure. Callers match it with errors.Is and the sentinel of the category.
	Category Category

	// Program is the location in the program that caused the failure. Its Pointer is a JSON Pointer such as
	// "/rules/2/from", and its Line and Column locate the failure inside an expression.
	Program Location

	// SourcePointer is the JSON Pointer of the source record item that was current when the failure occurred, such as
	// "/interfaces/3". It is empty when the failure does not relate to a source record item.
	SourcePointer string

	// Message is the engine-authored description of the failure. It never contains source record values.
	Message string

	// cause is the context error that ended the call. It is set only for category canceled and is returned by
	// [Diagnostic.Unwrap].
	cause error
}

// newCanceledDiagnostic returns a diagnostic of category canceled for a context that ended. It keeps cause, normally
// [context.Canceled] or [context.DeadlineExceeded], so that [errors.Is] matches both the [ErrCanceled] sentinel and
// the context error. The locations tell the caller where in the program and source record the call stopped.
func newCanceledDiagnostic(cause error, program Location, sourcePointer string) *Diagnostic {
	return &Diagnostic{
		Category:      CategoryCanceled,
		Program:       program,
		SourcePointer: sourcePointer,
		Message:       "context ended before the call completed",
		cause:         cause,
	}
}

// Error returns a stable, non-empty description in the form
// "category: message program=/pointer line=N column=N source=/pointer". Parts that are empty or zero are omitted.
//
// Pointer values that contain a space, a quote, an equals sign, a backslash, or a control character are quoted. The
// message is quoted when it contains a quote, a control character, or whitespace other than a plain space. The source
// pointer is a JSON Pointer, so it can contain member names of the source record.
func (d *Diagnostic) Error() string {
	// Guard against a nil receiver, because callers can hold a nil *Diagnostic inside an error value.
	if d == nil {
		return "nil diagnostic"
	}

	// Write the category first, so the text is never empty, and then the optional message.
	var b strings.Builder
	if d.Category == "" {
		b.WriteString("error")
	} else {
		b.WriteString(string(d.Category))
	}
	if d.Message != "" {
		b.WriteString(": ")
		b.WriteString(messageValue(d.Message))
	}

	// Append the program location, one key=value pair per non-empty part.
	if d.Program.Pointer != "" {
		b.WriteString(" program=")
		b.WriteString(logfmtValue(d.Program.Pointer))
	}
	if d.Program.Line > 0 {
		b.WriteString(" line=")
		b.WriteString(strconv.Itoa(d.Program.Line))
	}
	if d.Program.Column > 0 {
		b.WriteString(" column=")
		b.WriteString(strconv.Itoa(d.Program.Column))
	}

	// Append the source record location last, because it applies only to evaluation failures.
	if d.SourcePointer != "" {
		b.WriteString(" source=")
		b.WriteString(logfmtValue(d.SourcePointer))
	}
	return b.String()
}

// messageValue returns message ready for the text of [Diagnostic.Error]. It quotes the message with [strconv.Quote]
// when the message contains a quote, a control character, or whitespace other than a plain space, so one diagnostic
// always stays on one line and the message cannot imitate a key=value pair with a quote. Every other message, including
// messages with plain spaces and non-ASCII text, stays unchanged.
func messageValue(message string) string {
	// Scan for a character that would break the single-line form of the text.
	for _, r := range message {
		if r == '"' || unicode.IsControl(r) || (unicode.IsSpace(r) && r != ' ') {
			return strconv.Quote(message)
		}
	}

	// No such character found, so the message is safe to write unchanged.
	return message
}

// logfmtValue returns value ready for a key=value pair in [Diagnostic.Error]. It quotes the value with [strconv.Quote]
// when the value contains a space, quote, equals sign, backslash, or control character, so a parser can always find the
// end of the value. Every other value, including non-ASCII text, stays unchanged.
func logfmtValue(value string) string {
	// Scan for a character that would make the unquoted value ambiguous.
	for _, r := range value {
		if r <= ' ' || r == '"' || r == '=' || r == '\\' || r == 0x7f {
			return strconv.Quote(value)
		}
	}

	// No ambiguous character found, so the value is safe to write unchanged.
	return value
}

// Is reports whether target is the sentinel of the category of d. The errors package calls it from [errors.Is]. It
// returns false for every other target, a nil receiver, and a diagnostic with an empty category.
func (d *Diagnostic) Is(target error) bool {
	// Accept only category sentinels; any other error is never equal to a diagnostic.
	var sentinel *categoryError
	ok := errors.As(target, &sentinel)

	// Match on the category alone and ignore locations and messages.
	return ok && d != nil && sentinel.category == d.Category
}

// Unwrap returns the context error for category canceled, so [errors.Is] matches [context.Canceled] and
// [context.DeadlineExceeded]. It returns nil for every other category and for a nil receiver.
func (d *Diagnostic) Unwrap() error {
	// Expose a cause only for cancellation; other categories have no underlying error.
	if d == nil || d.Category != CategoryCanceled {
		return nil
	}
	return d.cause
}
