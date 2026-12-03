package handlers

import (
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
		// g3104 for these names (not tickers LS knows): the no-data reply of
		// other TRs, which stays an unconfirmed lookup (F7).
		payload := map[string]any{"rsp_cd": "00000", "rsp_msg": "해당자료가 없습니다."}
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
		// The names are ticker-like, so g3104 is asked; its no-data reply is
		// unconfirmed (F7), so the master answer is marked partial. A row whose
		// venue is unconfirmed (NET: no venue name in g3190, no assist entry)
		// adds the unconfirmed-venue warning; the others carry no warning.
		wantWarning := query.symbol == "NET"
		if response.StatusCode != 200 || !body.Partial || (body.Warning != "") != wantWarning || !found {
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
	t.Log("seagate=STX apple=AAPL cloudflare=NET; partial (unconfirmed g3104), NET adds unconfirmed-venue warning; memory+disk cache=3; master calls 2=1,1=1,0=0")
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

// F6/F7: g3104 replies through the real LS client. Only a listing block is a
// result. No g3104 reply is documented as "no such symbol" (the no-data
// example in docs/broker-apis belongs to t8411/t1664/t2545), so every other
// reply, that one included, is a failed lookup: no row, not kept.
func TestG3104ReplyClassification(t *testing.T) {
	found := map[string]any{"rsp_cd": "00000", "rsp_msg": "조회완료", "g3104OutBlock": map[string]any{
		"keysymbol": "82TSLA", "exchcd": "82", "symbol": "TSLA", "exchange_name": "나스닥", "korname": "테슬라"}}
	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    string // found | failed
	}{
		{"other TR block", map[string]any{"rsp_cd": "00000", "g3101OutBlock": map[string]any{}}, "failed"},
		{"failure code with matching text", map[string]any{"rsp_cd": "IGW99999", "rsp_msg": "해당종목 조회 처리 실패"}, "failed"},
		{"IGW40011 empty block", map[string]any{"rsp_cd": "IGW40011", "rsp_msg": "조회할 자료가 없습니다.", "g3104OutBlock": map[string]any{}}, "failed"},
		{"IGW40011 null block", map[string]any{"rsp_cd": "IGW40011", "rsp_msg": "조회할 자료가 없습니다.", "g3104OutBlock": nil}, "failed"},
		{"other TRs' no-data reply", map[string]any{"rsp_cd": "00000", "rsp_msg": "해당자료가 없습니다."}, "failed"},
		{"found", found, "found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					RequestID string `json:"request_id"`
					TR        string `json:"tr"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				calls++
				_ = json.NewEncoder(w).Encode(map[string]any{"request_id": req.RequestID, "tr": req.TR, "status": 200, "result": "success", "payload": tc.payload})
			}))
			t.Cleanup(server.Close)
			secret := filepath.Join(t.TempDir(), "caller-secret")
			if err := os.WriteFile(secret, []byte(strings.Repeat("s", 32)), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("LS_COORDINATOR_URL", server.URL)
			t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
			store := &lsOverseasSymbolStore{root: t.TempDir(), client: ls.NewClient(&config.Config{})}
			// Two searches in a row: a found listing is reused, anything else
			// is asked again (not kept).
			first := store.probe("prod", "82", "TSLA")
			<-first.done
			second := store.probe("prod", "82", "TSLA")
			<-second.done
			got := "failed"
			switch {
			case first.err == nil && first.row.Symbol == "TSLA" && calls == 1:
				got = "found"
			case first.err == nil || first.row.Symbol != "" || calls != 2:
				got = fmt.Sprintf("bad (calls=%d)", calls)
			}
			if got != tc.want {
				t.Fatalf("got %s row=%+v err=%v want %s", got, first.row, first.err, tc.want)
			}
		})
	}
}
