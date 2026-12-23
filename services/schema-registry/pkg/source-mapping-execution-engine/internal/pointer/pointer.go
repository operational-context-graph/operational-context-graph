package pointer

import (
	"encoding/json/jsontext"
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"
)

// token is one decoded reference token of a target.
type token struct {
	// name is the decoded token, with "~1" replaced by "/" and "~0" replaced by "~".
	name string

	// canonical is true when name is a canonical array index: "0", or ASCII digits without a leading zero or a sign.
	canonical bool

	// index is the array index that name denotes when canonical is true. A canonical index that overflows int is
	// stored as [math.MaxInt], which exceeds the length of every array.
	index int
}

// Target is a parsed, immutable target pointer of a rule. It holds at least one non-empty reference token.
type Target struct {
	text   string  // text is the pointer text exactly as the program wrote it.
	tokens []token // tokens are the decoded reference tokens from first to last.
}

// ParseError describes why target text is not a valid target pointer. It contains only engine-authored text.
type ParseError struct {
	// Token is the 0-based position of the reference token that is invalid, or -1 when the problem concerns the
	// whole text.
	Token int

	// Message describes the problem.
	Message string
}

// Error returns the message, followed by the token position when the problem concerns a single token.
func (e *ParseError) Error() string {
	if e.Token < 0 {
		return e.Message
	}
	return fmt.Sprintf("%s at token %d", e.Message, e.Token)
}

// AssignError describes why a value cannot be assigned at a target in a record. It contains only engine-authored text
// and the program-derived target pointer, never a record value.
type AssignError struct {
	// Token is the 0-based position of the reference token at which construction failed.
	Token int

	// Message describes the problem.
	Message string
}

// Error returns the message and the position of the reference token at which construction failed.
func (e *AssignError) Error() string {
	return fmt.Sprintf("%s at token %d", e.Message, e.Token)
}

// Parse parses text as a target pointer. A target is an RFC 6901 JSON Pointer with at least one reference token, and
// every token is non-empty.
//
// Parse returns a *[ParseError] for the empty pointer, text that does not start with "/", invalid UTF-8, a "~" that is
// not followed by "0" or "1", and an empty token, such as in "/", "/a/", "//a", or "/a//b".
func Parse(text string) (*Target, error) {
	// Reject the empty pointer, because a rule cannot replace the whole record.
	if text == "" {
		return nil, &ParseError{Token: -1, Message: "target must not be the empty pointer"}
	}

	// Check the RFC 6901 syntax with the standard library. The UTF-8 and prefix checks come first, so the remaining
	// cause of an invalid pointer is an invalid "~" escape.
	p := jsontext.Pointer(text)
	switch {
	case !utf8.ValidString(text):
		return nil, &ParseError{Token: -1, Message: "target is not valid UTF-8"}
	case text[0] != '/':
		return nil, &ParseError{Token: -1, Message: "target must start with /"}
	case !p.IsValid():
		return nil, &ParseError{Token: -1, Message: "target has a ~ that is not followed by 0 or 1"}
	}

	// Decode the tokens with the standard library, reject empty tokens, and record which tokens are canonical indexes.
	t := &Target{text: text}
	for name := range p.Tokens() {
		if name == "" {
			return nil, &ParseError{Token: len(t.tokens), Message: "target has an empty reference token"}
		}
		index, canonical := canonicalIndex(name)
		t.tokens = append(t.tokens, token{name: name, canonical: canonical, index: index})
	}
	return t, nil
}

// canonicalIndex reports whether name is a canonical array index and returns its value. A canonical index is "0" or
// ASCII digits without a leading zero and without a sign. A canonical index above [math.MaxInt] returns
// [math.MaxInt].
func canonicalIndex(name string) (int, bool) {
	// Require ASCII digits only and reject a leading zero in a multi-digit token.
	if name == "" || (len(name) > 1 && name[0] == '0') {
		return 0, false
	}
	for i := range len(name) {
		if name[i] < '0' || name[i] > '9' {
			return 0, false
		}
	}

	// Convert the digits. The only possible error is a range error, so saturate to a value above every array length.
	index, err := strconv.Atoi(name)
	if err != nil {
		return math.MaxInt, true
	}
	return index, true
}

