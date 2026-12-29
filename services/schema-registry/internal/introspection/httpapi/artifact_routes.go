package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/pagination"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
)

// registerArtifactRoutes installs read-only artifact, resource, history, and URI-resolution routes when artifacts are available.
func (s *Server) registerArtifactRoutes() {
	// Leave artifact endpoints unregistered when the server has no artifact service.
	if s.artifacts == nil {
		return
	}
	// Share handlers between GET and HEAD so validation and representation metadata follow the same path.
	for _, route := range []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{"/releases/:schemaVersion/artifacts/:kind/:artifactType", s.releaseArtifact},
		{"/releases/:schemaVersion/artifacts", s.releaseArtifacts},
		{"/artifacts/:artifactRevision/metadata", s.artifactMetadata},
		{"/artifacts/:artifactRevision/resources/:resourceName", s.artifactResource},
		{"/artifacts/:artifactRevision", s.artifactPayload},
		{"/resources/:kind/:artifactType/:artifactRevision", s.canonicalResource},
		{"/releases/:schemaVersion/resolve", s.resolveURI},
		{"/artifact-kinds/:kind/:artifactType/history", s.artifactHistory},
	} {
		s.api.GET(route.path, route.handler)
		s.api.HEAD(route.path, route.handler)
	}
}

// releaseArtifacts serves filtered release selections using a kind/type keyset cursor.
func (s *Server) releaseArtifacts(c *gin.Context) {
	// Validate the selected release and allowlisted query before constructing exact selection predicates.
	version := c.Param("schemaVersion")
	values, err := ParseAndValidateQuery(
		c.Request.URL.RawQuery,
		s.cfg.Server.MaxQueryValueBytes,
		"kind",
		"artifactType",
		"schemaClass",
		"dependsOnRevision",
		"limit",
		"cursor",
	)
	if !artifactmodel.ValidVersion(version) || err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	// Schema classes require an explicit schema kind; all other identifiers retain their contract-specific validation.
	filter := model.ArtifactFilter{
		Kind:              values.Get("kind"),
		ArtifactType:      values.Get("artifactType"),
		SchemaClass:       values.Get("schemaClass"),
		DependsOnRevision: values.Get("dependsOnRevision"),
	}
	if filter.Kind != "" && !validKind(filter.Kind) {
		s.writeArtifactValidationError(c, UnsupportedArtifactKind)
		return
	}
	if filter.ArtifactType != "" && !artifactmodel.ValidLogicalType(filter.ArtifactType) {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	if filter.SchemaClass != "" && (filter.Kind != "schema" || !validSchemaClass(filter.SchemaClass)) {
		code := UnsupportedSchemaClass
		if filter.Kind != "schema" {
			code = InvalidFilterCombination
		}
		s.writeArtifactValidationError(c, code)
		return
	}
	if filter.DependsOnRevision != "" && !artifactmodel.ValidRevision(filter.DependsOnRevision) {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	// Bound page size before binding the continuation to the complete filter set.
	limit := 100
	if raw := values.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			s.writeArtifactValidationError(c, InvalidQueryParameter)
			return
		}
	}
	// Decode the exclusive kind/type position only when its resource, limit, ordering, and filters match this request.
	filters := map[string]string{
		"version":           version,
		"kind":              filter.Kind,
		"artifactType":      filter.ArtifactType,
		"schemaClass":       filter.SchemaClass,
		"dependsOnRevision": filter.DependsOnRevision,
	}
	var afterKind, afterType *string
	if token := values.Get("cursor"); token != "" {
		payload, decodeErr := s.cursors.Decode(
			token,
			pagination.Payload{Resource: "release-artifacts", Limit: limit, Sort: "kind-type", Filters: filters},
		)
		if decodeErr != nil {
			s.writeCursorError(c, decodeErr)
			return
		}
		parts := strings.Split(payload.Last, "\x00")
		// Validate both coordinates because unsigned cursor contents remain caller-controlled.
		if len(parts) != 2 || !validKind(parts[0]) || !artifactmodel.ValidLogicalType(parts[1]) || payload.Snapshot != version {
			s.writeArtifactValidationError(c, InvalidCursor)
			return
		}
		afterKind, afterType = &parts[0], &parts[1]
	}
	// Fetch one lookahead item to detect continuation without counting the entire collection.
	page, err := s.artifacts.List(c.Request.Context(), version, filter, afterKind, afterType, limit+1)
	if err != nil {
		s.writeCollectionError(c, err, ReleaseNotFound)
		return
	}
	// Encode the last returned selection, then remove the lookahead item from the public page.
	next := (*string)(nil)
	if len(page.Items) > limit {
		last := page.Items[limit-1].Artifact
		token, encodeErr := s.cursors.Encode(pagination.Payload{
			Resource: "release-artifacts",
			Limit:    limit,
			Sort:     "kind-type",
			Filters:  filters,
			Last:     last.Kind + "\x00" + last.Type,
			Snapshot: version,
		})
		if encodeErr != nil {
			s.writeArtifactError(c, postgres.ErrInconsistentState, ReleaseNotFound)
			return
		}
		next = &token
		page.Items = page.Items[:limit]
	}
	// Build complete descriptors and preserve an empty JSON array when no selections match.
	items := make([]v1.ArtifactDescriptor, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, descriptor(item, version))
	}
	s.writeJSON(c, http.StatusOK, page.Current.SchemaVersion, version, v1.Page[v1.ArtifactDescriptor]{
		SchemaVersion: version,
		Items:         items,
		NextCursor:    next,
		// Retain the effective filters, page size, and continuation token in the server-owned self-link.
		Links: v1.Links{v1.LinkTypeSelf: collectionSelfLink("/v1/releases/"+version+"/artifacts", values, limit)},
	})
}

