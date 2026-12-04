package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/model"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
)

// queryTestTx mocks only the transaction operations used by these read tests.
// Unimplemented embedded methods fail immediately if a test calls them.
type queryTestTx struct {
	pgx.Tx
	mock.Mock
}

// Query exposes mocked multirow operations for precise query, scan, and iteration failure injection.
func (tx *queryTestTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	// Record the context, query, and argument slice together so expectations can distinguish individual storage phases.
	result := tx.Called(ctx, sql, args)
	// Permit nil row results when a test injects a query failure before cursor creation.
	rows, _ := result.Get(0).(pgx.Rows)
	return rows, result.Error(1)
}

// QueryRow supplies mocked single-row results for missing-row and classification tests.
func (tx *queryTestTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	// Return the configured row unchanged; its Scan method controls values, absence, or operational failure.
	return tx.Called(ctx, sql, args).Get(0).(pgx.Row)
}

// Exec supplies mocked command results for transaction-local timeout setup tests.
func (tx *queryTestTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	// Match timeout-setting parameters and expose the command result and error chosen by the test.
	result := tx.Called(ctx, sql, args)
	return result.Get(0).(pgconn.CommandTag), result.Error(1)
}

// queryTestRow controls destination values or scan failures without PostgreSQL.
type queryTestRow func(...any) error

// Scan delegates destination handling to the row's injected success or failure behavior.
func (row queryTestRow) Scan(dest ...any) error {
	// Let the injected function own column assignment and error behavior without simulating driver conversions.
	return row(dest...)
}

// failingRow returns a row whose scan preserves the supplied error identity.
func failingRow(err error) pgx.Row {
	// Ignore destinations deliberately so every scan fails with the exact injected cause.
	return queryTestRow(func(...any) error { return err })
}

// valueRow supplies typed values to scan destinations for controlled storage metadata fixtures.
func valueRow(values ...any) pgx.Row {
	// Capture fixture values and require callers to scan the expected number of columns.
	return queryTestRow(func(dest ...any) error {
		if len(dest) != len(values) {
			return errors.New("test row column count mismatch")
		}
		// Assign exact Go types through destination pointers; nil fixture values clear nullable destinations.
		for i, value := range values {
			target := reflect.ValueOf(dest[i]).Elem()
			if value == nil {
				target.SetZero()
			} else {
				target.Set(reflect.ValueOf(value))
			}
		}
		return nil
	})
}

// sqlContains matches a relevant query fragment without coupling mocks to complete SQL formatting.
func sqlContains(fragment string) any {
	// Check only a distinguishing static fragment while leaving parameter verification to separate mock arguments.
	return mock.MatchedBy(func(query string) bool { return strings.Contains(query, fragment) })
}

// expectVerifiedProjection supplies matching authoritative rows so injected failures exercise later database operations.
func expectVerifiedProjection(t *testing.T, tx *queryTestTx, family model.ProjectionFamily) *queryTestRows {
	t.Helper()
	// Load and canonicalize an authoritative initial manifest before deriving matching indexed rows.
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "fixtures", "manifest", "valid-initial.json"))
	require.NoError(t, err)
	raw, err = jcs.Transform(raw)
	require.NoError(t, err)
	document, err := manifest.Parse(raw)
	require.NoError(t, err)
	expected, err := manifestProjectionRows(document, raw, family)
	if family == model.ProjectionSourceMapping {
		// The initial fixture contains no mappings; the descriptor fallback also returns an empty projection.
		expected, err = []string{}, nil
	}
	require.NoError(t, err)

	// Build mutable row fixtures so callers can inject disagreement or downstream errors after arranging baseline verification.
	query, err := projectionQuery(family)
	require.NoError(t, err)
	rows := &queryTestRows{}
	for _, value := range expected {
		rows.values = append(rows.values, []any{value})
	}

	// Expect visibility, indexed projection, and authoritative manifest reads exactly once for this verification.
	tx.On("QueryRow", mock.Anything, sqlContains("SELECT EXISTS (SELECT 1 FROM schema_registry.releases"), []any{"1.0.0"}).Return(valueRow(true)).Once()
	tx.On("Query", mock.Anything, query, []any{"1.0.0"}).Return(rows, nil).Once()
	tx.On("QueryRow", mock.Anything, sqlContains("SELECT manifest_bytes"), []any{"1.0.0"}).Return(valueRow(raw)).Once()
	return rows
}

// queryTestRows supplies successful rows before an optional scan or iteration failure.
// The closed flag lets tests verify deferred row cleanup.
type queryTestRows struct {
	pgx.Rows
	values  [][]any
	index   int
	scanErr error
	rowErr  error
	closed  bool
}

// Next exposes fixture rows in sequence until exhaustion, independently of the
// terminal failure reported by Err.
func (rows *queryTestRows) Next() bool {
	// Advance a one-based scan position without consuming the independently configured terminal iteration error.
	if rows.index >= len(rows.values) {
		return false
	}
	rows.index++
	return true
}

// Scan copies the current fixture row or returns the configured scan failure.
func (rows *queryTestRows) Scan(dest ...any) error {
	// A configured scan failure takes precedence over assigning the currently selected fixture row.
	if rows.scanErr != nil {
		return rows.scanErr
	}
	// Reuse exact-type assignment after Next selects the current row.
	return valueRow(rows.values[rows.index-1]...).Scan(dest...)
}

// Err exposes the injected terminal iteration failure.
func (rows *queryTestRows) Err() error {
	// Expose the terminal cause separately from row delivery so tests can model failures after successful scans.
	return rows.rowErr
}

// Close records cleanup so tests can detect leaked row cursors.
func (rows *queryTestRows) Close() {
	// Record cleanup without releasing external resources; repeated closure remains harmless for these fixtures.
	rows.closed = true
}