// String returns the target pointer text exactly as the program wrote it.
func (t *Target) String() string {
	return t.text
}

// AppendToken returns the JSON Pointer base followed by token as one more reference token. It escapes "~" as "~0" and
// "/" as "~1" in token, so any member name or array index forms exactly one token. base MUST be a valid JSON Pointer,
// and the empty string stands for the root. Every package of the engine builds pointers with this function, so
// program locations, source locations, and lineage use one escaping rule.
func AppendToken(base, token string) string {
	return string(jsontext.Pointer(base).AppendToken(token))
}

// Assign assigns value at the target in record, following the target construction rules of the source mapping
// language. It creates missing intermediate containers: an array when the next token is a canonical array index, and
// an object otherwise. In an array, a token must be a canonical index that is at most the array length, and the index
// equal to the length appends an element. The last token replaces an existing value.
//
// Assign returns an *[AssignError] when the target continues below a string, number, boolean, or null, when an array
// token is not a canonical index, when an array index exceeds the array length, or when record or an object on the
// path is a nil map. On failure, record is unchanged.
//
// Assign stores value without copying it, so the caller MUST pass a value that it owns. Assign is not safe for
// concurrent use with the same record.
func (t *Target) Assign(record map[string]any, value any) error {
	// Reject a nil record, because a nil map cannot receive members.
	if record == nil {
		return &AssignError{Token: 0, Message: "record must not be nil"}
	}

	// Walk the tokens from the root object. The root object is changed in place, so the returned container is unused.
	_, err := t.assign(record, 0, value)
	return err
}

// assign assigns value below container, starting at the token at position pos, and returns the container to store at
// the parent location. A map is changed in place. A slice that grows is returned as a new slice header. Every change
// happens after the deeper levels succeed, so a failure leaves container and its descendants unchanged.
func (t *Target) assign(container any, pos int, value any) (any, error) {
	tok := t.tokens[pos]
	last := pos == len(t.tokens)-1

	// Dispatch on the type of the current container. Only objects and arrays can contain further locations.
	switch c := container.(type) {
	case map[string]any:
		// A nil map cannot receive members. Decoded and created records never contain one, so this guards against a
		// programming error in the caller and fails instead of panicking.
		if c == nil {
			return nil, &AssignError{Token: pos, Message: "target continues below an object that is nil"}
		}

		// The token is a member name. The last token sets the member, and every other token descends into it.
		if last {
			c[tok.name] = value
			return c, nil
		}
		child, found := c[tok.name]
		if !found {
			child = t.newContainer(pos + 1)
		}
		child, err := t.assign(child, pos+1, value)
		if err != nil {
			return nil, err
		}
		c[tok.name] = child
		return c, nil
	case []any:
		// The token must be a canonical index that does not leave a gap. The index equal to the length appends.
		if !tok.canonical {
			return nil, &AssignError{Token: pos, Message: "array token is not a canonical array index"}
		}
		if tok.index > len(c) {
			return nil, &AssignError{Token: pos, Message: "array index is larger than the array length"}
		}
		appending := tok.index == len(c)

		// Determine the new element: the value for the last token, or the descended child for any other token.
		element := value
		if !last {
			var child any
			if appending {
				child = t.newContainer(pos + 1)
			} else {
				child = c[tok.index]
			}
			var err error
			if element, err = t.assign(child, pos+1, value); err != nil {
				return nil, err
			}
		}

		// Store the element only after the deeper levels succeeded.
		if appending {
			return append(c, element), nil
		}
		c[tok.index] = element
		return c, nil
	default:
		// A string, number, boolean, or null cannot contain locations, and the engine never replaces it with a container.
		return nil, &AssignError{Token: pos, Message: "target continues below a value that is not an object or an array"}
	}
}

// newContainer returns a new empty container for the token at position pos: an array when that token is a canonical
// array index, and an object otherwise.
func (t *Target) newContainer(pos int) any {
	if t.tokens[pos].canonical {
		return []any{}
	}
	return map[string]any{}
}
