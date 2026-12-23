package profiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stepOutcome is the result of one step application, so concurrent, sequential, and time zone runs compare in one
// assertion.
type stepOutcome struct {
	value   any    // value is the result of a successful application.
	message string // message is the error message of a failed application, or empty on success.
}

// bindRFC3339UTC binds rfc3339-utc from the built-in profile without arguments and fails the test on any error. It
// reads the function through the registry, so the tests cover the same lookup path as the compiler.
func bindRFC3339UTC(t *testing.T) Step {
	t.Helper()
	profile, found := Builtin().Profile(DefaultID)
	require.True(t, found)
	function, found := profile.Function(RFC3339UTCName)
	require.True(t, found)
	step, err := function.Bind(nil)
	require.NoError(t, err)
	return step
}

// apply applies step to value and returns the outcome. A failure that is not an *Error of rfc3339-utc becomes a
// distinct message, so assertions on outcomes also check the error type.
func apply(step Step, value any) stepOutcome {
	result, err := step.Apply(value)
	if err == nil {
		return stepOutcome{value: result}
	}
	functionErr, ok := errors.AsType[*Error](err)
	if !ok || functionErr.Function != RFC3339UTCName {
		return stepOutcome{message: "unexpected error type"}
	}
	return stepOutcome{message: functionErr.Message}
}

// requireAccepted asserts that step converts input to want.
func requireAccepted(t *testing.T, step Step, input, want string) {
	t.Helper()
	result, err := step.Apply(input)
	require.NoError(t, err, "input %q must be accepted", input)
	assert.Equal(t, want, result, "input %q", input)
}

// requireRejected asserts that step rejects input with an *Error of rfc3339-utc whose message never contains the
// input. The engine reports this error with diagnostic category function, and diagnostics must not leak source values.
func requireRejected(t *testing.T, step Step, input any) {
	t.Helper()
	result, err := step.Apply(input)
	require.Error(t, err, "input %#v must be rejected", input)
	assert.Nil(t, result)
	functionErr, ok := errors.AsType[*Error](err)
	require.True(t, ok, "error %v must be an *Error", err)
	assert.Equal(t, RFC3339UTCName, functionErr.Function)
	assert.NotEmpty(t, functionErr.Message)
	if text, isString := input.(string); isString && strings.TrimSpace(text) != "" {
		assert.NotContains(t, err.Error(), strings.TrimSpace(text))
	}
}

