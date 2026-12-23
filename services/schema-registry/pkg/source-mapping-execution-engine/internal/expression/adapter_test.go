package expression

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// adapterRecord is the source record for the adapter tests. It holds nested objects and arrays, a null member, mixed
// number forms, and numbers that cannot be converted to CEL.
const adapterRecord = `{
	"asset": {"serial_no": "SN-42", "nothing": null, "count": 2},
	"list": [1, 2.0, "x", {"k": "v"}, [true]],
	"obj": {"a": 1, "b": "two"},
	"empty_obj": {}, "empty_list": [],
	"big": 1e400, "huge": 99999999999999999999,
	"big_list": [1, 1e400], "big_obj": {"a": 1, "z": 1e400}
}`

// TestAdapterOperations verifies that the lazy JSON adapters support has, member access, indexing, size, in, and
// equality against literal maps and lists in both operand orders. These operations are the only ways that the
// accepted constructs read JSON objects and arrays.
func TestAdapterOperations(t *testing.T) {
	tests := []struct {
		name string
		text string
		want any
	}{
		{name: "has present member", text: "has(source.asset.serial_no)", want: true},
		{name: "has null member", text: "has(source.asset.nothing)", want: true},
		{name: "has absent member", text: "has(source.asset.missing)", want: false},
		{name: "has on empty object", text: "has(source.empty_obj.a)", want: false},
		{name: "has does not read the value", text: "has(source.big) && has(source.big_obj.z)", want: true},
		{name: "member access", text: "source.asset.serial_no", want: "SN-42"},
		{name: "member access by string index", text: "source['asset']['serial_no']", want: "SN-42"},
		{name: "member access of null", text: "source.asset.nothing", want: nil},
		{name: "member access of object", text: "source.obj", want: map[string]any{"a": jsonInt(1), "b": "two"}},
		{name: "index int", text: "source.list[0]", want: jsonInt(1)},
		{name: "index double integral", text: "source.list[2.0]", want: "x"},
		{name: "index nested object", text: "source.list[3].k", want: "v"},
		{name: "index nested array", text: "source.list[4][0]", want: true},
		{name: "index dynamic", text: "source.list[source.asset.count]", want: "x"},
		{name: "size of object", text: "size(source.obj)", want: jsonInt(2)},
		{name: "size of array", text: "size(source.list)", want: jsonInt(5)},
		{name: "size of empty object", text: "size(source.empty_obj)", want: jsonInt(0)},
		{name: "size of empty array", text: "size(source.empty_list)", want: jsonInt(0)},
		{name: "size does not read values", text: "size(source.big_list) + size(source.big_obj)", want: jsonInt(4)},
		{name: "in object keys", text: "'serial_no' in source.asset", want: true},
		{name: "in object keys absent", text: "'missing' in source.asset", want: false},
		{name: "in object non-string key", text: "1 in source.obj", want: false},
		{name: "in object does not read values", text: "'z' in source.big_obj", want: true},
		{name: "in array", text: "'x' in source.list", want: true},
		{name: "in array heterogeneous number", text: "2 in source.list", want: true},
		{name: "in array absent", text: "'y' in source.list", want: false},
		{name: "in empty array", text: "1 in source.empty_list", want: false},
		{name: "equal adapter map and literal", text: "source.obj == {'a': 1, 'b': 'two'}", want: true},
		{name: "equal literal map and adapter", text: "{'b': 'two', 'a': 1.0} == source.obj", want: true},
		{name: "equal map different value", text: "source.obj == {'a': 2, 'b': 'two'}", want: false},
		{name: "equal map different key", text: "source.obj == {'a': 1, 'c': 'two'}", want: false},
		{name: "equal map different size", text: "source.obj == {'a': 1}", want: false},
		{name: "equal map and list", text: "source.obj == [1]", want: false},
		{name: "not equal map", text: "source.obj != {'a': 1, 'b': 'two'}", want: false},
		{name: "equal empty map", text: "source.empty_obj == {}", want: true},
		{name: "equal adapter list and literal", text: "source.list == [1, 2, 'x', {'k': 'v'}, [true]]", want: true},
		{name: "equal literal list and adapter", text: "[1.0, 2, 'x', {'k': 'v'}, [true]] == source.list", want: true},
		{name: "equal list different element", text: "source.list == [1, 2, 'y', {'k': 'v'}, [true]]", want: false},
		{name: "equal list different order", text: "source.list[4] + [false] == [false, true]", want: false},
		{name: "equal list different size", text: "source.list == [1]", want: false},
		{name: "equal list and string", text: "source.list == 'x'", want: false},
		{name: "equal empty list", text: "source.empty_list == []", want: true},
		{name: "equal two adapters", text: "source.obj == source.obj && source.list == source.list", want: true},
		{name: "concatenate adapter and literal", text: "source.list[4] + [false]", want: []any{true, false}},
		{name: "concatenate literal and adapter", text: "[false] + source.list[4]", want: []any{false, true}},
		{name: "concatenate two adapters", text: "source.list[4] + source.list[4]", want: []any{true, true}},
		{name: "concatenate does not read values", text: "size(source.big_list + source.big_list)", want: jsonInt(4)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate against a freshly decoded record and compare the JSON result.
			value, err := evalJSON(t, ScopeTransformation, tt.text, decode(t, adapterRecord), nil)
			require.NoError(t, err)
			assert.Equal(t, tt.want, value)
		})
	}
}

