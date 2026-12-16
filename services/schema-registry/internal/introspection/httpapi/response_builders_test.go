package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	manifestmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
)

const testVersion = "1.2.3"

// testBytes supplies exact content integrity metadata for shared representation fixtures.
func testBytes(content []byte, mediaType string) model.ByteDescriptor {
	// Provide byte-backed builder metadata using the production digest spelling.
	return model.ByteDescriptor{
		MediaType: mediaType,
		Digest:    fmt.Sprintf("sha-256:%x", sha256.Sum256(content)),
		Size:      int64(len(content)),
		Bytes:     content,
	}
}

// testPackage supplies complete mapping metadata, schema documents, shared program bindings, and target stores for builder assertions.
func testPackage(program []byte) model.SourceMappingPackage {
	// Combine boolean and precision-sensitive schema documents with distinct source and target identities.
	sourceClass, targetClass, targetVersion := "source-record", "entity-type", testVersion
	source := model.Descriptor{Artifact: model.Artifact{
		Revision: "rev-source", Kind: "schema", Type: "incoming", CreatedUnderSchemaVersion: "1.0.0",
		SchemaClass: &sourceClass, CanonicalURI: "https://example.test/incoming",
		Payload:    testBytes([]byte("true"), "application/schema+json"),
		Extensions: []byte(`{"publisher":"source <&> 世界"}`),
	}}
	target := model.Descriptor{Artifact: model.Artifact{
		Revision: "rev-target", Kind: "schema", Type: "device", CreatedUnderSchemaVersion: "1.1.0",
		SchemaClass: &targetClass, CanonicalURI: "https://example.test/device",
		Payload:    testBytes([]byte(` { "type": "object", "title": "device <&> 世界", "minimum": 9007199254740991 } `), "application/schema+json"),
		Extensions: []byte(`{"publisher":{"name":"target","enabled":true}}`),
	}}

	// Include opaque shared programs and a large metadata-only ancillary resource that packages must not embed.
	condition := model.Resource{
		ArtifactRevision: "rev-mapping",
		Name:             "condition.bin",
		Role:             "program",
		ByteDescriptor:   testBytes([]byte{0, 0xff, 0x80}, "application/octet-stream"),
	}
	transformation := model.Resource{
		ArtifactRevision: "rev-mapping",
		Name:             "transform.bin",
		Role:             "program",
		ByteDescriptor:   testBytes(program, "application/octet-stream"),
	}
	ancillary := model.Resource{
		ArtifactRevision: "rev-mapping",
		Name:             "ancillary.bin",
		Role:             "attachment",
		MediaType:        "application/octet-stream",
		Digest:           testBytes(nil, "application/octet-stream").Digest,
		Size:             16 << 20,
	}
	mapping := model.Descriptor{
		Artifact: model.Artifact{
			Revision:                  "rev-mapping",
			Kind:                      "source-mapping",
			Type:                      "device-mapping",
			CreatedUnderSchemaVersion: "1.0.0",
			TargetSchemaVersion:       &targetVersion,
			CanonicalURI:              "https://example.test/device-mapping",
			Payload:                   testBytes([]byte(`{"formatVersion":1}`), "application/json"),
			Extensions:                []byte(`{"publisher":"mapping <&> 世界","number":9007199254740991}`),
		},
		Resources: []model.Resource{condition, transformation, ancillary},
		Dependencies: []model.Dependency{
			{ArtifactRevision: "rev-mapping", Kind: "schema", ArtifactType: "incoming", Revision: "rev-source"},
			{ArtifactRevision: "rev-mapping", Kind: "schema", ArtifactType: "device", Revision: "rev-target"},
		},
		SourceArtifactType: "incoming",
	}
	// Supply an already-resolved package closure; builder tests do not repeat service-level dependency or target-class validation.
	return model.SourceMappingPackage{
		Mapping: mapping,
		Detail: model.SourceMappingDetail{
			SchemaVersion:         testVersion,
			MappingRevision:       "rev-mapping",
			SourceArtifactType:    "incoming",
			SourceRevision:        "rev-source",
			TargetSchemaVersion:   testVersion,
			ExecutionProfile:      "opaque-profile",
			EngineLanguage:        "opaque-language",
			EngineLanguageVersion: "2026",
			Condition: &model.ProgramBinding{
				ProgramName:   condition.Name,
				ProgramDigest: condition.Digest,
			},
			Transformations: []model.SourceMappingTransformation{
				{
					ProgramName:        transformation.Name,
					ProgramDigest:      transformation.Digest,
					TargetArtifactType: "device",
					TargetRevision:     "rev-target",
					Cardinality:        "one",
				},
				{
					ProgramName:        transformation.Name,
					ProgramDigest:      transformation.Digest,
					TargetArtifactType: "incoming",
					TargetRevision:     "rev-source",
					Cardinality:        "many",
				},
			},
		},
		Programs: []model.Resource{condition, transformation},
		Schemas:  []model.Descriptor{source, target},
		Stores: []model.StorageEntry{
			{SchemaVersion: testVersion, ArtifactType: "device", Store: "data-center-inventory"},
			{SchemaVersion: testVersion, ArtifactType: "device", Store: "insights-repository"},
		},
	}
}