// TestRFC3339UTCSpecScenarios verifies every scenario of the requirements "rfc3339-utc input" and "rfc3339-utc output"
// of the source-mapping-execution-profiles spec. The function accepts a valid RFC 3339 date-time except a leap second,
// and returns the same instant in UTC with an uppercase T and Z and a trimmed fraction of at most nine digits.
func TestRFC3339UTCSpecScenarios(t *testing.T) {
	step := bindRFC3339UTC(t)

	accepted := []struct {
		name  string
		input string
		want  string
	}{
		{name: "offset timestamp", input: "2026-09-23T10:15:00+02:00", want: "2026-09-23T08:15:00Z"},
		{name: "unknown local offset", input: "2026-09-23T08:15:00-00:00", want: "2026-09-23T08:15:00Z"},
		{name: "lowercase separators", input: "2026-09-23t08:15:00z", want: "2026-09-23T08:15:00Z"},
		{name: "largest positive offset", input: "2026-09-23T08:15:00+23:59", want: "2026-09-22T08:16:00Z"},
		{name: "largest negative offset", input: "2026-09-23T08:15:00-23:59", want: "2026-09-24T08:14:00Z"},
		{name: "fraction is trimmed", input: "2026-09-23T10:15:00.500000+02:00", want: "2026-09-23T08:15:00.5Z"},
		{name: "maximum fraction precision", input: "2026-09-23T08:15:00.123456789Z", want: "2026-09-23T08:15:00.123456789Z"},
		{name: "fraction above the precision limit", input: "2026-09-23T08:15:00.1234567895Z", want: "2026-09-23T08:15:00.123456789Z"},
		{name: "zero fraction", input: "2026-09-23T08:15:00.000Z", want: "2026-09-23T08:15:00Z"},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			// Apply the step and compare the normalized UTC text.
			requireAccepted(t, step, tt.input, tt.want)
		})
	}

	rejected := []struct {
		name  string
		input any
	}{
		// Offset range boundaries.
		{name: "offset +24:00", input: "2026-09-23T08:15:00+24:00"},
		{name: "offset -24:00", input: "2026-09-23T08:15:00-24:00"},
		{name: "offset +02:60", input: "2026-09-23T08:15:00+02:60"},

		// Non-string or null input. Decoded JSON numbers are json.Number values.
		{name: "null", input: nil},
		{name: "number", input: json.Number("20260923")},
		{name: "boolean", input: true},
		{name: "array", input: []any{"2026-09-23T08:15:00Z"}},
		{name: "object", input: map[string]any{"at": "2026-09-23T08:15:00Z"}},

		// Lexical forms outside RFC 3339.
		{name: "comma fraction separator", input: "2026-09-23T08:15:00,5Z"},
		{name: "fraction separator without digits", input: "2026-09-23T08:15:00.Z"},
		{name: "single-digit hour", input: "2026-09-23T8:15:00Z"},
		{name: "single-digit minute", input: "2026-09-23T08:5:00Z"},
		{name: "single-digit second", input: "2026-09-23T08:15:0Z"},
		{name: "space instead of T", input: "2026-09-23 08:15:00Z"},
		{name: "offset without colon", input: "2026-09-23T08:15:00+0200"},
		{name: "zone name UTC", input: "2026-09-23T08:15:00UTC"},
		{name: "five-digit year", input: "12026-09-23T08:15:00Z"},
		{name: "non-ASCII digits", input: "٢٠٢٦-09-23T08:15:00Z"},
		{name: "fullwidth digits", input: "２０２６-09-23T08:15:00Z"},
		{name: "leading space", input: " 2026-09-23T08:15:00Z"},
		{name: "trailing space", input: "2026-09-23T08:15:00Z "},
		{name: "trailing line feed", input: "2026-09-23T08:15:00Z\n"},
		{name: "leading tab", input: "\t2026-09-23T08:15:00Z"},

		// Values outside RFC 3339 ranges.
		{name: "empty string", input: ""},
		{name: "date without time", input: "2026-09-23"},
		{name: "time without offset", input: "2026-09-23T08:15:00"},
		{name: "February 30", input: "2026-02-30T00:00:00Z"},
		{name: "February 29 in a non-leap year", input: "2026-02-29T00:00:00Z"},
		{name: "month 13", input: "2026-13-01T00:00:00Z"},
		{name: "hour 24", input: "2026-09-23T24:00:00Z"},
		{name: "minute 60", input: "2026-09-23T08:60:00Z"},

		// Leap second.
		{name: "leap second", input: "2026-12-31T23:59:60Z"},

		// Year overflow after conversion.
		{name: "year below 0000 in UTC", input: "0000-01-01T00:30:00+01:00"},
		{name: "year above 9999 in UTC", input: "9999-12-31T23:30:00-01:00"},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			// Apply the step and assert a function error without the input text.
			requireRejected(t, step, tt.input)
		})
	}
}

