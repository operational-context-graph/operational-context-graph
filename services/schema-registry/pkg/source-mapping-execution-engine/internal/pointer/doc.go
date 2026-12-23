// Package pointer parses the target pointers of transformation rules and constructs canonical records from them.
//
// A target is an RFC 6901 JSON Pointer with at least one reference token, and the source mapping language requires
// every token to be non-empty. [Parse] checks the text once at compilation and returns an immutable [Target] that
// holds the decoded tokens and marks each token that is a canonical array index. Syntax checking and token decoding
// use [encoding/json/jsontext.Pointer] from the standard library. In Go 1.27, that package depends on the jsonv2
// experiment, which is enabled by default, so a build with GOEXPERIMENT=nojsonv2 fails.
//
// [Target.Assign] assigns a value at the target in a record during evaluation. It creates missing intermediate
// objects and arrays, appends to an array at the index equal to its length, and never replaces a scalar or null with
// a container. The token "-" has no special meaning. Assign leaves the record unchanged when it fails.
//
// A [Target] is safe for concurrent use. Each evaluation call owns the record that it passes to [Target.Assign].
//
// [AppendToken] builds JSON Pointers token by token. All engine packages use it, so program locations, source
// locations, and lineage escape reference tokens the same way.
package pointer
