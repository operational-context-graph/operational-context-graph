// Package artifact implements read-only artifact-discovery use cases.
package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"sort"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	sourcemappingmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

// Service reads immutable artifacts through request-scoped snapshots.
type Service struct{ reader release.Reader }

// ErrReleaseNotFound distinguishes an invisible selected release from a missing artifact.
var ErrReleaseNotFound = errors.New("selected release not found")

// ErrArtifactNotFound distinguishes an invisible resource owner from a missing named resource.
var ErrArtifactNotFound = errors.New("owning artifact not found")

// New creates an artifact-discovery service.
func New(reader release.Reader) *Service {
	// Retain the reader for request-scoped snapshots; construction performs no reads.
	return &Service{reader: reader}
}

// Result preserves current and selected release metadata with a read result.
type Result[T any] struct {
	Current  model.CurrentState
	Selected string
	Value    T
}

// Page is one release-selected artifact page.
type Page struct {
	Current model.CurrentState
	Items   []model.Descriptor
}

// SchemaPackage contains the selected schema and its bound context documents.
// Documents remain raw JSON so boolean schemas preserve their exact JSON value.
type SchemaPackage struct {
	Schema   model.Descriptor
	Contexts []model.Descriptor
}

// SchemaStoreAssignments contains schema identity and placements from the same snapshot.
type SchemaStoreAssignments struct {
	Schema model.Artifact
	Stores []model.StorageEntry
}

// HistoryItem combines an activated selection with its immutable creation version.
type HistoryItem struct {
	model.ReleaseArtifact
	CreatedUnderSchemaVersion string
}

// SchemaStores resolves schema metadata and logical store assignments within one snapshot.
func (s *Service) SchemaStores(ctx context.Context, version, artifactType string) (Result[SchemaStoreAssignments], error) {
	var result Result[SchemaStoreAssignments]

	// Resolve release metadata and read the schema and store assignments within one snapshot.
	// This keeps the response consistent if the current release changes during the request.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Resolve the schema first to distinguish a missing schema from one without store assignments.
		descriptor, err := loadDescriptor(readCtx, snapshot, version, "schema", artifactType)
		if err != nil {
			return err
		}
		schema := descriptor.Artifact

		// The schema class determines whether store assignments are required or forbidden.
		// A missing class indicates inconsistent stored metadata.
		if schema.SchemaClass == nil {
			return fmt.Errorf("schema class: %w", postgres.ErrInconsistentState)
		}

		// Load logical store assignments from the same release that selects the schema.
		entries, err := snapshot.StorageEntries(readCtx, version, artifactType)
		if err != nil {
			return err
		}

		// Source-record schemas MUST have no store assignments.
		// Canonical schemas MUST have at least one assignment.
		// Treat violations as inconsistent state rather than a valid empty result.
		if *schema.SchemaClass == "source-record" {
			if len(entries) != 0 {
				return fmt.Errorf("source record stores: %w", postgres.ErrInconsistentState)
			}
		} else if len(entries) == 0 {
			return fmt.Errorf("canonical stores: %w", postgres.ErrInconsistentState)
		}

		// Return assignments in deterministic store-name order, independent of storage retrieval order.
		sort.Slice(entries, func(first, second int) bool { return entries[first].Store < entries[second].Store })
		result.Value = SchemaStoreAssignments{Schema: schema, Stores: entries}

		return nil
	})

	// Retain current-release metadata and the requested version, including when the read fails.
	result.Current, result.Selected = current, version
	return result, err
}

// read resolves current and optional selected releases before running an artifact operation in the same snapshot.
// It distinguishes a missing release from a missing item and preserves safely resolved versions on failures.
func (s *Service) read(ctx context.Context, selected string, fn func(context.Context, release.Snapshot) error) (model.CurrentState, error) {
	var current model.CurrentState

	// Establish current-release visibility before resolving an optional selection or running the operation.
	err := s.reader.Read(ctx, func(readCtx context.Context, snapshot release.Snapshot) error {
		if _, err := snapshot.CurrentRelease(readCtx); err != nil {
			return requestError(snapshot.CurrentState(), "", err)
		}
		current = snapshot.CurrentState()

		// Validate an explicit release selection within the same snapshot as the operation.
		if selected != "" {
			// Selection failures must not report an artifact-specific absence or an unresolved selected version.
			if _, err := snapshot.Release(readCtx, selected); err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					err = fmt.Errorf("%w: %w", ErrReleaseNotFound, err)
				}
				return requestError(current, "", err)
			}
		}

		// Attach resolved release metadata to operation failures without replacing their error classification.
		if err := fn(readCtx, snapshot); err != nil {
			return requestError(current, selected, err)
		}
		return nil
	})

	// Preserve any current-release metadata resolved before a later failure.
	return current, err
}

// requestError attaches resolved release metadata while retaining the underlying error classification.
func requestError(current model.CurrentState, selected string, err error) error {
	// Keep request context on the error so callers can recover metadata when no value is available.
	return release.WithRequestMetadata(current, selected, err)
}