// TestRFC3339UTCBoundaries verifies the boundaries of rfc3339-utc: fraction precision, the year range before and after
// conversion, leap years, offset ranges, separator case, the lenient forms that time.Parse alone accepts, a trailing
// line feed, and the leap second. Profile ocg-default-v1 is immutable, so these results must never change, also not
// after a Go upgrade that changes time.Parse.
func TestRFC3339UTCBoundaries(t *testing.T) {
	step := bindRFC3339UTC(t)

	accepted := []struct {
		name  string
		input string
		want  string
	}{
		// Fraction precision: nine digits stay, further digits are truncated and never rounded.
		{name: "nine fraction digits", input: "2026-09-23T08:15:00.123456789Z", want: "2026-09-23T08:15:00.123456789Z"},
		{name: "ten fraction digits", input: "2026-09-23T08:15:00.1234567895Z", want: "2026-09-23T08:15:00.123456789Z"},
		{name: "eleven fraction digits", input: "2026-09-23T08:15:00.12345678999Z", want: "2026-09-23T08:15:00.123456789Z"},
		{name: "truncation never carries", input: "2026-12-31T23:59:59.9999999999Z", want: "2026-12-31T23:59:59.999999999Z"},
		{name: "one fraction digit", input: "2026-09-23T08:15:00.1Z", want: "2026-09-23T08:15:00.1Z"},
		{name: "trailing fraction zeros", input: "2026-09-23T08:15:00.100000000Z", want: "2026-09-23T08:15:00.1Z"},
		{name: "zero fraction", input: "2026-09-23T08:15:00.000Z", want: "2026-09-23T08:15:00Z"},

		// Year range, including conversions that stay inside it.
		{name: "year 0000", input: "0000-01-01T00:00:00Z", want: "0000-01-01T00:00:00Z"},
		{name: "year 9999", input: "9999-12-31T23:59:59.999999999Z", want: "9999-12-31T23:59:59.999999999Z"},
		{name: "year 0000 after conversion", input: "0000-01-01T01:30:00+01:00", want: "0000-01-01T00:30:00Z"},
		{name: "year 9999 after conversion", input: "9999-12-31T22:30:00-01:00", want: "9999-12-31T23:30:00Z"},

		// February 29 in leap years, including the century rule and year 0000 of the proleptic Gregorian calendar.
		{name: "February 29 in 2024", input: "2024-02-29T00:00:00Z", want: "2024-02-29T00:00:00Z"},
		{name: "February 29 in 2000", input: "2000-02-29T12:00:00Z", want: "2000-02-29T12:00:00Z"},
		{name: "February 29 in 0000", input: "0000-02-29T00:00:00Z", want: "0000-02-29T00:00:00Z"},
		{name: "conversion into February 29", input: "2024-03-01T00:30:00+01:00", want: "2024-02-29T23:30:00Z"},

		// Offset range boundaries and the zero offsets.
		{name: "offset +23:59", input: "2026-09-23T08:15:00+23:59", want: "2026-09-22T08:16:00Z"},
		{name: "offset -23:59", input: "2026-09-23T08:15:00-23:59", want: "2026-09-24T08:14:00Z"},
		{name: "offset -00:00", input: "2026-09-23T08:15:00-00:00", want: "2026-09-23T08:15:00Z"},
		{name: "offset +00:00", input: "2026-09-23T08:15:00+00:00", want: "2026-09-23T08:15:00Z"},
		{name: "offset with minutes", input: "2026-09-23T13:45:00+05:30", want: "2026-09-23T08:15:00Z"},

		// Separator case: RFC 3339 allows lowercase t and z, also mixed with uppercase.
		{name: "lowercase t and z", input: "2026-09-23t08:15:00z", want: "2026-09-23T08:15:00Z"},
		{name: "lowercase t, uppercase Z", input: "2026-09-23t08:15:00Z", want: "2026-09-23T08:15:00Z"},
		{name: "uppercase T, lowercase z", input: "2026-09-23T08:15:00z", want: "2026-09-23T08:15:00Z"},
		{name: "lowercase t with offset", input: "2026-09-23t10:15:00.5+02:00", want: "2026-09-23T08:15:00.5Z"},

		// Range maxima that time.Parse checks.
		{name: "last second of a day", input: "2026-12-31T23:59:59Z", want: "2026-12-31T23:59:59Z"},
		{name: "day 31", input: "2026-01-31T00:00:00Z", want: "2026-01-31T00:00:00Z"},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			// Apply the step and compare the normalized UTC text.
			requireAccepted(t, step, tt.input, tt.want)
		})
	}

	rejected := []struct {
		name  string
		input string
	}{
		// Year range after conversion.
		{name: "year 0000 minus one minute", input: "0000-01-01T00:00:00+00:01"},
		{name: "year 0000 with largest offset", input: "0000-01-01T23:58:00+23:59"},
		{name: "year 9999 plus one minute", input: "9999-12-31T23:59:00-00:01"},
		{name: "year 9999 with largest offset", input: "9999-12-31T00:01:00-23:59"},

		// February 29 in non-leap years, including the century rule.
		{name: "February 29 in 2026", input: "2026-02-29T00:00:00Z"},
		{name: "February 29 in 1900", input: "1900-02-29T00:00:00Z"},
		{name: "day 31 in a 30-day month", input: "2026-04-31T00:00:00Z"},
		{name: "day 00", input: "2026-09-00T00:00:00Z"},
		{name: "month 00", input: "2026-00-01T00:00:00Z"},

		// Offsets outside their ranges, which time.Parse alone accepts.
		{name: "offset +24:00", input: "2026-09-23T08:15:00+24:00"},
		{name: "offset -24:00", input: "2026-09-23T08:15:00-24:00"},
		{name: "offset +02:60", input: "2026-09-23T08:15:00+02:60"},
		{name: "offset -02:60", input: "2026-09-23T08:15:00-02:60"},
		{name: "offset with seconds", input: "2026-09-23T08:15:00+02:00:00"},
		{name: "offset with single-digit hour", input: "2026-09-23T08:15:00+2:00"},

		// Lenient forms of time.Parse.
		{name: "comma fraction", input: "2026-09-23T08:15:00,5Z"},
		{name: "single-digit hour", input: "2026-09-23T8:15:00Z"},
		{name: "single-digit hour with offset", input: "2026-09-23T8:15:00+02:00"},

		// Other separators and surrounding text.
		{name: "doubled zone letter", input: "2026-09-23T08:15:00zz"},
		{name: "mixed-case UTC suffix", input: "2026-09-23T08:15:00Zz"},
		{name: "trailing line feed", input: "2026-09-23T08:15:00Z\n"},
		{name: "trailing carriage return", input: "2026-09-23T08:15:00Z\r"},
		{name: "leading line feed", input: "\n2026-09-23T08:15:00Z"},
		{name: "embedded NUL", input: "2026-09-23T08:15:00Z\x00"},

		// Leap seconds, which RFC 3339 allows and the profile rejects.
		{name: "leap second", input: "2026-12-31T23:59:60Z"},
		{name: "leap second with fraction", input: "2026-12-31T23:59:60.5Z"},
		{name: "leap second with offset", input: "2027-01-01T00:59:60+01:00"},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			// Apply the step and assert a function error without the input text.
			requireRejected(t, step, tt.input)
		})
	}
}

