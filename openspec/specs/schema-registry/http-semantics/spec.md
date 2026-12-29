# schema-registry/http-semantics Specification

## Purpose

Define the common HTTP behavior that keeps all Schema Introspection API responses version-aware, cache-safe, negotiable, and consistently diagnosable.

## Requirements

### Requirement: Read-only versioned HTTP interface
The API MUST expose every version 1 resource under `/v1` through `GET` and `HEAD`. It MUST NOT expose mutation methods, publication operations, or mutable release-scoped aliases. A breaking HTTP contract change MUST use a new major path such as `/v2`.

#### Scenario: GET retrieves a resource
- **WHEN** a client sends `GET` to a defined `/v1` resource
- **THEN** the API returns the selected representation and its HTTP metadata

#### Scenario: HEAD mirrors GET metadata
- **WHEN** a client sends `HEAD` to a defined `/v1` resource
- **THEN** the API returns the status and headers that `GET` would return after the same negotiation
- **AND** the response contains no body

#### Scenario: Unsupported method
- **WHEN** a client sends a mutation method to a read-only `/v1` resource
- **THEN** the API rejects the method without changing registry state

#### Scenario: Breaking contract evolves
- **WHEN** the service introduces a breaking path, representation, or semantic change
- **THEN** it exposes that change under a new major path and preserves `/v1` behavior

### Requirement: Read-only component behavior
Request handling MUST NOT insert, update, delete, repair, migrate, or otherwise mutate registry data. Pagination and response generation MUST NOT require API-owned database state.

#### Scenario: Successful request
- **WHEN** a client completes any `GET` or `HEAD` request
- **THEN** registry data and the current-release pointer remain unchanged

#### Scenario: Inconsistent state is detected
- **WHEN** request handling detects corrupt or conflicting persisted data
- **THEN** it returns `inconsistent-registry-state` without repairing storage

#### Scenario: Concurrent requests
- **WHEN** concurrent requests negotiate responses and cursors
- **THEN** they do not create shared database state or mutate registry records

### Requirement: Current and selected schema version headers
After admission, the API MUST evaluate the current-release pointer once per request. It MUST use that value for `Schema-Version` and current data. Release-scoped responses MUST use `Selected-Schema-Version`; generated JSON MUST also use top-level `schemaVersion`. A pre-database overload rejection omits both version headers.

#### Scenario: Current resource identifies one snapshot
- **WHEN** a request reads current registry state while another process activates a release concurrently
- **THEN** the response body and `Schema-Version` use one current-release pointer value
- **AND** the response does not combine both releases

#### Scenario: Historical resource identifies both versions
- **WHEN** a client requests an activated historical release while a newer release is current
- **THEN** `Schema-Version` identifies the current release
- **AND** `Selected-Schema-Version` and the body identify the requested historical release

#### Scenario: No active release
- **WHEN** PostgreSQL contains no active release
- **THEN** the API returns `503 Service Unavailable` with code `no-active-release`
- **AND** it omits `Schema-Version`

#### Scenario: Release resolution fails
- **WHEN** a release-scoped request names an unknown schema version
- **THEN** the API returns `404 Not Found` without `Selected-Schema-Version`
- **AND** it includes `Schema-Version` when a current release exists

#### Scenario: Release resolves before another error
- **WHEN** the requested release resolves but later request processing fails
- **THEN** the error includes `Selected-Schema-Version` for that release

#### Scenario: Malformed release version
- **WHEN** a release-scoped path contains a malformed schema version
- **THEN** the error omits `Selected-Schema-Version` because no release resolved

#### Scenario: Request is rejected before database admission
- **WHEN** the mandatory in-flight limit is exhausted
- **THEN** the `429` response omits `Schema-Version` and `Selected-Schema-Version`

### Requirement: Request-wide consistent read view
Every registry-dependent request MUST use one consistent PostgreSQL view for the current pointer and all rows contributing to its body, headers, links, integrity checks, and error decision.

#### Scenario: Activation occurs during a compound read
- **WHEN** another transaction activates a release while one request loads several related records
- **THEN** the request returns data from one snapshot and does not combine pre-activation and post-activation state

