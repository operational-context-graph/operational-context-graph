package expression

import (
	"encoding/json"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// validatorRecord is the source record for the accepted construct tests. It holds a value of every JSON type.
const validatorRecord = `{
	"name": "db-01", "count": 3, "ratio": 0.5, "flag": true, "nothing": null,
	"list": [1, 2, 3], "object": {"k": "v"}, "digits": "42", "decimal": "1.5"
}`

// TestValidatorAcceptsConstructs verifies one passing expression for each accepted construct of the language
// specification. Each expression compiles and evaluates to its expected JSON result, so the construct is accepted
// by the type checker, the syntax tree validator, and the runtime.
func TestValidatorAcceptsConstructs(t *testing.T) {
	tests := []struct {
		name  string
		scope Scope
		text  string
		want  any
	}{
		{name: "null literal", text: "null", want: nil},
		{name: "bool literal", text: "false", want: false},
		{name: "int literal", text: "-7", want: json.Number("-7")},
		{name: "double literal", text: "2.5", want: json.Number("2.5")},
		{name: "string literal", text: "'s'", want: "s"},
		{name: "list literal", text: "[1, 'a']", want: []any{json.Number("1"), "a"}},
		{name: "map literal", text: "{'k': 1}", want: map[string]any{"k": json.Number("1")}},
		{name: "variable source", text: "source.name", want: "db-01"},
		{name: "variable item", scope: ScopeIteration, text: "item", want: "eth0"},
		{name: "member access dot", text: "source.object.k", want: "v"},
		{name: "member access brackets", text: "source['object']['k']", want: "v"},
		{name: "index access", text: "source.list[0]", want: json.Number("1")},
		{name: "presence test", text: "has(source.nothing)", want: true},
		{name: "addition", text: "source.count + 1", want: json.Number("4")},
		{name: "string concatenation", text: "source.name + '!'", want: "db-01!"},
		{name: "list concatenation", text: "[0] + source.list", want: []any{json.Number("0"), json.Number("1"), json.Number("2"), json.Number("3")}},
		{name: "subtraction", text: "source.count - 1", want: json.Number("2")},
		{name: "multiplication", text: "source.count * 2", want: json.Number("6")},
		{name: "division", text: "source.ratio / 2.0", want: json.Number("0.25")},
		{name: "modulo", text: "source.count % 2", want: json.Number("1")},
		{name: "negation", text: "-source.count", want: json.Number("-3")},
		{name: "equality", text: "source.count == 3", want: true},
		{name: "inequality", text: "source.count != 3", want: false},
		{name: "less", text: "source.count < 3.5", want: true},
		{name: "less or equal", text: "source.count <= 3", want: true},
		{name: "greater", text: "source.ratio > 0", want: true},
		{name: "greater or equal", text: "1 >= 1.5", want: false},
		{name: "logical and", text: "source.flag && true", want: true},
		{name: "logical or", text: "false || source.flag", want: true},
		{name: "logical not", text: "!source.flag", want: false},
		{name: "conditional", text: "source.flag ? 'yes' : 'no'", want: "yes"},
		{name: "membership list", text: "2 in source.list", want: true},
		{name: "membership map", text: "'k' in source.object", want: true},
		{name: "int from number", text: "int(source.ratio)", want: json.Number("0")},
		{name: "int from string", text: "int(source.digits)", want: json.Number("42")},
		{name: "double from number", text: "double(source.count)", want: json.Number("3")},
		{name: "double from string", text: "double(source.decimal)", want: json.Number("1.5")},
		{name: "size of string", text: "size(source.name)", want: json.Number("5")},
		{name: "size of list", text: "size(source.list)", want: json.Number("3")},
		{name: "size of map", text: "size(source.object)", want: json.Number("1")},
		{name: "startsWith", text: "source.name.startsWith('db')", want: true},
		{name: "endsWith", text: "source.name.endsWith('01')", want: true},
		{name: "contains", text: "source.name.contains('-')", want: true},
		{name: "matches", text: "source.name.matches('^db-[0-9]+$')", want: true},
		{name: "string", text: "string(source.count)", want: "3"},
		{name: "lowerAscii", text: "'DB'.lowerAscii()", want: "db"},
		{name: "upperAscii", text: "source.name.upperAscii()", want: "DB-01"},
		{name: "trim", text: "' a '.trim()", want: "a"},
		{name: "replace", text: "source.name.replace('-', '_')", want: "db_01"},
		{name: "split", text: "source.name.split('-')", want: []any{"db", "01"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Use the transformation scope unless the construct needs item.
			scope := tt.scope
			if scope == 0 {
				scope = ScopeTransformation
			}

			// Compile and evaluate the construct, and compare the JSON result.
			value, err := evalJSON(t, scope, tt.text, decode(t, validatorRecord), "eth0")
			require.NoError(t, err)
			assert.Equal(t, tt.want, value)
		})
	}
}

// TestValidatorRejectsConstructs verifies one failing expression for each construct outside the accepted subset.
// Each fails at compilation with kind expression and a position, whether cel-go or the syntax tree validator detects
// it, so no rejected construct can reach evaluation.
func TestValidatorRejectsConstructs(t *testing.T) {
	tests := []struct {
		name  string
		scope Scope
		text  string
	}{
		{name: "macro all", text: "source.list.all(x, x > 0)"},
		{name: "macro exists", text: "source.list.exists(x, x > 0)"},
		{name: "macro exists_one", text: "source.list.exists_one(x, x > 0)"},
		{name: "macro filter", text: "source.list.filter(x, x > 0)"},
		{name: "macro map", text: "source.list.map(x, x + 1)"},
		{name: "uint literal", text: "1u"},
		{name: "bytes literal", text: "b'abc'"},
		{name: "function timestamp", text: "timestamp('2026-01-01T00:00:00Z')"},
		{name: "function duration", text: "duration('1s')"},
		{name: "function bytes", text: "bytes('a')"},
		{name: "function uint", text: "uint(1)"},
		{name: "function bool", text: "bool('true')"},
		{name: "function type", text: "type(1)"},
		{name: "function dyn", text: "dyn(1)"},
		{name: "type identifier", text: "int"},
		{name: "null type identifier", text: "null_type"},
		{name: "undeclared identifier", text: "other"},
		{name: "item outside forEach", text: "item"},
		{name: "optional field", text: "source.?name"},
		{name: "optional function", text: "optional.of(1)"},
		{name: "size as member", text: "source.name.size()"},
		{name: "matches as global", text: "matches(source.name, 'db')"},
		{name: "matches with variable", text: "source.name.matches(source.pattern)"},
		{name: "matches with concatenation", text: "source.name.matches('d' + 'b')"},
		{name: "matches with call", text: "source.name.matches(string('db'))"},
		{name: "matches with invalid pattern", text: "source.name.matches('[')"},
		{name: "matches with non-RE2 syntax", text: "source.name.matches('(?=db)')"},
		{name: "trim with argument", text: "source.name.trim(' ')"},
		{name: "int as member", text: "source.count.int()"},
		{name: "unknown function", text: "now()"},
		{name: "message construction", text: "google.protobuf.Int64Value{value: 1}"},
		{name: "logical not of int", text: "!1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Use the transformation scope unless a test needs another one.
			scope := tt.scope
			if scope == 0 {
				scope = ScopeTransformation
			}

			// Compile and assert the rejection with a position inside the expression.
			exprErr := compileError(t, scope, tt.text)
			assert.Equal(t, KindExpression, exprErr.Kind)
			assert.Positive(t, exprErr.Line, "error %v must have a line", exprErr)
			assert.Positive(t, exprErr.Column, "error %v must have a column", exprErr)
		})
	}
}