// GetReleaseArtifact gets one release-selected immutable revision.
func (s *Service) GetReleaseArtifact(ctx context.Context, version, kind, artifactType string) (Result[model.Artifact], error) {
	var result Result[model.Artifact]

	// Resolve through the selected release rather than assuming the current release selects the same revision.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		value, err := snapshot.ReleaseArtifact(readCtx, version, kind, artifactType)
		if err != nil {
			return err
		}
		result.Value = value
		return nil
	})

	// Return current-release metadata alongside the requested selection, even when resolution fails.
	result.Current, result.Selected = current, version
	return result, err
}

// ReleaseDescriptor gets complete metadata scoped to one selected release.
func (s *Service) ReleaseDescriptor(ctx context.Context, version, kind, artifactType string) (Result[model.Descriptor], error) {
	var result Result[model.Descriptor]

	// Keep release selection and descriptor enrichment within one consistent snapshot.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Resolve the selected immutable revision before loading its attached metadata.
		value, err := snapshot.ReleaseArtifact(readCtx, version, kind, artifactType)
		if err != nil {
			return err
		}

		// Resources and dependencies belong to the immutable revision rather than its logical artifact type.
		resources, err := snapshot.Resources(readCtx, value.Revision)
		if err != nil {
			return err
		}
		dependencies, err := snapshot.Dependencies(readCtx, value.Revision)
		if err != nil {
			return err
		}
		descriptor := model.Descriptor{Artifact: value, Resources: resources, Dependencies: dependencies}

		// Mapping source types come from the release-specific projection, not the generic artifact metadata.
		if value.Kind == "source-mapping" {
			detail, err := snapshot.SourceMappingByRevision(readCtx, version, value.Revision)
			if err != nil {
				return err
			}
			descriptor.SourceArtifactType = detail.SourceArtifactType
		}
		result.Value = descriptor
		return nil
	})

	// Preserve release context independently of whether descriptor enrichment succeeds.
	result.Current, result.Selected = current, version
	return result, err
}

// ImmutableDescriptor gets complete metadata without release-dependent links.
func (s *Service) ImmutableDescriptor(ctx context.Context, revision string) (Result[model.Descriptor], error) {
	var result Result[model.Descriptor]

	// Use current-release visibility without selecting a release-specific logical artifact.
	current, err := s.read(ctx, "", func(readCtx context.Context, snapshot release.Snapshot) error {
		value, err := snapshot.Artifact(readCtx, revision)
		if err != nil {
			return err
		}

		// Enrich by immutable revision only; omit release-dependent mapping details.
		resources, err := snapshot.Resources(readCtx, value.Revision)
		if err != nil {
			return err
		}
		dependencies, err := snapshot.Dependencies(readCtx, value.Revision)
		if err != nil {
			return err
		}
		result.Value = model.Descriptor{Artifact: value, Resources: resources, Dependencies: dependencies}
		return nil
	})

	// Report current-release metadata without claiming an explicit release selection.
	result.Current = current
	return result, err
}

// List returns a filtered, bounded release-selected artifact page.
func (s *Service) List(ctx context.Context, version string, filter model.ArtifactFilter, afterKind, afterType *string, limit int) (Page, error) {
	var result Page

	// Select and enrich the entire page within one snapshot to avoid mixing release states.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Apply filtering, the compound pagination cursor, and the bound before loading per-artifact metadata.
		items, err := snapshot.ReleaseArtifacts(readCtx, version, filter, afterKind, afterType, limit)
		if err != nil {
			return err
		}

		// Preserve query order while attaching revision-scoped resources and dependencies to each item.
		result.Items = make([]model.Descriptor, 0, len(items))
		for _, value := range items {
			resources, err := snapshot.Resources(readCtx, value.Revision)
			if err != nil {
				return err
			}
			dependencies, err := snapshot.Dependencies(readCtx, value.Revision)
			if err != nil {
				return err
			}
			descriptor := model.Descriptor{Artifact: value, Resources: resources, Dependencies: dependencies}

			// Only source mappings need release-specific source-type enrichment.
			if value.Kind == "source-mapping" {
				detail, err := snapshot.SourceMappingByRevision(readCtx, version, value.Revision)
				if err != nil {
					return err
				}
				descriptor.SourceArtifactType = detail.SourceArtifactType
			}
			result.Items = append(result.Items, descriptor)
		}
		return nil
	})

	// Keep current-release metadata available even if page loading or enrichment fails.
	result.Current = current
	return result, err
}

