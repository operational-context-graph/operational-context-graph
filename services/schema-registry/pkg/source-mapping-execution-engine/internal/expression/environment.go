package expression

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/ext"
	"cel.dev/cel-go/interpreter"
)

// Variable names of the evaluation context. Expressions refer to the source record and the current item with them.
const (
	// VariableSource is the CEL variable that holds the source record.
	VariableSource = "source"

	// VariableItem is the CEL variable that holds the current item of a program with forEach.
	VariableItem = "item"
)

// minParserRecursionLimit is the recursion limit of the cel-go parser when it is not raised. It equals the cel-go
// default, so the parser stays at least as permissive as an environment without the option.
const minParserRecursionLimit = 250

// parserRecursionFactor is the number of parser recursion levels that the environment allows for each level of
// syntax tree depth. The cel-go parser can recurse more than once for one syntax tree level, for example for a
// parenthesized operand. The headroom lets the syntax tree validator, not the parser, report the depth limit.
const parserRecursionFactor = 4

// maxDepthLimit is the largest depth limit that [NewEnvironment] accepts. It keeps the parser recursion limit, which
// is parserRecursionFactor times the depth limit plus one, inside the int range. The engine applies a much lower
// ceiling of its own.
const maxDepthLimit = math.MaxInt/parserRecursionFactor - 1

// Scope selects the variables that an expression can reference. Each scope has its own CEL environment.
type Scope int

// Expression scopes. A condition program and a transformation program without forEach see only the source record. A
// transformation program with forEach also sees the current item.
const (
	// ScopeCondition is the scope of a condition program. It declares the variable source.
	ScopeCondition Scope = iota + 1

	// ScopeTransformation is the scope of the expressions of a transformation program without forEach. It declares
	// the variable source.
	ScopeTransformation

	// ScopeIteration is the scope of the expressions of a transformation program with forEach. It declares the
	// variables source and item.
	ScopeIteration
)

// String returns the lower-case name of the scope, for test output.
func (s Scope) String() string {
	switch s {
	case ScopeCondition:
		return "condition"
	case ScopeTransformation:
		return "transformation"
	case ScopeIteration:
		return "iteration"
	default:
		return fmt.Sprintf("scope(%d)", int(s))
	}
}

// valid reports whether s is one of the defined scopes.
func (s Scope) valid() bool {
	return s == ScopeCondition || s == ScopeTransformation || s == ScopeIteration
}

// declares reports whether expressions in scope s can reference the variable name.
func (s Scope) declares(name string) bool {
	return name == VariableSource || (name == VariableItem && s == ScopeIteration)
}

// Environment is an immutable CEL environment for one [Scope]. It compiles expression text into a [Program] that
// is fully prepared for evaluation. An Environment is safe for concurrent use.
type Environment struct {
	// env is the cel-go environment with the restricted standard library, the accepted string functions, the
	// variables of the scope, and the JSON value adapter.
	env *cel.Env

	// scope is the scope that the environment declares variables for.
	scope Scope

	// maxDepth is the largest accepted syntax tree depth of one expression. The root node is level 1.
	maxDepth int
}