// TestAdapterFailures verifies the CEL errors that the adapters raise: an absent member, an index out of range or of
// a wrong type, and an operation that reads a number that cannot be converted. Each error fails evaluation, and a
// number failure has kind number.
func TestAdapterFailures(t *testing.T) {
	tests := []struct {
		name string
		text string
		kind ErrorKind
	}{
		{name: "absent member", text: "source.asset.missing", kind: KindExpression},
		{name: "absent member by index", text: "source.asset['missing']", kind: KindExpression},
		{name: "non-string member index", text: "source.obj[1]", kind: KindExpression},
		{name: "index out of range", text: "source.list[5]", kind: KindExpression},
		{name: "negative index", text: "source.list[-1]", kind: KindExpression},
		{name: "fractional index", text: "source.list[0.5]", kind: KindExpression},
		{name: "string index on array", text: "source.list['0']", kind: KindExpression},
		{name: "member of array", text: "source.list.k", kind: KindExpression},
		{name: "concatenate with non-list", text: "source.list + source.obj", kind: KindExpression},
		{name: "read unconvertible member", text: "source.big", kind: KindNumber},
		{name: "in reads unconvertible element", text: "5 in source.big_list", kind: KindNumber},
		{name: "equality reads unconvertible element", text: "source.big_list == [1, 2]", kind: KindNumber},
		{name: "equality reads unconvertible member", text: "source.big_obj == {'a': 1, 'z': 2}", kind: KindNumber},
		{name: "equality with unconvertible right operand", text: "source.obj == {'a': source.big, 'b': 'two'}", kind: KindNumber},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Evaluate and expect the failure kind without a result.
			value, err := evalJSON(t, ScopeTransformation, tt.text, decode(t, adapterRecord), nil)
			requireKind(t, err, tt.kind)
			assert.Nil(t, value)
		})
	}
}

