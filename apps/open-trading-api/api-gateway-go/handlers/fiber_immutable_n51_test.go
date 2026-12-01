package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func n51KeepAliveClient(t *testing.T, app *fiber.App) func(string, bool) []byte {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- app.Listener(ln) }()
	transport := &http.Transport{MaxConnsPerHost: 1}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		if err := app.ShutdownWithTimeout(time.Second); err != nil {
			t.Error(err)
		}
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	})
	return func(path string, requireReuse bool) []byte {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		reused := false
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused }}
		resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK || requireReuse && !reused {
			t.Fatalf("%s: status=%d reused=%v body=%s", path, resp.StatusCode, reused, body)
		}
		return body
	}
}

func TestN51DailyU9WorkerKeepsCodeAfterRequestReuse(t *testing.T) {
	now := time.Date(2026, 11, 30, 21, 0, 0, 0, kstZone)
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf,
			Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{p3cBar(day.Unix(), 100, "Closed")}})
	}))
	t.Cleanup(core.Close)

	for _, entry := range []string{"handler", "range"} {
		t.Run(entry, func(t *testing.T) {
			d := &Deps{RustEngine: core.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
			resetDailyU9Store()
			original := dailyU9Fetch
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			started := make(chan struct{}, 1)
			codes := make(chan string, 1)
			dailyU9Fetch = func(_ context.Context, _ *Deps, code, _ string, _ time.Time) (chartCacheResponse, string) {
				started <- struct{}{}
				<-release
				codes <- code
				return chartCacheResponse{}, "synthetic test response"
			}
			t.Cleanup(func() {
				unblock()
				deadline := time.Now().Add(5 * time.Second)
				for {
					dailyU9Store.Lock()
					running := len(dailyU9Store.running)
					dailyU9Store.Unlock()
					if running == 0 {
						dailyU9Fetch = original
						resetDailyU9Store()
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("daily U9 worker did not exit")
					}
					time.Sleep(time.Millisecond)
				}
			})

			app := fiber.New(fiber.Config{DisableStartupMessage: true})
			app.Get("/daily-candles/:code", marketDailyLiveCandles(d))
			app.Get("/range", func(c *fiber.Ctx) error {
				applyDailyU9Range(d, c.Query("code"), []dailyLiveCandle{{Date: day.Format("20060102")}}, c.Query("from"))
				return c.SendString("ok")
			})
			app.Get("/history-cache/:code", func(c *fiber.Ctx) error {
				return c.SendString(c.Query("code"))
			})
			get := n51KeepAliveClient(t, app)
			if entry == "handler" {
				get("/daily-candles/000660?market=J&period=D", false)
			} else {
				get("/range?code=000660&from=20261130", false)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("dailyU9Fetch did not start")
			}
			get("/history-cache/005930?code=005930&from=20261201", true)
			unblock()
			select {
			case code := <-codes:
				if code != "000660" {
					t.Fatalf("dailyU9Fetch code after keep-alive reuse = %q, want 000660", code)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("dailyU9Fetch did not run")
			}
		})
	}
}

func TestN51RecentTradesCachedInputsSurviveRequestReuse(t *testing.T) {
	f := &recentFake{
		pages: []map[string]any{
			{"rsp_cd": "00000", "g3102OutBlock1": []any{map[string]any{
				"locdate": "20261130", "loctime": "101500", "price": "284", "exevol": 1,
			}}},
		},
		heads: []map[string]string{{"tr_cont": "N"}},
	}
	app := recentFakeApp(t, f)
	app.Get("/overwrite", func(c *fiber.Ctx) error {
		return c.SendString(c.Query("code"))
	})
	get := n51KeepAliveClient(t, app)
	var first recentTradesResult
	if err := json.Unmarshal(get("/recent-trades?code=TSLA&market=us&session=regular&exchange=NAS", false), &first); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	requestOK := len(f.bodies) == 1 && f.bodies[0]["symbol"] == "TSLA" && f.bodies[0]["exchcd"] == "82"
	f.mu.Unlock()
	if first.Code != "TSLA" || first.Axis != "regular" || len(first.Trades) != 1 ||
		!requestOK {
		t.Fatalf("unexpected first response or coordinator request: %+v", first)
	}
	get("/overwrite?code=AAPL&market=us&session=daytime&exchange=NYS", true)
	recentTradesMu.Lock()
	defer recentTradesMu.Unlock()
	entry := recentTradesCached["us|regular|TSLA|82"]
	if entry.res == nil || entry.res.Code != "TSLA" || entry.res.Axis != "regular" {
		t.Fatalf("cached recent trades after keep-alive reuse = %+v", entry.res)
	}
}

func TestN51LastKnownAxisAndClosedBookKeySurviveRequestReuse(t *testing.T) {
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	now := time.Date(2026, 11, 30, 21, 0, 0, 0, kstZone)
	scope := lastKnownClosedSession{start: now.Add(-12 * time.Hour), end: now.Add(-5*time.Hour - 30*time.Minute)}
	cache := &closedBookLookups{}
	axes := make(chan string, 1)
	app.Get("/book", func(c *fiber.Ctx) error {
		market, axis, ok := lastKnownRequestAxis(c)
		if !ok || market != "kr" {
			return c.SendStatus(http.StatusBadRequest)
		}
		axes <- axis
		// Pass borrowed values directly to exercise the closed-book boundary
		// independently of the parsed axis and the production code parser.
		result := lastKnownClosedBook(c.Context(), &Deps{}, cache, c.Query("venue"), c.Query("code"), lastKnownOrderbookDTO{}, scope, now)
		return c.SendString(result.StaleReason)
	})
	app.Get("/overwrite", func(c *fiber.Ctx) error {
		return c.SendString(c.Query("venue"))
	})
	get := n51KeepAliveClient(t, app)
	if body := string(get("/book?market=kr&venue=krx&code=000660", false)); body != closedBookUnverified {
		t.Fatalf("closed-book fixture did not take the lookup path: %s", body)
	}
	get("/overwrite?market=kr&venue=nxt&code=005930", true)
	if axis := <-axes; axis != "krx" {
		t.Errorf("parsed axis after keep-alive reuse = %q, want krx", axis)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if entry := cache.latest[[2]string{"krx", "000660"}]; entry == nil || entry.reason != closedBookUnverified {
		t.Errorf("closed-book key after keep-alive reuse = %v, want [krx 000660]", cache.latest)
	}
}