// NewEnvironment returns the CEL environment for scope. It accepts expressions whose syntax tree is at most maxDepth
// levels deep, counting the root node as level 1.
//
// The environment is built with [cel.NewCustomEnv], so it contains only the accepted subset of the CEL standard
// library: the operators, size, int, double, the string predicates, and string with its int, bool, and string
// overloads. It adds the declarations of lowerAscii, upperAscii, trim, replace, and split from the cel-go strings
// extension, and no other extension function. The only macro is 'has'. Both variables have the type dyn.
//
// NewEnvironment returns an error when scope is not defined, when maxDepth is less than 1 or so large that the parser
// recursion limit would overflow int, or when cel-go rejects the configuration.
func NewEnvironment(scope Scope, maxDepth int) (*Environment, error) {
	// Validate the arguments, so a programming error in the caller fails construction instead of compilation.
	if !scope.valid() {
		return nil, fmt.Errorf("expression scope %d is not defined", int(scope))
	}
	if maxDepth < 1 || maxDepth > maxDepthLimit {
		return nil, fmt.Errorf("expression depth limit must be from 1 to %d, got %d", maxDepthLimit, maxDepth)
	}

	// Read the declarations of the accepted string functions from the cel-go strings extension.
	stringDecls, err := stringFunctionDecls()
	if err != nil {
		return nil, err
	}

	// Assemble the options. The parser limits leave the depth check to the validator, and the size limits stay
	// with the compiler, which bounds the program size itself.
	opts := []cel.EnvOption{
		cel.StdLib(cel.StdLibSubset(standardLibrarySubset())),
		cel.FunctionDecls(stringDecls...),
		cel.CrossTypeNumericComparisons(true),
		cel.CustomTypeAdapter(jsonAdapter{}),
		cel.Variable(VariableSource, cel.DynType),
		cel.ParserRecursionLimit(max(minParserRecursionLimit, parserRecursionFactor*(maxDepth+1))),
		cel.ParserExpressionSizeLimit(-1),
		cel.ExpressionNodeLimit(-1),
	}
	if scope == ScopeIteration {
		opts = append(opts, cel.Variable(VariableItem, cel.DynType))
	}

	// Build the environment without the full standard library, so the subset above is the only library.
	celEnv, err := cel.NewCustomEnv(opts...)
	if err != nil {
		return nil, fmt.Errorf("build CEL environment for scope %s: %w", scope, err)
	}
	return &Environment{env: celEnv, scope: scope, maxDepth: maxDepth}, nil
}

// standardLibrarySubset returns the accepted subset of the CEL standard library. It includes the has macro and the
// functions that implement the accepted operators and functions. The function string keeps only the overloads for
// int, bool, and string, so string(1.5) fails at compilation and string of a double fails at evaluation.
func standardLibrarySubset() *env.LibrarySubset {
	// List the functions without overload restrictions: the operators, size, the numeric conversions, and the
	// string predicates.
	names := []string{
		operators.Conditional, operators.LogicalAnd, operators.LogicalOr, operators.LogicalNot,
		operators.Equals, operators.NotEquals, operators.Less, operators.LessEquals, operators.Greater,
		operators.GreaterEquals, operators.Add, operators.Subtract, operators.Multiply, operators.Divide,
		operators.Modulo, operators.Negate, operators.Index, operators.In,
		overloads.Size, overloads.TypeConvertInt, overloads.TypeConvertDouble,
		overloads.StartsWith, overloads.EndsWith, overloads.Contains, overloads.Matches,
	}
	functions := make([]*env.Function, 0, len(names)+1)
	for _, name := range names {
		functions = append(functions, &env.Function{Name: name})
	}

	// Restrict string to the overloads that the language specification accepts.
	functions = append(functions, &env.Function{
		Name: overloads.TypeConvertString,
		Overloads: []*env.Overload{
			{ID: overloads.IntToString},
			{ID: overloads.BoolToString},
			{ID: overloads.StringToString},
		},
	})
	return &env.LibrarySubset{IncludeMacros: []string{operators.Has}, IncludeFunctions: functions}
}

// stringFunctionNames returns the names of the accepted functions of the cel-go strings extension.
func stringFunctionNames() []string {
	return []string{"lowerAscii", "upperAscii", "trim", "replace", "split"}
}

// stringFunctionDecls returns the declarations of the accepted string functions. It builds a temporary environment
// with [ext.Strings] and copies only these declarations, so the other extension functions stay undeclared. The
// declarations include the overloads with a count or limit argument; the syntax tree validator rejects calls of them.
func stringFunctionDecls() ([]*decls.FunctionDecl, error) {
	// Build the temporary environment that declares the whole strings extension.
	stringsEnv, err := cel.NewCustomEnv(ext.Strings())
	if err != nil {
		return nil, fmt.Errorf("build CEL strings extension environment: %w", err)
	}

	// Copy the accepted declarations, and fail when the extension no longer declares one of them.
	functions := stringsEnv.Functions()
	names := stringFunctionNames()
	result := make([]*decls.FunctionDecl, 0, len(names))
	for _, name := range names {
		fn, found := functions[name]
		if !found {
			return nil, fmt.Errorf("CEL strings extension does not declare %s", name)
		}
		result = append(result, fn)
	}
	return result, nil
}

