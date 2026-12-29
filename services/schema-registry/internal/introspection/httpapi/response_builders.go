package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	manifestmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	sourcemappingmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

// ErrInvalid identifies content that cannot produce the shared JSON representation.
var ErrInvalid = errors.New("invalid API representation")

// BuildDescriptor projects validated artifact metadata into the shared wire contract.
func BuildDescriptor(value model.Descriptor, selected string) v1.ArtifactDescriptor {
	// Start with immutable identity and nonnull relationship collections before adding selection-dependent links.
	item := value.Artifact
	result := v1.ArtifactDescriptor{
		Kind:                      artifactmodel.Kind(item.Kind),
		ArtifactType:              item.Type,
		ArtifactRevision:          item.Revision,
		CreatedUnderSchemaVersion: item.CreatedUnderSchemaVersion,
		SchemaClass:               (*artifactmodel.SchemaClass)(item.SchemaClass),
		TargetSchemaVersion:       item.TargetSchemaVersion,
		CanonicalURI:              item.CanonicalURI,
		Payload: v1.Payload{
			MediaType: item.Payload.MediaType,
			Digest:    item.Payload.Digest,
			Size:      item.Payload.Size,
			Href:      "/v1/artifacts/" + item.Revision,
		},
		Resources:    make([]v1.Resource, 0, len(value.Resources)),
		Dependencies: make([]v1.Dependency, 0, len(value.Dependencies)),
		Links: v1.Links{
			v1.LinkTypeContent: "/v1/artifacts/" + item.Revision,
			v1.LinkTypeHistory: "/v1/artifact-kinds/" + item.Kind + "/" + item.Type + "/history",
		},
	}

	// Immutable descriptors remain release-independent; selected descriptors point back to their release selection.
	if selected == "" {
		result.Links[v1.LinkTypeSelf] = "/v1/artifacts/" + item.Revision + "/metadata"
	} else {
		result.SchemaVersion = selected
		result.Links[v1.LinkTypeSelf] = "/v1/releases/" + selected + "/artifacts/" + item.Kind + "/" + item.Type
	}
	if len(item.Extensions) > 0 {
		// Copy mutable JSON so building a response cannot expose the domain model's backing slice.
		result.Extensions = append(json.RawMessage(nil), item.Extensions...)
	}

	// Resource links always identify exact immutable revision-owned bytes.
	for _, resource := range value.Resources {
		result.Resources = append(result.Resources, resourceMetadata(item.Revision, resource))
	}

	// Use release selections for dependency navigation only when a release context exists.
	for _, dependency := range value.Dependencies {
		href := "/v1/artifacts/" + dependency.Revision + "/metadata"
		if selected != "" {
			href = "/v1/releases/" + selected + "/artifacts/" + dependency.Kind + "/" + dependency.ArtifactType
		}
		result.Dependencies = append(
			result.Dependencies,
			v1.Dependency{
				Kind:             artifactmodel.Kind(dependency.Kind),
				ArtifactType:     dependency.ArtifactType,
				ArtifactRevision: dependency.Revision,
				Href:             href,
			},
		)
	}

	// Expose specialized relationship and package routes only on selected schema and mapping descriptors.
	if selected != "" && item.Kind == "schema" {
		base := "/v1/releases/" + selected + "/schemas/" + item.Type
		result.Links[v1.LinkTypeContexts], result.Links[v1.LinkTypePackage], result.Links[v1.LinkTypeSourceMappings], result.Links[v1.LinkTypeStores] = base+"/contexts", base+"/package", "/v1/releases/"+selected+"/source-mappings?sourceArtifactType="+item.Type, base+"/stores"
	}
	if selected != "" && item.Kind == "source-mapping" {
		result.Links[v1.LinkTypeSelf] = "/v1/releases/" + selected + "/source-mappings/" + item.Type
		result.Links[v1.LinkTypePackage] = result.Links[v1.LinkTypeSelf] + "/package"
	}

	return result
}

// resourceMetadata builds integrity metadata and an immutable content link for a revision-owned resource.
func resourceMetadata(revision string, resource model.Resource) v1.Resource {
	// Publish integrity and ownership links without copying resource content into metadata responses.
	return v1.Resource{
		Name:      resource.Name,
		Role:      artifactmodel.ResourceRole(resource.Role),
		MediaType: resource.MediaType,
		Digest:    resource.Digest,
		Size:      resource.Size,
		Href:      "/v1/artifacts/" + revision + "/resources/" + resource.Name,
	}
}

// BuildMapping projects an already-validated mapping without interpreting its programs.
func BuildMapping(value model.SourceMapping, version string) v1.SourceMapping {
	// Index validated resource metadata so repeated program bindings reuse the same immutable content identity.
	resources := make(map[string]v1.Resource, len(value.Descriptor.Resources))
	for _, resource := range value.Descriptor.Resources {
		resources[resource.Name] = resourceMetadata(value.Descriptor.Artifact.Revision, resource)
	}
	result := v1.SourceMapping{
		ArtifactDescriptor: BuildDescriptor(value.Descriptor, version),
		SourceSchema:       schemaReference(version, value.Detail.SourceArtifactType, value.Detail.SourceRevision),
		Engine: v1.SourceMappingEngine{
			Language:         value.Detail.EngineLanguage,
			LanguageVersion:  value.Detail.EngineLanguageVersion,
			ExecutionProfile: value.Detail.ExecutionProfile,
		},
		Programs: v1.SourceMappingPrograms{
			Transformations: make([]v1.SourceMappingTransformation, 0, len(value.Detail.Transformations)),
		},
	}

	// Preserve an absent condition and the original semantic order of transformation bindings.
	if value.Detail.Condition != nil {
		resource := resources[value.Detail.Condition.ProgramName]
		result.Programs.Condition = &resource
	}
	for _, transformation := range value.Detail.Transformations {
		result.Programs.Transformations = append(
			result.Programs.Transformations,
			v1.SourceMappingTransformation{
				Resource:     resources[transformation.ProgramName],
				Cardinality:  sourcemappingmodel.Cardinality(transformation.Cardinality),
				TargetSchema: schemaReference(version, transformation.TargetArtifactType, transformation.TargetRevision),
			},
		)
	}
	return result
}

