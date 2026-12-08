// Package introspection loads the application configuration for the Schema Introspection API.
package introspection

import (
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

const (
	envPrefix  = "OCG_SCHEMA_INTROSPECTION_"
	envFileKey = envPrefix + "CONFIG_FILE"
)

// Config is the validated runtime configuration.
type Config struct {
	// Server configures the HTTP listener, request size limits, and request and shutdown timeouts.
	Server ServerConfig `koanf:"server"`
	// Database configures PostgreSQL connectivity, connection pool capacity, and transaction timeouts.
	Database DatabaseConfig `koanf:"database"`
	// Admission configures concurrent request limits and retry advice.
	Admission AdmissionConfig `koanf:"admission"`
	// Logging configures log severity filtering.
	Logging LoggingConfig `koanf:"logging"`
}

// ServerConfig bounds listener behavior, request sizes, and request and shutdown lifetimes.
type ServerConfig struct {
	// Host is the address on which the HTTP server listens.
	Host string `koanf:"host" validate:"required"`
	// Port is the TCP port on which the HTTP server listens.
	Port int `koanf:"port" validate:"min=1,max=65535"`
	// MaxRequestTargetBytes limits the request target size.
	MaxRequestTargetBytes int `koanf:"max_request_target_bytes" validate:"gt=0"`
	// MaxHeaderFieldBytes limits each decoded header name and value pair.
	MaxHeaderFieldBytes int `koanf:"max_header_field_bytes" validate:"gt=0"`
	// MaxHeaderBytes limits the aggregate decoded header size, counting repeated names.
	MaxHeaderBytes int `koanf:"max_header_bytes" validate:"gt=0"`
	// MaxQueryValueBytes limits each decoded query parameter value.
	MaxQueryValueBytes int `koanf:"max_query_value_bytes" validate:"gt=0"`
	// ReadHeaderTimeout limits the time spent reading request headers.
	ReadHeaderTimeout time.Duration `koanf:"read_header_timeout" validate:"gt=0"`
	// ReadTimeout limits the time spent reading an entire request, including its body.
	ReadTimeout time.Duration `koanf:"read_timeout" validate:"gt=0"`
	// WriteTimeout limits the time spent writing a response.
	WriteTimeout time.Duration `koanf:"write_timeout" validate:"gt=0"`
	// IdleTimeout limits the wait for the next request on a keep-alive connection.
	IdleTimeout time.Duration `koanf:"idle_timeout" validate:"gt=0"`
	// ShutdownTimeout limits the time allowed for graceful HTTP server shutdown.
	ShutdownTimeout time.Duration `koanf:"shutdown_timeout" validate:"gt=0"`
}

// DatabaseConfig configures user-selected PostgreSQL transport and bounded read transactions.
type DatabaseConfig struct {
	// URL is the absolute PostgreSQL connection URL, including the username and transport options.
	URL string `koanf:"url" validate:"required"`
	// PoolMinConnections is the minimum number of connections maintained by the database pool.
	PoolMinConnections int32 `koanf:"pool_min_connections" validate:"gte=0"`
	// PoolMaxConnections is the maximum number of connections allowed in the database pool.
	PoolMaxConnections int32 `koanf:"pool_max_connections" validate:"gte=2"`
	// ReservedConnections preserves pool capacity for readiness probes when API admission reaches its limit.
	ReservedConnections int32 `koanf:"reserved_connections" validate:"gte=1"`
	// AcquireTimeout limits the wait to acquire a database connection.
	AcquireTimeout time.Duration `koanf:"acquire_timeout" validate:"gt=0"`
	// QueryTimeout limits the lifetime of a database read operation.
	QueryTimeout time.Duration `koanf:"query_timeout" validate:"gt=0"`
	// StatementTimeout limits statement execution time within PostgreSQL.
	StatementTimeout time.Duration `koanf:"statement_timeout" validate:"gt=0"`
	// LockTimeout limits the time a PostgreSQL statement waits to acquire a lock.
	LockTimeout time.Duration `koanf:"lock_timeout" validate:"gt=0"`
	// IdleInTransactionTimeout limits the time a PostgreSQL transaction remains idle between statements.
	IdleInTransactionTimeout time.Duration `koanf:"idle_in_transaction_timeout" validate:"gt=0"`
}

// Host returns the database host, including any port, without user information or query parameters.
// It returns an empty string if the URL cannot be parsed.
func (c DatabaseConfig) Host() string {
	parsed, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

// AdmissionConfig limits concurrent API requests and supplies retry advice for transient failures.
type AdmissionConfig struct {
	// MaxInFlight limits concurrent API requests to the unreserved database pool capacity.
	MaxInFlight int `koanf:"max_in_flight" validate:"gt=0"`
	// RetryInterval supplies the Retry-After delay for transient API failures.
	RetryInterval time.Duration `koanf:"retry_interval" validate:"gte=0"`
}

// LoggingConfig controls severity filtering.
type LoggingConfig struct {
	// Level is the minimum log severity: debug, info, warn, or error.
	Level string `koanf:"level" validate:"oneof=debug info warn error"`
}

// LogLevel returns the structured logging level for a validated configuration.
func (c LoggingConfig) LogLevel() slog.Level {
	switch c.Level {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// Load loads defaults, then the optional YAML file, then environment overrides.
func Load() (*Config, error) {
	return LoadFromFile(os.Getenv(envFileKey))
}

// LoadFromFile loads defaults, an optional YAML file, and environment overrides.
func LoadFromFile(path string) (*Config, error) {
	// Start from fresh defaults, then overlay the optional YAML document without retaining state between loads.
	cfg := defaults()
	k := koanf.New(".")
	if path != "" {
		if err := k.Load(file.Provider(path), yaml.Parser()); err != nil {
			return nil, fmt.Errorf("load configuration file: %w", err)
		}
	}
	transform := func(key, value string) (string, any) {
		// Double underscores separate nested keys; single underscores remain part of field names.
		key = strings.TrimPrefix(key, envPrefix)
		return strings.ReplaceAll(strings.ToLower(key), "__", "."), value
	}
	// Environment values override file values before decoding the combined configuration into typed fields.
	if err := k.Load(env.Provider(".", env.Opt{Prefix: envPrefix, TransformFunc: transform}), nil); err != nil {
		return nil, fmt.Errorf("load environment: %w", err)
	}
	if err := k.Unmarshal("", cfg); err != nil {
		return nil, fmt.Errorf("decode configuration: %w", err)
	}
	// Reject unusable fields or contradictory capacity limits before returning any configuration to startup.
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// defaults returns baseline settings; callers MUST supply a database URL and an admission limit.
func defaults() *Config {
	return &Config{
		Server: ServerConfig{
			Host:                  "0.0.0.0",
			Port:                  8081,
			MaxRequestTargetBytes: 16 * 1024,
			MaxHeaderFieldBytes:   8 * 1024,
			MaxHeaderBytes:        32 * 1024,
			MaxQueryValueBytes:    8 * 1024,
			ReadHeaderTimeout:     10 * time.Second,
			ReadTimeout:           15 * time.Second,
			WriteTimeout:          30 * time.Second,
			IdleTimeout:           60 * time.Second,
			ShutdownTimeout:       30 * time.Second,
		},
		Database: DatabaseConfig{
			PoolMaxConnections:       8,
			ReservedConnections:      1,
			AcquireTimeout:           5 * time.Second,
			QueryTimeout:             5 * time.Second,
			StatementTimeout:         5 * time.Second,
			LockTimeout:              time.Second,
			IdleInTransactionTimeout: 5 * time.Second,
		},
		Admission: AdmissionConfig{RetryInterval: time.Second},
		Logging:   LoggingConfig{Level: "info"},
	}
}

// validate checks field constraints and reserves database capacity outside API admission.
func (c Config) validate() error {
	// Validate individual typed fields before evaluating cross-field transport, database, and admission relationships.
	if err := validator.New().Struct(c); err != nil {
		return fmt.Errorf("validate configuration: %w", err)
	}
	// Leave room for net/http's additional 4 KiB read allowance without overflowing its integer limit.
	if c.Server.MaxRequestTargetBytes > (math.MaxInt - 4096 - c.Server.MaxHeaderBytes) {
		return fmt.Errorf("validate configuration: server request target and header limits exceed HTTP transport capacity")
	}
	if err := c.Database.validate(); err != nil {
		return err
	}
	if c.Admission.MaxInFlight > int(c.Database.PoolMaxConnections-c.Database.ReservedConnections) {
		// Reject oversubscription instead of allowing API traffic to starve readiness probes.
		return fmt.Errorf("validate configuration: admission.max_in_flight exceeds unreserved database capacity")
	}
	return nil
}

// validate requires an absolute PostgreSQL URL and usable pool capacity.
func (c DatabaseConfig) validate() error {
	// Require a usable PostgreSQL URL without assessing or overriding user-selected SSL security properties.
	parsed, err := url.Parse(c.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User == nil || parsed.User.Username() == "" {
		return fmt.Errorf("validate configuration: database.url must be an absolute PostgreSQL URL")
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return fmt.Errorf("validate configuration: database.url must use postgres or postgresql")
	}
	// Pool bounds must leave positive database capacity outside API admission for readiness probes.
	if c.PoolMinConnections > c.PoolMaxConnections {
		return fmt.Errorf("validate configuration: database pool minimum exceeds maximum")
	}
	if c.ReservedConnections >= c.PoolMaxConnections {
		return fmt.Errorf("validate configuration: database reserved connections exhaust the pool")
	}
	return nil
}

// Redacted returns a log-safe summary. It never exposes database credentials.
func (c Config) Redacted() map[string]any {
	// Explicitly allowlist operational fields rather than serializing
	// configuration that could contain credentials or URL parameters.
	return map[string]any{
		"server_host":          c.Server.Host,
		"server_port":          c.Server.Port,
		"database_host":        c.Database.Host(),
		"pool_max_connections": c.Database.PoolMaxConnections,
		"reserved_connections": c.Database.ReservedConnections,
		"max_in_flight":        c.Admission.MaxInFlight,
	}
}
