// Command schema-introspection-api serves the read-only Schema Introspection API of the Schema Registry.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/httpapi"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
)

func main() {
	// Keep configuration and lifecycle work in the 'run' function so
	// its deferred cleanup finishes before any nonzero process exit.
	if err := run(); err != nil {
		log := slog.New(slog.NewTextHandler(os.Stderr, nil))
		log.Error("Schema Introspection API exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	// Load application configuration
	cfg, err := introspection.Load()
	if err != nil {
		return err
	}

	// Initialize structured logger with log level from application configuration
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.Logging.LogLevel()}))
	slog.SetDefault(logger)

	// Create the root context. The signal handler cancels it on SIGINT or SIGTERM,
	// which starts a graceful shutdown of startup work and the HTTP server.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Create database connection pool
	startupCtx, cancel := context.WithTimeout(ctx, cfg.Database.AcquireTimeout)
	pool, err := postgres.Open(startupCtx, cfg.Database)
	cancel()
	if err != nil {
		return err
	}

	// Create read-only store interface
	store, err := pool.Store(postgres.Timeouts{
		Acquire:           cfg.Database.AcquireTimeout,
		Query:             cfg.Database.QueryTimeout,
		Statement:         cfg.Database.StatementTimeout,
		Lock:              cfg.Database.LockTimeout,
		IdleInTransaction: cfg.Database.IdleInTransactionTimeout,
	})
	if err != nil {
		pool.Close()
		return err
	}
	reader := release.NewPostgresReader(store)

	// Start API server
	server := httpapi.NewWithServices(*cfg, pool, release.New(reader), artifact.New(reader))
	logger.Info("Starting Schema Introspection API", "configuration", cfg.Redacted())
	if err := server.Run(ctx); err != nil {
		return fmt.Errorf("run HTTP server: %w", err)
	}

	return nil
}
