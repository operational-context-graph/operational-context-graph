package profiles

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// DefaultID is the identifier of the only built-in execution profile, ocg-default-v1. It contains exactly the function
// rfc3339-utc.
const DefaultID = "ocg-default-v1"

// Step is a transformation step whose function and arguments are bound at compilation. Evaluation calls Apply once per
// value. Implementations MUST be pure and safe for concurrent use. Apply MUST NOT change its input value and MUST
// return a new value that it does not keep a reference to.
type Step interface {
	// Apply converts value, a decoded JSON value, into a new JSON value. It returns an *[Error] when the function does
	// not accept the type or the value of the input. The error message never contains the input value.
	Apply(value any) (any, error)
}

// Function is a built-in transformation function of an execution profile. The compiler binds each transformation step
// of a program once with Bind, so evaluation never looks up functions by name. Implementations MUST be stateless and
// safe for concurrent use.
type Function interface {
	// Name returns the case-sensitive name that transformation steps use to call the function.
	Name() string

	// Bind validates args, the named arguments of one step, and returns the bound step. A nil or empty map means that
	// the step has no arguments. Bind returns an *[Error] when the arguments do not satisfy the definition of the
	// function. Bind MUST NOT keep a reference to args.
	Bind(args map[string]any) (Step, error)
}

// Error describes why a function rejects the arguments of a step at compilation or the input of a step at evaluation.
// The engine reports it with the diagnostic category function. Its message is engine-authored and never contains a
// source record value.
type Error struct {
	Function string // Function is the name of the function that failed.
	Message  string // Message describes the problem.
}

// Error returns the function name and the message.
func (e *Error) Error() string {
	return fmt.Sprintf("function %s: %s", e.Function, e.Message)
}

// functionNamePattern matches the function names that the source mapping language allows in a transformation step: a
// lowercase letter, then letters and digits, with single hyphens or underscores between them. A profile function with
// another name could never be called.
var functionNamePattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*([-_][a-zA-Z0-9]+)*$`)

// Profile is a named, immutable set of functions. Function names are unique within a profile and compared as exact,
// case-sensitive strings.
type Profile struct {
	id        string              // id is the profile identifier, such as "ocg-default-v1".
	functions map[string]Function // functions maps each function name to its function. It never changes.
}

// NewProfile returns a profile with the identifier id and the given functions. It returns an error when id is empty, a
// function is nil, a function name does not match the function name grammar of the source mapping language, or two
// functions have the same name. The profile keeps no reference to the functions slice.
func NewProfile(id string, functions ...Function) (*Profile, error) {
	// Reject an empty identifier, because programs could never select the profile.
	if id == "" {
		return nil, errors.New("profile identifier must not be empty")
	}

	// Index the functions by name and reject entries that would make a lookup ambiguous or impossible.
	byName := make(map[string]Function, len(functions))
	for i, function := range functions {
		if function == nil {
			return nil, fmt.Errorf("profile %s: function %d must not be nil", id, i)
		}
		name := function.Name()
		if !functionNamePattern.MatchString(name) {
			return nil, fmt.Errorf("profile %s: function %d has a name that programs cannot call", id, i)
		}
		if _, found := byName[name]; found {
			return nil, fmt.Errorf("profile %s: function %s is defined twice", id, name)
		}
		byName[name] = function
	}
	return &Profile{id: id, functions: byName}, nil
}

// ID returns the profile identifier.
func (p *Profile) ID() string {
	return p.id
}

// Function returns the function with the exact, case-sensitive name and reports whether the profile contains it.
func (p *Profile) Function(name string) (Function, bool) {
	function, found := p.functions[name]
	return function, found
}

// FunctionNames returns the names of all functions of the profile in ascending order. It returns a new slice on each
// call, so callers can change it without affecting the profile.
func (p *Profile) FunctionNames() []string {
	names := make([]string, 0, len(p.functions))
	for name := range p.functions {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Registry is an immutable set of execution profiles. Profile identifiers are unique within a registry and compared as
// exact, case-sensitive strings. A registry is safe for concurrent use.
type Registry struct {
	profiles map[string]*Profile // profiles maps each profile identifier to its profile. It never changes.
}

// NewRegistry returns a registry with the given profiles. It returns an error when a profile is nil or when two
// profiles have the same identifier. The registry keeps no reference to the profiles slice.
func NewRegistry(profiles ...*Profile) (*Registry, error) {
	// Index the profiles by identifier and reject entries that would make a lookup ambiguous.
	byID := make(map[string]*Profile, len(profiles))
	for i, profile := range profiles {
		if profile == nil {
			return nil, fmt.Errorf("profile %d must not be nil", i)
		}
		if _, found := byID[profile.id]; found {
			return nil, fmt.Errorf("profile %s is defined twice", profile.id)
		}
		byID[profile.id] = profile
	}
	return &Registry{profiles: byID}, nil
}

// Profile returns the profile with the exact, case-sensitive identifier id and reports whether the registry contains
// it.
func (r *Registry) Profile(id string) (*Profile, bool) {
	profile, found := r.profiles[id]
	return profile, found
}

// IDs returns the identifiers of all profiles of the registry in ascending order. It returns a new slice on each call,
// so callers can change it without affecting the registry.
func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.profiles))
	for id := range r.profiles {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Builtin returns the immutable registry of the built-in execution profiles. It contains exactly the profile
// [DefaultID]. Each call builds a new registry from the fixed definitions, so the package holds no package-level
// state, and all returned registries are equal. Callers such as a compiler call it once and keep the result.
//
// Builtin panics when the built-in definitions are inconsistent, which is a programming error that every test run
// detects.
func Builtin() *Registry {
	// Define ocg-default-v1 with its fixed set of functions. Changing this set requires a new profile identifier.
	defaultProfile, err := NewProfile(DefaultID, rfc3339UTC{})
	if err != nil {
		panic(err)
	}

	// Collect all built-in profiles into the registry.
	registry, err := NewRegistry(defaultProfile)
	if err != nil {
		panic(err)
	}
	return registry
}
