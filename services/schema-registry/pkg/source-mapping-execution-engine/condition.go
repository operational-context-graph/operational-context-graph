package sourcemappingexecutionengine

import (
	"bytes"
	"context"
	"fmt"
	"unicode/utf8"

	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

// byteOrderMark is the UTF-8 encoding of U+FEFF. The text rules of the language specification forbid it at the start
// of a program.
const byteOrderMark = "\ufeff"

// CompileCondition compiles the CEL text of a condition program for the engine selection e of its source mapping
// descriptor. The expression can read the variable source. It cannot reference item.
//
// CompileCondition does not check the result type of the expression, because the language specification defines a
// non-boolean result as an evaluation failure. The returned program keeps no reference to program.
//
// On failure, CompileCondition returns a nil program and a *[Diagnostic]: category invalid-argument for a nil
// context or a compiler not built by [NewCompiler], canceled for an ended context, unsupported for the engine
// selection, malformed for empty text, invalid UTF-8, or a byte order mark, limit for a program above
// [Limits.MaxProgramBytes] or an expression above [Limits.MaxExpressionDepth], and expression for every other
// expression failure. Expression diagnostics carry the line and column inside the condition text.
func (c *Compiler) CompileCondition(ctx context.Context, e sourcemapping.Engine, program []byte) (
	*ConditionProgram, error,
) {
	// Check the compiler, the context, and the engine selection.
	if _, d := c.beginCompile(ctx, e); d != nil {
		return nil, d
	}

	// Check the text rules in the same order as transformation programs: empty input, size, and encoding.
	if len(program) == 0 {
		return nil, &Diagnostic{Category: CategoryMalformed, Message: "program is empty"}
	}
	if len(program) > c.limits.MaxProgramBytes {
		return nil, programSizeDiagnostic(c.limits.MaxProgramBytes)
	}
	if !utf8.Valid(program) {
		return nil, &Diagnostic{Category: CategoryMalformed, Message: "program is not valid UTF-8"}
	}
	if bytes.HasPrefix(program, []byte(byteOrderMark)) {
		return nil, &Diagnostic{Category: CategoryMalformed, Message: "program starts with a byte order mark"}
	}

	// Compile the expression in the condition scope. The string conversion copies the bytes, so the program keeps no
	// reference to the caller's slice.
	compiled, err := c.conditionEnv.Compile(string(program))
	if err != nil {
		return nil, c.expressionDiagnostic(err, "")
	}
	return &ConditionProgram{
		expression:       compiled,
		languageVersion:  e.LanguageVersion,
		executionProfile: e.ExecutionProfile,
	}, nil
}

// programSizeDiagnostic returns the diagnostic of category limit for a program above the size limit maxBytes.
func programSizeDiagnostic(maxBytes int) *Diagnostic {
	return &Diagnostic{
		Category: CategoryLimit,
		Message:  fmt.Sprintf("program size exceeds the limit MaxProgramBytes of %d bytes", maxBytes),
	}
}
