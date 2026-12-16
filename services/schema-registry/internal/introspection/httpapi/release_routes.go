package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/pagination"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
	artifactmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	manifestmodel "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
)

// registerReleaseRoutes installs GET and HEAD discovery routes when a release service exists.
func (s *Server) registerReleaseRoutes() {
	// Omit discovery endpoints when release storage is unavailable to this server instance.
	if s.releases == nil {
		return
	}
	// Register paired methods against identical handlers to preserve validation and header parity.
	for _, route := range []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{"/registry", s.registry},
		{"/releases", s.listReleases},
		{"/releases/:schemaVersion", s.releaseDescriptor},
		{"/releases/:schemaVersion/manifest", s.releaseManifest},
		{"/changes", s.changes},
	} {
		s.api.GET(route.path, route.handler)
		s.api.HEAD(route.path, route.handler)
	}
}

// registry serves current release identity and server-owned discovery links from one read snapshot.
func (s *Server) registry(c *gin.Context) {
	// This resource defines no query parameters; preserve registry-availability precedence when rejecting them.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeReleaseValidationError(c, InvalidQueryParameter)
		return
	}
	// Resolve current identity and digest through one service read boundary.
	value, err := s.releases.Discovery(c.Request.Context())
	if err != nil {
		s.writeReleaseError(c, err)
		return
	}
	// Build links from the resolved version rather than request authority or a later pointer lookup.
	version := value.Current.SchemaVersion
	s.writeJSON(c, http.StatusOK, version, "", v1.Registry{
		SchemaVersion:  version,
		ManifestDigest: value.Current.ManifestDigest,
		Links:          s.discoveryLinks(version),
	})
}

// defaultDiscoveryLinks builds relative discovery paths for a validated current schema version.
func defaultDiscoveryLinks(version string) v1.Links {
	// Keep every discovery destination relative and anchored to the validated release identity.
	return v1.Links{
		v1.LinkTypeSelf:           "/v1/registry",
		v1.LinkTypeRelease:        "/v1/releases/" + version,
		v1.LinkTypeManifest:       "/v1/releases/" + version + "/manifest",
		v1.LinkTypeArtifacts:      "/v1/releases/" + version + "/artifacts",
		v1.LinkTypeSchemas:        "/v1/releases/" + version + "/schemas",
		v1.LinkTypeSourceMappings: "/v1/releases/" + version + "/source-mappings",
		v1.LinkTypeReleases:       "/v1/releases",
	}
}

// listReleases serves a descending activation page bound to the cursor's original snapshot ceiling.
func (s *Server) listReleases(c *gin.Context) {
	// Reject unknown, duplicate, or malformed query parameters before applying page-size bounds.
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes, "limit", "cursor")
	if err != nil {
		s.writeReleaseValidationError(c, InvalidQueryParameter)
		return
	}
	limit := 100
	if raw := values.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			s.writeReleaseValidationError(c, InvalidQueryParameter)
			return
		}
	}
	// Restore the exclusive last sequence and inclusive activation ceiling from a matching continuation.
	var before *int64
	var snapshot *release.PageSnapshot
	if token := values.Get("cursor"); token != "" {
		payload, decodeErr := s.cursors.Decode(
			token,
			pagination.Payload{Resource: "releases", Limit: limit, Sort: "activation-desc", Filters: map[string]string{}},
		)
		if decodeErr != nil {
			s.writeCursorError(c, decodeErr)
			return
		}
		last, parseErr := strconv.ParseInt(payload.Last, 10, 64)
		captured, snapshotErr := decodePageSnapshot(payload.Snapshot)
		if parseErr != nil || snapshotErr != nil || last <= 0 {
			s.writeReleaseValidationError(c, InvalidCursor)
			return
		}
		before, snapshot = &last, captured
	}
	// Request a bounded lookahead while retaining the continuation's original snapshot coordinates.
	page, err := s.releases.List(c.Request.Context(), before, snapshot, limit+1)
	// One extra row detects continuation without exposing it in the returned page.
	if err != nil {
		s.writeReleaseError(c, err)
		return
	}
	// Generate continuation from the final returned release and trim the extra detection row.
	next := (*string)(nil)
	if len(page.Items) > limit {
		item := page.Items[limit-1]
		token, encodeErr := s.cursors.Encode(pagination.Payload{
			Resource: "releases",
			Limit:    limit,
			Sort:     "activation-desc",
			Filters:  map[string]string{},
			Last:     strconv.FormatInt(item.ActivationSequence, 10),
			Snapshot: encodePageSnapshot(page.Snapshot),
		})
		if encodeErr != nil {
			s.writeReleaseError(c, postgres.ErrInconsistentState)
			return
		}
		next = &token
		page.Items = page.Items[:limit]
	}
	// Collection items retain compatibility but omit complete change summaries to keep the page concise.
	items := make([]v1.Release, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, releaseItem(item, false))
	}
	s.writeJSON(c, http.StatusOK, page.Current.SchemaVersion, "", v1.Page[v1.Release]{
		SchemaVersion: page.Snapshot.SchemaVersion,
		Items:         items,
		NextCursor:    next,
		// Preserve the original history cursor and effective page size when clients follow the collection self-link.
		Links: v1.Links{v1.LinkTypeSelf: collectionSelfLink("/v1/releases", values, limit)},
	})
}

