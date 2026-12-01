package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

const n38Code = "005930"

func n38Desk(t *testing.T, core *httptest.Server, axis, clock, price string, emptyBook bool, retainedOnly bool) (func(time.Time) lastKnownOrderbookDTO, *atomic.Int32) {
	t.Helper()
	body, err := os.ReadFile("../../tests/fixtures/kis/FHKST01010200/success.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Status string            `json:"rt_cd"`
		Book   map[string]string `json:"output1"`
		Quote  map[string]string `json:"output2"`
	}
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatal(err)
	}
	fixture.Book["aspr_acpt_hour"], fixture.Quote["stck_prpr"] = clock, price
	if emptyBook {
		for i := 1; i <= 10; i++ {
			fixture.Book["askp"+strconv.Itoa(i)], fixture.Book["bidp"+strconv.Itoa(i)] = "0", "0"
		}
	}

	marketCode := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture-token","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/uapi/domestic-stock/v1/quotations/inquire-asking-price-exp-ccn" ||
			r.Header.Get("tr_id") != "FHKST01010200" || r.URL.Query().Get("FID_COND_MRKT_DIV_CODE") != marketCode ||
			r.URL.Query().Get("FID_INPUT_ISCD") != n38Code {
			t.Errorf("unexpected KIS request %s %s", r.Method, r.URL)
		}
		_ = json.NewEncoder(w).Encode(fixture)
	}))
	t.Cleanup(upstream.Close)

	var now time.Time
	d := preopenDeps(t, "kr", core.URL)
	d.LastKnownQuotes = nil
	if retainedOnly {
		d.RustEngine = ""
	}
	calendar := closedDisplayCalendar()
	for _, venue := range []string{"krx", "nxt"} {
		n14IAddCalendarDays(calendar, "kr", venue, map[string]string{"20261201": calendarRuleOpen, "20261202": calendarRuleOpen})
	}
	d.OrderAuthority.Calendar = calendar
	d.OrderAuthority.Now = func() time.Time { return now }
	d.KIS = kis.NewClient(auth.NewManager(&config.Config{MyApp: "n38-" + t.Name(), MySec: "synthetic", ProdUrl: upstream.URL}))

	app := fiber.New()
	app.Get("/book", marketRedisOrderbook(d))
	return func(at time.Time) lastKnownOrderbookDTO {
		t.Helper()
		now = at
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/book?market=kr&include_stale=true&venue="+axis+"&codes="+n38Code, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Orderbooks []lastKnownOrderbookDTO `json:"orderbooks"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != http.StatusOK || len(result.Orderbooks) != 1 {
			t.Fatalf("book status=%d result=%+v err=%v", resp.StatusCode, result, err)
		}
		return result.Orderbooks[0]
	}, &calls
}

func n38CheckBook(t *testing.T, got lastKnownOrderbookDTO, session, kstClock string) {
	t.Helper()
	if session == "" {
		if got.StaleReason != closedBookUnverified || got.Present || got.QuotedAt != nil {
			t.Fatalf("unverified response = %+v", got)
		}
		return
	}
	at, err := time.ParseInLocation("2006-01-02 150405", "2026-12-01 "+kstClock, kstZone)
	if err != nil {
		t.Fatal(err)
	}
	if got.StaleReason != closedBookVerified || got.ClosingSession != session || !got.Present ||
		got.QuotedAt == nil || *got.QuotedAt != at.UTC().Format(time.RFC3339) ||
		got.PriceDate != "2026-12-01" || !got.DisplayOnly || len(got.AskPrices) != 10 || len(got.BidPrices) != 10 {
		t.Fatalf("verified response = %+v, want %s %s", got, session, at)
	}
}

