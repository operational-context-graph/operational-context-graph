package introspection

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//nolint:gosec // G101: no real hardcoded credentials, just synthetic example values in the test fixtures
const validConfig = `
server:
  port: 8081
database:
  url: postgresql://registry:password@db.example.test:5432/registry?sslmode=verify-full
admission:
  max_in_flight: 7
`

// TestLoadPrecedenceAndRedaction verifies defaults, environment precedence, and credential redaction.
func TestLoadPrecedenceAndRedaction(t *testing.T) {
	// Load the minimal valid file to verify omitted request limits retain their defaults.
	path := writeConfig(t, validConfig)
	cfg, err := LoadFromFile(path)
	require.NoError(t, err)
	assert.Equal(t, 16384, cfg.Server.MaxRequestTargetBytes)
	assert.Equal(t, 8192, cfg.Server.MaxHeaderFieldBytes)
	assert.Equal(t, 32768, cfg.Server.MaxHeaderBytes)
	assert.Equal(t, 8192, cfg.Server.MaxQueryValueBytes)

	// Supply explicit file limits so environment precedence cannot pass by merely replacing defaults.
	path = writeConfig(t, strings.Replace(validConfig, "port: 8081", `port: 8081
  max_request_target_bytes: 4096
  max_header_field_bytes: 4096
  max_header_bytes: 4096
  max_query_value_bytes: 4096`, 1))

	// Override admission and each request limit with distinct environment values.
	t.Setenv("OCG_SCHEMA_INTROSPECTION_ADMISSION__MAX_IN_FLIGHT", "3")
	t.Setenv(envPrefix+"SERVER__MAX_REQUEST_TARGET_BYTES", "65536")
	t.Setenv(envPrefix+"SERVER__MAX_HEADER_FIELD_BYTES", "16384")
	t.Setenv(envPrefix+"SERVER__MAX_HEADER_BYTES", "131072")
	t.Setenv(envPrefix+"SERVER__MAX_QUERY_VALUE_BYTES", "32768")

	// Reload configuration and verify environment values replace the corresponding file values.
	cfg, err = LoadFromFile(path)
	require.NoError(t, err)
	assert.Equal(t, 3, cfg.Admission.MaxInFlight)
	assert.Equal(t, 65536, cfg.Server.MaxRequestTargetBytes)
	assert.Equal(t, 16384, cfg.Server.MaxHeaderFieldBytes)
	assert.Equal(t, 131072, cfg.Server.MaxHeaderBytes)
	assert.Equal(t, 32768, cfg.Server.MaxQueryValueBytes)

	// Confirm unspecified logging settings retain defaults and the log-safe database host omits the password.
	assert.Equal(t, "info", cfg.Logging.Level)
	assert.Equal(t, slog.LevelInfo, cfg.Logging.LogLevel())
	assert.NotContains(t, cfg.Redacted()["database_host"], "password")
}

// TestLoadLoggingLevels verifies supported YAML levels and environment precedence.
func TestLoadLoggingLevels(t *testing.T) {
	// Verify each supported file value before applying a different environment value to prove precedence.
	for level, want := range map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	} {
		t.Run(level, func(t *testing.T) {
			// Confirm YAML decoding and runtime severity translation agree for this configured level.
			path := writeConfig(t, validConfig+"logging:\n  level: "+level+"\n")
			cfg, err := LoadFromFile(path)
			require.NoError(t, err)
			assert.Equal(t, level, cfg.Logging.Level)
			assert.Equal(t, want, cfg.Logging.LogLevel())

			// Choose a distinct override so matching defaults cannot hide a precedence failure.
			override := "debug"
			overrideLevel := slog.LevelDebug
			if level == override {
				override = "error"
				overrideLevel = slog.LevelError
			}
			t.Setenv(envPrefix+"LOGGING__LEVEL", override)
			cfg, err = LoadFromFile(path)
			require.NoError(t, err)
			assert.Equal(t, override, cfg.Logging.Level)
			assert.Equal(t, overrideLevel, cfg.Logging.LogLevel())
		})
	}
}

