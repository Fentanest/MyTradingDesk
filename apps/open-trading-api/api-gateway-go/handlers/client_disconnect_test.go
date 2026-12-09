package handlers

// Real-TCP tests for the client-disconnect middleware and the refresh flight
// protection. app.Test() uses an in-memory connection that is not a
// syscall.Conn, so these tests must dial a real listener to exercise the
// watcher and keep-alive/pipelining behavior.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func startTCPApp(t *testing.T, configure func(*fiber.App)) (net.Listener, func()) {
	t.Helper()
	app := fiber.New(fiber.Config{ReadTimeout: 30 * time.Second})
	configure(app)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	return ln, func() { _ = app.Shutdown() }
}

func rawHTTPRequest(method, path, body string) []byte {
	return []byte(fmt.Sprintf("%s %s HTTP/1.1\r\nHost: gateway.test\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s",
		method, path, len(body), body))
}

func readHTTPResponse(t *testing.T, reader *bufio.Reader) *http.Response {
	t.Helper()
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	response.Body = io.NopCloser(strings.NewReader(string(body)))
	return response
}

func TestClientDisconnectProjectionStopsOnTCPClose(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	// The production registrar fixes calculatedAt at time.Now(), so the market
	// calendar proof must cover today's KST date.
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{time.Now().In(kstZone).Format("20060102"): calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}

	var calls atomic.Int32
	entered := make(chan struct{})
	stopped := make(chan struct{})
	var enterOnce, stopOnce sync.Once
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		enterOnce.Do(func() { close(entered) })
		<-r.Context().Done()
		stopOnce.Do(func() { close(stopped) })
	}))
	defer core.Close()
	deps.RustEngine = core.URL

	handlerSignaled := make(chan struct{}, 1)
	ln, shutdown := startTCPApp(t, func(app *fiber.App) {
		app.Use(func(c *fiber.Ctx) error {
			err := c.Next()
			if c.Method() == http.MethodPost && c.Path() == "/api/portfolio/projection" {
				select {
				case handlerSignaled <- struct{}{}:
				default:
				}
			}
			return err
		})
		RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	})
	defer shutdown()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(n14IProjectionRequest(ref, "J", "kr", "J", "open"))
	if _, err = conn.Write(rawHTTPRequest(http.MethodPost, "/api/portfolio/projection", string(raw))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("projection never reached core-engine")
	}
	_ = conn.Close()

	select {
	case <-stopped:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("core-engine request was not canceled on TCP close")
	}
	// The outer middleware signals only after the projection handler returned,
	// so reading the close cache below cannot race with the handler.
	select {
	case <-handlerSignaled:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("projection handler did not finish")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("core-engine calls after disconnect=%d, want 1", got)
	}
	if len(deps.projectionCloses.entries) != 0 {
		t.Fatalf("cancelled close lookup was cached: %v", deps.projectionCloses.entries)
	}
}

func TestClientDisconnectKeepAliveAndPipelining(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	n14IEnableFixturePricing(t, deps, ref)
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	quoted := at.Format(time.RFC3339Nano)
	request := projectionRequest{AccountRef: ref, VenueAxis: "J", ValuationBasis: "strict",
		Prices: []projectionPriceRequest{{Market: "kr", Symbol: "005930", Price: "100000", QuotedAt: &quoted, Axis: "J"}}}
	body, _ := json.Marshal(request)
	payload := string(body)

	ln, shutdown := startTCPApp(t, func(app *fiber.App) {
		RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	})
	defer shutdown()

	t.Run("keep-alive", func(t *testing.T) {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		for i := 0; i < 2; i++ {
			if _, err := conn.Write(rawHTTPRequest(http.MethodPost, "/api/portfolio/projection", payload)); err != nil {
				t.Fatal(err)
			}
			if response := readHTTPResponse(t, reader); response.StatusCode != http.StatusOK {
				t.Fatalf("request %d status=%d", i+1, response.StatusCode)
			}
		}
	})

	t.Run("pipelining", func(t *testing.T) {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		requester := rawHTTPRequest(http.MethodPost, "/api/portfolio/projection", payload)
		// Both requests hit the wire before the first response is read.
		if _, err := conn.Write(append(append([]byte{}, requester...), requester...)); err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(conn)
		for i := 0; i < 2; i++ {
			if response := readHTTPResponse(t, reader); response.StatusCode != http.StatusOK {
				t.Fatalf("pipelined request %d status=%d", i+1, response.StatusCode)
			}
		}
	})
}

