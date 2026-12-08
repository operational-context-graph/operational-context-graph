package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/pagination"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
)

// testReader injects a controlled snapshot or a read-boundary failure without a database.
type testReader struct {
	snapshot *testSnapshot
	err      error
}

// Read invokes the callback with fixture state unless the configured boundary failure prevents it.
func (r testReader) Read(ctx context.Context, fn func(context.Context, Snapshot) error) error {
	// Simulate failure before a snapshot callback can resolve any request metadata.
	if r.err != nil {
		return r.err
	}

	// Run the service callback directly against the controlled fixture snapshot.
	return fn(ctx, r.snapshot)
}

// testSnapshot supplies release, lineage, and artifact evidence and records pagination budgets for service assertions.
type testSnapshot struct {
	current     model.CurrentState
	releases    map[string]model.Release
	calls       []int64
	limits      []int
	history     []model.Release
	ancestor    *bool
	lineageErr  error
	artifacts   map[string]model.Artifact
	currentErr  error
	historyErr  error
	artifactErr error
	releaseErr  error
}

// CurrentState supplies the controlled current pointer and paging ceiling.
func (s *testSnapshot) CurrentState() model.CurrentState {
	// Expose fixture metadata even when a later release lookup is configured to fail.
	return s.current
}

// CurrentRelease resolves the fixture pointer or injects a current-release failure.
func (s *testSnapshot) CurrentRelease(ctx context.Context) (model.Release, error) {
	// Inject a failure independently of whether the current pointer already contains resolved metadata.
	if s.currentErr != nil {
		return model.Release{}, s.currentErr
	}

	// Otherwise, resolve the pointer through the same fixture lookup used for explicit release requests.
	return s.Release(ctx, s.current.SchemaVersion)
}

// Release returns a fixture release or ErrNotFound for an absent version.
func (s *testSnapshot) Release(_ context.Context, version string) (model.Release, error) {
	if s.releaseErr != nil {
		return model.Release{}, s.releaseErr
	}
	// Match the requested version exactly and model absent releases with the storage sentinel.
	value, ok := s.releases[version]
	if !ok {
		return model.Release{}, postgres.ErrNotFound
	}
	return value, nil
}

// TestResolvePageSnapshot validates captured labels without assuming the current pointer selects the latest activation.
func TestResolvePageSnapshot(t *testing.T) {
	// Arrange request-current state independently from the available activation ceiling and historical release.
	failure := errors.New("release query failed")
	current := model.CurrentState{SchemaVersion: "2.0.0", ActivationSequence: 2, SnapshotSequence: 4}
	for _, test := range []struct {
		name       string
		captured   *PageSnapshot
		activation int64
		lookupErr  error
		wantErr    error
	}{
		{
			name: "initial",
		},
		{
			name:       "captured older pointer",
			captured:   &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			activation: 1,
		},
		{
			name:       "at ceiling",
			captured:   &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			activation: 3,
		},
		{
			name:     "missing version",
			captured: &PageSnapshot{Sequence: 3},
			wantErr:  pagination.ErrInvalid,
		},
		{
			name:     "malformed version",
			captured: &PageSnapshot{SchemaVersion: "01.0.0", Sequence: 3},
			wantErr:  pagination.ErrInvalid,
		},
		{
			name:     "zero ceiling",
			captured: &PageSnapshot{SchemaVersion: "1.0.0"},
			wantErr:  pagination.ErrInvalid,
		},
		{
			name:     "future ceiling",
			captured: &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 5},
			wantErr:  pagination.ErrInvalid,
		},
		{
			name:      "missing release",
			captured:  &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			lookupErr: postgres.ErrNotFound,
			wantErr:   pagination.ErrInvalid,
		},
		{
			name:     "inactive release",
			captured: &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			wantErr:  pagination.ErrInvalid,
		},
		{
			name:       "above ceiling",
			captured:   &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			activation: 4,
			wantErr:    pagination.ErrInvalid,
		},
		{
			name:      "operational failure",
			captured:  &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			lookupErr: failure,
			wantErr:   failure,
		},
		{
			name:      "integrity failure",
			captured:  &PageSnapshot{SchemaVersion: "1.0.0", Sequence: 3},
			lookupErr: postgres.ErrInconsistentState,
			wantErr:   postgres.ErrInconsistentState,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Resolve caller-controlled state against one snapshot, injecting absence or operational failure when requested.
			snapshot := &testSnapshot{current: current, releaseErr: test.lookupErr, releases: map[string]model.Release{
				"1.0.0": {SchemaVersion: "1.0.0", ActivationSequence: test.activation},
			}}
			bound, err := ResolvePageSnapshot(t.Context(), snapshot, test.captured)

			// Failed validation publishes no coordinates; successful capture preserves version and ceiling without changing current state.
			if test.wantErr != nil {
				require.ErrorIs(t, err, test.wantErr)
				assert.Empty(t, bound)
			} else {
				require.NoError(t, err)
				want := PageSnapshot{SchemaVersion: current.SchemaVersion, Sequence: current.SnapshotSequence}
				if test.captured != nil {
					want = *test.captured
				}
				assert.Equal(t, want, bound)
			}
			assert.Equal(t, current, snapshot.CurrentState())
		})
	}
}

