package sourcemappingexecutionengine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

// TestCompileTransformationAppendixA verifies the scenario "Specification example compiles" for both transformation
// programs of Appendix A. The compiled programs report their cardinality, hold one plan per rule in program order, and
// bind the rfc3339-utc step.
func TestCompileTransformationAppendixA(t *testing.T) {
	// The program without forEach has cardinality one and nine rules.
	program := mustCompileTransformation(t, appendixTransformation)
	assert.Equal(t, sourcemapping.CardinalityOne, program.Cardinality())
	assert.Nil(t, program.forEach)
	require.Len(t, program.rules, 9)
	assert.Equal(t, "/entityType", program.rules[0].target.String())
	assert.Equal(t, "/additionalProperties", program.rules[8].target.String())

	// The rule with a transform holds the bound step with its location and name.
	observed := program.rules[6]
	require.Len(t, observed.steps, 1)
	assert.Equal(t, "rfc3339-utc", observed.steps[0].name)
	assert.Equal(t, "/rules/6/transform", observed.steps[0].pointer)
	value, err := observed.steps[0].step.Apply("2026-09-23T10:15:00+02:00")
	require.NoError(t, err)
	assert.Equal(t, "2026-09-23T08:15:00Z", value)

	// The program with forEach has cardinality many and a compiled item condition.
	program = mustCompileTransformation(t, appendixForEach)
	assert.Equal(t, sourcemapping.CardinalityMany, program.Cardinality())
	require.NotNil(t, program.forEach)
	assert.NotNil(t, program.forEach.when)
	require.Len(t, program.rules, 4)
	assert.Equal(t, sourceFromItem, program.rules[2].source)
}

// TestCompileTransformationValueSources verifies that each value source is prepared once: a literal keeps its decoded
// value, including null, a selector is parsed, and an expression is compiled. A rule MUST contain exactly one value
// source, so a rule with none or with two fails with category structure at the rule.
func TestCompileTransformationValueSources(t *testing.T) {
	// Each value source is recorded with its prepared form.
	program := mustCompileTransformation(t, forEachProgram(
		`{"target": "/a", "value": null}`,
		`{"target": "/b", "from": "$.b"}`,
		`{"target": "/c", "fromItem": "$.c"}`,
		`{"target": "/d", "cel": "item.d"}`,
	))
	assert.Equal(t, sourceLiteral, program.rules[0].source)
	assert.Nil(t, program.rules[0].literal)
	assert.Equal(t, sourceFrom, program.rules[1].source)
	assert.NotNil(t, program.rules[1].selector)
	assert.Equal(t, sourceFromItem, program.rules[2].source)
	assert.NotNil(t, program.rules[2].selector)
	assert.Equal(t, sourceExpression, program.rules[3].source)
	assert.NotNil(t, program.rules[3].expression)

	// A rule without a value source and a rule with two value sources fail at the rule.
	c := newTestCompiler(t)
	for _, rule := range []string{
		`{"target": "/a"}`,
		`{"target": "/a", "value": 1, "from": "$.a"}`,
		`{"target": "/a", "from": "$.a", "cel": "source.a"}`,
	} {
		_, err := compileTransformation(c, singleRuleProgram(rule))
		d := requireDiagnostic(t, err, CategoryStructure)
		assert.Equal(t, "/rules/0", d.Program.Pointer, rule)
	}
}

