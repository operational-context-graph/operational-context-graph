package strictjson

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
)

// permissiveOptions returns the most permissive valid options: every limit is NoLimit and both relaxing switches are on.
// Tests use it to show that the fixed text checks survive the loosest configuration.
func permissiveOptions() Options {
	return Options{
		MaxBytes:              NoLimit,
		MaxDepth:              NoLimit,
		MaxObjectMembers:      NoLimit,
		MaxArrayEntries:       NoLimit,
		MaxStringBytes:        NoLimit,
		AllowNoncharacters:    true,
		AllowUnboundedNumbers: true,
	}
}

// nested returns a document with levels nested arrays around one scalar. The scalar sits at depth levels.
func nested(levels int) string {
	return strings.Repeat("[", levels) + "0" + strings.Repeat("]", levels)
}

// members returns an object document with count members, each holding the number 0.
func members(count int) string {
	fields := make([]string, count)
	for index := range fields {
		fields[index] = `"f` + strconv.Itoa(index) + `":0`
	}
	return "{" + strings.Join(fields, ",") + "}"
}

// entries returns an array document with count entries, each holding the number 0.
func entries(count int) string {
	if count == 0 {
		return "[]"
	}
	return "[" + strings.Repeat("0,", count-1) + "0]"
}

// TestDefaultOptionsMatchRegistryProfile pins DefaultOptions to the shared Registry limits.
// The Registry packages rely on this profile, so any drift would change artifact validation.
func TestDefaultOptionsMatchRegistryProfile(t *testing.T) {
	// Assert that the defaults equal the shared constants and keep both relaxing switches off.
	assert.Equal(t, Options{
		MaxBytes:         schemaartifacts.MaxArtifactBytes,
		MaxDepth:         schemaartifacts.MaxJSONDepth,
		MaxObjectMembers: schemaartifacts.MaxObjectMembers,
		MaxArrayEntries:  schemaartifacts.MaxArrayEntries,
		MaxStringBytes:   schemaartifacts.MaxJSONStringBytes,
	}, DefaultOptions())

	// Assert that both the defaults and the most permissive options pass validation.
	require.NoError(t, DefaultOptions().validate())
	require.NoError(t, permissiveOptions().validate())
}

// TestParseWithOptionsValidatesOptions covers the zero value, zero limits, negative values, and the depth of zero.
// It enforces the rule that an unset field never becomes an unlimited parse.
func TestParseWithOptionsValidatesOptions(t *testing.T) {
	// Setup: one setter per limit field lets the subtests vary a single field of otherwise valid options.
	limitSetters := map[string]func(*Options, int){
		"MaxBytes":         func(o *Options, v int) { o.MaxBytes = v },
		"MaxDepth":         func(o *Options, v int) { o.MaxDepth = v },
		"MaxObjectMembers": func(o *Options, v int) { o.MaxObjectMembers = v },
		"MaxArrayEntries":  func(o *Options, v int) { o.MaxArrayEntries = v },
		"MaxStringBytes":   func(o *Options, v int) { o.MaxStringBytes = v },
	}

	// The zero Options value must fail for both entry points, and must return no value.
	t.Run("zero value", func(t *testing.T) {
		value, err := ParseWithOptions([]byte(`0`), Options{})
		require.ErrorIs(t, err, ErrInvalidOptions)
		assert.Nil(t, value)
		_, err = ObjectWithOptions([]byte(`{}`), Options{})
		require.ErrorIs(t, err, ErrInvalidOptions)
	})

	// Each field rejects negative values other than NoLimit, accepts NoLimit, and rejects zero unless it is the depth.
	for name, set := range limitSetters {
		t.Run(name, func(t *testing.T) {
			// Action: apply values below NoLimit and expect the error to name the field.
			for _, invalid := range []int{-2, -100} {
				options := DefaultOptions()
				set(&options, invalid)
				_, err := ParseWithOptions([]byte(`0`), options)
				require.ErrorIs(t, err, ErrInvalidOptions, "value %d", invalid)
				assert.ErrorContains(t, err, name)
			}

			// Action: a zero limit is invalid for every field except MaxDepth, where 0 is a valid depth.
			if name != "MaxDepth" {
				options := DefaultOptions()
				set(&options, 0)
				_, err := ParseWithOptions([]byte(`0`), options)
				require.ErrorIs(t, err, ErrInvalidOptions, "zero limit")
			}

			// Action: NoLimit is valid for every field.
			options := DefaultOptions()
			set(&options, NoLimit)
			_, err := ParseWithOptions([]byte(`0`), options)
			require.NoError(t, err)
		})
	}

	// Invalid options must win over invalid input, because the options check runs first.
	t.Run("invalid options win over invalid input", func(t *testing.T) {
		_, err := ParseWithOptions(nil, Options{})
		require.ErrorIs(t, err, ErrInvalidOptions)
	})

	// A depth of 0 admits a scalar root and an empty container, but no value inside a container.
	t.Run("zero depth with scalar root", func(t *testing.T) {
		options := DefaultOptions()
		options.MaxDepth = 0
		value, err := ParseWithOptions([]byte(`7`), options)
		require.NoError(t, err)
		assert.Equal(t, json.Number("7"), value)
		_, err = ParseWithOptions([]byte(`{}`), options)
		require.NoError(t, err, "an empty container holds no deeper value")
		_, err = ParseWithOptions([]byte(`[0]`), options)
		require.ErrorIs(t, err, ErrDepth)
	})
}

