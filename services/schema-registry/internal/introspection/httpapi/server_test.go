package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/internal/config/introspection"
)

// fakeChecker provides synchronized readiness failures, call counts, and closure evidence for lifecycle tests.
type fakeChecker struct {
	mu     sync.Mutex
	err    error
	closed bool
	calls  int
}

// blockingChecker holds readiness until its query context expires to test bounded probe behavior.
type blockingChecker struct{ fakeChecker }

// Ready records the probe and waits for cancellation instead of using a database.
func (b *blockingChecker) Ready(ctx context.Context) error {
	// Publish probe entry under the shared lock, then block without holding it until the query budget expires.
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

// Ready counts calls and returns the configured availability result under synchronization.
func (f *fakeChecker) Ready(context.Context) error {
	// Protect both the call count and injected readiness result against simultaneous health probes.
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.err
}

// readyCalls reads the probe count safely while server goroutines run.
func (f *fakeChecker) readyCalls() int {
	// Synchronize observations with in-flight probe increments rather than reading shared counters directly.
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// Close records readiness-checker cleanup for startup and shutdown assertions.
func (f *fakeChecker) Close() {
	// Record closure under the same lock used by concurrent lifecycle assertions.
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

// isClosed reports synchronized closure evidence without racing lifecycle cleanup.
func (f *fakeChecker) isClosed() bool {
	// Read closure evidence safely while shutdown may still be releasing server-owned resources.
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// setError changes the controlled readiness result safely between requests.
func (f *fakeChecker) setError(err error) {
	// Permit availability changes between requests without racing concurrent readiness reads.
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// TestProbesSupportGetAndHead verifies healthy liveness and readiness return bodyless success for both read methods.
func TestProbesSupportGetAndHead(t *testing.T) {
	// Exercise every probe/method pair without a release service or database-backed fixture.
	checker := &fakeChecker{}
	server := New(testConfig(), checker)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, path := range []string{"/healthz", "/readyz"} {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(method, path, nil)
			server.Handler().ServeHTTP(response, request)
			assert.Equal(t, http.StatusOK, response.Code)
			assert.Empty(t, response.Body.String())
		}
	}
}

// TestServerUsesConfiguredMetadataLimits verifies middleware rejects requests above each configured metadata limit.
func TestServerUsesConfiguredMetadataLimits(t *testing.T) {
	// Lower one request-metadata budget per case while leaving the remaining server configuration valid.
	for _, test := range []struct {
		name      string
		configure func(*introspection.ServerConfig)
		request   *http.Request
	}{
		{
			"target",
			func(c *introspection.ServerConfig) { c.MaxRequestTargetBytes = 1 },
			httptest.NewRequest(http.MethodGet, "/v1/limits", nil),
		},
		{
			"field",
			func(c *introspection.ServerConfig) { c.MaxHeaderFieldBytes = 6 },
			requestWithHeader("X-Test", "a"),
		},
		{
			"aggregate",
			func(c *introspection.ServerConfig) { c.MaxHeaderBytes = 6 },
			requestWithHeader("X-Test", "a"),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := testConfig()
			test.configure(&cfg.Server)
			// Install a successful handler so a bad-request result proves middleware rejects the request before execution.
			server := New(cfg, &fakeChecker{})
			server.api.GET("/limits", func(c *gin.Context) { c.Status(http.StatusNoContent) })
			test.request.URL.Path = "/v1/limits"
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, test.request)
			assert.Equal(t, http.StatusBadRequest, response.Code)
		})
	}
}

// TestServerBoundsHeaderBlockBeforeGin verifies net/http rejects oversized wire headers before the request reaches Gin or readiness checks.
func TestServerBoundsHeaderBlockBeforeGin(t *testing.T) {
	// Replace routing with a call sentinel so wire-level rejection can prove no application handler ran.
	cfg := testConfig()
	cfg.Server.MaxRequestTargetBytes = 1024
	cfg.Server.MaxHeaderBytes = 2048
	server := New(cfg, &fakeChecker{})
	assert.Equal(t, cfg.Server.MaxRequestTargetBytes+cfg.Server.MaxHeaderBytes, server.http.MaxHeaderBytes)
	handlerCalls := make(chan struct{}, 1)
	server.http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		handlerCalls <- struct{}{}
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- server.RunListener(ctx, listener) }()

	// Send an oversized raw header block through the real transport rather than bypassing net/http parsing.
	connection, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer func() { _ = connection.Close() }()
	_, err = fmt.Fprintf(connection, "GET /healthz HTTP/1.1\r\nHost: example.test\r\nX-Excess: %s\r\n\r\n", strings.Repeat("a", server.http.MaxHeaderBytes+8*1024))
	require.NoError(t, err)
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	assert.Equal(t, http.StatusRequestHeaderFieldsTooLarge, response.StatusCode)
	assert.Empty(t, handlerCalls)

	cancel()
	require.NoError(t, <-done)
}

// TestReadinessFailsWhenDrainingOrUnavailable verifies draining state and database probe failures return unavailable readiness.
func TestReadinessFailsWhenDrainingOrUnavailable(t *testing.T) {
	// Contrast database unavailability with drain state after restoring the checker to healthy operation.
	checker := &fakeChecker{err: errors.New("unavailable")}
	server := New(testConfig(), checker)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)

	checker.setError(nil)
	server.Drain()
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
}

