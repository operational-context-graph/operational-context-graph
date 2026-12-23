package profiles

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubFunction is a test double for a [Function] with a configurable name. Bind returns a step that returns its input,
// so tests can build profiles and registries without depending on a built-in function.
type stubFunction struct {
	name string // name is the value that Name returns.
}

// Name returns the configured name of the stub.
func (f stubFunction) Name() string {
	return f.name
}

// Bind ignores args and returns a step that returns its input unchanged.
func (f stubFunction) Bind(map[string]any) (Step, error) {
	return identityStep{}, nil
}

// identityStep is the step of [stubFunction]. It returns its input unchanged.
type identityStep struct{}

// Apply returns value unchanged.
func (identityStep) Apply(value any) (any, error) {
	return value, nil
}

// TestBuiltinRegistry verifies that the engine implements exactly the profile ocg-default-v1, and that this profile
// contains exactly the function rfc3339-utc. Profiles are immutable, so this set is part of the profile identity.
func TestBuiltinRegistry(t *testing.T) {
	// Read the built-in registry and check that it lists exactly one profile.
	registry := Builtin()
	require.NotNil(t, registry)
	assert.Equal(t, []string{"ocg-default-v1"}, registry.IDs())
	assert.Equal(t, "ocg-default-v1", DefaultID)

	// Look up the profile and check its identifier and its single function.
	profile, found := registry.Profile(DefaultID)
	require.True(t, found)
	assert.Equal(t, DefaultID, profile.ID())
	assert.Equal(t, []string{"rfc3339-utc"}, profile.FunctionNames())
	function, found := profile.Function(RFC3339UTCName)
	require.True(t, found)
	assert.Equal(t, RFC3339UTCName, function.Name())

	// Check that every call returns an equal registry, so callers that build it separately see the same profiles.
	assert.Equal(t, registry, Builtin())
}

// TestProfileLookupIsCaseSensitive verifies that profile identifiers and function names are exact, case-sensitive
// strings. A program that selects OCG-DEFAULT-V1 or calls RFC3339-utc must not silently use ocg-default-v1 or
// rfc3339-utc.
func TestProfileLookupIsCaseSensitive(t *testing.T) {
	registry := Builtin()

	// Look up profile identifiers that differ from the built-in identifier only in case, whitespace, or emptiness.
	for _, id := range []string{
		"OCG-DEFAULT-V1",
		"Ocg-default-v1",
		"ocg-default-V1",
		" ocg-default-v1",
		"ocg-default-v1 ",
		"",
	} {
		profile, found := registry.Profile(id)
		assert.False(t, found, "profile %q must not be found", id)
		assert.Nil(t, profile)
	}

	// Look up function names that differ from rfc3339-utc only in case, whitespace, or emptiness.
	profile, found := registry.Profile(DefaultID)
	require.True(t, found)
	for _, name := range []string{
		"RFC3339-utc",
		"rfc3339-UTC",
		"Rfc3339-utc",
		"rfc3339_utc",
		"rfc3339-utc ",
		"",
		"convert_unit",
	} {
		function, found := profile.Function(name)
		assert.False(t, found, "function %q must not be found", name)
		assert.Nil(t, function)
	}
}

// TestListsAreCopies verifies that the identifier and name lists are new slices on each call. A caller that changes a
// returned list must not change the registry, the profile, or the result of a later call.
func TestListsAreCopies(t *testing.T) {
	registry := Builtin()
	profile, found := registry.Profile(DefaultID)
	require.True(t, found)

	// Overwrite and truncate the returned profile identifiers, then read them again.
	ids := registry.IDs()
	ids[0] = "changed"
	_ = append(ids[:0], "appended")
	assert.Equal(t, []string{DefaultID}, registry.IDs())

	// Overwrite the returned function names, then read them again.
	names := profile.FunctionNames()
	names[0] = "changed"
	assert.Equal(t, []string{RFC3339UTCName}, profile.FunctionNames())

	// Check that lookups still find the original entries.
	_, found = registry.Profile(DefaultID)
	assert.True(t, found)
	_, found = profile.Function(RFC3339UTCName)
	assert.True(t, found)
}

// TestNewProfile verifies that a profile indexes its functions by name and sorts its name list. It also verifies that a
// profile keeps no reference to the caller's slice, so a later change of the slice does not change the profile.
func TestNewProfile(t *testing.T) {
	// Build a profile from a caller-owned slice with names out of order.
	functions := []Function{stubFunction{name: "b"}, stubFunction{name: "a"}}
	profile, err := NewProfile("test-v1", functions...)
	require.NoError(t, err)
	assert.Equal(t, "test-v1", profile.ID())
	assert.Equal(t, []string{"a", "b"}, profile.FunctionNames())

	// Replace an element of the caller's slice and check that the profile is unchanged.
	functions[0] = stubFunction{name: "c"}
	assert.Equal(t, []string{"a", "b"}, profile.FunctionNames())
	_, found := profile.Function("c")
	assert.False(t, found)

	// Build a profile without functions, which is valid and has an empty, non-nil name list.
	empty, err := NewProfile("empty-v1")
	require.NoError(t, err)
	assert.Equal(t, []string{}, empty.FunctionNames())
}

