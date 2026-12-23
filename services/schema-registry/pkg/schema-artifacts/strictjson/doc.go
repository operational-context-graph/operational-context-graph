// Package strictjson parses bounded RFC 7493 Internet JSON (I-JSON) documents for Schema Registry artifacts.
// It rejects duplicate object members, invalid Unicode, oversized values, and unsupported numeric ranges.
//
// Shared limits come from the parent [schemaartifacts] package.
//
// Opt-in [Options] relax these rules for callers that parse other JSON, as the parse options section describes.
//
// [Parse] consumes exactly one JSON value and retains numbers as [json.Number] rather than converting them to float64.
//
// [Object] additionally requires an object at the document root.
//
// [RejectUnknownFields] checks an object's allowed member names without enforcing required fields or value types.
//
// Callers remain responsible for format-specific metadata, canonical representation, and reference validation.
//
// This package does not canonicalize JSON or require JSON Canonicalization Scheme (JCS) input.
//
// Unicode validation rejects malformed UTF-8, unpaired surrogate escapes, and Unicode noncharacters before string
// decoding. Valid surrogate pairs and literal or escaped replacement characters retain their values. Unpaired surrogate
// escapes and noncharacters match [ErrUnicode] and [ErrMalformed]. Malformed UTF-8 matches [ErrMalformed].
// [Options] can allow noncharacters, but never unpaired surrogate escapes or malformed UTF-8.
//
// # Parse options
//
// [ParseWithOptions] and [ObjectWithOptions] take an [Options] value. Start from [DefaultOptions], which reproduces the
// Schema Registry artifact profile of [Parse] and [Object], and relax single fields. The options relax the byte, depth,
// member, entry, and string limits, which accept [NoLimit], and they can allow Unicode noncharacters and integers
// outside the binary64 safe range. The zero [Options] value is invalid and fails with [ErrInvalidOptions]. Options
// never relax the checks for empty input, a byte order mark, invalid UTF-8, lone surrogate escapes, duplicate member
// names, syntax errors, and trailing data. With [NoLimit] for the depth, the nesting limit of 10,000 levels of
// encoding/json still applies and fails with [ErrMalformed].
//
// Relaxed options are not I-JSON (RFC 7493). Callers MUST NOT use them for Schema Registry artifacts. The Schema
// Registry packages call [Parse] and [Object] only.
//
// Callers MAY classify failures with [errors.Is] and the exported error sentinels.
// Diagnostic text provides context but is not a machine-readable validation contract.
package strictjson
