package expression

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nestedExpression returns an expression of one syntax tree shape whose depth is exactly depth levels, counting the
// root node as level 1. The shapes cover the parser paths that nest differently: list literals, parenthesized binary
// operators, unary negation, member access chains, and conditionals.
func nestedExpression(shape string, depth int) string {
	switch shape {
	case "list":
		// Each list literal adds one level above the innermost literal.
		return strings.Repeat("[", depth-1) + "1" + strings.Repeat("]", depth-1)
	case "addition":
		// Each addition adds one level, and its right operand nests the next addition.
		return strings.Repeat("1 + (", depth-1) + "1" + strings.Repeat(")", depth-1)
	case "negation":
		// Each negation of a parenthesized operand adds one level above the two levels of source.n.
		return strings.Repeat("-(", depth-2) + "source.n" + strings.Repeat(")", depth-2)
	case "member":
		// The identifier source is the deepest level, and each member access adds one level.
		return "source" + strings.Repeat(".a", depth-1)
	case "conditional":
		// Each conditional adds one level, and its last branch nests the next conditional.
		return strings.Repeat("true ? 1 : (", depth-1) + "1" + strings.Repeat(")", depth-1)
	default:
		panic("unknown shape " + shape)
	}
}

// depthShapes are the syntax tree shapes that the depth tests run.
func depthShapes() []string {
	return []string{"list", "addition", "negation", "member", "conditional"}
}

// TestExpressionDepthBoundary verifies that an expression exactly at the depth limit compiles, and an
// expression one level above it fails with kind limit. The language specification requires every engine to accept
// expressions of 64 levels, and the root node counts as level 1.
func TestExpressionDepthBoundary(t *testing.T) {
	for _, maxDepth := range []int{defaultMaxDepth, 200} {
		for _, shape := range depthShapes() {
			t.Run(fmt.Sprintf("%s limit %d", shape, maxDepth), func(t *testing.T) {
				env, err := NewEnvironment(ScopeTransformation, maxDepth)
				require.NoError(t, err)

				// An expression at the limit compiles.
				program, err := env.Compile(nestedExpression(shape, maxDepth))
				require.NoError(t, err)
				assert.NotNil(t, program)

				// An expression one level deeper fails with the limit kind and names the limit.
				program, err = env.Compile(nestedExpression(shape, maxDepth+1))
				assert.Nil(t, program)
				exprErr := requireKindError(t, err, KindLimit)
				assert.Contains(t, exprErr.Message, fmt.Sprintf("limit of %d levels", maxDepth))
				assert.Positive(t, exprErr.Line)
			})
		}
	}
}

// TestExpressionDepthCountsRootAsLevelOne verifies the depth origin of design decision 2 with the smallest limit. A
// literal alone is one level, and a list that contains it is two levels.
func TestExpressionDepthCountsRootAsLevelOne(t *testing.T) {
	// Build an environment that accepts only one level.
	env, err := NewEnvironment(ScopeCondition, 1)
	require.NoError(t, err)

	// A single node is at the limit.
	_, err = env.Compile("1")
	require.NoError(t, err)

	// A node with one child is one level above it.
	_, err = env.Compile("[1]")
	requireKind(t, err, KindLimit)
}

// TestExpressionDepthFarAboveLimit verifies that an expression far deeper than the limit fails with kind limit, also
// when the cel-go parser stops at its recursion limit before the validator runs. The failure must not crash.
func TestExpressionDepthFarAboveLimit(t *testing.T) {
	for _, shape := range depthShapes() {
		t.Run(shape, func(t *testing.T) {
			// Compile an expression with thousands of levels.
			_, err := newEnvironment(t, ScopeTransformation).Compile(nestedExpression(shape, 5000))
			requireKind(t, err, KindLimit)
		})
	}

	// Redundant parentheses add parser recursion but no syntax tree level, so they also reach the parser limit.
	_, err := newEnvironment(t, ScopeTransformation).Compile(strings.Repeat("(", 5000) + "1" + strings.Repeat(")", 5000))
	requireKind(t, err, KindLimit)
}

// TestExpressionDepthCallShape verifies the depth of nested calls, where each size call and its list argument add two
// levels. It complements the shapes with one level per nesting step.
func TestExpressionDepthCallShape(t *testing.T) {
	// nestedCalls returns pairs of size calls and list literals around a literal, which is 2*pairs+1 levels.
	nestedCalls := func(pairs int) string {
		return strings.Repeat("size([", pairs) + "1" + strings.Repeat("])", pairs)
	}

	// 31 pairs plus the innermost literal give 63 levels, which is within the limit.
	_, err := newEnvironment(t, ScopeTransformation).Compile(nestedCalls(31))
	require.NoError(t, err)

	// 32 pairs plus the literal give 65 levels, which is one level above the limit.
	_, err = newEnvironment(t, ScopeTransformation).Compile(nestedCalls(32))
	requireKind(t, err, KindLimit)
}