func TestClientDisconnectWatcherStopsAfterRequests(t *testing.T) {
	var entered atomic.Int32
	enteredCh := make(chan struct{}, 16)
	ln, shutdown := startTCPApp(t, func(app *fiber.App) {
		app.Get("/api/portfolio/performance", cancelOnClientDisconnect, func(c *fiber.Ctx) error {
			if c.Get("X-Block") == "1" {
				entered.Add(1)
				enteredCh <- struct{}{}
				<-c.UserContext().Done()
				entered.Add(-1)
			}
			return c.SendStatus(http.StatusOK)
		})
	})
	defer shutdown()

	// Keep idle keep-alive connections open so their serveConn goroutines are
	// already in the baseline. A watcher that outlives the request shows up as a
	// delta while the connections stay open.
	const keepOpen = 6
	conns := make([]net.Conn, 0, keepOpen)
	readers := make([]*bufio.Reader, 0, keepOpen)
	for i := 0; i < keepOpen; i++ {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
		readers = append(readers, bufio.NewReader(conn))
	}
	defer func() {
		for _, conn := range conns {
			_ = conn.Close()
		}
	}()
	// Warm each connection so the server has accepted all of them and one
	// watcher already ran; the baseline then contains the steady serveConn set.
	for i := 0; i < keepOpen; i++ {
		if _, err := conns[i].Write(rawHTTPRequest(http.MethodGet, "/api/portfolio/performance", "")); err != nil {
			t.Fatal(err)
		}
		if response := readHTTPResponse(t, readers[i]); response.StatusCode != http.StatusOK {
			t.Fatalf("warmup request %d status=%d", i+1, response.StatusCode)
		}
	}

	normalBatch := func() {
		t.Helper()
		for i := 0; i < keepOpen; i++ {
			request := rawHTTPRequest(http.MethodGet, "/api/portfolio/performance", "")
			if _, err := conns[i].Write(request); err != nil {
				t.Fatal(err)
			}
			if response := readHTTPResponse(t, readers[i]); response.StatusCode != http.StatusOK {
				t.Fatalf("normal request %d status=%d", i+1, response.StatusCode)
			}
		}
	}
	disconnectBatch := func() {
		t.Helper()
		for i := 0; i < 4; i++ {
			conn, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			request := []byte("GET /api/portfolio/performance HTTP/1.1\r\nHost: gateway.test\r\nX-Block: 1\r\nConnection: close\r\n\r\n")
			if _, err := conn.Write(request); err != nil {
				t.Fatal(err)
			}
			select {
			case <-enteredCh:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("blocking handler never started")
			}
			_ = conn.Close()
		}
		waitUntil(t, func() bool { return entered.Load() == 0 })
	}

	// Warm the same normal and disconnect sequences so fasthttp's lazily grown
	// worker pool is already in the baseline.
	disconnectBatch()
	baseline := stableGoroutines(t)

	// Normal completions keep each connection open; a leaked watcher would stay
	// blocked in rawConn.Read, leaving one goroutine per connection.
	normalBatch()
	if got := goroutinesAtMost(t, baseline+1); got > baseline+1 {
		t.Fatalf("watcher goroutines leaked after normal requests: baseline=%d after=%d", baseline, got)
	}

	// Forced disconnects: the handler waits for cancellation, the client closes.
	disconnectBatch()
	if got := goroutinesAtMost(t, baseline+1); got > baseline+1 {
		t.Fatalf("watcher goroutines leaked after disconnects: baseline=%d after=%d", baseline, got)
	}
}

// stableGoroutines waits until the count stops changing for a short window and
// returns that steady value.
func stableGoroutines(t *testing.T) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	last := runtime.NumGoroutine()
	stableSince := time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		current := runtime.NumGoroutine()
		if current != last {
			last = current
			stableSince = time.Now()
			continue
		}
		if time.Since(stableSince) >= 100*time.Millisecond {
			return last
		}
	}
	return runtime.NumGoroutine()
}

// goroutinesAtMost waits up to 5s for the count to reach limit. A watcher leak
// stays above it for the whole window and is reported.
func goroutinesAtMost(t *testing.T, limit int) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if current := runtime.NumGoroutine(); current <= limit {
			return current
		}
		time.Sleep(10 * time.Millisecond)
	}
	return runtime.NumGoroutine()
}

func waitUntil(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(testWaitLimit(t))
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before the deadline")
}

type overviewBlockingSource struct {
	started  chan struct{}
	canceled chan struct{}
	calls    atomic.Int32
	once     sync.Once
}