// ReleasesAt records the requested ceiling and limit and returns configured history or its injected failure.
func (s *testSnapshot) ReleasesAt(_ context.Context, before *int64, maximum int64, limit int) ([]model.Release, error) {
	// Record query bounds so tests can detect ceiling changes or unwanted history scans.
	s.calls = append(s.calls, maximum)
	s.limits = append(s.limits, limit)

	// Return configured history directly; this fixture does not implement cursor filtering.
	return s.history, s.historyErr
}

// IsAncestor supplies controlled endpoint ancestry, defaulting to a connected chain when no override exists.
func (s *testSnapshot) IsAncestor(context.Context, string, string) (bool, error) {
	// Give injected lineage failures precedence over configured ancestry answers.
	if s.lineageErr != nil {
		return false, s.lineageErr
	}

	// Assume a connected chain unless a test explicitly models disconnected endpoints.
	if s.ancestor == nil {
		return true, nil
	}
	return *s.ancestor, nil
}

// Artifact returns endpoint compatibility bytes or injects a missing-revision or storage failure.
func (s *testSnapshot) Artifact(_ context.Context, revision string) (model.Artifact, error) {
	// Model a storage failure before consulting any available endpoint payloads.
	if s.artifactErr != nil {
		return model.Artifact{}, s.artifactErr
	}

	// Resolve exact fixture revisions and distinguish missing evidence from injected storage failures.
	if value, ok := s.artifacts[revision]; ok {
		return value, nil
	}
	return model.Artifact{}, postgres.ErrNotFound
}

// ReleaseArtifact reports no selection; release-only fixtures do not support artifact selection routes.
func (*testSnapshot) ReleaseArtifact(context.Context, string, string, string) (model.Artifact, error) {
	// Keep unsupported artifact selections absent instead of fabricating data for a release-only test.
	return model.Artifact{}, postgres.ErrNotFound
}

// ReleaseArtifacts reports an absent collection outside this release-only fixture's scope.
// Return no collection because these fixtures exercise release operations, not artifact listing.
func (*testSnapshot) ReleaseArtifacts(context.Context, string, model.ArtifactFilter, *string, *string, int) ([]model.Artifact, error) {
	// Fail unsupported artifact collection reads explicitly so release tests cannot depend on invented selections.
	return nil, postgres.ErrNotFound
}

// ArtifactHistory reports absent logical history outside the supported release operations.
func (*testSnapshot) ArtifactHistory(context.Context, string, string, *int64, int64, int) ([]model.ReleaseArtifact, error) {
	// Model no logical artifact history because this fixture supplies release evidence only.
	return nil, postgres.ErrNotFound
}

// Resources reports absent resource metadata in release-only fixtures.
func (*testSnapshot) Resources(context.Context, string) ([]model.Resource, error) {
	// Supply no resource metadata; endpoint comparison uses artifact payload evidence only.
	return nil, postgres.ErrNotFound
}

// Resource reports absent named content in release-only fixtures.
func (*testSnapshot) Resource(context.Context, string, string) (model.Resource, error) {
	// Leave named resource content unavailable to these release-only tests.
	return model.Resource{}, postgres.ErrNotFound
}