// decodePageSnapshot restores both mutable collection coordinates; services validate their activated visibility.
func decodePageSnapshot(value string) (*release.PageSnapshot, error) {
	// Split version from the captured numeric ceiling, then reject malformed coordinates before storage visibility checks.
	sequence, version, ok := strings.Cut(value, ":")
	ceiling, err := strconv.ParseInt(sequence, 10, 64)
	if !ok || err != nil || ceiling <= 0 || !artifactmodel.ValidVersion(version) {
		return nil, pagination.ErrInvalid
	}
	return &release.PageSnapshot{SchemaVersion: version, Sequence: ceiling}, nil
}

// encodePageSnapshot carries the captured version alongside its activation ceiling in the opaque cursor.
func encodePageSnapshot(value release.PageSnapshot) string {
	// Preserve both immutable snapshot coordinates in a deterministic spelling without adding timestamps or signatures.
	return strconv.FormatInt(value.Sequence, 10) + ":" + value.SchemaVersion
}

// releaseDescriptor serves selected release metadata, including its authoritative change summary when present.
func (s *Server) releaseDescriptor(c *gin.Context) {
	// Validate selected identity before loading authoritative release metadata.
	version := c.Param("schemaVersion")
	if !artifactmodel.ValidVersion(version) {
		s.writeReleaseValidationError(c, InvalidRequest)
		return
	}
	// Reject unsupported queries before loading the selected resource.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeReleaseValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.releases.Get(c.Request.Context(), version)
	if err != nil {
		s.writeReleaseError(c, err)
		return
	}
	// Include the complete stored change summary only for the individual descriptor.
	s.writeJSON(c, http.StatusOK, value.Current.SchemaVersion, version, releaseItem(value.Release, true))
}

// releaseManifest serves validated canonical manifest bytes with their stored digest and negotiated content coding.
func (s *Server) releaseManifest(c *gin.Context) {
	// Resolve a syntactically valid selected release before interpreting or negotiating its stored manifest.
	version := c.Param("schemaVersion")
	if !artifactmodel.ValidVersion(version) {
		s.writeReleaseValidationError(c, InvalidRequest)
		return
	}
	// Reject unsupported queries before loading or negotiating manifest bytes.
	if _, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes); err != nil {
		s.writeReleaseValidationError(c, InvalidQueryParameter)
		return
	}
	value, err := s.releases.Get(c.Request.Context(), version)
	if err != nil {
		s.writeReleaseError(c, err)
		return
	}
	// Invalid authoritative bytes indicate corruption, even when the caller rejects the manifest media type.
	if _, err = manifestmodel.Parse(value.Release.ManifestBytes); err != nil {
		s.writeReleaseErrorResponse(c, InconsistentRegistryState, 0, ErrorMetadata{
			SchemaVersion:         value.Current.SchemaVersion,
			SelectedSchemaVersion: version,
		})
		return
	}
	if _, ok := NegotiateMediaType(c.GetHeader("Accept"), manifestmodel.MediaType); !ok {
		s.writeReleaseErrorResponse(c, NotAcceptable, 0, ErrorMetadata{
			SchemaVersion:         value.Current.SchemaVersion,
			SelectedSchemaVersion: version,
		})
		return
	}
	representation := Representation{
		Status:       http.StatusOK,
		MediaType:    manifestmodel.MediaType,
		Body:         value.Release.ManifestBytes,
		Schema:       value.Current.SchemaVersion,
		Selected:     version,
		Digest:       value.Release.ManifestDigest,
		DigestHeader: "Manifest-Digest",
		Method:       c.Request.Method,
		AcceptCoding: c.GetHeader("Accept-Encoding"),
		Context:      c.Request.Context(),
		IfNoneMatch:  c.GetHeader("If-None-Match"),
	}
	if err := WriteRepresentation(c.Writer, representation); err != nil && !c.Writer.Written() {
		s.writeReleaseRepresentationError(c, ErrorMetadata{
			SchemaVersion:         value.Current.SchemaVersion,
			SelectedSchemaVersion: version,
		})
	}
}

