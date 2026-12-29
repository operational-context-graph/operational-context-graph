package fuzz

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/test/shared/jsonworkloads"
)

// FuzzStrictJSONParse checks no-panic parsing, input ownership, and exact value round trips.
func FuzzStrictJSONParse(f *testing.F) {
	// Check each seed's declared validity before using it as a fuzzing starting point.
	for _, seed := range jsonworkloads.Workloads() {
		_, err := strictjson.Parse(seed.Input)
		require.Equal(f, seed.Valid, err == nil, seed.Name)
		f.Add(seed.Input)
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		// Preserve a copy to verify parsing never changes caller-owned bytes.
		original := bytes.Clone(input)
		value, err := strictjson.Parse(input)
		require.Equal(t, original, input, "parser changed caller bytes")
		if err != nil {
			// Rejected inputs must not leave a partially decoded value available to callers.
			require.Nil(t, value, "failed parse exposed a partial value")
			return
		}
		// Encode accepted values with an independent encoder before checking the round trip.
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		// Escaping can expand an accepted value beyond the input byte profile.
		if len(encoded) > schemaartifacts.MaxArtifactBytes {
			return
		}
		// Within the byte limit, decoding the encoded value must preserve its exact structure.
		roundTrip, err := strictjson.Parse(encoded)
		require.NoError(t, err)
		require.Equal(t, value, roundTrip)
	})
}

// FuzzParseUnicode checks that successful parsing preserves the original JSON's Unicode values under independent JCS validation.
func FuzzParseUnicode(f *testing.F) {
	// Seed malformed surrogates, escaped literals, replacement characters, and valid Unicode boundaries.
	for _, seed := range []string{
		`"\ud800"`, `"\udfff"`, `{"\ud800":true}`, `[{"nested":"\ud800"}]`,
		`"\ud83d\ude00"`, `"\\ud800"`, `"\u005cud800"`, `"�"`, `"\ufffd"`,
		`"\ufdd0"`, `"\udbff\udfff"`, `"\u"`, `"\`, `"é"`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		// Only successful strict parses proceed to independent Unicode validation.
		value, err := strictjson.Parse([]byte(input))
		if err != nil {
			return
		}
		// Canonicalize the original input to ensure parsing did not silently repair invalid Unicode.
		canonical, err := jcs.Transform([]byte(input))
		require.NoError(t, err, "successful parsing must not hide invalid Unicode")
		// Compare canonical encodings before and after decoding to detect changed Unicode values.
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		roundTrip, err := jcs.Transform(encoded)
		require.NoError(t, err)
		assert.Equal(t, canonical, roundTrip)
	})
}
