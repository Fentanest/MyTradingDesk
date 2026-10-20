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
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
)

// Public rows captured through the production coordinator on 2026-10-20.
// Only pagination metadata is shortened to make each venue one fixture page.
func g3190FixtureStore(t *testing.T, failureCode string) (*lsOverseasSymbolStore, map[string]int) {
	t.Helper()
	data, err := os.ReadFile("testdata/g3190-master.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]map[string]any
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RequestID string                    `json:"request_id"`
			TR        string                    `json:"tr"`
			Body      map[string]map[string]any `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		// g3104 for these names (not tickers LS knows): the no-data shape LS
		// gave for g3101 ZZZQX on 2026-10-21 — success code, no OutBlock.
		payload := map[string]any{"rsp_cd": "00000", "rsp_msg": "조회완료"}
		if req.TR == "g3190" {
			group, _ := req.Body["g3190InBlock"]["exgubun"].(string)
			calls[group]++
			payload = fixture[group]
			if payload == nil {
				t.Errorf("unexpected master group %q", group)
			}
			if failureCode != "" {
				payload["rsp_cd"] = failureCode
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"request_id": req.RequestID, "tr": req.TR, "status": 200,
			"result": "success", "payload": payload,
		})
	}))
	t.Cleanup(server.Close)
	secret := filepath.Join(t.TempDir(), "caller-secret")
	if err := os.WriteFile(secret, []byte(strings.Repeat("s", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", server.URL)
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	return &lsOverseasSymbolStore{root: t.TempDir(), client: ls.NewClient(&config.Config{})}, calls
}

func TestG3190ProductionFixtureFillsCacheAndSearchesNames(t *testing.T) {
	store, calls := g3190FixtureStore(t, "")
	preloadLSOverseasMaster(t, store, "0")
	app := fiber.New()
	app.Get("/api/symbols/overseas/search", lsOverseasSymbolSearchHandler(store))
	for _, query := range []struct{ name, symbol string }{{"seagate", "STX"}, {"apple", "AAPL"}, {"cloudflare", "NET"}} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/symbols/overseas/search?q="+query.name+"&exchange=all&limit=30", nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Partial bool   `json:"partial"`
			Warning string `json:"warning"`
			Items   []struct {
				Symbol string `json:"symbol"`
			} `json:"items"`
		}
		err = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range body.Items {
			if item.Symbol == query.symbol {
				found = true
			}
		}
		if response.StatusCode != 200 || body.Partial || body.Warning != "" || !found {
			t.Fatalf("%s: status=%d body=%+v", query.name, response.StatusCode, body)
		}
	}
	if calls["0"] != 0 || calls["2"] != 1 || calls["1"] != 1 {
		t.Fatalf("master calls must use supported venues and reuse cache: %v", calls)
	}
	if len(store.cache["US:0"].items) != 3 {
		t.Fatalf("memory cache: %+v", store.cache)
	}
	if items, _, ok := store.loadDisk("US", "0"); !ok || len(items) != 3 {
		t.Fatalf("disk cache: ok=%v items=%d", ok, len(items))
	}
	t.Log("seagate=STX apple=AAPL cloudflare=NET; no partial/warning; memory+disk cache=3; master calls 2=1,1=1,0=0")
}

func TestG3190FailureCodeStillRejectsPopulatedOutBlock(t *testing.T) {
	store, _ := g3190FixtureStore(t, "IGW99999")
	preloadLSOverseasMaster(t, store, "0")
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q=seagate&exchange=all", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(body)
	if response.StatusCode != http.StatusBadGateway || !strings.Contains(string(encoded), "IGW99999") {
		t.Fatalf("failure code accepted: status=%d body=%s", response.StatusCode, encoded)
	}
	if len(store.cache) != 0 {
		t.Fatalf("failed master cached: %+v", store.cache)
	}
}
