# Schema Registry Architecture

The _Schema Registry_ exposes activated schema releases and their immutable schema artifacts through a read-only HTTP
API. It also provides reusable Go libraries for validating schema release manifests, schema artifact bytes, and
source-mapping descriptors.

The implementation has four main boundaries:

- **Runtime:** The _Schema Introspection API_ provided by the [`cmd/schema-introspection-api`](../cmd/schema-introspection-api/main.go)
  serves discovery and introspection requests.
- **Importer**: The _Schema Release Importer_ is the governed write interface of the _Schema Registry_. It accepts a
  published schema release, validates the complete release, stores its immutable data, and builds query indexes.
- **Reusable libraries:** The [`pkg/schema-artifacts`](../pkg/schema-artifacts) package implements format, integrity,
  reference, history, and compatibility checks for schema release manifests and source-mapping descriptors.
- **Persistence setup:** [`migrations`](../migrations) defines PostgreSQL tables, indexes, constraints, and the
  read-only runtime role.

Schema release import and activation is solely handled by the _Schema Release Importer_. The _Schema Introspection API_
reads pre-populated state and never imports, activates, repairs, or mutates schema releases.

## Schema Introspection API

### Component Overview

![Component Overview](diagrams/schema-introspection-api-overview.drawio.svg)

#### Commands and configuration

The [`cmd/schema-introspection-api`](../cmd/schema-introspection-api/main.go) command is the entry point for the application.
At application start, it loads the application configuration, configures structured logging, and creates a signal-aware
context. It opens the PostgreSQL database connection pool and verifies connectivity before starting the API’s HTTP
listener. It constructs the read interface to the underlying storage, both entity services for releases and schema
artifacts, and the HTTP server. Both entity services share the reader and connection pool, but each operation creates
its own transaction snapshot.

