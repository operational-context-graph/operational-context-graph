package release

import (
	"context"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
)

// PostgresReader adapts the shared PostgreSQL read boundary to release use cases.
type PostgresReader struct{ store *postgres.Store }

// NewPostgresReader adapts a PostgreSQL store to the release service's read boundary.
func NewPostgresReader(store *postgres.Store) *PostgresReader {
	// Retain the shared store without opening a connection or taking ownership of its pool.
	return &PostgresReader{store: store}
}

// Read passes the store's transaction-scoped snapshot to the callback without extending its lifetime.
func (r *PostgresReader) Read(ctx context.Context, fn func(context.Context, Snapshot) error) error {
	// Adapt the concrete snapshot only inside the store callback so transaction lifetime and cleanup remain store-owned.
	return r.store.Read(ctx, func(readCtx context.Context, snapshot *postgres.Snapshot) error { return fn(readCtx, snapshot) })
}