// TestCompileTransformationModifierCombinations verifies every modifier combination rule of the language
// specification. Each accepted combination compiles, and each rejected combination fails with category structure at
// the member that violates the rule.
func TestCompileTransformationModifierCombinations(t *testing.T) {
	// Accepted combinations, one per allowed cell of the modifier table and per allowed exception.
	accepted := []string{
		`{"target": "/x", "value": 1, "when": "true"}`,
		`{"target": "/x", "value": "2026-09-23T08:15:00Z", "transform": {"name": "rfc3339-utc"}}`,
		`{"target": "/x", "value": "2026-09-23T08:15:00Z", "transformChain": [{"name": "rfc3339-utc"}]}`,
		`{"target": "/x", "from": "$.a", "when": "true"}`,
		`{"target": "/x", "from": "$.a", "transform": {"name": "rfc3339-utc", "args": {}}}`,
		`{"target": "/x", "from": "$.a", "required": true}`,
		`{"target": "/x", "from": "$.a", "required": false}`,
		`{"target": "/x", "from": "$.a", "default": null}`,
		`{"target": "/x", "from": "$.a[*]", "collect": true}`,
		`{"target": "/x", "from": "$.a[*]", "collect": false}`,
		`{"target": "/x", "from": "$.a", "required": false, "default": 0}`,
		`{"target": "/x", "from": "$.a[*]", "required": false, "collect": true}`,
		`{"target": "/x", "cel": "source.a", "when": "true"}`,
		`{"target": "/x", "cel": "source.a", "transformChain": [{"name": "rfc3339-utc"}, {"name": "rfc3339-utc"}]}`,
	}
	c := newTestCompiler(t)
	for _, rule := range accepted {
		t.Run("accepted "+rule, func(t *testing.T) {
			compiled, err := compileTransformation(c, singleRuleProgram(rule))
			require.NoError(t, err)
			assert.NotNil(t, compiled)
		})
	}

	// fromItem accepts the same modifiers as from in a program with forEach.
	for _, rule := range []string{
		`{"target": "/x", "fromItem": "$.a", "required": true, "when": "has(item.a)"}`,
		`{"target": "/x", "fromItem": "$.a", "default": "d"}`,
		`{"target": "/x", "fromItem": "$[*]", "collect": true}`,
	} {
		compiled, err := compileTransformation(c, forEachProgram(rule))
		require.NoError(t, err, rule)
		assert.NotNil(t, compiled)
	}

	// Rejected combinations, each with the member that the diagnostic points to.
	rejected := []struct {
		rule, pointer string
	}{
		{`{"target": "/x", "value": 1, "required": false}`, "/rules/0/required"},
		{`{"target": "/x", "value": 1, "default": 2}`, "/rules/0/default"},
		{`{"target": "/x", "value": [1], "collect": true}`, "/rules/0/collect"},
		{`{"target": "/x", "cel": "source.a", "required": true}`, "/rules/0/required"},
		{`{"target": "/x", "cel": "source.a", "default": 2}`, "/rules/0/default"},
		{`{"target": "/x", "cel": "source.a", "collect": false}`, "/rules/0/collect"},
		{`{"target": "/x", "from": "$.a", "transform": {"name": "rfc3339-utc"}, "transformChain": [{"name": "rfc3339-utc"}]}`,
			"/rules/0/transformChain"},
		{`{"target": "/x", "from": "$.a", "default": 1, "collect": true}`, "/rules/0/collect"},
		{`{"target": "/x", "from": "$.a", "default": 1, "collect": false}`, "/rules/0/collect"},
		{`{"target": "/x", "from": "$.a", "required": true, "default": 1}`, "/rules/0/required"},
		{`{"target": "/x", "from": "$.a", "required": true, "collect": true}`, "/rules/0/required"},
		{`{"target": "/x", "from": "$.a", "required": true, "collect": false}`, "/rules/0/required"},
	}
	for _, tc := range rejected {
		t.Run("rejected "+tc.rule, func(t *testing.T) {
			compiled, err := compileTransformation(c, singleRuleProgram(tc.rule))
			assert.Nil(t, compiled)
			d := requireDiagnostic(t, err, CategoryStructure)
			assert.Equal(t, tc.pointer, d.Program.Pointer)
		})
	}
}

// TestCompileTransformationFromItemWithoutForEach verifies that fromItem is valid only in a program with forEach. The
// diagnostic has category structure and points to the member fromItem.
func TestCompileTransformationFromItemWithoutForEach(t *testing.T) {
	compiled, err := compileTransformation(newTestCompiler(t), singleRuleProgram(`{"target": "/x", "fromItem": "$.a"}`))
	assert.Nil(t, compiled)
	d := requireDiagnostic(t, err, CategoryStructure)
	assert.Equal(t, "/rules/0/fromItem", d.Program.Pointer)

	// Expressions of a program without forEach cannot read item either.
	_, err = compileTransformation(newTestCompiler(t), singleRuleProgram(`{"target": "/x", "cel": "item.a"}`))
	d = requireDiagnostic(t, err, CategoryExpression)
	assert.Equal(t, "/rules/0/cel", d.Program.Pointer)
}

