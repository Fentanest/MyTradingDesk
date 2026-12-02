package handlers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// Read-only RESP fixture for the concrete marketdata client. No Redis process,
// operational keys or test-only production injection point is needed.
func f2Bus(t *testing.T, rows map[string][]string) *marketdata.Client {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				var queued []string
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					count, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "*")))
					args := make([]string, count)
					for i := range args {
						size, err := r.ReadString('\n')
						if err != nil {
							return
						}
						n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(size, "$")))
						raw := make([]byte, n+2)
						if _, err := io.ReadFull(r, raw); err != nil {
							return
						}
						args[i] = string(raw[:n])
					}
					command := strings.ToLower(args[0])
					switch command {
					case "multi":
						queued = []string{}
						fmt.Fprint(conn, "+OK\r\n")
						continue
					case "exec":
						fmt.Fprintf(conn, "*%d\r\n", len(queued))
						for _, response := range queued {
							fmt.Fprint(conn, response)
						}
						queued = nil
						continue
					}
					var response bytes.Buffer
					switch command {
					case "hello":
						fmt.Fprint(&response, "-ERR unknown command\r\n")
					case "client":
						fmt.Fprint(&response, "+OK\r\n")
					case "get":
						data := rows[args[1]]
						if len(data) == 0 {
							fmt.Fprint(&response, "$-1\r\n")
						} else {
							fmt.Fprintf(&response, "$%d\r\n%s\r\n", len(data[0]), data[0])
						}
					case "hgetall", "lrange":
						data, exists := rows[args[1]]
						if exists && data == nil {
							fmt.Fprint(&response, "-ERR fixture read failure\r\n")
							break
						}
						fmt.Fprintf(&response, "*%d\r\n", len(data))
						for _, v := range data {
							fmt.Fprintf(&response, "$%d\r\n%s\r\n", len(v), v)
						}
					default:
						fmt.Fprint(&response, "-ERR unexpected fixture command\r\n")
					}
					if queued != nil {
						queued = append(queued, response.String())
						fmt.Fprint(conn, "+QUEUED\r\n")
					} else {
						_, _ = response.WriteTo(conn)
					}
				}
			}()
		}
	}()
	bus, err := marketdata.New("redis://" + listener.Addr().String() + "/0?protocol=2")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	return bus
}

func f2JSON(t *testing.T, app *fiber.App, path string) (int, map[string]any) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	t.Logf("wire %s HTTP %d %v", path, resp.StatusCode, out)
	return resp.StatusCode, out
}

// KRX uses the 15:30 evidence rather than the untimed or after-hours D value.
func TestSWP12F2KRXUsesRegularCloseInsteadOfDailyValue(t *testing.T) {
	day := time.Date(2026, 10, 20, 0, 0, 0, 0, kstZone)
	minuteCalls := 0
	quotedEvidence := false
	actual := "2026-10-20T06:30:17Z"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		bars, health := []chartCacheBar{}, "unverified"
		if in.Key.Timeframe == "D" {
			current := f1Bar(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), 1125000)
			if quotedEvidence {
				current.QuotedAt = &actual
			}
			bars = []chartCacheBar{f1Bar(time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC), 1100000), current}
			health = "healthy"
		} else if in.Key.Timeframe == "30m" {
			minuteCalls++
			bars = []chartCacheBar{f1Bar(day.Add(15*time.Hour+30*time.Minute), 1155000)}
			health = "healthy"
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Verified: health == "healthy", Health: health, Bars: bars})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(deps))
	app.Get("/price/:code", marketQuotePriceLSFirst(deps))
	for _, minutes := range []int{931, 1380, 1860} {
		quotedEvidence = minutes == 1380
		now := day.Add(time.Duration(minutes) * time.Minute)
		deps.OrderAuthority.Now = func() time.Time { return now }
		for _, path := range []string{"/prices?codes=009150", "/price/009150?x=1"} {
			status, out := f2JSON(t, app, path+"&market=J&include_stale=true")
			row := out["data"]
			if row == nil {
				row = out["quotes"].([]any)[0]
			}
			v := row.(map[string]any)
			if status != 200 || v["price"] != float64(1155000) || v["source"] != "daily_close" || v["stale_reason"] != "official_daily_close" || (v["daily_close_reason"] != nil && v["daily_close_reason"] != "") || v["price_date"] != "2026-10-20" || v["observed_at"] != nil || v["durable_at"] != nil || v["kind"] != "snapshot" || v["display_only"] != true {
				t.Fatal(out)
			}
			if v["quoted_at"] != "2026-10-20T06:30:00Z" || v["change"] != float64(55000) || v["previous_close"] != float64(1100000) || v["query_failed"] != false || minuteCalls == 0 {
				t.Fatal("official D DTO/minute request contract", out, minuteCalls)
			}
			rate := v["change_pct"]
			if rate == nil {
				rate = v["change_rate"]
			}
			if rate != float64(55000)/1100000*100 {
				t.Fatal("previous close was not derived from the same D response", out)
			}
		}
	}
}

