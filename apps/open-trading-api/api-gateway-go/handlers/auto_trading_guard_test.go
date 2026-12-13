package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestAutoTradingActivationPathsRejectNonStockAndOverCap(t *testing.T) {
	root := t.TempDir()
	writeProductGuardSymbols(t, root)
	writeELWCatalog(t, root, []DomesticELWMaster{{Code: "57JBHH", Name: "테스트ELW"}})

	var writes atomic.Int32
	storedStocks := `[{"code":"57JBHH","exchange":"kospi"}]`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"status":"success","data":{"config":{"stocks":`+storedStocks+`}}}`)
			return
		}
		writes.Add(1)
		_, _ = io.WriteString(w, `{"status":"success"}`)
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: upstream.URL, DataRoot: root})
	post := func(path, payload string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/auto-trading/dry-run"+path, bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 1) upsert with ELW stock.
	if status, body := post("/jobs", `{"name":"j","stocks":[{"code":"005930","exchange":"kospi"},{"code":"57JBHH","exchange":"kospi"}]}`); status != 422 || !strings.Contains(body, "ELW") {
		t.Fatalf("upsert ELW: %d %s", status, body)
	}
	// 2) 51 stocks rejected with 400; 50 allowed.
	build := func(n int) string {
		rows := make([]string, n)
		for i := range rows {
			rows[i] = fmt.Sprintf(`{"code":"%06d","exchange":"kospi"}`, 100+i)
		}
		raw, _ := json.Marshal(map[string]any{"name": "j", "stocks": json.RawMessage("[" + strings.Join(rows, ",") + "]")})
		return string(raw)
	}
	if status, body := post("/jobs", build(51)); status != 400 || !strings.Contains(body, "최대 50종목") {
		t.Fatalf("51 stocks: %d %s", status, body)
	}
	if status, body := post("/jobs", build(50)); status != 200 {
		t.Fatalf("50 stocks must pass: %d %s", status, body)
	}
	before := writes.Load()
	// 3) start / 4) run-now with stored ELW stock.
	for _, path := range []string{"/jobs/job-1/start", "/jobs/job-1/run-now"} {
		if status, body := post(path, `{}`); status != 422 || !strings.Contains(body, "ELW") {
			t.Fatalf("%s stored ELW: %d %s", path, status, body)
		}
	}
	if writes.Load() != before {
		t.Fatalf("rejected activation reached the engine")
	}
	// stored over-cap job also blocked.
	rows := make([]string, 51)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"code":"%06d","exchange":"kospi"}`, 100+i)
	}
	storedStocks = "[" + strings.Join(rows, ",") + "]"
	if status, body := post("/jobs/job-1/start", `{}`); status != 400 {
		t.Fatalf("start over cap: %d %s", status, body)
	}
	// listed stock passes.
	storedStocks = `[{"code":"005930","exchange":"kospi"}]`
	if status, body := post("/jobs/job-1/run-now", `{}`); status != 200 {
		t.Fatalf("listed stock run-now: %d %s", status, body)
	}
}

func TestAutoTradingStartFailsClosedWhenStoredJobLookupFails(t *testing.T) {
	var writes atomic.Int32
	getStatus, getBody := http.StatusInternalServerError, `{"status":"error","message":"저장소 손상"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			w.WriteHeader(getStatus)
			_, _ = io.WriteString(w, getBody)
			return
		}
		writes.Add(1)
		_, _ = io.WriteString(w, `{"status":"success"}`)
	}))
	defer upstream.Close()
	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: upstream.URL, DataRoot: t.TempDir()})
	post := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/auto-trading/dry-run/jobs/job-1/start", bytes.NewBufferString(`{}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if status := post(); status != http.StatusBadGateway || writes.Load() != 0 {
		t.Fatalf("500 lookup must fail closed: %d writes=%d", status, writes.Load())
	}
	getStatus, getBody = http.StatusOK, `{"status":"error","message":"작업을 찾을 수 없습니다"}`
	if status := post(); status != http.StatusOK || writes.Load() != 1 {
		t.Fatalf("unknown job passes through to engine: %d writes=%d", status, writes.Load())
	}
}

func TestAutoTradingCapCountsUniqueNormalizedCodes(t *testing.T) {
	d := &Deps{DataRoot: t.TempDir()}
	rows := make([]map[string]any, 0, 60)
	for i := 0; i < 60; i++ {
		rows = append(rows, map[string]any{"code": " 005930 ", "exchange": "kospi"})
	}
	if err := guardWatchBotStocks(d, rows); err != nil {
		t.Fatalf("duplicates collapse below the cap: %v", err)
	}
}