// changes validates comparison endpoints and serves their net change summary rather than intermediate changes.
func (s *Server) changes(c *gin.Context) {
	// Require two valid endpoints before the service establishes ancestry and computes their net difference.
	values, err := ParseAndValidateQuery(c.Request.URL.RawQuery, s.cfg.Server.MaxQueryValueBytes, "from", "to")
	if err != nil || values.Get("from") == "" || values.Get("to") == "" || !artifactmodel.ValidVersion(values.Get("from")) || !artifactmodel.ValidVersion(values.Get("to")) {
		s.writeReleaseValidationError(c, InvalidQueryParameter)
		return
	}
	changeSet, current, err := s.releases.Compare(c.Request.Context(), values.Get("from"), values.Get("to"))
	if err != nil {
		s.writeReleaseError(c, err)
		return
	}
	// Expose the net comparison with endpoint links, not a concatenation of intermediate release summaries.
	body := buildChanges(values.Get("from"), values.Get("to"), changeSet)
	s.writeJSON(c, http.StatusOK, current.SchemaVersion, "", body)
}

// releaseItem builds release metadata and compatibility, optionally retaining the complete stored change summary.
func releaseItem(item model.Release, includeChanges bool) v1.Release {
	// Include predecessor identity only when both version and digest evidence are present.
	var previous *v1.ReleaseReference
	if item.PreviousSchemaVersion != nil && item.PreviousManifestDigest != nil {
		previous = &v1.ReleaseReference{
			SchemaVersion:  *item.PreviousSchemaVersion,
			ManifestDigest: *item.PreviousManifestDigest,
		}
	}
	result := v1.Release{
		SchemaVersion:   item.SchemaVersion,
		ManifestDigest:  item.ManifestDigest,
		PreviousRelease: previous,
		Source:          v1.ReleaseSource{Repository: item.SourceRepository, Commit: item.SourceCommit},
		Links: v1.Links{
			v1.LinkTypeSelf:           "/v1/releases/" + item.SchemaVersion,
			v1.LinkTypeManifest:       "/v1/releases/" + item.SchemaVersion + "/manifest",
			v1.LinkTypeArtifacts:      "/v1/releases/" + item.SchemaVersion + "/artifacts",
			v1.LinkTypeSchemas:        "/v1/releases/" + item.SchemaVersion + "/schemas",
			v1.LinkTypeSourceMappings: "/v1/releases/" + item.SchemaVersion + "/source-mappings",
		},
	}

	// Extract compatibility from valid stored summaries and copy raw changes only when the caller requests them.
	if len(item.Changes) > 0 {
		var changes v1.Changes
		if json.Unmarshal(item.Changes, &changes) == nil {
			result.Compatibility = changes.Compatibility
			if includeChanges {
				result.Changes = append(json.RawMessage(nil), item.Changes...)
			}
		}
	}
	return result
}

// buildChanges projects net changes into the wire contract with endpoint links and nonnil change collections.
func buildChanges(from, to string, value manifestmodel.Changes) v1.Changes {
	// Allocate every change family explicitly so empty collections serialize as arrays rather than null.
	result := v1.Changes{
		FromSchemaVersion:     from,
		ToSchemaVersion:       to,
		Compatibility:         value.Compatibility,
		Artifacts:             make([]v1.ArtifactChange, 0, len(value.Artifacts)),
		SchemaContextBindings: make([]v1.SchemaContextBindingChange, 0, len(value.SchemaContextBindings)),
		URICatalog:            make([]v1.URIChange, 0, len(value.URICatalog)),
		StorageCatalog:        make([]v1.StorageChange, 0, len(value.StorageCatalog)),
		Links:                 v1.Links{v1.LinkTypeFrom: "/v1/releases/" + from, v1.LinkTypeTo: "/v1/releases/" + to},
	}

	// Preserve operation, identity, revisions, and impact without recalculating the service's classification.
	for _, change := range value.Artifacts {
		artifactChange := v1.ArtifactChange{
			Operation:      change.Operation,
			Kind:           change.Kind,
			ArtifactType:   change.ArtifactType,
			BeforeRevision: change.BeforeRevision,
			AfterRevision:  change.AfterRevision,
			Impact:         change.Impact,
		}
		result.Artifacts = append(result.Artifacts, artifactChange)
	}

	// Project relationship changes separately from artifact content changes.
	for _, change := range value.SchemaContextBindings {
		schemaContextBindingChange := v1.SchemaContextBindingChange{
			Operation:       change.Operation,
			SchemaRevision:  change.SchemaRevision,
			ContextRevision: change.ContextRevision,
			Impact:          change.Impact,
		}
		result.SchemaContextBindings = append(result.SchemaContextBindings, schemaContextBindingChange)
	}
	// Retain resource coordinates so same-revision URI retargeting remains observable.
	for _, change := range value.URICatalog {
		uriChange := v1.URIChange{
			Operation:      change.Operation,
			URI:            change.URI,
			BeforeRevision: change.BeforeRevision,
			BeforeResource: change.BeforeResource,
			AfterRevision:  change.AfterRevision,
			AfterResource:  change.AfterResource,
			Impact:         change.Impact,
		}
		result.URICatalog = append(result.URICatalog, uriChange)
	}
	// Expose logical placement changes without deployment-specific storage details.
	for _, change := range value.StorageCatalog {
		storageChange := v1.StorageChange{
			Operation:    change.Operation,
			Kind:         change.Kind,
			ArtifactType: change.ArtifactType,
			Store:        change.Store,
			Impact:       change.Impact,
		}
		result.StorageCatalog = append(result.StorageCatalog, storageChange)
	}
	return result
}