// TestValidatorPositions verifies that the syntax tree validator reports the position of the rejected node, so a
// compile diagnostic points to the construct inside the expression text.
func TestValidatorPositions(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		line   int
		column int
		reason string
	}{
		{name: "uint literal", text: "[1, 2u]", line: 1, column: 5, reason: "uint"},
		{name: "bytes literal", text: "size(\n  b'a')", line: 2, column: 3, reason: "bytes"},
		{name: "matches argument", text: "'a'.matches(source.p)", line: 1, column: 19, reason: "string literal"},
		{name: "invalid pattern", text: "'a'.matches('(')", line: 1, column: 13, reason: "RE2"},
		{name: "member size", text: "'a'.size()", line: 1, column: 9, reason: "argument count"},
		{name: "type identifier", text: "1 == 1 && int == int", line: 1, column: 11, reason: "identifier"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Compile, and compare the position and the reason of the rejection.
			exprErr := compileError(t, ScopeCondition, tt.text)
			assert.Equal(t, KindExpression, exprErr.Kind)
			assert.Equal(t, tt.line, exprErr.Line)
			assert.Equal(t, tt.column, exprErr.Column)
			assert.Contains(t, exprErr.Message, tt.reason)
		})
	}
}

// TestValidatorRejectsUncheckedConstructs verifies the validator branches for syntax tree nodes that the type checker
// already rejects: comprehensions, message construction, and optional list and map entries. The test validates parsed
// syntax trees from a permissive cel-go environment directly, so the validator stays a complete second line of
// defense if a later cel-go release accepts such a node in the type checker.
func TestValidatorRejectsUncheckedConstructs(t *testing.T) {
	// Parse with the full standard library and optional syntax, so the parser produces every node kind.
	permissive, err := cel.NewEnv(cel.OptionalTypes())
	require.NoError(t, err)
	tests := []struct {
		name   string
		text   string
		reason string
	}{
		{name: "comprehension", text: "[1].all(x, x > 0)", reason: "comprehensions"},
		{name: "message construction", text: "Message{field: 1}", reason: "message construction"},
		{name: "optional list element", text: "[?source.a]", reason: "optional list"},
		{name: "optional map entry", text: "{?'k': source.a}", reason: "optional map"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse without type checking, then validate the syntax tree.
			parsed, issues := permissive.Parse(tt.text)
			require.NoError(t, issues.Err())
			exprErr := validate(parsed.NativeRep(), ScopeCondition)
			require.NotNil(t, exprErr)
			assert.Equal(t, KindExpression, exprErr.Kind)
			assert.Contains(t, exprErr.Message, tt.reason)
		})
	}
}