// schemaReference identifies an exact selected schema and links to its release-scoped content.
func schemaReference(version, artifactType, revision string) v1.SourceMappingSourceSchema {
	// Retain exact revision evidence alongside the selected schema's release-scoped content link.
	return v1.SourceMappingSourceSchema{
		ArtifactType:     artifactType,
		ArtifactRevision: revision,
		Content:          "/v1/releases/" + version + "/schemas/" + artifactType + "/content",
	}
}

// mappingPackageMetadata creates the actual wire model, leaving only embedded content empty.
// It includes all metadata and links before adding embedded content.
func mappingPackageMetadata(value model.SourceMappingPackage, version string) (v1.SourceMappingPackage, error) {
	// Reject incomplete package closures before allocating response metadata.
	if len(value.Schemas) == 0 || len(value.Programs) == 0 {
		return v1.SourceMappingPackage{}, fmt.Errorf("%w: mapping package content is missing", ErrInvalid)
	}
	base := "/v1/releases/" + version + "/source-mappings/" + value.Mapping.Artifact.Type
	body := v1.SourceMappingPackage{
		SchemaVersion: version,
		Mapping:       BuildMapping(model.SourceMapping{Descriptor: value.Mapping, Detail: value.Detail}, version),
		Schemas:       make([]v1.SchemaDocument, 0, len(value.Schemas)),
		Programs:      make([]v1.SourceMappingProgramContent, 0, len(value.Programs)),
		TargetStores:  make([]manifestmodel.Store, 0, len(value.Stores)),
		Links: v1.Links{
			v1.LinkTypeSelf:       base + "/package",
			v1.LinkTypeMapping:    base,
			v1.LinkTypeDescriptor: "/v1/artifacts/" + value.Mapping.Artifact.Revision,
		},
	}

	// Build all metadata first; content validation and encoding occur in the public package builder.
	for _, schema := range value.Schemas {
		body.Schemas = append(body.Schemas, v1.SchemaDocument{Metadata: BuildDescriptor(schema, version)})
	}
	for _, program := range value.Programs {
		body.Programs = append(
			body.Programs,
			v1.SourceMappingProgramContent{
				Name:      program.Name,
				Role:      artifactmodel.ResourceRole(program.Role),
				MediaType: program.MediaType,
				Digest:    program.Digest,
				Size:      program.Size,
			},
		)
	}

	// Preserve the service's ordered logical placements without introducing deployment-specific data.
	for _, store := range value.Stores {
		body.TargetStores = append(body.TargetStores, manifestmodel.Store(store.Store))
	}

	return body, nil
}

// BuildMappingPackage embeds schema documents and encodes exact program bytes as Base64 strings.
// Callers MUST validate release consistency, offline payload formats, and byte integrity before calling this function.
func BuildMappingPackage(value model.SourceMappingPackage, version string) (v1.SourceMappingPackage, error) {
	// Construct the complete metadata skeleton before embedding any mutable document bytes.
	body, err := mappingPackageMetadata(value, version)
	if err != nil {
		return v1.SourceMappingPackage{}, err
	}

	// Reject invalid extension JSON and schema documents rather than returning a partially assembled package.
	if len(body.Mapping.Extensions) > 0 {
		if _, err := strictjson.Object(body.Mapping.Extensions); err != nil {
			return v1.SourceMappingPackage{}, fmt.Errorf("%w: invalid mapping extensions JSON", ErrInvalid)
		}
	}
	for index, schema := range value.Schemas {
		// Recheck strict syntax and extension shape before copying any embedded document into the response model.
		if _, err := strictjson.Parse(schema.Artifact.Payload.Bytes); err != nil {
			return v1.SourceMappingPackage{}, fmt.Errorf("%w: invalid schema JSON", ErrInvalid)
		}
		if len(schema.Artifact.Extensions) > 0 {
			if _, err := strictjson.Object(schema.Artifact.Extensions); err != nil {
				return v1.SourceMappingPackage{}, fmt.Errorf("%w: invalid schema extensions JSON", ErrInvalid)
			}
		}
		// Keep an owned copy of the validated exact bytes; serialization must not modify the caller's document.
		body.Schemas[index].Document = append(json.RawMessage(nil), schema.Artifact.Payload.Bytes...)
	}

	// Verify declared program length and encode opaque bytes without executing or interpreting the programs.
	for index, program := range value.Programs {
		if int64(len(program.Bytes)) != program.Size {
			return v1.SourceMappingPackage{}, fmt.Errorf("%w: program byte length differs from its metadata", ErrInvalid)
		}
		body.Programs[index].Content = base64.StdEncoding.EncodeToString(program.Bytes)
	}

	return body, nil
}