// Dependencies reports absent projected dependencies outside endpoint comparison evidence.
func (*testSnapshot) Dependencies(context.Context, string) ([]model.Dependency, error) {
	// Leave projected dependency queries unavailable; comparison tests obtain exact dependencies from supplied artifact evidence.
	return nil, postgres.ErrNotFound
}

// ContextBindings reports absent context selections in release-only fixtures.
func (*testSnapshot) ContextBindings(context.Context, string, string) ([]model.SchemaContextBinding, error) {
	// Return the ordinary absence sentinel rather than extending this fixture into schema relationship behavior.
	return nil, postgres.ErrNotFound
}

// StorageEntries reports absent storage projections in release-only fixtures.
func (*testSnapshot) StorageEntries(context.Context, string, string) ([]model.StorageEntry, error) {
	// Keep logical storage queries outside the supported release-only fixture contract.
	return nil, postgres.ErrNotFound
}

// URIEntry reports absent URI projections in release-only fixtures.
func (*testSnapshot) URIEntry(context.Context, string, string) (model.URIEntry, error) {
	// Reject URI resolution without introducing a second catalog authority into release comparison tests.
	return model.URIEntry{}, postgres.ErrNotFound
}

// SourceMapping reports absent logical mapping projections in release-only fixtures.
func (*testSnapshot) SourceMapping(context.Context, string, string) (model.SourceMappingDetail, error) {
	// Leave mapping projection lookups absent; release comparison uses manifest and descriptor evidence directly.
	return model.SourceMappingDetail{}, postgres.ErrNotFound
}

// SourceMappingByRevision reports absent revision mapping projections in release-only fixtures.
func (*testSnapshot) SourceMappingByRevision(context.Context, string, string) (model.SourceMappingDetail, error) {
	// Preserve the same unsupported-operation behavior for revision-addressed mapping projections.
	return model.SourceMappingDetail{}, postgres.ErrNotFound
}

// TestListBindsCallerCursorToOriginalSnapshot verifies continuation uses the
// caller's original activation ceiling instead of the newer current ceiling.
func TestListBindsCallerCursorToOriginalSnapshot(t *testing.T) {
	// Arrange a newer snapshot ceiling and an older ceiling carried by the caller's continuation cursor.
	snapshot := &testSnapshot{
		current: model.CurrentState{
			SchemaVersion:      "2.0.0",
			ActivationSequence: 2,
			SnapshotSequence:   9,
		},
		releases: map[string]model.Release{
			"2.0.0": {SchemaVersion: "2.0.0", ActivationSequence: 2},
			"1.0.0": {SchemaVersion: "1.0.0", ActivationSequence: 1},
		},
	}
	requested := PageSnapshot{SchemaVersion: "1.0.0", Sequence: 5}

	// Request a continuation page against the newer current-release state.
	page, err := New(testReader{snapshot: snapshot}).List(context.Background(), nil, &requested, 100)
	require.NoError(t, err)

	// Verify both the query and returned paging metadata retain the original ceiling.
	assert.Equal(t, requested, page.Snapshot)
	assert.Equal(t, snapshot.current, page.Current)
	require.Equal(t, []int64{5}, snapshot.calls)
}

// TestCompareRejectsEqualAndReversedVersionsBeforeParsing verifies invalid endpoint
// order returns ErrVersionsNotComparable before missing manifest bytes matter.
func TestCompareRejectsEqualAndReversedVersionsBeforeParsing(t *testing.T) {
	// Arrange ordered releases without manifest bytes so parsing would fail if reached.
	first := model.Release{SchemaVersion: "1.0.0", ActivationSequence: 1}
	second := model.Release{SchemaVersion: "2.0.0", ActivationSequence: 2}
	snapshot := &testSnapshot{
		current:  model.CurrentState{SchemaVersion: "2.0.0"},
		releases: map[string]model.Release{"1.0.0": first, "2.0.0": second},
	}
	service := New(testReader{snapshot: snapshot})

	// Verify identical endpoints fail the ordering check rather than stored-manifest parsing.
	_, _, err := service.Compare(context.Background(), "1.0.0", "1.0.0")
	require.ErrorIs(t, err, ErrVersionsNotComparable)

	// Verify reversed endpoints receive the same noncomparability classification.
	_, _, err = service.Compare(context.Background(), "2.0.0", "1.0.0")
	require.ErrorIs(t, err, ErrVersionsNotComparable)
}