// artifactHistory serves activated selections for a logical artifact within a continuation's original activation ceiling.
func (s *Server) artifactHistory(c *gin.Context) {
	// Validate logical identity separately from pagination syntax to retain route-specific public error codes.
	kind, artifactType := c.Param("kind"), c.Param("artifactType")
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes, "limit", "cursor")
	if !validKind(kind) {
		s.writeArtifactValidationError(c, UnsupportedArtifactKind)
		return
	}
	if err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	if !artifactmodel.ValidLogicalType(artifactType) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	limit := 100
	if raw := values.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			s.writeArtifactValidationError(c, InvalidQueryParameter)
			return
		}
	}
	// Restore positive activation coordinates and the original ceiling from an unsigned, request-bound cursor.
	filters := map[string]string{"kind": kind, "artifactType": artifactType}
	var before *int64
	var captured *release.PageSnapshot
	if token := values.Get("cursor"); token != "" {
		payload, decodeErr := s.cursors.Decode(
			token,
			pagination.Payload{Resource: "artifact-history", Limit: limit, Sort: "activation-desc", Filters: filters},
		)
		if decodeErr != nil {
			s.writeCursorError(c, decodeErr)
			return
		}
		sequence, parseErr := strconv.ParseInt(payload.Last, 10, 64)
		if parseErr != nil || sequence <= 0 {
			s.writeArtifactValidationError(c, InvalidCursor)
			return
		}
		before = &sequence
		var snapshotErr error
		captured, snapshotErr = decodePageSnapshot(payload.Snapshot)
		if snapshotErr != nil {
			s.writeArtifactValidationError(c, InvalidCursor)
			return
		}
	}
	// Read within the original activation ceiling even when newer releases now exist.
	result, err := s.artifacts.History(c.Request.Context(), kind, artifactType, before, captured, limit+1)
	if err != nil {
		s.writeArtifactError(c, err, LogicalArtifactNotFound)
		return
	}
	next := (*string)(nil)
	// Keep the lookahead out of the response and carry the snapshot ceiling into the next page.
	items := result.Value
	if len(items) > limit {
		last := items[limit-1]
		token, encodeErr := s.cursors.Encode(pagination.Payload{
			Resource: "artifact-history",
			Limit:    limit,
			Sort:     "activation-desc",
			Filters:  filters,
			Last:     strconv.FormatInt(last.ActivationSequence, 10),
			Snapshot: encodePageSnapshot(result.Snapshot),
		})
		if encodeErr != nil {
			s.writeArtifactError(c, postgres.ErrInconsistentState, LogicalArtifactNotFound)
			return
		}
		next = &token
		items = items[:limit]
	}
	responseItems := make([]v1.ArtifactHistoryItem, 0, len(items))
	// Project metadata already assembled inside the history page's single service snapshot.
	for _, item := range items {
		responseItems = append(responseItems, v1.ArtifactHistoryItem{
			SchemaVersion:             item.SchemaVersion,
			ArtifactRevision:          item.ArtifactRevision,
			CreatedUnderSchemaVersion: item.CreatedUnderSchemaVersion,
			Links: v1.Links{
				v1.LinkTypeArtifact: "/v1/releases/" + item.SchemaVersion + "/artifacts/" + kind + "/" + artifactType,
				v1.LinkTypeMetadata: "/v1/artifacts/" + item.ArtifactRevision + "/metadata",
			},
		})
	}
	// Label the body with its captured version; keep the header request-current without selecting a release.
	s.writeJSON(c, http.StatusOK, result.Current.SchemaVersion, "", v1.Page[v1.ArtifactHistoryItem]{
		SchemaVersion: result.Snapshot.SchemaVersion,
		Items:         responseItems,
		NextCursor:    next,
		// Keep historical continuation coordinates in navigation without deriving the path from request authority headers.
		Links: v1.Links{v1.LinkTypeSelf: collectionSelfLink("/v1/artifact-kinds/"+kind+"/"+artifactType+"/history", values, limit)},
	})
}

