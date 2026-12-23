package expression

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// errNumber is the cause of every CEL error that a failed JSON number conversion raises. The cel-go error type
// matches causes by their text, so the text is unique to this package.
var errNumber = errors.New("source mapping JSON number cannot be converted to a CEL int or double")

// jsonAdapter converts decoded JSON values to CEL values when an expression reads them. Objects and arrays become
// lazy adapters over the decoded tree, so a value is converted only when an expression reads it. The adapter is
// stateless and safe for concurrent use.
type jsonAdapter struct{}

// NativeToValue converts value to a CEL value. It maps map[string]any to a lazy CEL map, []any to a lazy CEL list,
// and [json.Number] to an int or a double. A number that cannot be converted becomes a CEL error that wraps
// errNumber. CEL values pass through unchanged, and every other Go value uses the cel-go default conversion.
func (a jsonAdapter) NativeToValue(value any) ref.Val {
	switch v := value.(type) {
	case map[string]any:
		return &jsonObject{members: v}
	case []any:
		return &jsonArray{elements: v}
	case json.Number:
		return numberValue(v)
	case string:
		return types.String(v)
	case bool:
		return types.Bool(v)
	case nil:
		return types.NullValue
	case ref.Val:
		return v
	default:
		return types.DefaultTypeAdapter.NativeToValue(value)
	}
}

// numberValue converts a JSON number token to a CEL value, as the language specification defines. A token without
// a fraction and without an exponent becomes an int, and every other token becomes a double. A token outside the
// int64 range, or too large for a double, becomes a new CEL error that wraps errNumber. A token too small for a
// double becomes zero, because only magnitudes that are too large fail.
func numberValue(number json.Number) ref.Val {
	// Convert integer tokens exactly. The decoder already validated the syntax, so only a range error remains.
	text := string(number)
	if !strings.ContainsAny(text, ".eE") {
		value, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return types.WrapErr(errNumber)
		}
		return types.Int(value)
	}

	// Convert every other token to the nearest double. ParseFloat fails only for magnitudes beyond the double range.
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return types.WrapErr(errNumber)
	}
	return types.Double(value)
}

// jsonObject is a lazy CEL map over a decoded JSON object. It converts a member value only when an expression reads
// it, and it never changes or caches anything in the decoded tree, so one object can serve concurrent evaluations.
type jsonObject struct {
	// members is the decoded JSON object. It is shared with the source record and MUST NOT be modified.
	members map[string]any
}

