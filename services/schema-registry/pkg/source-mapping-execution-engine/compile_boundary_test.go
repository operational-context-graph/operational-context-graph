package sourcemappingexecutionengine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nestedList returns a CEL list literal whose syntax tree is exactly depth levels deep, counting the root node as level
// 1. Each list adds one level above the innermost int literal.
func nestedList(depth int) string {
	return strings.Repeat("[", depth-1) + "1" + strings.Repeat("]", depth-1)
}

// padTo returns text followed by spaces, so the result is exactly size bytes long. Trailing whitespace is valid in
// both program kinds, so padding changes only the size.
func padTo(t *testing.T, text string, size int) string {
	t.Helper()
	require.LessOrEqual(t, len(text), size)
	return text + strings.Repeat(" ", size-len(text))
}

// TestCompileProgramSizeBoundary verifies the scenarios "Program exactly at the limit", "Program one unit above the
// limit", and "Raised limit" for the program size of both program kinds. A program at the limit compiles, a program one
// byte above fails with category limit and names MaxProgramBytes, and a raised limit accepts a program of 300,000 bytes.
func TestCompileProgramSizeBoundary(t *testing.T) {
	transformation := singleRuleProgram(`{"target": "/a", "value": 1}`)
	condition := "true"
	raised := DefaultLimits()
	raised.MaxProgramBytes = 2 * 262144

	for _, limit := range []int{262144, raised.MaxProgramBytes} {
		limits := DefaultLimits()
		limits.MaxProgramBytes = limit
		c := newTestCompiler(t, WithLimits(limits))

		// Both program kinds compile at the limit.
		_, err := compileTransformation(c, padTo(t, transformation, limit))
		require.NoError(t, err)
		_, err = compileCondition(c, padTo(t, condition, limit))
		require.NoError(t, err)

		// Both program kinds fail one byte above the limit and name the limit.
		_, err = compileTransformation(c, padTo(t, transformation, limit+1))
		d := requireDiagnostic(t, err, CategoryLimit)
		assert.Contains(t, d.Message, "MaxProgramBytes")
		_, err = compileCondition(c, padTo(t, condition, limit+1))
		d = requireDiagnostic(t, err, CategoryLimit)
		assert.Contains(t, d.Message, "MaxProgramBytes")
	}

	// A program of 300,000 bytes fails with the default limit and compiles with the raised limit.
	program := padTo(t, transformation, 300000)
	_, err := compileTransformation(newTestCompiler(t), program)
	requireDiagnostic(t, err, CategoryLimit)
	_, err = compileTransformation(newTestCompiler(t, WithLimits(raised)), program)
	require.NoError(t, err)
}

// TestCompileJSONDepthBoundary verifies the limit scenarios for the JSON nesting depth: a program at the limit
// compiles, one level above fails with category limit and names MaxJSONDepth, and a raised limit accepts deeper
// programs.
func TestCompileJSONDepthBoundary(t *testing.T) {
	for _, limit := range []int{64, 100} {
		limits := DefaultLimits()
		limits.MaxJSONDepth = limit
		c := newTestCompiler(t, WithLimits(limits))

		// At the limit.
		_, err := compileTransformation(c, nestedValueProgram(limit))
		require.NoError(t, err)

		// One level above the limit.
		_, err = compileTransformation(c, nestedValueProgram(limit+1))
		d := requireDiagnostic(t, err, CategoryLimit)
		assert.Contains(t, d.Message, "MaxJSONDepth")
	}
}

