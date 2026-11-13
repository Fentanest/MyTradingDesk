package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
)

type recentFake struct {
	mu     sync.Mutex
	bodies []map[string]any
	keys   []string
	pages  []map[string]any // 응답 payload, 호출 순서대로
	heads  []map[string]string
}

func recentFakeApp(t *testing.T, f *recentFake) *fiber.App {
	t.Helper()
	recentTradesMu.Lock()
	recentTradesCached = map[string]recentTradesCacheEntry{}
	recentTradesMu.Unlock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RequestID       string                    `json:"request_id"`
			TR              string                    `json:"tr"`
			ContinuationKey string                    `json:"continuation_key"`
			Body            map[string]map[string]any `json:"body"`
		}
		raw, _ := io.ReadAll(r.Body)
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&req); err != nil {
			t.Error(err)
		}
		f.mu.Lock()
		i := len(f.bodies)
		f.bodies = append(f.bodies, req.Body[req.TR+"InBlock"])
		f.keys = append(f.keys, req.ContinuationKey)
		f.mu.Unlock()
		if i >= len(f.pages) {
			t.Errorf("unexpected extra call %d", i)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": req.RequestID, "tr": req.TR, "status": 200, "result": "success", "headers": f.heads[i], "payload": f.pages[i]})
	}))
	t.Cleanup(server.Close)
	secret := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(secret, []byte(strings.Repeat("s", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", server.URL)
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	app := fiber.New()
	app.Get("/recent-trades", marketRecentTrades(&Deps{LS: ls.NewClient(&config.Config{})}))
	return app
}

func recentGet(t *testing.T, app *fiber.App, query string) (int, recentTradesResult) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/recent-trades?"+query, nil), 10000)
	if err != nil {
		t.Fatal(err)
	}
	var out recentTradesResult
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRecentTradesKRPagesAxisAndReuse(t *testing.T) {
	f := &recentFake{
		pages: []map[string]any{
			{"rsp_cd": "00000", "t8454OutBlock": map[string]any{"cts_time": "1358200001"}, "t8454OutBlock1": []any{
				map[string]any{"chetime": "141715", "price": 60600, "cvolume": 1},
				map[string]any{"chetime": "141309", "price": 60500, "cvolume": 3}}},
			{"rsp_cd": "00000", "t8454OutBlock": map[string]any{"cts_time": ""}, "t8454OutBlock1": []any{
				map[string]any{"chetime": "140000", "price": 60400, "cvolume": 2}}},
		},
		heads: []map[string]string{{"tr_cont": "Y", "tr_cont_key": "k1"}, {"tr_cont": "N"}},
	}
	app := recentFakeApp(t, f)
	status, out := recentGet(t, app, "code=010950&market=kr&venue=nxt")
	if status != 200 || len(out.Trades) != 3 || out.Trades[0].Time != "14:17:15" || out.Trades[2].Price != 60400 || out.Trades[2].Qty != 2 {
		t.Fatalf("status=%d out=%+v", status, out)
	}
	if f.bodies[0]["exchgubun"] != "N" || f.bodies[1]["cts_time"] != "1358200001" || f.keys[1] != "k1" || len(f.bodies) != 2 {
		t.Fatalf("bodies=%v keys=%v", f.bodies, f.keys)
	}
	recentGet(t, app, "code=010950&market=kr&venue=nxt") // 짧은 재진입은 직전 결과 재사용
	if len(f.bodies) != 2 {
		t.Fatalf("re-entry asked broker again: %d calls", len(f.bodies))
	}
}

func TestRecentTradesUSSessionRunAndDaytime(t *testing.T) {
	big := json.Number("20250428154500123") // float64 로는 정밀도가 깨지는 17자리
	f := &recentFake{
		pages: []map[string]any{
			{"rsp_cd": "00000", "g3102OutBlock": map[string]any{"cts_seq": big}, "g3102OutBlock1": []any{
				map[string]any{"locdate": "20250428", "loctime": "162000", "price": "283.1", "exevol": 5},
				map[string]any{"locdate": "20250428", "loctime": "154500", "price": "283.9500", "exevol": 20}}},
			{"rsp_cd": "00000", "g3102OutBlock": map[string]any{"cts_seq": json.Number("0")}, "g3102OutBlock1": []any{
				map[string]any{"locdate": "20250428", "loctime": "101500", "price": "284.0000", "exevol": 1},
				map[string]any{"locdate": "20250428", "loctime": "093000", "price": "284.5", "exevol": 7},
				map[string]any{"locdate": "20250428", "loctime": "091500", "price": "280", "exevol": 9}}},
		},
		heads: []map[string]string{{"tr_cont": "Y", "tr_cont_key": "k1"}, {"tr_cont": "N"}},
	}
	app := recentFakeApp(t, f)
	status, out := recentGet(t, app, "code=TSLA&market=us&session=regular&exchange=NAS")
	if status != 200 || len(out.Trades) != 3 || out.Trades[0].Time != "15:45:00" || out.Trades[2].Time != "09:30:00" || out.Trades[0].Date != "20250428" {
		t.Fatalf("status=%d out=%+v", status, out)
	}
	if f.bodies[0]["keysymbol"] != "82TSLA" || f.bodies[1]["cts_seq"] != big {
		t.Fatalf("bodies=%v", f.bodies)
	}
	before := len(f.bodies)
	status, out = recentGet(t, app, "code=TSLA&market=us&session=daytime&exchange=NAS")
	if status != 200 || out.Status != "unsupported" || len(out.Trades) != 0 || len(f.bodies) != before {
		t.Fatalf("daytime must not call broker: %d %+v calls=%d", status, out, len(f.bodies)-before)
	}
}

func TestRecentTradesMalformedRowFailsAndIsNotReused(t *testing.T) {
	bad := map[string]any{"rsp_cd": "00000", "t8454OutBlock": map[string]any{"cts_time": ""}, "t8454OutBlock1": []any{map[string]any{"chetime": "xx", "price": 1, "cvolume": 1}}}
	f := &recentFake{pages: []map[string]any{bad, bad}, heads: []map[string]string{{"tr_cont": "N"}, {"tr_cont": "N"}}}
	app := recentFakeApp(t, f)
	for i := 0; i < 2; i++ {
		if status, _ := recentGet(t, app, "code=010950&market=kr&venue=krx"); status != 502 {
			t.Fatalf("status=%d", status)
		}
	}
	if len(f.bodies) != 2 {
		t.Fatalf("failure was reused: %d calls", len(f.bodies))
	}
}
