package expression

import (
	"fmt"
	"regexp"

	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
)

// callShape describes how an accepted function is called: as a global function or as a member function on a
// receiver, and with how many arguments, not counting the receiver.
type callShape struct {
	// member is true for a call in the form receiver.function(args).
	member bool

	// args is the number of arguments without the receiver.
	args int
}

// acceptedCall returns the call shape of the accepted function name, and false for every other function. The shapes
// follow the accepted constructs of the language specification: replace takes exactly two arguments and split
// exactly one, so the overloads with a count or a limit argument are rejected, and size, int, double, and string are
// global functions only.
func acceptedCall(name string) (callShape, bool) {
	switch name {
	case operators.LogicalNot, operators.Negate:
		return callShape{args: 1}, true
	case operators.LogicalAnd, operators.LogicalOr, operators.Equals, operators.NotEquals, operators.Less,
		operators.LessEquals, operators.Greater, operators.GreaterEquals, operators.Add, operators.Subtract,
		operators.Multiply, operators.Divide, operators.Modulo, operators.Index, operators.In:
		return callShape{args: 2}, true
	case operators.Conditional:
		return callShape{args: 3}, true
	case overloads.Size, overloads.TypeConvertInt, overloads.TypeConvertDouble, overloads.TypeConvertString:
		return callShape{args: 1}, true
	case overloads.StartsWith, overloads.EndsWith, overloads.Contains, overloads.Matches, "split":
		return callShape{member: true, args: 1}, true
	case "lowerAscii", "upperAscii", "trim":
		return callShape{member: true, args: 0}, true
	case "replace":
		return callShape{member: true, args: 2}, true
	default:
		return callShape{}, false
	}
}

// children returns the direct child nodes of e in source order. The key and value of a map entry and the value of a
// struct field are children of the map or struct node, so an entry does not count as a level of its own.
func children(e celast.Expr) []celast.Expr {
	switch e.Kind() {
	case celast.CallKind:
		call := e.AsCall()
		if call.IsMemberFunction() {
			return append([]celast.Expr{call.Target()}, call.Args()...)
		}
		return call.Args()
	case celast.SelectKind:
		return []celast.Expr{e.AsSelect().Operand()}
	case celast.ListKind:
		return e.AsList().Elements()
	case celast.MapKind:
		var result []celast.Expr
		for _, entry := range e.AsMap().Entries() {
			result = append(result, entry.AsMapEntry().Key(), entry.AsMapEntry().Value())
		}
		return result
	case celast.StructKind:
		var result []celast.Expr
		for _, field := range e.AsStruct().Fields() {
			result = append(result, field.AsStructField().Value())
		}
		return result
	case celast.ComprehensionKind:
		c := e.AsComprehension()
		return []celast.Expr{c.IterRange(), c.AccuInit(), c.LoopCondition(), c.LoopStep(), c.Result()}
	default:
		return nil
	}
}

// checkDepth returns an *[Error] of kind [KindLimit] when the syntax tree of parsed is deeper than maxDepth levels.
// The root node is level 1. The error points to the first node, in source order, that is one level too deep.
func checkDepth(parsed *celast.AST, maxDepth int) *Error {
	// Search the first node below the limit, and report no error when the tree stays within it.
	tooDeep := firstBelowDepth(parsed.Expr(), 1, maxDepth)
	if tooDeep == nil {
		return nil
	}
	message := fmt.Sprintf("expression syntax tree is deeper than the limit of %d levels", maxDepth)
	return errorAt(parsed.SourceInfo(), tooDeep.ID(), KindLimit, message)
}

// firstBelowDepth returns the first node in pre-order whose level is greater than maxDepth, where e is at level. It
// returns nil when no such node exists. The recursion depth is bounded by maxDepth plus one.
func firstBelowDepth(e celast.Expr, level, maxDepth int) celast.Expr {
	// Report the node itself when it is already too deep, and do not descend further.
	if level > maxDepth {
		return e
	}

	// Search the children in source order.
	for _, child := range children(e) {
		if found := firstBelowDepth(child, level+1, maxDepth); found != nil {
			return found
		}
	}
	return nil
}