// TestRFC3339UTCSameInstant verifies that inputs that denote the same instant give the same result, so every equal
// input has one canonical form.
func TestRFC3339UTCSameInstant(t *testing.T) {
	step := bindRFC3339UTC(t)

	// Apply the step to several spellings of one instant and compare each result with the canonical form.
	for _, input := range []string{
		"2026-09-23T08:15:00.5Z",
		"2026-09-23t08:15:00.500z",
		"2026-09-23T10:15:00.50+02:00",
		"2026-09-23T03:15:00.500000000-05:00",
		"2026-09-24T08:14:00.5+23:59",
		"2026-09-23T08:15:00.5-00:00",
	} {
		requireAccepted(t, step, input, "2026-09-23T08:15:00.5Z")
	}
}

// TestRFC3339UTCDoesNotChangeInput verifies that a step leaves its input unchanged and returns a new value. Steps
// receive values from a shared source record, so a change would break concurrent evaluations.
func TestRFC3339UTCDoesNotChangeInput(t *testing.T) {
	step := bindRFC3339UTC(t)

	// Apply the step to a container value, which fails, and check that the container is unchanged.
	input := map[string]any{"at": "2026-09-23T08:15:00Z"}
	requireRejected(t, step, input)
	assert.Equal(t, map[string]any{"at": "2026-09-23T08:15:00Z"}, input)

	// Apply the step to a string and check that the original variable is unchanged.
	text := "2026-09-23t10:15:00+02:00"
	requireAccepted(t, step, text, "2026-09-23T08:15:00Z")
	assert.Equal(t, "2026-09-23t10:15:00+02:00", text)
}

// TestRFC3339UTCBind verifies the argument binding of rfc3339-utc. The function takes no arguments, and the language
// specification makes an absent args member equal to an empty object. Any named argument fails at compilation, which
// the engine reports with category function at /rules/<index>/transform/args.
func TestRFC3339UTCBind(t *testing.T) {
	profile, found := Builtin().Profile(DefaultID)
	require.True(t, found)
	function, found := profile.Function(RFC3339UTCName)
	require.True(t, found)

	accepted := []struct {
		name string
		args map[string]any
	}{
		{name: "absent args", args: nil},
		{name: "empty args", args: map[string]any{}},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			// Bind the step and check that it works.
			step, err := function.Bind(tt.args)
			require.NoError(t, err)
			require.NotNil(t, step)
			requireAccepted(t, step, "2026-09-23T10:15:00+02:00", "2026-09-23T08:15:00Z")
		})
	}

	rejected := []struct {
		name string
		args map[string]any
	}{
		{name: "string argument", args: map[string]any{"zone": "Europe/Berlin"}},
		{name: "null argument", args: map[string]any{"zone": nil}},
		{name: "empty argument name", args: map[string]any{"": "x"}},
		{name: "two arguments", args: map[string]any{"zone": "UTC", "precision": json.Number("3")}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			// Bind the step and assert a function error that names the problem but not the argument values.
			step, err := function.Bind(tt.args)
			require.Error(t, err)
			assert.Nil(t, step)
			functionErr, ok := errors.AsType[*Error](err)
			require.True(t, ok)
			assert.Equal(t, RFC3339UTCName, functionErr.Function)
			assert.Equal(t, "function accepts no arguments", functionErr.Message)
			assert.NotContains(t, err.Error(), "Europe/Berlin")
		})
	}
}