// TestReadinessFailsWhenQueryTimesOut verifies a blocked readiness query respects its deadline and returns unavailable rather than hanging.
func TestReadinessFailsWhenQueryTimesOut(t *testing.T) {
	// Use a cancellation-aware blocked probe and a short query budget without requiring external database failure.
	cfg := testConfig()
	cfg.Database.QueryTimeout = 20 * time.Millisecond
	checker := &blockingChecker{}
	server := New(cfg, checker)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Equal(t, 1, checker.readyCalls())
}

// TestAdmissionRejectsWhenCapacityIsExhausted verifies saturated admission rejects immediately with retry advice instead of queuing work.
func TestAdmissionRejectsWhenCapacityIsExhausted(t *testing.T) {
	// Occupy the sole API slot before sending a request whose handler would represent pool acquisition.
	cfg := testConfig()
	cfg.Admission.MaxInFlight = 1
	checker := &fakeChecker{}
	server := New(cfg, checker)
	poolAcquisitions := 0
	server.api.GET("/pool", func(c *gin.Context) {
		poolAcquisitions++
		c.Status(http.StatusNoContent)
	})
	server.admission <- struct{}{}
	defer func() { <-server.admission }()
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/pool", nil))
	// Saturation must return retryable, versionless backpressure without calling the endpoint or readiness checker.
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.Equal(t, "no-cache", response.Header().Get("Cache-Control"))
	assert.Equal(t, "1", response.Header().Get("Retry-After"))
	assert.Contains(t, response.Body.String(), `"code":"read-limit-exceeded"`)
	assert.Empty(t, response.Header().Get("Schema-Version"))
	assert.Empty(t, response.Header().Get("Selected-Schema-Version"))
	assert.Zero(t, poolAcquisitions)
	assert.Zero(t, checker.readyCalls())
}

// TestCapacityOneCompletesAndReleasesAdmission verifies a single permitted request completes and returns its slot for subsequent traffic.
func TestCapacityOneCompletesAndReleasesAdmission(t *testing.T) {
	// Run sequential requests through one slot to detect leaked capacity after a successful handler returns.
	server := New(testConfig(), &fakeChecker{})
	calls := 0
	server.api.GET("/work", func(c *gin.Context) {
		calls++
		c.Status(http.StatusNoContent)
	})
	for range 2 {
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/work", nil))
		assert.Equal(t, http.StatusNoContent, response.Code)
	}
	assert.Equal(t, 2, calls)
	assert.Empty(t, server.admission)
}

// TestAPIMiddlewareRejectsInvalidRequestBeforeHandler verifies unsupported metadata aborts processing before the endpoint handler runs.
func TestAPIMiddlewareRejectsInvalidRequestBeforeHandler(t *testing.T) {
	// Install a handler sentinel and submit unsupported request coding through the real middleware chain.
	server := New(testConfig(), &fakeChecker{})
	handlerCalls := 0
	server.api.GET("/validated", func(c *gin.Context) {
		handlerCalls++
		c.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/v1/validated", nil)
	request.Header.Add("Content-Encoding", "gzip")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), `"code":"invalid-request"`)
	assert.Zero(t, handlerCalls)
	assert.Empty(t, server.admission)
}