// TestCompareRejectsDisconnectedEndpointsWithAscendingSequences verifies
// increasing activation numbers alone do not establish comparable ancestry.
func TestCompareRejectsDisconnectedEndpointsWithAscendingSequences(t *testing.T) {
	// Arrange increasing activation sequences but explicitly deny same-chain ancestry.
	ancestor := false
	first := model.Release{SchemaVersion: "1.0.0", ActivationSequence: 1}
	second := model.Release{SchemaVersion: "2.0.0", ActivationSequence: 2}
	snapshot := &testSnapshot{
		current: model.CurrentState{
			SchemaVersion:      second.SchemaVersion,
			ActivationSequence: second.ActivationSequence,
		},
		releases: map[string]model.Release{
			first.SchemaVersion:  first,
			second.SchemaVersion: second,
		},
		ancestor: &ancestor,
	}

	// Compare in activation order and verify ordering cannot substitute for lineage evidence.
	_, _, err := New(testReader{snapshot: snapshot}).Compare(context.Background(), first.SchemaVersion, second.SchemaVersion)
	require.ErrorIs(t, err, ErrVersionsNotComparable)
}

// TestCompareRejectsInconsistentEndpointLineage verifies invalid ancestry evidence
// remains an integrity failure rather than ordinary noncomparability.
func TestCompareRejectsInconsistentEndpointLineage(t *testing.T) {
	// Arrange ordered endpoints whose lineage lookup reports corrupted storage evidence.
	first := model.Release{SchemaVersion: "1.0.0", ActivationSequence: 1}
	second := model.Release{SchemaVersion: "2.0.0", ActivationSequence: 2}
	snapshot := &testSnapshot{
		current:    model.CurrentState{SchemaVersion: second.SchemaVersion, ActivationSequence: second.ActivationSequence},
		releases:   map[string]model.Release{first.SchemaVersion: first, second.SchemaVersion: second},
		lineageErr: postgres.ErrInconsistentState,
	}

	// Verify comparison preserves the integrity failure instead of treating the endpoints as merely disconnected.
	_, _, err := New(testReader{snapshot: snapshot}).Compare(context.Background(), first.SchemaVersion, second.SchemaVersion)
	require.ErrorIs(t, err, postgres.ErrInconsistentState)
}

// TestComparePropagatesMissingReleaseAndStorageFailure verifies
// absent endpoints and unavailable read boundaries fail comparison.
func TestComparePropagatesMissingReleaseAndStorageFailure(t *testing.T) {
	// Arrange a visible current release but omit the requested target endpoint.
	snapshot := &testSnapshot{
		current:  model.CurrentState{SchemaVersion: "1.0.0"},
		releases: map[string]model.Release{"1.0.0": {SchemaVersion: "1.0.0"}},
	}

	// Verify a missing endpoint retains the storage not-found classification.
	_, _, err := New(testReader{snapshot: snapshot}).Compare(context.Background(), "1.0.0", "2.0.0")
	require.ErrorIs(t, err, postgres.ErrNotFound)

	// Fail before the snapshot callback and verify the read-boundary error also reaches the caller.
	_, _, err = New(testReader{err: errors.New("database unavailable")}).Compare(context.Background(), "1.0.0", "2.0.0")
	require.Error(t, err)
}

