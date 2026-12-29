package fuzz

import (
	"bytes"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/test/shared/corpus"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/test/shared/jsonworkloads"
)

// FuzzManifestParse verifies canonical manifest acceptance without changing submitted bytes.
func FuzzManifestParse(f *testing.F) {
	// Start with an accepted manifest and add standalone JSON workloads as mutation seeds.
	initial := bytes.TrimSuffix(corpus.ReadFixture(f, "valid-initial.json"), []byte("\n"))
	f.Add(initial)
	for _, seed := range jsonworkloads.Workloads() {
		f.Add(seed.Input)
		if !seed.Valid {
			continue
		}
		// Valid extension values also reach canonicalization and typed manifest parsing.
		wrapped := append([]byte(`{"extensions":{"org.example.profile":`), seed.Input...)
		wrapped = append(wrapped, []byte(`},`)...)
		wrapped = append(wrapped, initial[1:]...)
		if _, err := strictjson.Parse(wrapped); err != nil {
			continue // The enclosing manifest can exceed the depth boundary.
		}
		// Confirm each wrapped seed is canonical and parseable before adding it to the corpus.
		canonical, err := jcs.Transform(wrapped)
		require.NoError(f, err)
		_, err = manifest.Parse(canonical)
		require.NoError(f, err, seed.Name)
		f.Add(canonical)
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		// Parse arbitrary bytes and verify that neither success nor failure changes the input.
		original := bytes.Clone(input)
		parsed, err := manifest.Parse(input)
		require.Equal(t, original, input)
		if err != nil {
			// Failed parsing must not expose partial authoritative manifest bytes.
			require.Empty(t, parsed.Raw)
			return
		}
		// Accepted manifests retain the submitted bytes and already satisfy canonical encoding.
		require.Equal(t, input, parsed.Raw)
		canonical, err := jcs.Transform(parsed.Raw)
		require.NoError(t, err)
		require.Equal(t, input, canonical)
		// Parsing the canonical bytes again must preserve the complete typed manifest.
		again, err := manifest.Parse(canonical)
		require.NoError(t, err)
		require.Equal(t, parsed, again)
	})
}