func (source *overviewBlockingSource) Broker() string { return "kiwoom" }
func (source *overviewBlockingSource) Fetch(ctx context.Context, _ portfoliomodel.Request) (portfoliomodel.SourceAccount, error) {
	source.calls.Add(1)
	source.once.Do(func() { close(source.started) })
	<-ctx.Done()
	close(source.canceled)
	return portfoliomodel.SourceAccount{}, ctx.Err()
}

func TestClientDisconnectOverviewStopsOnTCPClose(t *testing.T) {
	deps, _, _ := pricingFixtureDeps(t)
	source := &overviewBlockingSource{started: make(chan struct{}), canceled: make(chan struct{})}
	service := portfoliomodel.NewService([]portfoliomodel.Source{source}, []byte("0123456789abcdef0123456789abcdef"), time.Now)
	deps.Portfolio = service
	deps.PortfolioRefresh = portfoliomodel.NewRefreshCoordinator(service, portfoliomodel.NewOverviewStore(t.TempDir()), time.Now)

	ln, shutdown := startTCPApp(t, func(app *fiber.App) {
		RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	})
	defer shutdown()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write([]byte("GET /api/portfolio/overview HTTP/1.1\r\nHost: gateway.test\r\nConnection: keep-alive\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-source.started:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("overview never started the broker read")
	}
	_ = conn.Close()

	select {
	case <-source.canceled:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("broker read was not canceled on TCP close")
	}
	if got := source.calls.Load(); got != 1 {
		t.Fatalf("broker calls=%d, want 1", got)
	}
}

func clientDisconnectHandlers(route fiber.Route) int {
	count := 0
	for _, handler := range route.Handlers {
		fn := runtime.FuncForPC(reflect.ValueOf(handler).Pointer())
		if fn != nil && strings.HasSuffix(fn.Name(), ".cancelOnClientDisconnect") {
			count++
		}
	}
	return count
}

// The middleware must stay route-level: group.Use would also wrap the operator
// mutations that share the /api/portfolio prefix.
func TestClientDisconnectRouteScope(t *testing.T) {
	deps, _, _ := pricingFixtureDeps(t)
	app := fiber.New()
	api := app.Group("/api")
	RegisterPortfolioPublic(api.Group("/portfolio"), deps)
	RegisterPortfolio(api.Group("/portfolio"), deps)
	RegisterWS(app, deps)
	RegisterFillStreamInternal(app, deps)
	RegisterOrders(api.Group("/domestic-stock/order"), deps)

	expected := map[string]bool{
		"POST /api/portfolio/projection":            true,
		"GET /api/portfolio/pricing/settings":       true,
		"GET /api/portfolio/pricing/order-schedule": true,
		"GET /api/portfolio/public-performance":     true,
		"GET /api/portfolio/snapshots":              true,
		"GET /api/portfolio/overview":               true,
		"GET /api/portfolio/performance":            true,
	}
	found := map[string]bool{}
	headFound := map[string]bool{}
	seen := map[string]bool{}
	for _, route := range app.GetRoutes(true) {
		key := route.Method + " " + route.Path
		seen[key] = true
		count := clientDisconnectHandlers(route)
		if count > 1 {
			t.Fatalf("%s has %d disconnect middlewares", key, count)
		}
		if count == 0 {
			continue
		}
		if route.Method == fiber.MethodHead {
			// Fiber mirrors every GET route as HEAD; that is the same read-only
			// surface, not an extra listener.
			headFound[route.Path] = true
			continue
		}
		found[key] = true
	}
	if !reflect.DeepEqual(found, expected) {
		t.Fatalf("disconnect middleware route set:\n got %v\nwant %v", found, expected)
	}
	headExpected := map[string]bool{}
	for key := range expected {
		if strings.HasPrefix(key, "GET ") {
			headExpected[strings.TrimPrefix(key, "GET ")] = true
		}
	}
	if !reflect.DeepEqual(headFound, headExpected) {
		t.Fatalf("HEAD mirror set:\n got %v\nwant %v", headFound, headExpected)
	}
	for _, key := range []string{
		"POST /api/portfolio/snapshots/capture",
		"PATCH /api/portfolio/pricing/settings/:account_ref/rows/:row_id",
		"DELETE /api/portfolio/pricing/settings/:account_ref/rows/:row_id",
		"DELETE /api/portfolio/pricing/settings/:account_ref/overrides",
		"PATCH /api/portfolio/pricing/settings/:account_ref/profile",
		"POST /api/domestic-stock/order/execute",
		"GET /api/realtime",
		"GET " + fillStreamPath,
	} {
		if !seen[key] {
			t.Fatalf("route %q was not registered", key)
		}
		if found[key] {
			t.Fatalf("read-only middleware leaked onto %q", key)
		}
	}
}