// testJSON serializes fixture or response models and fails the caller on unexpected encoding errors.
func testJSON(t testing.TB, value any) []byte {
	t.Helper()
	// Capture deterministic wire bytes for baseline comparisons while reporting serialization errors at the calling test.
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

// requireJSONKeys verifies the wire object contains exactly the expected contract fields.
func requireJSONKeys(t testing.TB, value any, keys ...string) {
	t.Helper()
	// Inspect the serialized object so omission tags and embedded fields participate in the exact contract assertion.
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(testJSON(t, value), &fields))
	actual := make([]string, 0, len(fields))
	for key := range fields {
		actual = append(actual, key)
	}
	require.ElementsMatch(t, keys, actual)
}

// TestBuildDescriptor verifies complete artifact, resource, dependency, extension, and release-dependent link metadata in the shared wire model.
func TestBuildDescriptor(t *testing.T) {
	// Cross artifact kind with immutable and release-selected contexts while saving input bytes to detect mutation.
	for _, kind := range []string{"schema", "source-mapping", "context"} {
		for _, version := range []string{"", testVersion} {
			t.Run(kind+"/"+version, func(t *testing.T) {
				value := testPackage(nil).Mapping
				value.Artifact.Kind = kind
				before := testJSON(t, value)
				got := BuildDescriptor(value, version)
				expected := v1.ArtifactDescriptor{
					SchemaVersion:             version,
					Kind:                      artifactmodel.Kind(kind),
					ArtifactType:              "device-mapping",
					ArtifactRevision:          "rev-mapping",
					CreatedUnderSchemaVersion: "1.0.0",
					TargetSchemaVersion:       value.Artifact.TargetSchemaVersion,
					CanonicalURI:              "https://example.test/device-mapping",
					Payload: v1.Payload{
						MediaType: "application/json",
						Digest:    value.Artifact.Payload.Digest,
						Size:      19,
						Href:      "/v1/artifacts/rev-mapping",
					},
					Resources: []v1.Resource{
						{
							Name:      "condition.bin",
							Role:      "program",
							MediaType: "application/octet-stream",
							Digest:    value.Resources[0].Digest,
							Size:      3,
							Href:      "/v1/artifacts/rev-mapping/resources/condition.bin",
						},
						{
							Name:      "transform.bin",
							Role:      "program",
							MediaType: "application/octet-stream",
							Digest:    value.Resources[1].Digest,
							Size:      0,
							Href:      "/v1/artifacts/rev-mapping/resources/transform.bin",
						},
						{
							Name:      "ancillary.bin",
							Role:      "attachment",
							MediaType: "application/octet-stream",
							Digest:    value.Resources[2].Digest,
							Size:      16 << 20,
							Href:      "/v1/artifacts/rev-mapping/resources/ancillary.bin",
						},
					},
					Dependencies: []v1.Dependency{
						{
							Kind:             "schema",
							ArtifactType:     "incoming",
							ArtifactRevision: "rev-source",
							Href:             "/v1/artifacts/rev-source/metadata",
						},
						{
							Kind:             "schema",
							ArtifactType:     "device",
							ArtifactRevision: "rev-target",
							Href:             "/v1/artifacts/rev-target/metadata",
						},
					},
					Extensions: json.RawMessage(`{"publisher":"mapping <&> 世界","number":9007199254740991}`),
					Links: v1.Links{
						"self": "/v1/artifacts/rev-mapping/metadata", "content": "/v1/artifacts/rev-mapping",
						"history": "/v1/artifact-kinds/" + kind + "/device-mapping/history",
					},
				}

				// Adapt expected self, dependency, and specialized links only when the descriptor has a selected release.
				if version != "" {
					expected.Links["self"] = "/v1/releases/1.2.3/artifacts/" + kind + "/device-mapping"
					expected.Dependencies[0].Href = "/v1/releases/1.2.3/artifacts/schema/incoming"
					expected.Dependencies[1].Href = "/v1/releases/1.2.3/artifacts/schema/device"
					if kind == "schema" {
						expected.Links["contexts"] = "/v1/releases/1.2.3/schemas/device-mapping/contexts"
						expected.Links["package"] = "/v1/releases/1.2.3/schemas/device-mapping/package"
						expected.Links["sourceMappings"] = "/v1/releases/1.2.3/source-mappings?sourceArtifactType=device-mapping"
						expected.Links["stores"] = "/v1/releases/1.2.3/schemas/device-mapping/stores"
					}
					if kind == "source-mapping" {
						expected.Links["self"] = "/v1/releases/1.2.3/source-mappings/device-mapping"
						expected.Links["package"] = "/v1/releases/1.2.3/source-mappings/device-mapping/package"
					}
				}

				// Compare both Go values and wire bytes, then prove building left the source model unchanged.
				require.Equal(t, expected, got)
				require.Equal(t, testJSON(t, expected), testJSON(t, got))
				require.Equal(t, before, testJSON(t, value), "descriptor building must not mutate its input")
			})
		}
	}
}

