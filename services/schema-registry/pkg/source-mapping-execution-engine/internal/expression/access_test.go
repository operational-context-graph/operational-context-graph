package expression

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestAccessChains verifies that the access chain analysis for lineage follows the lineage rules of the language
// specification. Every maximal chain of constant member names and indexes that starts at source or item gives one
// pointer, a non-constant index ends a chain and marks it dynamic, and a variable without access gives the empty
// pointer.
func TestAccessChains(t *testing.T) {
	tests := []struct {
		name  string
		scope Scope
		text  string
		want  []Access
	}{
		{
			name: "dot chain",
			text: "source.a.b",
			want: []Access{{Root: RootSource, Pointer: "/a/b"}},
		},
		{
			name: "bracket chain",
			text: "source['a']['b']",
			want: []Access{{Root: RootSource, Pointer: "/a/b"}},
		},
		{
			name: "variable without access",
			text: "size(source)",
			want: []Access{{Root: RootSource, Pointer: ""}},
		},
		{
			name: "dynamic index",
			text: "source.items[source.position]",
			want: []Access{
				{Root: RootSource, Pointer: "/items", Dynamic: true},
				{Root: RootSource, Pointer: "/position"},
			},
		},
		{
			name:  "presence test on item",
			scope: ScopeIteration,
			text:  "has(item.a)",
			want:  []Access{{Root: RootItem, Pointer: "/a"}},
		},
		{
			name:  "item without access",
			scope: ScopeIteration,
			text:  "item",
			want:  []Access{{Root: RootItem, Pointer: ""}},
		},
		{
			name: "constant index",
			text: "source.list[0].name",
			want: []Access{{Root: RootSource, Pointer: "/list/0/name"}},
		},
		{
			name: "access after dynamic index",
			text: "source.items[source.i].name",
			want: []Access{
				{Root: RootSource, Pointer: "/items", Dynamic: true},
				{Root: RootSource, Pointer: "/i"},
			},
		},
		{
			name: "negative index is not constant",
			text: "source.list[-1]",
			want: []Access{{Root: RootSource, Pointer: "/list", Dynamic: true}},
		},
		{
			name: "computed index",
			text: "source.list[1 + 1]",
			want: []Access{{Root: RootSource, Pointer: "/list", Dynamic: true}},
		},
		{
			name: "escaped tokens",
			text: "source['a/b']['~c']",
			want: []Access{{Root: RootSource, Pointer: "/a~1b/~0c"}},
		},
		{
			name: "chains in order of appearance",
			text: "source.b + source.a",
			want: []Access{
				{Root: RootSource, Pointer: "/b"},
				{Root: RootSource, Pointer: "/a"},
			},
		},
		{
			name: "repeated chain once",
			text: "source.a.b + source.a.b",
			want: []Access{{Root: RootSource, Pointer: "/a/b"}},
		},
		{
			name: "different chains share a prefix",
			text: "source.items[0] == source.items[source.i][0]",
			want: []Access{
				{Root: RootSource, Pointer: "/items/0"},
				{Root: RootSource, Pointer: "/items", Dynamic: true},
				{Root: RootSource, Pointer: "/i"},
			},
		},
		{
			name: "repeated chain stays dynamic after a constant appearance",
			text: "source.items[source.i] + source.items",
			want: []Access{
				{Root: RootSource, Pointer: "/items", Dynamic: true},
				{Root: RootSource, Pointer: "/i"},
			},
		},
		{
			name: "repeated chain becomes dynamic after a constant appearance",
			text: "source.items + source.items[source.i]",
			want: []Access{
				{Root: RootSource, Pointer: "/items", Dynamic: true},
				{Root: RootSource, Pointer: "/i"},
			},
		},
		{
			name:  "same pointer for both roots",
			scope: ScopeIteration,
			text:  "source.a == item.a",
			want: []Access{
				{Root: RootSource, Pointer: "/a"},
				{Root: RootItem, Pointer: "/a"},
			},
		},
		{
			name: "chain inside literals and calls",
			text: "[{'k': source.a}, source.b.lowerAscii()]",
			want: []Access{
				{Root: RootSource, Pointer: "/a"},
				{Root: RootSource, Pointer: "/b"},
			},
		},
		{
			name: "member of a literal is not a chain",
			text: "{'a': 1}.a + [source.x][0]",
			want: []Access{{Root: RootSource, Pointer: "/x"}},
		},
		{
			name: "appendix A temperature",
			text: "(double(source.asset.temperature_f) - 32.0) * 5.0 / 9.0",
			want: []Access{{Root: RootSource, Pointer: "/asset/temperature_f"}},
		},
		{
			name: "no access",
			text: "1 + 2",
			want: []Access{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Use the transformation scope unless the expression reads item.
			scope := tt.scope
			if scope == 0 {
				scope = ScopeTransformation
			}

			// Compile and compare the chains, including the non-nil empty list.
			accesses := mustCompile(t, scope, tt.text).Accesses()
			assert.NotNil(t, accesses)
			assert.Equal(t, tt.want, accesses)
		})
	}
}

// TestAccessesReturnsCopy verifies that the caller cannot change the access chains of a compiled program. A compiled
// program is immutable and shared by concurrent evaluations.
func TestAccessesReturnsCopy(t *testing.T) {
	// Change the first returned list.
	program := mustCompile(t, ScopeTransformation, "source.a")
	first := program.Accesses()
	first[0].Pointer = "/changed"
	first[0].Dynamic = true

	// A later call returns the original chain.
	assert.Equal(t, []Access{{Root: RootSource, Pointer: "/a"}}, program.Accesses())
}
