package sourcemappingexecutionengine

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// secretMember is a member name that the failing records of the tests contain. Diagnostics of category source-record
// must never contain it, because they never quote member names of the record.
const secretMember = "secret-member"

// parseRecord parses record with a new engine and a background context.
func parseRecord(t *testing.T, record []byte) (*SourceRecord, error) {
	t.Helper()
	return NewEngine().ParseRecord(t.Context(), record)
}

// mustParseRecord parses record with a new engine, fails the test on error, and returns the parsed record.
func mustParseRecord(t *testing.T, record string) *SourceRecord {
	t.Helper()
	parsed, err := parseRecord(t, []byte(record))
	require.NoError(t, err)
	require.NotNil(t, parsed)
	require.True(t, parsed.parsed)
	return parsed
}

// nestedArrays returns a JSON text with levels nested arrays around the number 0.
func nestedArrays(levels int) string {
	return strings.Repeat("[", levels) + "0" + strings.Repeat("]", levels)
}

// TestNewEngine verifies that NewEngine returns a non-nil engine on every call.
func TestNewEngine(t *testing.T) {
	// Construct two engines.
	first, second := NewEngine(), NewEngine()

	// Each call returns a non-nil engine.
	require.NotNil(t, first)
	require.NotNil(t, second)
}

// TestSourceRecordExposesNoExportedField verifies the requirement "Shared parsed source records": callers cannot reach
// or change the content of a parsed record, because neither SourceRecord nor Engine has an exported field.
func TestSourceRecordExposesNoExportedField(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[SourceRecord](), reflect.TypeFor[Engine]()} {
		// Inspect every field of the type, including fields that later versions add.
		for field := range typ.Fields() {
			assert.False(t, field.IsExported(), "%s has the exported field %s", typ.Name(), field.Name)
		}
	}
}

// TestParseRecordValid verifies the requirement "Source record parsing" for valid input: every JSON value that the
// data model of the language specification allows parses, and the handle holds the decoded value with numbers as
// json.Number with their original token. It covers the scenario "Valid record with large numbers".
func TestParseRecordValid(t *testing.T) {
	cases := []struct {
		name   string
		record string
		want   any
	}{
		{
			"object",
			`{"asset": {"serial_no": "SN-42", "tags": ["a", "b"]}}`,
			map[string]any{
				"asset": map[string]any{"serial_no": "SN-42", "tags": []any{"a", "b"}},
			},
		},
		{
			"array",
			`[1, "two", true, null]`,
			[]any{json.Number("1"), "two", true, nil},
		},
		{
			"string",
			`"text"`,
			"text",
		},
		{
			"number",
			`-0.50`,
			json.Number("-0.50"),
		},
		{
			"true",
			`true`,
			true,
		},
		{
			"false",
			`false`,
			false,
		},
		{
			"surrounding whitespace",
			" \n\t{\"a\": 1}\r\n ",
			map[string]any{"a": json.Number("1")},
		},
		{
			"large number",
			`{"n": 123456789012345678901234567890.10}`,
			map[string]any{
				"n": json.Number("123456789012345678901234567890.10"),
			},
		},
		{
			"surrogate pair",
			`{"emoji": "\ud83d\ude00"}`,
			map[string]any{"emoji": "\U0001F600"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Parse the record and compare the decoded value with the expectation.
			parsed := mustParseRecord(t, tc.record)
			assert.Equal(t, tc.want, parsed.root)
		})
	}
}

// TestParseRecordSmallestRecords verifies the parsing part of the scenario "Smallest records": the records {}, null,
// and {"a":1} parse. The JSON value null parses to a valid handle, which the parsed flag tells apart from a
// SourceRecord{} that a caller built itself.
func TestParseRecordSmallestRecords(t *testing.T) {
	cases := []struct {
		record string
		want   any
	}{
		{`{}`, map[string]any{}},
		{`null`, nil},
		{`{"a":1}`, map[string]any{"a": json.Number("1")}},
	}
	for _, tc := range cases {
		t.Run(tc.record, func(t *testing.T) {
			// Parse the record and check both the value and the parsed flag.
			parsed := mustParseRecord(t, tc.record)
			assert.Equal(t, tc.want, parsed.root)
			assert.True(t, parsed.parsed)
		})
	}

	// A record that a caller builds itself is not parsed, although its root equals the JSON value null.
	assert.False(t, (&SourceRecord{}).parsed)
}