// TestParseWithOptionsRelaxations checks that each relaxing option admits its values with the original token and that
// the default profile still rejects them. It also shows that the two relaxing options stay independent.
func TestParseWithOptionsRelaxations(t *testing.T) {
	// Noncharacters as literals, escapes, a surrogate pair that decodes to one, and a member name.
	t.Run("noncharacters", func(t *testing.T) {
		for _, input := range []string{`"\ufdd0"`, `"` + "\uffff" + `"`, `"\ud83f\udffe"`, `{"\ufffe":1}`} {
			// Assert the default profile rejects the value as invalid Unicode.
			_, err := Parse([]byte(input))
			require.ErrorIs(t, err, ErrUnicode, input)

			// Action: allow noncharacters and expect the value to parse.
			options := DefaultOptions()
			options.AllowNoncharacters = true
			value, err := ParseWithOptions([]byte(input), options)
			require.NoError(t, err, input)
			assert.NotNil(t, value)
		}

		// The decoded string must equal the noncharacter, also under tight limits.
		value, err := ParseWithOptions([]byte(`"\ufdd0"`), Options{
			MaxBytes: 10, MaxDepth: 0, MaxObjectMembers: 1, MaxArrayEntries: 1, MaxStringBytes: 10, AllowNoncharacters: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "\ufdd0", value)
	})

	// Integers beyond the safe range and numbers that overflow binary64 keep their original spelling.
	t.Run("unbounded numbers", func(t *testing.T) {
		for _, token := range []string{"9007199254740993", "-9007199254740993", "1e400", "-1e400", "1E+400"} {
			// Assert the default profile rejects the number.
			_, err := Parse([]byte(token))
			require.ErrorIs(t, err, ErrNumber, token)

			// Action: allow unbounded numbers, and expect the original token at the root and inside containers.
			options := DefaultOptions()
			options.AllowUnboundedNumbers = true
			value, err := ParseWithOptions([]byte(token), options)
			require.NoError(t, err, token)
			assert.Equal(t, json.Number(token), value)
			value, err = ParseWithOptions([]byte(`{"a":[`+token+`]}`), options)
			require.NoError(t, err, token)
			assert.Equal(t, map[string]any{"a": []any{json.Number(token)}}, value)
		}
	})

	// Each switch must relax only its own check.
	t.Run("relaxations stay independent", func(t *testing.T) {
		options := DefaultOptions()
		options.AllowNoncharacters = true
		_, err := ParseWithOptions([]byte(`1e400`), options)
		require.ErrorIs(t, err, ErrNumber)
		options = DefaultOptions()
		options.AllowUnboundedNumbers = true
		_, err = ParseWithOptions([]byte(`"\ufdd0"`), options)
		require.ErrorIs(t, err, ErrUnicode)
	})

	// The object variant applies the same options and still requires an object at the root.
	t.Run("object variant", func(t *testing.T) {
		object, err := ObjectWithOptions([]byte(`{"a":1e400}`), permissiveOptions())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"a": json.Number("1e400")}, object)
		_, err = ObjectWithOptions([]byte(`[1e400]`), permissiveOptions())
		require.ErrorIs(t, err, ErrMalformed)
	})
}