// TestCompareAdaptsVerifiedEndpointArtifacts verifies endpoint schema bytes
// identify a breaking update without listing intermediate release history.
func TestCompareAdaptsVerifiedEndpointArtifacts(t *testing.T) {
	// Build linked endpoint manifests selecting different revisions of the same schema.
	first := comparisonManifest(t, "1.0.0", "rev-device-v1", nil)
	second := comparisonManifest(t, "1.0.1", "rev-device-v2", first)
	before := model.Release{
		SchemaVersion:      "1.0.0",
		ManifestDigest:     manifestDigest(first),
		ManifestBytes:      first,
		ActivationSequence: 1,
	}
	after := model.Release{
		SchemaVersion:      "1.0.1",
		ManifestDigest:     manifestDigest(second),
		ManifestBytes:      second,
		ActivationSequence: 2,
	}

	// Supply schema payloads with a tightened minimum and record any attempts to query intermediate history.
	snapshot := &testSnapshot{
		current:  model.CurrentState{SchemaVersion: after.SchemaVersion, ActivationSequence: 2, SnapshotSequence: 2},
		releases: map[string]model.Release{before.SchemaVersion: before, after.SchemaVersion: after},
		history:  []model.Release{after, before},
		artifacts: map[string]model.Artifact{
			"rev-device-v1": {
				Revision: "rev-device-v1",
				Payload: model.ByteDescriptor{
					MediaType: artifact.SchemaMediaType,
					Bytes:     []byte(`{"type":"object","minimum":1}`),
				},
			},
			"rev-device-v2": {
				Revision: "rev-device-v2",
				Payload: model.ByteDescriptor{
					MediaType: artifact.SchemaMediaType,
					Bytes:     []byte(`{"type":"object","minimum":2}`),
				},
			},
		},
	}

	// Compare the endpoints using their stored payloads as compatibility evidence.
	changes, current, err := New(testReader{snapshot: snapshot}).Compare(context.Background(), before.SchemaVersion, after.SchemaVersion)
	require.NoError(t, err)

	// Verify comparison reports the snapshot's current version without requesting release-history pages.
	assert.Equal(t, after.SchemaVersion, current.SchemaVersion)
	assert.Empty(t, snapshot.calls)
	assert.Empty(t, snapshot.limits)

	// Verify the net diff identifies the revision update and classifies the schema restriction as breaking.
	require.Len(t, changes.Artifacts, 1)
	assert.Equal(t, manifest.OperationUpdate, changes.Artifacts[0].Operation)
	assert.Equal(t, "rev-device-v1", changes.Artifacts[0].BeforeRevision)
	assert.Equal(t, "rev-device-v2", changes.Artifacts[0].AfterRevision)
	assert.Equal(t, manifest.ImpactBreaking, changes.Artifacts[0].Impact)
	assert.Equal(t, manifest.CompatibilityBreaking, changes.Compatibility)
}

// TestCompareUsesIndexedEndpointOrderForDistantReleases verifies distant connected endpoints compare without history queries or pagination limits.
func TestCompareUsesIndexedEndpointOrderForDistantReleases(t *testing.T) {
	// Arrange connected endpoints separated by a large activation gap without supplying intermediate releases.
	first := comparisonManifest(t, "1.0.0", "rev-device-v1", nil)
	second := comparisonManifest(t, "1.0.1", "rev-device-v2", first)
	before := model.Release{
		SchemaVersion:      "1.0.0",
		ManifestDigest:     manifestDigest(first),
		ManifestBytes:      first,
		ActivationSequence: 1,
	}
	after := model.Release{
		SchemaVersion:      "1.0.1",
		ManifestDigest:     manifestDigest(second),
		ManifestBytes:      second,
		ActivationSequence: 10002,
	}
	snapshot := &testSnapshot{
		current: model.CurrentState{
			SchemaVersion:      after.SchemaVersion,
			ActivationSequence: after.ActivationSequence,
			SnapshotSequence:   after.ActivationSequence,
		},
		releases: map[string]model.Release{
			before.SchemaVersion: before,
			after.SchemaVersion:  after,
		},
		artifacts: map[string]model.Artifact{
			"rev-device-v1": {
				Revision: "rev-device-v1",
				Payload: model.ByteDescriptor{
					MediaType: artifact.SchemaMediaType,
					Bytes:     []byte(`{"type":"object","minimum":1}`),
				},
			},
			"rev-device-v2": {
				Revision: "rev-device-v2",
				Payload: model.ByteDescriptor{
					MediaType: artifact.SchemaMediaType,
					Bytes:     []byte(`{"type":"object","minimum":2}`),
				},
			},
		},
	}

	// Compare the distant endpoints using the fixture's lineage answer and endpoint artifact evidence.
	_, _, err := New(testReader{snapshot: snapshot}).Compare(context.Background(), before.SchemaVersion, after.SchemaVersion)
	require.NoError(t, err)

	// Verify the activation gap does not trigger a history scan or consume a history pagination budget.
	assert.Empty(t, snapshot.calls)
	assert.Empty(t, snapshot.limits)
}