// TestBuildDescriptorEmptyCollectionsAndOptionalFields verifies absent optional metadata is omitted while empty relationship collections remain JSON arrays.
func TestBuildDescriptorEmptyCollectionsAndOptionalFields(t *testing.T) {
	// Build zero-value metadata to check explicit relationship arrays and omitted optional fields independently.
	got := BuildDescriptor(model.Descriptor{}, "")
	require.NotNil(t, got.Resources)
	require.Empty(t, got.Resources)
	require.NotNil(t, got.Dependencies)
	require.Empty(t, got.Dependencies)
	requireJSONKeys(t, got, "kind", "artifactType", "artifactRevision", "createdUnderSchemaVersion", "canonicalUri", "payload", "resources", "dependencies", "links")
	require.Contains(t, string(testJSON(t, got)), `"resources":[],"dependencies":[]`)

	schema := testPackage(nil).Schemas[0]
	require.Equal(t, artifactmodel.SchemaClassSource, *BuildDescriptor(schema, testVersion).SchemaClass)
}

// TestBuildMappingAndPackagePreserveCompleteContract verifies enriched mapping fields, ordered transformations, embedded schemas, opaque Base64 programs, and target stores.
func TestBuildMappingAndPackagePreserveCompleteContract(t *testing.T) {
	// Preserve an input baseline before building metadata with ordered, shared program bindings.
	value := testPackage([]byte{0, 0xff, 0x80, 0x7f})
	before := testJSON(t, value)
	mapping := BuildMapping(model.SourceMapping{Descriptor: value.Mapping, Detail: value.Detail}, testVersion)

	require.Equal(t, BuildDescriptor(value.Mapping, testVersion), mapping.ArtifactDescriptor)
	require.Equal(t, v1.SourceMappingSourceSchema{
		ArtifactRevision: "rev-source",
		ArtifactType:     "incoming",
		Content:          "/v1/releases/1.2.3/schemas/incoming/content",
	}, mapping.SourceSchema)
	require.Equal(t, v1.SourceMappingEngine{
		ExecutionProfile: "opaque-profile",
		Language:         "opaque-language",
		LanguageVersion:  "2026",
	}, mapping.Engine)

	condition := v1.Resource{
		Name:      "condition.bin",
		Role:      "program",
		MediaType: "application/octet-stream",
		Digest:    value.Programs[0].Digest,
		Size:      3,
		Href:      "/v1/artifacts/rev-mapping/resources/condition.bin",
	}
	program := v1.Resource{
		Name:      "transform.bin",
		Role:      "program",
		MediaType: "application/octet-stream",
		Digest:    value.Programs[1].Digest,
		Size:      4,
		Href:      "/v1/artifacts/rev-mapping/resources/transform.bin",
	}
	require.Equal(t, &condition, mapping.Programs.Condition)
	require.Equal(t, []v1.SourceMappingTransformation{
		{
			Resource: program,
			TargetSchema: v1.SourceMappingSourceSchema{
				ArtifactRevision: "rev-target",
				ArtifactType:     "device",
				Content:          "/v1/releases/1.2.3/schemas/device/content",
			},
			Cardinality: "one",
		},
		{
			Resource: program,
			TargetSchema: v1.SourceMappingSourceSchema{
				ArtifactRevision: "rev-source",
				ArtifactType:     "incoming",
				Content:          "/v1/releases/1.2.3/schemas/incoming/content",
			},
			Cardinality: "many",
		},
	}, mapping.Programs.Transformations)

	// Build the embedded package from the same closure and retain its complete mapping metadata unchanged.
	body, err := BuildMappingPackage(value, testVersion)
	require.NoError(t, err)
	require.Equal(t, testVersion, body.SchemaVersion)
	require.Equal(t, mapping, body.Mapping)
	require.Equal(t, []manifestmodel.Store{manifestmodel.StoreDataCenterInventory, manifestmodel.StoreInsightsRepository}, body.TargetStores)
	require.Equal(t, v1.Links{
		"self":    "/v1/releases/1.2.3/source-mappings/device-mapping/package",
		"mapping": "/v1/releases/1.2.3/source-mappings/device-mapping", "descriptor": "/v1/artifacts/rev-mapping",
	}, body.Links)
	require.Len(t, body.Programs, 2, "the already-deduplicated shared transformation appears once")

	// Round-trip each embedded program and verify content metadata without including ancillary resource bytes.
	for index, expected := range value.Programs {
		got := body.Programs[index]
		require.Equal(t, v1.SourceMappingProgramContent{
			Name:      expected.Name,
			Role:      artifactmodel.ResourceRole(expected.Role),
			MediaType: expected.MediaType,
			Digest:    expected.Digest,
			Size:      expected.Size,
			Content:   base64.StdEncoding.EncodeToString(expected.Bytes),
		}, got)
		decoded, err := base64.StdEncoding.DecodeString(got.Content)
		require.NoError(t, err)
		require.Equal(t, expected.Bytes, decoded)
		require.Equal(t, expected.Digest, fmt.Sprintf("sha-256:%x", sha256.Sum256(decoded)))
	}
	require.Len(t, body.Schemas, 2)
	for index, schema := range value.Schemas {
		require.Equal(t, BuildDescriptor(schema, testVersion), body.Schemas[index].Metadata)
		require.Equal(t, schema.Artifact.Payload.Bytes, []byte(body.Schemas[index].Document))
	}
	require.Len(t, body.Mapping.Resources, 3, "the ancillary resource remains metadata-only")
	require.EqualValues(t, 16<<20, body.Mapping.Resources[2].Size)
	require.Less(t, len(testJSON(t, body)), 16<<10)
	require.Equal(t, before, testJSON(t, value))

	// Assert exact nested wire keys so missing fields and unintended metadata exposure both fail the test.
	requireJSONKeys(t, body, "schemaVersion", "mapping", "programs", "schemas", "targetStores", "links")
	requireJSONKeys(t, mapping, "schemaVersion", "kind", "artifactType", "artifactRevision", "createdUnderSchemaVersion", "targetSchemaVersion", "canonicalUri", "payload", "resources", "dependencies", "extensions", "links", "sourceSchema", "engine", "programs")
	requireJSONKeys(t, body.Schemas[0].Metadata, "schemaVersion", "kind", "artifactType", "artifactRevision", "createdUnderSchemaVersion", "schemaClass", "canonicalUri", "payload", "resources", "dependencies", "extensions", "links")
	requireJSONKeys(t, mapping.Payload, "mediaType", "digest", "size", "href")
	requireJSONKeys(t, program, "name", "role", "mediaType", "digest", "size", "href")
	requireJSONKeys(t, mapping.Dependencies[0], "kind", "artifactType", "artifactRevision", "href")
	requireJSONKeys(t, mapping.SourceSchema, "artifactRevision", "artifactType", "content")
	requireJSONKeys(t, mapping.Engine, "executionProfile", "language", "languageVersion")
	requireJSONKeys(t, mapping.Programs, "condition", "transformations")
	requireJSONKeys(t, mapping.Programs.Transformations[0], "name", "role", "mediaType", "digest", "size", "href", "targetSchema", "cardinality")
	requireJSONKeys(t, body.Programs[0], "name", "role", "mediaType", "digest", "size", "content")
	requireJSONKeys(t, body.Schemas[0], "metadata", "document")
}

