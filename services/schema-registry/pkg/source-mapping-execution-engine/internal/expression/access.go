package expression

import (
	"strconv"
	"strings"

	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
)

// Root identifies the variable that an access chain starts at.
type Root int

// Access chain roots.
const (
	// RootSource is an access chain that starts at the variable source.
	RootSource Root = iota + 1

	// RootItem is an access chain that starts at the variable item. The engine adds the location of the current item
	// in the source record as a prefix of its pointer.
	RootItem
)

// Access is one maximal access chain of an expression. Lineage uses it to name the source record values that an
// expression reads.
type Access struct {
	// Root is the variable that the chain starts at.
	Root Root

	// Pointer is the RFC 6901 JSON Pointer of the constant part of the chain, relative to Root. It is empty when the
	// expression uses the variable without a member access or an index.
	Pointer string

	// Dynamic is true when a non-constant index ends the chain, so the value that the expression reads cannot be named
	// with a JSON Pointer.
	Dynamic bool
}

// accessKey identifies an access chain by root and pointer, so analyzeAccesses reports each chain once.
type accessKey struct {
	root    Root   // root is the variable that the chain starts at.
	pointer string // pointer is the JSON Pointer of the chain relative to root.
}

// accessCollector collects the access chains of one expression in source order without duplicates.
type accessCollector struct {
	accesses []Access          // accesses are the chains in the order of their first appearance.
	index    map[accessKey]int // index maps each chain to its position in accesses.
}

// analyzeAccesses returns every maximal access chain of e that starts at source or item and consists of constant
// member names and constant indexes, as the lineage rules of the language specification define. A chain ends at the
// first element that is not a constant. When a non-constant index ends a chain, the chain is dynamic, and the index
// expression is analyzed on its own. For example, source.items[source.position] gives "/items" as dynamic and
// "/position" as constant.
//
// The chains appear in the order of their first appearance in the expression. A chain that appears more than once is
// reported once, and it is dynamic when any of its appearances is dynamic. The result is never nil.
func analyzeAccesses(e celast.Expr) []Access {
	c := &accessCollector{accesses: []Access{}, index: map[accessKey]int{}}
	c.visit(e)
	return c.accesses
}

// visit records the access chains in e and its children.
func (c *accessCollector) visit(e celast.Expr) {
	// Record a complete constant chain and stop, because its inner nodes belong to the same chain.
	if root, tokens, ok := constantChain(e); ok {
		c.record(root, tokens, false)
		return
	}

	// Record a constant chain that a non-constant index ends as dynamic, and analyze the index on its own.
	if base, key, ok := indexCall(e); ok {
		if root, tokens, isChain := constantChain(base); isChain {
			c.record(root, tokens, true)
			c.visit(key)
			return
		}
	}

	// Analyze the children of every other node.
	for _, child := range children(e) {
		c.visit(child)
	}
}

// record adds the chain of root and tokens, or marks an existing chain as dynamic when dynamic is true.
func (c *accessCollector) record(root Root, tokens []string, dynamic bool) {
	// Build the JSON Pointer from the escaped tokens.
	var b strings.Builder
	for _, token := range tokens {
		b.WriteByte('/')
		b.WriteString(escapeToken(token))
	}
	key := accessKey{root: root, pointer: b.String()}

	// Merge a repeated chain into its first appearance.
	if i, found := c.index[key]; found {
		c.accesses[i].Dynamic = c.accesses[i].Dynamic || dynamic
		return
	}
	c.index[key] = len(c.accesses)
	c.accesses = append(c.accesses, Access{Root: root, Pointer: key.pointer, Dynamic: dynamic})
}

// constantChain reports whether e is an access chain that starts at source or item and has only constant member
// names and constant non-negative indexes. It returns the root and the decoded tokens of the chain. A presence test,
// such as has(item.a), is a member access of its operand.
func constantChain(e celast.Expr) (Root, []string, bool) {
	switch e.Kind() {
	case celast.IdentKind:
		switch e.AsIdent() {
		case VariableSource:
			return RootSource, nil, true
		case VariableItem:
			return RootItem, nil, true
		}
	case celast.SelectKind:
		sel := e.AsSelect()
		if root, tokens, ok := constantChain(sel.Operand()); ok {
			return root, append(tokens, sel.FieldName()), true
		}
	case celast.CallKind:
		base, key, ok := indexCall(e)
		if !ok {
			break
		}
		token, isConstant := constantToken(key)
		if !isConstant {
			break
		}
		if root, tokens, isChain := constantChain(base); isChain {
			return root, append(tokens, token), true
		}
	}
	return 0, nil, false
}

// indexCall reports whether e is an index access base[key] and returns its operands.
func indexCall(e celast.Expr) (base, key celast.Expr, ok bool) {
	if e.Kind() != celast.CallKind {
		return nil, nil, false
	}
	call := e.AsCall()
	if call.FunctionName() != operators.Index || call.IsMemberFunction() || len(call.Args()) != 2 {
		return nil, nil, false
	}
	return call.Args()[0], call.Args()[1], true
}

// constantToken returns the reference token of a constant index: the value of a string literal, or the base 10 text
// of a non-negative int literal. Every other index is not constant for lineage, because it cannot name a location.
func constantToken(e celast.Expr) (string, bool) {
	if e.Kind() != celast.LiteralKind {
		return "", false
	}
	switch v := e.AsLiteral().(type) {
	case types.String:
		return string(v), true
	case types.Int:
		if v >= 0 {
			return strconv.FormatInt(int64(v), 10), true
		}
	}
	return "", false
}

// escapeToken escapes a reference token for a JSON Pointer: "~" becomes "~0" and "/" becomes "~1".
func escapeToken(token string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(token)
}