// TestLoadRejectsInvalidLoggingLevels verifies both sources enforce the supported lowercase severity names.
func TestLoadRejectsInvalidLoggingLevels(t *testing.T) {
	// Feed identical invalid severities through both sources and require field-specific validation without a returned configuration.
	for _, source := range []string{"yaml", "environment"} {
		for _, level := range []string{"", "verbose", "INFO", "info+1", " info "} {
			t.Run(source+"/"+level, func(t *testing.T) {
				contents := validConfig
				if source == "yaml" {
					contents += fmt.Sprintf("logging:\n  level: %q\n", level)
				} else {
					t.Setenv(envPrefix+"LOGGING__LEVEL", level)
				}
				cfg, err := LoadFromFile(writeConfig(t, contents))
				require.ErrorContains(t, err, "Config.Logging.Level")
				assert.Nil(t, cfg)
			})
		}
	}
}

// TestLoadConvertsConfigurationValues verifies YAML and environment sources decode integers and durations while retaining unspecified defaults.
func TestLoadConvertsConfigurationValues(t *testing.T) {
	for _, source := range []string{"yaml", "environment"} {
		t.Run(source, func(t *testing.T) {
			// Exercise each source independently so one source cannot mask conversion failures in the other.
			contents := validConfig
			if source == "yaml" {
				// Use quoted numeric values and duration strings to exercise typed decoding from the file.
				contents = strings.Replace(contents, "port: 8081", `port: '9090'
  read_timeout: 250ms
  max_request_target_bytes: '32768'
  max_header_field_bytes: '4096'
  max_header_bytes: '65536'
  max_query_value_bytes: '16384'`, 1)
				contents = strings.Replace(contents, "database:\n", "database:\n  pool_max_connections: '12'\n  query_timeout: 2s\n", 1)
			} else {
				// Supply equivalent values through environment variables while keeping the file unchanged.
				t.Setenv("OCG_SCHEMA_INTROSPECTION_SERVER__PORT", "9090")
				t.Setenv("OCG_SCHEMA_INTROSPECTION_SERVER__READ_TIMEOUT", "250ms")
				t.Setenv(envPrefix+"SERVER__MAX_REQUEST_TARGET_BYTES", "32768")
				t.Setenv(envPrefix+"SERVER__MAX_HEADER_FIELD_BYTES", "4096")
				t.Setenv(envPrefix+"SERVER__MAX_HEADER_BYTES", "65536")
				t.Setenv(envPrefix+"SERVER__MAX_QUERY_VALUE_BYTES", "16384")
				t.Setenv("OCG_SCHEMA_INTROSPECTION_DATABASE__POOL_MAX_CONNECTIONS", "12")
				t.Setenv("OCG_SCHEMA_INTROSPECTION_DATABASE__QUERY_TIMEOUT", "2s")
			}

			// Load through the production path and verify decoded integer sizes and duration units.
			cfg, err := LoadFromFile(writeConfig(t, contents))
			require.NoError(t, err)
			assert.Equal(t, 9090, cfg.Server.Port)
			assert.Equal(t, 250*time.Millisecond, cfg.Server.ReadTimeout)
			assert.Equal(t, 32768, cfg.Server.MaxRequestTargetBytes)
			assert.Equal(t, 4096, cfg.Server.MaxHeaderFieldBytes)
			assert.Equal(t, 65536, cfg.Server.MaxHeaderBytes)
			assert.Equal(t, 16384, cfg.Server.MaxQueryValueBytes)
			assert.Equal(t, int32(12), cfg.Database.PoolMaxConnections)
			assert.Equal(t, 2*time.Second, cfg.Database.QueryTimeout)

			// Leave the idle timeout unspecified to confirm loading preserves unrelated defaults.
			assert.Equal(t, 60*time.Second, cfg.Server.IdleTimeout)
		})
	}
}

// TestLoadRequiresNoCursorConfiguration verifies unsigned cursors need no signing, rotation, or expiration settings.
func TestLoadRequiresNoCursorConfiguration(t *testing.T) {
	// Load only the required runtime fields; unsigned cursors need no signing keys or expiry settings.
	cfg, err := LoadFromFile(writeConfig(t, validConfig))
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Admission.MaxInFlight)
}