// writeJSON negotiates and marshals JSON before committing a response with resolved version metadata.
func (s *Server) writeJSON(c *gin.Context, status int, schema, selected string, value any) {
	// Complete media negotiation before serialization or success commitment.
	if _, ok := NegotiateMediaType(c.GetHeader("Accept"), "application/json"); !ok {
		s.writeReleaseErrorResponse(c, NotAcceptable, 0, ErrorMetadata{SchemaVersion: schema, SelectedSchemaVersion: selected})
		return
	}
	// Marshal the entire model before the shared writer handles compression, conditional requests, and HEAD.
	body, err := json.Marshal(value)
	if err != nil {
		s.writeReleaseErrorResponse(c, InconsistentRegistryState, 0, ErrorMetadata{SchemaVersion: schema, SelectedSchemaVersion: selected})
		return
	}
	representation := Representation{
		Status:       status,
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

// writeReleaseRepresentationError reports a precommit representation failure without losing resolved version headers.
func (s *Server) writeReleaseRepresentationError(c *gin.Context, metadata ErrorMetadata) {
	// Convert precommit construction failures into a stable integrity error with already-resolved version headers.
	s.writeReleaseErrorResponse(c, InconsistentRegistryState, 0, metadata)
}

// writeCursorError maps cursor failures to a stable validation code without disclosing decoder details.
func (s *Server) writeCursorError(c *gin.Context, err error) {
	// Deliberately ignore decoder diagnostics so malformed tokens receive one public validation code.
	s.writeReleaseValidationError(c, InvalidCursor)
}

// writeReleaseValidationError resolves current registry availability before returning an application validation error.
func (s *Server) writeReleaseValidationError(c *gin.Context, code ErrorCode) {
	// Resolve availability first; malformed application parameters do not override an unavailable current registry.
	discovery, err := s.releases.Discovery(c.Request.Context())
	if err != nil {
		// Admission succeeded, so the current pointer determines the error for
		// every registry-dependent request. No active release takes precedence
		// over an application-level validation error.
		s.writeReleaseError(c, err)
		return
	}
	s.writeReleaseErrorResponse(c, code, 0, ErrorMetadata{SchemaVersion: discovery.Current.SchemaVersion})
}

// writeReleaseErrorResponse preserves snapshot headers and suppresses error bodies for HEAD requests.
func (s *Server) writeReleaseErrorResponse(c *gin.Context, code ErrorCode, retryAfter time.Duration, metadata ErrorMetadata) {
	// Use the same negotiation and HEAD metadata path for route and middleware failures.
	WriteErrorWithMetadata(c.Writer, c.Request, code, "", nil, retryAfter, metadata)
}

// writeReleaseError maps storage and comparison failures to public codes, retry advice, and resolved snapshot headers.
func (s *Server) writeReleaseError(c *gin.Context, err error) {
	// Classify known domain failures without exposing internal causes; unknown operational failures receive retry advice.
	var code ErrorCode
	var retryAfter time.Duration
	switch {
	case errors.Is(err, pagination.ErrInvalid):
		code = InvalidCursor
	case errors.Is(err, postgres.ErrNoActiveRelease):
		code, retryAfter = NoActiveRelease, s.cfg.Admission.RetryInterval
	case errors.Is(err, postgres.ErrNotFound):
		code = ReleaseNotFound
	case errors.Is(err, release.ErrVersionsNotComparable):
		code = VersionsNotComparable
	case errors.Is(err, postgres.ErrInconsistentState):
		code = InconsistentRegistryState
	default:
		code, retryAfter = RegistryUnavailable, s.cfg.Admission.RetryInterval
	}
	// Attach only snapshot coordinates proven before the failure occurred.
	metadata := ErrorMetadata{}
	if current, selected, ok := release.RequestMetadata(err); ok {
		metadata = ErrorMetadata{SchemaVersion: current.SchemaVersion, SelectedSchemaVersion: selected}
	}
	s.writeReleaseErrorResponse(c, code, retryAfter, metadata)
}