// TestGetPreservesCurrentVersionForUnknownRelease verifies unknown
// selections retain resolved current metadata but no selected version.
func TestGetPreservesCurrentVersionForUnknownRelease(t *testing.T) {
	// Arrange a resolved current pointer while leaving the requested release absent.
	snapshot := &testSnapshot{
		current:  model.CurrentState{SchemaVersion: "1.0.0", ActivationSequence: 1, SnapshotSequence: 1},
		releases: map[string]model.Release{"1.0.0": {SchemaVersion: "1.0.0"}},
	}

	// Request the missing version and verify the original not-found cause survives wrapping.
	_, err := New(testReader{snapshot: snapshot}).Get(context.Background(), "2.0.0")
	require.ErrorIs(t, err, postgres.ErrNotFound)

	// Verify metadata includes only the resolved current version, not the unsuccessful selection.
	current, selected, ok := RequestMetadata(err)
	require.True(t, ok)
	assert.Equal(t, "1.0.0", current.SchemaVersion)
	assert.Empty(t, selected)
}

// TestServiceCurrentReleaseFailuresPreserveMetadata verifies all release operations
// retain the current pointer, original cause, and unchanged error text.
func TestServiceCurrentReleaseFailuresPreserveMetadata(t *testing.T) {
	// Arrange a resolved pointer whose current-release lookup fails for every service operation.
	cause := errors.New("current release unavailable")
	current := model.CurrentState{SchemaVersion: "1.0.0", ActivationSequence: 1, SnapshotSequence: 1}
	service := New(testReader{snapshot: &testSnapshot{current: current, currentErr: cause}})

	// Adapt each operation to an error-only call so the same failure contract can be checked uniformly.
	for name, operation := range map[string]func() error{
		"discovery": func() error { _, err := service.Discovery(t.Context()); return err },
		"list":      func() error { _, err := service.List(t.Context(), nil, nil, 1); return err },
		"get":       func() error { _, err := service.Get(t.Context(), "1.0.0"); return err },
		"compare":   func() error { _, _, err := service.Compare(t.Context(), "1.0.0", "1.1.0"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			// Exercise the operation and verify metadata wrapping preserves the original error cause.
			err := operation()
			require.ErrorIs(t, err, cause)

			// Verify the resolved pointer survives without a selected version or a change to the error text.
			got, selected, ok := RequestMetadata(err)
			require.True(t, ok)
			assert.Equal(t, current, got)
			assert.Empty(t, selected)
			assert.Equal(t, cause.Error(), err.Error())
		})
	}
}

// TestListPropagatesPageFailure verifies a page-query failure exposes
// no items and preserves resolved current metadata and cause.
func TestListPropagatesPageFailure(t *testing.T) {
	// Arrange a successful current-release lookup followed by a failing page query.
	cause := errors.New("page query failed")
	snapshot := &testSnapshot{
		current:    model.CurrentState{SchemaVersion: "1.0.0"},
		releases:   map[string]model.Release{"1.0.0": {SchemaVersion: "1.0.0"}},
		historyErr: cause,
	}

	// Verify listing returns the page-query cause without exposing any page items.
	page, err := New(testReader{snapshot: snapshot}).List(t.Context(), nil, nil, 10)
	require.ErrorIs(t, err, cause)
	assert.Empty(t, page.Items)

	// Verify current metadata remains recoverable even though page assembly did not complete.
	current, _, ok := RequestMetadata(err)
	require.True(t, ok)
	assert.Equal(t, snapshot.current, current)
}

