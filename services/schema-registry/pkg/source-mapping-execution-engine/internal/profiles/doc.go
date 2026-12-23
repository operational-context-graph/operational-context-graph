// Package profiles holds the execution profile registry and the functions and steps that profiles provide.
//
// An execution profile is a named, immutable set of built-in [Function] values. A program selects a profile by its
// identifier, and every transformation step of the program names a function of that profile. The compiler binds each
// step once with [Function.Bind], which validates the step arguments and returns a [Step]. Evaluation calls
// [Step.Apply] only, so it never looks up a function by name.
//
// [Builtin] returns the registry of the engine. It is built from fixed definitions, it never changes after
// construction, and it contains exactly the profile [DefaultID] with the function rfc3339-utc. Profile identifiers and function
// names are compared as exact, case-sensitive strings. A change that adds, removes, or changes a function needs a new
// profile identifier.
//
// [NewProfile] and [NewRegistry] build further registries, for example a test registry with a blocking function. They
// never change [Builtin].
//
// Functions and steps are pure and stateless. They are safe for concurrent use, and they never read the clock, the
// process time zone, the locale, or other environment state. Every failure is an *[Error]. Its message is
// engine-authored and never contains the input value of a step.
package profiles