// TestNumberConversionBoundaries verifies that a JSON number token converts to an int when it has no fraction and
// no exponent and fits in 64 bits, and to a double otherwise. A token outside the int64 range or too large for a
// double fails with kind number when an expression reads it.
func TestNumberConversionBoundaries(t *testing.T) {
	tests := []struct {
		number string
		want   any
		kind   ErrorKind
	}{
		{number: "9223372036854775807", want: jsonInt(math.MaxInt64)},
		{number: "-9223372036854775808", want: jsonInt(math.MinInt64)},
		{number: "9223372036854775808", kind: KindNumber},
		{number: "-9223372036854775809", kind: KindNumber},
		{number: "99999999999999999999", kind: KindNumber},
		{number: "1e400", kind: KindNumber},
		{number: "-1e400", kind: KindNumber},
		{number: "1.7976931348623157e308", want: json.Number("1.7976931348623157e+308")},
		{number: "1e-400", want: json.Number("0")},
		{number: "9223372036854775808.0", want: json.Number("9223372036854776000")},
		{number: "-0", want: jsonInt(0)},
		{number: "1E2", want: json.Number("100")},
		{number: "1.10", want: json.Number("1.1")},
	}
	program := mustCompile(t, ScopeTransformation, "source.n")
	for _, tt := range tests {
		t.Run(tt.number, func(t *testing.T) {
			// Read the number through an expression.
			value, err := program.EvalJSON(decode(t, `{"n": `+tt.number+`}`), nil)

			// Assert either the converted value or the number failure.
			if tt.kind != 0 {
				exprErr := requireKindError(t, err, tt.kind)
				assert.NotContains(t, exprErr.Message, tt.number, "the message must not contain the source value")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, value)
		})
	}
}

// TestNumberConversionTypes verifies the CEL type that each token form converts to, because CEL arithmetic does not
// mix int and double. An integer token is an int, and a token with a fraction or exponent is a double.
func TestNumberConversionTypes(t *testing.T) {
	tests := []struct {
		token string
		want  ref.Val
	}{
		{token: "42", want: types.Int(42)},
		{token: "-0", want: types.Int(0)},
		{token: "42.0", want: types.Double(42)},
		{token: "4.2e1", want: types.Double(42)},
		{token: "42E0", want: types.Double(42)},
	}
	for _, tt := range tests {
		t.Run(tt.token, func(t *testing.T) {
			// Convert the token and compare the CEL value, including its type.
			assert.Equal(t, tt.want, numberValue(json.Number(tt.token)))
		})
	}

	// CEL arithmetic does not convert between int and double, so int + double fails at evaluation.
	_, err := evalJSON(t, ScopeTransformation, "source.a + 1.0", decode(t, `{"a": 1}`), nil)
	requireKind(t, err, KindExpression)
}

// TestUnreadNumbersDoNotFail verifies that numbers outside the CEL range fail only when an expression reads them. The
// language specification forbids failure for a number that no expression reads, so presence tests, membership tests
// on keys, size, and reads of other members must succeed.
func TestUnreadNumbersDoNotFail(t *testing.T) {
	record := decode(t, `{"a": 1, "big": 1e400, "huge": 99999999999999999999, "nested": {"big": [1e400]}}`)
	for _, text := range []string{
		"source.a == 1",
		"has(source.big) && has(source.huge)",
		"'big' in source && 'huge' in source",
		"size(source) == 4 && size(source.nested.big) == 1",
		"has(source.nested.big)",
		"!(source.big == 1 && false)",
		"true || source.huge == 1",
		"has(source.a) ? true : source.big == 1",
	} {
		t.Run(text, func(t *testing.T) {
			// Evaluate the condition, which never reads an unconvertible number.
			result, err := mustCompile(t, ScopeCondition, text).EvalBool(record, nil)
			require.NoError(t, err)
			assert.True(t, result)
		})
	}
}

