package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/pagination"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	manifestmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

// registerSchemaRoutes installs read-only schema and source-mapping routes when an artifact service exists.
func (s *Server) registerSchemaRoutes() {
	// Register specialized schema and mapping routes only when artifact reads are configured.
	if s.artifacts == nil {
		return
	}
	// Pair GET and HEAD handlers so both methods exercise identical selection and integrity checks.
	for _, route := range []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{"/releases/:schemaVersion/schemas/:artifactType/source-mappings/packages", s.schemaMappingPackages},
		{"/releases/:schemaVersion/schemas/:artifactType/source-mappings", s.schemaMapping},
		{"/releases/:schemaVersion/schemas/:artifactType/contexts", s.schemaContexts},
		{"/releases/:schemaVersion/schemas/:artifactType/package", s.schemaPackage},
		{"/releases/:schemaVersion/schemas/:artifactType/content", s.schemaContent},
		{"/releases/:schemaVersion/schemas/:artifactType/stores", s.schemaStores},
		{"/releases/:schemaVersion/schemas/:artifactType", s.schemaMetadata},
		{"/releases/:schemaVersion/schemas", s.schemas},
		{"/releases/:schemaVersion/source-mappings", s.mappings},
		{"/releases/:schemaVersion/source-mappings/:artifactType", s.mappingMetadata},
		{"/releases/:schemaVersion/source-mappings/:artifactType/package", s.mappingPackage},
	} {
		s.api.GET(route.path, route.handler)
		s.api.HEAD(route.path, route.handler)
	}
}

// validSchemaPath validates a release version and logical schema or mapping type before lookup.
func validSchemaPath(version, artifactType string) bool {
	// Validate exact release and logical-type syntax without normalizing either coordinate.
	return artifactmodel.ValidVersion(version) && artifactmodel.ValidLogicalType(artifactType)
}

// schemas serves release-selected schemas with exact class and dependency filters and type-ordered pagination.
func (s *Server) schemas(c *gin.Context) {
	// Validate the selected release and schema-specific filters before constructing the read request.
	version := c.Param("schemaVersion")
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes, "schemaClass", "dependsOnRevision", "limit", "cursor")
	if !artifactmodel.ValidVersion(version) || err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	filter := model.ArtifactFilter{
		Kind:              "schema",
		SchemaClass:       values.Get("schemaClass"),
		DependsOnRevision: values.Get("dependsOnRevision"),
	}
	if filter.SchemaClass != "" && !validSchemaClass(filter.SchemaClass) {
		s.writeArtifactValidationError(c, UnsupportedSchemaClass)
		return
	}
	if filter.DependsOnRevision != "" && !artifactmodel.ValidRevision(filter.DependsOnRevision) {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}

	// Enforce bounded pages and bind continuations to the same effective filter set.
	limit := 100
	if raw := values.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			s.writeArtifactValidationError(c, InvalidQueryParameter)
			return
		}
	}

	// Restore an exclusive logical-type position only from a matching schema collection cursor.
	filters := map[string]string{
		"version":           version,
		"schemaClass":       filter.SchemaClass,
		"dependsOnRevision": filter.DependsOnRevision,
	}
	var afterType *string
	if token := values.Get("cursor"); token != "" {
		payload, decodeErr := s.cursors.Decode(
			token,
			pagination.Payload{Resource: "release-schemas", Limit: limit, Sort: "artifact-type", Filters: filters},
		)
		if decodeErr != nil || !artifactmodel.ValidLogicalType(payload.Last) || payload.Snapshot != version {
			s.writeArtifactValidationError(c, InvalidCursor)
			return
		}
		afterType = &payload.Last
	}

	// Adapt the schema-only position to the common artifact reader's kind/type keyset.
	var afterKind *string
	if afterType != nil {
		kind := "schema"
		afterKind = &kind
	}

	// Fetch one extra selected schema to detect whether another page exists.
	page, err := s.artifacts.List(c.Request.Context(), version, filter, afterKind, afterType, limit+1)
	if err != nil {
		s.writeCollectionError(c, err, ReleaseNotFound)
		return
	}

	// Encode continuation from the final returned type and omit the extra row from the response.
	next := (*string)(nil)
	if len(page.Items) > limit {
		last := page.Items[limit-1].Artifact.Type
		token, encodeErr := s.cursors.Encode(pagination.Payload{
			Resource: "release-schemas",
			Limit:    limit,
			Sort:     "artifact-type",
			Filters:  filters,
			Last:     last,
			Snapshot: version,
		})
		if encodeErr != nil {
			s.writeArtifactError(c, postgres.ErrInconsistentState, ReleaseNotFound)
			return
		}
		next = &token
		page.Items = page.Items[:limit]
	}

	// Preserve release-dependent links and a nonnull items array, including unmatched filter results.
	items := make([]v1.ArtifactDescriptor, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, descriptor(item, version))
	}
	s.writeJSON(c, http.StatusOK, page.Current.SchemaVersion, version, v1.Page[v1.ArtifactDescriptor]{
		SchemaVersion: version,
		Items:         items,
		NextCursor:    next,
		// Navigation must identify this filtered page, including its effective default limit and continuation token.
		Links: v1.Links{v1.LinkTypeSelf: collectionSelfLink("/v1/releases/"+version+"/schemas", values, limit)},
	})
}

