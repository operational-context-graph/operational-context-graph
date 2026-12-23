package sourcemappingexecutionengine

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// categorySentinels returns every diagnostic category paired with its exported sentinel. Tests use it to check
// category-wide rules, such as "a diagnostic matches only its own sentinel", against all categories at once. It returns
// a fresh map on each call, so tests cannot affect each other and the package keeps no mutable global state.
func categorySentinels() map[Category]error {
	return map[Category]error{
		CategoryInvalidArgument: ErrInvalidArgument,
		CategoryCanceled:        ErrCanceled,
		CategoryUnsupported:     ErrUnsupported,
		CategoryLimit:           ErrLimit,
		CategoryMalformed:       ErrMalformed,
		CategoryStructure:       ErrStructure,
		CategorySelector:        ErrSelector,
		CategoryTarget:          ErrTarget,
		CategoryExpression:      ErrExpression,
		CategoryFunction:        ErrFunction,
		CategorySourceRecord:    ErrSourceRecord,
		CategoryMissing:         ErrMissing,
		CategoryCardinality:     ErrCardinality,
		CategoryResultType:      ErrResultType,
		CategoryNumber:          ErrNumber,
	}
}

// TestDiagnosticIsMatchesOnlyOwnCategory checks the diagnostics contract that errors.Is with a category sentinel is
// true for exactly one category. Callers rely on this to branch on failure kinds without ambiguity.
func TestDiagnosticIsMatchesOnlyOwnCategory(t *testing.T) {
	// Guard against a category added without a sentinel in this table.
	require.Len(t, categorySentinels(), 15)

	// Build one diagnostic per category and compare it with every sentinel.
	for category := range categorySentinels() {
		var err error = &Diagnostic{Category: category, Message: "m"}
		for other, sentinel := range categorySentinels() {
			// Only the sentinel of the diagnostic's own category may match.
			assert.Equal(t, category == other, errors.Is(err, sentinel), "%s against %s", category, other)
		}
	}
}

// TestDiagnosticIsRejectsForeignTargets checks that Is ignores targets that are not category sentinels and handles nil
// and zero-value receivers, so a malformed error chain never produces a false match or a panic.
func TestDiagnosticIsRejectsForeignTargets(t *testing.T) {
	d := &Diagnostic{Category: CategoryLimit}

	// An error with similar text and a context error are not sentinels.
	assert.False(t, errors.Is(d, errors.New("limit")))
	assert.False(t, errors.Is(d, context.Canceled))

	// A nil target never matches.
	assert.False(t, d.Is(nil))

	// A nil receiver and an empty category never match a sentinel.
	var nilDiagnostic *Diagnostic
	assert.False(t, nilDiagnostic.Is(ErrLimit))
	assert.False(t, (&Diagnostic{}).Is(ErrLimit))
}

// TestDiagnosticMatchesThroughWrapping checks that a caller can wrap a diagnostic in another error and still match its
// sentinel and extract the diagnostic.
func TestDiagnosticMatchesThroughWrapping(t *testing.T) {
	// Wrap the diagnostic next to an unrelated error, as an orchestrating caller might.
	wrapped := errors.Join(errors.New("outer"), &Diagnostic{Category: CategoryNumber})

	// The sentinel still matches, and errors.As recovers the diagnostic.
	assert.True(t, errors.Is(wrapped, ErrNumber))
	var d *Diagnostic
	require.True(t, errors.As(wrapped, &d))
	assert.Equal(t, CategoryNumber, d.Category)
}

// TestSentinelsHaveDistinctMessages checks that every category sentinel reports its own non-empty text, so logs
// identify the category even when only the sentinel is printed.
func TestSentinelsHaveDistinctMessages(t *testing.T) {
	// Collect each sentinel text and fail on an empty or repeated one.
	seen := map[string]bool{}
	for _, sentinel := range categorySentinels() {
		message := sentinel.Error()
		assert.NotEmpty(t, message)
		assert.False(t, seen[message], message)
		seen[message] = true
	}
}

// TestDiagnosticUnwrapOnlyForCanceled checks the rule that only category canceled exposes an underlying error. Other
// categories must not leak a cause, so errors.Is never matches a context error for them.
func TestDiagnosticUnwrapOnlyForCanceled(t *testing.T) {
	// Give every diagnostic a cause, so a wrongly exposed cause is visible.
	cause := errors.New("cause")
	for category := range categorySentinels() {
		d := &Diagnostic{Category: category, cause: cause}
		if category == CategoryCanceled {
			// Cancellation exposes its cause.
			assert.Same(t, cause, d.Unwrap())
		} else {
			// Every other category hides it from Unwrap and errors.Is.
			assert.NoError(t, d.Unwrap(), category)
			assert.False(t, errors.Is(d, cause), category)
		}
	}

	// A nil receiver unwraps to nil.
	var nilDiagnostic *Diagnostic
	assert.NoError(t, nilDiagnostic.Unwrap())
}

// TestCanceledDiagnosticMatchesContextErrors checks that a canceled diagnostic matches the context error it wraps and
// the ErrCanceled sentinel, but not the other context error or an unrelated sentinel.
func TestCanceledDiagnosticMatchesContextErrors(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		// Build the diagnostic from the context error under test.
		var err error = newCanceledDiagnostic(cause, Location{Pointer: "/rules/0"}, "/a")

		// It matches its own cause and the category sentinel.
		assert.True(t, errors.Is(err, cause))
		assert.True(t, errors.Is(err, ErrCanceled))
		assert.False(t, errors.Is(err, ErrLimit))

		// It does not match the other context error.
		other := context.Canceled
		if errors.Is(cause, context.Canceled) {
			other = context.DeadlineExceeded
		}
		assert.False(t, errors.Is(err, other))
	}
}

