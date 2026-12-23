package sourcemappingexecutionengine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCompileConditionAppendixA verifies the scenario "Specification example compiles" for the condition program of
// Appendix A. The compiled program evaluates to true for the Appendix A source record and to false when the serial
// number is empty, so compilation prepared the complete expression.
func TestCompileConditionAppendixA(t *testing.T) {
	// Compile the Appendix A condition.
	program, err := compileCondition(newTestCompiler(t), appendixCondition)
	require.NoError(t, err)
	require.NotNil(t, program)

	// Evaluate the compiled expression directly, because the engine API is not part of compilation.
	result, err := program.expression.EvalBool(decodeJSON(t, `{"asset": {"serial_no": "SN-42"}}`), nil)
	require.NoError(t, err)
	assert.True(t, result)
	result, err = program.expression.EvalBool(decodeJSON(t, `{"asset": {"serial_no": ""}}`), nil)
	require.NoError(t, err)
	assert.False(t, result)
}

// TestCompileConditionWithComments verifies that a condition program can span several lines and contain CEL comments,
// as the language specification allows.
func TestCompileConditionWithComments(t *testing.T) {
	program := "// Apply to devices with a serial number.\nhas(source.asset.serial_no) &&\n  source.asset.serial_no != '' // not empty\n"
	compiled, err := compileCondition(newTestCompiler(t), program)
	require.NoError(t, err)
	assert.NotNil(t, compiled)
}

// TestCompileConditionReferencesItem verifies the scenario "Failure inside a condition program": a condition program
// cannot reference item, because only transformation programs with forEach declare it. The diagnostic has category
// expression and the line and column of item inside the condition text, and no program pointer.
func TestCompileConditionReferencesItem(t *testing.T) {
	// Reference item on the second line, in the third column.
	compiled, err := compileCondition(newTestCompiler(t), "has(source.a) &&\n  item.enabled")
	assert.Nil(t, compiled)
	d := requireDiagnostic(t, err, CategoryExpression)
	assert.Empty(t, d.Program.Pointer)
	assert.Equal(t, 2, d.Program.Line)
	assert.Equal(t, 3, d.Program.Column)
	assert.NotContains(t, d.Message, "has(source.a)")
}

// TestCompileConditionTextRules verifies the text rules of condition programs, which the compiler checks itself
// because condition programs are not JSON: empty text and text with a byte order mark or invalid UTF-8 fail with
// category malformed. Text that contains no expression, such as only a comment or only whitespace, fails with category
// expression, because the CEL parser rejects it.
func TestCompileConditionTextRules(t *testing.T) {
	cases := []struct {
		name     string
		program  []byte
		category Category
	}{
		{"nil", nil, CategoryMalformed},
		{"empty", []byte{}, CategoryMalformed},
		{"byte order mark", append([]byte(byteOrderMark), "true"...), CategoryMalformed},
		{"only byte order mark", []byte(byteOrderMark), CategoryMalformed},
		{"invalid UTF-8", []byte("source.a == '\xff'"), CategoryMalformed},
		{"truncated UTF-8", []byte("source.a == '\xe2\x82'"), CategoryMalformed},
		{"encoded surrogate", []byte("source.a == '\xed\xa0\x80'"), CategoryMalformed},
		{"only comment", []byte("// only a comment"), CategoryExpression},
		{"only whitespace", []byte(" \n\t "), CategoryExpression},
	}
	c := newTestCompiler(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Compile the text and check the category.
			compiled, err := c.CompileCondition(t.Context(), defaultEngine(), tc.program)
			assert.Nil(t, compiled)
			requireDiagnostic(t, err, tc.category)
		})
	}
}

// TestCompileConditionRejectsUnacceptedConstructs verifies that the condition compiler applies the accepted constructs
// of the language specification: a CEL parse error, an unknown function, a macro other than has, and a non-literal
// argument of matches fail with category expression and a position inside the text.
func TestCompileConditionRejectsUnacceptedConstructs(t *testing.T) {
	c := newTestCompiler(t)
	for _, program := range []string{
		"source.a ==",
		"timestamp(source.a) > 0",
		"source.items.exists(x, x == 1)",
		"source.a.matches(source.pattern)",
		"source.a.matches('[')",
		"1 == 1.0",
	} {
		t.Run(program, func(t *testing.T) {
			compiled, err := compileCondition(c, program)
			assert.Nil(t, compiled)
			d := requireDiagnostic(t, err, CategoryExpression)
			assert.Positive(t, d.Program.Line)
			assert.Positive(t, d.Program.Column)
		})
	}
}

// TestCompileConditionNonBooleanType verifies the condition part of the scenario "Non-boolean expression type in a
// condition": the compiler does not check the result type, because a non-boolean result is an evaluation failure.
// Conditions of type string, int, and map compile, while a type-check error that CEL raises still fails.
func TestCompileConditionNonBooleanType(t *testing.T) {
	c := newTestCompiler(t)

	// Non-boolean result types compile.
	for _, program := range []string{"'abc'", "1", "{'a': 1}", "source.a"} {
		compiled, err := compileCondition(c, program)
		require.NoError(t, err, program)
		assert.NotNil(t, compiled)
	}

	// A missing overload is a CEL type-check error.
	_, err := compileCondition(c, "1 + 'a'")
	requireDiagnostic(t, err, CategoryExpression)
}