// schemaMetadata serves a selected schema descriptor with release-dependent relationship links.
func (s *Server) schemaMetadata(c *gin.Context) {
	// Validate path identity before resolving complete metadata for the selected schema.
	version, artifactType := c.Param("schemaVersion"), c.Param("artifactType")
	if !validSchemaPath(version, artifactType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Individual schema descriptors define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.ReleaseDescriptor(c.Request.Context(), version, "schema", artifactType)
	if err != nil {
		s.writeArtifactError(c, err, SchemaNotInRelease)
		return
	}
	s.writeJSON(c, http.StatusOK, value.Current.SchemaVersion, version, descriptor(value.Value, version))
}

// schemaContent checks media type, byte count, and digest before serving exact selected schema JSON.
func (s *Server) schemaContent(c *gin.Context) {
	// Validate path coordinates and load the selected schema before considering its byte representation.
	version, artifactType := c.Param("schemaVersion"), c.Param("artifactType")
	if !validSchemaPath(version, artifactType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Reject unsupported queries before loading selected schema bytes.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.GetReleaseArtifact(c.Request.Context(), version, "schema", artifactType)
	if err != nil {
		s.writeArtifactError(c, err, SchemaNotInRelease)
		return
	}

	// Require the schema media type and independently verify exact stored byte count and digest before writing.
	if value.Value.Payload.MediaType != "application/schema+json" {
		s.writeArtifactError(c, postgres.ErrInconsistentState, SchemaNotInRelease)
		return
	}
	digest := sha256.Sum256(value.Value.Payload.Bytes)
	if int64(len(value.Value.Payload.Bytes)) != value.Value.Payload.Size || "sha-256:"+hex.EncodeToString(digest[:]) != value.Value.Payload.Digest {
		s.writeArtifactError(c, postgres.ErrInconsistentState, SchemaNotInRelease)
		return
	}
	s.writeArtifactBytes(c, value.Current.SchemaVersion, version, v1.ArtifactBytes{
		MediaType: value.Value.Payload.MediaType,
		Digest:    value.Value.Payload.Digest,
		Bytes:     value.Value.Payload.Bytes,
		Revision:  value.Value.Revision,
	})
}

// schemaContexts serves the complete verified set of contexts bound to a release-selected schema.
func (s *Server) schemaContexts(c *gin.Context) {
	// Reject pagination and all other queries because this endpoint returns the complete verified binding set.
	version, artifactType := c.Param("schemaVersion"), c.Param("artifactType")
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes)
	if !validSchemaPath(version, artifactType) || err != nil || len(values) != 0 {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.SchemaPackage(c.Request.Context(), version, artifactType)
	if err != nil {
		s.writeArtifactError(c, err, SchemaNotInRelease)
		return
	}

	// Project every bound context while preserving an empty array for an unbound selected schema.
	items := make([]v1.ArtifactDescriptor, 0, len(value.Value.Contexts))
	for _, item := range value.Value.Contexts {
		items = append(items, descriptor(item, version))
	}
	s.writeJSON(c, http.StatusOK, value.Current.SchemaVersion, version, v1.SchemaContexts{
		SchemaVersion: version,
		Schema: v1.SchemaReference{
			ArtifactType:     artifactType,
			ArtifactRevision: value.Value.Schema.Artifact.Revision,
		},
		Items: items,
		Links: v1.Links{
			v1.LinkTypeSelf:   "/v1/releases/" + version + "/schemas/" + artifactType + "/contexts",
			v1.LinkTypeSchema: "/v1/releases/" + version + "/schemas/" + artifactType,
		},
	})
}

// parsedDocument copies strict JSON after service-layer offline format validation.
func parsedDocument(value model.Descriptor) (json.RawMessage, error) {
	// Recheck bounded I-JSON syntax without replacing precision-sensitive literals in the embedded document.
	if _, err := strictjson.Parse(value.Artifact.Payload.Bytes); err != nil {
		return nil, postgres.ErrInconsistentState
	}
	// Copy the document so response assembly cannot mutate stored artifact bytes through a shared slice.
	return append(json.RawMessage(nil), value.Artifact.Payload.Bytes...), nil
}

// schemaPackage serves the schema and all bound context documents only after every document validates.
func (s *Server) schemaPackage(c *gin.Context) {
	// Validate selection coordinates before loading the schema and its complete bound-context closure.
	version, artifactType := c.Param("schemaVersion"), c.Param("artifactType")
	if !validSchemaPath(version, artifactType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Complete schema packages define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.SchemaPackage(c.Request.Context(), version, artifactType)
	if err != nil {
		s.writeArtifactError(c, err, SchemaNotInRelease)
		return
	}

	// Validate and copy the primary document before assembling any embedded contexts.
	schema, err := parsedDocument(value.Value.Schema)
	if err != nil {
		s.writeArtifactError(c, err, SchemaNotInRelease)
		return
	}
	contexts := make([]v1.SchemaDocument, 0, len(value.Value.Contexts))
	// Validate the whole package before commitment so an invalid later context cannot leak a partial success body.
	for _, item := range value.Value.Contexts {
		document, err := parsedDocument(item)
		if err != nil {
			s.writeArtifactError(c, err, SchemaNotInRelease)
			return
		}
		contexts = append(contexts, v1.SchemaDocument{
			Metadata: descriptor(item, version),
			Document: document,
		})
	}

	// Serialize only the fully assembled package, retaining both current and selected release metadata.
	s.writeGeneratedJSON(c, value.Current.SchemaVersion, version, v1.SchemaPackage{
		SchemaVersion: version,
		Schema: v1.SchemaDocument{
			Metadata: descriptor(value.Value.Schema, version),
			Document: schema,
		},
		Contexts: contexts,
		Links: v1.Links{
			v1.LinkTypeSelf:    "/v1/releases/" + version + "/schemas/" + artifactType + "/package",
			v1.LinkTypeContent: "/v1/releases/" + version + "/schemas/" + artifactType + "/content",
		},
	})
}

// enrichedMapping delegates verified mapping metadata to the shared wire-model builder.
func enrichedMapping(value model.SourceMapping, version string) v1.SourceMapping {
	// Delegate program-binding and selected-schema metadata without interpreting executable content.
	return BuildMapping(value, version)
}

// mappings serves the release-wide filtered mapping collection.
func (s *Server) mappings(c *gin.Context) {
	// Select release-wide metadata mode with query-defined source and target filters.
	s.mappingCollection(c, false, false)
}

// schemaMapping serves mappings selected for the source schema named in the path.
func (s *Server) schemaMapping(c *gin.Context) {
	// Bind the source schema to the path while returning metadata-only mapping items.
	s.mappingCollection(c, true, false)
}

// schemaMappingPackages serves complete mapping packages for the source schema named in the path.
func (s *Server) schemaMappingPackages(c *gin.Context) {
	// Bind the source schema to the path and request complete embedded package items.
	s.mappingCollection(c, true, true)
}

// mappingCollection validates route-specific filters and serves one bounded mapping or package page from one read snapshot.
// nested binds the source schema to the path; packages selects embedded schema and program content.
func (s *Server) mappingCollection(c *gin.Context, nested, packages bool) {
	// Choose the route-specific query allowlist before validating path coordinates and decoded values.
	version := c.Param("schemaVersion")
	allowed := []string{
		"sourceArtifactType",
		"targetArtifactType",
		"engineLanguage",
		"executionProfile",
		"limit",
		"cursor",
	}
	if nested {
		allowed = []string{"sourceMappingArtifactType", "limit", "cursor"}
	}
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes, allowed...)
	if !artifactmodel.ValidVersion(version) || nested && !artifactmodel.ValidLogicalType(c.Param("artifactType")) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	if err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}

	// Bound identifier-sized filters separately from cursors, then validate logical schema and mapping types.
	for key := range values {
		if values.Get(key) == "" || len(values.Get(key)) > schemaartifacts.MaxIdentifierBytes && key != "cursor" {
			s.writeArtifactValidationError(c, InvalidQueryParameter)
			return
		}
	}
	for _, key := range []string{"sourceArtifactType", "targetArtifactType", "sourceMappingArtifactType"} {
		if value := values.Get(key); value != "" {
			if !artifactmodel.ValidLogicalType(value) {
				s.writeArtifactValidationError(c, InvalidQueryParameter)
				return
			}
		}
	}

	// Apply page bounds before deriving the collection identity and cursor bindings.
	limit := 100
	if raw := values.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			s.writeArtifactValidationError(c, InvalidQueryParameter)
			return
		}
	}

	// Separate release-wide, source-scoped, and package collections so their continuations cannot be interchanged.
	filter := model.ArtifactFilter{
		Kind:               "source-mapping",
		ArtifactType:       values.Get("sourceMappingArtifactType"),
		SourceArtifactType: values.Get("sourceArtifactType"),
		TargetArtifactType: values.Get("targetArtifactType"),
		EngineLanguage:     values.Get("engineLanguage"),
		ExecutionProfile:   values.Get("executionProfile"),
	}
	resource := "release-source-mappings"
	if nested {
		filter.SourceArtifactType = c.Param("artifactType")
		resource = "source-schema-mappings"
	}
	if packages {
		resource = "source-schema-mapping-packages"
	}

	// Require continuation bindings and selected snapshot identity to agree before accepting its exclusive type position.
	filters := map[string]string{
		"version":                   version,
		"sourceArtifactType":        filter.SourceArtifactType,
		"targetArtifactType":        filter.TargetArtifactType,
		"engineLanguage":            filter.EngineLanguage,
		"executionProfile":          filter.ExecutionProfile,
		"sourceMappingArtifactType": filter.ArtifactType,
	}
	var afterType *string
	if token := values.Get("cursor"); token != "" {
		payload, decodeErr := s.cursors.Decode(
			token,
			pagination.Payload{Resource: resource, Limit: limit, Sort: "artifact-type", Filters: filters},
		)
		if decodeErr != nil || !artifactmodel.ValidLogicalType(payload.Last) || payload.Snapshot != version {
			s.writeArtifactValidationError(c, InvalidCursor)
			return
		}
		afterType = &payload.Last
	}

	// Build a server-owned self link that retains the validated request query.
	self := "/v1/releases/" + version + "/source-mappings"
	if nested {
		self = "/v1/releases/" + version + "/schemas/" + c.Param("artifactType") + "/source-mappings"
	}
	if packages {
		self += "/packages"
	}
	// Apply the same effective-query encoding to catalog and nested metadata/package collection paths.
	self = collectionSelfLink(self, values, limit)

	// Assemble one bounded service result completely before writing either metadata or package pages.
	var current string
	items := make([]v1.SourceMapping, 0)
	packageItems := make([]v1.SourceMappingPackage, 0)
	matchedTypes := make([]string, 0)
	if packages {
		result, lookupErr := s.artifacts.SourceMappingPackages(c.Request.Context(), version, filter, afterType, limit+1)
		if lookupErr != nil {
			s.writeCollectionError(c, lookupErr, SchemaNotInRelease)
			return
		}
		current = result.Current.SchemaVersion
		// Track lookahead identities, but construct embedded response bodies only for returned package items.
		for index, item := range result.Value {
			matchedTypes = append(matchedTypes, item.Mapping.Artifact.Type)
			if index >= limit {
				continue
			}
			body, err := mappingPackageBody(item, version)
			if err != nil {
				s.writeReleaseErrorResponse(c, InconsistentRegistryState, 0, ErrorMetadata{
					SchemaVersion:         current,
					SelectedSchemaVersion: version,
				})
				return
			}
			packageItems = append(packageItems, body)
		}
	} else {
		result, err := s.artifacts.SourceMappings(c.Request.Context(), version, filter, afterType, limit+1)
		if err != nil {
			s.writeCollectionError(c, err, SchemaNotInRelease)
			return
		}
		current = result.Current.SchemaVersion
		// Preserve matching order and omit the lookahead from metadata representation construction.
		for index, item := range result.Value {
			matchedTypes = append(matchedTypes, item.Descriptor.Artifact.Type)
			if index >= limit {
				continue
			}
			body := enrichedMapping(item, version)
			items = append(items, body)
		}
	}
	next := (*string)(nil)
	if len(matchedTypes) > limit {
		// Continue after the last returned matching type, not the extra sentinel or an unfiltered artifact.
		last := matchedTypes[limit-1]
		token, encodeErr := s.cursors.Encode(pagination.Payload{
			Resource: resource,
			Limit:    limit,
			Sort:     "artifact-type",
			Filters:  filters,
			Last:     last,
			Snapshot: version,
		})
		if encodeErr != nil {
			s.writeArtifactError(c, postgres.ErrInconsistentState, ReleaseNotFound)
			return
		}
		next = &token
		if !packages {
			items = items[:limit]
		}
	}

	// Publish the appropriate complete page only after every returned item and continuation encodes successfully.
	if packages {
		s.writeGeneratedJSON(c, current, version, v1.Page[v1.SourceMappingPackage]{
			SchemaVersion: version,
			Items:         packageItems,
			NextCursor:    next,
			Links:         v1.Links{v1.LinkTypeSelf: self},
		})
		return
	}
	s.writeGeneratedJSON(c, current, version, v1.Page[v1.SourceMapping]{
		SchemaVersion: version,
		Items:         items,
		NextCursor:    next,
		Links:         v1.Links{v1.LinkTypeSelf: self},
	})
}