// validKind accepts only artifact kinds defined by the registry contract.
func validKind(value string) bool {
	// Compare exact contract values rather than normalizing caller input.
	return value == "schema" || value == "context" || value == "source-mapping"
}

// releaseArtifact serves complete metadata for one exact release-selected logical artifact.
func (s *Server) releaseArtifact(c *gin.Context) {
	// Reject malformed coordinates before resolving the selected release's logical artifact.
	version, kind, artifactType := c.Param("schemaVersion"), c.Param("kind"), c.Param("artifactType")
	if !artifactmodel.ValidVersion(version) || !validKind(kind) || !artifactmodel.ValidLogicalType(artifactType) {
		s.writeArtifactValidationError(c, invalidArtifactPathCode(kind))
		return
	}
	// Individual artifact descriptors define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	// Load complete relationship metadata and distinguish absent selections from absent releases.
	value, err := s.artifacts.ReleaseDescriptor(c.Request.Context(), version, kind, artifactType)
	if err != nil {
		s.writeArtifactError(c, err, ArtifactNotInRelease)
		return
	}
	s.writeJSON(c, http.StatusOK, value.Current.SchemaVersion, version, descriptor(value.Value, version))
}

// artifactMetadata serves activated-reachable revision metadata without release-dependent links.
func (s *Server) artifactMetadata(c *gin.Context) {
	// Validate immutable identity before requesting activated-reachable metadata.
	revision := c.Param("artifactRevision")
	if !artifactmodel.ValidRevision(revision) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Immutable metadata resources define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	// Resolve the descriptor without selecting a release or adding release-dependent relationship links.
	value, err := s.artifacts.ImmutableDescriptor(c.Request.Context(), revision)
	if err != nil {
		s.writeArtifactError(c, err, ArtifactNotFound)
		return
	}
	s.writeJSON(c, http.StatusOK, value.Current.SchemaVersion, "", descriptor(value.Value, ""))
}

// artifactPayload serves exact immutable payload bytes for a visible artifact revision.
func (s *Server) artifactPayload(c *gin.Context) {
	// Reject unsafe revisions before loading visible, verified immutable payload bytes.
	revision := c.Param("artifactRevision")
	if !artifactmodel.ValidRevision(revision) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Reject unsupported queries before loading immutable payload bytes.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.GetArtifact(c.Request.Context(), revision)
	if err != nil {
		s.writeArtifactError(c, err, ArtifactNotFound)
		return
	}
	s.writeArtifactBytes(c, value.Current.SchemaVersion, "", v1.ArtifactBytes{
		MediaType: value.Value.Payload.MediaType,
		Digest:    value.Value.Payload.Digest,
		Bytes:     value.Value.Payload.Bytes,
		Revision:  value.Value.Revision,
	})
}

