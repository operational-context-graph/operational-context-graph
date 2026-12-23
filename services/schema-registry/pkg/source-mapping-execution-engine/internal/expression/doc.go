// Package expression compiles and evaluates the CEL expressions of the source mapping language.
//
// [NewEnvironment] builds one immutable CEL environment per [Scope]: condition programs and transformation programs
// without forEach see the variable source, and transformation programs with forEach also see item. Both variables have
// the CEL type dyn. Each environment contains only the accepted CEL subset of the language specification. It is built
// with cel.NewCustomEnv and a subset of the CEL standard library, plus the string functions lowerAscii, upperAscii,
// trim, replace, and split, which come from the strings extension of cel-go. The only macro is 'has'.
//
// [Environment.Compile] parses, type-checks, and validates an expression once and returns an immutable [Program]. A
// syntax tree validator enforces the accepted constructs on the parsed syntax tree, not on the text: the identifiers of
// the scope, the accepted literals, functions, and call shapes, a string literal argument of matches that compiles as
// an RE2 regular expression, and the depth limit. The root node of a syntax tree is level 1.
//
// [Program.EvalBool] and [Program.EvalJSON] evaluate a program against decoded JSON values. Objects and arrays enter
// CEL through lazy adapters, so a JSON number is converted to an int or a double only when the expression reads it or
// returns the map or list that contains it. The adapters only read the decoded values and never cache conversions in
// them, so one decoded record can serve concurrent evaluations. [Program.EvalJSON] converts the CEL result back to a
// JSON value, and it writes doubles in the number format of RFC 8785.
//
// [Program.Accesses] reports the access chains of an expression for lineage, as the language specification defines.
//
// Every failure is an *[Error] with an [ErrorKind] and, when known, a line and column. Messages of runtime failures
// are engine-authored and never contain source record values.
//
// The equality operators of a CEL map or list literal are implemented by cel-go. When such a literal is the left
// operand of == or != and the right operand holds a JSON number that cannot be converted, the comparison treats the
// operands as unequal instead of failing. The lazy adapters report the number failure when they are the left operand.
package expression
