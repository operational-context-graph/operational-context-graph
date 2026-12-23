package selector

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxIndex is the largest index that RFC 9535 accepts. It is the largest integer that binary64 represents exactly.
const maxIndex = 1<<53 - 1

// segmentKind identifies the form of one selector segment.
type segmentKind int

// Segment kinds. Dot names and quoted names both produce segmentName.
const (
	segmentName segmentKind = iota
	segmentIndex
	segmentWildcard
)

// segment is one parsed step of a selector. Only the field that matches kind is meaningful.
type segment struct {
	kind  segmentKind // kind is the form of the segment.
	name  string      // name is the decoded member name of a name segment.
	index int64       // index is the array index of an index segment. It is int64, so 32-bit platforms keep the full range.
}

// Selector is a parsed, immutable selector. The zero value is the selector "$", which selects its input.
type Selector struct {
	segments []segment // segments are the steps that follow the root identifier, in order.
	singular bool      // singular is true when no segment is a wildcard.
}

// Selected is one value that a selector selected, together with its location.
type Selected struct {
	// Value is the selected JSON value. It refers into the evaluated value and MUST NOT be modified.
	Value any

	// Pointer is the RFC 6901 JSON Pointer of Value relative to the evaluated value. It is empty for the root.
	Pointer string
}

// ParseError describes why selector text is outside the accepted subset. It contains only engine-authored text.
type ParseError struct {
	Offset  int    // Offset is the 0-based byte offset in the selector text where the problem starts.
	Message string // Message describes the problem.
}

// Error returns the message and the byte offset of the problem.
func (e *ParseError) Error() string {
	return fmt.Sprintf("%s at offset %d", e.Message, e.Offset)
}

// parser holds the text and the read position while a selector is parsed.
type parser struct {
	text string // text is the selector text.
	pos  int    // pos is the byte offset of the next unread byte.
}

// Parse parses text as a restricted selector. It accepts the root identifier followed by zero or more dot names,
// quoted names, non-negative indexes, and wildcards, and no whitespace outside quoted names. It returns a *[ParseError]
// for every other text, including descendant segments, slices, filters, negative indexes, selector lists, and lone
// surrogate escapes in quoted names.
func Parse(text string) (*Selector, error) {
	// Reject text that is not valid UTF-8, because the grammar is defined over Unicode scalar values.
	if !utf8.ValidString(text) {
		return nil, &ParseError{Offset: invalidUTF8Offset(text), Message: "selector is not valid UTF-8"}
	}

	// Require the root identifier first, which also rejects empty text and leading whitespace.
	p := &parser{text: text}
	if !p.consume('$') {
		return nil, p.fail("selector must start with $")
	}

	// Read segments until the text ends. Each iteration consumes one segment or fails.
	s := &Selector{singular: true}
	for p.pos < len(p.text) {
		seg, err := p.segment()
		if err != nil {
			return nil, err
		}
		if seg.kind == segmentWildcard {
			s.singular = false
		}
		s.segments = append(s.segments, seg)
	}
	return s, nil
}

// invalidUTF8Offset returns the byte offset of the first invalid UTF-8 sequence in text.
func invalidUTF8Offset(text string) int {
	// Walk the text rune by rune and stop at the first error rune of width 1.
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size == 1 {
			return i
		}
		i += size
	}
	return 0
}

// fail returns a parse error at the current position.
func (p *parser) fail(message string) *ParseError {
	return &ParseError{Offset: p.pos, Message: message}
}

// consume advances over b and reports true when the next byte is b. Otherwise, it leaves the position unchanged.
func (p *parser) consume(b byte) bool {
	if p.pos < len(p.text) && p.text[p.pos] == b {
		p.pos++
		return true
	}
	return false
}

// segment parses one segment that starts at the current position: a dot name, a dot wildcard, or a bracketed segment.
func (p *parser) segment() (segment, error) {
	// Dispatch on the first byte of the segment.
	switch p.text[p.pos] {
	case '.':
		return p.dotSegment()
	case '[':
		return p.bracketSegment()
	default:
		return segment{}, p.fail("expected . or [ after a segment")
	}
}

// dotSegment parses ".name" or ".*". It rejects the descendant segment "..".
func (p *parser) dotSegment() (segment, error) {
	// Step over the dot and reject the descendant segment, which the language does not accept.
	p.pos++
	if p.pos < len(p.text) && p.text[p.pos] == '.' {
		return segment{}, p.fail("descendant segment .. is not supported")
	}

	// A star after the dot is a wildcard.
	if p.consume('*') {
		return segment{kind: segmentWildcard}, nil
	}

	// Otherwise read a member name shorthand, whose first character must not be a digit.
	start := p.pos
	for p.pos < len(p.text) {
		r, size := utf8.DecodeRuneInString(p.text[p.pos:])
		if !isNameFirst(r) && (p.pos == start || !isDigit(r)) {
			break
		}
		p.pos += size
	}
	if p.pos == start {
		return segment{}, p.fail("expected a member name or * after .")
	}
	return segment{kind: segmentName, name: p.text[start:p.pos]}, nil
}