// Scope returns the scope that the environment declares variables for.
func (e *Environment) Scope() Scope {
	return e.scope
}

// MaxDepth returns the largest accepted syntax tree depth of one expression.
func (e *Environment) MaxDepth() int {
	return e.maxDepth
}

// Compile parses, type-checks, and validates text, and prepares it for evaluation. The result is immutable and safe
// for concurrent evaluation. Each matches pattern is compiled once here, so evaluation never compiles a regular
// expression.
//
// Compile does not check the result type of the expression. The language specification defines a non-boolean
// condition result as an evaluation failure, so [Program.EvalBool] reports it.
//
// On failure, Compile returns an *[Error] of kind [KindLimit] for an expression that is deeper than the limit, and of
// kind [KindExpression] for every other failure. The error has the line and column of the first problem.
func (e *Environment) Compile(text string) (*Program, error) {
	// Parse the text. The macro expansion of has happens here.
	parsed, issues := e.env.Parse(text)
	if issues.Err() != nil {
		return nil, issuesError(issues, true)
	}

	// Check the depth before type checking, so a too deep expression always reports the limit.
	if err := checkDepth(parsed.NativeRep(), e.maxDepth); err != nil {
		return nil, err
	}

	// Type-check the expression against the declared variables and functions.
	checked, issues := e.env.Check(parsed)
	if issues.Err() != nil {
		return nil, issuesError(issues, false)
	}

	// Validate the accepted constructs on the checked syntax tree.
	native := checked.NativeRep()
	if err := validate(native, e.scope); err != nil {
		return nil, err
	}

	// Plan the program and compile the constant matches patterns once.
	program, err := e.env.Program(checked, cel.OptimizeRegex(interpreter.MatchesRegexOptimization))
	if err != nil {
		return nil, &Error{Kind: KindExpression, Message: "expression cannot be prepared for evaluation"}
	}
	return &Program{
		program:  program,
		info:     native.SourceInfo(),
		accesses: analyzeAccesses(native.Expr()),
		scope:    e.scope,
	}, nil
}

// issuesError converts the first cel-go issue to an *[Error]. It sorts the issues by position, so the reported issue
// does not depend on the order in which cel-go found them. When fromParser is true, an issue about the parser
// recursion limit becomes [KindLimit], because only a very deeply nested expression reaches that limit.
func issuesError(issues *cel.Issues, fromParser bool) *Error {
	// Select the first issue by line, column, and message.
	errs := slices.Clone(issues.Errors())
	if len(errs) == 0 {
		return &Error{Kind: KindExpression, Message: "expression is invalid"}
	}
	slices.SortStableFunc(errs, func(a, b *common.Error) int {
		if c := a.Location.Line() - b.Location.Line(); c != 0 {
			return c
		}
		if c := a.Location.Column() - b.Location.Column(); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
	first := errs[0]

	// Classify the issue and keep the message, which cel-go writes about the expression text, not about data.
	result := &Error{Kind: KindExpression, Message: first.Message}
	if fromParser && strings.Contains(first.Message, "recursion") {
		result.Kind = KindLimit
		result.Message = "expression is nested too deeply"
	}

	// Convert the cel-go position, which has a 0-based column, to a 1-based position.
	if line := first.Location.Line(); line > 0 {
		result.Line = line
		result.Column = first.Location.Column() + 1
	}
	return result
}

// positionOf returns the 1-based line and column of the syntax tree node id. It returns zeros when the source
// information has no position for the node.
func positionOf(info *celast.SourceInfo, id int64) (line, column int) {
	if info == nil {
		return 0, 0
	}
	location := info.GetStartLocation(id)
	if location.Line() <= 0 {
		return 0, 0
	}
	return location.Line(), location.Column() + 1
}

// errorAt returns an *[Error] of kind with message at the position of the syntax tree node id.
func errorAt(info *celast.SourceInfo, id int64, kind ErrorKind, message string) *Error {
	line, column := positionOf(info, id)
	return &Error{Kind: kind, Line: line, Column: column, Message: message}
}