// TestCompileExpressionDepthBoundary verifies the limit scenarios for the expression depth in every expression member
// and in condition programs: an expression at the limit compiles, one level above fails with category limit, names
// MaxExpressionDepth, and points into the expression, and a raised limit accepts deeper expressions.
func TestCompileExpressionDepthBoundary(t *testing.T) {
	// programs returns one program per expression member, each with the expression text.
	programs := func(expression string) map[string]string {
		return map[string]string{
			"/rules/0/cel":  singleRuleProgram(`{"target": "/a", "cel": "` + expression + `"}`),
			"/rules/0/when": singleRuleProgram(`{"target": "/a", "value": 1, "when": "size(` + expression + `) == 1"}`),
			"/forEach/when": `{"version": "0.1.0", "forEach": {"from": "$.a[*]", "when": "size(` + expression +
				`) == 1"}, "rules": [{"target": "/a", "value": 1}]}`,
		}
	}

	for _, limit := range []int{64, 100} {
		limits := DefaultLimits()
		limits.MaxExpressionDepth = limit
		c := newTestCompiler(t, WithLimits(limits))

		// The cel member and the condition program hold the list directly. In a when member, the comparison and the
		// size call add two levels, so the list is two levels shallower.
		for pointer, program := range programs(nestedList(limit - 2)) {
			_, err := compileTransformation(c, program)
			require.NoError(t, err, pointer)
		}
		_, err := compileTransformation(c, programs(nestedList(limit))["/rules/0/cel"])
		require.NoError(t, err)
		_, err = compileCondition(c, nestedList(limit))
		require.NoError(t, err)

		// One level above the limit fails in every member.
		above := programs(nestedList(limit - 1))
		above["/rules/0/cel"] = programs(nestedList(limit + 1))["/rules/0/cel"]
		for pointer, program := range above {
			_, err = compileTransformation(c, program)
			d := requireDiagnostic(t, err, CategoryLimit)
			assert.Equal(t, pointer, d.Program.Pointer)
			assert.Contains(t, d.Message, "MaxExpressionDepth")
			assert.Positive(t, d.Program.Line)
		}
		_, err = compileCondition(c, nestedList(limit+1))
		d := requireDiagnostic(t, err, CategoryLimit)
		assert.Contains(t, d.Message, "MaxExpressionDepth")
	}
}

// TestCompileContextHandling verifies the scenarios "Nil context", "Context cancelled before the call", and "Deadline
// exceeded" for both program kinds. A nil context fails with category invalid-argument without a panic. An ended
// context fails with category canceled, and the diagnostic matches the context error with errors.Is.
func TestCompileContextHandling(t *testing.T) {
	c := newTestCompiler(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()

	// A nil context.
	var nilContext context.Context
	condition, err := c.CompileCondition(nilContext, defaultEngine(), []byte(appendixCondition))
	assert.Nil(t, condition)
	requireDiagnostic(t, err, CategoryInvalidArgument)
	transformation, err := c.CompileTransformation(nilContext, defaultEngine(), []byte(appendixTransformation))
	assert.Nil(t, transformation)
	requireDiagnostic(t, err, CategoryInvalidArgument)

	// Ended contexts match their context error.
	for ctx, cause := range map[context.Context]error{canceled: context.Canceled, expired: context.DeadlineExceeded} {
		condition, err := c.CompileCondition(ctx, defaultEngine(), []byte(appendixCondition))
		assert.Nil(t, condition)
		requireDiagnostic(t, err, CategoryCanceled)
		assert.ErrorIs(t, err, cause)
		transformation, err := c.CompileTransformation(ctx, defaultEngine(), []byte(appendixTransformation))
		assert.Nil(t, transformation)
		requireDiagnostic(t, err, CategoryCanceled)
		assert.ErrorIs(t, err, cause)
	}
}

// TestCompileTransformationContextCheckPoints verifies the check points of design decision 10: compilation checks the
// context after decoding the document and before each rule. A context that ends at a check point stops compilation
// with category canceled and the location of the check point, and returns no program.
func TestCompileTransformationContextCheckPoints(t *testing.T) {
	c := newTestCompiler(t)
	program := []byte(`{"version": "0.1.0", "rules": [{"target": "/a", "value": 1}, {"target": "/b", "value": 2}]}`)

	// The context ends after the given number of successful checks: on entry, after decoding, and before each rule.
	for calls, pointer := range map[int64]string{1: "", 2: "/rules/0", 3: "/rules/1"} {
		compiled, err := c.CompileTransformation(newCountingContext(calls), defaultEngine(), program)
		assert.Nil(t, compiled)
		d := requireDiagnostic(t, err, CategoryCanceled)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, pointer, d.Program.Pointer, "calls %d", calls)
	}

	// With enough successful checks, the same program compiles.
	compiled, err := c.CompileTransformation(newCountingContext(4), defaultEngine(), program)
	require.NoError(t, err)
	assert.Len(t, compiled.rules, 2)
}

