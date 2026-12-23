package expression

import (
	"errors"
	"slices"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/interpreter"
)

// Program is a compiled, validated, and planned expression. It is immutable and safe for concurrent evaluation:
// each call creates its own activation, and the lazy JSON adapters only read the decoded values.
type Program struct {
	// program is the planned cel-go program. The cel-go documentation states that it is safe for concurrent use.
	program cel.Program

	// info maps syntax tree node identifiers to positions in the expression text, for runtime error positions.
	info *celast.SourceInfo

	// accesses are the access chains of the expression for lineage.
	accesses []Access

	// scope is the scope that the program was compiled for. It decides whether evaluation binds item.
	scope Scope
}

// Accesses returns the access chains of the expression in the order of their first appearance. It returns a new
// slice on each call, so callers can keep or change it.
func (p *Program) Accesses() []Access {
	return slices.Clone(p.accesses)
}

// EvalBool evaluates the expression against source and, for an iteration program, item, and returns its boolean
// result. Both values are decoded JSON values that the call only reads.
//
// EvalBool returns an *[Error] of kind [KindResultType] when the result is not a boolean, of kind [KindNumber] when
// the expression reads a number that cannot be converted, and of kind [KindExpression] for every other CEL error.
// Errors that CEL ignores in && and || do not fail the call.
func (p *Program) EvalBool(source, item any) (bool, error) {
	// Evaluate the expression, and report a CEL error as the result of the call.
	value, err := p.eval(source, item)
	if err != nil {
		return false, err
	}

	// Require a boolean, as the language specification defines for conditions and when expressions.
	result, ok := value.(types.Bool)
	if !ok {
		return false, &Error{Kind: KindResultType, Message: "expression result is not a boolean"}
	}
	return bool(result), nil
}

// EvalJSON evaluates the expression against source and, for an iteration program, item, and converts its result to
// a JSON value. The result uses map[string]any, []any, string, bool, nil, and [json.Number], and it never shares
// memory with source or item. Both inputs are decoded JSON values that the call only reads.
//
// EvalJSON returns an *[Error] of kind [KindResultType] when the result is not a JSON value, of kind [KindNumber]
// when the expression reads or returns a number that cannot be converted, and of kind [KindExpression] for every
// other CEL error.
func (p *Program) EvalJSON(source, item any) (any, error) {
	// Evaluate the expression, and report a CEL error as the result of the call.
	value, err := p.eval(source, item)
	if err != nil {
		return nil, err
	}

	// Convert the CEL value to a new JSON value. A nil *Error must not become a non-nil error interface.
	result, convErr := toJSON(value)
	if convErr != nil {
		return nil, convErr
	}
	return result, nil
}

// eval runs the program with a new activation and returns the CEL result. It converts a CEL error to an *[Error]
// with the position of the node that raised it, when cel-go reports that node.
func (p *Program) eval(source, item any) (ref.Val, error) {
	// Bind the variables of the scope. The adapter wraps objects and arrays lazily, so nothing is converted yet.
	act := &activation{source: jsonAdapter{}.NativeToValue(source)}
	if p.scope == ScopeIteration {
		act.item = jsonAdapter{}.NativeToValue(item)
		act.hasItem = true
	}

	// Evaluate, and convert a CEL error or an internal cel-go failure to an engine error.
	value, _, err := p.program.Eval(act)
	if err != nil {
		result := celError(err)
		if celErr, ok := errors.AsType[*types.Err](err); ok {
			result.Line, result.Column = positionOf(p.info, celErr.NodeID())
		}
		return nil, result
	}
	return value, nil
}

// activation binds the variables of one evaluation. It belongs to one call, so concurrent calls never share it.
type activation struct {
	// source is the CEL value of the source record.
	source ref.Val

	// item is the CEL value of the current item. It is meaningful only when hasItem is true.
	item ref.Val

	// hasItem is true when the program is an iteration program and item is bound.
	hasItem bool
}

// ResolveName returns the value of the variable name, and false for every name that the activation does not bind.
func (a *activation) ResolveName(name string) (any, bool) {
	switch {
	case name == VariableSource:
		return a.source, true
	case name == VariableItem && a.hasItem:
		return a.item, true
	default:
		return nil, false
	}
}

// Parent returns nil, because an activation has no parent.
func (a *activation) Parent() interpreter.Activation {
	return nil
}
