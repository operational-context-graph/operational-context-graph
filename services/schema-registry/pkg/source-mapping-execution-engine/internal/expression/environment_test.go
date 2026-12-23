package expression

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewEnvironmentRejectsInvalidArguments verifies that environment construction fails for an undefined scope, for
// a depth limit below one level, and for a depth limit whose parser recursion limit would overflow int. The compiler builds its environments at construction, so a programming error
// must surface there and not at the first compilation.
func TestNewEnvironmentRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name     string
		scope    Scope
		maxDepth int
	}{
		{name: "zero scope", scope: 0, maxDepth: defaultMaxDepth},
		{name: "unknown scope", scope: ScopeIteration + 1, maxDepth: defaultMaxDepth},
		{name: "zero depth", scope: ScopeCondition, maxDepth: 0},
		{name: "negative depth", scope: ScopeCondition, maxDepth: -1},
		{name: "depth above the overflow bound", scope: ScopeCondition, maxDepth: maxDepthLimit + 1},
		{name: "largest int depth", scope: ScopeCondition, maxDepth: math.MaxInt},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Construct the environment and assert that it fails without a value.
			env, err := NewEnvironment(tt.scope, tt.maxDepth)
			require.Error(t, err)
			assert.Nil(t, env)
		})
	}
}

// TestNewEnvironmentReportsConfiguration verifies that an environment reports the scope and depth limit it was built
// with. The compiler reads them back when it maps expression failures to diagnostics.
func TestNewEnvironmentReportsConfiguration(t *testing.T) {
	// Build an environment with a raised limit and read its configuration.
	env, err := NewEnvironment(ScopeIteration, 128)
	require.NoError(t, err)
	assert.Equal(t, ScopeIteration, env.Scope())
	assert.Equal(t, 128, env.MaxDepth())

	// The largest accepted depth limit builds, because its parser recursion limit still fits into int.
	env, err = NewEnvironment(ScopeCondition, maxDepthLimit)
	require.NoError(t, err)
	assert.Equal(t, maxDepthLimit, env.MaxDepth())
}

// TestItemVariableByScope verifies the variables of the three environments of design decision 4. The variable item
// exists only in a program with forEach, so it must fail in the condition and transformation environments and pass in
// the iteration environment. The variable source must pass everywhere.
func TestItemVariableByScope(t *testing.T) {
	tests := []struct {
		scope    Scope
		itemPass bool
	}{
		{scope: ScopeCondition, itemPass: false},
		{scope: ScopeTransformation, itemPass: false},
		{scope: ScopeIteration, itemPass: true},
	}
	for _, tt := range tests {
		t.Run(tt.scope.String(), func(t *testing.T) {
			// The variable source is declared in every scope.
			mustCompile(t, tt.scope, "source")

			// The variable item is declared only in the iteration scope.
			if tt.itemPass {
				mustCompile(t, tt.scope, "has(item.a) && item.a == 1")
				return
			}

			// Outside the iteration scope, item is an undeclared reference with a position in the text.
			exprErr := compileError(t, tt.scope, "source.a == item.a")
			assert.Equal(t, KindExpression, exprErr.Kind)
			assert.Equal(t, 1, exprErr.Line)
			assert.Equal(t, 13, exprErr.Column)
			assert.Contains(t, exprErr.Message, "item")
		})
	}
}

// TestIterationProgramBindsItem verifies that evaluation binds item only for an iteration program. A condition program
// never sees an item, even when the caller passes one.
func TestIterationProgramBindsItem(t *testing.T) {
	// Evaluate item in the iteration scope, where the call binds it.
	value, err := evalJSON(t, ScopeIteration, "item.name", decode(t, `{}`), decode(t, `{"name": "eth0"}`))
	require.NoError(t, err)
	assert.Equal(t, "eth0", value)

	// Evaluate the same source in the condition scope, where the item argument is ignored.
	value, err = evalJSON(t, ScopeCondition, "size(source)", decode(t, `{"a": 1}`), decode(t, `{"name": "eth0"}`))
	require.NoError(t, err)
	assert.Equal(t, json.Number("1"), value)
}

// TestStringFunctionRestrictedOverloads verifies the restricted string function. Only the int, bool, and
// string overloads exist, so a double literal fails at compilation and a double or null source value fails
// at evaluation with a CEL error.
func TestStringFunctionRestrictedOverloads(t *testing.T) {
	// The accepted overloads produce the base 10 text, the boolean text, and the same string.
	accepted := []struct {
		text string
		want string
	}{
		{text: "string(42)", want: "42"},
		{text: "string(-7)", want: "-7"},
		{text: "string(true)", want: "true"},
		{text: "string('a')", want: "a"},
		{text: "string(int(source.id))", want: "123"},
	}
	for _, tt := range accepted {
		t.Run(tt.text, func(t *testing.T) {
			value, err := evalJSON(t, ScopeTransformation, tt.text, decode(t, `{"id": 123.0}`), nil)
			require.NoError(t, err)
			assert.Equal(t, tt.want, value)
		})
	}

	// A double literal has no overload, so the type checker rejects it.
	t.Run("double literal", func(t *testing.T) {
		exprErr := compileError(t, ScopeTransformation, "string(1.5)")
		assert.Equal(t, KindExpression, exprErr.Kind)
		assert.Contains(t, exprErr.Message, "string")
	})

	// A dyn argument compiles, and a double or null value fails at evaluation.
	program := mustCompile(t, ScopeTransformation, "string(source.x)")
	for _, record := range []string{`{"x": 1.5}`, `{"x": null}`} {
		t.Run(record, func(t *testing.T) {
			_, err := program.EvalJSON(decode(t, record), nil)
			requireKind(t, err, KindExpression)
		})
	}
}