// TestAdapterValueMethods verifies the ref.Val methods of the adapters that the accepted constructs do not reach:
// type conversion, native conversion, the raw value, and the iterator protocol. cel-go can call them, so they must
// behave consistently and never panic or change the decoded tree.
func TestAdapterValueMethods(t *testing.T) {
	// Wrap a decoded object and array with the adapter.
	members := map[string]any{"b": json.Number("2"), "a": json.Number("1")}
	elements := []any{json.Number("1"), "x"}
	object := jsonAdapter{}.NativeToValue(members).(*jsonObject)
	array := jsonAdapter{}.NativeToValue(elements).(*jsonArray)

	// The adapters report the CEL map and list types and convert only to their own type or to the type type.
	assert.Equal(t, types.MapType, object.Type())
	assert.Equal(t, types.ListType, array.Type())
	assert.Same(t, object, object.ConvertToType(types.MapType))
	assert.Same(t, array, array.ConvertToType(types.ListType))
	assert.Equal(t, types.MapType, object.ConvertToType(types.TypeType))
	assert.Equal(t, types.ListType, array.ConvertToType(types.TypeType))
	assert.True(t, types.IsError(object.ConvertToType(types.StringType)))
	assert.True(t, types.IsError(array.ConvertToType(types.StringType)))

	// Native conversion is not supported, and the raw value is the decoded value itself.
	_, err := object.ConvertToNative(reflect.TypeFor[map[string]any]())
	require.Error(t, err)
	_, err = array.ConvertToNative(reflect.TypeFor[[]any]())
	require.Error(t, err)
	assert.Equal(t, members, object.Value())
	assert.Equal(t, elements, array.Value())

	// Lookups with a non-string key find nothing, and a missing key is a CEL error.
	found, ok := object.Find(types.Int(1))
	assert.False(t, ok)
	assert.Nil(t, found)
	assert.Equal(t, types.False, object.Contains(types.Int(1)))
	assert.True(t, types.IsError(object.Get(types.String("missing"))))
	raw, ok := object.FindStringKey("a")
	assert.True(t, ok)
	assert.Equal(t, json.Number("1"), raw)

	// The object iterator visits the member names in ascending order.
	var names []ref.Val
	for it := object.Iterator(); it.HasNext() == types.True; {
		names = append(names, it.Next())
	}
	assert.Equal(t, []ref.Val{types.String("a"), types.String("b")}, names)

	// The array iterator visits the converted elements in order and then stops.
	it := array.Iterator()
	assert.Equal(t, types.IteratorType, it.Type())
	assert.Nil(t, it.Value())
	assert.True(t, types.IsError(it.Equal(it)))
	assert.True(t, types.IsError(it.ConvertToType(types.ListType)))
	_, err = it.ConvertToNative(reflect.TypeFor[any]())
	require.Error(t, err)
	assert.Equal(t, types.Int(1), it.Next())
	assert.Equal(t, types.True, it.HasNext())
	assert.Equal(t, types.String("x"), it.Next())
	assert.Equal(t, types.False, it.HasNext())
	assert.Nil(t, it.Next())

	// Adding a value that is not a list fails with a CEL error instead of panicking.
	assert.True(t, types.IsError(array.Add(types.Int(1))))

	// An integral double indexes the array as an int does, and any other index is a CEL error. cel-go checks list
	// indexes before it calls Get, so only a direct call reaches these branches.
	assert.Equal(t, types.String("x"), array.Get(types.Double(1)))
	assert.True(t, types.IsError(array.Get(types.Double(0.5))))
	assert.True(t, types.IsError(array.Get(types.String("0"))))
	assert.True(t, types.IsError(array.Get(types.Int(2))))

	// The decoded values are unchanged after every call.
	assert.Equal(t, map[string]any{"b": json.Number("2"), "a": json.Number("1")}, members)
	assert.Equal(t, []any{json.Number("1"), "x"}, elements)
}

// TestAdapterConvertsGoValues verifies the conversion of decoded scalar values and the fallback for other Go values.
// The decoder produces only these types, and CEL values pass through unchanged.
func TestAdapterConvertsGoValues(t *testing.T) {
	// Use the stateless adapter that the environments install.
	adapter := jsonAdapter{}

	// Decoded scalars convert to their CEL values.
	assert.Equal(t, types.String("s"), adapter.NativeToValue("s"))
	assert.Equal(t, types.True, adapter.NativeToValue(true))
	assert.Equal(t, types.NullValue, adapter.NativeToValue(nil))

	// CEL values pass through, and other Go values use the cel-go default conversion.
	assert.Equal(t, types.Int(7), adapter.NativeToValue(types.Int(7)))
	assert.Equal(t, types.Int(7), adapter.NativeToValue(int64(7)))
}
