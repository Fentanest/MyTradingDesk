package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func wtsStorageFixture(t *testing.T, runningStrategy string) (*fiber.App, *Deps) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/strategy/validate":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			source, _ := body["yaml"].(string)
			if strings.Contains(source, "reject-document") {
				io.WriteString(w, `{"status":"success","report":{"valid":false,"errors":["invalid strategy"],"warnings":[]}}`)
				return
			}
			io.WriteString(w, `{"status":"success","report":{"valid":true,"errors":[],"warnings":[]}}`)
		case "/api/auto-trading/jobs":
			if runningStrategy != "" && r.URL.Query().Get("workspace_kind") == "dry-run" && r.URL.Query().Get("mode") == "vps" {
				json.NewEncoder(w).Encode(map[string]any{
					"status": "success",
					"data": map[string]any{
						"jobs": []map[string]any{
							{"strategy_id": runningStrategy, "enabled": true, "status": "running"},
						},
					},
				})
				return
			}
			io.WriteString(w, `{"status":"success","data":{"jobs":[]}}`)
		default:
			t.Errorf("unexpected RPC %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	d := &Deps{DataRoot: t.TempDir(), RustEngine: server.URL}
	app := fiber.New()
	RegisterStrategies(app.Group("/api/strategies"), d)
	return app, d
}

func wtsStorageYAML(id, name string) string {
	return "version: '1.2'\nmetadata: {name: " + name + ", custom_note: preserved}\nstrategy: {id: " + id + ", entry: {logic: AND, conditions: []}}\nui: {canvas: {zoom: 2}}\n"
}

func wtsStorageRequest(t *testing.T, app *fiber.App, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	return resp.StatusCode, result
}

func TestWTSStrategyCRUDHistoryAndCAS(t *testing.T) {
	app, _ := wtsStorageFixture(t, "")
	v1 := wtsStorageYAML("saved", "v1")
	status, res := wtsStorageRequest(t, app, "PUT", "/api/strategies/saved/yaml", strategySaveRequest{YAMLContent: v1})
	if status != 200 {
		t.Fatalf("create %d %+v", status, res)
	}
	status, res = wtsStorageRequest(t, app, "GET", "/api/strategies/saved/yaml", nil)
	data := res["data"].(map[string]any)
	if status != 200 || data["yaml"] != v1 || data["source_sha256"] != strategySHA(v1) || data["readonly"] != false || data["template"] != false {
		t.Fatalf("readback %+v", res)
	}

	// Invalid document rejected with 422
	h1 := strategySHA(v1)
	if status, res = wtsStorageRequest(t, app, "PUT", "/api/strategies/saved/yaml", strategySaveRequest{YAMLContent: wtsStorageYAML("saved", "reject-document"), ExpectedSHA256: &h1}); status != 422 || res["error_code"] != "STRATEGY_DOCUMENT_INVALID" {
		t.Fatalf("invalid %d %+v", status, res)
	}

	// CAS race: only 1 succeeds
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, name := range []string{"v2a", "v2b"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			s, _ := wtsStorageRequest(t, app, "PUT", "/api/strategies/saved/yaml", strategySaveRequest{YAMLContent: wtsStorageYAML("saved", name), ExpectedSHA256: &h1})
			codes <- s
		}(name)
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for c := range codes {
		counts[c]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("CAS race %+v", counts)
	}

	// Version history & restore
	_, curRes := wtsStorageRequest(t, app, "GET", "/api/strategies/saved/yaml", nil)
	curHash := curRes["data"].(map[string]any)["source_sha256"].(string)
	status, histRes := wtsStorageRequest(t, app, "GET", "/api/strategies/saved/versions", nil)
	versions := histRes["data"].(map[string]any)["versions"].([]any)
	if status != 200 || len(versions) != 1 {
		t.Fatalf("versions %d %+v", status, histRes)
	}
	vid := versions[0].(map[string]any)["version_id"].(string)
	if status, _ = wtsStorageRequest(t, app, "POST", "/api/strategies/saved/versions/"+vid+"/restore", map[string]any{"expected_sha256": curHash}); status != 200 {
		t.Fatalf("restore %d", status)
	}

	// Delete with CAS + empty body checks
	status, _ = wtsStorageRequest(t, app, "DELETE", "/api/strategies/saved/yaml", map[string]any{"expected_sha256": strings.Repeat("a", 64)})
	if status != 409 {
		t.Fatalf("delete conflict %d", status)
	}
	status, res = wtsStorageRequest(t, app, "DELETE", "/api/strategies/saved/yaml", map[string]any{"expected_sha256": h1})
	if status != 200 || res["success"] != true {
		t.Fatalf("delete %d %+v", status, res)
	}
	status, _ = wtsStorageRequest(t, app, "DELETE", "/api/strategies/saved/yaml", nil)
	if status != 404 {
		t.Fatalf("missing delete %d", status)
	}
	// Restore deleted strategy from pre-delete snapshot with expected_sha256: null
	delHistStatus, delHistRes := wtsStorageRequest(t, app, "GET", "/api/strategies/saved/versions", nil)
	delVersions := delHistRes["data"].(map[string]any)["versions"].([]any)
	if delHistStatus != 200 || len(delVersions) < 1 {
		t.Fatalf("post-delete versions %d %+v", delHistStatus, delHistRes)
	}
	lastVid := delVersions[0].(map[string]any)["version_id"].(string)
	if status, res := wtsStorageRequest(t, app, "POST", "/api/strategies/saved/versions/"+lastVid+"/restore", map[string]any{"expected_sha256": nil}); status != 200 || res["success"] != true {
		t.Fatalf("restore deleted strategy %d %+v", status, res)
	}
	if status, _ := wtsStorageRequest(t, app, "GET", "/api/strategies/saved/yaml", nil); status != 200 {
		t.Fatalf("restored strategy missing %d", status)
	}
}

