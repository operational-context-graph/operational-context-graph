package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
)

// invalidDocuments supplies syntactically valid JSON that violates retained format or structural constraints.
func invalidDocuments() map[string]string {
	// Expand one object beyond the member limit while keeping its JSON syntax valid and member names unique.
	members := make([]string, schemaartifacts.MaxObjectMembers+1)
	for index := range members {
		members[index] = fmt.Sprintf(`"x%d":true`, index)
	}
	// Isolate semantic, duplicate-member, numeric, and structural defects so each test targets one retained validation boundary.
	return map[string]string{
		"schema type":          `{"type":17}`,
		"duplicate":            `{"type":"object","type":"string"}`,
		"unsafe integer":       `{"minimum":9007199254740992}`,
		"nonfinite exponent":   `{"minimum":1e400}`,
		"depth max plus one":   `{"examples":` + strings.Repeat("[", schemaartifacts.MaxJSONDepth) + "0" + strings.Repeat("]", schemaartifacts.MaxJSONDepth) + `}`,
		"members max plus one": "{" + strings.Join(members, ",") + "}",
		"entries max plus one": `{"enum":[` + strings.Repeat("0,", schemaartifacts.MaxArrayEntries) + `0]}`,
		"string max plus one":  `{"title":"` + strings.Repeat("x", schemaartifacts.MaxJSONStringBytes+1) + `"}`,
	}
}

// TestSchemaDocumentFormatsFailBeforeSuccess covers content and every package embedding path.
func TestSchemaDocumentFormatsFailBeforeSuccess(t *testing.T) {
	// Reuse each invalid stored document across direct content, schema packages, and both mapping-package representations.
	for name, raw := range invalidDocuments() {
		t.Run(name, func(t *testing.T) {
			// Refresh descriptor integrity so the malformed format reaches document validation rather than failing the digest check.
			fixture := mappingFixture()
			schema := fixture.selections["schema/device"]
			schema.Payload = fixtureBytes([]byte(raw), artifactmodel.SchemaMediaType)
			fixture.selections["schema/device"], fixture.artifacts[schema.Revision] = schema, schema
			server := artifactTestServer(fixture)
			for _, path := range []string{
				"/v1/releases/1.0.0/schemas/device/content",
				"/v1/releases/1.0.0/schemas/device/package",
				mappingBase + "/package",
				"/v1/releases/1.0.0/schemas/device/source-mappings/packages",
			} {
				for _, method := range []string{http.MethodGet, http.MethodHead} {
					// Execute the same read for both methods and require version-aware failure without success validators.
					response := serveArtifactRequest(server, method, path)
					require.Equal(t, http.StatusInternalServerError, response.Code, path)
					assert.Equal(t, "1.0.0", response.Header().Get("Schema-Version"))
					assert.Equal(t, "1.0.0", response.Header().Get("Selected-Schema-Version"))
					assert.Empty(t, response.Header().Get("ETag"))
					if method == http.MethodGet {
						// Atomic assembly must not expose any schema document or earlier collection item in the error body.
						assert.Contains(t, response.Body.String(), `"code":"inconsistent-registry-state"`)
						assert.NotContains(t, response.Body.String(), `"document":`)
						assert.NotContains(t, response.Body.String(), `"items":`)
					} else {
						assert.Empty(t, response.Body.String())
					}
				}
			}
		})
	}
}

// TestContextDocumentFormatsFailAtomically rejects invalid JSON-LD and strict-JSON failures in a later bound context.
func TestContextDocumentFormatsFailAtomically(t *testing.T) {
	// Extend structural failures with JSON-LD-specific invalid context shapes and duplicate context declarations.
	documents := invalidDocuments()
	documents["invalid context"] = `{"@context":42}`
	documents["duplicate context"] = `{"@context":{},"@context":{}}`
	for name, raw := range documents {
		t.Run(name, func(t *testing.T) {
			// Keep the first context valid and append a later corrupt context with otherwise consistent integrity metadata.
			fixture := schemaFixture()
			late := fixture.artifacts["rev-context"]
			late.Revision = "rev-context-late"
			late.Payload = fixtureBytes([]byte(raw), artifactmodel.ContextMediaType)
			fixture.artifacts[late.Revision] = late
			fixture.bindings["1.0.0\x00rev-schema"] = append(
				fixture.bindings["1.0.0\x00rev-schema"],
				model.SchemaContextBinding{ContextRevision: late.Revision},
			)
			// A later context failure must replace the entire package with one classified error.
			response := serveArtifactRequest(artifactTestServer(fixture), http.MethodGet, "/v1/releases/1.0.0/schemas/device/package")
			require.Equal(t, http.StatusInternalServerError, response.Code)
			assert.Contains(t, response.Body.String(), `"code":"inconsistent-registry-state"`)
			assert.NotContains(t, response.Body.String(), `"document":`)
		})
	}
}

