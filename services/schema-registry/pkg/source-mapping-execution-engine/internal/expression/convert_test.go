package expression

import (
	"encoding/json"
	"testing"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/selector"
)

// TestResultConversion verifies that CEL results convert to JSON values as the result table of the language
// specification defines. Doubles use the RFC 8785 number format, so an integral double has no fraction and negative
// zero becomes 0, and lists and maps convert element by element.
func TestResultConversion(t *testing.T) {
	tests := []struct {
		name string
		text string
		want any
	}{
		{name: "bool", text: "true", want: true},
		{name: "int", text: "-42", want: json.Number("-42")},
		{name: "integral double", text: "30.0", want: json.Number("30")},
		{name: "negative zero", text: "-0.0", want: json.Number("0")},
		{name: "computed negative zero", text: "0.0 * -1.0", want: json.Number("0")},
		{name: "fraction", text: "0.1 + 0.2", want: json.Number("0.30000000000000004")},
		{name: "large double", text: "1e21", want: json.Number("1e+21")},
		{name: "small double", text: "1e-7", want: json.Number("1e-7")},
		{name: "string", text: "'s'", want: "s"},
		{name: "null", text: "null", want: nil},
		{name: "empty list", text: "[]", want: []any{}},
		{name: "empty map", text: "{}", want: map[string]any{}},
		{name: "nested lists", text: "[[1, [2.5, []]], ['a']]", want: []any{
			[]any{json.Number("1"), []any{json.Number("2.5"), []any{}}},
			[]any{"a"},
		}},
		{name: "nested maps", text: "{'a': {'b': [true, null]}}", want: map[string]any{
			"a": map[string]any{"b": []any{true, nil}},
		}},
		{name: "appendix A temperature", text: "(double(source.f) - 32.0) * 5.0 / 9.0", want: json.Number("30")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate the expression and compare the converted result.
			value, err := evalJSON(t, ScopeTransformation, tt.text, decode(t, `{"f": 86}`), nil)
			require.NoError(t, err)
			assert.Equal(t, tt.want, value)
		})
	}
}

// TestResultConversionFailures verifies that results which are not JSON values fail with kind result-type: NaN,
// infinities, and maps with keys that are not strings, also when they are nested inside a list or a map.
func TestResultConversionFailures(t *testing.T) {
	for _, text := range []string{
		"0.0 / 0.0",
		"1.0 / 0.0",
		"-1.0 / 0.0",
		"[1, 1.0 / 0.0]",
		"{'a': 0.0 / 0.0}",
		"{1: 'a'}",
		"{true: 'a'}",
		"{'a': 1, 2: 'b'}",
		"[{'a': {1: 2}}]",
	} {
		t.Run(text, func(t *testing.T) {
			// Evaluate and expect a result-type failure without a value.
			value, err := evalJSON(t, ScopeTransformation, text, decode(t, `{}`), nil)
			requireKind(t, err, KindResultType)
			assert.Nil(t, value)
		})
	}
}

// TestResultConversionOtherTypes verifies that CEL values of types that no JSON value maps to fail with kind
// result-type. The accepted constructs cannot produce them, so the test converts them directly.
func TestResultConversionOtherTypes(t *testing.T) {
	for _, value := range []ref.Val{types.Uint(1), types.Bytes("a"), types.IntType} {
		t.Run(value.Type().TypeName(), func(t *testing.T) {
			// Convert the value and expect a result-type failure.
			result, err := toJSON(value)
			require.NotNil(t, err)
			assert.Equal(t, KindResultType, err.Kind)
			assert.Nil(t, result)
		})
	}
}

// adapterResultRecord is the source record of the adapter result tests. Its numbers use forms that differ from the
// RFC 8785 output, so the tests can tell a converted number from an original token.
const adapterResultRecord = `{
	"obj": {"a": 1.10, "b": 1e3, "c": [7]},
	"bad": {"ok": 1, "nested": [[99999999999999999999]]}
}`