// TestParseWithOptionsLimits checks every configurable limit at its value, one above it, at a value of 1, and with
// NoLimit. It enforces that each limit maps to its own sentinel and that NoLimit disables only that limit.
func TestParseWithOptionsLimits(t *testing.T) {
	const configured = 5
	// Setup: one case per limit. The build function makes a document of a given size, and the size at the limit
	// equals the limit value in every case.
	tests := []struct {
		name  string
		set   func(*Options, int)
		build func(size int) string
		err   error
	}{
		{
			"bytes",
			func(o *Options, v int) { o.MaxBytes = v },
			func(size int) string { return "0" + strings.Repeat(" ", size-1) },
			ErrTooLarge,
		},
		// A scalar inside n containers sits at depth n.
		{
			"depth",
			func(o *Options, v int) { o.MaxDepth = v },
			nested,
			ErrDepth,
		},
		{
			"object members",
			func(o *Options, v int) { o.MaxObjectMembers = v },
			members,
			ErrObjectMembers,
		},
		{
			"array entries",
			func(o *Options, v int) { o.MaxArrayEntries = v },
			entries,
			ErrArrayEntries,
		},
		{
			"string bytes",
			func(o *Options, v int) { o.MaxStringBytes = v },
			func(size int) string { return `"` + strings.Repeat("a", size) + `"` },
			ErrStringTooLarge,
		},
		{
			"member name bytes",
			func(o *Options, v int) { o.MaxStringBytes = v },
			func(size int) string { return `{"` + strings.Repeat("a", size) + `":0}` },
			ErrStringTooLarge,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Action helper: parse a document of the given size with only the tested limit set.
			parse := func(limit, size int) error {
				options := permissiveOptions()
				test.set(&options, limit)
				_, err := ParseWithOptions([]byte(test.build(size)), options)
				return err
			}

			// Assertions: pass at the limit, fail one above it, and repeat at a limit of 1.
			require.NoError(t, parse(configured, configured), "at the limit")
			require.ErrorIs(t, parse(configured, configured+1), test.err, "one above")
			require.NoError(t, parse(1, 1), "limit of 1")
			require.ErrorIs(t, parse(1, 2), test.err, "limit of 1, one above")

			// Assertion: NoLimit admits a document far above the earlier limit.
			require.NoError(t, parse(NoLimit, configured+1000), "no limit")
		})
	}
}