// mappingMetadata serves verified engine, schema, and opaque program-binding metadata for one selected mapping.
func (s *Server) mappingMetadata(c *gin.Context) {
	// Validate selected mapping identity and reject queries unsupported by an individual metadata resource.
	version, mappingType := c.Param("schemaVersion"), c.Param("artifactType")
	if !validSchemaPath(version, mappingType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}

	// Load verified schema and program bindings before building the shared metadata model.
	value, err := s.artifacts.SourceMappingMetadata(c.Request.Context(), version, mappingType)
	if err != nil {
		s.writeArtifactError(c, err, ArtifactNotInRelease)
		return
	}
	s.writeGeneratedJSON(c, value.Current.SchemaVersion, version, enrichedMapping(value.Value, version))
}

// mappingPackage serves verified schema documents and Base64 program content without executing the programs.
func (s *Server) mappingPackage(c *gin.Context) {
	// Validate selected mapping identity and disallow collection-style query parameters.
	version, mappingType := c.Param("schemaVersion"), c.Param("artifactType")
	if !validSchemaPath(version, mappingType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.SourceMappingPackage(c.Request.Context(), version, mappingType)
	if err != nil {
		s.writeArtifactError(c, err, ArtifactNotInRelease)
		return
	}

	// Complete embedded JSON validation and program encoding before committing any package fields.
	body, err := mappingPackageBody(value.Value, version)
	if err != nil {
		s.writeReleaseErrorResponse(c, InconsistentRegistryState, 0, ErrorMetadata{
			SchemaVersion:         value.Current.SchemaVersion,
			SelectedSchemaVersion: version,
		})
		return
	}
	s.writeGeneratedJSON(c, value.Current.SchemaVersion, version, body)
}

// mappingPackageBody delegates content encoding to the shared representation builder.
func mappingPackageBody(value model.SourceMappingPackage, version string) (v1.SourceMappingPackage, error) {
	// Keep individual and collection package representations identical through the shared builder.
	return BuildMappingPackage(value, version)
}

// schemaStores serves logical placement metadata for a selected schema, including an empty set for source records.
func (s *Server) schemaStores(c *gin.Context) {
	// Validate logical identity before resolving selected schema metadata for the response wrapper.
	version, artifactType := c.Param("schemaVersion"), c.Param("artifactType")
	if !validSchemaPath(version, artifactType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Complete logical placement sets define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	// Load verified schema identity and logical placements together inside one service snapshot.
	value, err := s.artifacts.SchemaStores(c.Request.Context(), version, artifactType)
	if err != nil {
		s.writeArtifactError(c, err, SchemaNotInRelease)
		return
	}

	// Preserve an explicit empty store array for source records and expose only logical store names.
	stores := make([]manifestmodel.Store, 0, len(value.Value.Stores))
	for _, entry := range value.Value.Stores {
		stores = append(stores, manifestmodel.Store(entry.Store))
	}
	s.writeJSON(c, http.StatusOK, value.Current.SchemaVersion, version, v1.SchemaStores{
		SchemaVersion: version,
		Schema: v1.SchemaStoreSchema{
			ArtifactType:     artifactType,
			ArtifactRevision: value.Value.Schema.Revision,
			SchemaClass:      artifactmodel.SchemaClass(*value.Value.Schema.SchemaClass),
		},
		Stores: stores,
		Links: v1.Links{
			v1.LinkTypeSelf:   "/v1/releases/" + version + "/schemas/" + artifactType + "/stores",
			v1.LinkTypeSchema: "/v1/releases/" + version + "/schemas/" + artifactType,
		},
	})
}

// writeGeneratedJSON completes serialization and negotiation before committing a generated JSON response.
func (s *Server) writeGeneratedJSON(c *gin.Context, schema, selected string, value any) {
	// Validate serialization before media negotiation so invalid generated content never becomes a successful response.
	body, err := json.Marshal(value)
	if err != nil {
		s.writeReleaseErrorResponse(c, InconsistentRegistryState, 0, ErrorMetadata{
			SchemaVersion:         schema,
			SelectedSchemaVersion: selected,
		})
		return
	}

	// Retain resolved version headers for negotiation failures as well as successful conditional representations.
	if _, ok := NegotiateMediaType(c.GetHeader("Accept"), "application/json"); !ok {
		s.writeReleaseErrorResponse(c, NotAcceptable, 0, ErrorMetadata{
			SchemaVersion:         schema,
			SelectedSchemaVersion: selected,
		})
		return
	}
	representation := Representation{
		Status:       http.StatusOK,
		MediaType:    "application/json",
		Body:         body,
		Schema:       schema,
		Selected:     selected,
		Method:       c.Request.Method,
		AcceptCoding: c.GetHeader("Accept-Encoding"),
		Context:      c.Request.Context(),
		IfNoneMatch:  c.GetHeader("If-None-Match"),
	}
	if err := WriteRepresentation(c.Writer, representation); err != nil && !c.Writer.Written() {
		s.writeReleaseRepresentationError(c, ErrorMetadata{SchemaVersion: schema, SelectedSchemaVersion: selected})
	}
}