// TestStringsExtensionSubset verifies that the environment declares only lowerAscii, upperAscii, trim, replace,
// and split from the cel-go strings extension, and only the two-argument replace and one-argument split. Every
// other extension function, and every other overload, fails at compilation with kind expression.
func TestStringsExtensionSubset(t *testing.T) {
	// The accepted functions compile in their accepted shape.
	for _, text := range []string{
		"'A'.lowerAscii()", "'a'.upperAscii()", "' a '.trim()", "'a'.replace('a', 'b')", "'a,b'.split(',')",
	} {
		t.Run("accepted "+text, func(t *testing.T) {
			mustCompile(t, ScopeCondition, text)
		})
	}

	// The other extension functions are undeclared, and the count and limit overloads fail in the validator.
	for _, text := range []string{
		"'abc'.charAt(1)",
		"['a', 'b'].join()",
		"['a', 'b'].join(',')",
		"'%s'.format(['a'])",
		"'aaa'.replace('a', 'b', 1)",
		"'a,b,c'.split(',', 2)",
		"'abc'.indexOf('b')",
		"'abc'.substring(1)",
		"'abc'.reverse()",
		"strings.quote('a')",
	} {
		t.Run("rejected "+text, func(t *testing.T) {
			exprErr := compileError(t, ScopeCondition, text)
			assert.Equal(t, KindExpression, exprErr.Kind)
			assert.Positive(t, exprErr.Line)
			assert.Positive(t, exprErr.Column)
		})
	}
}

// TestCompileSyntaxError verifies that a parse failure has kind expression and the position of the first problem.
// Compile diagnostics carry the line and column inside the expression text.
func TestCompileSyntaxError(t *testing.T) {
	// Compile an expression with an unexpected token on the second line.
	exprErr := compileError(t, ScopeCondition, "source.a ==\n  )")
	assert.Equal(t, KindExpression, exprErr.Kind)
	assert.Equal(t, 2, exprErr.Line)
	assert.Equal(t, 3, exprErr.Column)
	assert.NotEmpty(t, exprErr.Message)
}

// TestCompileEmptyText verifies that empty text and text with only a comment fail at compilation, because CEL needs
// an expression. The compiler checks empty programs itself, so this pins the fallback behavior.
func TestCompileEmptyText(t *testing.T) {
	for _, text := range []string{"", "// only a comment"} {
		t.Run(text, func(t *testing.T) {
			exprErr := compileError(t, ScopeCondition, text)
			assert.Equal(t, KindExpression, exprErr.Kind)
		})
	}
}

// TestErrorText verifies the text of an *Error with and without a position, and the names of kinds and scopes. The
// compiler copies kinds into diagnostics, so the names must be stable.
func TestErrorText(t *testing.T) {
	// An error with a position names it after the message.
	withPosition := &Error{Kind: KindLimit, Line: 2, Column: 5, Message: "too deep"}
	assert.Equal(t, "limit: too deep at line 2, column 5", withPosition.Error())

	// An error without a position omits it.
	withoutPosition := &Error{Kind: KindNumber, Message: "bad number"}
	assert.Equal(t, "number: bad number", withoutPosition.Error())

	// Every kind and scope has a stable name, and undefined values stay readable.
	assert.Equal(t, "expression", KindExpression.String())
	assert.Equal(t, "result-type", KindResultType.String())
	assert.Equal(t, "kind(0)", ErrorKind(0).String())
	assert.Equal(t, "condition", ScopeCondition.String())
	assert.Equal(t, "transformation", ScopeTransformation.String())
	assert.Equal(t, "iteration", ScopeIteration.String())
	assert.Equal(t, "scope(0)", Scope(0).String())
}

// TestIssuesErrorWithoutIssues verifies the fallback for an issue list without errors. cel-go never reports a failure
// without an issue, so the fallback guards against a change in cel-go and must still classify the failure.
func TestIssuesErrorWithoutIssues(t *testing.T) {
	exprErr := issuesError(nil, false)
	assert.Equal(t, KindExpression, exprErr.Kind)
	assert.Zero(t, exprErr.Line)
}

// TestPositionOfWithoutSourceInfo verifies that a missing source information gives no position, so runtime errors
// from nodes without a position keep a zero line and column.
func TestPositionOfWithoutSourceInfo(t *testing.T) {
	line, column := positionOf(nil, 1)
	assert.Zero(t, line)
	assert.Zero(t, column)
}