// TestBuildMappingWithoutConditionOrStores verifies absent conditions and empty placement sets preserve their intended optional and collection shapes.
func TestBuildMappingWithoutConditionOrStores(t *testing.T) {
	// Remove optional condition content and placements while retaining a valid transformation program closure.
	value := testPackage(nil)
	value.Detail.Condition = nil
	value.Programs = value.Programs[1:]
	value.Stores = nil
	body, err := BuildMappingPackage(value, testVersion)
	require.NoError(t, err)
	require.Nil(t, body.Mapping.Programs.Condition)
	requireJSONKeys(t, body.Mapping.Programs, "transformations")
	require.NotNil(t, body.TargetStores)
	require.Empty(t, body.TargetStores)
	require.Contains(t, string(testJSON(t, body)), `"targetStores":[]`)

	// Metadata building preserves an explicit empty transformations array independently of package completeness rules.
	value.Detail.Transformations = nil
	mapping := BuildMapping(model.SourceMapping{Descriptor: value.Mapping, Detail: value.Detail}, testVersion)
	require.NotNil(t, mapping.Programs.Transformations)
	require.Empty(t, mapping.Programs.Transformations)
	require.JSONEq(t, `{"transformations":[]}`, string(testJSON(t, mapping.Programs)))
}

// TestMappingPackageContent verifies Base64 padding, boolean schemas, Unicode escaping, and precision-sensitive numeric literals.
// Building preserves raw document bytes and leaves input models unchanged.
func TestMappingPackageContent(t *testing.T) {
	// Cross Base64 padding boundaries with boolean, Unicode, whitespace, and precision-sensitive JSON documents.
	documents := []struct {
		name string
		raw  string
	}{
		{"true", "true"},
		{"false", " false \n"},
		{"empty-object", " { } \n"},
		{"escaped-unicode-object", " {\n\t\"title\": \"<&> 世界 \u2028 \u2029 \\u2028\", \"nested\": [true, false, null] } "},
		// Accepted numeric boundaries retain their original spelling rather than round-tripping through binary floating-point values.
		{"exact-numbers", ` { "maximum": 9007199254740991, "decimal": 1.2300000000000000000000001, "exponent": 1e-100, "negativeZero": -0 } `},
	}
	for _, length := range []int{0, 1, 2, 3, 4, 1 << 20} {
		for _, document := range documents {
			t.Run(fmt.Sprintf("bytes-%d/%s", length, document.name), func(t *testing.T) {
				value := testPackage(bytes.Repeat([]byte{0xfb}, length))
				value.Schemas[1].Artifact.Payload = testBytes([]byte(document.raw), "application/schema+json")
				before := testJSON(t, value)
				body, err := BuildMappingPackage(value, testVersion)
				require.NoError(t, err)
				encoded := testJSON(t, body)
				require.Equal(t, base64.StdEncoding.EncodedLen(length), len(body.Programs[1].Content))
				require.Equal(t, base64.StdEncoding.EncodeToString(value.Programs[1].Bytes), body.Programs[1].Content)
				require.Equal(t, document.raw, string(body.Schemas[1].Document), "building preserves exact raw document bytes")
				// Serialization may normalize JSON whitespace and escaping, but building preserves raw input documents and domain models.
				var decoded struct {
					Schemas []struct{ Document json.RawMessage }
				}
				require.NoError(t, json.Unmarshal(encoded, &decoded))
				require.Equal(t, testJSON(t, json.RawMessage(document.raw)), []byte(decoded.Schemas[1].Document))
				require.Equal(t, before, testJSON(t, value))
			})
		}
	}
}

