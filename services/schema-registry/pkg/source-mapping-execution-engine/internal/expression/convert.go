package expression

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"github.com/gowebpki/jcs"
)

// toJSON converts a CEL result to the record representation: map[string]any, []any, string, bool, nil, and
// [json.Number]. It follows the result table of the language specification. An int is written in base 10. A double
// must be finite and is written as the shortest decimal of RFC 8785, section 3.2.2.3, so negative zero becomes 0.
//
// Lists and maps convert element by element, including the lazy adapters over the source record. A number inside an
// adapter therefore goes through the number conversion and then through this conversion, and its original token is
// not kept. Map entries convert in ascending key order, so the first failure does not depend on map iteration order.
//
// toJSON returns an *[Error] of kind [KindNumber] for a number that cannot be converted, of kind [KindResultType]
// for a non-finite double, a map key that is not a string, or a value of another CEL type, and of kind
// [KindExpression] for any other CEL error inside the value. The result never shares memory with the source record.
func toJSON(value ref.Val) (any, *Error) {
	switch v := value.(type) {
	case types.Bool:
		return bool(v), nil
	case types.Int:
		return json.Number(strconv.FormatInt(int64(v), 10)), nil
	case types.Double:
		return doubleToJSON(float64(v))
	case types.String:
		return string(v), nil
	case types.Null:
		return nil, nil
	case *types.Err:
		return nil, celError(v)
	case traits.Mapper:
		return mapToJSON(v)
	case traits.Lister:
		return listToJSON(v)
	default:
		return nil, &Error{Kind: KindResultType, Message: "expression result is not a JSON value"}
	}
}

// doubleToJSON converts a finite double to a JSON number. It fails with [KindResultType] for NaN and infinities.
func doubleToJSON(value float64) (any, *Error) {
	// Reject the values that JSON cannot represent.
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, &Error{Kind: KindResultType, Message: "expression result is a double that is not finite"}
	}

	// Write the shortest decimal that identifies the double. The formatter fails only for non-finite values.
	text, err := jcs.NumberToJSON(value)
	if err != nil {
		return nil, &Error{Kind: KindResultType, Message: "expression result is a double that is not finite"}
	}
	return json.Number(text), nil
}

// mapToJSON converts a CEL map to a new JSON object. Every key must be a string.
func mapToJSON(m traits.Mapper) (any, *Error) {
	// Collect the keys first, so a non-string key fails before any value is read.
	var names []string
	it := m.Iterator()
	for it.HasNext() == types.True {
		key, ok := it.Next().(types.String)
		if !ok {
			return nil, &Error{
				Kind:    KindResultType,
				Message: "expression result is a map with a key that is not a string",
			}
		}
		names = append(names, string(key))
	}

	// Convert the values in ascending key order into a new object.
	slices.Sort(names)
	result := make(map[string]any, len(names))
	for _, name := range names {
		value, err := toJSON(m.Get(types.String(name)))
		if err != nil {
			return nil, err
		}
		result[name] = value
	}
	return result, nil
}

// listToJSON converts a CEL list to a new JSON array, element by element in index order.
func listToJSON(l traits.Lister) (any, *Error) {
	// Read the size, which every CEL list reports as an int.
	size, ok := l.Size().(types.Int)
	if !ok {
		return nil, &Error{Kind: KindResultType, Message: "expression result is a list without a size"}
	}

	// Convert each element into a new array.
	result := make([]any, 0, int(size))
	for i := range int(size) {
		value, err := toJSON(l.Get(types.Int(i)))
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}

// celError converts a CEL runtime error to an *[Error]. A failed number conversion becomes [KindNumber], and every
// other CEL error becomes [KindExpression] with the message of [runtimeMessage]. The message is engine-authored,
// because the text of a CEL runtime error can contain source record values.
func celError(err error) *Error {
	if errors.Is(err, errNumber) {
		return &Error{
			Kind:    KindNumber,
			Message: "expression reads a JSON number that cannot be converted to a CEL int or double",
		}
	}
	return &Error{Kind: KindExpression, Message: runtimeMessage(err)}
}

// runtimeMessage returns the engine-authored message for a CEL runtime error. It classifies the error by the fixed
// start of its text, because cel-go v0.33.5 exports no sentinel errors for these failures, and its error type matches
// causes by text as well. The adapters raise the same texts as cel-go. The text after the fixed start can contain
// source record values, such as a missing key, so it never reaches the message. An unknown error gets a generic
// message.
func runtimeMessage(err error) string {
	text := err.Error()
	switch {
	case strings.HasPrefix(text, "no such key"):
		return "expression reads a member or map key that does not exist"
	case strings.HasPrefix(text, "index out of bounds"):
		return "expression reads a list index that is out of range"
	case strings.HasPrefix(text, "unsupported index"):
		return "expression indexes a value with an index of an unsupported type or value"
	case strings.HasPrefix(text, "division by zero"):
		return "expression divides by zero"
	case strings.HasPrefix(text, "modulus by zero"):
		return "expression computes a modulus by zero"
	case strings.HasPrefix(text, "integer overflow"):
		return "expression result is outside the int range"
	case strings.HasPrefix(text, "type conversion error"):
		return "expression converts a value that the target type cannot represent"
	case strings.HasPrefix(text, "no such overload"):
		return "expression applies an operator or function to values of unsupported types"
	default:
		return "expression raised a CEL error"
	}
}
