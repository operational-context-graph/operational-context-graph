package manifest_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/test/shared/corpus"
)

const manifestSchemaURL = "https://example.test/schema-release-manifest-v0.1.0.json"

func loadManifestJSONSchema(t *testing.T) *jsonschema.Compiler {
	t.Helper()
	// Load the repository schema as JSON before registering it under a stable resource URL.
	schemaBytes, err := os.ReadFile("../../../docs/specifications/schema-release-manifest-v0.1.0.json")
	require.NoError(t, err)
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaBytes))
	require.NoError(t, err)
	// Enable format assertions so URI constraints participate in structural validation.
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	require.NoError(t, compiler.AddResource(manifestSchemaURL, document))
	return compiler
}

func compileManifestJSONSchema(t *testing.T, compiler *jsonschema.Compiler, definition string) *jsonschema.Schema {
	t.Helper()
	// Select either the complete document or one reusable definition from the registered schema.
	location := manifestSchemaURL
	if definition != "" {
		location += "#/$defs/" + definition
	}
	schema, err := compiler.Compile(location)
	require.NoError(t, err)
	return schema
}

// TestManifestJSONSchemaValidFixtures checks existing manifest fixtures against the version 0.1.0 JSON Schema.
// It validates parsed structure, not canonical bytes, artifact content, or release history.
func TestManifestJSONSchemaValidFixtures(t *testing.T) {
	// Compile the complete specification schema once for the known-valid fixture table.
	compiler := loadManifestJSONSchema(t)
	schema := compileManifestJSONSchema(t, compiler, "")
	tests := []struct {
		name string
		file string
	}{
		{name: "specification example", file: "examples/release-manifest-spec-example.json"},
		{name: "initial release", file: "valid-initial.json"},
		{name: "initial release with extension", file: "valid-initial-with-extension.json"},
		{name: "example initial release", file: "examples/initial.json"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Decode the fixture's JSON structure, then validate it independently of production manifest parsing.
			document, err := jsonschema.UnmarshalJSON(bytes.NewReader(corpus.ReadFixture(t, test.file)))
			require.NoError(t, err)
			require.NoError(t, schema.Validate(document))
		})
	}
}