// TestMappingPackageRejectsNonIJSONDocuments checks builder defenses without rounding or silently repairing stored content.
func TestMappingPackageRejectsNonIJSONDocuments(t *testing.T) {
	// Reuse strict JSON defects while leaving schema-semantic validation to the snapshot service's format checks.
	for name, raw := range invalidDocuments() {
		if name == "schema type" {
			// The snapshot service validates schema semantics; builders receive offline-validated formats.
			continue
		}
		t.Run(name, func(t *testing.T) {
			// Inject the document into a complete byte-backed package so the builder reaches its defensive parsing phase.
			value := testPackage(nil)
			value.Schemas[1].Artifact.Payload = testBytes([]byte(raw), "application/schema+json")
			// A failed build returns the representation sentinel and a zero value, never a partial metadata skeleton.
			body, err := BuildMappingPackage(value, testVersion)
			require.ErrorIs(t, err, ErrInvalid)
			require.Equal(t, v1.SourceMappingPackage{}, body)
		})
	}
}

// TestMappingPackageRejectsInvalidContent verifies absent content, invalid JSON, and mismatched program sizes fail representation validation.
func TestMappingPackageRejectsInvalidContent(t *testing.T) {
	// Isolate missing closure members, malformed JSON, and impossible program sizes against fresh complete fixtures.
	tests := []struct {
		name   string
		change func(*model.SourceMappingPackage)
		want   error
	}{
		{
			"zero-value",
			func(value *model.SourceMappingPackage) { *value = model.SourceMappingPackage{} },
			ErrInvalid,
		},
		{
			"nil-schemas",
			func(value *model.SourceMappingPackage) { value.Schemas = nil },
			ErrInvalid,
		},
		{
			"empty-schemas",
			func(value *model.SourceMappingPackage) { value.Schemas = []model.Descriptor{} },
			ErrInvalid,
		},
		{
			"nil-programs",
			func(value *model.SourceMappingPackage) { value.Programs = nil },
			ErrInvalid,
		},
		{
			"empty-programs",
			func(value *model.SourceMappingPackage) { value.Programs = []model.Resource{} },
			ErrInvalid,
		},
		{
			"nil-schema-bytes",
			func(value *model.SourceMappingPackage) { value.Schemas[0].Artifact.Payload.Bytes = nil },
			ErrInvalid,
		},
		{
			"empty-schema-bytes",
			func(value *model.SourceMappingPackage) { value.Schemas[0].Artifact.Payload.Bytes = []byte{} },
			ErrInvalid,
		},
		{
			"invalid-schema",
			func(value *model.SourceMappingPackage) { value.Schemas[0].Artifact.Payload.Bytes = []byte(`{"type":`) },
			ErrInvalid,
		},
		{
			"trailing-schema-value",
			func(value *model.SourceMappingPackage) {
				value.Schemas[0].Artifact.Payload.Bytes = []byte(`true false`)
			},
			ErrInvalid,
		},
		{
			"invalid-mapping-extensions",
			func(value *model.SourceMappingPackage) { value.Mapping.Artifact.Extensions = []byte(`{`) },
			ErrInvalid,
		},
		{
			"invalid-schema-extensions",
			func(value *model.SourceMappingPackage) { value.Schemas[1].Artifact.Extensions = []byte(`undefined`) },
			ErrInvalid,
		},
		{
			"negative-program-size",
			func(value *model.SourceMappingPackage) { value.Programs[1].Size = -1 },
			ErrInvalid,
		},
		{
			"minimum-program-size",
			func(value *model.SourceMappingPackage) { value.Programs[1].Size = math.MinInt64 },
			ErrInvalid,
		},
		{
			"maximum-program-size-mismatch",
			func(value *model.SourceMappingPackage) { value.Programs[1].Size = math.MaxInt64 },
			ErrInvalid,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value := testPackage([]byte{1, 2, 3})
			test.change(&value)
			// Every invalid input returns the stable cause and a zero package rather than a partially constructed response.
			body, err := BuildMappingPackage(value, testVersion)
			require.ErrorIs(t, err, test.want)
			require.Equal(t, v1.SourceMappingPackage{}, body)
		})
	}
}