// SchemaPackage resolves a selected schema and all bound contexts in one read snapshot.
func (s *Service) SchemaPackage(ctx context.Context, version, artifactType string) (Result[SchemaPackage], error) {
	var result Result[SchemaPackage]

	// Resolve the schema, bindings, and context descriptors from one release-consistent snapshot.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Verify the schema descriptor and require a JSON Schema document before following context bindings.
		schema, err := loadDescriptor(readCtx, snapshot, version, "schema", artifactType)
		if err != nil {
			return err
		}
		if schema.Artifact.Payload.MediaType != "application/schema+json" {
			return fmt.Errorf("schema media type: %w", postgres.ErrInconsistentState)
		}

		// Bindings depend on both the selected release and the schema revision.
		bindings, err := snapshot.ContextBindings(readCtx, version, schema.Artifact.Revision)
		if err != nil {
			return err
		}
		contexts := make([]model.Descriptor, 0, len(bindings))
		seenContexts := make(map[string]struct{}, len(bindings))
		for _, binding := range bindings {
			// Reject duplicate bindings rather than silently hiding inconsistent stored relationships.
			if _, exists := seenContexts[binding.ContextRevision]; exists {
				return fmt.Errorf("duplicate context binding: %w", postgres.ErrInconsistentState)
			}
			seenContexts[binding.ContextRevision] = struct{}{}

			// Each binding MUST resolve to a context artifact with the expected JSON-LD context media type.
			contextArtifact, err := snapshot.Artifact(readCtx, binding.ContextRevision)
			if err != nil || contextArtifact.Kind != "context" {
				return fmt.Errorf("load bound context: %w", postgres.ErrInconsistentState)
			}
			if contextArtifact.Payload.MediaType != `application/ld+json;profile="http://www.w3.org/ns/json-ld#context"` {
				return fmt.Errorf("context media type: %w", postgres.ErrInconsistentState)
			}

			// Preserve binding order while enriching each context with its revision-scoped relationships.
			resources, err := snapshot.Resources(readCtx, contextArtifact.Revision)
			if err != nil {
				return err
			}
			dependencies, err := snapshot.Dependencies(readCtx, contextArtifact.Revision)
			if err != nil {
				return err
			}
			contexts = append(contexts, model.Descriptor{Artifact: contextArtifact, Resources: resources, Dependencies: dependencies})
		}

		// Publish the package only after every bound context passes validation and enrichment.
		result.Value = SchemaPackage{Schema: schema, Contexts: contexts}
		return nil
	})

	// Retain release context even if a schema or bound context prevents package assembly.
	result.Current, result.Selected = current, version
	return result, err
}

// SourceMappingPackage resolves one mapping by its own logical artifact type.
func (s *Service) SourceMappingPackage(ctx context.Context, version, mappingType string) (Result[model.SourceMappingPackage], error) {
	var result Result[model.SourceMappingPackage]

	// Validate metadata and assemble content within the same selected-release snapshot.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Scope the schema metadata cache to this snapshot and release.
		mapping, err := loadSourceMapping(readCtx, snapshot, version, mappingType, make(schemaMetadataCache))
		if err != nil {
			return err
		}

		// Load verified program bytes, schema documents, and target stores without executing mapping programs.
		result.Value, err = assembleSourceMappingPackage(readCtx, snapshot, version, mapping)
		return err
	})

	// Return release context even when metadata validation or content assembly fails.
	result.Current, result.Selected = current, version
	return result, err
}

// SourceMappingMetadata returns the shared enriched model without executing programs.
func (s *Service) SourceMappingMetadata(ctx context.Context, version, mappingType string) (Result[model.SourceMapping], error) {
	var result Result[model.SourceMapping]

	// Validate the mapping and its references using a cache local to this snapshot and release.
	// Metadata loading removes content bytes and does not assemble a source-mapping package.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		var err error
		result.Value, err = loadSourceMapping(readCtx, snapshot, version, mappingType, make(schemaMetadataCache))
		return err
	})

	// Preserve release context independently of whether mapping validation succeeds.
	result.Current, result.Selected = current, version
	return result, err
}

// schemaMetadataCache belongs to one read snapshot and one selected release only.
type schemaMetadataCache map[string]model.Artifact