// TestAdapterResultConversion verifies that a map or list that an expression returns from the source record converts
// element by element. Each number goes through the CEL number conversion and then through the result conversion, so
// the original token is not kept: 1.10 becomes 1.1 and 1e3 becomes 1000. A selector keeps the original tokens.
func TestAdapterResultConversion(t *testing.T) {
	record := decode(t, adapterResultRecord)

	// An expression that returns the object converts every number.
	value, err := evalJSON(t, ScopeTransformation, "source.obj", record, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"a": json.Number("1.1"),
		"b": json.Number("1000"),
		"c": []any{json.Number("7")},
	}, value)

	// A selector of the same value keeps the original number tokens.
	sel, err := selector.Parse("$.obj")
	require.NoError(t, err)
	selected := sel.Select(record)
	require.Len(t, selected, 1)
	assert.Equal(t, map[string]any{
		"a": json.Number("1.10"),
		"b": json.Number("1e3"),
		"c": []any{json.Number("7")},
	}, selected[0].Value)
}

// TestAdapterResultUnconvertibleNumber verifies that returning a map or list fails with kind number when it contains
// a number that cannot be converted, although the expression does not read the number itself. The language
// specification converts the numbers of a returned map or list.
func TestAdapterResultUnconvertibleNumber(t *testing.T) {
	for _, text := range []string{"source.bad", "source.bad.nested", "[source.bad]", "{'x': source.bad}"} {
		t.Run(text, func(t *testing.T) {
			// Return a value that contains the unconvertible number.
			value, err := evalJSON(t, ScopeTransformation, text, decode(t, adapterResultRecord), nil)
			exprErr := requireKindError(t, err, KindNumber)
			assert.Nil(t, value)
			assert.NotContains(t, exprErr.Message, "99999999999999999999")
		})
	}
}

// TestResultDoesNotShareMemory verifies that a converted result never shares memory with the source record. Changing
// every container of the result must leave the record and a second evaluation unchanged, because one record serves
// many concurrent evaluations.
func TestResultDoesNotShareMemory(t *testing.T) {
	record := decode(t, `{"obj": {"list": [1, {"k": "v"}]}}`)
	program := mustCompile(t, ScopeTransformation, "source.obj")

	// Evaluate once and change every container of the result.
	first, err := program.EvalJSON(record, nil)
	require.NoError(t, err)
	object := first.(map[string]any)
	list := object["list"].([]any)
	list[1].(map[string]any)["k"] = "changed"
	list[0] = "changed"
	object["added"] = true

	// The record and a second evaluation still hold the original values.
	assert.Equal(t, decode(t, `{"obj": {"list": [1, {"k": "v"}]}}`), record)
	second, err := program.EvalJSON(record, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"list": []any{json.Number("1"), map[string]any{"k": "v"}}}, second)
}

// TestResultConversionDeterministicFailure verifies that a map with several failing values reports the same failure on
// every evaluation. Map entries convert in ascending key order, so the failure does not depend on Go map iteration
// order. The entry "a" is a NaN and fails before the entry "b", which holds an unconvertible number.
func TestResultConversionDeterministicFailure(t *testing.T) {
	program := mustCompile(t, ScopeTransformation, "{'b': source.bad, 'a': 0.0 / 0.0}")
	record := decode(t, adapterResultRecord)
	for range 50 {
		_, err := program.EvalJSON(record, nil)
		requireKind(t, err, KindResultType)
	}
}

// TestEvalBoolResults verifies boolean evaluation of conditions: true and false results, non-boolean results with kind
// result-type, CEL errors with kind expression, and the errors that CEL ignores in && and ||.
func TestEvalBoolResults(t *testing.T) {
	tests := []struct {
		text string
		want bool
		kind ErrorKind
	}{
		{text: "has(source.asset.serial_no) && source.asset.serial_no != ''", want: true},
		{text: "source.asset.serial_no == ''", want: false},
		{text: "source.asset.serial_no", kind: KindResultType},
		{text: "null", kind: KindResultType},
		{text: "source.asset.missing == 'x'", kind: KindExpression},
		{text: "source.missing.b == 1 && false", want: false},
		{text: "false && source.missing.b == 1", want: false},
		{text: "true || source.missing.b == 1", want: true},
		{text: "source.missing.b == 1 || true", want: true},
		{text: "source.missing.b == 1 && true", kind: KindExpression},
		{text: "has(source.missing) && has(source.missing.b)", want: false},
		{text: "has(source.asset) ? source.asset.serial_no == 'SN-42' : source.missing", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			// Evaluate the condition against the Appendix A record.
			result, err := mustCompile(t, ScopeCondition, tt.text).EvalBool(
				decode(t, `{"asset": {"serial_no": "SN-42"}}`), nil)

			// Assert the result or the failure kind. A failure never returns true.
			if tt.kind != 0 {
				requireKind(t, err, tt.kind)
				assert.False(t, result)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, result)
		})
	}
}

