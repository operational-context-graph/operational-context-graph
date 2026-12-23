package sourcemappingexecutionengine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

// appendixCondition is the condition program of Appendix A of the language specification.
const appendixCondition = `has(source.asset.serial_no) && source.asset.serial_no != ''`

// appendixTransformation is the transformation program without forEach of Appendix A of the language specification.
const appendixTransformation = `{
  "$schema": "https://operational-context-graph.dev/schemas/source-mapping-language-0.1.0.json",
  "version": "0.1.0",
  "onMissing": "error",
  "rules": [
    {"target": "/entityType", "value": "device"},
    {"target": "/identifiers", "value": [{"type": "serial-number"}]},
    {"target": "/identifiers/0/value", "from": "$.asset.serial_no", "required": true},
    {"target": "/name", "from": "$.asset.hostname", "required": true},
    {"target": "/temperature/value", "cel": "(double(source.asset.temperature_f) - 32.0) * 5.0 / 9.0"},
    {"target": "/temperature/unit", "value": "Cel"},
    {"target": "/observedAt", "from": "$.observed_at", "transform": {"name": "rfc3339-utc"}},
    {"target": "/source/system", "value": "example-cmdb"},
    {"target": "/additionalProperties", "from": "$.labels"}
  ]
}`

// appendixForEach is the transformation program with forEach of Appendix A of the language specification.
const appendixForEach = `{
  "version": "0.1.0",
  "forEach": {
    "from": "$.interfaces[*]",
    "when": "has(item.enabled) && item.enabled"
  },
  "rules": [
    {"target": "/edgeType", "value": "has-interface"},
    {"target": "/from/serialNumber", "from": "$.asset.serial_no"},
    {"target": "/to/name", "fromItem": "$.name"},
    {"target": "/to/speedMbps", "fromItem": "$.speed_mbps", "required": false}
  ]
}`

// defaultEngine returns the engine selection that the language specification examples use: language ocg-sml,
// language version 0.1.0, and profile ocg-default-v1.
func defaultEngine() sourcemapping.Engine {
	return engineWithVersion("0.1.0")
}

// engineWithVersion returns the default engine selection with the language version version.
func engineWithVersion(version string) sourcemapping.Engine {
	return sourcemapping.Engine{Language: languageID, LanguageVersion: version, ExecutionProfile: DefaultProfileID}
}

// newTestCompiler returns a compiler built with opts, and fails the test when construction fails.
func newTestCompiler(t *testing.T, opts ...Option) *Compiler {
	t.Helper()
	c, err := NewCompiler(opts...)
	require.NoError(t, err)
	require.NotNil(t, c)
	return c
}

// compileTransformation compiles program with the default engine selection and a background context.
func compileTransformation(c *Compiler, program string) (*TransformationProgram, error) {
	return c.CompileTransformation(context.Background(), defaultEngine(), []byte(program))
}

// compileCondition compiles program with the default engine selection and a background context.
func compileCondition(c *Compiler, program string) (*ConditionProgram, error) {
	return c.CompileCondition(context.Background(), defaultEngine(), []byte(program))
}

// mustCompileTransformation compiles program with the default compiler and selection, and fails the test on error.
func mustCompileTransformation(t *testing.T, program string) *TransformationProgram {
	t.Helper()
	compiled, err := compileTransformation(newTestCompiler(t), program)
	require.NoError(t, err)
	require.NotNil(t, compiled)
	return compiled
}

// requireDiagnostic checks that err is a *Diagnostic of category and matches the sentinel of that category, and
// returns a copy of the diagnostic for further checks of its location and message.
func requireDiagnostic(t *testing.T, err error, category Category) Diagnostic {
	t.Helper()
	require.Error(t, err)
	d, ok := errors.AsType[*Diagnostic](err)
	require.True(t, ok, "error %v is not a *Diagnostic", err)
	require.Equal(t, category, d.Category, "diagnostic: %v", d)
	require.ErrorIs(t, err, categorySentinels()[category])
	return *d
}

// singleRuleProgram returns a transformation program without forEach whose only rule is rule, a JSON object text.
func singleRuleProgram(rule string) string {
	return `{"version": "0.1.0", "rules": [` + rule + `]}`
}

// forEachProgram returns a transformation program with the forEach selector $.items[*] and the rules rules, a list of
// JSON object texts.
func forEachProgram(rules ...string) string {
	return `{"version": "0.1.0", "forEach": {"from": "$.items[*]"}, "rules": [` + strings.Join(rules, ",") + `]}`
}

// nestedValueProgram returns a transformation program whose JSON nesting depth is exactly levels, counting the root
// object as level 1. The root object, the rules array, and the rule object are three levels, and the value literal
// adds levels-3 levels of nested arrays around a number. levels MUST be at least 4.
func nestedValueProgram(levels int) string {
	arrays := levels - 4
	value := strings.Repeat("[", arrays) + "0" + strings.Repeat("]", arrays)
	return singleRuleProgram(`{"target": "/deep", "value": ` + value + `}`)
}

// decodeJSON decodes text with the permissive strictjson options of the engine, so tests compare compiled literals
// with values in the same representation.
func decodeJSON(t *testing.T, text string) any {
	t.Helper()
	options := strictjson.DefaultOptions()
	options.MaxBytes = strictjson.NoLimit
	options.MaxDepth = strictjson.NoLimit
	options.MaxObjectMembers = strictjson.NoLimit
	options.MaxArrayEntries = strictjson.NoLimit
	options.MaxStringBytes = strictjson.NoLimit
	options.AllowNoncharacters = true
	options.AllowUnboundedNumbers = true
	value, err := strictjson.ParseWithOptions([]byte(text), options)
	require.NoError(t, err)
	return value
}

// countingContext is a context that reports cancellation after a fixed number of Err calls. It lets tests end a
// compilation at a chosen check point, such as before the second rule, without timing assumptions.
type countingContext struct {
	context.Context

	// remaining is the number of Err calls that still report no error.
	remaining atomic.Int64
}

// newCountingContext returns a context whose first calls Err calls report no error and whose later calls report
// context.Canceled.
func newCountingContext(calls int64) *countingContext {
	ctx := &countingContext{Context: context.Background()}
	ctx.remaining.Store(calls)
	return ctx
}

// Err returns nil for the configured number of calls and context.Canceled afterwards.
func (c *countingContext) Err() error {
	if c.remaining.Add(-1) >= 0 {
		return nil
	}
	return context.Canceled
}