// artifactResource verifies artifact visibility and resource ownership before serving exact named resource bytes.
func (s *Server) artifactResource(c *gin.Context) {
	// Validate both path coordinates before checking the owning artifact's visibility.
	revision, name := c.Param("artifactRevision"), c.Param("resourceName")
	if !artifactmodel.ValidRevision(revision) || !artifactmodel.ValidResourceName(name) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Named resources define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	// Resolve owner visibility, named content, and ownership inside one service snapshot.
	value, err := s.artifacts.GetResource(c.Request.Context(), revision, name)
	if err != nil {
		s.writeArtifactError(c, err, ResourceNotFound)
		return
	}
	s.writeArtifactBytes(c, value.Current.SchemaVersion, "", v1.ArtifactBytes{
		MediaType:    value.Value.MediaType,
		Digest:       value.Value.Digest,
		Bytes:        value.Value.Bytes,
		Revision:     revision,
		ResourceName: value.Value.Name,
	})
}

// canonicalResource serves payload bytes only when all canonical-path coordinates match the immutable artifact identity.
func (s *Server) canonicalResource(c *gin.Context) {
	// Distinguish unsupported kinds from other malformed canonical coordinates.
	kind, artifactType, revision := c.Param("kind"), c.Param("artifactType"), c.Param("artifactRevision")
	if !validKind(kind) {
		s.writeArtifactValidationError(c, UnsupportedArtifactKind)
		return
	}
	if !artifactmodel.ValidLogicalType(artifactType) || !artifactmodel.ValidRevision(revision) {
		s.writeArtifactValidationError(c, InvalidRequest)
		return
	}
	// Canonical content paths define no query parameters.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.GetArtifact(c.Request.Context(), revision)
	if err == nil {
		// Reachability alone is insufficient; every canonical coordinate must match the immutable identity.
		err = artifact.ValidateCanonical(value.Value, kind, artifactType, revision)
	}
	if err != nil {
		s.writeArtifactError(c, err, ArtifactNotFound)
		return
	}

	s.writeArtifactBytes(c, value.Current.SchemaVersion, "", v1.ArtifactBytes{
		MediaType: value.Value.Payload.MediaType,
		Digest:    value.Value.Payload.Digest,
		Bytes:     value.Value.Payload.Bytes,
		Revision:  revision,
	})
}

// resolveURI redirects an exact release-scoped catalog URI to a server-owned immutable content path.
func (s *Server) resolveURI(c *gin.Context) {
	// Require one nonempty catalog key and a valid selected release before exact lookup.
	version := c.Param("schemaVersion")
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes, "uri")
	if !artifactmodel.ValidVersion(version) || err != nil || values.Get("uri") == "" {
		s.writeArtifactValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.artifacts.ResolveURI(c.Request.Context(), version, values.Get("uri"))
	if err != nil {
		s.writeArtifactError(c, err, URINotInRelease)
		return
	}
	segments := []string{"v1", "artifacts", value.Value.ArtifactRevision}
	// Catalog URIs are lookup keys, not redirect destinations; request authority never influences Location.
	if value.Value.ResourceName != nil {
		segments = append(segments, "resources", *value.Value.ResourceName)
	}
	location, err := RelativeLink(segments...)
	if err != nil {
		s.writeArtifactError(c, postgres.ErrInconsistentState, URINotInRelease)
		return
	}

	// Bind conditional redirect validation to both the selected catalog entry and the escaped destination.
	catalog, _ := json.Marshal(value.Value)
	if err := WriteRedirect(c.Writer, Redirect{Location: location, Schema: value.Current.SchemaVersion, Selected: version, IfNoneMatch: c.GetHeader("If-None-Match"), CatalogEntry: catalog}); err != nil && !c.Writer.Written() {
		s.writeArtifactError(c, err, URINotInRelease)
	}
}