// loadSourceMapping verifies descriptor, projection, dependency, and program-binding agreement before returning metadata.
// schemas MUST belong to this snapshot and selected release; returned metadata omits content bytes.
func loadSourceMapping(ctx context.Context, snapshot release.Snapshot, version, mappingType string, schemas schemaMetadataCache) (model.SourceMapping, error) {
	// Load the verified immutable descriptor and its release-specific projection before comparing their contents.
	descriptor, err := loadDescriptor(ctx, snapshot, version, "source-mapping", mappingType)
	if err != nil {
		return model.SourceMapping{}, err
	}
	detail, err := snapshot.SourceMappingByRevision(ctx, version, descriptor.Artifact.Revision)
	if err != nil {
		return model.SourceMapping{}, sourceMappingDependencyError(err)
	}

	// Require the mapping document, descriptor, and projection to agree on identity and release coordinates.
	parsed, err := sourcemappingmodel.Parse(descriptor.Artifact.Payload.Bytes)
	if err != nil || parsed.ID != descriptor.Artifact.Type || detail.MappingRevision != descriptor.Artifact.Revision || detail.SchemaVersion != version || parsed.SourceSchema.ID != detail.SourceArtifactType || descriptor.Artifact.TargetSchemaVersion == nil || *descriptor.Artifact.TargetSchemaVersion != detail.TargetSchemaVersion {
		return model.SourceMapping{}, fmt.Errorf("mapping descriptor agreement: %w", postgres.ErrInconsistentState)
	}

	// Validate engine settings and program structure before comparing individual bindings by position.
	if parsed.Engine.Language != detail.EngineLanguage || parsed.Engine.LanguageVersion != detail.EngineLanguageVersion || parsed.Engine.ExecutionProfile != detail.ExecutionProfile || len(parsed.Programs.Transformations) != len(detail.Transformations) || (parsed.Programs.Condition == nil) != (detail.Condition == nil) {
		return model.SourceMapping{}, postgres.ErrInconsistentState
	}

	// Build a unique resource index after checking ownership, identifiers, media types, sizes, and digests.
	// When content bytes are present, verify their integrity as well as their metadata.
	resources := make(map[string]model.Resource, len(descriptor.Resources))
	for _, resource := range descriptor.Resources {
		_, _, mediaErr := mime.ParseMediaType(resource.MediaType)
		if _, duplicate := resources[resource.Name]; duplicate || resource.ArtifactRevision != detail.MappingRevision || !artifactmodel.ValidLogicalType(resource.Role) || !artifactmodel.ValidResourceName(resource.Name) || mediaErr != nil || len(resource.MediaType) > schemaartifacts.MaxIdentifierBytes || resource.Size < 0 || resource.Size > schemaartifacts.MaxArtifactBytes || !artifactmodel.ValidDigest(resource.Digest) || resource.Bytes != nil && !validPayload(resource.ByteDescriptor) {
			return model.SourceMapping{}, postgres.ErrInconsistentState
		}
		resources[resource.Name] = resource
	}

	// Track references to detect program resources that do not participate in the mapping.
	referenced := make(map[string]bool)

	// Bind opaque programs by name and digest; introspection never evaluates their contents.
	bind := func(reference sourcemappingmodel.ProgramReference, projected model.ProgramBinding) bool {
		// Compare the document reference, projected binding, and resource metadata as one agreement check.
		resource, exists := resources[reference.ProgramRef]
		referenced[reference.ProgramRef] = true
		return exists && resource.Role == "program" && reference.ProgramRef == projected.ProgramName && reference.ProgramDigest == projected.ProgramDigest && resource.Digest == reference.ProgramDigest
	}

	// Resolve schema references against release selections and the mapping's declared dependencies.
	resolve := func(reference sourcemappingmodel.SchemaReference, artifactType, revision string, target bool) error {
		// Optional document coordinates MUST match the projected revision and, for targets, the target schema version.
		if reference.ID != artifactType || reference.Revision != "" && reference.Revision != revision || target && reference.Version != "" && reference.Version != detail.TargetSchemaVersion {
			return postgres.ErrInconsistentState
		}
		selected, cached := schemas[artifactType]
		// Cache lookups, not validation: every reference still checks revision, target class, and dependency membership.
		if !cached {
			var err error
			selected, err = selectedSchemaMetadata(ctx, snapshot, version, artifactType)
			if err != nil {
				return sourceMappingDependencyError(err)
			}
			selected.Payload.Bytes = nil
			schemas[artifactType] = selected
		}

		// A matching logical type is insufficient: require the selected revision and a canonical class for targets.
		if selected.Revision != revision {
			return postgres.ErrInconsistentState
		}
		if target && (selected.SchemaClass == nil || *selected.SchemaClass != "entity-type" && *selected.SchemaClass != "identifier-type" && *selected.SchemaClass != "edge-type") {
			return postgres.ErrInconsistentState
		}

		// A resolvable schema MUST also appear as an exact dependency of this mapping revision.
		for _, dependency := range descriptor.Dependencies {
			if dependency.Kind == "schema" && dependency.ArtifactType == artifactType && dependency.Revision == revision {
				return nil
			}
		}
		return postgres.ErrInconsistentState
	}

	// Validate the source and optional condition before processing ordered transformations.
	if err := resolve(parsed.SourceSchema, detail.SourceArtifactType, detail.SourceRevision, false); err != nil {
		return model.SourceMapping{}, err
	}
	if parsed.Programs.Condition != nil && !bind(*parsed.Programs.Condition, *detail.Condition) {
		return model.SourceMapping{}, postgres.ErrInconsistentState
	}

	// Match each transformation to its projected position, cardinality, program binding, and target schema.
	for index, transformation := range parsed.Programs.Transformations {
		projected := detail.Transformations[index]
		if transformation.Cardinality != sourcemappingmodel.Cardinality(projected.Cardinality) || !bind(transformation.ProgramReference, projected.ProgramBinding) {
			return model.SourceMapping{}, postgres.ErrInconsistentState
		}
		if err := resolve(transformation.TargetSchema, projected.TargetArtifactType, projected.TargetRevision, true); err != nil {
			return model.SourceMapping{}, err
		}
	}

	// Reject unused program resources instead of exposing metadata that the mapping never references.
	for name, resource := range resources {
		if resource.Role == "program" && !referenced[name] {
			return model.SourceMapping{}, postgres.ErrInconsistentState
		}
	}

	// Return verified metadata only; package assembly loads and verifies content bytes separately.
	descriptor.Artifact.Payload.Bytes = nil
	for index := range descriptor.Resources {
		descriptor.Resources[index].Bytes = nil
	}
	return model.SourceMapping{Descriptor: descriptor, Detail: detail}, nil
}