// TestLaterPackageInvalidSchemaReturnsNoPage ensures a valid first package never leaks before a later schema fails.
func TestLaterPackageInvalidSchemaReturnsNoPage(t *testing.T) {
	// Give only the later mapping an additional target whose bytes are JSON but not a valid JSON Schema.
	fixture := multiMappingFixture()
	target := fixture.selections["schema/device"]
	target.Type, target.Revision = "late-target", "rev-late-target"
	target.Payload = fixtureBytes([]byte(`{"type":17}`), artifactmodel.SchemaMediaType)
	fixture.selections["schema/late-target"], fixture.artifacts[target.Revision] = target, target
	mapping := fixture.selections["source-mapping/device-mapping-two"]
	detail := fixture.mappings[mapping.Revision]
	detail.Transformations = append([]model.SourceMappingTransformation(nil), detail.Transformations...)
	detail.Transformations[0].TargetArtifactType, detail.Transformations[0].TargetRevision = target.Type, target.Revision
	setMappingFixture(fixture, mapping, detail)

	// Request both packages together and require failure before the valid first package can become visible.
	response := serveArtifactRequest(artifactTestServer(fixture), http.MethodGet, candidateBase+"/packages?limit=2")
	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Contains(t, response.Body.String(), `"code":"inconsistent-registry-state"`)
	assert.NotContains(t, response.Body.String(), `"items":`)
	assert.NotContains(t, response.Body.String(), `"mapping":`)
}

// TestOfflineSelectedDocumentReferencesPreserveValidPackages covers catalog payloads and named JSON-LD 1.1 resources.
func TestOfflineSelectedDocumentReferencesPreserveValidPackages(t *testing.T) {
	// Register a selected schema payload under an exact catalog alias used by the package's root schema.
	fixture := multiMappingFixture()
	schema := fixture.selections["schema/device"]
	target := fixture.selections["schema/located-in"]
	const schemaURI = "https://example.test/selected-schema"
	schema.Payload = fixtureBytes([]byte(` { "$ref": "`+schemaURI+`" } `), artifactmodel.SchemaMediaType)
	fixture.selections["schema/device"], fixture.artifacts[schema.Revision] = schema, schema
	fixture.uris["1.0.0\x00"+schemaURI] = model.URIEntry{
		SchemaVersion:    "1.0.0",
		URI:              schemaURI,
		ArtifactRevision: target.Revision,
	}

	// Resolve the bound context through an owned JSON-LD 1.1 resource in the same selected release.
	context := fixture.artifacts["rev-context"]
	const contextURI = "https://example.test/selected-context"
	context.Payload = fixtureBytes([]byte(`{"@context":"`+contextURI+`"}`), artifactmodel.ContextMediaType)
	fixture.artifacts[context.Revision], fixture.selections["context/device"] = context, context
	name := "context.json"
	fixture.resources[context.Revision] = []model.Resource{{
		ArtifactRevision: context.Revision,
		Name:             name,
		Role:             "context",
		ByteDescriptor:   fixtureBytes([]byte(`{"@context":{"@version":1.1,"@protected":true,"name":"https://example.test/name"}}`), "application/json"),
	}}
	fixture.uris["1.0.0\x00"+contextURI] = model.URIEntry{
		SchemaVersion:    "1.0.0",
		URI:              contextURI,
		ArtifactRevision: context.Revision,
		ResourceName:     &name,
	}

	// All direct and aggregate representations must validate the release-closed references and produce success validators.
	server := artifactTestServer(fixture)
	for _, path := range []string{
		"/v1/releases/1.0.0/schemas/device/content",
		"/v1/releases/1.0.0/schemas/device/package",
		mappingBase + "/package",
		candidateBase + "/packages",
	} {
		response := serveArtifactRequest(server, http.MethodGet, path)
		require.Equal(t, http.StatusOK, response.Code, path+": "+response.Body.String())
		assert.NotEmpty(t, response.Header().Get("ETag"))
	}

	// Content keeps exact immutable bytes; embedding keeps reference values rather than expanding or rewriting documents.
	response := serveArtifactRequest(server, http.MethodGet, "/v1/releases/1.0.0/schemas/device/content")
	assert.Equal(t, string(schema.Payload.Bytes), response.Body.String())
	response = serveArtifactRequest(server, http.MethodGet, "/v1/releases/1.0.0/schemas/device/package")
	assert.Contains(t, response.Body.String(), `"document":{"$ref":"`+schemaURI+`"}`)
	assert.Contains(t, response.Body.String(), `"document":{"@context":"`+contextURI+`"}`)
}