func TestWTSStrategyBlocksRunningWatchBotAndTemplates(t *testing.T) {
	app, d := wtsStorageFixture(t, "live_bot_strat")
	// Write a pre-existing strategy file
	dir := strategiesDir(d)
	os.MkdirAll(dir, 0o755)
	src := wtsStorageYAML("live_bot_strat", "active")
	os.WriteFile(filepath.Join(dir, "live_bot_strat.kis.yaml"), []byte(src), 0o644)
	h := strategySHA(src)

	if status, res := wtsStorageRequest(t, app, "PUT", "/api/strategies/live_bot_strat/yaml", strategySaveRequest{YAMLContent: wtsStorageYAML("live_bot_strat", "updated"), ExpectedSHA256: &h}); status != 409 || res["error_code"] != "STRATEGY_IN_USE" {
		t.Fatalf("running overwrite %d %+v", status, res)
	}
	if status, res := wtsStorageRequest(t, app, "DELETE", "/api/strategies/live_bot_strat/yaml", map[string]any{"expected_sha256": h}); status != 409 || res["error_code"] != "STRATEGY_IN_USE" {
		t.Fatalf("running delete %d %+v", status, res)
	}

	// Verify real template protection (PUT and DELETE return 403 STRATEGY_TEMPLATE_READONLY)
	tmpWD := t.TempDir()
	tplDir := filepath.Join(tmpWD, "backtester", "templates")
	if err := os.MkdirAll(tplDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tplYAML := wtsStorageYAML("builtin_tpl", "template")
	if err := os.WriteFile(filepath.Join(tplDir, "builtin_tpl.kis.yaml"), []byte(tplYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmpWD)
	if status, res := wtsStorageRequest(t, app, "PUT", "/api/strategies/builtin_tpl/yaml", strategySaveRequest{YAMLContent: tplYAML}); status != 403 || res["error_code"] != "STRATEGY_TEMPLATE_READONLY" {
		t.Fatalf("template overwrite %d %+v", status, res)
	}
	if status, res := wtsStorageRequest(t, app, "DELETE", "/api/strategies/builtin_tpl/yaml", nil); status != 403 || res["error_code"] != "STRATEGY_TEMPLATE_READONLY" {
		t.Fatalf("template delete %d %+v", status, res)
	}
}

func TestMINOR6AutoTradingJobsAndStartSerializeWithStrategyStoreMu(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"success","data":{}}`)
	}))
	t.Cleanup(server.Close)
	d := &Deps{DataRoot: t.TempDir(), RustEngine: server.URL}
	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), d)

	// POST /jobs and POST /jobs/:id/start must wait while strategyStoreMu is held
	for _, path := range []string{"/api/auto-trading/dry-run/jobs", "/api/auto-trading/dry-run/jobs/j1/start"} {
		strategyStoreMu.Lock()
		done := make(chan int, 1)
		go func(p string) {
			status, _ := wtsStorageRequest(t, app, "POST", p, map[string]any{"enabled": false})
			done <- status
		}(path)

		select {
		case s := <-done:
			strategyStoreMu.Unlock()
			t.Fatalf("expected %s to block on strategyStoreMu, but completed with %d", path, s)
		case <-time.After(40 * time.Millisecond):
		}
		strategyStoreMu.Unlock()
		if s := <-done; s != 200 {
			t.Fatalf("%s expected 200 after unlock, got %d", path, s)
		}
	}

	// POST /jobs/:id/run-now must NOT acquire strategyStoreMu
	strategyStoreMu.Lock()
	defer strategyStoreMu.Unlock()
	done := make(chan int, 1)
	go func() {
		status, _ := wtsStorageRequest(t, app, "POST", "/api/auto-trading/dry-run/jobs/j1/run-now", map[string]any{})
		done <- status
	}()
	select {
	case s := <-done:
		if s != 200 {
			t.Fatalf("run-now expected 200, got %d", s)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("run-now blocked on strategyStoreMu when it should not")
	}
}

func TestR4MINOR2ConcurrentStartRequestsRunInParallelUnderRLock(t *testing.T) {
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"success","data":{}}`)
	}))
	t.Cleanup(server.Close)
	d := &Deps{DataRoot: t.TempDir(), RustEngine: server.URL}
	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), d)

	done := make(chan int, 2)
	for _, path := range []string{"/api/auto-trading/dry-run/jobs/j1/start", "/api/auto-trading/dry-run/jobs/j2/start"} {
		go func(p string) {
			status, _ := wtsStorageRequest(t, app, "POST", p, map[string]any{"enabled": true})
			done <- status
		}(path)
	}

	// Both start requests must reach upstream simultaneously (proving shared RLock concurrency).
	for i := 0; i < 2; i++ {
		select {
		case <-arrived:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatalf("expected 2 concurrent POST /jobs/:id/start requests to run in parallel under RLock, only %d arrived", i)
		}
	}
	close(release)
	for i := 0; i < 2; i++ {
		if s := <-done; s != 200 {
			t.Fatalf("concurrent start %d returned %d", i, s)
		}
	}
}