// TestCompileBoundaryInputs verifies the scenarios "Empty program bytes" and a program with exactly one rule, the
// smallest valid transformation program.
func TestCompileBoundaryInputs(t *testing.T) {
	c := newTestCompiler(t)

	// Nil and empty bytes fail with category malformed for both program kinds.
	for _, program := range [][]byte{nil, {}} {
		condition, err := c.CompileCondition(t.Context(), defaultEngine(), program)
		assert.Nil(t, condition)
		requireDiagnostic(t, err, CategoryMalformed)
		transformation, err := c.CompileTransformation(t.Context(), defaultEngine(), program)
		assert.Nil(t, transformation)
		requireDiagnostic(t, err, CategoryMalformed)
	}

	// A program with exactly one rule compiles to one rule plan.
	program := mustCompileTransformation(t, `{"version":"0.1.0","rules":[{"target":"/a","value":1}]}`)
	require.Len(t, program.rules, 1)
	assert.Equal(t, "/rules/0", program.rules[0].pointer)
	assert.Equal(t, json.Number("1"), program.rules[0].literal)
}

// TestCompiledProgramsDoNotRetainInput verifies the scenario "Input bytes are not retained": overwriting the program
// bytes after a successful compilation does not change the compiled programs. Literals, targets, selectors, and
// expressions give the same values as before the overwrite.
func TestCompiledProgramsDoNotRetainInput(t *testing.T) {
	c := newTestCompiler(t)
	record := decodeJSON(t, `{"a": {"b": "x"}, "n": 4}`)

	// Compile a transformation program and a condition program from caller-owned buffers.
	input := []byte(`{"version": "0.1.0", "rules": [
		{"target": "/out/value", "value": {"k": ["v", 1.5]}},
		{"target": "/sel", "from": "$.a.b"},
		{"target": "/expr", "cel": "source.n * 2"}
	]}`)
	transformation, err := c.CompileTransformation(t.Context(), defaultEngine(), input)
	require.NoError(t, err)
	conditionInput := []byte("source.a.b == 'x'")
	condition, err := c.CompileCondition(t.Context(), defaultEngine(), conditionInput)
	require.NoError(t, err)

	// snapshot returns the results that the compiled programs give.
	snapshot := func() []any {
		literal := transformation.rules[0].literal
		selected := transformation.rules[1].selector.Select(record)
		computed, err := transformation.rules[2].expression.EvalJSON(record, nil)
		require.NoError(t, err)
		matches, err := condition.expression.EvalBool(record, nil)
		require.NoError(t, err)
		return []any{literal, transformation.rules[0].target.String(), selected, computed, matches}
	}
	before := snapshot()

	// Overwrite every byte of both inputs.
	for i := range input {
		input[i] = 'x'
	}
	for i := range conditionInput {
		conditionInput[i] = 'x'
	}

	// The compiled programs still give the same results.
	assert.Equal(t, before, snapshot())
	assert.Equal(t, map[string]any{"k": []any{"v", json.Number("1.5")}}, before[0])
	assert.Equal(t, json.Number("8"), before[3])
	assert.Equal(t, true, before[4])
}

// TestCompileDiagnosticsAreDeterministic verifies the scenario "Several violations": a program with violations in two
// rules, and a rule with several unknown members, give one diagnostic. Repeated compilations on one compiler and on
// fresh compilers return an identical diagnostic, so the first violation never depends on map iteration order.
func TestCompileDiagnosticsAreDeterministic(t *testing.T) {
	cases := map[string]struct {
		program string
		want    Diagnostic
	}{
		"two rules": {
			program: `{"version": "0.1.0", "rules": [
				{"target": "/a", "value": 1},
				{"target": "/b", "from": "$[1:2]"},
				{"target": "/c", "value": 1},
				{"target": "/d", "value": 1, "transform": {"name": "unknown"}}
			]}`,
			want: Diagnostic{Category: CategorySelector, Program: Location{Pointer: "/rules/1/from"}},
		},
		"several unknown members": {
			program: singleRuleProgram(`{"target": "/a", "value": 1, "zeta": 1, "beta": 2, "alpha": 3, "gamma": 4}`),
			want:    Diagnostic{Category: CategoryStructure, Program: Location{Pointer: "/rules/0/alpha"}},
		},
		"several modifier violations": {
			program: singleRuleProgram(`{"target": "/a", "cel": "x", "required": true, "default": 1, "collect": true}`),
			want:    Diagnostic{Category: CategoryStructure, Program: Location{Pointer: "/rules/0/required"}},
		},
	}
	shared := newTestCompiler(t)
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// Compile once to get the reference diagnostic, and check its category and location.
			_, err := compileTransformation(shared, tc.program)
			first := requireDiagnostic(t, err, tc.want.Category)
			assert.Equal(t, tc.want.Program, first.Program)

			// Every later compilation, on the shared compiler or a fresh one, returns an identical diagnostic.
			for i := range 100 {
				c := shared
				if i%2 == 1 {
					c = newTestCompiler(t)
				}
				_, err := compileTransformation(c, tc.program)
				d := requireDiagnostic(t, err, tc.want.Category)
				require.Equal(t, first, d, "compilation %d", i)
			}
		})
	}
}