// isNameFirst reports whether r can start a member name shorthand: a letter, an underscore, or a non-ASCII character.
func isNameFirst(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r >= 0x80
}

// isDigit reports whether r is an ASCII digit.
func isDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

// bracketSegment parses "[<selector>]" with exactly one name, index, or wildcard selector.
func (p *parser) bracketSegment() (segment, error) {
	// Step over the opening bracket and parse the single selector that it contains.
	p.pos++
	if p.pos >= len(p.text) {
		return segment{}, p.fail("unterminated bracketed segment")
	}
	var seg segment
	switch c := p.text[p.pos]; {
	case c == '\'' || c == '"':
		name, err := p.quotedName()
		if err != nil {
			return segment{}, err
		}
		seg = segment{kind: segmentName, name: name}
	case c == '*':
		p.pos++
		seg = segment{kind: segmentWildcard}
	case c == '-':
		return segment{}, p.fail("negative indexes are not supported")
	case isDigit(rune(c)):
		index, err := p.index()
		if err != nil {
			return segment{}, err
		}
		seg = segment{kind: segmentIndex, index: index}
	case c == '?':
		return segment{}, p.fail("filters are not supported")
	case c == ':':
		return segment{}, p.fail("slices are not supported")
	default:
		return segment{}, p.fail("expected a quoted name, an index, or * in brackets")
	}

	// Require the closing bracket directly, and give a specific message for lists and slices.
	if p.pos >= len(p.text) {
		return segment{}, p.fail("unterminated bracketed segment")
	}
	switch p.text[p.pos] {
	case ']':
		p.pos++
		return seg, nil
	case ',':
		return segment{}, p.fail("selector lists are not supported")
	case ':':
		return segment{}, p.fail("slices are not supported")
	default:
		return segment{}, p.fail("expected ] after the selector")
	}
}

// index parses a non-negative index without leading zeros that is at most 2^53-1.
func (p *parser) index() (int64, error) {
	// Read the digits.
	start := p.pos
	for p.pos < len(p.text) && isDigit(rune(p.text[p.pos])) {
		p.pos++
	}
	digits := p.text[start:p.pos]

	// Reject leading zeros, because RFC 9535 allows only the canonical form.
	if len(digits) > 1 && digits[0] == '0' {
		p.pos = start
		return 0, p.fail("index has a leading zero")
	}

	// Reject values above the interoperable integer range, including values that overflow int.
	value, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || value > maxIndex {
		p.pos = start
		return 0, p.fail("index is larger than 2^53-1")
	}
	return value, nil
}

// quotedName parses a single- or double-quoted name that starts at the current quote character and returns the decoded
// name. It follows the string-literal production of RFC 9535, including its rule for surrogate escapes.
func (p *parser) quotedName() (string, error) {
	// Remember the quote that opened the name, because only that quote needs and allows an escape.
	quote := p.text[p.pos]
	p.pos++
	var b strings.Builder

	// Decode characters until the closing quote.
	for p.pos < len(p.text) {
		r, size := utf8.DecodeRuneInString(p.text[p.pos:])
		switch {
		case size == 1 && r == rune(quote):
			p.pos++
			return b.String(), nil
		case r == '\\':
			if err := p.escape(&b, quote); err != nil {
				return "", err
			}
		case r < 0x20:
			return "", p.fail("control character in a quoted name must be escaped")
		default:
			b.WriteRune(r)
			p.pos += size
		}
	}
	return "", p.fail("unterminated quoted name")
}

// escape decodes the escape sequence that starts at the backslash at the current position and writes the character to b.
func (p *parser) escape(b *strings.Builder, quote byte) error {
	// The backslash must be followed by an escape character.
	start := p.pos
	p.pos++
	if p.pos >= len(p.text) {
		return p.fail("unterminated escape sequence")
	}
	c := p.text[p.pos]
	p.pos++

	// Decode the simple escapes. The escape of a quote is valid only for the quote that delimits the name.
	switch c {
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case '/', '\\':
		b.WriteByte(c)
	case '\'', '"':
		if c != quote {
			p.pos = start
			return p.fail("escape of the other quote character is not allowed")
		}
		b.WriteByte(c)
	case 'u':
		r, err := p.unicodeEscape(start)
		if err != nil {
			return err
		}
		b.WriteRune(r)
	default:
		p.pos = start
		return p.fail("invalid escape sequence")
	}
	return nil
}

