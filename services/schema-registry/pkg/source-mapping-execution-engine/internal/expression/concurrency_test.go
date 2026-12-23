package expression

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outcome is the result of one evaluation, so concurrent and sequential evaluations compare in one assertion.
type outcome struct {
	value any       // value is the JSON result of a successful evaluation.
	kind  ErrorKind // kind is the error kind of a failed evaluation, or 0 on success.
}

// evaluate runs program against source and item and returns the outcome.
func evaluate(program *Program, source, item any) outcome {
	value, err := program.EvalJSON(source, item)
	if err != nil {
		exprErr, ok := errors.AsType[*Error](err)
		if !ok {
			return outcome{kind: -1}
		}
		return outcome{kind: exprErr.Kind}
	}
	return outcome{value: value}
}

// TestProgramConcurrentEvaluation verifies that one compiled program evaluates correctly from 64 goroutines with
// different activations. Each goroutine gets its own source and item, including inputs that fail with a CEL error, an
// unconvertible number, and a non-JSON result. Run with -race, the test also shows that evaluation shares no mutable
// state between calls.
func TestProgramConcurrentEvaluation(t *testing.T) {
	// Compile one iteration program that reads both variables, uses the adapters, and can fail in several ways.
	program := mustCompile(t, ScopeIteration,
		"{'id': source.id, 'name': item.name.upperAscii(), 'rate': 1000.0 / double(item.speed), 'tags': source.tags + [item.name]}")

	// Build distinct inputs, and compute their sequential outcomes first.
	const goroutines = 64
	sources := make([]any, goroutines)
	items := make([]any, goroutines)
	want := make([]outcome, goroutines)
	for i := range goroutines {
		sources[i] = decode(t, fmt.Sprintf(`{"id": %d, "tags": ["t%d"]}`, i, i))
		switch i % 4 {
		case 0:
			items[i] = decode(t, fmt.Sprintf(`{"name": "eth%d", "speed": %d}`, i, (i+1)*100))
		case 1:
			// The member speed is missing, which raises a CEL error.
			items[i] = decode(t, fmt.Sprintf(`{"name": "eth%d"}`, i))
		case 2:
			// The member speed cannot be converted to a CEL number.
			items[i] = decode(t, fmt.Sprintf(`{"name": "eth%d", "speed": 1e400}`, i))
		case 3:
			// The speed is zero, so the division gives an infinity, which is not a JSON value.
			items[i] = decode(t, fmt.Sprintf(`{"name": "eth%d", "speed": 0.0}`, i))
		}
		want[i] = evaluate(program, sources[i], items[i])
	}

	// Check that the sequential outcomes cover every outcome kind, so the concurrent run is meaningful.
	assert.Zero(t, want[0].kind)
	assert.Equal(t, KindExpression, want[1].kind)
	assert.Equal(t, KindNumber, want[2].kind)
	assert.Equal(t, KindResultType, want[3].kind)

	// Evaluate the same program from all goroutines at once, each with its own activation.
	got := make([]outcome, goroutines)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Go(func() {
			<-start
			got[i] = evaluate(program, sources[i], items[i])
		})
	}
	close(start)
	wg.Wait()

	// Every concurrent outcome equals its sequential outcome.
	for i := range goroutines {
		require.Equal(t, want[i], got[i], "goroutine %d", i)
	}
}

// TestProgramConcurrentSharedRecord verifies that one decoded record serves concurrent evaluations of one program.
// The adapters only read the shared tree, so the race detector reports no race and every result equals the
// sequential result.
func TestProgramConcurrentSharedRecord(t *testing.T) {
	// Compile a program that reads, compares, and returns parts of the shared record.
	program := mustCompile(t, ScopeTransformation,
		"{'obj': source.obj, 'eq': source.obj == {'b': [1, 2], 'a': 'x'}, 'in': 2 in source.obj.b, 'size': size(source)}")
	record := decode(t, `{"obj": {"a": "x", "b": [1, 2]}, "other": 1.5}`)
	want := evaluate(program, record, nil)
	require.Zero(t, want.kind)

	// Evaluate from many goroutines with the same record.
	const goroutines = 64
	got := make([]outcome, goroutines)
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Go(func() {
			got[i] = evaluate(program, record, nil)
		})
	}
	wg.Wait()

	// Every result equals the sequential result, and the record is unchanged.
	for i := range goroutines {
		require.Equal(t, want, got[i], "goroutine %d", i)
	}
	assert.Equal(t, decode(t, `{"obj": {"a": "x", "b": [1, 2]}, "other": 1.5}`), record)
}