// TestParseRecordOutsideIJSON verifies the parsing part of the scenario "Record content outside the I-JSON profile":
// a noncharacter, an unread 1e400, an object with 300 members, and an array with 20,000 entries parse, and the values
// stay unchanged. Registry artifacts reject all four, so the test shows that source records use the relaxed options.
func TestParseRecordOutsideIJSON(t *testing.T) {
	// Build an object with 300 members and an array with 20,000 entries.
	members := make([]string, 300)
	wantMembers := make(map[string]any, 300)
	for i := range members {
		name := "m" + strconv.Itoa(i)
		members[i] = strconv.Quote(name) + ":" + strconv.Itoa(i)
		wantMembers[name] = json.Number(strconv.Itoa(i))
	}
	entries := make([]string, 20000)
	wantEntries := make([]any, 20000)
	for i := range entries {
		entries[i] = "7"
		wantEntries[i] = json.Number("7")
	}

	cases := []struct {
		name   string
		record string
		want   any
	}{
		{"escaped noncharacter", `{"text": "\ufffe"}`, map[string]any{"text": "\ufffe"}},
		{"raw noncharacter", "{\"text\": \"\uffff\"}", map[string]any{"text": "\uffff"}},
		{"unread 1e400", `{"big": 1e400, "a": 1}`, map[string]any{"big": json.Number("1e400"), "a": json.Number("1")}},
		{"unsafe integer", `{"n": 9007199254740993}`, map[string]any{"n": json.Number("9007199254740993")}},
		{"300 members", "{" + strings.Join(members, ",") + "}", wantMembers},
		{"20000 entries", "[" + strings.Join(entries, ",") + "]", wantEntries},
		{"string over 1 MiB", `"` + strings.Repeat("x", 1<<20+1) + `"`, strings.Repeat("x", 1<<20+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Parse the record and check that every value keeps its decoded form and its original number token.
			parsed := mustParseRecord(t, tc.record)
			assert.Equal(t, tc.want, parsed.root)
		})
	}
}

// TestParseRecordNesting verifies the scenario "Record nesting beyond the decoder limit": source records have no engine
// depth limit, so 10,000 levels of nesting parse, while 10,001 levels fail with category source-record instead of
// crashing the process with unbounded recursion.
func TestParseRecordNesting(t *testing.T) {
	// The deepest nesting that the Go JSON decoder accepts parses.
	parsed, err := parseRecord(t, []byte(nestedArrays(10000)))
	require.NoError(t, err)
	require.NotNil(t, parsed)

	// One level more fails with a diagnostic and no handle.
	parsed, err = parseRecord(t, []byte(nestedArrays(10001)))
	assert.Nil(t, parsed)
	d := requireDiagnostic(t, err, CategorySourceRecord)
	assert.Empty(t, d.SourcePointer)
	assert.Equal(t, Location{}, d.Program)
	assert.Equal(t, invalidRecordMessage, d.Message)
}