// selectedSchemaMetadata prefers metadata-only reads and supports snapshots with only the full-artifact contract.
func selectedSchemaMetadata(ctx context.Context, snapshot release.Snapshot, version, artifactType string) (model.Artifact, error) {
	// Prefer the optional metadata-only capability to avoid allocating schema content for reference checks.
	if reader, ok := snapshot.(interface {
		// ReleaseArtifactMetadata resolves selected metadata without allocating schema payload bytes.
		ReleaseArtifactMetadata(context.Context, string, string, string) (model.Artifact, error)
	}); ok {
		return reader.ReleaseArtifactMetadata(ctx, version, "schema", artifactType)
	}

	// Keep snapshots implementing only the base contract compatible with the same validation path.
	return snapshot.ReleaseArtifact(ctx, version, "schema", artifactType)
}

// sourceMappingDependencyError classifies missing required mapping dependencies as inconsistent state, not an absent mapping.
func sourceMappingDependencyError(err error) error {
	// A missing required dependency makes an existing mapping inconsistent; it does not make the mapping absent.
	if errors.Is(err, postgres.ErrNotFound) {
		return fmt.Errorf("mapping dependency: %w", postgres.ErrInconsistentState)
	}

	// Preserve other failures so callers retain their original error classification.
	return err
}

// assembleSourceMappingPackage loads verified program bytes and unique schema documents from one snapshot.
// It returns deterministic program, schema, and store ordering without executing programs.
func assembleSourceMappingPackage(ctx context.Context, snapshot release.Snapshot, version string, mapping model.SourceMapping) (model.SourceMappingPackage, error) {
	// Collect distinct program names because conditions and transformations can reuse a program resource.
	programNames := make(map[string]bool)
	if condition := mapping.Detail.Condition; condition != nil {
		programNames[condition.ProgramName] = true
	}
	for _, transformation := range mapping.Detail.Transformations {
		programNames[transformation.ProgramName] = true
	}

	// Select the referenced resource descriptors and require one descriptor per distinct program name.
	result := model.SourceMappingPackage{Mapping: mapping.Descriptor, Detail: mapping.Detail, Programs: make([]model.Resource, 0, len(programNames))}
	for _, resource := range mapping.Descriptor.Resources {
		if programNames[resource.Name] {
			result.Programs = append(result.Programs, resource)
		}
	}
	if len(result.Programs) != len(programNames) {
		return model.SourceMappingPackage{}, postgres.ErrInconsistentState
	}

	// Load each program's bytes and require exact agreement with its previously validated descriptor.
	// Content remains opaque; these reads never execute the programs.
	for index, resource := range result.Programs {
		loaded, err := snapshot.Resource(ctx, resource.ArtifactRevision, resource.Name)
		if err != nil {
			return model.SourceMappingPackage{}, sourceMappingDependencyError(err)
		}
		if loaded.Name != resource.Name || loaded.ArtifactRevision != resource.ArtifactRevision || loaded.Role != resource.Role || loaded.MediaType != resource.MediaType || loaded.Size != resource.Size || loaded.Digest != resource.Digest || !validPayload(loaded.ByteDescriptor) {
			return model.SourceMappingPackage{}, postgres.ErrInconsistentState
		}
		result.Programs[index] = loaded
	}

	// Load and compact the source schema first so it remains the first schema in the package.
	source, err := loadDescriptor(ctx, snapshot, version, "schema", mapping.Detail.SourceArtifactType)
	if err != nil {
		return model.SourceMappingPackage{}, sourceMappingDependencyError(err)
	}
	if source.Artifact.Payload.MediaType != "application/schema+json" {
		return model.SourceMappingPackage{}, postgres.ErrInconsistentState
	}
	source, err = compactSchemaDocument(source)
	if err != nil {
		return model.SourceMappingPackage{}, err
	}
	result.Schemas = []model.Descriptor{source}

	// Deduplicate schema documents by revision and the target-store union by logical store name.
	seenSchemas := map[string]bool{source.Artifact.Revision: true}
	seenStores := make(map[string]bool)
	for _, transformation := range mapping.Detail.Transformations {
		// Repeated target revisions need no additional document or store reads.
		// A target matching the source revision needs a separate store pass below.
		if seenSchemas[transformation.TargetRevision] {
			continue
		}

		// Require the release-selected target to match the verified target revision and schema media type.
		target, err := loadDescriptor(ctx, snapshot, version, "schema", transformation.TargetArtifactType)
		if err != nil {
			return model.SourceMappingPackage{}, sourceMappingDependencyError(err)
		}
		if target.Artifact.Revision != transformation.TargetRevision || target.Artifact.Payload.MediaType != "application/schema+json" {
			return model.SourceMappingPackage{}, postgres.ErrInconsistentState
		}

		// Compact each unique target document without changing its stored integrity metadata.
		if !seenSchemas[target.Artifact.Revision] {
			target, err = compactSchemaDocument(target)
			if err != nil {
				return model.SourceMappingPackage{}, err
			}
			result.Schemas = append(result.Schemas, target)
			seenSchemas[target.Artifact.Revision] = true
		}

		// Every canonical target needs stores belonging to this release and logical schema type.
		stores, err := snapshot.StorageEntries(ctx, version, target.Artifact.Type)
		if err != nil {
			return model.SourceMappingPackage{}, err
		}
		if len(stores) == 0 {
			return model.SourceMappingPackage{}, postgres.ErrInconsistentState
		}
		for _, store := range stores {
			if store.SchemaVersion != version || store.ArtifactType != target.Artifact.Type {
				return model.SourceMappingPackage{}, postgres.ErrInconsistentState
			}
			// Shared logical stores contribute only one entry to the package-wide union.
			if !seenStores[store.Store] {
				result.Stores = append(result.Stores, store)
				seenStores[store.Store] = true
			}
		}
	}

	// A canonical source can also be a target. Its schema stays deduplicated,
	// while its target storage assignment still contributes to the union.
	for _, transformation := range mapping.Detail.Transformations {
		if transformation.TargetRevision != source.Artifact.Revision {
			continue
		}
		stores, err := snapshot.StorageEntries(ctx, version, source.Artifact.Type)
		if err != nil {
			return model.SourceMappingPackage{}, err
		}
		if len(stores) == 0 {
			return model.SourceMappingPackage{}, postgres.ErrInconsistentState
		}
		for _, store := range stores {
			if !seenStores[store.Store] {
				result.Stores = append(result.Stores, store)
				seenStores[store.Store] = true
			}
		}
		// One pass covers every transformation targeting this source revision.
		break
	}

	// Keep the source first and sort only target schemas, using revision to break logical-type ties.
	sort.Slice(result.Schemas[1:], func(i, j int) bool {
		a, b := result.Schemas[i+1].Artifact, result.Schemas[j+1].Artifact
		if a.Type == b.Type {
			return a.Revision < b.Revision
		}
		return a.Type < b.Type
	})

	// Sort programs and stores independently so package ordering does not depend on traversal or retrieval order.
	sort.Slice(result.Programs, func(i, j int) bool { return result.Programs[i].Name < result.Programs[j].Name })
	sort.Slice(result.Stores, func(i, j int) bool { return result.Stores[i].Store < result.Stores[j].Store })
	return result, nil
}