// TestCompileTransformationMissingAction verifies that the compiler resolves the handling of a missing value once, in
// the precedence order of the language specification: default, then required, then the program member onMissing,
// whose default is error.
func TestCompileTransformationMissingAction(t *testing.T) {
	// Compile one program per onMissing value with the same rules.
	rules := `[
		{"target": "/a", "from": "$.a", "default": {"k": 1}},
		{"target": "/b", "from": "$.b", "required": true},
		{"target": "/c", "from": "$.c", "required": false},
		{"target": "/d", "from": "$.d"},
		{"target": "/e", "from": "$.e[*]", "collect": true}
	]`
	for onMissing, want := range map[string]missingAction{
		``:                      missingError,
		`"onMissing": "error",`: missingError,
		`"onMissing": "skip",`:  missingSkip,
	} {
		program := mustCompileTransformation(t, `{"version": "0.1.0", `+onMissing+` "rules": `+rules+`}`)

		// The rule modifiers override the program default, and only the last rules follow it.
		assert.Equal(t, missingDefault, program.rules[0].missing)
		assert.Equal(t, map[string]any{"k": json.Number("1")}, program.rules[0].defaultValue)
		assert.Equal(t, missingError, program.rules[1].missing)
		assert.Equal(t, missingSkip, program.rules[2].missing)
		assert.Equal(t, want, program.rules[3].missing, onMissing)
		assert.True(t, program.rules[4].collect)
	}
}

// TestCompileTransformationStructure verifies the member and type rules of the language specification: unknown
// members, missing required members, and members of the wrong JSON type fail with category structure at the member.
func TestCompileTransformationStructure(t *testing.T) {
	cases := []struct {
		name, program, pointer string
	}{
		{"root array", `[{"target": "/a", "value": 1}]`, ""},
		{"root string", `"0.1.0"`, ""},
		{"unknown root member", `{"version": "0.1.0", "rules": [{"target": "/a", "value": 1}], "extra": 1}`, "/extra"},
		{"unknown reserved member", `{"$id": "x", "version": "0.1.0", "rules": [{"target": "/a", "value": 1}]}`, "/$id"},
		{"schema not a string", `{"$schema": 1, "version": "0.1.0", "rules": [{"target": "/a", "value": 1}]}`, "/$schema"},
		{"schema relative", `{"$schema": "schemas/x.json", "version": "0.1.0", "rules": [{"target": "/a", "value": 1}]}`,
			"/$schema"},
		{"schema with space", `{"$schema": "https://example.com/a b", "version": "0.1.0", "rules": [{"target": "/a", "value": 1}]}`,
			"/$schema"},
		{"onMissing unknown", `{"version": "0.1.0", "onMissing": "ignore", "rules": [{"target": "/a", "value": 1}]}`,
			"/onMissing"},
		{"onMissing not a string", `{"version": "0.1.0", "onMissing": true, "rules": [{"target": "/a", "value": 1}]}`,
			"/onMissing"},
		{"no rules", `{"version": "0.1.0"}`, ""},
		{"rules not an array", `{"version": "0.1.0", "rules": {"target": "/a", "value": 1}}`, "/rules"},
		{"rules empty", `{"version": "0.1.0", "rules": []}`, "/rules"},
		{"rule not an object", `{"version": "0.1.0", "rules": [{"target": "/a", "value": 1}, "rule"]}`, "/rules/1"},
		{"forEach not an object", `{"version": "0.1.0", "forEach": "$.a[*]", "rules": [{"target": "/a", "value": 1}]}`,
			"/forEach"},
		{"forEach without from", `{"version": "0.1.0", "forEach": {"when": "true"}, "rules": [{"target": "/a", "value": 1}]}`,
			"/forEach"},
		{"forEach unknown member", `{"version": "0.1.0", "forEach": {"from": "$.a[*]", "forEach": {}}, "rules": [{"target": "/a", "value": 1}]}`,
			"/forEach/forEach"},
		{"forEach from not a string", `{"version": "0.1.0", "forEach": {"from": 1}, "rules": [{"target": "/a", "value": 1}]}`,
			"/forEach/from"},
		{"forEach when not a string", `{"version": "0.1.0", "forEach": {"from": "$.a[*]", "when": true}, "rules": [{"target": "/a", "value": 1}]}`,
			"/forEach/when"},
		{"unknown rule member", singleRuleProgram(`{"target": "/a", "value": 1, "a/b~c": 1}`), "/rules/0/a~1b~0c"},
		{"nested forEach", singleRuleProgram(`{"target": "/a", "value": 1, "forEach": {"from": "$.a[*]"}}`),
			"/rules/0/forEach"},
		{"no target", singleRuleProgram(`{"value": 1}`), "/rules/0"},
		{"target not a string", singleRuleProgram(`{"target": ["a"], "value": 1}`), "/rules/0/target"},
		{"from not a string", singleRuleProgram(`{"target": "/a", "from": 1}`), "/rules/0/from"},
		{"cel not a string", singleRuleProgram(`{"target": "/a", "cel": true}`), "/rules/0/cel"},
		{"when not a string", singleRuleProgram(`{"target": "/a", "value": 1, "when": null}`), "/rules/0/when"},
		{"required not a boolean", singleRuleProgram(`{"target": "/a", "from": "$.a", "required": "true"}`),
			"/rules/0/required"},
		{"collect not a boolean", singleRuleProgram(`{"target": "/a", "from": "$.a", "collect": 1}`), "/rules/0/collect"},
		{"transform not an object", singleRuleProgram(`{"target": "/a", "value": 1, "transform": "rfc3339-utc"}`),
			"/rules/0/transform"},
		{"transform without name", singleRuleProgram(`{"target": "/a", "value": 1, "transform": {"args": {}}}`),
			"/rules/0/transform"},
		{"transform name not a string", singleRuleProgram(`{"target": "/a", "value": 1, "transform": {"name": 1}}`),
			"/rules/0/transform/name"},
		{"transform unknown member", singleRuleProgram(`{"target": "/a", "value": 1, "transform": {"name": "rfc3339-utc", "arg": {}}}`),
			"/rules/0/transform/arg"},
		{"transform args not an object", singleRuleProgram(`{"target": "/a", "value": 1, "transform": {"name": "rfc3339-utc", "args": []}}`),
			"/rules/0/transform/args"},
		{"chain not an array", singleRuleProgram(`{"target": "/a", "value": 1, "transformChain": {"name": "rfc3339-utc"}}`),
			"/rules/0/transformChain"},
		{"chain empty", singleRuleProgram(`{"target": "/a", "value": 1, "transformChain": []}`), "/rules/0/transformChain"},
		{"chain step not an object", singleRuleProgram(`{"target": "/a", "value": 1, "transformChain": [{"name": "rfc3339-utc"}, "x"]}`),
			"/rules/0/transformChain/1"},
	}
	c := newTestCompiler(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := compileTransformation(c, tc.program)
			assert.Nil(t, compiled)
			d := requireDiagnostic(t, err, CategoryStructure)
			assert.Equal(t, tc.pointer, d.Program.Pointer)
			assert.Zero(t, d.Program.Line)
		})
	}
}

