package handlers

import (
	"encoding/json"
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