func TestSWP12F2RegularCloseNegativeCache(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	calls := 0
	failed := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if failed {
			http.Error(w, "failed", 503)
			return
		}
		p3cCacheWire(t, w, r, []chartCacheBar{f1Bar(time.Date(2026, 10, 20, 15, 30, 0, 0, kstZone), 1223000)}, "healthy")
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL}
	cache := &projectionCloseCache{}
	for i := 0; i < 2; i++ {
		price, _, reason := lastKnownRegularClose(context.Background(), deps, cache, "000660", "2026-10-20", now)
		if price != nil || reason != "regular_close_query_failed" {
			t.Fatal(price, reason)
		}
	}
	if calls != 1 {
		t.Fatal("negative result was not cached", calls)
	}
	// Expire the exact closing-window entry without sleeping: the next
	// request must retry once and then store the successful response.
	key := marketCacheKey("regular-close-missing", server.URL, "000660", "2026-10-20T06:30:00Z", "2026-10-20")
	marketDataCache.mu.Lock()
	entry, exists := marketDataCache.items[key]
	entry.expiresAt = time.Now().Add(-time.Second)
	marketDataCache.items[key] = entry
	marketDataCache.mu.Unlock()
	if !exists {
		t.Fatal("missing failure for the exact closing window")
	}
	failed = false
	price, at, reason := lastKnownRegularClose(context.Background(), deps, cache, "000660", "2026-10-20", now)
	if calls != 2 || price == nil || *price != 1223000 || at == nil || reason != "" {
		t.Fatal(calls, price, at, reason)
	}
	lastKnownRegularClose(context.Background(), deps, cache, "000660", "2026-10-20", now)
	if calls != 2 {
		t.Fatal("positive cache lost", calls)
	}
	r := chartCacheResponse{Key: chartCacheKey{Axis: "J"}, AsOf: now.UTC().Format(time.RFC3339), Verified: true, Health: "healthy", Bars: []chartCacheBar{f1Bar(time.Date(2026, 10, 20, 15, 30, 0, 0, kstZone), 1223000), f1Bar(time.Date(2026, 10, 20, 19, 30, 0, 0, kstZone), 1190000)}}
	got := dailyU9FromMinutes(dailyLiveCandle{Date: "20261020", C: 1190000, H: 1223000, L: 1190000, V: 100}, r, "")
	if got.RegularClose == nil || *got.RegularClose != 1223000 || got.AfterClose == nil || *got.AfterClose != 1190000 {
		t.Fatal("000660 regular/after conflated", got)
	}
}

func TestSWP12F2ReaderFailurePreservesReason(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "journal.jsonl"), []byte("broken\n"), 0600)
	deps := &Deps{LastKnownQuotes: marketdata.NewLastKnownReader(root)}
	live := marketdata.Quote{Code: "009150", Market: "kospi", FeedMode: "krx", Present: true, Price: 1125000, Date: "20261020", TZ: "Asia/Seoul"}
	got := selectLastKnownPrice(context.Background(), deps, "kr", "krx", "009150", live, now)
	if !got.QueryFailed || got.StaleReason != "last_observation" || got.Price == nil {
		t.Fatal(got)
	}
	deps.LastKnownQuotes = n14BWriteRecords(t)
	got = selectLastKnownPrice(context.Background(), deps, "kr", "krx", "009150", live, now)
	if got.QueryFailed || got.StaleReason != "last_observation" {
		t.Fatal(got)
	}
}

