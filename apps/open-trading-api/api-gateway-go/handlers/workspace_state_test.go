package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestRegisterWorkspaceStateStoresBuilderStrategiesByUserAndMode(t *testing.T) {
	tmp := t.TempDir()
	app := fiber.New()
	RegisterWorkspaceState(app.Group("/api/workspace"), &Deps{DataRoot: tmp})

	req := httptest.NewRequest(http.MethodPost, "/api/workspace/strategy-builder/custom-strategies", strings.NewReader(`{"strategies":[{"id":"custom_alpha","name":"Alpha","createdAt":"2026-05-26T00:00:00Z","updatedAt":"2026-05-26T01:00:00Z","state":{"metadata":{"name":"Alpha"},"indicators":[],"entry":{"logic":"AND","conditions":[]},"exit":{"logic":"AND","conditions":[]},"risk":{"stopLoss":{"enabled":false,"percent":0},"takeProfit":{"enabled":false,"percent":0},"trailingStop":{"enabled":false,"percent":0}}}}]}`))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	req.Header.Set("X-User-Id", "alice")
	req.Header.Set("X-Trade-Mode", "paper") // 무시되고 prod 로 저장된다
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("post builder strategies: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}

	path := filepath.Join(tmp, "strategy-builder", "state", "custom-strategies", "alice", "prod.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read stored file: %v", err)
	}
	if !strings.Contains(string(raw), `"id": "custom_alpha"`) {
		t.Fatalf("expected stored strategy id in %s", raw)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/workspace/strategy-builder/custom-strategies", nil)
	getReq.Header.Set("X-User-Id", "alice")
	getReq.Header.Set("X-Trade-Mode", "paper")
	getResp, err := app.Test(getReq, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("get builder strategies: %v", err)
	}
	defer getResp.Body.Close()

	var payload struct {
		Status string `json:"status"`
		Data   struct {
			Count      int `json:"count"`
			Strategies []struct {
				ID string `json:"id"`
			} `json:"strategies"`
		} `json:"data"`
	}
	if err := json.NewDecoder(getResp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode builder strategies payload: %v", err)
	}
	if payload.Status != "success" || payload.Data.Count != 1 || payload.Data.Strategies[0].ID != "custom_alpha" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestRegisterWorkspaceStatePersistsExecuteStocks(t *testing.T) {
	tmp := t.TempDir()
	app := fiber.New()
	RegisterWorkspaceState(app.Group("/api/workspace"), &Deps{DataRoot: tmp})

	executeReq := httptest.NewRequest(http.MethodPost, "/api/workspace/strategy-builder/execute-stocks", strings.NewReader(`[{"code":"005930","name":"삼성전자"},{"code":"000660","name":"SK하이닉스"}]`))
	executeReq.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	executeReq.Header.Set("X-User-Id", "alice")
	executeReq.Header.Set("X-Trade-Mode", "vps")
	if _, err := app.Test(executeReq, testWaitLimitMS(t)); err != nil {
		t.Fatalf("post execute stocks: %v", err)
	}

	executePath := filepath.Join(tmp, "strategy-builder", "state", "execute-stocks", "alice", "prod.json")
	if _, err := os.Stat(executePath); err != nil {
		t.Fatalf("expected execute stocks file: %v", err)
	}
	getReq := httptest.NewRequest(http.MethodGet, "/api/workspace/strategy-builder/execute-stocks", nil)
	getReq.Header.Set("X-User-Id", "alice")
	getReq.Header.Set("X-Trade-Mode", "vps")
	getResp, err := app.Test(getReq, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("get execute stocks: %v", err)
	}
	defer getResp.Body.Close()

	var payload struct {
		Data struct {
			Entries []struct {
				Code string `json:"code"`
			} `json:"entries"`
		} `json:"data"`
	}
	if err := json.NewDecoder(getResp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode execute stocks payload: %v", err)
	}
	if len(payload.Data.Entries) != 2 || payload.Data.Entries[0].Code != "005930" {
		t.Fatalf("unexpected execute stocks payload: %+v", payload)
	}
}

// The volume itself is the oracle: rejected writes must leave every byte intact.
func TestWorkspaceImportCapacityAndConflictsPreserveVolume(t *testing.T) {
	root := t.TempDir()
	deps := &Deps{DataRoot: root}
	app := fiber.New()
	RegisterWorkspaceState(app.Group("/api/workspace"), deps)
	path := builderCustomStrategiesPath(deps, "alice", "prod")
	file := workspaceStrategyFile{Strategies: []workspaceStoredStrategy{}}
	for i := 0; i < 50; i++ {
		file.Strategies = append(file.Strategies, workspaceStoredStrategy{ID: fmt.Sprintf("old_%d", i), Name: "original", State: json.RawMessage(`{"metadata":{"name":"original"}}`)})
	}
	if err := saveWorkspaceStrategyFile(path, file); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	send := func(route, payload string, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/workspace/strategy-builder/custom-strategies"+route, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Id", "alice")
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("status %d want %d: %s", resp.StatusCode, status, raw)
		}
	}
	send("/import", `{"strategy":{"id":"new","state":{"metadata":{"name":"new"}}}}`, 409)
	// Old full-list writer cannot erase any record after a partial/fallback read.
	send("", `{"strategies":[]}`, 409)
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("rejected import/list sync changed volume")
	}
	// Explicit replacement succeeds at capacity and only changes the selected ID.
	payload, _ := json.Marshal(map[string]any{"strategy": workspaceStoredStrategy{ID: "old_0", Name: "updated", State: json.RawMessage(`{"metadata":{"name":"updated"}}`)}, "expected": file.Strategies[0]})
	send("/import", string(payload), 200)
	updated, err := loadWorkspaceStrategyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Strategies) != 50 || updated.Strategies[0].Name != "updated" {
		t.Fatal("replacement failed")
	}
	for i := 1; i < 50; i++ {
		if !sameWorkspaceStrategy(updated.Strategies[i], file.Strategies[i]) {
			t.Fatal("unrelated record changed")
		}
	}
	// A stale replacement cannot overwrite a more recent confirmed document.
	send("/import", string(payload), 409)
}