// rfc3339UTCInputs returns valid and invalid inputs of rfc3339-utc that cover every success and failure path. Tests
// that compare runs use them, so each run covers the same paths.
func rfc3339UTCInputs() []any {
	return []any{
		"2026-09-23T10:15:00+02:00",
		"2026-09-23t08:15:00.123456789z",
		"2026-09-23T08:15:00.1234567895-23:59",
		"2024-02-29T00:00:00+05:45",
		"0000-01-01T01:00:00+01:00",
		"2026-09-23T08:15:00,5Z",
		"2026-09-23T08:15:00+24:00",
		"2026-02-29T00:00:00Z",
		"2026-12-31T23:59:60Z",
		"9999-12-31T23:30:00-01:00",
		"",
		nil,
		json.Number("1"),
		[]any{},
	}
}

// TestRFC3339UTCConcurrentApply verifies that one bound rfc3339-utc step is safe for concurrent use. 64 goroutines
// apply the step at the same time to valid and invalid inputs. Run with -race, the test shows that the step shares no
// mutable state, and each outcome must equal the sequential outcome for its input.
func TestRFC3339UTCConcurrentApply(t *testing.T) {
	step := bindRFC3339UTC(t)
	inputs := rfc3339UTCInputs()

	// Compute the sequential outcome of every goroutine's input first, and check that both outcome kinds occur.
	const goroutines = 64
	want := make([]stepOutcome, goroutines)
	var accepted, rejected int
	for i := range goroutines {
		want[i] = apply(step, inputs[i%len(inputs)])
		if want[i].message == "" {
			accepted++
		} else {
			rejected++
		}
	}
	require.Positive(t, accepted)
	require.Positive(t, rejected)

	// Start all goroutines at once, so the applications overlap, and collect each outcome in its own slot.
	got := make([]stepOutcome, goroutines)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Go(func() {
			<-start
			got[i] = apply(step, inputs[i%len(inputs)])
		})
	}
	close(start)
	wg.Wait()

	// Compare every concurrent outcome with its sequential outcome.
	for i := range goroutines {
		assert.Equal(t, want[i], got[i], "goroutine %d", i)
	}
}

// TestRFC3339UTCIgnoresProcessTimeZone verifies that rfc3339-utc never depends on the process time zone. time.Parse
// would return the Local location when an offset matches it, so the test sets time.Local to zones whose offsets the
// inputs use, and requires identical results. The test changes time.Local, so it MUST NOT run in parallel with other
// tests.
func TestRFC3339UTCIgnoresProcessTimeZone(t *testing.T) {
	step := bindRFC3339UTC(t)
	inputs := rfc3339UTCInputs()

	// Restore the process time zone after the test, also when an assertion fails.
	original := time.Local
	t.Cleanup(func() { time.Local = original })

	// Record the outcomes with the process time zone set to UTC.
	time.Local = time.UTC
	want := make([]stepOutcome, len(inputs))
	for i, input := range inputs {
		want[i] = apply(step, input)
	}
	assert.Equal(t, stepOutcome{value: "2026-09-23T08:15:00Z"}, want[0])

	// Repeat the run in zones that match input offsets and in zones that match none.
	for _, zone := range []*time.Location{
		time.FixedZone("UTC+02:00", 2*60*60),
		time.FixedZone("UTC+05:45", 5*60*60+45*60),
		time.FixedZone("UTC-23:59", -(23*60*60 + 59*60)),
		time.FixedZone("UTC-10:00", -10*60*60),
	} {
		t.Run(zone.String(), func(t *testing.T) {
			// Set the process time zone and apply the step to every input again.
			time.Local = zone
			for i, input := range inputs {
				assert.Equal(t, want[i], apply(step, input), fmt.Sprintf("input %#v", input))
			}
		})
	}
}