// compileOutcome is the comparable result of one compilation, so concurrent and sequential compilations compare in one
// assertion. A successful compilation records the reported properties and the prepared literals and targets. A failed
// compilation records the diagnostic.
type compileOutcome struct {
	diagnostic  Diagnostic // diagnostic is the diagnostic of a failed compilation, or the zero value.
	cardinality string     // cardinality is the reported cardinality of a transformation program.
	version     string     // version is the reported language version.
	targets     []string   // targets are the target texts of the rule plans.
	literals    []any      // literals are the literal values of the rule plans.
}

// compileInput is one program of the concurrency test: its kind and its bytes.
type compileInput struct {
	condition bool   // condition is true for a condition program and false for a transformation program.
	program   []byte // program holds the program bytes. Goroutines share them.
}

// diagnosticOf returns the diagnostic that err holds, or a diagnostic of category "error" when err is not one, so a
// wrong error type shows up as a mismatching outcome instead of a panic.
func diagnosticOf(err error) Diagnostic {
	if d, ok := errors.AsType[*Diagnostic](err); ok {
		return *d
	}
	return Diagnostic{Category: "error", Message: err.Error()}
}

// compileForOutcome compiles input on c and returns its outcome.
func compileForOutcome(c *Compiler, input compileInput) compileOutcome {
	// Compile a condition program, which reports only its version.
	if input.condition {
		program, err := c.CompileCondition(context.Background(), defaultEngine(), input.program)
		if err != nil {
			return compileOutcome{diagnostic: diagnosticOf(err)}
		}
		return compileOutcome{version: program.LanguageVersion()}
	}

	// Compile a transformation program and collect its prepared rule parts.
	program, err := c.CompileTransformation(context.Background(), defaultEngine(), input.program)
	if err != nil {
		return compileOutcome{diagnostic: diagnosticOf(err)}
	}
	outcome := compileOutcome{cardinality: string(program.Cardinality()), version: program.LanguageVersion()}
	for _, rule := range program.rules {
		outcome.targets = append(outcome.targets, rule.target.String())
		outcome.literals = append(outcome.literals, rule.literal)
	}
	return outcome
}

// TestCompilerConcurrentUse verifies the scenarios "Two concurrent compilations of the same bytes" and "Concurrent
// compilations with mixed outcomes": 64 goroutines compile valid and invalid programs of both kinds on one compiler at
// the same time, and several of them share the same byte slices. Run with -race, the test also shows that compilation
// shares no mutable state. Each outcome equals its sequential outcome. It also verifies the scenario "Single
// compilation on a fresh compiler": a fresh compiler gives the same outcomes as the compiler after many compilations.
func TestCompilerConcurrentUse(t *testing.T) {
	// Build programs that cover success and several failure categories of both kinds.
	inputs := []compileInput{
		{program: []byte(appendixTransformation)},
		{program: []byte(appendixForEach)},
		{program: []byte(singleRuleProgram(`{"target": "/a", "from": "$..a"}`))},
		{program: []byte(singleRuleProgram(`{"target": "/a", "value": 1, "extra": true}`))},
		{program: []byte(nestedValueProgram(65))},
		{program: []byte(singleRuleProgram(`{"target": "/a", "cel": "` + nestedList(65) + `"}`))},
		{program: []byte(`{"version": "0.1.0", "rules": [`)},
		{program: []byte(singleRuleProgram(`{"target": "/a", "value": 1, "transform": {"name": "rfc3339-utc", "args": {"a": 1}}}`))},
		{condition: true, program: []byte(appendixCondition)},
		{condition: true, program: []byte("item.a")},
		{condition: true, program: []byte{}},
	}

	// Compute the sequential outcomes on the shared compiler.
	c := newTestCompiler(t)
	want := make([]compileOutcome, len(inputs))
	for i, input := range inputs {
		want[i] = compileForOutcome(c, input)
	}
	assert.Zero(t, want[0].diagnostic)
	assert.Equal(t, CategorySelector, want[2].diagnostic.Category)
	assert.Equal(t, CategoryLimit, want[4].diagnostic.Category)
	assert.Equal(t, CategoryExpression, want[9].diagnostic.Category)

	// Compile from 64 goroutines at once. Goroutines with the same input index share the same byte slice.
	const goroutines = 64
	got := make([]compileOutcome, goroutines)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Go(func() {
			<-start
			got[i] = compileForOutcome(c, inputs[i%len(inputs)])
		})
	}
	close(start)
	wg.Wait()

	// Every concurrent outcome equals the sequential outcome of its input.
	for i := range goroutines {
		require.Equal(t, want[i%len(inputs)], got[i], "goroutine %d", i)
	}

	// A fresh compiler gives the same outcome for a single compilation of each input.
	for i, input := range inputs {
		assert.Equal(t, want[i], compileForOutcome(newTestCompiler(t), input), "input %d", i)
	}
}