// unicodeEscape decodes the four hex digits after "\u" at the current position. A high surrogate must be followed
// immediately by a "\u" escape of a low surrogate. Every other surrogate escape is a lone surrogate and fails.
func (p *parser) unicodeEscape(start int) (rune, error) {
	// Read the first code unit.
	first, ok := p.hex4()
	if !ok {
		p.pos = start
		return 0, p.fail("invalid \\u escape")
	}

	// Accept every code unit outside the surrogate range as one character.
	switch {
	case first < 0xD800 || first > 0xDFFF:
		return first, nil
	case first >= 0xDC00:
		p.pos = start
		return 0, p.fail("lone low surrogate escape")
	}

	// A high surrogate needs an immediately following low surrogate escape.
	if !strings.HasPrefix(p.text[p.pos:], `\u`) {
		p.pos = start
		return 0, p.fail("lone high surrogate escape")
	}
	p.pos += 2
	second, ok := p.hex4()
	if !ok || second < 0xDC00 || second > 0xDFFF {
		p.pos = start
		return 0, p.fail("lone high surrogate escape")
	}
	return 0x10000 + (first-0xD800)<<10 + (second - 0xDC00), nil
}

// hex4 reads exactly four hexadecimal digits, in either case, and returns their value.
func (p *parser) hex4() (rune, bool) {
	// Reject text that is too short for four digits.
	if p.pos+4 > len(p.text) {
		return 0, false
	}
	value, err := strconv.ParseUint(p.text[p.pos:p.pos+4], 16, 16)
	if err != nil {
		return 0, false
	}
	p.pos += 4
	return rune(value), true
}

// Singular reports whether the selector has no wildcard and therefore selects at most one value.
//
// TODO: Re-assess whether this method is needed once lineage analysis (task 6.9) and the compiler (phase 8) are
// implemented. Remove it when no caller uses it.
func (s *Selector) Singular() bool {
	return s.singular || len(s.segments) == 0
}

// node is a value and its JSON Pointer during evaluation.
type node struct {
	// value is the JSON value at the node.
	value any

	// pointer is the JSON Pointer of the node relative to the root.
	pointer string
}

// Select evaluates the selector against root and returns the selected values in selection order, each with its JSON
// Pointer. It returns an empty list when nothing is selected and never fails. Name and index segments select nothing
// on values of another type. A wildcard visits array elements in index order and object members in ascending order of
// their names as Unicode scalar values.
func (s *Selector) Select(root any) []Selected {
	// Start with the root and expand the current nodes one segment at a time.
	nodes := []node{{value: root}}
	for _, seg := range s.segments {
		var next []node
		for _, n := range nodes {
			next = appendChildren(next, n, seg)
		}
		nodes = next
		if len(nodes) == 0 {
			break
		}
	}

	// Convert the final nodes to the exported result form.
	selected := make([]Selected, len(nodes))
	for i, n := range nodes {
		selected[i] = Selected{Value: n.value, Pointer: n.pointer}
	}
	return selected
}

// appendChildren appends to dst the nodes that seg selects from n.
func appendChildren(dst []node, n node, seg segment) []node {
	// Apply the segment according to its kind and the type of the value.
	switch seg.kind {
	case segmentName:
		if object, ok := n.value.(map[string]any); ok {
			if member, found := object[seg.name]; found {
				dst = append(dst, node{value: member, pointer: n.pointer + "/" + escapeToken(seg.name)})
			}
		}
	case segmentIndex:
		if array, ok := n.value.([]any); ok && seg.index < int64(len(array)) {
			dst = append(dst, node{value: array[seg.index], pointer: n.pointer + "/" + strconv.FormatInt(seg.index, 10)})
		}
	case segmentWildcard:
		switch container := n.value.(type) {
		case []any:
			for i, element := range container {
				dst = append(dst, node{value: element, pointer: n.pointer + "/" + strconv.Itoa(i)})
			}
		case map[string]any:
			// Sort the names on a separate slice, because Go compares strings by UTF-8 bytes, which is scalar value order.
			names := make([]string, 0, len(container))
			for name := range container {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				dst = append(dst, node{value: container[name], pointer: n.pointer + "/" + escapeToken(name)})
			}
		}
	}
	return dst
}

// escapeToken escapes a member name as an RFC 6901 reference token: "~" becomes "~0" and "/" becomes "~1".
func escapeToken(name string) string {
	// Return names without special characters unchanged, which is the common case and needs no allocation.
	if !strings.ContainsAny(name, "~/") {
		return name
	}

	// Escape each character in one pass, so the "~" that the escape of "/" writes is not escaped again.
	var b strings.Builder
	b.Grow(len(name) + 2)
	for i := range len(name) {
		switch name[i] {
		case '~':
			b.WriteString("~0")
		case '/':
			b.WriteString("~1")
		default:
			b.WriteByte(name[i])
		}
	}
	return b.String()
}