// TestCancellationReleasesAdmissionSlot verifies canceled downstream work does not leak bounded API capacity.
func TestCancellationReleasesAdmissionSlot(t *testing.T) {
	// Wait for downstream work to begin before canceling its request context and checking deferred slot cleanup.
	server := New(testConfig(), &fakeChecker{})
	started := make(chan struct{})
	server.api.GET("/wait", func(c *gin.Context) {
		close(started)
		<-c.Request.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/v1/wait", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		server.Handler().ServeHTTP(httptest.NewRecorder(), request)
		close(done)
	}()
	// Channel synchronization proves cancellation occurs during admitted handling rather than before the request starts.
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled request did not release its admission slot")
	}
	assert.Empty(t, server.admission)
}

// TestReadinessRetainsCapacityWhenAPISlotsAreSaturated verifies operational probes bypass saturated API admission and still reach the readiness checker.
func TestReadinessRetainsCapacityWhenAPISlotsAreSaturated(t *testing.T) {
	// Fill API admission while concurrent operational probes continue directly to the checker.
	checker := &fakeChecker{}
	server := New(testConfig(), checker)
	server.admission <- struct{}{}
	defer func() { <-server.admission }()

	var group sync.WaitGroup
	for range 32 {
		group.Add(1)
		go func() {
			defer group.Done()
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			if response.Code != http.StatusOK {
				t.Errorf("readiness status = %d, want %d", response.Code, http.StatusOK)
			}
		}()
	}
	group.Wait()
	assert.Equal(t, 32, checker.readyCalls())
}

// TestRunClosesPoolOnCancellation verifies server cancellation completes shutdown and closes its owned readiness checker.
func TestRunClosesPoolOnCancellation(t *testing.T) {
	// Start on a test-owned listener, cancel serving, and bound the wait for checker cleanup.
	checker := &fakeChecker{}
	server := New(testConfig(), checker)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.RunListener(ctx, listener) }()
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
		assert.True(t, checker.isClosed())
	case <-time.After(time.Second):
		t.Fatal("server did not stop within the shutdown deadline")
	}
}

// TestRunListenerRejectsListenerFailure verifies transport startup failures propagate and release the owned readiness checker.
func TestRunListenerRejectsListenerFailure(t *testing.T) {
	// Pass an already-closed listener to force serving failure after listener construction has succeeded.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())
	server := New(testConfig(), &fakeChecker{})
	err = server.RunListener(context.Background(), listener)
	require.Error(t, err)
	assert.True(t, server.checker.(*fakeChecker).isClosed())
}

// TestDrainRefusesNewAdmission verifies drain rejects new API work with availability retry advice.
func TestDrainRefusesNewAdmission(t *testing.T) {
	// Register otherwise successful work, then drain before its first admission attempt.
	server := New(testConfig(), &fakeChecker{})
	server.api.GET("/test-admission", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	server.Drain()
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/test-admission", nil))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
}

// TestRouteInventoryRegistersReadOnlyMethods verifies the installed route inventory exposes only GET and HEAD operations.
func TestRouteInventoryRegistersReadOnlyMethods(t *testing.T) {
	// Enumerate expected versioned paths independently from the router's installed method/path inventory.
	server := artifactTestServer(artifactFixture())
	expectedPaths := []string{
		"/v1/registry",
		"/v1/releases",
		"/v1/releases/:schemaVersion",
		"/v1/releases/:schemaVersion/manifest",
		"/v1/changes",
		"/v1/releases/:schemaVersion/artifacts/:kind/:artifactType",
		"/v1/releases/:schemaVersion/artifacts",
		"/v1/artifacts/:artifactRevision/metadata",
		"/v1/artifacts/:artifactRevision/resources/:resourceName",
		"/v1/artifacts/:artifactRevision",
		"/v1/resources/:kind/:artifactType/:artifactRevision",
		"/v1/releases/:schemaVersion/resolve",
		"/v1/artifact-kinds/:kind/:artifactType/history",
		"/v1/releases/:schemaVersion/schemas/:artifactType/source-mappings/packages",
		"/v1/releases/:schemaVersion/schemas/:artifactType/source-mappings",
		"/v1/releases/:schemaVersion/source-mappings/:artifactType/package",
		"/v1/releases/:schemaVersion/source-mappings/:artifactType",
		"/v1/releases/:schemaVersion/schemas/:artifactType/contexts",
		"/v1/releases/:schemaVersion/schemas/:artifactType/package",
		"/v1/releases/:schemaVersion/schemas/:artifactType/content",
		"/v1/releases/:schemaVersion/schemas/:artifactType/stores",
		"/v1/releases/:schemaVersion/schemas/:artifactType",
		"/v1/releases/:schemaVersion/schemas",
		"/v1/releases/:schemaVersion/source-mappings",
	}

	// Check both permitted methods and complete paired registration, including probes outside the versioned API group.
	routes := make(map[string]struct{})
	for _, route := range server.engine.Routes() {
		routes[route.Method+" "+route.Path] = struct{}{}
		if strings.HasPrefix(route.Path, "/v1/") {
			assert.Contains(t, []string{http.MethodGet, http.MethodHead}, route.Method)
		}
	}
	for _, path := range expectedPaths {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			_, ok := routes[method+" "+path]
			assert.Truef(t, ok, "missing %s %s", method, path)
		}
	}
	assert.Len(t, expectedPaths, 24)
	for _, path := range []string{"/healthz", "/readyz"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			_, ok := routes[method+" "+path]
			assert.Truef(t, ok, "missing %s %s", method, path)
		}
	}

	assert.Len(t, routes, 52)
}