// TestCanceledDiagnosticFromRealContexts checks the contract with errors produced by live contexts: a cancelled
// context and an expired deadline, as a caller of the engine would pass them.
func TestCanceledDiagnosticFromRealContexts(t *testing.T) {
	// Cancel a context and wrap its error.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.True(t, errors.Is(newCanceledDiagnostic(ctx.Err(), Location{}, ""), context.Canceled))

	// Let a zero-timeout context expire and wrap its error.
	expired, stop := context.WithTimeout(context.Background(), 0)
	defer stop()
	<-expired.Done()
	assert.True(t, errors.Is(newCanceledDiagnostic(expired.Err(), Location{}, ""), context.DeadlineExceeded))
}

// TestCanceledDiagnosticWithoutCause checks the boundary where a canceled diagnostic has no cause. It must not panic
// and must not match a context error, but it still matches its category sentinel.
func TestCanceledDiagnosticWithoutCause(t *testing.T) {
	// Build the diagnostic with a nil cause.
	d := newCanceledDiagnostic(nil, Location{}, "")

	// Unwrap returns nil, the sentinel matches, and no context error matches.
	assert.NoError(t, d.Unwrap())
	assert.True(t, errors.Is(d, ErrCanceled))
	assert.False(t, errors.Is(d, context.Canceled))
}

// TestDiagnosticErrorBoundaryValues checks the diagnostics contract for Error: a non-empty, stable string in the form
// "category: message program=... line=... column=... source=..." for empty, partial, and full diagnostics, with
// quoting for ambiguous pointer values and for messages that could break the single-line form.
func TestDiagnosticErrorBoundaryValues(t *testing.T) {
	var nilDiagnostic *Diagnostic

	// Each case lists a diagnostic and its exact expected text.
	for _, test := range []struct {
		name string
		d    *Diagnostic
		want string
	}{
		{
			"nil diagnostic",
			nilDiagnostic,
			"nil diagnostic",
		},
		{
			"zero value",
			&Diagnostic{},
			"error",
		},
		{
			"empty program location",
			&Diagnostic{Category: CategoryLimit, Message: "too deep"},
			"limit: too deep",
		},
		{
			"empty source pointer",
			&Diagnostic{Category: CategoryTarget, Message: "bad", Program: Location{Pointer: "/rules/0"}},
			"target: bad program=/rules/0",
		},
		{
			"empty message",
			&Diagnostic{Category: CategoryMissing, SourcePointer: "/a/0"},
			"missing source=/a/0",
		},
		{
			"category only",
			&Diagnostic{Category: CategoryNumber},
			"number",
		},
		{
			"empty category",
			&Diagnostic{Message: "m", SourcePointer: "/s"},
			"error: m source=/s",
		},
		{
			"expression position",
			&Diagnostic{
				Category:      CategoryExpression,
				Message:       "unknown function",
				Program:       Location{Pointer: "/rules/2/from", Line: 2, Column: 5},
				SourcePointer: "/interfaces/3",
			},
			"expression: unknown function program=/rules/2/from line=2 column=5 source=/interfaces/3",
		},
		{
			"position without pointer",
			&Diagnostic{Category: CategoryExpression, Program: Location{Line: 1, Column: 1}},
			"expression line=1 column=1",
		},
		{
			"line without column",
			&Diagnostic{Category: CategoryExpression, Program: Location{Line: 3}},
			"expression line=3",
		},
		{
			"pointer with space is quoted",
			&Diagnostic{Category: CategoryMissing, Program: Location{Pointer: "/a b"}, SourcePointer: "/x\"y=z"},
			`missing program="/a b" source="/x\"y=z"`,
		},
		{
			"pointer with control character is quoted",
			&Diagnostic{Category: CategoryMissing, SourcePointer: "/a\nb"},
			`missing source="/a\nb"`,
		},
		{
			"non-ASCII pointer stays unquoted",
			&Diagnostic{Category: CategoryMissing, SourcePointer: "/é/😀"},
			"missing source=/é/😀",
		},
		{
			"message with a newline is quoted",
			&Diagnostic{Category: CategoryExpression, Message: "a\nb", Program: Location{Pointer: "/p"}},
			`expression: "a\nb" program=/p`,
		},
		{
			"message with a tab is quoted",
			&Diagnostic{Category: CategoryExpression, Message: "a\tb"},
			`expression: "a\tb"`,
		},
		{
			"message with a no-break space is quoted",
			&Diagnostic{Category: CategoryExpression, Message: "a\u00a0b"},
			`expression: "a\u00a0b"`,
		},
		{
			"message with a quote is quoted",
			&Diagnostic{Category: CategoryExpression, Message: `say "x" source=/y`},
			`expression: "say \"x\" source=/y"`,
		},
		{
			"message with a control character is quoted",
			&Diagnostic{Category: CategoryExpression, Message: "a\x00b"},
			`expression: "a\x00b"`,
		},
		{
			"message with plain spaces and non-ASCII stays unquoted",
			&Diagnostic{Category: CategoryExpression, Message: "unknown função é"},
			"expression: unknown função é",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The text is never empty, equals the expected form, and is identical on a second call.
			first := test.d.Error()
			assert.NotEmpty(t, first)
			assert.Equal(t, test.want, first)
			assert.Equal(t, first, test.d.Error())
		})
	}
}