// TestNewProfileAcceptsFunctionNames verifies that a profile accepts every function name that the function name
// grammar of the source mapping language allows, including the names of the language specification examples.
func TestNewProfileAcceptsFunctionNames(t *testing.T) {
	for _, name := range []string{"a", "rfc3339-utc", "convert_unit", "roundToInteger", "a1", "a-B", "x_1-y"} {
		// Build a profile with the single function and look it up by its exact name.
		profile, err := NewProfile("p", stubFunction{name: name})
		require.NoError(t, err, "name %q must be accepted", name)
		_, found := profile.Function(name)
		assert.True(t, found, "name %q", name)
	}
}

// TestNewProfileRejectsInvalidDefinitions verifies that a profile definition that would make a lookup impossible or
// ambiguous fails: an empty identifier, a nil function, a function name outside the function name grammar of the
// language, and a duplicate name.
func TestNewProfileRejectsInvalidDefinitions(t *testing.T) {
	tests := []struct {
		name      string
		id        string
		functions []Function
		reason    string
	}{
		{
			name:   "empty identifier",
			id:     "",
			reason: "identifier must not be empty",
		},
		{
			name:      "nil function",
			id:        "p",
			functions: []Function{nil},
			reason:    "must not be nil",
		},
		{
			name:      "empty function name",
			id:        "p",
			functions: []Function{stubFunction{}},
			reason:    "cannot call",
		},
		{
			name:      "duplicate function name",
			id:        "p",
			functions: []Function{stubFunction{name: "f"}, stubFunction{name: "f"}},
			reason:    "defined twice",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Build the profile and assert that it fails with the named reason.
			profile, err := NewProfile(tt.id, tt.functions...)
			require.Error(t, err)
			assert.Nil(t, profile)
			assert.Contains(t, err.Error(), tt.reason)
		})
	}
}

// TestNewProfileRejectsUncallableNames verifies that a profile rejects every function name outside the function name
// grammar of the source mapping language. A program could never call such a function, so the definition is a
// programming error.
func TestNewProfileRejectsUncallableNames(t *testing.T) {
	for _, name := range []string{"Rfc3339-utc", "3339-utc", "-utc", "utc-", "a--b", "a-_b", "a b", "utc\n", "größe"} {
		// Build a profile with the single function and assert that it fails without a profile.
		profile, err := NewProfile("p", stubFunction{name: name})
		require.Error(t, err, "name %q must be rejected", name)
		assert.Nil(t, profile)
		assert.Contains(t, err.Error(), "cannot call")
	}
}

// TestNewRegistry verifies that a custom registry, such as a test registry, holds exactly its own profiles and sorts
// their identifiers.
func TestNewRegistry(t *testing.T) {
	// Build a registry from two custom profiles.
	first, err := NewProfile("test-b", stubFunction{name: "f"})
	require.NoError(t, err)
	second, err := NewProfile("test-a")
	require.NoError(t, err)
	registry, err := NewRegistry(first, second)
	require.NoError(t, err)

	// Check the sorted identifiers and the lookups of the custom registry.
	assert.Equal(t, []string{"test-a", "test-b"}, registry.IDs())
	profile, found := registry.Profile("test-b")
	require.True(t, found)
	assert.Same(t, first, profile)
	_, found = registry.Profile(DefaultID)
	assert.False(t, found)

	// Build a registry without profiles, which is valid and has an empty, non-nil identifier list.
	empty, err := NewRegistry()
	require.NoError(t, err)
	assert.Equal(t, []string{}, empty.IDs())
}

// TestNewRegistryRejectsInvalidDefinitions verifies that a registry definition that would make a lookup ambiguous or
// panic fails: a nil profile and a duplicate profile identifier.
func TestNewRegistryRejectsInvalidDefinitions(t *testing.T) {
	profile, err := NewProfile("p")
	require.NoError(t, err)
	duplicate, err := NewProfile("p")
	require.NoError(t, err)

	tests := []struct {
		name     string
		profiles []*Profile
		reason   string
	}{
		{name: "nil profile", profiles: []*Profile{nil}, reason: "must not be nil"},
		{name: "duplicate identifier", profiles: []*Profile{profile, duplicate}, reason: "defined twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Build the registry and assert that it fails with the named reason.
			registry, err := NewRegistry(tt.profiles...)
			require.Error(t, err)
			assert.Nil(t, registry)
			assert.Contains(t, err.Error(), tt.reason)
		})
	}
}

// TestErrorText verifies that an *Error names the function and the problem, and that callers can detect it with
// errors.As. The engine maps every *Error to the diagnostic category function.
func TestErrorText(t *testing.T) {
	// Wrap an error, as a caller might, and find it again.
	var err error = &Error{Function: "rfc3339-utc", Message: "input is not a string"}
	wrapped := errors.Join(errors.New("context"), err)
	found, ok := errors.AsType[*Error](wrapped)
	require.True(t, ok)

	// Check the fields and the stable text.
	assert.Equal(t, "rfc3339-utc", found.Function)
	assert.Equal(t, "function rfc3339-utc: input is not a string", err.Error())
}
