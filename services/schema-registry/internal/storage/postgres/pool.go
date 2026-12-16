// Package postgres provides PostgreSQL connection pools and transaction-scoped, read-only registry queries.
package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
)

const runtimeRole = "schema_introspection_api"

// ReadinessChecker performs the bounded query used by the readiness probe.
type ReadinessChecker interface {
	// Ready probes database availability without requiring an active registry release.
	Ready(context.Context) error
	// Close releases the checker's owned database resources.
	Close()
}

// Pool is the runtime-owned PostgreSQL pool.
type Pool struct {
	pool *pgxpool.Pool
}

// Store creates the request-scoped read boundary over this runtime pool.
func (p *Pool) Store(timeouts Timeouts) (*Store, error) {
	// Reuse the runtime pool while validating the request boundary's timeout configuration.
	return NewStore(p.pool, timeouts)
}

// Open constructs and verifies a pool before the HTTP listener starts.
func Open(ctx context.Context, cfg introspection.DatabaseConfig) (*Pool, error) {
	// Validate driver configuration before allocating connections or exposing runtime-owned resources.
	poolConfig, err := configurePool(cfg.URL, cfg.PoolMinConnections, cfg.PoolMaxConnections)
	if err != nil {
		return nil, err
	}

	// Construct the pool with the caller's startup context and retain ownership until readiness succeeds.
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("open database pool: %w", err)
	}

	// Probe connectivity before returning; close the newly created pool when startup verification fails.
	result := &Pool{pool: pool}
	if err := result.Ready(ctx); err != nil {
		result.Close()
		return nil, fmt.Errorf("verify database connection: %w", err)
	}
	return result, nil
}

// configurePool preserves pgx's URL-selected transport settings and installs read-only role preparation.
func configurePool(databaseURL string, minConnections, maxConnections int32) (*pgxpool.Config, error) {
	// Let the driver interpret transport parameters, certificates, and fallback hosts without replacing its defaults.
	poolConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database configuration: %w", err)
	}

	// Apply capacity and namespace settings independently of driver-selected transport configuration.
	poolConfig.MinConns = minConnections
	poolConfig.MaxConns = maxConnections
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "schema_registry,pg_catalog"

	// Require the code-owned runtime role before a connection becomes available to a pool borrower.
	poolConfig.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		// The externally provisioned login must be a member of this NOLOGIN role.
		if _, err := conn.Exec(ctx, "SET ROLE "+runtimeRole); err != nil {
			return false, fmt.Errorf("assume read-only database role: %w", err)
		}
		return true, nil
	}
	return poolConfig, nil
}

// Ready runs the minimal bounded probe query. It never inspects release state.
func (p *Pool) Ready(ctx context.Context) error {
	// Use the caller's probe deadline for acquisition and release the connection on every acquired path.
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire readiness connection: %w", err)
	}
	defer conn.Release()

	// Test query execution without requiring registry initialization or an activated release.
	if _, err := conn.Exec(ctx, "SELECT 1"); err != nil {
		return fmt.Errorf("execute readiness query: %w", err)
	}
	return nil
}

// Close releases all pool resources.
func (p *Pool) Close() {
	// Shut down the owned pool after request handling or failed startup no longer needs its connections.
	p.pool.Close()
}