// TestRelativeSelectedReferencesUseDocumentBases keeps relative schema and root-context references release-scoped.
func TestRelativeSelectedReferencesUseDocumentBases(t *testing.T) {
	// Map a relative schema reference to an exact alias resolved against the immutable schema document URI.
	fixture := multiMappingFixture()
	schema := fixture.selections["schema/device"]
	schema.Payload = fixtureBytes(
		[]byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$ref":"shared-schema"}`),
		artifactmodel.SchemaMediaType,
	)
	fixture.selections["schema/device"], fixture.artifacts[schema.Revision] = schema, schema
	const schemaURI = "https://registry.example.test/v1/resources/schema/device/shared-schema"
	fixture.uris["1.0.0\x00"+schemaURI] = model.URIEntry{
		SchemaVersion:    "1.0.0",
		URI:              schemaURI,
		ArtifactRevision: "rev-edge",
	}

	// Independently resolve a relative root context against its own immutable URI, not the schema's base.
	context := fixture.artifacts["rev-context"]
	context.Payload = fixtureBytes([]byte(`{"@context":"shared-context"}`), artifactmodel.ContextMediaType)
	fixture.artifacts[context.Revision], fixture.selections["context/device"] = context, context
	const contextURI = "https://registry.example.test/v1/resources/context/device/shared-context"
	name := "context.json"
	fixture.resources[context.Revision] = []model.Resource{{
		ArtifactRevision: context.Revision,
		Name:             name,
		Role:             "context",
		ByteDescriptor:   fixtureBytes([]byte(`{"@context":{"@version":1.1,"name":"https://example.test/name"}}`), "application/json"),
	}}
	fixture.uris["1.0.0\x00"+contextURI] = model.URIEntry{
		SchemaVersion:    "1.0.0",
		URI:              contextURI,
		ArtifactRevision: context.Revision,
		ResourceName:     &name,
	}

	// Successful package validation must preserve both original relative reference spellings in the embedded documents.
	response := serveArtifactRequest(artifactTestServer(fixture), http.MethodGet, "/v1/releases/1.0.0/schemas/device/package")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"$ref":"shared-schema"`)
	assert.Contains(t, response.Body.String(), `"@context":"shared-context"`)
}

// TestOfflineReferencesRejectInvalidCatalogDocuments checks release isolation, integrity, and operational error classification.
func TestOfflineReferencesRejectInvalidCatalogDocuments(t *testing.T) {
	// Mutate one lookup invariant at a time while keeping the root schema reference and selected release stable.
	const uri = "https://example.test/selected-schema"
	for _, test := range []struct {
		name   string
		mutate func(*artifactTestSnapshot)
		status int
	}{
		// An unresolved key must never trigger external retrieval.
		{
			"missing catalog entry",
			func(s *artifactTestSnapshot) { s.uris = nil },
			http.StatusInternalServerError,
		},
		{
			"wrong release",
			func(s *artifactTestSnapshot) {
				// A catalog response cannot substitute metadata from another release.
				entry := s.uris["1.0.0\x00"+uri]
				entry.SchemaVersion = "2.0.0"
				s.uris["1.0.0\x00"+uri] = entry
			},
			http.StatusInternalServerError,
		},
		{
			"wrong catalog key",
			func(s *artifactTestSnapshot) {
				// Returned metadata must retain the exact lookup key rather than a similar alias.
				entry := s.uris["1.0.0\x00"+uri]
				entry.URI = "https://example.test/other"
				s.uris["1.0.0\x00"+uri] = entry
			},
			http.StatusInternalServerError,
		},
		// Global visibility alone cannot replace membership in the selected release.
		{
			"not selected",
			func(s *artifactTestSnapshot) { delete(s.selections, "schema/located-in") },
			http.StatusInternalServerError,
		},
		{
			"wrong selection",
			func(s *artifactTestSnapshot) {
				// A logical selection must resolve to the exact revision owned by the catalog entry.
				value := s.selections["schema/located-in"]
				value.Revision = "historical"
				s.selections["schema/located-in"] = value
			},
			http.StatusInternalServerError,
		},
		{
			"bad payload digest",
			func(s *artifactTestSnapshot) {
				// Descriptor disagreement must fail even when the referenced document's JSON is otherwise valid.
				value := s.selections["schema/located-in"]
				value.Payload.Size++
				s.selections["schema/located-in"] = value
			},
			http.StatusInternalServerError,
		},
		{
			"duplicate member",
			func(s *artifactTestSnapshot) {
				// Update integrity metadata around duplicate members to isolate strict parsing from byte-integrity rejection.
				value := s.selections["schema/located-in"]
				value.Payload = fixtureBytes([]byte(`{"type":"object","type":"string"}`), artifactmodel.SchemaMediaType)
				s.selections["schema/located-in"] = value
			},
			http.StatusInternalServerError,
		},
		{
			"timeout",
			func(s *artifactTestSnapshot) {
				// Operational dependency failures retain retryable HTTP classification instead of becoming corruption.
				s.revisionErrors = map[string]error{"rev-edge": context.DeadlineExceeded}
			},
			http.StatusServiceUnavailable,
		},
		{
			"opaque program",
			func(s *artifactTestSnapshot) {
				// JSON media types cannot make program resources eligible for document loading or interpretation.
				name := "program.json"
				entry := s.uris["1.0.0\x00"+uri]
				entry.ResourceName = &name
				s.uris["1.0.0\x00"+uri] = entry
				s.resources["rev-edge"] = []model.Resource{{
					ArtifactRevision: "rev-edge",
					Name:             name,
					Role:             "program",
					ByteDescriptor:   fixtureBytes([]byte(`{"type":"object"}`), "application/json"),
				}}
			},
			http.StatusInternalServerError,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Build a valid release-closed reference before applying the case's isolated catalog or content defect.
			fixture := multiMappingFixture()
			value := fixture.selections["schema/device"]
			value.Payload = fixtureBytes([]byte(`{"$ref":"`+uri+`"}`), artifactmodel.SchemaMediaType)
			fixture.selections["schema/device"] = value
			fixture.uris["1.0.0\x00"+uri] = model.URIEntry{SchemaVersion: "1.0.0", URI: uri, ArtifactRevision: "rev-edge"}
			test.mutate(fixture)

			// Require a version-aware atomic error and distinguish retryable outages from inconsistent stored documents.
			response := serveArtifactRequest(artifactTestServer(fixture), http.MethodGet, "/v1/releases/1.0.0/schemas/device/content")
			require.Equal(t, test.status, response.Code, response.Body.String())
			assert.Equal(t, "1.0.0", response.Header().Get("Schema-Version"))
			assert.Equal(t, "1.0.0", response.Header().Get("Selected-Schema-Version"))
			assert.Empty(t, response.Header().Get("ETag"))
			assert.NotContains(t, response.Body.String(), `"$ref":`)
			if test.status == http.StatusServiceUnavailable {
				assert.Contains(t, response.Body.String(), `"code":"registry-unavailable"`)
				assert.NotEmpty(t, response.Header().Get("Retry-After"))
			} else {
				assert.Contains(t, response.Body.String(), `"code":"inconsistent-registry-state"`)
			}
		})
	}
}

// TestDocumentValidationNeverFetchesExternalReferences keeps network, filesystem, and environment identifiers inert.
func TestDocumentValidationNeverFetchesExternalReferences(t *testing.T) {
	// Count every possible HTTP canary access and release its server even if a later assertion fails.
	var requests atomic.Int64
	canary := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	t.Cleanup(canary.Close)

	// None of these uncataloged network, filesystem, or environment identifiers may become a document source.
	for _, uri := range []string{canary.URL + "/schema", "file:///not-a-schema", "env:SCHEMA_DOCUMENT"} {
		fixture := schemaFixture()
		value := fixture.selections["schema/device"]
		value.Payload = fixtureBytes([]byte(`{"$ref":"`+uri+`"}`), artifactmodel.SchemaMediaType)
		fixture.selections["schema/device"] = value
		response := serveArtifactRequest(artifactTestServer(fixture), http.MethodGet, "/v1/releases/1.0.0/schemas/device/content")
		require.Equal(t, http.StatusInternalServerError, response.Code)
	}

	// Rejected references must leave the external canary untouched across the complete request set.
	assert.Zero(t, requests.Load())
}