// sortedNames returns the member names in ascending order on a new slice, so iteration and equality are deterministic
// and the shared map is never reordered or changed.
func (o *jsonObject) sortedNames() []string {
	names := make([]string, 0, len(o.members))
	for name := range o.members {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// ConvertToNative reports that the object cannot be converted to a Go value. The engine converts results through
// the CEL traits instead, so no accepted construct needs a native conversion.
func (o *jsonObject) ConvertToNative(reflect.Type) (any, error) {
	return nil, errors.New("JSON object cannot be converted to a native value")
}

// ConvertToType returns the object for the map type, the map type for the type type, and a CEL error otherwise.
func (o *jsonObject) ConvertToType(typeValue ref.Type) ref.Val {
	switch typeValue {
	case types.MapType:
		return o
	case types.TypeType:
		return types.MapType
	default:
		return types.NewErr("type conversion error")
	}
}

// Equal implements CEL map equality. Two maps are equal when they have the same keys and equal values. It reads the
// values in ascending key order and returns the first CEL error, for example of a number that cannot be converted,
// instead of a boolean.
func (o *jsonObject) Equal(other ref.Val) ref.Val {
	// Compare the shape first. Maps of different sizes are unequal without reading any value.
	otherMap, ok := other.(traits.Mapper)
	if !ok || otherMap.Size() != types.Int(len(o.members)) {
		return types.False
	}

	// Compare the values in a deterministic order, so the outcome never depends on map iteration order.
	for _, name := range o.sortedNames() {
		otherValue, found := otherMap.Find(types.String(name))
		if !found {
			return types.False
		}
		value := jsonAdapter{}.NativeToValue(o.members[name])
		if types.IsError(value) {
			return value
		}
		if types.IsError(otherValue) {
			return otherValue
		}
		if equal := types.Equal(value, otherValue); equal != types.True {
			return equal
		}
	}
	return types.True
}

// Type returns the CEL map type.
func (o *jsonObject) Type() ref.Type {
	return types.MapType
}

// Value returns the decoded JSON object. Callers MUST NOT modify it.
func (o *jsonObject) Value() any {
	return o.members
}

// Contains reports whether the object has the member key. It does not read the member value, so a number that cannot
// be converted does not fail the test.
func (o *jsonObject) Contains(key ref.Val) ref.Val {
	name, ok := key.(types.String)
	if !ok {
		return types.False
	}
	_, found := o.members[string(name)]
	return types.Bool(found)
}

// Get returns the converted value of the member key, or a CEL error when the object has no such member. The error
// text starts as the cel-go text for a missing key, so both classify alike.
func (o *jsonObject) Get(key ref.Val) ref.Val {
	value, found := o.Find(key)
	if !found {
		return types.NewErr("no such key")
	}
	return value
}

// Find returns the converted value of the member key and true, or nil and false when key is not a string or the
// object has no such member. The value is a CEL error when it is a number that cannot be converted.
func (o *jsonObject) Find(key ref.Val) (ref.Val, bool) {
	name, ok := key.(types.String)
	if !ok {
		return nil, false
	}
	value, found := o.members[string(name)]
	if !found {
		return nil, false
	}
	return jsonAdapter{}.NativeToValue(value), true
}

// FindStringKey returns the decoded value of the member name and true, or nil and false when the object has no such
// member. The value is not converted. The cel-go attribute resolution of v0.33.5 prefers this method for constant
// member names. For a presence test, such as has(source.a), it therefore checks only the member name and never reads
// the value, so a number that cannot be converted does not fail the test. For a member access, the cel-go resolution
// converts the returned value with the environment adapter when the expression reads it.
func (o *jsonObject) FindStringKey(name string) (any, bool) {
	value, found := o.members[name]
	return value, found
}

// Iterator returns an iterator over the member names in ascending order.
func (o *jsonObject) Iterator() traits.Iterator {
	return types.NewStringList(jsonAdapter{}, o.sortedNames()).Iterator()
}

// Size returns the number of members.
func (o *jsonObject) Size() ref.Val {
	return types.Int(len(o.members))
}

// jsonArray is a lazy CEL list over a decoded JSON array. It converts an element only when an expression reads it,
// and it never changes or caches anything in the decoded tree, so one array can serve concurrent evaluations.
//
// The elements are decoded JSON values or CEL values. CEL values appear only in a list that concatenation creates.
type jsonArray struct {
	// elements is the decoded JSON array. It is shared with the source record and MUST NOT be modified.
	elements []any
}

// element returns the converted element at index i, which MUST be in range.
func (l *jsonArray) element(i int) ref.Val {
	return jsonAdapter{}.NativeToValue(l.elements[i])
}

// ConvertToNative reports that the array cannot be converted to a Go value. The engine converts results through
// the CEL traits instead, so no accepted construct needs a native conversion.
func (l *jsonArray) ConvertToNative(reflect.Type) (any, error) {
	return nil, errors.New("JSON array cannot be converted to a native value")
}

// ConvertToType returns the array for the list type, the list type for the type type, and a CEL error otherwise.
func (l *jsonArray) ConvertToType(typeValue ref.Type) ref.Val {
	switch typeValue {
	case types.ListType:
		return l
	case types.TypeType:
		return types.ListType
	default:
		return types.NewErr("type conversion error")
	}
}

// Equal implements CEL list equality. Two lists are equal when they have the same size and equal elements in the same
// order. It reads the elements in index order and returns the first CEL error, for example of a number that cannot be
// converted, instead of a boolean.
func (l *jsonArray) Equal(other ref.Val) ref.Val {
	// Compare the shape first. Lists of different sizes are unequal without reading any element.
	otherList, ok := other.(traits.Lister)
	if !ok || otherList.Size() != types.Int(len(l.elements)) {
		return types.False
	}

	// Compare the elements in index order.
	for i := range l.elements {
		value := l.element(i)
		if types.IsError(value) {
			return value
		}
		otherValue := otherList.Get(types.Int(i))
		if types.IsError(otherValue) {
			return otherValue
		}
		if equal := types.Equal(value, otherValue); equal != types.True {
			return equal
		}
	}
	return types.True
}

// Type returns the CEL list type.
func (l *jsonArray) Type() ref.Type {
	return types.ListType
}

// Value returns the elements. Callers MUST NOT modify them.
func (l *jsonArray) Value() any {
	return l.elements
}

// Add concatenates the array and another list into a new lazy list. It copies only the element references into a new
// slice, so the decoded tree is never changed and no element is converted.
func (l *jsonArray) Add(other ref.Val) ref.Val {
	// Accept only lists, as CEL list concatenation does.
	otherList, ok := other.(traits.Lister)
	if !ok {
		return types.MaybeNoSuchOverloadErr(other)
	}

	// Copy the references of both lists. Elements of another adapter stay unconverted, and elements of other lists
	// are CEL values already.
	size, ok := otherList.Size().(types.Int)
	if !ok {
		return types.MaybeNoSuchOverloadErr(otherList.Size())
	}
	elements := make([]any, 0, len(l.elements)+int(size))
	elements = append(elements, l.elements...)
	if otherArray, isArray := otherList.(*jsonArray); isArray {
		elements = append(elements, otherArray.elements...)
	} else {
		for i := range int(size) {
			elements = append(elements, otherList.Get(types.Int(i)))
		}
	}
	return &jsonArray{elements: elements}
}

// Contains reports whether an element equals value. It reads the elements in index order and returns a CEL error when
// an element that it reads cannot be converted or cannot be compared.
func (l *jsonArray) Contains(value ref.Val) ref.Val {
	for i := range l.elements {
		element := l.element(i)
		if types.IsError(element) {
			return element
		}
		equal := types.Equal(element, value)
		if equal == types.True || types.IsError(equal) {
			return equal
		}
	}
	return types.False
}

// Get returns the converted element at index. It accepts an int index, and a double index with an integral value, as
// CEL does. It returns a CEL error for any other index and for an index out of range. The error texts start as the
// cel-go texts for list indexes, so both classify alike.
func (l *jsonArray) Get(index ref.Val) ref.Val {
	// Convert the index to an int, following the CEL rules for list indexes.
	var i int64
	switch v := index.(type) {
	case types.Int:
		i = int64(v)
	case types.Double:
		i = int64(v)
		if types.Double(i) != v {
			return types.NewErr("unsupported index value")
		}
	default:
		return types.NewErr("unsupported index type")
	}

	// Reject indexes outside the array.
	if i < 0 || i >= int64(len(l.elements)) {
		return types.NewErr("index out of bounds")
	}
	return l.element(int(i))
}

// Iterator returns an iterator over the elements in index order.
func (l *jsonArray) Iterator() traits.Iterator {
	return &arrayIterator{array: l}
}

// Size returns the number of elements.
func (l *jsonArray) Size() ref.Val {
	return types.Int(len(l.elements))
}

// arrayIterator iterates over the elements of a [jsonArray] in index order. Each iterator belongs to one evaluation,
// so its position is not shared.
type arrayIterator struct {
	// array is the list that the iterator visits.
	array *jsonArray

	// next is the index of the next element.
	next int
}

// ConvertToNative reports that an iterator cannot be converted to a Go value.
func (it *arrayIterator) ConvertToNative(reflect.Type) (any, error) {
	return nil, errors.New("iterator cannot be converted to a native value")
}

// ConvertToType returns a CEL error, because an iterator cannot be converted to another type.
func (it *arrayIterator) ConvertToType(ref.Type) ref.Val {
	return types.NewErr("type conversion error")
}

// Equal returns a CEL error, because iterators cannot be compared.
func (it *arrayIterator) Equal(ref.Val) ref.Val {
	return types.NoSuchOverloadErr()
}

// Type returns the CEL iterator type.
func (it *arrayIterator) Type() ref.Type {
	return types.IteratorType
}

// Value returns nil, because an iterator has no value of its own.
func (it *arrayIterator) Value() any {
	return nil
}

// HasNext reports whether an element remains.
func (it *arrayIterator) HasNext() ref.Val {
	return types.Bool(it.next < len(it.array.elements))
}

// Next returns the next converted element and advances the iterator. It returns nil when no element remains.
func (it *arrayIterator) Next() ref.Val {
	if it.next >= len(it.array.elements) {
		return nil
	}
	value := it.array.element(it.next)
	it.next++
	return value
}