// TestParseWithOptionsLargeInputs checks the sizes that the Registry profile rejects and relaxed options accept:
// input over 16 MiB, 300 members, 20,000 entries, and a string over 1 MiB.
func TestParseWithOptionsLargeInputs(t *testing.T) {
	// Setup: each case names the sentinel of the default profile and the option that lifts exactly that limit.
	tests := []struct {
		name  string
		input string
		err   error
		relax func(*Options)
	}{
		{"over 16 MiB", "true" + strings.Repeat(" ", schemaartifacts.MaxArtifactBytes-3), ErrTooLarge, func(o *Options) { o.MaxBytes = NoLimit }},
		{"300 members", members(300), ErrObjectMembers, func(o *Options) { o.MaxObjectMembers = NoLimit }},
		{"20000 entries", entries(20000), ErrArrayEntries, func(o *Options) { o.MaxArrayEntries = NoLimit }},
		{"string over 1 MiB", `"` + strings.Repeat("a", schemaartifacts.MaxJSONStringBytes+1) + `"`, ErrStringTooLarge, func(o *Options) { o.MaxStringBytes = NoLimit }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Assertion: the default profile fails with the matching sentinel.
			_, err := Parse([]byte(test.input))
			require.ErrorIs(t, err, test.err)

			// Action: lift only the matching limit and expect success.
			options := DefaultOptions()
			test.relax(&options)
			_, err = ParseWithOptions([]byte(test.input), options)
			require.NoError(t, err)

			// Assertion: lifting an unrelated limit does not help.
			other := DefaultOptions()
			other.MaxDepth = NoLimit
			_, err = ParseWithOptions([]byte(test.input), other)
			require.ErrorIs(t, err, test.err)
		})
	}
}

// TestParseWithOptionsKeepsFixedChecks verifies that the most permissive options keep the checks that no option
// relaxes: empty input, byte order mark, invalid UTF-8, lone surrogates, duplicate members, syntax errors, and
// trailing data. The sentinel must equal the one that Parse reports.
func TestParseWithOptionsKeepsFixedChecks(t *testing.T) {
	// Setup: one invalid input per fixed check with the expected sentinel.
	tests := []struct {
		name  string
		input []byte
		err   error
	}{
		{"nil", nil, ErrMalformed},
		{"empty", []byte{}, ErrMalformed},
		{"whitespace only", []byte(" \n"), ErrMalformed},
		{"byte order mark", append([]byte{0xef, 0xbb, 0xbf}, `{}`...), ErrMalformed},
		{"invalid UTF-8", []byte{'"', 0xff, '"'}, ErrMalformed},
		{"lone high surrogate", []byte(`"\ud800"`), ErrUnicode},
		{"lone low surrogate", []byte(`"\udc00"`), ErrUnicode},
		{"lone surrogate in member name", []byte(`{"\udbff":1}`), ErrUnicode},
		{"reversed surrogates", []byte(`"\udc00\ud800"`), ErrUnicode},
		{"duplicate member", []byte(`{"a":1,"a":2}`), ErrDuplicate},
		{"escaped duplicate member", []byte(`{"a":1,"\u0061":2}`), ErrDuplicate},
		{"syntax error", []byte(`{"a":`), ErrMalformed},
		{"trailing comma", []byte(`[1,]`), ErrMalformed},
		{"trailing value", []byte(`{} {}`), ErrMalformed},
		{"trailing garbage", []byte(`{} !`), ErrMalformed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Assertion: the default profile reports the expected sentinel.
			_, parseErr := Parse(test.input)
			require.ErrorIs(t, parseErr, test.err)

			// Assertion: the permissive options report the same sentinel and return no value.
			value, err := ParseWithOptions(test.input, permissiveOptions())
			require.ErrorIs(t, err, test.err)
			assert.Nil(t, value)
		})
	}
}

// TestParseWithOptionsUnlimitedDepth checks the nesting bound that remains with a depth of NoLimit.
// The bound protects the caller from unbounded recursion, so it must fail with an error and not crash.
func TestParseWithOptionsUnlimitedDepth(t *testing.T) {
	options := permissiveOptions()

	// Assertion: the default profile still fails above its depth of 64.
	_, err := Parse([]byte(nested(schemaartifacts.MaxJSONDepth + 1)))
	require.ErrorIs(t, err, ErrDepth)

	// Assertion: 10,000 levels pass.
	value, err := ParseWithOptions([]byte(nested(10000)), options)
	require.NoError(t, err)
	assert.NotNil(t, value)

	// Assertion: 10,001 levels fail with ErrMalformed, which comes from the JSON token reader, not from ErrDepth.
	value, err = ParseWithOptions([]byte(nested(10001)), options)
	require.ErrorIs(t, err, ErrMalformed)
	assert.Nil(t, value)
	assert.NotErrorIs(t, err, ErrDepth)

	// Assertion: objects nest through the same bound.
	object := strings.Repeat(`{"a":`, 10001) + "0" + strings.Repeat("}", 10001)
	_, err = ParseWithOptions([]byte(object), options)
	require.ErrorIs(t, err, ErrMalformed)
}