The [`internal/config/introspection`](../internal/config/introspection) package loads defaults, optional configuration values from a YAML-based static
configuration file, and environment variable overrides, in that order.
The configuration loader uses the [koanf](https://github.com/knadh/koanf) library, then validates fields and cross-field
capacity constraints with [go-playground/validator](https://github.com/go-playground/validator) and explicit checks.
Configuration bounds HTTP lifetimes, database operations, database connection pool capacity, request admission, and
shutdown. Startup logging uses a redacted configuration summary.

#### HTTP transport and representation

The [`internal/introspection/httpapi`](../internal/introspection/httpapi) package owns the [Gin](https://github.com/gin-gonic/gin)
router and the Go HTTP server. Its route groups expose these capabilities through `GET` and `HEAD` methods:

| Route family | Responsibility | Application service |
| ------------------------------------------------------ | --------------------------------------------------------------------- | --------------------------------- |
| `/v1/registry`, `/v1/releases`, `/v1/changes` | Discover releases, retrieve manifests, and compare release endpoints. | `release.Service` |
| `/v1/releases/{schemaVersion}/artifacts` | List and resolve release-selected artifacts. | `artifact.Service` |
| `/v1/artifacts/{artifactRevision}`, `/v1/resources/...` | Retrieve immutable metadata, payloads, and named resources. | `artifact.Service` |
| `/v1/artifact-kinds/{kind}/{artifactType}/history` | Inspect activated selections for a logical artifact. | `artifact.Service` |
| `/v1/releases/{schemaVersion}/resolve` | Resolve an exact release-catalog URI to a server-owned location. | `artifact.Service` |
| `/v1/releases/{schemaVersion}/schemas` | Inspect schemas, contexts, stores, packages, and candidate mappings. | `artifact.Service` |
| `/v1/releases/{schemaVersion}/source-mappings` | Inspect mapping metadata and complete mapping packages. | `artifact.Service` |
| `/healthz`, `/readyz` | Report process liveness and bounded database readiness. | Connection pool readiness checker |

The route families include their nested item and content routes.

An admission middleware rejects excess API requests without queueing for database connection pool capacity. The
middleware acts as a per-process concurrency gate, not a per-client rate limiter or authorization check. Each API
request must immediately acquire a slot from a buffered channel sized by the `admission.max_in_flight` configuration
property. The request holds that slot through database reads, response assembly, compression, and response writing.
This bounds concurrent API work instead of allowing an expanding backlog to wait for database connections. When all
slots are occupied, the middleware returns `429 Too Many Requests` with the `read-limit-exceeded` error code. While
draining, it returns `503 Service Unavailable` with the `registry-unavailable` error code. Both responses include a
`Retry-After` header when a positive retry interval is configured. Configuration keeps the admission limit within
unreserved pool capacity, leaving connections available for readiness probes. The `/healthz` and `/readyz` routes
bypass this gate so API saturation does not block probe admission. Slots are released when handling finishes, including
aborted requests.

Request validation rejects unsupported metadata, malformed paths, invalid query parameters, and unacceptable
representations before dependent reads where possible. Request handlers translate application records into public
response types from the [`pkg/api/v1`](../pkg/api/v1) package. Response builders construct server-owned links and package
documents. Response writers handle exact bytes, JSON encoding, redirects, content coding, entity tags (ETags),
conditional requests, and bodiless `HEAD` responses. They finish validation and encoding before committing success
headers. Classified errors preserve safely resolved current and selected release versions without exposing database
diagnostics.

The [`internal/pagination`](../internal/pagination) package provides stateless keyset cursors. Cursors bind continuation positions to the
resource, filters, page size, sort order, and snapshot coordinates. Schema release and history pagination retain an
activation-sequence ceiling across later activations. Cursors use unsigned Base64url-encoded JSON and do not expire.
They provide neither authorization nor cryptographic tamper detection. The implementation validates decoded fields,
request bindings, and visible snapshot coordinates before use.

#### Entity services and internal records

The [`internal/introspection/release`](../internal/introspection/release) package implements discovery, retrieval, activation-ordered listing, and
endpoint comparison for schema releases. Comparison verifies forward ancestry before comparing authoritative endpoint
manifests and artifact bytes. It derives net changes by computing diffs between release manifests, not just by
concatenating intermediate change summaries.

The [`internal/introspection/artifact`](../internal/introspection/artifact) package implements artifact, resource, history, schema, catalog, and
source-mapping read use cases. It resolves current and selected release metadata within the same snapshot as the
requested data. It assembles schema packages with bound contexts and source mapping packages with programs, schemas, and
logical store assignments. Source mapping checks preserve optional conditions and transformation order while checking
descriptors, dependencies, resources, and projected bindings. The service never evaluates source mapping programs or
conditions.

Both entity services use the callback-based `release.Reader` and `release.Snapshot` interfaces.
The `release.PostgresReader` adapts the PostgreSQL store to those interfaces without extending snapshot lifetimes.
These interfaces have no mutation methods. The services have no HTTP dependencies, although they share storage error
classifications and internal records.

The [`internal/model`](../internal/model) package defines records for release manifests, schema artifacts, byte descriptors,
relationships, catalogs, source mapping details, and projection families. These records connect persistence and
application logic without becoming the public HTTP representation.

#### PostgreSQL access and integrity verification

The [`internal/storage/postgres`](../internal/storage/postgres) package owns the [pgx](https://pkg.go.dev/github.com/jackc/pgx/v5)
database connection pool, transaction lifecycle, static parameterized queries, and projection verification.

- `pool.go` configures pooling, switches runtime connections to the read-only `schema_introspection_api` database role, and
  sets a fixed search path.
- `store.go` resolves current state, reads releases, validates activation ordering, and checks indexed lineage evidence.
- `artifacts.go` reads revisions, resources, dependencies, bindings, catalogs, and source-mapping projections.
- `projection.go` compares affected relational projections with authoritative manifests and digest-verified source
  mapping descriptors.

Relational projections represent selected release manifest and descriptor fields as queryable rows and columns alongside
the authoritative document bytes. Examples include release-to-revision selections, artifact dependencies, schema/context
bindings, catalog entries, and resolved source-mapping transformations. They are ordinary tables populated by the external
import process, not PostgreSQL views or independently authoritative documents. This separation preserves exact bytes for
digest verification and retrieval while giving discovery queries indexed access to metadata and relationships. It also
supports filtering, joins, keyset pagination, and relational constraints without deriving every lookup directly from
complete JSON documents. The tradeoff is duplicated information that can drift from its source. Projection verification
derives expected rows from authoritative documents and compares them with stored rows within the request snapshot.
The Schema Introspection API rejects disagreement rather than trusting stale metadata or silently repairing it.

The read method of the store interface ([`Store.Read`](../internal/storage/postgres/store.go)) acquires one connection
and starts a read-only, repeatable-read transaction. The snapshot resolves the current release pointer and maximum
activation sequence before running the use-case callback. Acquisition, query, statement, lock, and idle-transaction
timeouts bound database work. The acquisition deadline also bounds the transaction; queries do not restart that budget.
Callbacks must not retain snapshots or execute concurrent queries on their single transaction connection. The store
commits successful reads, rolls back failures, and releases connections before response writing starts.

Only activated releases and activated-reachable revisions are visible through runtime queries. The implementation checks
relevant projection families for missing, extra, or altered rows. Content-serving paths verify exact byte sizes and
SHA-256 content digests before returning successful representations. Inconsistent persisted state fails the operation
rather than triggering repair or partial success. Current integrity checks live in storage, entity services, and the
reusable artifact libraries.

The database access layer of the _Schema Introspection API_ uses a dedicated database role at runtime.
The `schema_introspection_api` runtime role enforces least privilege at the database boundary, independently of application
query conventions. The database migrations define it as a `NOLOGIN` role with read access to registry tables and no
write privileges. The service authenticates using a separately provisioned login that must have permission to switch to
this role. The connection pool sets this role when preparing each connection for use. PostgreSQL then checks subsequent
queries against the runtime role's privileges rather than the login's ordinary privileges. This separates credential
provisioning from application permissions and keeps migration and import privileges outside normal API operations. It
also protects against accidental writes if future code omits a read-only transaction. The role complements read-only
transactions; it does not restrict trusted administrators or prevent a compromised privileged login from switching roles.

#### Reusable artifact and schema release libraries

The [`pkg/schema-artifacts`](../pkg/schema-artifacts) contains validation logic independent of the HTTP listener and PostgreSQL connection
pool. Callers supply document bytes, selected artifacts, schema release catalogs, and trusted validated history as
needed.

| Package | Responsibility |
| ---------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| Root package | Defines shared byte, identifier, structural, and collection limits. |
| `strictjson` | Parses strict JSON and rejects duplicate keys, invalid Unicode, invalid numbers, and structural-limit violations. |
| `artifact` | Models revision metadata and verifies exact payload/resource descriptors, canonical URIs, media types, and payload formats. |
| `source-mapping` | Parses descriptors and validates schema selectors, dependencies, program references, ordered transformations, and immutable reuse. |
| `manifest` | Parses canonical release manifests and validates release closure, catalogs, bindings, history, compatibility, and declared changes. |
| `offline` | Supplies deny-by-default and exact-catalog loaders for JSON Schema and JSON Linked Data (JSON-LD). |

Schema release manifest canonicalization follows the JSON Canonicalization Scheme (JCS), defined by [RFC 8785](https://www.rfc-editor.org/info/rfc8785/).
It sorts format-defined collections without rewriting exact artifact payloads. Parsing checks representation and metadata;
full validation additionally requires selected bytes and historical context. Runtime reads use relevant parsing, integrity,
projection, and comparison operations rather than rerunning full historical acceptance validation.

Offline loaders never fall back to network, filesystem, or environment lookups for missing document references.
Source-mapping program resources remain opaque bytes throughout validation and introspection.

#### Persistent data model and migration boundary

The database migration files in the [`migrations`](../migrations/) directory define the `schema_registry` database schema
through the [Goose](https://github.com/pressly/goose) database migration tool.

| Tables | Stored responsibility |
| ---------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `releases` | Exact release manifest bytes and digests, provenance, predecessor identity, and activation sequence. |
| `registry_state` | Singleton current-release pointer. |
| `release_lineage` | Chain identity, position, and predecessor evidence for ancestry checks. |
| `artifacts`, `artifact_resources` | Revision metadata, exact payload bytes, and revision-owned resource bytes. |
| `release_artifacts` | Release selections mapping each logical kind/type to an exact revision. |
| `artifact_dependencies`, `schema_context_bindings` | Exact revision dependencies and release-scoped schema/context bindings. |
| `uri_catalog_entries`, `storage_catalog_entries` | Release-scoped URI targets and logical store assignments. |
| `source_mapping_details`, `source_mapping_transformations` | Resolved mapping inputs, engine metadata, conditions, and ordered transformation bindings. |
| `activated_revision_reachability` | Indexed evidence that a revision belongs to activated history. |

Schema release manifests and artifact descriptors provide authoritative content; relational projections support indexed
discovery and relationship queries. Foreign keys, uniqueness constraints, checks, and indexes enforce relational shape
and support lookup patterns. Read-time projection verification checks agreement beyond those structural constraints.

The runtime role has read privileges, not write privileges. Administrators remain trusted; these restrictions do not
make history immutable against privileged database changes.

Database migrations run separately with migration credentials. The _Schema Introspection API_ does not run migrations
at startup. External import and activation mechanisms own schema release population, activation evidence, and
current-pointer updates.

### Request and lifecycle interactions

A typical release-scoped read follows this sequence:

1. The HTTP layer admits the request and validates metadata, path coordinates, query parameters, and cursor bindings.
2. The handler invokes the release or artifact service with the request context.
3. The shared reader opens a new transaction snapshot and resolves current state.
4. The service validates release visibility and retrieves required artifacts, resources, and relationships through the snapshot.
5. Storage and application checks verify relevant authoritative bytes and projections before returning materialized records.
6. The transaction ends and the connection returns to the pool.
7. The HTTP layer builds the representation, applies content coding and conditional handling, and writes the response.

The diagram shows the successful read path through a request-scoped snapshot.

```mermaid
sequenceDiagram
    actor Client
    participant HTTP as HTTP layer
    participant Service as Entity service
    participant Reader as Shared reader
    participant Store as Storage layer
    participant Pool as Database connection pool
    participant DB as PostgreSQL

    Client->>HTTP: GET or HEAD with selected release
    Note over HTTP: Step 1: Admit and validate the request
    HTTP->>HTTP: Admit request and validate metadata, coordinates, query, and cursor
    Note over HTTP,Service: Step 2: Invoke the entity service
    HTTP->>Service: Process requested read
    Note over Service,DB: Step 3: Open the snapshot and resolve current state
    Service->>Reader: Request a consistent read snapshot
    Reader->>Store: Establish the read boundary
    Store->>Pool: Acquire connection within deadline
    Pool-->>Store: Connection
    Store->>DB: Start a read-only transaction with a stable snapshot
    Store->>DB: Set transaction-local timeouts and read current state
    DB-->>Store: Current release and activation ceiling
    Store->>Service: Make the snapshot available for use-case reads
    loop Required release, artifact, resource, and relationship reads
        Note over Service,DB: Step 4: Validate visibility and retrieve required records
        Service->>Store: Query snapshot
        Store->>DB: Execute parameterized reads on pinned connection
        DB-->>Store: Authoritative bytes and projected rows
        Note over Service,Store: Step 5: Verify authoritative bytes and projections
        Store->>Store: Verify relevant projections and integrity
        Store-->>Service: Verified records
    end
    Service->>Service: Apply use-case checks and materialize result
    Service-->>Store: All use-case reads and checks succeed
    Note over Store,DB: Step 6: End the transaction and release the connection
    Store->>DB: Complete the read transaction
    DB-->>Store: Transaction complete
    Store->>Pool: Release connection
    Store-->>Reader: Read succeeds
    Reader-->>Service: Read succeeds
    Service-->>HTTP: Materialized result and snapshot metadata
    Note over HTTP,Pool: Database resources are released before response writing
    Note over Client,HTTP: Step 7: Build and write the response
    HTTP->>HTTP: Build representation, encode content, and apply conditional handling
    HTTP-->>Client: Response with version metadata (no body for HEAD)
```

Clients should pin related reads to one schema version to avoid mixing releases across independent requests. The
`Schema-Version` header identifies current state from the request snapshot. The `Selected-Schema-Version` header
identifies an explicitly selected release when applicable.

Liveness checks avoid database acquisition. Readiness checks perform a bounded `SELECT 1` request to the database and
do not require an active release. The application reserves pool capacity outside API admission for readiness probes.
On termination, the server marks itself draining, refuses new API admission, disables keep-alives, and cancels request
contexts. It performs bounded HTTP shutdown and closes the shared database connection pool exactly once.

### Operational boundaries and verification

The service does not terminate inbound TLS or enforce a database transport-security policy.

Individual release manifests, payloads, and resources retain the limit defined in the serviceability profile of the
implementation. Generated aggregate responses (e.g. the source mapping package for a given source schema) have no
application-enforced byte limit. Pagination counts, admission, and timeouts bound some work but do not guarantee
bounded aggregate response memory.

The _Schema Introspection API_ has no background activation worker, external document fetcher, or program execution
engine. Logical store assignments are metadata; the registry does not connect to those stores.