func TestSWP12F2FundamentalsFailureKeepsQuote(t *testing.T) {
	now := time.Date(2026, 10, 20, 14, 0, 0, 0, kstZone)
	bus := f2Bus(t, map[string][]string{"md:feed:status": {"feed_mode", "unified"}, "md:last:009150": {"price", "1125000", "date", "20261020", "tz", "Asia/Seoul", "open", "1150000", "high", "1206000", "low", "1123000", "acc_volume", "100", "turnover", "112500000"}})
	feedAxisMu.Lock()
	feedAxisOnce = false
	feedAxisMu.Unlock()
	mode := "failure"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "failure" || mode == "stale" {
			http.Error(w, "upstream failure", 503)
			return
		}
		json.NewEncoder(w).Encode(fiber.Map{"available": mode == "normal", "fields": fiber.Map{"w52_high": 1250000}})
	}))
	defer server.Close()
	deps := &Deps{MarketData: bus, RustEngine: server.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	app := fiber.New()
	app.Get("/price/:code", marketQuotePriceLSFirst(deps))
	key := marketCacheKey("domestic-fundamentals-ls", "009150", "U")
	t.Cleanup(func() { marketDataCache.mu.Lock(); delete(marketDataCache.items, key); marketDataCache.mu.Unlock() })
	for _, m := range []string{"failure", "empty", "normal", "stale"} {
		mode = m
		marketDataCache.mu.Lock()
		if m == "stale" {
			entry := marketDataCache.items[key]
			entry.expiresAt = time.Now().Add(-time.Second)
			marketDataCache.items[key] = entry
		} else {
			delete(marketDataCache.items, key)
		}
		marketDataCache.mu.Unlock()
		status, out := f2JSON(t, app, "/price/009150?market=UN")
		data := out["data"].(map[string]any)
		if status != 200 || out["status"] != "success" || data["price"] != float64(1125000) || data["volume"] != float64(100) || data["turnover"] != float64(112500000) || data["high"] != float64(1206000) || data["query_failed"] == true {
			t.Fatal(out)
		}
		if (data["fundamentals_query_failed"] == true) != (m == "failure" || m == "stale") {
			t.Fatal(out)
		}
		if (m == "normal" || m == "stale") && data["w52_high"] != float64(1250000) {
			t.Fatal(out)
		}
		if m == "empty" && data["fundamentals_unavailable_reason"] != "데이터 없음" {
			t.Fatal(out)
		}
		if m == "stale" && data["fundamentals_stale"] != true {
			t.Fatal(out)
		}
	}
}

func TestSWP12F2USMinutePartialFailure(t *testing.T) {
	now := time.Date(2026, 10, 20, 15, 0, 0, 0, time.UTC)
	ts := now.Add(-time.Minute)
	raw, _ := json.Marshal(marketdata.MinuteBar{Ts: ts.Unix(), Open: 200, High: 201, Low: 199, Cls: 200, Vol: 10, Session: "regular", CaptureCoverage: "complete", Finality: "final"})
	bus := f2Bus(t, map[string][]string{"md:candle:AAPL:1m": {string(raw)}})
	storeFailed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if storeFailed {
			http.Error(w, "unavailable", 503)
			return
		}
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Verified: true, Health: "healthy", Bars: []chartCacheBar{f1Bar(ts, 200)}})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, MarketData: bus, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(deps))
	for _, c := range []struct {
		storeFail, feedFail bool
		status              int
	}{{false, false, 200}, {true, false, 200}, {false, true, 200}, {true, true, 502}} {
		storeFailed = c.storeFail
		deps.MarketData = bus
		if c.feedFail {
			deps.MarketData = nil
		}
		status, out := f2JSON(t, app, "/minute/AAPL?market=us&exchange=NAS&session=regular&from=20261020&to=20261020")
		if status != c.status || out["store_query_failed"] != c.storeFail || out["feed_query_failed"] != c.feedFail || out["partial"] != (c.storeFail || c.feedFail) {
			t.Fatal(status, out)
		}
		rows := out["candles"].([]any)
		if c.status == 200 && (len(rows) != 1 || rows[0].(map[string]any)["c"] != float64(200)) {
			t.Fatal(out)
		}
	}
}

func TestSWP12F2DailyQuotedAtDoesNotInvalidateBars(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	quoted := "2026-10-20T10:59:00Z"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bar := f1Bar(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), 1125000)
		bar.QuotedAt = &quoted
		p3cCacheWire(t, w, r, []chartCacheBar{bar}, "healthy")
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL}
	for _, v := range []string{"2026-10-20T10:59:00Z", "unknown"} {
		quoted = v
		r, fail := fetchChartCache(deps, "009150", "krx", "D", "20261020", "20261020", false, now)
		if fail != "" || len(r.Bars) != 1 || r.Bars[0].Candle.Close != 1125000 {
			t.Fatal(r, fail)
		}
	}
}

func TestSWP12F2SafetyFailureKeepsPrimaryRows(t *testing.T) {
	for _, failed := range []bool{false, true} {
		fields := []string{"entry_safety", `{"connected":true,"provider":"kis"}`}
		if failed {
			fields = nil
		}
		today := marketdata.TodayKST(time.Now())
		bus := f2Bus(t, map[string][]string{"md:feed:status": fields,
			"md:vi:active":     {"009150", `{"active":"1","source":"kis","business_date":"` + today + `"}`},
			"md:market-status": {"kospi", `{"jstatus":"1","source":"kis","business_date":"` + today + `"}`}})
		app := fiber.New()
		deps := &Deps{MarketData: bus}
		app.Get("/vi", marketRedisVI(deps))
		app.Get("/status", marketRedisMarketStatus(deps))
		for _, c := range []struct{ path, field string }{{"/vi", "active"}, {"/status", "markets"}} {
			status, out := f2JSON(t, app, c.path)
			if status != 200 || len(out[c.field].([]any)) != 1 || out["entry_safety_query_failed"] != failed || out["entry_safety"].(map[string]any)["connected"] != !failed {
				t.Fatal(status, out)
			}
		}
	}
}
