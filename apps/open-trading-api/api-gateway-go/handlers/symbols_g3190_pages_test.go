package handlers

import (
	"context"
	"encoding/json"
	"fmt"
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

type g3190Page struct {
	Headers map[string]string `json:"headers"`
	Payload map[string]any    `json:"payload"`
}

func g3190Pages(t *testing.T) map[string][]g3190Page {
	t.Helper()
	data, err := os.ReadFile("testdata/g3190-pages.json")
	if err != nil {
		t.Fatal(err)
	}
	var pages map[string][]g3190Page
	if err := json.Unmarshal(data, &pages); err != nil {
		t.Fatal(err)
	}
	return pages
}

// Actual 2026-10-20 header/cursor chains; one public row retained per page.
// Use the real LS client so coordinator headers must reach fetch via _ls_transport.
func g3190PagesStore(t *testing.T, pages map[string][]g3190Page) (*lsOverseasSymbolStore, map[string]int) {
	t.Helper()
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RequestID       string                    `json:"request_id"`
			TR              string                    `json:"tr"`
			ContinuationKey string                    `json:"continuation_key"`
			Body            map[string]map[string]any `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if req.TR == "g3104" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"request_id": req.RequestID, "tr": req.TR, "status": 200, "result": "success",
				"payload": map[string]any{"rsp_cd": "IGW99999", "rsp_msg": "fixture ticker unavailable"},
			})
			return
		}
		block := req.Body["g3190InBlock"]
		group, _ := block["exgubun"].(string)
		index := calls[group]
		calls[group]++
		if req.TR != "g3190" || index >= len(pages[group]) {
			t.Errorf("unexpected request: tr=%s group=%s page=%d", req.TR, group, index+1)
			w.WriteHeader(400)
			return
		}
		wantCursor := ""
		if index > 0 {
			wantCursor = asString(asMap(pages[group][index-1].Payload["g3190OutBlock"])["cts_value"])
		}
		if block["cts_value"] != wantCursor || req.ContinuationKey != wantCursor {
			t.Errorf("cursor body=%v continuation=%s want=%s", block["cts_value"], req.ContinuationKey, wantCursor)
		}
		page := pages[group][index]
		_ = json.NewEncoder(w).Encode(map[string]any{
			"request_id": req.RequestID, "tr": req.TR, "status": 200, "result": "success",
			"headers": page.Headers, "payload": page.Payload,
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

func TestG3190PagesCompletePastOldLimitAndStopAtN(t *testing.T) {
	for _, group := range []string{"0", "2", "1"} {
		t.Run(group, func(t *testing.T) {
			store, calls := g3190PagesStore(t, g3190Pages(t))
			preloadLSOverseasMaster(t, store, group)
			items, _, stale, err := store.load(context.Background(), "prod", "US", group)
			wantRows, wantNAS, wantNYS := 17, 11, 6
			if group == "2" {
				wantRows, wantNYS = 11, 0
			}
			if group == "1" {
				wantRows, wantNAS = 6, 0
			}
			if err != nil || stale || len(items) != wantRows || calls["2"] != wantNAS || calls["1"] != wantNYS {
				t.Fatalf("items=%d stale=%v err=%v calls=%v", len(items), stale, err, calls)
			}
			if group != "1" && items[10].Symbol != "ZYME" {
				t.Fatalf("NAS tail missing: %+v", items)
			}
			if disk, _, ok := store.loadDisk("US", group); !ok || len(disk) != wantRows {
				t.Fatalf("disk ok=%v rows=%d", ok, len(disk))
			}
			if len(store.cache["US:"+group].items) != wantRows {
				t.Fatal("memory cache incomplete")
			}
			if _, _, _, err := store.load(context.Background(), "prod", "US", group); err != nil || calls["2"] != wantNAS || calls["1"] != wantNYS {
				t.Fatalf("cache reuse: err=%v calls=%v", err, calls)
			}
		})
	}
}

func TestG3190IncompletePagesNeverCache(t *testing.T) {
	for _, scenario := range []string{"limit", "cursor-repeat", "second-group-failure", "empty-continuing", "igw40011-final", "null-blocks-final", "symbol-less-row-final"} {
		t.Run(scenario, func(t *testing.T) {
			pages := g3190Pages(t)
			wantError, wantNAS, wantNYS := "incomplete", 1, 0
			switch scenario {
			case "limit":
				first := pages["2"][0]
				pages["2"] = nil
				for i := 0; i < lsOverseasMaxPages; i++ {
					// Independent metadata, same public row; every cursor advances past the cap.
					payload := map[string]any{"rsp_cd": "00000", "g3190OutBlock1": first.Payload["g3190OutBlock1"], "g3190OutBlock": map[string]any{"cts_value": fmt.Sprintf("%016d", (i+1)*500+1)}}
					pages["2"] = append(pages["2"], g3190Page{Headers: first.Headers, Payload: payload})
				}
				wantError, wantNAS = "page limit", lsOverseasMaxPages
			case "cursor-repeat":
				asMap(pages["2"][1].Payload["g3190OutBlock"])["cts_value"] = asMap(pages["2"][0].Payload["g3190OutBlock"])["cts_value"]
				wantNAS = 2
			case "second-group-failure":
				pages["1"][0].Payload["rsp_cd"] = "IGW99999"
				wantError, wantNAS, wantNYS = "IGW99999", 11, 1
			case "empty-continuing":
				pages["2"][0].Payload["g3190OutBlock1"] = []any{}
			case "igw40011-final":
				// The client passes IGW40011 without an OutBlock check; without a
				// continuation header it read as a complete empty group.
				pages["2"][0] = g3190Page{Headers: map[string]string{}, Payload: map[string]any{"rsp_cd": "IGW40011", "rsp_msg": "조회할 자료가 없습니다."}}
				wantError = "IGW40011"
			case "null-blocks-final":
				// Success code but null blocks and no continuation header: not
				// the documented last page (header object + row array).
				pages["2"][0] = g3190Page{Headers: map[string]string{}, Payload: map[string]any{"rsp_cd": "00000", "g3190OutBlock": nil, "g3190OutBlock1": nil}}
			case "symbol-less-row-final":
				// A row that names no symbol is not the documented empty last
				// page ([]); dropping it must not finish the group as empty.
				pages["2"][0] = g3190Page{Headers: map[string]string{"tr_cont": "N"}, Payload: map[string]any{
					"rsp_cd": "00000", "g3190OutBlock": map[string]any{"cts_value": ""}, "g3190OutBlock1": []any{map[string]any{}}}}
			}
			store, calls := g3190PagesStore(t, pages)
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
			if response.StatusCode != 502 || !strings.Contains(string(encoded), wantError) {
				t.Fatalf("status=%d body=%s", response.StatusCode, encoded)
			}
			if len(store.cache) != 0 {
				t.Fatalf("incomplete memory cache: %+v", store.cache)
			}
			if _, err := os.Stat(store.cachePath("US", "0")); !os.IsNotExist(err) {
				t.Fatalf("incomplete disk cache: %v", err)
			}
			if calls["2"] != wantNAS || calls["1"] != wantNYS {
				t.Fatalf("calls=%v want NAS=%d NYS=%d", calls, wantNAS, wantNYS)
			}
		})
	}
}

func TestG3190EmptyTerminalPageCompletes(t *testing.T) {
	pages := g3190Pages(t)
	pages["1"] = pages["1"][5:]
	pages["1"][0].Payload["g3190OutBlock1"] = []any{}
	store, calls := g3190PagesStore(t, pages)
	items, err := store.fetch(context.Background(), "prod", "US", "1")
	if err != nil || len(items) != 0 || calls["1"] != 1 {
		t.Fatalf("items=%d err=%v calls=%v", len(items), err, calls)
	}
}