#### Scenario: Collection and headers are evaluated
- **WHEN** a request loads current-version headers and collection items
- **THEN** both are derived from the same consistent read view

#### Scenario: Consistent view cannot be established
- **WHEN** PostgreSQL cannot provide one consistent view before the request deadline
- **THEN** the API returns `503 Service Unavailable` with code `registry-unavailable`

### Requirement: Media type negotiation
API-generated JSON and structured errors MUST use `application/json`. Exact manifests, payloads, and resources MUST retain their declared media types. The API MUST return `406 Not Acceptable` when `Accept` excludes every available representation.

#### Scenario: Generated JSON is acceptable
- **WHEN** a client accepts `application/json` or a compatible wildcard for a generated JSON resource
- **THEN** the API returns `Content-Type: application/json`

#### Scenario: Exact bytes retain their type
- **WHEN** a client retrieves an exact artifact payload with an acceptable declared media type
- **THEN** the API returns the stored media type without transcoding the bytes

#### Scenario: No acceptable representation
- **WHEN** `Accept` excludes the resource media type
- **THEN** the API returns `406 Not Acceptable` with code `not-acceptable`

### Requirement: Bounded request metadata
The request target MUST NOT exceed 16384 bytes. One header field or the decoded `uri` or `cursor` value MUST NOT exceed 8192 bytes. All request headers together MUST NOT exceed 32768 bytes. Path identifiers MUST satisfy their 255-byte format limits. `GET` and `HEAD` MUST reject request bodies and request content coding.

#### Scenario: Request metadata is within limits
- **WHEN** a request equals every applicable metadata limit and is otherwise valid
- **THEN** request processing continues

#### Scenario: Request metadata exceeds a limit
- **WHEN** the target, a header, all headers, a decoded query value, or a path identifier exceeds its limit
- **THEN** the API returns `400 Bad Request` with code `invalid-request`

#### Scenario: Read request contains a body
- **WHEN** `GET` or `HEAD` has a non-empty body or transfer coding
- **THEN** the API returns `400 Bad Request` with code `invalid-request` without reading or decompressing the body

#### Scenario: Read request declares content coding
- **WHEN** `GET` or `HEAD` declares a `Content-Encoding` other than absent or `identity`
- **THEN** the API returns `400 Bad Request` with code `invalid-request`

### Requirement: Generated JSON conventions
API-generated JSON MUST satisfy RFC 7493 I-JSON and use camelCase member names. Clients MUST ignore unknown members and MUST treat unknown enum values as unsupported rather than assigning known semantics.

#### Scenario: Valid generated representation
- **WHEN** the API returns generated JSON
- **THEN** every value satisfies I-JSON and every format-defined member uses camelCase

#### Scenario: Client encounters an unknown member
- **WHEN** a later compatible representation adds an unknown member
- **THEN** a version 1 client ignores that member while processing known fields

#### Scenario: Client encounters an unknown enum
- **WHEN** a representation contains an enum value the client does not implement
- **THEN** the client treats that value as unsupported and does not map it to a known value