// TestNumericComparisonRules verifies the comparison rules of "Numbers in expressions" in the language specification,
// which follow the cel-go type checker. Ordering compares an int and a double by value. Equality and membership do so
// when an operand has the type dyn, and fail at compilation for literals of different static types. The test pins
// the rules, so a cel-go upgrade that changes them fails here.
func TestNumericComparisonRules(t *testing.T) {
	// Each accepted comparison evaluates to true against a record that writes count as an int and ratio as a double.
	for _, text := range []string{
		"1 < 1.5",
		"1.0 >= 1",
		"source.count == 1.0",
		"1.0 == source.count",
		"source.count == source.ratio",
		"source.count != 2.0",
		"source.count in [1.0, 2.0]",
		"source.ratio in [1, 2]",
		"1 in [1, 2.0]",
		"double(1) == 1.0",
	} {
		t.Run(text, func(t *testing.T) {
			result, err := mustCompile(t, ScopeCondition, text).EvalBool(decode(t, `{"count": 1, "ratio": 1.0}`), nil)
			require.NoError(t, err)
			assert.True(t, result)
		})
	}

	// Equality and membership of literals with different static types fail at compilation.
	for _, text := range []string{"1 == 1.0", "1 != 1.0", "1 in [1.0, 2.0]", "[1] == [1.0]", "{'k': 1} == {'k': 1.0}"} {
		t.Run(text, func(t *testing.T) {
			exprErr := compileError(t, ScopeCondition, text)
			assert.Equal(t, KindExpression, exprErr.Kind)
		})
	}
}

// TestValidatorDoesNotCheckResultType verifies that compilation accepts expressions of every result type. The
// language specification defines a non-boolean condition result as an evaluation failure, so the result type must
// not fail compilation.
func TestValidatorDoesNotCheckResultType(t *testing.T) {
	// Compile non-boolean expressions in the condition scope.
	for _, text := range []string{"1", "'abc'", "[1]", "{'a': 1}", "null"} {
		t.Run(text, func(t *testing.T) {
			program := mustCompile(t, ScopeCondition, text)

			// Evaluation, not compilation, reports the result type.
			_, err := program.EvalBool(decode(t, `{}`), nil)
			requireKind(t, err, KindResultType)
		})
	}

	// A type error that cel-go raises at checking still fails compilation.
	exprErr := compileError(t, ScopeCondition, "1 + 'a'")
	assert.Equal(t, KindExpression, exprErr.Kind)
}