// TestCompileTransformationSchemaMember verifies that the optional member $schema accepts absolute URIs and has no
// further effect on compilation.
func TestCompileTransformationSchemaMember(t *testing.T) {
	for _, uri := range []string{
		"https://operational-context-graph.dev/schemas/source-mapping-language-0.1.0.json",
		"urn:example:sml",
		"https://example.com/a%20b?x=1#frag",
	} {
		program := `{"$schema": "` + uri + `", "version": "0.1.0", "rules": [{"target": "/a", "value": 1}]}`
		mustCompileTransformation(t, program)
	}
}

// TestCompileTransformationProgramKindMismatch verifies the scenario "Program kind mismatch": the CEL text of a
// condition program passed to the transformation compiler is not a JSON document and fails with category malformed.
func TestCompileTransformationProgramKindMismatch(t *testing.T) {
	compiled, err := compileTransformation(newTestCompiler(t), appendixCondition)
	assert.Nil(t, compiled)
	d := requireDiagnostic(t, err, CategoryMalformed)
	assert.Empty(t, d.Program.Pointer)
}

// TestCompileTransformationTargets verifies that targets are parsed at compilation. Invalid targets fail with category
// target at the member target, and valid targets keep their text.
func TestCompileTransformationTargets(t *testing.T) {
	c := newTestCompiler(t)
	for _, target := range []string{"", "a", "/", "/a/", "//a", "/a//b", "/a~2"} {
		_, err := compileTransformation(c, singleRuleProgram(`{"target": "`+target+`", "value": 1}`))
		d := requireDiagnostic(t, err, CategoryTarget)
		assert.Equal(t, "/rules/0/target", d.Program.Pointer, target)
	}
	program := mustCompileTransformation(t, singleRuleProgram(`{"target": "/a~1b/~0key", "value": 1}`))
	assert.Equal(t, "/a~1b/~0key", program.rules[0].target.String())
}