// TestLoadRequiresAdmissionLimit verifies defaults cannot start the service without an explicit positive admission limit.
func TestLoadRequiresAdmissionLimit(t *testing.T) {
	// Remove the explicit admission setting and prove defaults cannot silently enable an unbounded request path.
	contents := strings.Replace(validConfig, "admission:\n  max_in_flight: 7\n", "", 1)
	_, err := LoadFromFile(writeConfig(t, contents))
	require.Error(t, err)
}

// TestLoadAllowsSingleAPISlotWithReservedReadinessCapacity verifies one API slot is valid when the pool retains readiness capacity.
func TestLoadAllowsSingleAPISlotWithReservedReadinessCapacity(t *testing.T) {
	// Reduce API capacity to one and verify validation still preserves positive pool capacity for readiness.
	contents := strings.Replace(validConfig, "max_in_flight: 7", "max_in_flight: 1", 1)
	cfg, err := LoadFromFile(writeConfig(t, contents))
	require.NoError(t, err)
	assert.Equal(t, 1, cfg.Admission.MaxInFlight)
	assert.Greater(t, cfg.Database.PoolMaxConnections-cfg.Database.ReservedConnections, int32(0))
}

// TestLoadRejectsInvalidBoundaries verifies URL, numeric, timeout, reserve, and admission violations return field-specific errors.
func TestLoadRejectsInvalidBoundaries(t *testing.T) {
	for _, test := range []struct{ name, key, value, want string }{
		{name: "empty log level", key: "LOGGING__LEVEL", want: "Config.Logging.Level"},
		{name: "unknown log level", key: "LOGGING__LEVEL", value: "verbose", want: "Config.Logging.Level"},
		{name: "empty target", key: "DATABASE__URL", want: "Config.Database.URL"},
		{name: "missing runtime login", key: "DATABASE__URL", value: "postgresql://db.example.test/registry?sslmode=verify-full", want: "absolute PostgreSQL URL"},
		{name: "malformed URL", key: "DATABASE__URL", value: "%", want: "absolute PostgreSQL URL"},
		{name: "wrong scheme", key: "DATABASE__URL", value: "https://registry@db.example.test/registry", want: "use postgres or postgresql"},
		{name: "port zero", key: "SERVER__PORT", value: "0", want: "Config.Server.Port"},
		{name: "port over range", key: "SERVER__PORT", value: "65536", want: "Config.Server.Port"},
		{name: "zero target limit", key: "SERVER__MAX_REQUEST_TARGET_BYTES", value: "0", want: "Config.Server.MaxRequestTargetBytes"},
		{name: "negative target limit", key: "SERVER__MAX_REQUEST_TARGET_BYTES", value: "-1", want: "Config.Server.MaxRequestTargetBytes"},
		{name: "zero header field limit", key: "SERVER__MAX_HEADER_FIELD_BYTES", value: "0", want: "Config.Server.MaxHeaderFieldBytes"},
		{name: "negative header field limit", key: "SERVER__MAX_HEADER_FIELD_BYTES", value: "-1", want: "Config.Server.MaxHeaderFieldBytes"},
		{name: "zero header limit", key: "SERVER__MAX_HEADER_BYTES", value: "0", want: "Config.Server.MaxHeaderBytes"},
		{name: "negative header limit", key: "SERVER__MAX_HEADER_BYTES", value: "-1", want: "Config.Server.MaxHeaderBytes"},
		{name: "zero query value limit", key: "SERVER__MAX_QUERY_VALUE_BYTES", value: "0", want: "Config.Server.MaxQueryValueBytes"},
		{name: "negative query value limit", key: "SERVER__MAX_QUERY_VALUE_BYTES", value: "-1", want: "Config.Server.MaxQueryValueBytes"},
		{name: "target limit overflow", key: "SERVER__MAX_REQUEST_TARGET_BYTES", value: strconv.Itoa(math.MaxInt), want: "exceed HTTP transport capacity"},
		{name: "header limit overflow", key: "SERVER__MAX_HEADER_BYTES", value: strconv.Itoa(math.MaxInt), want: "exceed HTTP transport capacity"},
		{name: "zero timeout", key: "SERVER__READ_TIMEOUT", value: "0s", want: "Config.Server.ReadTimeout"},
		{name: "negative timeout", key: "DATABASE__QUERY_TIMEOUT", value: "-1s", want: "Config.Database.QueryTimeout"},
		{name: "pool too small", key: "DATABASE__POOL_MAX_CONNECTIONS", value: "1", want: "Config.Database.PoolMaxConnections"},
		{name: "pool minimum", key: "DATABASE__POOL_MIN_CONNECTIONS", value: "9", want: "pool minimum exceeds maximum"},
		{name: "no reserve", key: "DATABASE__RESERVED_CONNECTIONS", value: "0", want: "Config.Database.ReservedConnections"},
		{name: "exhausted reserve", key: "DATABASE__RESERVED_CONNECTIONS", value: "8", want: "reserved connections exhaust the pool"},
		{name: "admission exceeds capacity", key: "ADMISSION__MAX_IN_FLIGHT", value: "8", want: "exceeds unreserved database capacity"},
		{name: "zero admission", key: "ADMISSION__MAX_IN_FLIGHT", value: "0", want: "Config.Admission.MaxInFlight"},
		{name: "negative retry", key: "ADMISSION__RETRY_INTERVAL", value: "-1s", want: "Config.Admission.RetryInterval"},
	} {
		// Run every invalid boundary through both sources to verify consistent validation after decoding.
		for _, source := range []string{"yaml", "environment"} {
			t.Run(source+"/"+test.name, func(t *testing.T) {
				// Start from valid configuration and change only the field under test.
				contents := []byte(validConfig)
				if source == "yaml" {
					// Update the parsed mapping to avoid duplicate YAML keys masking the intended validation error.
					parser := yaml.Parser()
					values, err := parser.Unmarshal(contents)
					require.NoError(t, err)
					section, field, _ := strings.Cut(strings.ToLower(test.key), "__")
					if values[section] == nil {
						values[section] = map[string]any{}
					}
					values[section].(map[string]any)[field] = test.value
					contents, err = parser.Marshal(values)
					require.NoError(t, err)
				} else {
					// Override only the selected environment key and let the test restore it afterward.
					t.Setenv(envPrefix+test.key, test.value)
				}
				// Require the expected validation error and ensure no invalid configuration reaches the caller.
				cfg, err := LoadFromFile(writeConfig(t, string(contents)))
				require.ErrorContains(t, err, test.want)
				assert.Nil(t, cfg)
			})
		}
	}
}