func TestWorkspaceImportReadFailurePreservesCorruptVolume(t *testing.T) {
	root := t.TempDir()
	deps := &Deps{DataRoot: root}
	path := builderCustomStrategiesPath(deps, "alice", "prod")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	before := []byte(`{"strategies":`)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterWorkspaceState(app.Group("/api/workspace"), deps)
	for _, method := range []string{"GET", "POST"} {
		route := "/api/workspace/strategy-builder/custom-strategies"
		if method == "POST" {
			route += "/import"
		}
		req := httptest.NewRequest(method, route, strings.NewReader(`{"strategy":{"id":"new","state":{"metadata":{"name":"new"}}}}`))
		req.Header.Set("X-User-Id", "alice")
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 500 {
			t.Fatalf("%s status %d", method, resp.StatusCode)
		}
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("read failure changed volume")
	}
}

func TestWorkspaceConcurrentImportsKeepCurrentVolume(t *testing.T) {
	root := t.TempDir()
	deps := &Deps{DataRoot: root}
	path := builderCustomStrategiesPath(deps, "alice", "prod")
	file := workspaceStrategyFile{Strategies: []workspaceStoredStrategy{}}
	for i := 0; i < 49; i++ {
		file.Strategies = append(file.Strategies, workspaceStoredStrategy{ID: fmt.Sprintf("old_%d", i), State: json.RawMessage(`{"keep":true}`)})
	}
	if err := saveWorkspaceStrategyFile(path, file); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterWorkspaceState(app.Group("/api/workspace"), deps)
	statuses := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			req := httptest.NewRequest("POST", "/api/workspace/strategy-builder/custom-strategies/import", strings.NewReader(fmt.Sprintf(`{"strategy":{"id":"new_%d","state":{"keep":true}}}`, i)))
			req.Header.Set("X-User-Id", "alice")
			resp, err := app.Test(req, 5000)
			if err != nil {
				statuses <- 0
				return
			}
			resp.Body.Close()
			statuses <- resp.StatusCode
		}(i)
	}
	a, b := <-statuses, <-statuses
	if !((a == 200 && b == 409) || (a == 409 && b == 200)) {
		t.Fatalf("unexpected results %d %d", a, b)
	}
	after, err := loadWorkspaceStrategyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Strategies) != 50 {
		t.Fatalf("count %d", len(after.Strategies))
	}
	for i := 0; i < 49; i++ {
		if !sameWorkspaceStrategy(file.Strategies[i], after.Strategies[i]) {
			t.Fatal("existing record changed")
		}
	}
}
