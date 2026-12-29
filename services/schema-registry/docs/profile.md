# Schema Registry Profile

The [Schema Release Manifest Specification](specifications/schema-release-manifest-v0.1.0.md) and the
[Source Mapping Descriptor Specification](specifications/source-mapping-descriptor-v0.1.0.md) define the general format
specifications for schema release manifests and source mapping descriptors, respectively. The _Schema Registry_
implementation accepts a bounded subset of these general formats. This bounded subset is referred to as the
_acceptance profile_ of the _Schema Registry_ and defined by this document.

Schema release publishers MUST satisfy the specifications and the additional constraints below.

## JSON processing

| Value | Registry maximum |
| --- | --- |
| Exact release manifest, payload, or additional resource size | 16 MiB |
| JSON value depth, starting at zero for the root | 64 |
| Members in each JSON object | 256 |
| Entries in each JSON array or format-defined collection | 10000 |
| Each decoded JSON string or object member name | 1 MiB |
| Logical type, revision, resource name, role, or media type | 255 UTF-8 bytes |
| Source mapping descriptor `engine.language` or `engine.executionProfile` | 255 UTF-8 bytes |
| Document Uniform Resource Identifier (URI) or Internationalized Resource Identifier (IRI) | 8192 UTF-8 bytes |

The general release manifest format permits descriptor sizes up to 9007199254740991 bytes. This implementation limits
declared sizes and actual uncompressed bytes to 16 MiB per representation. The limit is not a combined release-size
limit.

JSON limits cover release manifests, descriptors, schema payloads, context payloads, and supporting JSON resources.
They also cover extension values in release manifests and transformation program arrays in source mapping descriptors.
Opaque source mapping program resources receive byte limits, not JSON structural limits, even when their media type
denotes JSON. Other non-JSON resources also remain opaque.

All limits are inclusive. One mebibyte (MiB) equals 1048576 bytes.

## Identifiers

### Canonical artifact URIs

The schema release manifest specification does not prescribe the _Schema Registry_ origin or route.

Every artifact `canonicalUri` MUST use the supplied registry origin's scheme and host, including any explicit port. Its
path MUST equal `/v1/resources/{kind}/{artifactType}/{artifactRevision}`. Alternative percent-encoded spellings and
trailing slashes are invalid.

For example, origin `https://schemas.example.org` and schema `device` revision `rev1` require:

```text
https://schemas.example.org/v1/resources/schema/device/rev1
```

### Resource names and bundle paths

Resource names MUST contain only [RFC 3986](https://www.rfc-editor.org/info/rfc3986/) unreserved characters. They MUST
NOT equal `.` or `..`. The same rules apply to source mapping descriptor `programRef` values. Names identify exact owned
resources; they are not paths or relative URI references. The registry compares them without path normalization.

Bundle paths MUST NOT contain backslashes, in addition to the release manifest specification's path restrictions.
Schema release manifest validation checks paths lexically; it does not open files or check symbolic links.