// TestLoadUsesConfiguredFile verifies Load honors the environment-selected configuration file.
func TestLoadUsesConfiguredFile(t *testing.T) {
	// Select a file with a nondefault port through the environment and exercise the public Load entry point.
	t.Setenv(envFileKey, writeConfig(t, strings.Replace(validConfig, "port: 8081", "port: 9090", 1)))
	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, 9090, cfg.Server.Port)
}

// TestLoadPreservesSSLModes verifies configuration accepts omitted settings and every driver-supported mode in every environment.
func TestLoadPreservesSSLModes(t *testing.T) {
	// Compare omitted transport settings and every driver-supported mode without introducing a service security policy.
	for _, mode := range []string{"", "disable", "allow", "prefer", "require", "verify-ca", "verify-full"} {
		t.Run("sslmode="+mode, func(t *testing.T) {
			// Keep the full database URL unchanged through YAML loading and ordinary configuration validation.
			databaseURL := "postgresql://registry@db.example.test:5432/registry"
			if mode != "" {
				databaseURL += "?sslmode=" + mode
			}
			contents := configWithDatabaseURL(databaseURL)
			cfg, err := LoadFromFile(writeConfig(t, contents))
			require.NoError(t, err)
			assert.Equal(t, databaseURL, cfg.Database.URL)
		})
	}
}

