package handlers

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestRegisterContextServiceBundleProxiesQuery(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/api/context/kr/005930/bundle" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("analysis_date"); got != "2026-05-23" {
			t.Fatalf("expected analysis_date query passthrough, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","ticker":"005930"}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/context/kr/005930/bundle?analysis_date=2026-05-23", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("bundle proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"ticker":"005930"`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceRefreshProxiesPost(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/api/context/us/NVDA/refresh" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("analysis_date"); got != "2026-05-23" {
			t.Fatalf("expected analysis_date query passthrough, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","refreshed":true}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodPost, "/api/context/us/NVDA/refresh?analysis_date=2026-05-23", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("refresh proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"refreshed":true`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServicePrefetchProxiesPost(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/api/context/kr/005930/prefetch" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("analysis_date"); got != "2026-05-23" {
			t.Fatalf("expected analysis_date query passthrough, got %q", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body failed: %v", err)
		}
		if !bytes.Contains(body, []byte(`"scopes":["financials","reports"]`)) {
			t.Fatalf("unexpected body: %s", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","warmed_scopes":["financials","reports"]}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/context/kr/005930/prefetch?analysis_date=2026-05-23",
		bytes.NewBufferString(`{"scopes":["financials","reports"]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("prefetch proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"warmed_scopes":["financials","reports"]`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceHealthProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/health" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"context-service"}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/context/health", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("health proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"service":"context-service"`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceHealthSourcesProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/health/sources" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","markets":{"kr":{"reports":["thinkpool"]}}}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/context/health/sources", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("health/sources proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"markets"`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceHealthBoardProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/health/board" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","markets":{"kr":{"reports":[{"source":"ThinkPool"}]}},"profiles":{"us":{"panel":{"company_news_limit":11}}}}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/context/health/board", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("health/board proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"company_news_limit":11`)) || !bytes.Contains(body, []byte(`"markets"`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceHealthProfilesProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/health/profiles" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","profiles":{"us":{"panel":{"company_news_limit":11}}}}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/context/health/profiles", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("health/profiles proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"company_news_limit":11`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceSourceAliasProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/sources/kr/005930/reports" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("analysis_date"); got != "2026-05-23" {
			t.Fatalf("expected analysis_date query passthrough, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","kind":"broker_reports"}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/context/sources/kr/005930/reports?analysis_date=2026-05-23", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("source alias proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"kind":"broker_reports"`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterContextServiceRetriesTransportErrors(t *testing.T) {
	placeholder, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen placeholder failed: %v", err)
	}
	addr := placeholder.Addr().String()
	if err := placeholder.Close(); err != nil {
		t.Fatalf("close placeholder failed: %v", err)
	}

	var attempts int
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			if r.Method != http.MethodGet {
				t.Fatalf("expected GET, got %s", r.Method)
			}
			if r.URL.String() != "/api/context/kr/005930/bundle?analysis_date=2026-05-23" {
				t.Fatalf("unexpected url: %s", r.URL.String())
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","retried":true}`))
		}),
	}
	// The upstream comes up right after the first attempt was refused, so the
	// proxy must retry, however slowly the host runs (no sleep decides it).
	var startUpstream sync.Once
	baseClient := httpClientFactory
	httpClientFactory = func(timeout time.Duration) *http.Client {
		client := baseClient(timeout)
		next := client.Transport
		if next == nil {
			next = http.DefaultTransport
		}
		client.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
			response, err := next.RoundTrip(r)
			if err != nil && r.URL.Host == addr {
				startUpstream.Do(func() {
					ln, listenErr := net.Listen("tcp", addr)
					if listenErr != nil {
						t.Errorf("listen upstream failed: %v", listenErr)
						return
					}
					go func() { _ = srv.Serve(ln) }()
				})
			}
			return response, err
		})
		return client
	}
	t.Cleanup(func() {
		httpClientFactory = baseClient
		_ = srv.Shutdown(context.Background())
	})

	app := fiber.New()
	RegisterContextService(app.Group("/api/context"), &Deps{ContextService: "http://" + addr})

	req := httptest.NewRequest(http.MethodGet, "/api/context/kr/005930/bundle?analysis_date=2026-05-23", nil)
	start := time.Now()
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("bundle retry proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if attempts != 1 {
		t.Fatalf("expected 1 successful upstream request after retry, got %d", attempts)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("expected retry delay to be observable, got elapsed=%s", elapsed)
	}
	if !bytes.Contains(body, []byte(`"retried":true`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}