// TestCompileTransformationSteps verifies the binding of transformation steps against profile ocg-default-v1. A step
// of a function outside the profile, including a name that differs only in case, fails with category function at the
// step. Arguments that the function rejects fail with category function at the member args.
func TestCompileTransformationSteps(t *testing.T) {
	c := newTestCompiler(t)

	// A chain binds every step in order with its own location.
	program := mustCompileTransformation(t, singleRuleProgram(
		`{"target": "/a", "from": "$.a", "transformChain": [{"name": "rfc3339-utc"}, {"name": "rfc3339-utc", "args": {}}]}`))
	steps := program.rules[0].steps
	require.Len(t, steps, 2)
	assert.Equal(t, "/rules/0/transformChain/0", steps[0].pointer)
	assert.Equal(t, "/rules/0/transformChain/1", steps[1].pointer)

	// A rule without steps has an empty, non-nil list.
	program = mustCompileTransformation(t, singleRuleProgram(`{"target": "/a", "value": 1}`))
	assert.NotNil(t, program.rules[0].steps)
	assert.Empty(t, program.rules[0].steps)

	// Unknown functions fail at the step.
	for _, step := range []struct {
		rule, pointer string
	}{
		{`{"target": "/a", "value": 1, "transform": {"name": "convert_unit"}}`, "/rules/0/transform"},
		{`{"target": "/a", "value": 1, "transform": {"name": "RFC3339-utc"}}`, "/rules/0/transform"},
		{`{"target": "/a", "value": 1, "transform": {"name": ""}}`, "/rules/0/transform"},
		{`{"target": "/a", "value": 1, "transformChain": [{"name": "rfc3339-utc"}, {"name": "roundToInteger"}]}`,
			"/rules/0/transformChain/1"},
	} {
		_, err := compileTransformation(c, singleRuleProgram(step.rule))
		d := requireDiagnostic(t, err, CategoryFunction)
		assert.Equal(t, step.pointer, d.Program.Pointer, step.rule)
	}

	// Rejected arguments fail at the member args.
	_, err := compileTransformation(c, singleRuleProgram(
		`{"target": "/a", "value": 1, "transformChain": [{"name": "rfc3339-utc", "args": {"zone": "Europe/Berlin"}}]}`))
	d := requireDiagnostic(t, err, CategoryFunction)
	assert.Equal(t, "/rules/0/transformChain/0/args", d.Program.Pointer)
	assert.NotContains(t, d.Message, "Europe/Berlin")
}

// TestCompileDiagnosticLocations verifies the compile diagnostics contract: the program location names the failing
// member as a JSON Pointer, and a failure inside an expression adds the line and column inside the expression text.
// It covers the scenarios "Failure inside a rule", the forEach condition, the arguments of a step, and a condition
// program position.
func TestCompileDiagnosticLocations(t *testing.T) {
	c := newTestCompiler(t)

	// The selector of the third rule is outside the accepted subset.
	_, err := compileTransformation(c, `{"version": "0.1.0", "rules": [
		{"target": "/a", "from": "$.a"},
		{"target": "/b", "from": "$.b"},
		{"target": "/c", "from": "$..c"}
	]}`)
	d := requireDiagnostic(t, err, CategorySelector)
	assert.Equal(t, Location{Pointer: "/rules/2/from"}, d.Program)

	// The forEach selector and condition report their own members.
	_, err = compileTransformation(c, `{"version": "0.1.0", "forEach": {"from": "$.a[-1]"}, "rules": [{"target": "/a", "value": 1}]}`)
	d = requireDiagnostic(t, err, CategorySelector)
	assert.Equal(t, "/forEach/from", d.Program.Pointer)
	_, err = compileTransformation(c, `{"version": "0.1.0", "forEach": {"from": "$.a[*]", "when": "has(item.a) &&\n  item.a.exists(x, x)"}, "rules": [{"target": "/a", "value": 1}]}`)
	d = requireDiagnostic(t, err, CategoryExpression)
	assert.Equal(t, "/forEach/when", d.Program.Pointer)
	assert.Equal(t, 2, d.Program.Line)
	assert.Positive(t, d.Program.Column)

	// The arguments of a step.
	_, err = compileTransformation(c, singleRuleProgram(
		`{"target": "/a", "from": "$.a", "transform": {"name": "rfc3339-utc", "args": {"zone": "UTC"}}}`))
	d = requireDiagnostic(t, err, CategoryFunction)
	assert.Equal(t, Location{Pointer: "/rules/0/transform/args"}, d.Program)

	// An expression of the second rule with a position in its first line.
	_, err = compileTransformation(c, `{"version": "0.1.0", "rules": [
		{"target": "/a", "value": 1},
		{"target": "/b", "cel": "source.a + undefined"}
	]}`)
	d = requireDiagnostic(t, err, CategoryExpression)
	assert.Equal(t, Location{Pointer: "/rules/1/cel", Line: 1, Column: 12}, d.Program)

	// A rule condition.
	_, err = compileTransformation(c, singleRuleProgram(`{"target": "/a", "value": 1, "when": "source.a.matches(source.b)"}`))
	d = requireDiagnostic(t, err, CategoryExpression)
	assert.Equal(t, "/rules/0/when", d.Program.Pointer)
	assert.Positive(t, d.Program.Column)

	// A condition program has a position but no pointer.
	_, err = compileCondition(c, "source.a ==\n  ")
	d = requireDiagnostic(t, err, CategoryExpression)
	assert.Empty(t, d.Program.Pointer)
	assert.Positive(t, d.Program.Line)
	assert.Positive(t, d.Program.Column)

	// The diagnostic text carries the location but never the complete program.
	assert.Contains(t, d.Error(), "line=")
	assert.NotContains(t, d.Error(), "source.a ==")
}