// TestLoadPreservesSSLParameters verifies YAML and environment overrides retain SSL options without disclosing their values.
func TestLoadPreservesSSLParameters(t *testing.T) {
	// Combine generated credentials with certificate, negotiation, Server Name Indication (SNI), and protocol options.
	password, sslPassword := rand.Text(), rand.Text()
	parameters := url.Values{
		"sslmode": {"require"}, "sslrootcert": {"/user-selected/root.pem"},
		"sslcert": {"/user-selected/client.pem"}, "sslkey": {"/user-selected/client.key"},
		"sslpassword": {sslPassword}, "sslnegotiation": {"direct"}, "sslsni": {"0"},
		"ssl_min_protocol_version": {"TLSv1.2"}, "ssl_max_protocol_version": {"TLSv1.3"},
	}
	target := url.URL{
		Scheme: "postgresql", Host: "db.example.test:5432", User: url.UserPassword("registry", password),
		Path: "/registry", RawQuery: parameters.Encode(),
	}
	for _, source := range []string{"yaml", "environment"} {
		t.Run(source, func(t *testing.T) {
			contents := validConfig
			if source == "yaml" {
				contents = configWithDatabaseURL(target.String())
			} else {
				t.Setenv(envPrefix+"DATABASE__URL", target.String())
			}
			cfg, err := LoadFromFile(writeConfig(t, contents))
			require.NoError(t, err)
			// Parsing must preserve user input while the independently generated log summary omits all sensitive URL fields.
			assert.Equal(t, target.String(), cfg.Database.URL)
			redacted := fmt.Sprint(cfg.Redacted())
			for _, value := range []string{password, sslPassword, "sslmode", "/user-selected/"} {
				assert.NotContains(t, redacted, value)
			}
		})
	}
}

// TestLoadReportsSourceAndDecodeFailures verifies malformed YAML, invalid typed overrides, and missing files preserve useful failure classifications.
func TestLoadReportsSourceAndDecodeFailures(t *testing.T) {
	// Separate malformed input from typed conversion failures so each layer retains its useful error classification.
	for _, test := range []struct{ name, contents, key, value, want string }{
		{name: "malformed YAML", contents: "server: [", want: "load configuration file"},
		{name: "invalid integer", contents: validConfig, key: "SERVER__PORT", value: "not-an-integer", want: "decode configuration"},
		{name: "invalid duration", contents: validConfig, key: "DATABASE__QUERY_TIMEOUT", value: "not-a-duration", want: "decode configuration"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.key != "" {
				t.Setenv(envPrefix+test.key, test.value)
			}
			cfg, err := LoadFromFile(writeConfig(t, test.contents))
			require.ErrorContains(t, err, test.want)
			assert.Nil(t, cfg)
		})
	}
	// Missing optional-file targets preserve the filesystem sentinel rather than returning a partially loaded configuration.
	_, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.yaml"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// TestDatabaseConfigHost verifies host extraction preserves ports and handles empty or malformed URLs.
func TestDatabaseConfigHost(t *testing.T) {
	// Verify exact host/port extraction for ordinary and IPv6 authorities, with empty results for unusable targets.
	for _, test := range []struct{ name, target, want string }{
		{name: "host with port", target: "postgresql://registry@db.example.test:5432/registry?sslmode=verify-full", want: "db.example.test:5432"},
		{name: "host without port", target: "postgresql://registry@db.example.test/registry", want: "db.example.test"},
		{name: "IPv6 with port", target: "postgresql://registry@[::1]:5432/registry", want: "[::1]:5432"},
		{name: "empty URL"},
		{name: "malformed URL", target: "%"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := DatabaseConfig{URL: test.target}
			// The direct helper and log-safe configuration summary must expose the same credential-free authority.
			assert.Equal(t, test.want, cfg.Host())
			assert.Equal(t, test.want, (Config{Database: cfg}).Redacted()["database_host"])
		})
	}
}

// configWithDatabaseURL replaces the fixture URL without duplicating YAML keys or rewriting URL parameters.
func configWithDatabaseURL(databaseURL string) string {
	// Locate only the fixture URL's line, preserving every other YAML key and the supplied URL's exact parameter spelling.
	start := strings.Index(validConfig, "url: ") + len("url: ")
	end := start + strings.Index(validConfig[start:], "\n")
	return validConfig[:start] + databaseURL + validConfig[end:]
}

// writeConfig creates a test-owned configuration file with restrictive permissions and automatic directory cleanup.
func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	// Give each caller an automatically cleaned directory and write its fixture with owner-only permissions.
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}