// TestShutdownForceClosesTransportAfterDeadline verifies unresponsive handlers cannot extend shutdown beyond its configured deadline.
func TestShutdownForceClosesTransportAfterDeadline(t *testing.T) {
	// Install a handler that ignores cancellation so only the configured shutdown deadline can release transport ownership.
	cfg := testConfig()
	cfg.Server.ShutdownTimeout = 20 * time.Millisecond
	checker := &fakeChecker{}
	server := New(cfg, checker)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	started := make(chan struct{})
	release := make(chan struct{})
	server.http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- server.RunListener(ctx, listener) }()
	responseErr := make(chan error, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String())
		if response != nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
		responseErr <- err
	}()
	// Cancel only after handling starts, then require forced transport failure and checker closure.
	<-started
	cancel()
	require.Error(t, <-done)
	close(release)
	require.Error(t, <-responseErr)
	assert.True(t, checker.isClosed())
}

// TestShutdownCancelsRequestContext verifies in-flight handlers receive cancellation when the server begins shutdown.
func TestShutdownCancelsRequestContext(t *testing.T) {
	// Observe cancellation inside an active transport request independently from the context controlling server lifetime.
	checker := &fakeChecker{}
	server := New(testConfig(), checker)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	started := make(chan struct{})
	canceled := make(chan struct{})
	server.http.Handler = http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
		close(canceled)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.RunListener(ctx, listener) }()
	go func() {
		_, _ = http.Get("http://" + listener.Addr().String())
	}()
	<-started
	cancel()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("request context was not cancelled")
	}
	require.NoError(t, <-done)
	assert.True(t, checker.isClosed())
}

// TestRunClosesCheckerOnBindFailure verifies a listener bind failure propagates and releases the readiness checker.
func TestRunClosesCheckerOnBindFailure(t *testing.T) {
	// Hold a loopback address open so startup fails deterministically before it can serve traffic.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, listener.Close()) })
	checker := &fakeChecker{}
	server := New(testConfig(), checker)
	server.http.Addr = listener.Addr().String()
	err = server.Run(t.Context())
	require.ErrorContains(t, err, "listen:")
	assert.True(t, checker.isClosed())
}

// TestRunStopsOnCancellation verifies normal cancellation returns successfully and closes owned readiness resources.
func TestRunStopsOnCancellation(t *testing.T) {
	// Supply an already-canceled lifetime context and require successful bounded startup/shutdown cleanup.
	checker := &fakeChecker{}
	server := New(testConfig(), checker)
	server.http.Addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.NoError(t, server.Run(ctx))
	assert.True(t, checker.isClosed())
}

// testConfig supplies bounded server lifetimes and admission settings for deterministic lifecycle and route tests.
func testConfig() introspection.Config {
	// Use loopback ephemeral listeners, one admission slot, and short explicit budgets without external configuration.
	return introspection.Config{
		Server: introspection.ServerConfig{
			Host:                  "127.0.0.1",
			Port:                  0,
			MaxRequestTargetBytes: 16 * 1024,
			MaxHeaderFieldBytes:   8 * 1024,
			MaxHeaderBytes:        32 * 1024,
			MaxQueryValueBytes:    8 * 1024,
			ReadHeaderTimeout:     time.Second,
			ReadTimeout:           time.Second,
			WriteTimeout:          time.Second,
			IdleTimeout:           time.Second,
			ShutdownTimeout:       time.Second,
		},
		Database:  introspection.DatabaseConfig{QueryTimeout: time.Second},
		Admission: introspection.AdmissionConfig{MaxInFlight: 1, RetryInterval: time.Second},
	}
}