func TestR5MINOR2WaitingSaveDoesNotBlockSecondStartOrHistoryRead(t *testing.T) {
	j1Started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auto-trading/jobs/j1", "/api/auto-trading/jobs/j2":
			io.WriteString(w, `{"status":"success","data":{"job":{"stocks":[]}}}`)
		case "/api/auto-trading/jobs/j1/start":
			close(j1Started)
			time.Sleep(400 * time.Millisecond)
			io.WriteString(w, `{"status":"success","data":{}}`)
		case "/api/auto-trading/jobs/j2/start":
			io.WriteString(w, `{"status":"success","data":{}}`)
		case "/api/strategy/validate":
			io.WriteString(w, `{"status":"success","report":{"valid":true,"errors":[],"warnings":[]}}`)
		case "/api/auto-trading/jobs":
			io.WriteString(w, `{"status":"success","data":{"jobs":[]}}`)
		default:
			t.Errorf("unexpected RPC %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	d := &Deps{DataRoot: t.TempDir(), RustEngine: server.URL}
	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), d)
	RegisterStrategies(app.Group("/api/strategies"), d)

	// Seed existing strategy s1 (v1 -> v2 so history has 1 version)
	s1v1 := wtsStorageYAML("s1", "v1")
	if status, _ := wtsStorageRequest(t, app, "PUT", "/api/strategies/s1/yaml", strategySaveRequest{YAMLContent: s1v1}); status != 200 {
		t.Fatalf("seed s1 v1 failed: %d", status)
	}
	h1 := strategySHA(s1v1)
	s1v2 := wtsStorageYAML("s1", "v2")
	if status, _ := wtsStorageRequest(t, app, "PUT", "/api/strategies/s1/yaml", strategySaveRequest{YAMLContent: s1v2, ExpectedSHA256: &h1}); status != 200 {
		t.Fatalf("seed s1 v2 failed: %d", status)
	}
	h2 := strategySHA(s1v2)

	// t=0: start j1 (slow 400ms upstream)
	j1Done := make(chan int, 1)
	go func() {
		s, _ := wtsStorageRequest(t, app, "POST", "/api/auto-trading/dry-run/jobs/j1/start", map[string]any{"enabled": true})
		j1Done <- s
	}()
	select {
	case <-j1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("j1/start did not reach upstream")
	}

	// t=50ms: start PUT /api/strategies/s1/yaml (existing strategy waits for j1)
	time.Sleep(50 * time.Millisecond)
	s1PutDone := make(chan int, 1)
	go func() {
		s, _ := wtsStorageRequest(t, app, "PUT", "/api/strategies/s1/yaml", strategySaveRequest{
			YAMLContent:    wtsStorageYAML("s1", "v3"),
			ExpectedSHA256: &h2,
		})
		s1PutDone <- s
	}()

	// t=100ms: send j2/start, s1/versions, and new_s2 save — all must complete in <100ms
	// while j1 and s1 PUT are still waiting!
	time.Sleep(50 * time.Millisecond)
	select {
	case s := <-j1Done:
		t.Fatalf("j1 finished too early with %d", s)
	case s := <-s1PutDone:
		t.Fatalf("s1 PUT finished while j1 was still in flight: %d", s)
	default:
	}

	fastStart := time.Now()
	sJ2, _ := wtsStorageRequest(t, app, "POST", "/api/auto-trading/dry-run/jobs/j2/start", map[string]any{"enabled": true})
	if sJ2 != 200 {
		t.Fatalf("j2/start failed: %d", sJ2)
	}
	sVer, verBody := wtsStorageRequest(t, app, "GET", "/api/strategies/s1/versions", nil)
	if sVer != 200 {
		t.Fatalf("s1/versions failed: %d %+v", sVer, verBody)
	}
	sNew, newBody := wtsStorageRequest(t, app, "PUT", "/api/strategies/new_s2/yaml", strategySaveRequest{
		YAMLContent: wtsStorageYAML("new_s2", "fresh"),
	})
	if sNew != 200 {
		t.Fatalf("new_s2 save failed: %d %+v", sNew, newBody)
	}
	elapsed := time.Since(fastStart)
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("expected j2/start + s1/versions + new_s2 save to complete in <100ms while s1 PUT waits on j1, took %v", elapsed)
	}

	// Verify j1 and s1 PUT were still in-flight when fast calls completed
	select {
	case s := <-s1PutDone:
		t.Fatalf("s1 PUT should still be waiting on j1, finished early with %d", s)
	default:
	}

	// Both j1 and s1 PUT must finish cleanly once j1 completes
	if s := <-j1Done; s != 200 {
		t.Fatalf("j1/start returned %d", s)
	}
	if s := <-s1PutDone; s != 200 {
		t.Fatalf("s1 PUT returned %d", s)
	}
}