// TestBuildMappingPackageRejectsMismatchedProgramBytes verifies declared program sizes must match actual bytes before a package can encode.
func TestBuildMappingPackageRejectsMismatchedProgramBytes(t *testing.T) {
	// Vary declared size independently from actual bytes, including missing and unexpected nonempty content.
	for _, test := range []struct {
		name string
		size int64
		raw  []byte
	}{
		{"missing-bytes", 1, nil},
		{"short-bytes", 4, []byte{1, 2, 3}},
		{"extra-bytes", 2, []byte{1, 2, 3}},
		{"nonempty-zero-size", 0, []byte{1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			value := testPackage(test.raw)
			value.Programs[1].Size = test.size
			body, err := BuildMappingPackage(value, testVersion)
			require.ErrorIs(t, err, ErrInvalid)
			require.Equal(t, v1.SourceMappingPackage{}, body)
		})
	}
}

// TestBuildMappingPackageCopiesMutableJSON verifies response documents and extensions do not share mutable backing bytes with input models.
func TestBuildMappingPackageCopiesMutableJSON(t *testing.T) {
	// Build from a saved baseline, then mutate every response-owned mutable collection and copied document category.
	value := testPackage([]byte{1, 2, 3})
	before := testJSON(t, value)
	body, err := BuildMappingPackage(value, testVersion)
	require.NoError(t, err)
	body.Mapping.Extensions[0] = '['
	body.Schemas[0].Metadata.Extensions[0] = '['
	body.Schemas[0].Document[0] = 'f'
	body.Mapping.Resources[0].Name = "changed"
	body.Mapping.Dependencies[0].ArtifactType = "changed"
	body.Mapping.Programs.Transformations[0].Name = "changed"
	body.Mapping.Programs.Condition.Name = "changed"
	body.Programs[0].Name = "changed"
	body.TargetStores[0] = "changed"
	body.Mapping.Links["self"] = "changed"
	body.Links["self"] = "changed"

	// No response mutation may reach domain input through shared backing storage or map identity.
	require.Equal(t, before, testJSON(t, value), "output mutations must not change immutable domain inputs")
}

// TestBuildConcurrentImmutableInput verifies simultaneous builders yield stable results without mutating shared fixture state.
func TestBuildConcurrentImmutableInput(t *testing.T) {
	// Establish expected serialized output before parallel builders share the same immutable package input.
	value := testPackage(bytes.Repeat([]byte{0, 0xff, 0x80}, 1024))
	before := testJSON(t, value)
	expected, err := BuildMappingPackage(value, testVersion)
	require.NoError(t, err)
	encoded := testJSON(t, expected)
	t.Run("concurrent", func(t *testing.T) {
		for index := range 12 {
			t.Run(fmt.Sprintf("reader-%d", index), func(t *testing.T) {
				t.Parallel()
				for range 5 {
					body, err := BuildMappingPackage(value, testVersion)
					require.NoError(t, err)
					require.Equal(t, encoded, testJSON(t, body))
					// Mutating one result must not affect other builders or the input.
					body.Mapping.Extensions[0] = '['
					body.Schemas[0].Document[0] = 'f'
					body.Links["self"] = "changed"
				}
			})
		}
	})
	// The enclosing subtest joins its parallel children before checking the shared input baseline.
	require.Equal(t, before, testJSON(t, value))
}
