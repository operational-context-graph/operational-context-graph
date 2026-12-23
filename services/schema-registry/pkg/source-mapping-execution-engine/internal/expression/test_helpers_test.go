package expression

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

// defaultMaxDepth is the static expression depth limit of the language specification, which the engine uses by
// default.
const defaultMaxDepth = 64

// newEnvironment returns the environment for scope with the default depth limit and fails the test on error.
func newEnvironment(t *testing.T, scope Scope) *Environment {
	t.Helper()
	env, err := NewEnvironment(scope, defaultMaxDepth)
	require.NoError(t, err)
	return env
}

// mustCompile compiles text in a new environment for scope and fails the test when compilation fails.
func mustCompile(t *testing.T, scope Scope, text string) *Program {
	t.Helper()
	program, err := newEnvironment(t, scope).Compile(text)
	require.NoError(t, err, "expression %q must compile", text)
	require.NotNil(t, program)
	return program
}

// compileError compiles text in a new environment for scope and returns the *Error that compilation must report.
func compileError(t *testing.T, scope Scope, text string) *Error {
	t.Helper()
	program, err := newEnvironment(t, scope).Compile(text)
	require.Error(t, err, "expression %q must not compile", text)
	assert.Nil(t, program, "a failed compilation must not return a program")
	return requireError(t, err)
}

// requireError asserts that err is an *Error and returns it, so tests can check its kind and position.
func requireError(t *testing.T, err error) *Error {
	t.Helper()
	var exprErr *Error
	require.True(t, errors.As(err, &exprErr), "error %v must be an *Error", err)
	return exprErr
}

// requireKind asserts that err is an *Error of kind.
func requireKind(t *testing.T, err error, kind ErrorKind) {
	t.Helper()
	exprErr := requireError(t, err)
	require.Equal(t, kind, exprErr.Kind, "unexpected kind for error %v", err)
}

// requireKindError asserts that err is an *Error of kind and returns it, so tests can also check its position and
// message.
func requireKindError(t *testing.T, err error, kind ErrorKind) *Error {
	t.Helper()
	requireKind(t, err, kind)
	return requireError(t, err)
}

// decode parses text as a source record the way the engine does: with strictjson, numbers as json.Number with their
// original token, and without the I-JSON number and noncharacter rules or the Registry size limits.
func decode(t *testing.T, text string) any {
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
	require.NoError(t, err, "record %q must decode", text)
	return value
}

// evalJSON compiles text for scope, evaluates it against the decoded source and item, and returns the JSON result and
// error.
func evalJSON(t *testing.T, scope Scope, text string, source, item any) (any, error) {
	t.Helper()
	return mustCompile(t, scope, text).EvalJSON(source, item)
}

// jsonInt returns the JSON number token of an int result, as [Program.EvalJSON] writes it.
func jsonInt(value int64) json.Number {
	return json.Number(strconv.FormatInt(value, 10))
}