// TestRuntimeErrorPosition verifies that a CEL runtime error carries the position of the node that raised it when
// cel-go reports one. The message never contains the source value.
func TestRuntimeErrorPosition(t *testing.T) {
	// Divide by a source value of zero on the second line.
	program := mustCompile(t, ScopeTransformation, "1 +\n  10 / source.zero")
	_, err := program.EvalJSON(decode(t, `{"zero": 0, "secret": "secret-token-value"}`), nil)
	exprErr := requireKindError(t, err, KindExpression)
	assert.Equal(t, 2, exprErr.Line)
	assert.Positive(t, exprErr.Column)
	assert.NotContains(t, exprErr.Error(), "secret-token-value")
}

// TestRuntimeErrorMessages verifies the engine-authored message of each class of CEL runtime error, whether cel-go or
// an adapter raises it. The record holds a secret key name and string, so the test also shows that no message
// contains source values. The test pins the cel-go error texts, so a cel-go upgrade that changes them fails here.
func TestRuntimeErrorMessages(t *testing.T) {
	const record = `{"n": 1, "zero": 0, "max": 9223372036854775807, "s": "secret-token-value",
		"obj": {"k": 1}, "list": [1, 2]}`
	tests := []struct {
		text string
		want string
	}{
		{text: "source.missing", want: "expression reads a member or map key that does not exist"},
		{text: "source.obj[source.s]", want: "expression reads a member or map key that does not exist"},
		{text: "source.list[source.n + 5]", want: "expression reads a list index that is out of range"},
		{text: "source.list[source.s]", want: "expression indexes a value with an index of an unsupported type or value"},
		{text: "source.list[0.5]", want: "expression indexes a value with an index of an unsupported type or value"},
		{text: "source.n / source.zero", want: "expression divides by zero"},
		{text: "source.n % source.zero", want: "expression computes a modulus by zero"},
		{text: "source.max + 1", want: "expression result is outside the int range"},
		{text: "int(source.s)", want: "expression converts a value that the target type cannot represent"},
		{text: "source.n + source.s", want: "expression applies an operator or function to values of unsupported types"},
		{text: "size(source.n)", want: "expression applies an operator or function to values of unsupported types"},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			// Evaluate an expression that raises the error class.
			_, err := evalJSON(t, ScopeTransformation, tt.text, decode(t, record), nil)

			// Expect the message of the class, without any source value.
			exprErr := requireKindError(t, err, KindExpression)
			assert.Equal(t, tt.want, exprErr.Message)
			assert.NotContains(t, exprErr.Error(), "secret-token-value")
		})
	}
}

// TestRuntimeMessageClassifiesAdapterErrors verifies that the errors of the lazy adapters classify like the cel-go
// errors for the same failure, and that an unknown error gets the generic message.
func TestRuntimeMessageClassifiesAdapterErrors(t *testing.T) {
	// Raise each adapter error directly, because cel-go resolves most member and index reads before the adapter.
	object := &jsonObject{members: map[string]any{}}
	array := &jsonArray{elements: []any{"x"}}
	tests := []struct {
		name  string
		value ref.Val
		want  string
	}{
		{name: "missing key", value: object.Get(types.String("k")), want: "expression reads a member or map key that does not exist"},
		{name: "index out of range", value: array.Get(types.Int(1)), want: "expression reads a list index that is out of range"},
		{name: "fractional index", value: array.Get(types.Double(0.5)), want: "expression indexes a value with an index of an unsupported type or value"},
		{name: "index type", value: array.Get(types.String("0")), want: "expression indexes a value with an index of an unsupported type or value"},
		{name: "type conversion", value: object.ConvertToType(types.StringType), want: "expression converts a value that the target type cannot represent"},
		{name: "unknown error", value: types.NewErr("some other failure"), want: "expression raised a CEL error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Classify the CEL error that the adapter returned.
			celErr, ok := tt.value.(*types.Err)
			require.True(t, ok, "the adapter must return a CEL error")
			assert.Equal(t, tt.want, runtimeMessage(celErr))
		})
	}
}
