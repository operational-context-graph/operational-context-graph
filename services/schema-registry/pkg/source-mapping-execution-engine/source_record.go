package sourcemappingexecutionengine

import (
	"context"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

// SourceRecord is an immutable parsed source record. A caller parses a record once with [Engine.ParseRecord] and
// passes the handle to every condition and transformation call for that record. It is safe for concurrent use by
// multiple goroutines, and no call changes it. Its content is unexported, so callers cannot reach or change it.
//
// A SourceRecord is valid only with the [Engine] that parsed it. A SourceRecord that a caller builds without
// [Engine.ParseRecord], such as SourceRecord{}, is invalid, and calls with it fail with category invalid-argument.
type SourceRecord struct {
	// root is the decoded source record. It uses map[string]any, []any, string, bool, nil, and json.Number with the
	// original number token. No code path writes to it after parsing.
	root any

	// parsed is true for a record that [Engine.ParseRecord] returned. It is false for a SourceRecord{} that a caller
	// built itself, whose nil root would otherwise look like the JSON value null.
	parsed bool
}

// ParseRecord decodes the JSON bytes of one source record into an immutable [SourceRecord]. It accepts every JSON
// value that the data model of the language specification allows, including noncharacters, numbers of any magnitude,
// and objects and arrays of any size. Numbers keep their original token. ParseRecord neither modifies nor retains
// record, so the caller can reuse the slice as soon as the call returns.
//
// ParseRecord applies no size or depth limit of its own. The JSON decoder of the Go standard library still rejects
// nesting beyond 10,000 levels, so recursion stays bounded.
//
// On failure, ParseRecord returns a nil record and a *[Diagnostic]: category invalid-argument for a nil engine or a
// nil context, canceled for an ended context, and source-record for every input that is not one valid JSON document,
// such as empty input, a byte order mark, invalid UTF-8, a lone surrogate escape, a duplicate member name, a syntax
// error, or trailing data. Source-record diagnostics carry no location and one fixed, engine-authored message for every
// failure. They contain no member names and no values of the record.
func (e *Engine) ParseRecord(ctx context.Context, record []byte) (*SourceRecord, error) {
	// Check the receiver and the context before reading the record.
	if e == nil {
		return nil, &Diagnostic{Category: CategoryInvalidArgument, Message: "engine must be created with NewEngine"}
	}
	if d := checkContext(ctx, Location{}); d != nil {
		return nil, d
	}

	// Decode the record once. The decoder copies every string and number token, so the result shares no memory with
	// record. Every decoding failure gets the same engine-authored message, because the decoder text can quote member
	// names of the record.
	root, err := strictjson.ParseWithOptions(record, recordOptions())
	if err != nil {
		return nil, &Diagnostic{Category: CategorySourceRecord, Message: invalidRecordMessage}
	}
	return &SourceRecord{root: root, parsed: true}, nil
}

// invalidRecordMessage is the message of every diagnostic of category source-record. It is fixed, so it never
// contains member names or values of the record.
const invalidRecordMessage = "source record is not a valid JSON document"

// recordOptions returns the strictjson options for source records. They keep the text rules of the language
// specification and relax every limit and every other I-JSON restriction, because the language specification does not
// restrict source records beyond the JSON text rules.
func recordOptions() strictjson.Options {
	options := strictjson.DefaultOptions()
	options.MaxBytes = strictjson.NoLimit
	options.MaxDepth = strictjson.NoLimit
	options.MaxObjectMembers = strictjson.NoLimit
	options.MaxArrayEntries = strictjson.NoLimit
	options.MaxStringBytes = strictjson.NoLimit
	options.AllowNoncharacters = true
	options.AllowUnboundedNumbers = true
	return options
}