// validator walks a checked syntax tree and reports the first construct that the language does not accept.
type validator struct {
	// info maps node identifiers to positions in the expression text.
	info *celast.SourceInfo

	// scope selects the variables that identifiers can reference.
	scope Scope
}

// validate returns an *[Error] of kind [KindExpression] for the first node of checked, in pre-order, that is not an
// accepted construct. It accepts the identifiers of the scope, the literals null, bool, int, double, and string, list
// and map literals, member access, presence tests, and calls of accepted functions in their accepted shape. The
// argument of matches must be a string literal that compiles as an RE2 regular expression.
func validate(checked *celast.AST, scope Scope) *Error {
	v := &validator{info: checked.SourceInfo(), scope: scope}
	return v.visit(checked.Expr())
}

// visit validates e and then its children in source order.
func (v *validator) visit(e celast.Expr) *Error {
	// Validate the node itself.
	if err := v.node(e); err != nil {
		return err
	}

	// Validate the children, and stop at the first failure.
	for _, child := range children(e) {
		if err := v.visit(child); err != nil {
			return err
		}
	}
	return nil
}

// node validates e without its children.
func (v *validator) node(e celast.Expr) *Error {
	switch e.Kind() {
	case celast.IdentKind:
		if name := e.AsIdent(); !v.scope.declares(name) {
			return v.fail(e, fmt.Sprintf("identifier %q is not accepted", name))
		}
	case celast.LiteralKind:
		return v.literal(e)
	case celast.SelectKind:
		return nil
	case celast.ListKind:
		if len(e.AsList().OptionalIndices()) > 0 {
			return v.fail(e, "optional list elements are not accepted")
		}
	case celast.MapKind:
		for _, entry := range e.AsMap().Entries() {
			if entry.AsMapEntry().IsOptional() {
				return v.fail(e, "optional map entries are not accepted")
			}
		}
	case celast.CallKind:
		return v.call(e)
	case celast.StructKind:
		return v.fail(e, "message construction is not accepted")
	case celast.ComprehensionKind:
		return v.fail(e, "comprehensions are not accepted")
	default:
		return v.fail(e, "expression node is not accepted")
	}
	return nil
}

// literal validates a literal node. It rejects uint and bytes literals.
func (v *validator) literal(e celast.Expr) *Error {
	switch e.AsLiteral().(type) {
	case types.Null, types.Bool, types.Int, types.Double, types.String:
		return nil
	case types.Uint:
		return v.fail(e, "uint literals are not accepted")
	case types.Bytes:
		return v.fail(e, "bytes literals are not accepted")
	default:
		return v.fail(e, "literal type is not accepted")
	}
}

// call validates a call node against the accepted functions and their call shapes, and validates the pattern of
// matches.
func (v *validator) call(e celast.Expr) *Error {
	// Look up the function and compare the call with its accepted shape.
	call := e.AsCall()
	name := call.FunctionName()
	shape, ok := acceptedCall(name)
	if !ok {
		return v.fail(e, fmt.Sprintf("function %q is not accepted", name))
	}
	if call.IsMemberFunction() != shape.member || len(call.Args()) != shape.args {
		return v.fail(e, fmt.Sprintf("function %q is not accepted with this receiver and argument count", name))
	}

	// Require a valid regular expression literal as the argument of matches, so no pattern depends on data.
	if name == overloads.Matches {
		pattern := call.Args()[0]
		text, isString := literalString(pattern)
		if !isString {
			return v.fail(pattern, "argument of matches must be a string literal")
		}
		if _, err := regexp.Compile(text); err != nil {
			return v.fail(pattern, "argument of matches is not a valid RE2 regular expression")
		}
	}
	return nil
}

// literalString returns the value of e when e is a string literal.
func literalString(e celast.Expr) (string, bool) {
	if e.Kind() != celast.LiteralKind {
		return "", false
	}
	s, ok := e.AsLiteral().(types.String)
	return string(s), ok
}

// fail returns an *[Error] of kind [KindExpression] with message at the position of e.
func (v *validator) fail(e celast.Expr, message string) *Error {
	return errorAt(v.info, e.ID(), KindExpression, message)
}