// parseOutcome records the result of one ParseWithOptions call for comparison between runs.
type parseOutcome struct {
	value any
	err   error
}

// TestParseWithOptionsConcurrent calls ParseWithOptions from 64 goroutines that share one Options value.
// It enforces that the options are read-only and that every outcome equals its sequential outcome. Run it under -race.
func TestParseWithOptionsConcurrent(t *testing.T) {
	// Setup: a mix of valid and invalid inputs, including large ones that take longer to parse.
	options := permissiveOptions()
	inputs := []string{
		`{"a":[1,2,3],"b":"x"}`,
		`9007199254740993`,
		`1e400`,
		`"\ufdd0"`,
		`null`,
		`{"a":1,"a":2}`,
		`"\ud800"`,
		``,
		`{`,
		`[1,]`,
		nested(500),
		members(300),
		entries(20000),
	}

	// Action: compute the sequential outcome of every input first.
	want := make([]parseOutcome, len(inputs))
	for index, input := range inputs {
		value, err := ParseWithOptions([]byte(input), options)
		want[index] = parseOutcome{value, err}
	}

	// Action: start all workers on one signal. Each worker rotates its start index, so workers hit different inputs.
	const workers = 64
	got := make([][]parseOutcome, workers)
	var group sync.WaitGroup
	start := make(chan struct{})
	for worker := range workers {
		group.Go(func() {
			<-start
			results := make([]parseOutcome, len(inputs))
			for offset := range inputs {
				index := (offset + worker) % len(inputs)
				value, err := ParseWithOptions([]byte(inputs[index]), options)
				results[index] = parseOutcome{value, err}
			}
			got[worker] = results
		})
	}
	close(start)
	group.Wait()

	// Assertions: every concurrent outcome equals the sequential one, and the shared options stay unchanged.
	for worker := range workers {
		for index := range inputs {
			assert.Equal(t, want[index].value, got[worker][index].value, "worker %d input %d", worker, index)
			assert.Equal(t, want[index].err, got[worker][index].err, "worker %d input %d", worker, index)
		}
	}
	assert.Equal(t, permissiveOptions(), options, "options stay unchanged")
}

// TestDelegationEqualsDefaultOptions checks that Parse and Object equal the options-based functions with
// DefaultOptions. The Registry packages call Parse and Object, so this keeps their behavior unchanged.
func TestDelegationEqualsDefaultOptions(t *testing.T) {
	// Setup: valid and invalid inputs that hit the number, Unicode, duplicate, empty, depth, member, and shape checks.
	for _, input := range []string{
		`{"a":[1,"b",null]}`,
		`1e400`,
		`"\ufdd0"`,
		`{"a":1,"a":2}`,
		``,
		nested(65),
		members(257),
		`[1]`,
	} {
		// Assertion: Parse and ParseWithOptions agree on value and error.
		want, wantErr := Parse([]byte(input))
		got, gotErr := ParseWithOptions([]byte(input), DefaultOptions())
		assert.Equal(t, want, got, input)
		assert.Equal(t, wantErr, gotErr, input)

		// Assertion: Object and ObjectWithOptions agree on value and error.
		wantObject, wantObjectErr := Object([]byte(input))
		gotObject, gotObjectErr := ObjectWithOptions([]byte(input), DefaultOptions())
		assert.Equal(t, wantObject, gotObject, input)
		assert.Equal(t, wantObjectErr, gotObjectErr, input)
	}
}