// TestCompileTransformationDecodingThroughStrictJSON verifies the scenario "Program literals beyond the Registry
// artifact profile": a program literal with a noncharacter, an integer above 2^53, a number that overflows binary64,
// an object with 300 members, and an array with 20,000 entries compiles. Assigning the compiled literal at the compiled
// target gives the literal unchanged, with its original number tokens. Evaluation assigns literals the same way.
func TestCompileTransformationDecodingThroughStrictJSON(t *testing.T) {
	// Build the large object and array literals.
	members := make([]string, 300)
	for i := range members {
		members[i] = fmt.Sprintf(`"m%03d": %d`, i, i)
	}
	entries := strings.Repeat("7,", 19999) + "7"
	literals := map[string]string{
		"noncharacter escape": `"a\uFDD0b"`,
		"noncharacter UTF-8":  "\"a\uFFFEb\"",
		"unsafe integer":      `9007199254740993`,
		"overflowing number":  `1e400`,
		"nested numbers":      `{"n": [1.10, -0e0, 99999999999999999999]}`,
		"300 members":         `{` + strings.Join(members, ",") + `}`,
		"20000 entries":       `[` + entries + `]`,
	}
	for name, literal := range literals {
		t.Run(name, func(t *testing.T) {
			// Compile a program whose only rule assigns the literal.
			program := mustCompileTransformation(t, singleRuleProgram(`{"target": "/out", "value": `+literal+`}`))

			// Construct the mapped record through the compiled target, and compare with the literal.
			record := map[string]any{}
			require.NoError(t, program.rules[0].target.Assign(record, program.rules[0].literal))
			assert.Equal(t, map[string]any{"out": decodeJSON(t, literal)}, record)
		})
	}

	// The number tokens are kept exactly.
	program := mustCompileTransformation(t, singleRuleProgram(`{"target": "/n", "value": [9007199254740993, 1e400, 1.10]}`))
	assert.Equal(t, []any{json.Number("9007199254740993"), json.Number("1e400"), json.Number("1.10")},
		program.rules[0].literal)
}

