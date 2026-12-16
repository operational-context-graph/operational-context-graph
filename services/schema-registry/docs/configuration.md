# Application Configuration

## Schema Introspection API

The application loads default values, then an optional YAML configuration file, then environment variable overrides.
The `OCG_SCHEMA_INTROSPECTION_CONFIG_FILE` environment variable selects the configuration file.

All configuration values without a default must be provided through a static configuration file or environment variables.

| API Server | Type | Default |
| --- | --- | --- |
| `server.host` <br> The HTTP server host. A non-emptu value is required. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__HOST` | string | `0.0.0.0` |
| `server.port` <br> The HTTP server port. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__PORT` | int | `8081` |
| `server.max_request_target_bytes` <br> The maximum request target size in bytes. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__MAX_REQUEST_TARGET_BYTES` | int | `16384` |
| `server.max_header_field_bytes` <br> The maximum decoded header name and value pair size in bytes. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__MAX_HEADER_FIELD_BYTES` | int | `8192` |
| `server.max_header_bytes` <br> The maximum aggregate decoded header size in bytes, counting each repeated name and value pair. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__MAX_HEADER_BYTES` | int | `32768` |
| `server.max_query_value_bytes` <br> The maximum decoded query parameter value size in bytes. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__MAX_QUERY_VALUE_BYTES` | int | `8192` |
| `server.read_header_timeout` <br> The limit for the time the HTTP server spends reading request headers. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__READ_HEADER_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `10s` |
| `server.read_timeout` <br> The limit for the time the HTTP server spends reading an entire request, including its body. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__READ_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `15s` |
| `server.write_timeout` <br> The limit for the time the HTTP server spends writing a response. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__WRITE_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `30s` |
| `server.idle_timeout` <br> The limit for the time the HTTP server waits for the next request on a keep-alive connection. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__IDLE_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `60s` |
| `server.shutdown_timeout` <br> The limit for the time the HTTP server waits for connections to close during graceful shutdown. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_SERVER__SHUTDOWN_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `30s` |

| Database | Type | Default |
| --- | --- | --- |
| `database.url` <br> The [PostgreSQL connection URI](https://www.postgresql.org/docs/18/libpq-connect.html#LIBPQ-CONNSTRING-URIS) for the database. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__URL` | string | |
| `database.pool_min_connections` <br> The minimum number of connections the database pool maintains. The value must not exceed `database.pool_max_connections`. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__POOL_MIN_CONNECTIONS` | int32 | `0` |
| `database.pool_max_connections` <br> The maximum number of connections the database pool allows. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__POOL_MAX_CONNECTIONS` | int32 | `8` |
| `database.reserved_connections` <br> The number of database connections kept available for readiness probes when API requests reach the admission limit. The value must be at least `1` and less than `database.pool_max_connections`. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__RESERVED_CONNECTIONS` | int32 | `1` |
| `database.acquire_timeout` <br> The limit for the time spent acquiring a database connection and completing its read transaction. Acquiring the connection uses part of this shared time budget. The value also limits database initialization at startup. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__ACQUIRE_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `5s` |
| `database.query_timeout` <br> The limit for the time spent completing a database read transaction after acquiring a connection. The remaining acquisition time budget can shorten this limit. The value also limits readiness probes and transaction rollback. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__QUERY_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `5s` |
| `database.statement_timeout` <br> The limit for the time PostgreSQL spends executing a single statement in a read transaction. The query time budget can shorten this limit. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__STATEMENT_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `5s` |
| `database.lock_timeout` <br> The limit for the time PostgreSQL waits to acquire each lock in a read transaction. The query time budget can shorten this limit. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__LOCK_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `1s` |
| `database.idle_in_transaction_timeout` <br> The limit for the time a database session waits for the next statement within an open read transaction. The query time budget can shorten this limit. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_DATABASE__IDLE_IN_TRANSACTION_TIMEOUT` | [Duration](https://pkg.go.dev/time#Duration) | `5s` |


The database connection URL `database.url` must include a host and username, and use the `postgres` or `postgresql` scheme.
The database login MUST be a member of the `schema_introspection_api` role.

| Admission | Type | Default |
| --- | --- | --- |
| `admission.max_in_flight` <br> The maximum number of API requests the server handles concurrently. The server rejects additional requests immediately with HTTP status `429`. The value must not exceed (`database.pool_max_connections` - `database.reserved_connections`). <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_ADMISSION__MAX_IN_FLIGHT` | int | |
| `admission.retry_interval` <br> The suggested delay before clients retry requests after transient capacity or availability failures. The server sends this delay in the `Retry-After` header of applicable `429` and `503` responses. The server rounds positive values to whole seconds, with a minimum of one second. `0s` omits the header. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_ADMISSION__RETRY_INTERVAL` | [Duration](https://pkg.go.dev/time#Duration) | `1s` |

| Logging | Type | Default |
| --- | --- | --- |
| `logging.level` <br> The minimum severity of application log messages. Supported values: `debug`, `info`, `warn`, or `error`. <br> Environment variable: `OCG_SCHEMA_INTROSPECTION_LOGGING__LEVEL` | string | `info` |
