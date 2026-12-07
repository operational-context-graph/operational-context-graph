// Package httpapi owns the Schema Introspection API HTTP lifecycle.
package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/introspection/release"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/pagination"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/storage/postgres"
	v1 "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/api/v1"
)

// Server owns the Gin engine, HTTP lifecycle, admission, and readiness state.
type Server struct {
	cfg            introspection.Config
	checker        postgres.ReadinessChecker
	releases       *release.Service
	artifacts      *artifact.Service
	cursors        *pagination.Codec
	discoveryLinks func(string) v1.Links // discoveryLinks is server-owned. Tests may replace it before requests.
	engine         *gin.Engine
	api            *gin.RouterGroup
	http           *http.Server
	admission      chan struct{}
	draining       atomic.Bool
	startOnce      sync.Once
	closeOnce      sync.Once
}

// New creates a server. The server closes its readiness checker when Run
// returns or cannot start its listener.
func New(cfg introspection.Config, checker postgres.ReadinessChecker) *Server {
	// Reuse the common lifecycle constructor without installing registry-dependent discovery services.
	return NewWithReleaseService(cfg, checker, nil)
}

// NewWithReleaseService creates a server with the release-discovery routes.
func NewWithReleaseService(cfg introspection.Config, checker postgres.ReadinessChecker, releases *release.Service) *Server {
	// Enable release discovery while leaving specialized artifact routes absent.
	return NewWithServices(cfg, checker, releases, nil)
}

// NewWithServices creates a server with read-only API services.
func NewWithServices(cfg introspection.Config, checker postgres.ReadinessChecker, releases *release.Service, artifacts *artifact.Service) *Server {
	// Allocate server-owned admission capacity and optional stateless pagination support.
	gin.SetMode(gin.ReleaseMode)
	server := &Server{
		cfg: cfg, checker: checker, releases: releases, artifacts: artifacts, admission: make(chan struct{}, cfg.Admission.MaxInFlight),
	}
	server.discoveryLinks = defaultDiscoveryLinks
	if releases != nil {
		server.cursors = pagination.New()
	}

	// Keep liveness and readiness outside API admission so saturation does not block health probes.
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.GET("/healthz", server.healthz)
	engine.HEAD("/healthz", server.healthz)
	engine.GET("/readyz", server.readyz)
	engine.HEAD("/readyz", server.readyz)

	// Apply admission before metadata validation, then install only routes backed by configured services.
	api := engine.Group("/v1")
	api.Use(server.admit, server.validateRequest)
	server.api = api
	server.registerReleaseRoutes()
	server.registerArtifactRoutes()
	server.registerSchemaRoutes()

	server.engine = engine

	// Bind the shared engine to bounded transport settings; listener ownership begins when serving starts.
	server.http = &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)),
		Handler:           engine,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
		// Include the bounded request target because net/http applies this limit
		// to the request line and headers before Gin receives the request.
		MaxHeaderBytes: cfg.Server.MaxRequestTargetBytes + cfg.Server.MaxHeaderBytes,
	}

	return server
}

// Handler exposes the server for in-process tests.
func (s *Server) Handler() http.Handler {
	// Expose the configured middleware and routes without allocating a network listener.
	return s.engine
}

// Drain stops readiness before refusing new API admission.
func (s *Server) Drain() {
	// Publish draining atomically so concurrent readiness probes and API admission observe the same state.
	s.draining.Store(true)
}

// Run starts serving and handles cancellation with bounded shutdown.
func (s *Server) Run(ctx context.Context) error {
	// Acquire the listener before serving and release checker ownership even when binding fails.
	listener, err := net.Listen("tcp", s.http.Addr)
	if err != nil {
		s.close()
		return fmt.Errorf("listen: %w", err)
	}
	return s.RunListener(ctx, listener)
}

// RunListener runs using a caller-provided listener for lifecycle tests.
func (s *Server) RunListener(ctx context.Context, listener net.Listener) error {
	// Request contexts have a separate lifetime so shutdown can cancel them before waiting for transport cleanup.
	defer s.close()
	var cancelRequests context.CancelFunc
	s.startOnce.Do(func() {
		// #nosec G118 -- cancelRequests is deferred after startOnce completes.
		baseCtx, cancel := context.WithCancel(context.Background())
		cancelRequests = cancel
		s.http.BaseContext = func(net.Listener) context.Context { return baseCtx }
	})
	if cancelRequests == nil {
		return errors.New("server cannot be started more than once")
	}
	defer cancelRequests()

	// Buffer the serving result so cancellation can complete shutdown without blocking the serving goroutine.
	errCh := make(chan error, 1)
	go func() { errCh <- s.http.Serve(listener) }()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		s.Drain()
		// Flip readiness before admission closes so an orchestrator stops routing.
		s.http.SetKeepAlivesEnabled(false)
		cancelRequests()
		// Use an independent shutdown budget after canceling request work; force-close transports if graceful cleanup expires.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.Server.ShutdownTimeout)
		err := s.http.Shutdown(shutdownCtx)
		cancel()
		if err != nil {
			_ = s.http.Close()
		}
		s.close()
		if err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}

// close releases the readiness checker exactly once across startup failure and shutdown paths.
func (s *Server) close() {
	// Startup failure, serving exit, and shutdown may converge here; close the checker only once.
	s.closeOnce.Do(s.checker.Close)
}

// healthz reports process liveness without acquiring database capacity.
func (s *Server) healthz(c *gin.Context) {
	// Report process liveness independently of registry contents, database access, or drain state.
	c.Status(http.StatusOK)
}

// readyz reports unavailable while draining or when a bounded database probe fails.
func (s *Server) readyz(c *gin.Context) {
	// Fail draining probes immediately without using database capacity.
	if s.draining.Load() {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	// Bound the database readiness probe by both request cancellation and the configured query timeout.
	ctx, cancel := context.WithTimeout(c.Request.Context(), s.cfg.Database.QueryTimeout)
	defer cancel()
	if err := s.checker.Ready(ctx); err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.Status(http.StatusOK)
}

// admit rejects draining or saturated API requests without queuing for database capacity.
func (s *Server) admit(c *gin.Context) {
	// Reject draining requests before attempting the nonblocking capacity reservation.
	if s.draining.Load() {
		WriteError(c.Writer, c.Request, RegistryUnavailable, "", nil, s.cfg.Admission.RetryInterval)
		c.Abort()
		return
	}
	// Never queue excess API requests; saturation produces immediate retryable backpressure.
	select {
	case s.admission <- struct{}{}:
		// Retain the slot through response writing, and release it even when downstream handling aborts.
		defer func() { <-s.admission }()
		c.Next()
	default:
		WriteError(c.Writer, c.Request, ReadLimitExceeded, "", nil, s.cfg.Admission.RetryInterval)
		c.Abort()
	}
}

// validateRequest rejects unsupported request metadata before any registry-dependent handler runs.
func (s *Server) validateRequest(c *gin.Context) {
	// Abort unsupported transport metadata before any route-specific registry lookup can run.
	if err := ValidateRequestMetadata(c.Request, s.cfg.Server); err != nil {
		WriteError(c.Writer, c.Request, InvalidRequest, "", nil, 0)
		c.Abort()
		return
	}
	c.Next()
}