#### Scenario: Generated value cannot satisfy I-JSON
- **WHEN** stored data cannot be represented as I-JSON without changing its value
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`

### Requirement: Identity and gzip content coding
Representations with bodies MUST support `identity` and deterministic RFC 1952 `gzip` according to quality values. Decompression MUST reproduce identity bytes. Gzip work, including `HEAD`, MUST remain within mandatory request admission and representation limits. Descriptor sizes and digests describe uncompressed bytes. Negotiated resources MUST send `Vary`; bodyless responses use no coding.

#### Scenario: Gzip is selected
- **WHEN** a client allows gzip and the server selects it
- **THEN** the response includes `Content-Encoding: gzip` and `Vary: Accept-Encoding`
- **AND** decompression yields the identity representation bytes

#### Scenario: Identity is selected
- **WHEN** quality values prefer identity
- **THEN** the response omits `Content-Encoding`
- **AND** it includes `Vary: Accept-Encoding`

#### Scenario: No supported coding
- **WHEN** a client assigns zero quality to both identity and gzip
- **THEN** the API returns `406 Not Acceptable` with code `not-acceptable`

#### Scenario: HEAD negotiates gzip
- **WHEN** a `HEAD` request selects gzip
- **THEN** the response includes the gzip representation headers and entity tag
- **AND** it contains no gzip stream

#### Scenario: Gzip content length is present
- **WHEN** a gzip response includes `Content-Length`
- **THEN** that length equals the compressed response body size rather than the descriptor size

#### Scenario: Coding negotiation has no acceptable result
- **WHEN** both identity and gzip have quality zero
- **THEN** the API returns a bodyless `406 Not Acceptable` because no acceptable coding exists for an error body

#### Scenario: Gzip HEAD consumes bounded work
- **WHEN** `HEAD` selects gzip
- **THEN** compression and entity-tag generation use the same bounded admission as the corresponding `GET`

### Requirement: Validators and conditional requests
Every successful `GET` or `HEAD` response MUST include an opaque `ETag` for the complete selected representation. Every resource MUST evaluate `If-None-Match`. Identity and gzip strong tags MUST differ and identify their exact representation bytes.

#### Scenario: Representation changed
- **WHEN** `If-None-Match` does not match the selected representation
- **THEN** the API returns the normal success status, representation metadata, and current `ETag`

#### Scenario: Representation is unchanged
- **WHEN** `If-None-Match` matches the selected representation
- **THEN** the API returns `304 Not Modified` without a body
- **AND** it includes the matched `ETag`, `Schema-Version`, `Cache-Control: no-cache`, and applicable selected-version and vary headers

#### Scenario: Current version advances but immutable bytes do not
- **WHEN** a historical byte resource remains unchanged after another release becomes current
- **THEN** its entity tag continues to validate that representation
- **AND** a resulting `304` carries the new current `Schema-Version`

#### Scenario: Concurrent identical requests
- **WHEN** concurrent callers request the same representation and coding from the same database snapshot
- **THEN** they receive equivalent bytes and the same entity tag
- **AND** request handling does not mutate shared state

#### Scenario: Exact identity bytes are selected
- **WHEN** the API returns an exact manifest, payload, or resource with identity coding
- **THEN** its strong entity tag uses the quoted stored content digest when possible

#### Scenario: Generated JSON is selected
- **WHEN** the API returns generated JSON
- **THEN** its entity tag identifies the deterministic identity JSON bytes rather than a schema version or artifact revision alone

### Requirement: Cache revalidation policy
Every response MUST include `Cache-Control: no-cache`. Clients MAY store responses but MUST revalidate them before reuse. Responses produced after current-state evaluation include `Schema-Version` when a release is active. Pre-database overload responses omit version headers.

#### Scenario: Successful response is revalidated
- **WHEN** the API returns a successful response after a release is active
- **THEN** it includes `Cache-Control: no-cache`

#### Scenario: Error response is revalidated
- **WHEN** the API returns an error while a current release exists
- **THEN** it includes `Cache-Control: no-cache` and `Schema-Version`

#### Scenario: Pre-database overload is revalidated
- **WHEN** admission rejects a request before current-state evaluation
- **THEN** the response includes `Cache-Control: no-cache` and omits version headers

#### Scenario: Service has no active release
- **WHEN** the API returns `no-active-release`
- **THEN** it includes `Cache-Control: no-cache`
- **AND** it does not invent a schema version or entity tag

### Requirement: Cursor pagination and query validation
Releases, release artifacts, release schemas, release source mappings, logical artifact history, and both source-schema mapping collections MUST use cursor pagination. `limit` MUST range from 1 through 1000 with default 100. Context relationships MUST NOT paginate. Cursors MUST bind resource, source schema when present, filters, limit, order, and snapshot. Decoded state MUST match the effective request.

#### Scenario: Default page
- **WHEN** a client omits `limit` and `cursor`
- **THEN** the API returns at most 100 ordered items
- **AND** `nextCursor` is null exactly when no later item exists

#### Scenario: Capacity-one page
- **WHEN** a client requests `limit=1` from a collection containing multiple items
- **THEN** the API returns one item and an opaque `nextCursor`

#### Scenario: Maximum page
- **WHEN** a client requests `limit=1000`
- **THEN** the API returns at most 1000 ordered items

#### Scenario: Zero or overflow limit
- **WHEN** a client requests `limit=0`, a negative value, a non-integer, or a value above 1000
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Empty collection
- **WHEN** no item matches a valid collection query
- **THEN** the API returns `200 OK` with an empty `items` array and null `nextCursor`

#### Scenario: Cursor parameters change
- **WHEN** a client reuses a cursor with a different resource, limit, filter, or sort order
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Immutable collection cursor retains its release
- **WHEN** a client resumes a release-scoped cursor after newer releases activate
- **THEN** the cursor returns the next page from its original immutable release

#### Scenario: Cursor exceeds its size limit
- **WHEN** the decoded or encoded cursor exceeds 8192 bytes
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Cursor reaches its size limit
- **WHEN** a valid encoded cursor contains exactly 8192 bytes and its decoded state fits within 8192 bytes
- **THEN** size validation accepts the cursor

#### Scenario: Repeated first page is deterministic
- **WHEN** callers request the same first page from the same snapshot at different times
- **THEN** equivalent next cursors and generated representation bytes produce the same entity tag

#### Scenario: Concurrent mutable pagination
- **WHEN** releases activate while a client traverses a mutable history collection
- **THEN** every page from that cursor observes the snapshot selected by its first page

#### Scenario: Unknown query parameter
- **WHEN** a request contains a query parameter not defined for that resource
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

#### Scenario: Context relationship is requested
- **WHEN** a client requests the contexts bound to one selected schema revision
- **THEN** the API returns the complete ordered context set without `limit`, `cursor`, or `nextCursor`

#### Scenario: Nested metadata and package collections paginate
- **WHEN** a client requests `/schemas/{artifactType}/source-mappings` or `/schemas/{artifactType}/source-mappings/packages` within a release
- **THEN** both resources accept `limit`, `cursor`, and their exact `sourceMappingArtifactType` filter
- **AND** zero, one, or several matches retain the common collection envelope

#### Scenario: Cursor crosses nested collection boundaries
- **WHEN** a cursor is reused with another source schema, selected release, mapping filter, or metadata-versus-package collection
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Direct mapping resource receives collection parameters
- **WHEN** a direct mapping metadata or package request supplies `limit`, `cursor`, or `sourceMappingArtifactType`
- **THEN** the API returns `400 Bad Request` with code `invalid-query-parameter`

### Requirement: Unsigned non-expiring cursor tokens
Cursors MUST use opaque, unsigned Base64url-encoded tokens without padding. Clients MUST pass returned tokens unchanged. The API MUST NOT require cursor signing keys or expiry settings. Cursors MUST NOT expire with elapsed time. Decoded state MUST pass structural, value, parameter, and activated-snapshot validation. Tokens MUST NOT bypass visibility or service limits. Cryptographic tamper detection is a non-goal.

#### Scenario: Unsigned continuation token
- **WHEN** a client resumes pagination with a valid unsigned token returned by the API
- **THEN** the API returns the next page without requiring a signature

#### Scenario: No signing or expiry configuration
- **WHEN** otherwise valid service configuration contains no cursor signing keys or expiry settings
- **THEN** the service starts and can issue and consume pagination cursors

#### Scenario: Immutable cursor remains usable after elapsed time
- **WHEN** a client resumes a valid release-scoped cursor after arbitrary elapsed time
- **THEN** the API continues from its original immutable release without a time-based expiration error

#### Scenario: Mutable cursor remains usable after elapsed time
- **WHEN** a client resumes a valid releases or logical-history cursor after arbitrary elapsed time and later activations
- **THEN** the API continues from its original activation snapshot without a time-based expiration error

#### Scenario: Cursor encoding or structure is invalid
- **WHEN** a cursor is empty, malformed Base64url, malformed JSON, null, or a non-object value
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Cursor fields are invalid
- **WHEN** decoded state has missing, unknown, duplicate, invalid-type, or invalid-value fields
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Cursor version is unsupported
- **WHEN** a cursor declares an unsupported format version
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Cursor snapshot coordinates are invalid
- **WHEN** cursor coordinates name unavailable or inactive data, a future activation sequence, or conflicting version and sequence values
- **THEN** the API returns `400 Bad Request` with code `invalid-cursor`

#### Scenario: Caller constructs valid cursor state
- **WHEN** a caller re-encodes modified cursor state that passes every structural, value, parameter, and snapshot check
- **THEN** the API processes that state under the same visibility and service limits as server-issued state
- **AND** it does not authenticate the token's origin or require a signature

### Requirement: Collection response envelope
Every paginated generated JSON collection MUST contain top-level `schemaVersion`, `items`, `nextCursor`, and `links.self`. `nextCursor` MUST be null exactly when no later item exists.

#### Scenario: Release-scoped collection page
- **WHEN** a release-scoped collection returns one page
- **THEN** `schemaVersion` identifies the selected release and `links.self` identifies the effective request

#### Scenario: Mutable collection page
- **WHEN** releases or logical history return one page
- **THEN** `schemaVersion` identifies the current release from the collection's first-page snapshot

#### Scenario: Final page
- **WHEN** no item follows the returned page
- **THEN** `nextCursor` is null

#### Scenario: Filter matches one mapping or package
- **WHEN** a source-schema mapping collection's filter matches exactly one candidate
- **THEN** the response still contains `schemaVersion`, `items`, `nextCursor`, and collection `links.self`
- **AND** the direct endpoint returns the same item without that collection envelope

### Requirement: Link semantics
Links MUST be URI references. Clients MUST resolve relative links against the containing response URI and follow supplied links instead of constructing paths from identifiers.

#### Scenario: Relative link is returned
- **WHEN** a representation contains a relative link
- **THEN** the client can resolve it against that representation's URI

#### Scenario: Relationship path changes compatibly
- **WHEN** a later compatible implementation changes a linked route without changing resource semantics
- **THEN** clients following links continue to navigate without path construction

#### Scenario: Immutable descriptor is returned
- **WHEN** revision metadata contains links
- **THEN** every link is independent of mutable current-release state

### Requirement: Complete response before success commitment
Generated representations MUST finish assembly before success headers are committed. Exact bytes MUST pass size and digest checks first. Dependency, timeout, integrity, or serialization failures MUST return one error response and never a partial success representation.

#### Scenario: Compound query fails
- **WHEN** one dependency query fails while a generated representation is assembled
- **THEN** the API returns one structured error and no partial success body

#### Scenario: Later package in a page fails
- **WHEN** an earlier package assembles successfully but a later package has a failed program, schema, or storage lookup
- **THEN** the API returns one classified error before success commitment and no partial collection page

#### Scenario: Exact bytes fail integrity validation
- **WHEN** stored bytes do not match their descriptor
- **THEN** the API returns `inconsistent-registry-state` before committing success headers

#### Scenario: Serialization fails
- **WHEN** generated JSON cannot be serialized as its required I-JSON representation
- **THEN** the API returns one structured error rather than a truncated success body

#### Scenario: Client disconnects after validation
- **WHEN** the client disconnects after successful validation and response commitment
- **THEN** the service may terminate transport without changing registry state

### Requirement: Structured failures and dependency errors
Application errors MUST use an `application/json` `error` object with stable `code` and `message` members and optional `target` and `details`. The API MUST map invalid input, missing data, unavailable storage, inconsistent data, and unexpected failures to defined statuses without exposing sensitive internals.

#### Scenario: Invalid path value
- **WHEN** a path value is empty after decoding, malformed, or outside its required lexical form
- **THEN** the API returns `400 Bad Request` with the most specific defined code

#### Scenario: PostgreSQL is unavailable
- **WHEN** the API cannot establish a consistent read because PostgreSQL is unavailable or times out
- **THEN** it returns `503 Service Unavailable` with code `registry-unavailable`
- **AND** it includes `Retry-After` when a retry interval is known

#### Scenario: Stored invariant is broken
- **WHEN** an activated release lacks data required to build a valid response
- **THEN** the API returns `500 Internal Server Error` with code `inconsistent-registry-state`
- **AND** it does not return a partial success body

#### Scenario: Unexpected failure
- **WHEN** request processing fails for an unclassified reason
- **THEN** the API returns `500 Internal Server Error` with code `internal-error`
- **AND** the response does not expose SQL, credentials, stack traces, or stored content unrelated to the request

#### Scenario: Nested validation errors
- **WHEN** one request has several related validation failures
- **THEN** the error MAY include `details` entries that each contain `code` and `message`

#### Scenario: Error message contains variable request data
- **WHEN** an error needs to identify a request-specific path or field
- **THEN** variable values appear in `target`, `details`, or logs while `message` remains stable except for localization

#### Scenario: Unknown future error code
- **WHEN** a client receives an error code added without a new API major version
- **THEN** it handles the error through the HTTP status and common error members

### Requirement: Error recovery semantics
The API MUST define recovery by error code. Invalid unchanged requests and missing selections MUST remain unsuccessful; retryable state and negotiation errors MUST identify the change needed for a later attempt.

#### Scenario: Invalid cursor
- **WHEN** the API returns `invalid-cursor`
- **THEN** restarting the collection without that cursor can succeed

#### Scenario: Representation is unacceptable
- **WHEN** the API returns `not-acceptable`
- **THEN** retrying with a supported media type and content coding can succeed

#### Scenario: Release or logical artifact is not yet active
- **WHEN** the API returns `release-not-found` or `logical-artifact-not-found` for content that may activate later
- **THEN** retrying after a future activation can succeed

#### Scenario: Service state failure
- **WHEN** the API returns `inconsistent-registry-state`, `internal-error`, `no-active-release`, or `registry-unavailable`
- **THEN** retrying can succeed only after repair, service recovery, activation, or restored consistent storage respectively

#### Scenario: Temporary service retry interval is known
- **WHEN** a temporary `503 Service Unavailable` response has a known retry interval
- **THEN** the response includes `Retry-After`

#### Scenario: Permanent request error
- **WHEN** the API returns another defined `400` or selection-specific `404`
- **THEN** retrying the unchanged request does not succeed

### Requirement: Mandatory pre-database in-flight limit
Service configuration MUST define a positive process-wide maximum for concurrent `/v1` requests. Admission MUST occur before pool acquisition, current-state evaluation, parsing, or compression. An over-limit request MUST return `429` without PostgreSQL access. Admitted work MUST leave configured pool capacity reserved for probes.

#### Scenario: Limit is omitted or zero
- **WHEN** the configured maximum is omitted or zero
- **THEN** configuration validation fails before startup

#### Scenario: Capacity one is available
- **WHEN** the limit is one and no `/v1` request is in flight
- **THEN** one request enters processing

#### Scenario: Capacity one is exhausted
- **WHEN** the limit is one and a second `/v1` request arrives concurrently
- **THEN** the second request receives `429 Too Many Requests` with code `read-limit-exceeded` and `Cache-Control: no-cache`
- **AND** it does not acquire a PostgreSQL connection or evaluate current state

#### Scenario: No release is active while capacity is exhausted
- **WHEN** no release is active and the request limit has no available slot
- **THEN** pre-database admission takes precedence and returns `429 Too Many Requests`

#### Scenario: Capacity becomes available
- **WHEN** an admitted request completes or is cancelled
- **THEN** its slot is released for another request

#### Scenario: Retry interval is configured
- **WHEN** a read-limit rejection has a known retry interval
- **THEN** the response includes `Retry-After`

#### Scenario: Probe capacity remains reserved
- **WHEN** admitted `/v1` requests reach their configured maximum
- **THEN** they cannot consume the PostgreSQL capacity reserved for readiness

### Requirement: Operational health resources
`GET` and `HEAD` on `/healthz` and `/readyz` MUST provide operational liveness and readiness outside `/v1`. These probes MUST NOT require an active schema release and MUST NOT mutate registry data.

#### Scenario: Process is live
- **WHEN** the process can serve HTTP
- **THEN** `/healthz` returns `200 OK`

#### Scenario: PostgreSQL is ready
- **WHEN** a bounded PostgreSQL query succeeds
- **THEN** `/readyz` returns `200 OK`, including when no release is active

#### Scenario: PostgreSQL is unavailable
- **WHEN** the readiness query fails or times out
- **THEN** `/readyz` returns `503 Service Unavailable`

#### Scenario: Probe uses HEAD
- **WHEN** an orchestrator sends `HEAD` to either probe
- **THEN** it receives the corresponding `GET` status and headers without a body

#### Scenario: Process is draining
- **WHEN** graceful shutdown begins
- **THEN** `/readyz` returns `503 Service Unavailable` before new `/v1` work is refused and outstanding work drains

#### Scenario: API pool capacity is exhausted
- **WHEN** admitted API requests consume all non-reserved PostgreSQL capacity
- **THEN** `/readyz` still performs its bounded query through reserved capacity

### Requirement: User-controlled database SSL configuration
The service MUST preserve user-supplied database URL Secure Sockets Layer (SSL) parameters without TLS policy checks or overrides. This applies to every service-owned database connection. Encryption, peer verification, SSL-mode restrictions, and minimum TLS versions MUST NOT be service requirements. Omitted settings MUST retain driver defaults. Driver configuration and connection failures MUST retain normal error handling. Secure TLS validation and enforcement are service-level non-goals.

#### Scenario: User selects an SSL mode
- **WHEN** a valid database URL selects a driver-supported SSL mode
- **THEN** service configuration accepts the URL without evaluating the mode's security properties
- **AND** this includes `disable`, `allow`, `prefer`, `require`, `verify-ca`, and `verify-full`

#### Scenario: SSL parameters are omitted
- **WHEN** a valid database URL contains no SSL parameters
- **THEN** the service accepts the URL and retains driver defaults without imposing TLS requirements

#### Scenario: User configures certificate and protocol options
- **WHEN** a database URL contains driver-supported certificate paths, SSL negotiation options, or protocol-version bounds
- **THEN** the service preserves those settings without requiring stronger verification or a higher minimum TLS version

#### Scenario: User permits plaintext
- **WHEN** the URL selects `sslmode=disable` and the database accepts the connection
- **THEN** startup, readiness, and request connections succeed without a service-level TLS rejection

#### Scenario: Driver permits TLS below version 1.3
- **WHEN** the user configuration and driver permit TLS 1.2 and the database supports only TLS 1.2
- **THEN** the service does not prevent connection establishment by imposing TLS 1.3

#### Scenario: Driver selects a configured fallback
- **WHEN** the driver uses fallback transport behavior permitted by the database URL
- **THEN** the service preserves that behavior without forcing encrypted or verified transport

#### Scenario: User requests peer verification
- **WHEN** the URL requests peer verification and the database certificate fails that verification
- **THEN** the driver failure follows normal connection error handling
- **AND** the service does not disable the requested verification

#### Scenario: Driver cannot parse or load SSL configuration
- **WHEN** the driver rejects an SSL parameter or cannot load a requested certificate file
- **THEN** startup reports the normal configuration or connection failure without suppressing the driver error
- **AND** the service does not replace it with a secure-TLS policy rejection

#### Scenario: Connection fails or times out
- **WHEN** the configured database connection fails or exceeds its deadline
- **THEN** normal startup, readiness, or request failure handling applies with resource cleanup
- **AND** registry-dependent request failures retain `registry-unavailable` behavior

#### Scenario: Concurrent connections and reconnections
- **WHEN** concurrent requests acquire database connections or the pool replaces a failed connection
- **THEN** every connection retains driver-controlled SSL behavior from the configured URL
- **AND** connections do not introduce shared mutable TLS policy