// TestCompareRejectsMissingSourceMalformedManifestsAndArtifactFailures verifies endpoint absence,
// invalid manifests, and artifact failures retain distinct causes and current metadata.
func TestCompareRejectsMissingSourceMalformedManifestsAndArtifactFailures(t *testing.T) {
	// Build valid linked manifests as a baseline for failures at successive comparison phases.
	first := comparisonManifest(t, "1.0.0", "rev-device-v1", nil)
	second := comparisonManifest(t, "1.0.1", "rev-device-v2", first)
	cause := errors.New("artifact lookup failed")

	// Define one isolated mutation per case and the error classification it must preserve.
	for _, test := range []struct {
		name   string
		mutate func(*testSnapshot)
		want   error
	}{
		{name: "missing source", mutate: func(s *testSnapshot) {
			// Remove only the source endpoint so current-release resolution still succeeds.
			delete(s.releases, "1.0.0")
		}, want: postgres.ErrNotFound},
		{name: "malformed source", mutate: func(s *testSnapshot) {
			// Corrupt the source manifest after endpoint lookup and ordering can succeed.
			value := s.releases["1.0.0"]
			value.ManifestBytes = []byte("{")
			s.releases["1.0.0"] = value
		}, want: postgres.ErrInconsistentState},
		{name: "malformed target", mutate: func(s *testSnapshot) {
			// Corrupt only the target manifest so source parsing still succeeds.
			value := s.releases["1.0.1"]
			value.ManifestBytes = []byte("{")
			s.releases["1.0.1"] = value
		}, want: postgres.ErrInconsistentState},
		{name: "artifact failure", mutate: func(s *testSnapshot) {
			// Fail compatibility-evidence loading after both manifests pass parsing.
			s.artifactErr = cause
		}, want: cause},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Give each case fresh ordered endpoints so mutations cannot leak into other cases.
			snapshot := &testSnapshot{
				current: model.CurrentState{SchemaVersion: "1.0.1"},
				releases: map[string]model.Release{
					"1.0.0": {SchemaVersion: "1.0.0", ManifestBytes: first, ActivationSequence: 1},
					"1.0.1": {SchemaVersion: "1.0.1", ManifestBytes: second, ActivationSequence: 2},
				},
			}
			test.mutate(snapshot)

			// Exercise the selected failure phase and verify its original classification survives.
			_, current, err := New(testReader{snapshot: snapshot}).Compare(t.Context(), "1.0.0", "1.0.1")
			require.ErrorIs(t, err, test.want)

			// Verify error metadata matches the separately returned current state without claiming a selected version.
			metadata, selected, ok := RequestMetadata(err)
			require.True(t, ok)
			assert.Equal(t, current, metadata)
			assert.Empty(t, selected)
		})
	}
}

// comparisonManifest creates canonical endpoint bytes with synchronized
// artifact and URI selections and an optional predecessor digest.
func comparisonManifest(t *testing.T, version, revision string, previous []byte) []byte {
	// Attribute fixture-construction failures to the calling test and load a valid initial manifest template.
	t.Helper()
	value, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "fixtures", "manifest", "valid-initial.json"))
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(value, &document))

	// Set the endpoint version and optionally link it to the supplied predecessor's exact-byte digest.
	document["schemaVersion"] = version
	if previous != nil {
		document["previousRelease"] = map[string]any{
			"schemaVersion":  "1.0.0",
			"manifestDigest": manifestDigest(previous),
		}
	}

	// Keep artifact selection, canonical URI, and URI catalog coordinates synchronized for the requested revision.
	artifactEntry := document["artifacts"].([]any)[0].(map[string]any)
	artifactEntry["artifactRevision"] = revision
	artifactEntry["canonicalUri"] = "https://registry.example.test/v1/resources/schema/device/" + revision
	document["uriCatalog"].([]any)[0].(map[string]any)["artifactRevision"] = revision

	// Serialize and canonicalize the edited document before callers compute manifest digests or compare endpoints.
	raw, err := json.Marshal(document)
	require.NoError(t, err)
	canonical, err := jcs.Transform(raw)
	require.NoError(t, err)
	return canonical
}

// manifestDigest supplies exact-byte integrity metadata for comparison fixture manifests.
func manifestDigest(value []byte) string {
	// Hash the exact manifest bytes so predecessor links match the canonical fixture content.
	sum := sha256.Sum256(value)

	// Encode the digest using the prefixed hexadecimal format expected by manifests.
	return "sha-256:" + hex.EncodeToString(sum[:])
}