// compactSchemaDocument removes JSON whitespace for generated packages without changing stored integrity metadata.
func compactSchemaDocument(value model.Descriptor) (model.Descriptor, error) {
	// Remove insignificant JSON whitespace without decoding or changing the document's JSON value.
	// Invalid JSON indicates inconsistent artifact content rather than a client input error.
	var compact bytes.Buffer
	if err := json.Compact(&compact, value.Artifact.Payload.Bytes); err != nil {
		return model.Descriptor{}, postgres.ErrInconsistentState
	}

	// Replace package content only; size and digest still describe the original immutable artifact bytes.
	value.Artifact.Payload.Bytes = compact.Bytes()
	return value, nil
}

// SourceMappings lists enriched source mappings using resolved dependency metadata.
func (s *Service) SourceMappings(ctx context.Context, version string, filter model.ArtifactFilter, afterType *string, limit int) (Result[[]model.SourceMapping], error) {
	var result Result[[]model.SourceMapping]

	// Select candidates and validate their metadata within one release-consistent snapshot.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Resolve supplied schema filters first so a missing schema does not appear as an empty mapping list.
		for _, schemaType := range []string{filter.SourceArtifactType, filter.TargetArtifactType} {
			if schemaType != "" {
				if _, err := snapshot.ReleaseArtifact(readCtx, version, "schema", schemaType); err != nil {
					return err
				}
			}
		}

		// Complete the compound artifact cursor with the mapping kind when a type cursor is present.
		var afterKind *string
		if afterType != nil {
			kind := "source-mapping"
			afterKind = &kind
		}

		// Bound the candidate query before performing the more expensive per-mapping validation.
		items, err := snapshot.ReleaseArtifacts(readCtx, version, filter, afterKind, afterType, limit)
		if err != nil {
			return err
		}

		// Share schema lookups across this page only; each mapping still validates its own references.
		mappings := make([]model.SourceMapping, 0, len(items))
		schemas := make(schemaMetadataCache)
		for index, item := range items {
			// Enrich only mapping artifacts, even if the candidate query returns another kind.
			if item.Kind != "source-mapping" {
				continue
			}
			if index == limit-1 {
				// The final requested item is a pagination sentinel, not a response item requiring full enrichment.
				mappings = append(mappings, model.SourceMapping{Descriptor: model.Descriptor{Artifact: item}})
				break
			}

			// Validate descriptor, projection, program, and dependency agreement without returning content bytes.
			mapping, err := loadSourceMapping(readCtx, snapshot, version, item.Type, schemas)
			if err != nil {
				return err
			}
			mappings = append(mappings, mapping)
		}

		// Publish the page only after all non-sentinel mappings pass validation.
		result.Value = mappings
		return nil
	})

	// Preserve release context even when a filter or candidate fails validation.
	result.Current, result.Selected = current, version
	return result, err
}

