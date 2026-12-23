package sourcemappingexecutionengine

import "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/profiles"

// DefaultProfileID is the identifier of the only execution profile that the engine implements. Profile ocg-default-v1
// contains exactly the transformation function rfc3339-utc. Profile identifiers are compared as exact, case-sensitive
// strings.
const DefaultProfileID = "ocg-default-v1"

// SupportedProfiles returns the identifiers of all execution profiles that the engine implements, in ascending order.
// Profiles are built in, and callers cannot register their own. Each call returns a new slice, so a caller can change
// the result without affecting later calls.
func SupportedProfiles() []string {
	return profiles.Builtin().IDs()
}
