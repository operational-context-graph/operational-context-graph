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
	for _, seed := range jsonworkloads.Workloads() {
		_, err := strictjson.Parse(seed.Input)
		require.Equal(f, seed.Valid, err == nil, seed.Name)
		f.Add(seed.Input)
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		original := bytes.Clone(input)
		value, err := strictjson.Parse(input)
		require.Equal(t, original, input, "parser changed caller bytes")
		if err != nil {
			require.Nil(t, value, "failed parse exposed a partial value")
			return
		}
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		// Escaping can expand an accepted value beyond the input byte profile.
		if len(encoded) > schemaartifacts.MaxArtifactBytes {
			return
		}
		roundTrip, err := strictjson.Parse(encoded)
		require.NoError(t, err)
		require.Equal(t, value, roundTrip)
	})
}

// FuzzParseUnicode checks that successful parsing preserves the original JSON's Unicode values under independent JCS validation.
func FuzzParseUnicode(f *testing.F) {
	for _, seed := range []string{
		`"\ud800"`, `"\udfff"`, `{"\ud800":true}`, `[{"nested":"\ud800"}]`,
		`"\ud83d\ude00"`, `"\\ud800"`, `"\u005cud800"`, `"�"`, `"\ufffd"`,
		`"\ufdd0"`, `"\udbff\udfff"`, `"\u"`, `"\`, `"é"`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		value, err := strictjson.Parse([]byte(input))
		if err != nil {
			return
		}
		canonical, err := jcs.Transform([]byte(input))
		require.NoError(t, err, "successful parsing must not hide invalid Unicode")
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		roundTrip, err := jcs.Transform(encoded)
		require.NoError(t, err)
		assert.Equal(t, canonical, roundTrip)
	})
}

// FuzzStrictJSONOptions checks that default options equal Parse and that permissive options accept every Parse result.
// It enforces that relaxing options only widens the accepted set, and that no call changes caller bytes.
func FuzzStrictJSONOptions(f *testing.F) {
	// Setup: seed with the shared workloads and with inputs that the relaxing options target.
	for _, seed := range jsonworkloads.Workloads() {
		f.Add(seed.Input)
	}
	for _, seed := range []string{
		`"\ufdd0"`, `9007199254740993`, `1e400`, `{"a":1,"a":2}`, `"\ud800"`, ``, `[[[[0]]]]`, `{"a":[1.10,1e3]}`,
	} {
		f.Add([]byte(seed))
	}
	// Setup: the most permissive options are shared by every fuzz iteration, which is allowed because options are read-only.
	permissive := strictjson.Options{
		MaxBytes:              strictjson.NoLimit,
		MaxDepth:              strictjson.NoLimit,
		MaxObjectMembers:      strictjson.NoLimit,
		MaxArrayEntries:       strictjson.NoLimit,
		MaxStringBytes:        strictjson.NoLimit,
		AllowNoncharacters:    true,
		AllowUnboundedNumbers: true,
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		original := bytes.Clone(input)
		// Action: parse with the Registry entry point and with the default options.
		value, err := strictjson.Parse(input)
		defaultValue, defaultErr := strictjson.ParseWithOptions(input, strictjson.DefaultOptions())
		// Assertion: both paths agree on the value and on the error.
		require.Equal(t, value, defaultValue, "Parse and default options disagree on the value")
		require.Equal(t, err, defaultErr, "Parse and default options disagree on the error")

		// Action: parse with the permissive options.
		relaxedValue, relaxedErr := strictjson.ParseWithOptions(input, permissive)
		// Assertion: no call changed the caller bytes, and a failure exposes no partial value.
		require.Equal(t, original, input, "parser changed caller bytes")
		if relaxedErr != nil {
			require.Nil(t, relaxedValue, "failed parse exposed a partial value")
		}
		// Assertion: whatever Parse accepts, the permissive options accept with an equal value.
		if err != nil {
			return
		}
		require.NoError(t, relaxedErr, "permissive options rejected an input that Parse accepts")
		require.Equal(t, value, relaxedValue, "permissive options changed the value")
	})
}
