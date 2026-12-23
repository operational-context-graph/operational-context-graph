package profiles

import (
	"regexp"
	"strings"
	"time"
)

// RFC3339UTCName is the name of the built-in function that normalizes an RFC 3339 timestamp to UTC.
const RFC3339UTCName = "rfc3339-utc"

// rfc3339Pattern matches the lexical form of the RFC 3339 section 5.6 date-time. It requires two-digit fields, a full
// stop before fraction digits, a "T" or "t" separator, and "Z", "z", or a numeric offset with hours 00 to 23 and minutes
// 00 to 59. It leaves the ranges of month, day, hour, minute, and second to [time.ParseInLocation]. Go's regexp runs in
// linear time, and "$" matches only at the end of the text, so a trailing line feed fails.
var rfc3339Pattern = regexp.MustCompile(
	`^[0-9]{4}-[0-9]{2}-[0-9]{2}[Tt][0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?([Zz]|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

// Year range of an RFC 3339 date-time. A UTC conversion can leave it, for example "0000-01-01T00:30:00+01:00".
const (
	minRFC3339Year = 0
	maxRFC3339Year = 9999
)

// rfc3339UTC is the function rfc3339-utc of profile ocg-default-v1. It accepts no arguments. Its steps accept a JSON
// string that is a valid RFC 3339 date-time without a leap second, and return the same instant as a string in UTC.
type rfc3339UTC struct{}

// Name returns "rfc3339-utc".
func (rfc3339UTC) Name() string {
	return RFC3339UTCName
}

// Bind returns the step of rfc3339-utc. It accepts absent and empty arguments, and it returns an *[Error] for any
// argument, because the function takes none.
func (rfc3339UTC) Bind(args map[string]any) (Step, error) {
	// A nil map stands for absent arguments, which is equivalent to an empty object.
	if len(args) != 0 {
		return nil, &Error{Function: RFC3339UTCName, Message: "function accepts no arguments"}
	}
	return rfc3339UTCStep{}, nil
}

// rfc3339UTCStep is the bound step of rfc3339-utc. It has no state, so one step serves any number of concurrent calls.
type rfc3339UTCStep struct{}

// Apply returns value, an RFC 3339 date-time string, as a string "YYYY-MM-DDTHH:MM:SS[.fraction]Z" in UTC. The fraction
// keeps at most nine digits, truncates further digits, and drops trailing zeros. Inputs that denote the same instant
// give the same result.
//
// Apply returns an *[Error] when value is not a string, is not in the lexical form of an RFC 3339 date-time, has a
// field outside its calendar or clock range, has the leap second 60, or denotes an instant whose UTC year is outside
// 0000 to 9999. The error never contains the input value.
func (rfc3339UTCStep) Apply(value any) (any, error) {
	// Accept only a JSON string. null, numbers, booleans, arrays, and objects fail.
	text, ok := value.(string)
	if !ok {
		return nil, &Error{Function: RFC3339UTCName, Message: "input is not a string"}
	}

	// Check the lexical form first, because the RFC 3339 parser of the time package accepts forms that RFC 3339
	// forbids, such as a comma fraction, a single-digit hour, and the offsets +24:00 and +02:60.
	if !rfc3339Pattern.MatchString(text) {
		return nil, &Error{Function: RFC3339UTCName, Message: "input is not an RFC 3339 date-time"}
	}

	// Uppercase the separators. A matched input contains only ASCII digits, punctuation, and the letters T, t, Z, and z,
	// so this changes only the two separators, which the time package accepts only in uppercase.
	text = strings.ToUpper(text)

	// Check the field ranges: month, day of the month including leap years, hour, minute, and second. The parser
	// rejects the second 60 and truncates fraction digits beyond nine. The location UTC makes the parser compare the
	// offset with UTC instead of time.Local, so the process time zone is never read. The error text quotes the input,
	// so it is never copied into the returned error.
	instant, err := time.ParseInLocation(time.RFC3339, text, time.UTC)
	if err != nil {
		return nil, &Error{Function: RFC3339UTCName, Message: "input has a date or time field outside its range"}
	}

	// Convert to UTC and reject years that RFC 3339 cannot express, which the formatter would write as "-0001" or
	// "10000". UTC replaces the fixed zone of an explicit offset.
	instant = instant.UTC()
	if year := instant.Year(); year < minRFC3339Year || year > maxRFC3339Year {
		return nil, &Error{Function: RFC3339UTCName, Message: "input is outside the years 0000 to 9999 in UTC"}
	}

	// Format with an uppercase T and Z and without trailing fraction zeros.
	return instant.Format(time.RFC3339Nano), nil
}