// ceilingCompiler returns a compiler whose depth limits equal their ceilings, the most permissive configuration that
// NewCompiler accepts.
func ceilingCompiler(t *testing.T) *Compiler {
	t.Helper()
	limits := DefaultLimits()
	limits.MaxJSONDepth = MaxJSONDepthCeiling
	limits.MaxExpressionDepth = MaxExpressionDepthCeiling
	return newTestCompiler(t, WithLimits(limits))
}

// TestCompileAtDepthCeilings verifies that the depth ceilings stay usable. With MaxJSONDepth at its ceiling, a
// program with 10,000 levels compiles, and 10,001 levels fail with category limit, not malformed, because the ceiling
// stays inside the nesting limit of the Go JSON decoder. With MaxExpressionDepth at its ceiling, expressions of every
// syntax tree shape compile at the ceiling and fail with category limit one level above it.
func TestCompileAtDepthCeilings(t *testing.T) {
	c := ceilingCompiler(t)

	// JSON depth at and one above the ceiling.
	_, err := compileTransformation(c, nestedValueProgram(MaxJSONDepthCeiling))
	require.NoError(t, err)
	_, err = compileTransformation(c, nestedValueProgram(MaxJSONDepthCeiling+1))
	d := requireDiagnostic(t, err, CategoryLimit)
	assert.Contains(t, d.Message, "MaxJSONDepth of 10000")

	// Expression depth at and one above the ceiling, for list, map, arithmetic, and member access shapes.
	shapes := map[string]func(depth int) string{
		"list":     nestedList,
		"map":      func(depth int) string { return strings.Repeat("{'a': ", depth-1) + "1" + strings.Repeat("}", depth-1) },
		"addition": func(depth int) string { return strings.Repeat("1 + (", depth-1) + "1" + strings.Repeat(")", depth-1) },
		"member":   func(depth int) string { return "source" + strings.Repeat(".a", depth-1) },
	}
	for name, shape := range shapes {
		t.Run(name, func(t *testing.T) {
			_, err := compileCondition(c, shape(MaxExpressionDepthCeiling))
			require.NoError(t, err)
			_, err = compileCondition(c, shape(MaxExpressionDepthCeiling+1))
			d := requireDiagnostic(t, err, CategoryLimit)
			assert.Contains(t, d.Message, "MaxExpressionDepth of 128")
		})
	}
}

// TestCompileDeepExpressionWithCeilingLimitIsBounded verifies that the expression depth ceiling bounds the time of a
// compilation. With the most permissive limits, an expression of 130,000 nested lists fills the default program size,
// and compilation fails with category limit instead of running for minutes in the cel-go type checker. The time bound
// is generous, so only a missing ceiling, not a slow machine, makes the test fail.
func TestCompileDeepExpressionWithCeilingLimitIsBounded(t *testing.T) {
	c := ceilingCompiler(t)
	const levels = 130000
	deep := nestedList(levels)
	require.LessOrEqual(t, len(deep), DefaultLimits().MaxProgramBytes)

	// Compile the expression as a condition program and as the cel member of a rule.
	start := time.Now()
	_, err := compileCondition(c, deep)
	requireDiagnostic(t, err, CategoryLimit)
	_, err = compileTransformation(c, singleRuleProgram(`{"target": "/a", "cel": "`+nestedList(levels-100)+`"}`))
	d := requireDiagnostic(t, err, CategoryLimit)
	assert.Equal(t, "/rules/0/cel", d.Program.Pointer)
	assert.Less(t, time.Since(start), 30*time.Second)
}