func TestN38NXTAndUnifiedFormingDailyBook(t *testing.T) {
	closed := time.Date(2026, 12, 1, 20, 0, 0, 0, kstZone)
	for _, tc := range []struct {
		name, axis, marketCode, clock, session string
		retainedAt                             time.Time
		readDaily                              bool
		calls                                  int32
	}{
		{"NX retained file", "nxt", "NX", "195959", "after", closed, false, 1},
		{"UN observed row", "unified", "UN", "195959", "after", closed.Add(time.Second), false, 1},
		{"NX daily observation", "nxt", "NX", "195959", "after", closed.Add(-time.Second), true, 1},
		{"UN pre-close evidence", "unified", "UN", "195959", "", closed.Add(-time.Second), false, 0},
		{"NX main", "nxt", "NX", "151959", "regular", closed, false, 1},
		{"NX restricted order entry", "nxt", "NX", "152959", "", closed, false, 1},
		{"UN regular", "unified", "UN", "152959", "regular", closed, false, 1},
		{"UN market break", "unified", "UN", "153001", "", closed, false, 1},
		{"NX before premarket", "nxt", "NX", "075959", "", closed, false, 1},
		{"UN after close", "unified", "UN", "200001", "", closed, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dailyReads atomic.Int32
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Key      chartCacheKey   `json:"key"`
					AsOf     string          `json:"as_of"`
					From     string          `json:"from"`
					To       string          `json:"to"`
					Retained json.RawMessage `json:"retained_snapshot"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
					r.URL.Path != "/api/history-cache" || in.Key.Axis != tc.marketCode || in.Key.Session != tc.marketCode ||
					in.Key.Timeframe != "D" || in.Key.Symbol != n38Code {
					t.Errorf("unexpected core request %s %+v err=%v", r.URL.Path, in, err)
					http.Error(w, "wrong history request", http.StatusBadRequest)
					return
				}
				bar := preopenBar("2026-12-01T00:00:00Z", 296000, 100)
				bar.State, bar.CurrentBar = "Forming", true
				bar.Settlement = closed.Add(10 * time.Hour).Unix()
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Bars: []chartCacheBar{bar}}
				if in.Retained != nil {
					out.Reason = "retained_traded_observations"
					stamp := tc.retainedAt.UTC().Format(time.RFC3339)
					if tc.name == "UN observed row" {
						out.Bars[0].BarObservedAt = &stamp
					} else {
						out.CacheObservedAt = &stamp
					}
				} else {
					dailyReads.Add(1)
					if in.From != "2026-12-01" || in.To != in.From || !in.Key.Adjusted {
						t.Errorf("unexpected display daily coordinates: %+v", in)
					}
					out.Verified = true
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			t.Cleanup(core.Close)

			read, calls := n38Desk(t, core, tc.axis, tc.clock, "296000", false, !tc.readDaily)
			if tc.readDaily {
				got := read(closed.Add(-time.Second))
				if calls.Load() != 0 || dailyReads.Load() != 0 || got.StaleReason == closedBookVerified {
					t.Fatalf("pre-close lookup: book=%+v KIS=%d daily=%d", got, calls.Load(), dailyReads.Load())
				}
			}
			for i := 0; i < 2; i++ {
				n38CheckBook(t, read(closed.Add(6*time.Minute)), tc.session, tc.clock)
				if calls.Load() != tc.calls {
					t.Fatalf("poll %d: KIS calls=%d, want %d", i, calls.Load(), tc.calls)
				}
			}
			if tc.readDaily && dailyReads.Load() != 1 {
				t.Fatalf("daily observations=%d, want 1", dailyReads.Load())
			}
		})
	}
}

func TestN38KRXColdAfterWindow(t *testing.T) {
	for _, tc := range []struct{ name, health, reason, price, session string }{
		{"verified close", "healthy", "", "1111000", "after"},
		{"verified no trade", "no_trade", "window_no_trade", "1110000", "after"},
		{"unverified", "no_trade", "window_no_trade_so_far", "1110000", ""},
		{"failed", "", "", "1110000", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			day := time.Date(2026, 12, 1, 0, 0, 0, 0, kstZone)
			closed := day.Add(20 * time.Hour)
			data := preopenSources{rows: map[string][]chartCacheBar{
				"kr|J|J|3m|false": {preopenBar("2026-12-01T06:30:00Z", 1110000, 100)},
			}}
			var windowCalls atomic.Int32
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/history-cache" {
					data.serve(w, r)
					return
				}
				windowCalls.Add(1)
				var in struct {
					Key  chartCacheKey `json:"key"`
					From string        `json:"from"`
					To   string        `json:"to"`
					AsOf string        `json:"as_of"`
				}
				key := chartCacheKey{"kr", "J", n38Code, "30m", false, "J"}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.URL.Path != "/api/history-cache/window" ||
					in.Key != key || in.From != "2026-12-01" || in.To != in.From || in.AsOf != closed.UTC().Format(time.RFC3339) {
					t.Errorf("unexpected core window request %s %+v err=%v", r.URL.Path, in, err)
					http.Error(w, "wrong window request", http.StatusBadRequest)
					return
				}
				if tc.health == "" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				out := chartCacheResponse{Key: key, AsOf: in.AsOf, Source: "KIS", Health: tc.health, Reason: tc.reason, Bars: []chartCacheBar{}}
				out.Verified = tc.session != ""
				if out.Verified {
					out.WindowObservation = n22Observation(t, n38Code, day, closed, "1")
				}
				if tc.health == "healthy" {
					bar := preopenBar("2026-12-01T10:30:00Z", 1111000, 100)
					bar.Settlement = closed.Unix()
					out.Bars = []chartCacheBar{f1Bar(day.Add(16*time.Hour), 1110500), bar}
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			t.Cleanup(core.Close)

			read, calls := n38Desk(t, core, "krx", "195959", tc.price, false, false)
			for i := 0; i < 2; i++ {
				n38CheckBook(t, read(closed.Add(6*time.Minute)), tc.session, "195959")
				if calls.Load() != 1 || windowCalls.Load() != 1 {
					t.Fatalf("poll %d: KIS calls=%d window calls=%d, want one each", i, calls.Load(), windowCalls.Load())
				}
			}
		})
	}
}

func TestN38KRXClosingClockBoundary(t *testing.T) {
	data := preopenSources{rows: map[string][]chartCacheBar{
		"kr|J|J|3m|false": {preopenBar("2026-12-01T06:30:00Z", 296000, 100)},
	}}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	t.Cleanup(core.Close)
	at := time.Date(2026, 12, 1, 20, 6, 0, 0, kstZone)
	for _, tc := range []struct {
		clock, session string
		emptyBook      bool
	}{
		{"160000", "regular", false},
		{"155000", "regular", false},
		{"153001", "", false},
		{"000000", "", true},
		{"160000", "", true},
	} {
		t.Run(fmt.Sprintf("%s_empty_%t", tc.clock, tc.emptyBook), func(t *testing.T) {
			read, calls := n38Desk(t, core, "krx", tc.clock, "296000", tc.emptyBook, true)
			n38CheckBook(t, read(at), tc.session, tc.clock)
			if calls.Load() != 1 {
				t.Fatalf("KIS calls=%d, want 1", calls.Load())
			}
		})
	}
}
