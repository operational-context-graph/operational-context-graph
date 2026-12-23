package sourcemappingexecutionengine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/profiles"
)

// TestSupportedProfiles verifies the scenario "Supported profile list": the engine reports exactly the built-in
// profile ocg-default-v1, and the exported identifier equals the identifier of the internal registry.
func TestSupportedProfiles(t *testing.T) {
	// Read the supported profiles and compare them with the only built-in profile.
	assert.Equal(t, []string{"ocg-default-v1"}, SupportedProfiles())
	assert.Equal(t, "ocg-default-v1", DefaultProfileID)

	// Check that the exported constant selects the profile that the compiler will use.
	assert.Equal(t, profiles.DefaultID, DefaultProfileID)
	_, found := profiles.Builtin().Profile(DefaultProfileID)
	assert.True(t, found)
}

// TestSupportedProfilesReturnsCopy verifies the scenario "Returned list is a copy": a caller that changes the returned
// list does not change the result of a later call, because callers cannot register or alter profiles.
func TestSupportedProfilesReturnsCopy(t *testing.T) {
	// Overwrite the only element of the first result.
	first := SupportedProfiles()
	require.Len(t, first, 1)
	first[0] = "OCG-DEFAULT-V1"

	// Request the list again and check that it is unchanged and backed by a different array.
	second := SupportedProfiles()
	assert.Equal(t, []string{DefaultProfileID}, second)
	assert.NotSame(t, &first[0], &second[0])
}

// TestProfileIdentifiersAreCaseSensitive verifies that profile identifiers are exact, case-sensitive strings. An
// identifier that differs only in case is not supported, so compilation of a program that selects it fails with
// category unsupported.
func TestProfileIdentifiersAreCaseSensitive(t *testing.T) {
	// Look up identifiers that differ from the supported identifier only in case.
	for _, id := range []string{"OCG-DEFAULT-V1", "Ocg-Default-V1", "ocg-default-V1"} {
		_, found := profiles.Builtin().Profile(id)
		assert.False(t, found, "profile %q must not be supported", id)
		assert.NotContains(t, SupportedProfiles(), id)
	}
}