// writeArtifactBytes negotiates content and attaches artifact identity and integrity headers before writing a complete representation.
func (s *Server) writeArtifactBytes(c *gin.Context, schema, selected string, value v1.ArtifactBytes) {
	// Reject unsupported media preferences before attaching content identity metadata.
	if _, ok := NegotiateMediaType(c.GetHeader("Accept"), value.MediaType); !ok {
		s.writeReleaseErrorResponse(c, NotAcceptable, 0, ErrorMetadata{SchemaVersion: schema, SelectedSchemaVersion: selected})
		return
	}
	// Add ownership headers before the shared writer handles coding, validators, and HEAD suppression.
	c.Writer.Header().Set("Artifact-Revision", value.Revision)
	if value.ResourceName != "" {
		c.Writer.Header().Set("Resource-Name", value.ResourceName)
	}
	representation := Representation{
		Status:       http.StatusOK,
		MediaType:    value.MediaType,
		Body:         value.Bytes,
		Schema:       schema,
		Selected:     selected,
		Digest:       value.Digest,
		Method:       c.Request.Method,
		AcceptCoding: c.GetHeader("Accept-Encoding"),
		Context:      c.Request.Context(),
		IfNoneMatch:  c.GetHeader("If-None-Match"),
	}
	if err := WriteRepresentation(c.Writer, representation); err != nil && !c.Writer.Written() {
		s.writeArtifactError(c, err, ArtifactNotFound)
		return
	}
}

// descriptor delegates validated artifact metadata to the shared wire-model builder.
func descriptor(value model.Descriptor, selected string) v1.ArtifactDescriptor {
	// Keep artifact routes aligned with the shared descriptor contract instead of duplicating link construction.
	return BuildDescriptor(value, selected)
}

// invalidArtifactPathCode distinguishes an unsupported kind from other malformed artifact coordinates.
func invalidArtifactPathCode(kind string) ErrorCode {
	// Give unsupported kinds their specific code; other invalid coordinates share the malformed-request code.
	if !validKind(kind) {
		return UnsupportedArtifactKind
	}
	return InvalidRequest
}

// validSchemaClass accepts the canonical schema classes and source-record class defined by the artifact contract.
func validSchemaClass(value string) bool {
	// Accept only exact schema classifications defined by the registry contract.
	switch value {
	case "entity-type", "identifier-type", "edge-type", "source-record":
		return true
	default:
		return false
	}
}

// writeArtifactValidationError applies registry-availability precedence to artifact request validation failures.
func (s *Server) writeArtifactValidationError(c *gin.Context, code ErrorCode) {
	// Reuse release discovery so registry availability takes precedence over application-level validation failures.
	s.writeReleaseValidationError(c, code)
}

// writeCollectionError classifies unavailable immutable cursor snapshots without changing first-page absence semantics.
func (s *Server) writeCollectionError(c *gin.Context, err error, notFound ErrorCode) {
	// A continuation must name an activated release; preserve metadata already resolved by the failed read.
	if c.Query("cursor") != "" && errors.Is(err, artifact.ErrReleaseNotFound) {
		current, _, _ := release.RequestMetadata(err)
		s.writeReleaseError(c, release.WithRequestMetadata(current, "", pagination.ErrInvalid))
		return
	}
	s.writeArtifactError(c, err, notFound)
}

// writeArtifactError distinguishes missing releases, missing route-specific items, and integrity failures while preserving resolved versions.
func (s *Server) writeArtifactError(c *gin.Context, err error, notFound ErrorCode) {
	// Separate release absence, route-specific item absence, and corruption before shared operational handling.
	var code ErrorCode
	switch {
	case errors.Is(err, artifact.ErrReleaseNotFound):
		code = ReleaseNotFound
	case errors.Is(err, artifact.ErrArtifactNotFound):
		code = ArtifactNotFound
	case errors.Is(err, postgres.ErrNotFound):
		code = notFound
	case errors.Is(err, postgres.ErrInconsistentState):
		code = InconsistentRegistryState
	default:
		s.writeReleaseError(c, err)
		return
	}
	// Preserve only version coordinates already resolved by the failing service request.
	current, selected, ok := release.RequestMetadata(err)
	metadata := ErrorMetadata{}
	if ok {
		metadata = ErrorMetadata{SchemaVersion: current.SchemaVersion, SelectedSchemaVersion: selected}
	}
	s.writeReleaseErrorResponse(c, code, 0, metadata)
}