// TestParseRecordInvalid verifies the scenarios "Invalid JSON text", "Lone surrogate in the record", and "Duplicate
// member names in the record". Every input that is not one valid JSON document fails with category source-record and a
// nil handle. The diagnostic has no program or source location and the same fixed message for every failure, so its
// text never contains a member name of the record.
func TestParseRecordInvalid(t *testing.T) {
	cases := []struct {
		name   string
		record []byte
	}{
		{"nil bytes", nil},
		{"empty bytes", []byte{}},
		{"only whitespace", []byte(" \n ")},
		{"byte order mark", []byte("\ufeff{\"" + secretMember + "\": 1}")},
		{"invalid UTF-8", []byte("{\"" + secretMember + "\": \"\xff\"}")},
		{"invalid UTF-8 in member name", []byte("{\"" + secretMember + "\xff\": 1}")},
		{"encoded surrogate", []byte("{\"" + secretMember + "\": \"\xed\xa0\x80\"}")},
		{"lone high surrogate", []byte(`{"` + secretMember + `": "\ud800"}`)},
		{"lone low surrogate", []byte(`{"` + secretMember + `": "\udc00"}`)},
		{"lone surrogate in member name", []byte(`{"` + secretMember + `\ud800": 1}`)},
		{"duplicate member", []byte(`{"` + secretMember + `": 1, "` + secretMember + `": 2}`)},
		{"nested duplicate member", []byte(`{"a": [{"` + secretMember + `": 1, "` + secretMember + `": 1}]}`)},
		{"syntax error", []byte(`{"` + secretMember + `": }`)},
		{"unterminated object", []byte(`{"` + secretMember + `": 1`)},
		{"trailing value", []byte(`{"` + secretMember + `": 1} {}`)},
		{"trailing data", []byte(`{"` + secretMember + `": 1} x`)},
		{"trailing comma", []byte(`{"` + secretMember + `": 1,}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Parse the invalid record and check the category and the missing handle.
			parsed, err := parseRecord(t, tc.record)
			assert.Nil(t, parsed)
			d := requireDiagnostic(t, err, CategorySourceRecord)

			// Parse diagnostics carry no location and the fixed engine-authored message.
			assert.Equal(t, Location{}, d.Program)
			assert.Empty(t, d.SourcePointer)
			assert.Equal(t, invalidRecordMessage, d.Message)

			// Neither the message nor the error text quotes a member name of the record.
			assert.NotContains(t, d.Message, secretMember)
			assert.NotContains(t, err.Error(), secretMember)
		})
	}
}

// TestParseRecordLoneSurrogateNotReplaced verifies the scenario "Lone surrogate in the record": the engine rejects a
// lone surrogate escape instead of decoding it to U+FFFD, as the Go JSON decoder alone would do. A record with an
// escaped U+FFFD itself still parses.
func TestParseRecordLoneSurrogateNotReplaced(t *testing.T) {
	// The lone surrogate fails, so no handle with U+FFFD exists.
	parsed, err := parseRecord(t, []byte(`{"a": "\ud800"}`))
	assert.Nil(t, parsed)
	requireDiagnostic(t, err, CategorySourceRecord)

	// The replacement character as a valid escape parses unchanged.
	assert.Equal(t, map[string]any{"a": "\ufffd"}, mustParseRecord(t, `{"a": "\ufffd"}`).root)
}

// TestParseRecordCallHandling verifies the scenarios "Nil context" and "Context cancelled before the call" for record
// parsing, and the invalid-argument contract for a nil engine. Each failure returns a nil handle, the expected
// category, and, for an ended context, a diagnostic that also matches the context error. None of the calls panics.
func TestParseRecordCallHandling(t *testing.T) {
	// Prepare an already cancelled context and a context whose deadline has passed.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithTimeout(context.Background(), 0)
	defer cancelExpired()

	cases := []struct {
		name     string
		engine   *Engine
		ctx      context.Context
		category Category
		cause    error
	}{
		{"nil context", NewEngine(), nil, CategoryInvalidArgument, nil},
		{"nil engine", nil, context.Background(), CategoryInvalidArgument, nil},
		{"nil engine and nil context", nil, nil, CategoryInvalidArgument, nil},
		{"canceled context", NewEngine(), canceled, CategoryCanceled, context.Canceled},
		{"deadline exceeded", NewEngine(), expired, CategoryCanceled, context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Parse a valid record, so only the call arguments can cause the failure.
			var parsed *SourceRecord
			var err error
			require.NotPanics(t, func() {
				parsed, err = tc.engine.ParseRecord(tc.ctx, []byte(`{"a": 1}`))
			})

			// The call returns no handle and a diagnostic of the expected category.
			assert.Nil(t, parsed)
			requireDiagnostic(t, err, tc.category)
			if tc.cause != nil {
				assert.ErrorIs(t, err, tc.cause)
			}
		})
	}
}

// TestParseRecordContextCheckedFirst verifies that ParseRecord checks the context before it reads the record: a
// cancelled call with invalid bytes fails with category canceled, not source-record.
func TestParseRecordContextCheckedFirst(t *testing.T) {
	// Cancel the context before the call.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// The cancellation wins over the invalid record.
	parsed, err := NewEngine().ParseRecord(ctx, []byte(`{`))
	assert.Nil(t, parsed)
	requireDiagnostic(t, err, CategoryCanceled)
	assert.ErrorIs(t, err, context.Canceled)
}

// TestParseRecordCallerBytesUntouched verifies the scenario "Caller bytes are untouched": ParseRecord neither modifies
// nor retains the caller's slice. After the caller overwrites every byte, the parsed record still holds the original
// value, and compiled expressions evaluate to the same results as before the overwrite.
func TestParseRecordCallerBytesUntouched(t *testing.T) {
	// Parse a record with strings, a member name, and a number token that an overwrite would change.
	const text = `{"asset": {"serial_no": "SN-42", "temperature_f": 98.60}, "labels": {"site": "eu-1"}}`
	record := []byte(text)
	parsed, err := parseRecord(t, record)
	require.NoError(t, err)

	// The call leaves the caller's bytes unchanged.
	assert.Equal(t, text, string(record))

	// Compile expressions that read the strings, the number, and the whole record, and record their results.
	c := newTestCompiler(t)
	condition, err := compileCondition(c, appendixCondition)
	require.NoError(t, err)
	reader, err := compileCondition(c, `source`)
	require.NoError(t, err)
	wantCondition, err := condition.expression.EvalBool(parsed.root, nil)
	require.NoError(t, err)
	require.True(t, wantCondition)
	wantValue, err := reader.expression.EvalJSON(parsed.root, nil)
	require.NoError(t, err)

	// Overwrite every byte of the caller's slice.
	for i := range record {
		record[i] = 'x'
	}

	// The parsed record still equals a fresh parse of the original text.
	assert.Equal(t, decodeJSON(t, text), parsed.root)

	// Evaluation results equal those before the overwrite.
	gotCondition, err := condition.expression.EvalBool(parsed.root, nil)
	require.NoError(t, err)
	assert.Equal(t, wantCondition, gotCondition)
	gotValue, err := reader.expression.EvalJSON(parsed.root, nil)
	require.NoError(t, err)
	assert.Equal(t, wantValue, gotValue)
}

// TestParseRecordConcurrent verifies that one engine parses records from 64 goroutines at the same time under the race
// detector, with valid and invalid records mixed. Each outcome equals the sequential outcome for the same bytes, so
// concurrent calls share no state.
func TestParseRecordConcurrent(t *testing.T) {
	// Prepare valid and invalid records and their sequential outcomes.
	records := []string{`{"a": 1}`, `null`, `[1, 2, 3]`, `{"a": 1, "a": 2}`, `{`, ``, `{"big": 1e400}`, `"\ud800"`}
	engine := NewEngine()

	// outcome holds the result of one parse: the decoded value of a valid record, or the diagnostic category of an
	// invalid record.
	type outcome struct {
		root     any
		category Category
	}

	// notDiagnostic is the marker category of an error that is not a *Diagnostic. The engine never returns one.
	const notDiagnostic Category = "not-a-diagnostic"
	run := func(record string) outcome {
		parsed, err := engine.ParseRecord(context.Background(), []byte(record))
		if err != nil {
			d, ok := errors.AsType[*Diagnostic](err)
			if !ok {
				return outcome{category: notDiagnostic}
			}
			return outcome{category: d.Category}
		}
		return outcome{root: parsed.root}
	}
	want := make([]outcome, len(records))
	for i, record := range records {
		want[i] = run(record)
		require.NotEqual(t, notDiagnostic, want[i].category, "record %q", record)
	}

	// Parse from 64 goroutines with the shared engine and collect the outcomes.
	const goroutines = 64
	got := make([]outcome, goroutines)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			got[g] = run(records[g%len(records)])
		})
	}
	wg.Wait()

	// Every concurrent outcome equals its sequential outcome.
	for g := range goroutines {
		assert.Equal(t, want[g%len(records)], got[g], "goroutine %d", g)
	}
}