// SourceMappingPackages assembles an entire candidate page in the same read snapshot.
func (s *Service) SourceMappingPackages(ctx context.Context, version string, filter model.ArtifactFilter, afterType *string, limit int) (Result[[]model.SourceMappingPackage], error) {
	var result Result[[]model.SourceMappingPackage]

	// Keep candidate selection, metadata validation, and package content reads in the same snapshot.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		// Require the source schema to exist before interpreting an empty candidate page.
		if _, err := snapshot.ReleaseArtifact(readCtx, version, "schema", filter.SourceArtifactType); err != nil {
			return err
		}

		// Pair the type cursor with the mapping kind for compound artifact pagination.
		var afterKind *string
		if afterType != nil {
			kind := "source-mapping"
			afterKind = &kind
		}

		// Bound candidate selection before validating mappings and assembling their package content.
		items, err := snapshot.ReleaseArtifacts(readCtx, version, filter, afterKind, afterType, limit)
		if err != nil {
			return err
		}

		// Reuse schema metadata lookups only within this page's snapshot and selected release.
		result.Value = make([]model.SourceMappingPackage, 0, len(items))
		schemas := make(schemaMetadataCache)
		for index, item := range items {
			if index == limit-1 {
				// Preserve the pagination sentinel without validating or assembling content that callers will not return.
				result.Value = append(result.Value, model.SourceMappingPackage{Mapping: model.Descriptor{Artifact: item}})
				break
			}

			// Validate mapping metadata before assembling its verified program bytes, schema documents, and target stores.
			mapping, err := loadSourceMapping(readCtx, snapshot, version, item.Type, schemas)
			if err != nil {
				return err
			}
			value, err := assembleSourceMappingPackage(readCtx, snapshot, version, mapping)
			if err != nil {
				return err
			}
			result.Value = append(result.Value, value)
		}
		return nil
	})

	// Retain release context even if a candidate prevents completion of the page.
	result.Current, result.Selected = current, version
	return result, err
}

// loadDescriptor resolves a release-selected artifact and loads its verified content and relationships.
func loadDescriptor(ctx context.Context, snapshot release.Snapshot, version, kind, artifactType string) (model.Descriptor, error) {
	// Resolve the logical artifact to the immutable revision selected by this release.
	value, err := snapshot.ReleaseArtifact(ctx, version, kind, artifactType)
	if err != nil {
		return model.Descriptor{}, err
	}

	// Use the common integrity and enrichment path after release selection succeeds.
	return loadDescriptorByArtifact(ctx, snapshot, version, value)
}

// loadDescriptorByArtifact checks payload integrity before loading resources, dependencies, and optional mapping details.
func loadDescriptorByArtifact(ctx context.Context, snapshot release.Snapshot, version string, value model.Artifact) (model.Descriptor, error) {
	// Reject corrupted artifact content before loading relationships or exposing a descriptor.
	if !validPayload(value.Payload) {
		return model.Descriptor{}, fmt.Errorf("artifact payload integrity: %w", postgres.ErrInconsistentState)
	}

	// Attach resources and dependencies using the resolved immutable revision.
	resources, err := snapshot.Resources(ctx, value.Revision)
	if err != nil {
		return model.Descriptor{}, err
	}
	dependencies, err := snapshot.Dependencies(ctx, value.Revision)
	if err != nil {
		return model.Descriptor{}, err
	}
	descriptor := model.Descriptor{Artifact: value, Resources: resources, Dependencies: dependencies}

	// Source mappings additionally expose a source type from their release-specific projection.
	// A missing projection indicates inconsistent mapping state, not an absent artifact.
	if value.Kind == "source-mapping" {
		detail, err := snapshot.SourceMappingByRevision(ctx, version, value.Revision)
		if err != nil {
			return model.Descriptor{}, sourceMappingDependencyError(err)
		}
		descriptor.SourceArtifactType = detail.SourceArtifactType
	}
	return descriptor, nil
}

// validPayload verifies exact byte count, the artifact size limit, and the declared SHA-256 digest.
func validPayload(value model.ByteDescriptor) bool {
	// Hash the exact stored bytes, not a decoded or reformatted representation.
	digest := sha256.Sum256(value.Bytes)

	// Require a bounded declared size, an exact byte count, and the canonical prefixed hexadecimal digest.
	return value.Size >= 0 && value.Size <= schemaartifacts.MaxArtifactBytes && int64(len(value.Bytes)) == value.Size && value.Digest == "sha-256:"+hex.EncodeToString(digest[:])
}

// HistoryPage separates request-current metadata from the collection's captured snapshot.
type HistoryPage struct {
	Current  model.CurrentState
	Snapshot release.PageSnapshot
	Value    []HistoryItem
}