// TestCompileTransformationDecodingErrors verifies the error mapping of program decoding: the size and depth failures
// of strictjson become category limit, and every other decoding failure becomes category malformed at the document
// root. The messages are engine-authored, so they never repeat member names or text of the program.
func TestCompileTransformationDecodingErrors(t *testing.T) {
	c := newTestCompiler(t)

	// The size and depth limits map to category limit and name the limit.
	_, err := compileTransformation(c, singleRuleProgram(`{"target": "/a", "value": 1}`)+strings.Repeat(" ", 262144))
	d := requireDiagnostic(t, err, CategoryLimit)
	assert.Contains(t, d.Message, "MaxProgramBytes")
	_, err = compileTransformation(c, nestedValueProgram(65))
	d = requireDiagnostic(t, err, CategoryLimit)
	assert.Contains(t, d.Message, "MaxJSONDepth")

	// Every other failure maps to category malformed at the root.
	malformed := map[string]string{
		"empty":                "",
		"whitespace":           "  ",
		"syntax":               `{"version": "0.1.0", "rules": [}`,
		"trailing data":        singleRuleProgram(`{"target": "/a", "value": 1}`) + ` {}`,
		"duplicate member":     `{"version": "0.1.0", "secretMember": 1, "secretMember": 2, "rules": []}`,
		"lone high surrogate":  singleRuleProgram(`{"target": "/a", "value": "\ud800"}`),
		"lone low surrogate":   singleRuleProgram(`{"target": "/a", "value": "\udc00x"}`),
		"invalid UTF-8":        singleRuleProgram("{\"target\": \"/a\", \"value\": \"\xff\"}"),
		"byte order mark":      byteOrderMark + singleRuleProgram(`{"target": "/a", "value": 1}`),
		"unescaped control":    singleRuleProgram("{\"target\": \"/a\", \"value\": \"a\tb\"}"),
		"single quoted string": `{'version': '0.1.0'}`,
	}
	for name, program := range malformed {
		t.Run(name, func(t *testing.T) {
			compiled, err := compileTransformation(c, program)
			assert.Nil(t, compiled)
			d := requireDiagnostic(t, err, CategoryMalformed)
			assert.Equal(t, Location{}, d.Program)
			assert.NotContains(t, d.Message, "secretMember")
		})
	}
}

// TestCompileTransformationJSONDepthMapping verifies that the JSON depth limit counts the root value as level 1, which
// strictjson counts as depth 0. With the default limit, 64 levels compile and 65 levels fail. With a limit of 128, 100
// and 128 levels compile and 129 levels fail.
func TestCompileTransformationJSONDepthMapping(t *testing.T) {
	// Default limit.
	c := newTestCompiler(t)
	_, err := compileTransformation(c, nestedValueProgram(64))
	require.NoError(t, err)
	_, err = compileTransformation(c, nestedValueProgram(65))
	d := requireDiagnostic(t, err, CategoryLimit)
	assert.Contains(t, d.Message, "MaxJSONDepth of 64")

	// Raised limit.
	limits := DefaultLimits()
	limits.MaxJSONDepth = 128
	c = newTestCompiler(t, WithLimits(limits))
	for _, levels := range []int{100, 128} {
		_, err = compileTransformation(c, nestedValueProgram(levels))
		require.NoError(t, err, levels)
	}
	_, err = compileTransformation(c, nestedValueProgram(129))
	d = requireDiagnostic(t, err, CategoryLimit)
	assert.Contains(t, d.Message, "MaxJSONDepth of 128")

	// The nested literal of the passing program keeps all levels.
	program := mustCompileTransformation(t, nestedValueProgram(64))
	value := program.rules[0].literal
	for range 60 {
		array, ok := value.([]any)
		require.True(t, ok)
		require.Len(t, array, 1)
		value = array[0]
	}
	assert.Equal(t, json.Number("0"), value)
}

// TestCompileTransformationNonBooleanConditions verifies the scenario "Non-boolean expression type in a condition"
// for transformation programs: the compiler does not check the result type of when expressions, because the language
// specification defines a non-boolean result as an evaluation failure. A CEL type-check error still fails compilation
// with category expression at the member when.
func TestCompileTransformationNonBooleanConditions(t *testing.T) {
	// A rule condition of type int and an item condition of type string compile.
	mustCompileTransformation(t, singleRuleProgram(`{"target": "/a", "value": 1, "when": "1"}`))
	mustCompileTransformation(t, `{"version": "0.1.0", "forEach": {"from": "$.items[*]", "when": "'x'"},
		"rules": [{"target": "/a", "value": 1, "when": "1"}]}`)

	// A missing overload fails at compilation.
	_, err := compileTransformation(newTestCompiler(t), singleRuleProgram(`{"target": "/a", "value": 1, "when": "1 + 'a'"}`))
	d := requireDiagnostic(t, err, CategoryExpression)
	assert.Equal(t, "/rules/0/when", d.Program.Pointer)
	assert.Equal(t, 1, d.Program.Line)
}