// History returns activated logical artifact selections in descending sequence.
// The final requested item is a pagination sentinel and does not require enrichment.
func (s *Service) History(ctx context.Context, kind, artifactType string, before *int64, captured *release.PageSnapshot, limit int) (HistoryPage, error) {
	var result HistoryPage

	// Read activation history under current-release visibility without selecting a particular release.
	current, err := s.read(ctx, "", func(readCtx context.Context, snapshot release.Snapshot) error {
		// Validate the first-page label and ceiling inside the history query's read boundary.
		bound, err := release.ResolvePageSnapshot(readCtx, snapshot, captured)
		if err != nil {
			return err
		}

		// Apply both the page cursor and the stable sequence boundary to the bounded history query.
		items, err := snapshot.ArtifactHistory(readCtx, kind, artifactType, before, bound.Sequence, limit)
		if err != nil {
			return err
		}

		// This endpoint classifies an empty history result as not found rather than a successful empty page.
		if len(items) == 0 {
			return postgres.ErrNotFound
		}

		// Resolve every returned item's metadata before publishing the page; leave the lookahead unenriched.
		history := make([]HistoryItem, 0, len(items))
		for index, item := range items {
			entry := HistoryItem{ReleaseArtifact: item}
			if index < limit-1 {
				value, err := snapshot.Artifact(readCtx, item.ArtifactRevision)
				if err != nil {
					return err
				}
				entry.CreatedUnderSchemaVersion = value.CreatedUnderSchemaVersion
			}
			history = append(history, entry)
		}

		// Return the captured version and ceiling without replacing request-current metadata.
		result.Current = snapshot.CurrentState()
		result.Snapshot = bound
		result.Value = history
		return nil
	})

	// On early failure, preserve resolved current metadata without overwriting a successful history boundary.
	if result.Current.SchemaVersion == "" {
		result.Current = current
	}
	return result, err
}

// GetArtifact gets an activated-reachable immutable revision.
func (s *Service) GetArtifact(ctx context.Context, revision string) (Result[model.Artifact], error) {
	var result Result[model.Artifact]

	// Resolve the exact revision through the snapshot's activated-visibility rules, without a logical release selection.
	current, err := s.read(ctx, "", func(readCtx context.Context, snapshot release.Snapshot) error {
		value, err := snapshot.Artifact(readCtx, revision)
		if err != nil {
			return err
		}
		result.Value = value
		return nil
	})

	// Preserve current-release metadata even when the revision is absent or not visible.
	result.Current = current
	return result, err
}

// GetResource gets a named exact resource after activated reachability checks.
func (s *Service) GetResource(ctx context.Context, revision, name string) (Result[model.Resource], error) {
	var result Result[model.Resource]

	// Resolve the named resource under its owning revision using the snapshot's activated-visibility rules.
	current, err := s.read(ctx, "", func(readCtx context.Context, snapshot release.Snapshot) error {
		// Check owner visibility before resource lookup while retaining distinct not-found classifications.
		if _, err := snapshot.Artifact(readCtx, revision); err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return fmt.Errorf("%w: %w", ErrArtifactNotFound, err)
			}
			return err
		}
		value, err := snapshot.Resource(readCtx, revision, name)
		if err != nil {
			return err
		}
		if err := EnsureResourceOwner(value, revision); err != nil {
			return err
		}
		result.Value = value
		return nil
	})

	// Preserve current-release metadata independently of resource availability.
	result.Current = current
	return result, err
}

// ResolveURI resolves one exact release-scoped URI entry.
func (s *Service) ResolveURI(ctx context.Context, version, uri string) (Result[model.URIEntry], error) {
	var result Result[model.URIEntry]

	// Resolve the exact URI within the selected release rather than consulting another release's entries.
	current, err := s.read(ctx, version, func(readCtx context.Context, snapshot release.Snapshot) error {
		value, err := snapshot.URIEntry(readCtx, version, uri)
		if err != nil {
			return err
		}
		result.Value = value
		return nil
	})

	// Retain current-release metadata and the requested version even when the URI has no entry.
	result.Current, result.Selected = current, version
	return result, err
}

// ValidateCanonical verifies that all immutable canonical-path coordinates match.
func ValidateCanonical(value model.Artifact, kind, artifactType, revision string) error {
	// Require every path coordinate to identify this artifact; revision equality alone is insufficient.
	// Report mismatches as not found so alternate paths cannot serve the same artifact incorrectly.
	if value.Kind != kind || value.Type != artifactType || value.Revision != revision {
		return postgres.ErrNotFound
	}
	return nil
}

// EnsureResourceOwner prevents a resource from being served under another revision.
func EnsureResourceOwner(value model.Resource, revision string) error {
	// A resource returned for a different owning revision indicates inconsistent storage state.
	// Reject it before callers serve content under the requested revision's path.
	if value.ArtifactRevision != revision {
		return fmt.Errorf("resource owner: %w", postgres.ErrInconsistentState)
	}
	return nil
}
