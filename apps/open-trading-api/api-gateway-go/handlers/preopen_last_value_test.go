package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type preopenSources struct {
	rows     map[string][]chartCacheBar
	observed map[string]string
}

func preopenKey(key chartCacheKey) string {
	return fmt.Sprintf("%s|%s|%s|%s|%t", key.Market, key.Axis, key.Session, key.Timeframe, key.Adjusted)
}
func preopenBar(at string, price, volume float64) chartCacheBar {
	ts, _ := time.Parse(time.RFC3339, at)
	b := f1Bar(ts, price)
	b.Candle.Volume = volume
	return b
}
func preopenData() preopenSources {
	s := preopenSources{rows: map[string][]chartCacheBar{}}
	for _, axis := range []string{"J", "NX", "UN"} {
		price, volume := 1290000.0, 1618208.0
		if axis == "J" {
			price, volume = 1277000, 3440919
		}
		if axis == "UN" {
			volume = 5059127
		}
		prior := 1212000.0
		if axis != "J" {
			prior = 1198000
		}
		s.rows[preopenKey(chartCacheKey{Market: "kr", Axis: axis, Session: axis, Timeframe: "D"})] = []chartCacheBar{preopenBar("2026-11-10T00:00:00Z", prior, 3419722), preopenBar("2026-11-11T00:00:00Z", price, volume), preopenBar("2026-11-12T00:00:00Z", 1277000, 0)}
		last := 1290000.0
		if axis == "J" {
			last = 1291000
		}
		s.rows[preopenKey(chartCacheKey{Market: "kr", Axis: axis, Session: axis, Timeframe: "3m"})] = []chartCacheBar{preopenBar("2026-11-11T06:30:00Z", 1277000, 274897), preopenBar("2026-11-11T10:57:00Z", last, 6844)}
	}
	s.rows[preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: "regular", Timeframe: "D"})] = []chartCacheBar{preopenBar("2026-11-10T00:00:00Z", 348.5, 10000), preopenBar("2026-11-11T00:00:00Z", 355.53, 12000), preopenBar("2026-11-12T00:00:00Z", 355.53, 0)}
	for i, axis := range []string{"daytime", "premarket", "regular", "after"} {
		times := []string{"2026-11-12T08:57:00Z", "2026-11-11T14:27:00Z", "2026-11-11T20:57:00Z", "2026-11-11T21:57:00Z"}
		prices := []float64{356.01, 351.25, 355.53, 355.83}
		s.rows[preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: axis, Timeframe: "3m"})] = []chartCacheBar{preopenBar(times[i], prices[i], 10)}
	}

	for _, axis := range []string{"J", "NX", "UN"} {
		k := preopenKey(chartCacheKey{Market: "kr", Axis: axis, Session: axis, Timeframe: "D"})
		rows := s.rows[k]
		if axis == "J" {
			rows[1].Candle.Open, rows[1].Candle.High, rows[1].Candle.Low = 1206000, 1290000, 1193000
		} else {
			rows[1].Candle.Open, rows[1].Candle.High, rows[1].Candle.Low = 1188000, 1294000, 1175000
		}
		s.rows[k] = rows
	}
	for key, rows := range s.rows {
		if strings.Contains(key, "|D|false") {
			s.rows[strings.TrimSuffix(key, "false")+"true"] = rows
		}
	}
	return s
}
func (s preopenSources) serve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key      chartCacheKey `json:"key"`
		AsOf     string        `json:"as_of"`
		Before   string        `json:"before"`
		Limit    int           `json:"limit"`
		Retained *struct {
			Before string `json:"before"`
			Limit  int    `json:"limit"`
		} `json:"retained_snapshot"`
	}
	body, _ := io.ReadAll(r.Body)
	if json.Unmarshal(body, &in) != nil {
		w.WriteHeader(400)
		return
	}
	now, _ := time.Parse(time.RFC3339, in.AsOf)
	out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: map[string]string{"kr": "KIS", "us": "LS"}[in.Key.Market], Health: "healthy", Verified: true}
	if observed := s.observed[preopenKey(in.Key)]; observed != "" {
		out.CacheObservedAt = &observed
	}
	snapshot := in.Retained != nil
	if snapshot {
		in.Before, in.Limit = in.Retained.Before, in.Retained.Limit
		signed, _ := json.Marshal(struct {
			Key    chartCacheKey `json:"key"`
			AsOf   string        `json:"as_of"`
			Before string        `json:"before,omitempty"`
			Limit  int           `json:"limit"`
		}{in.Key, in.AsOf, in.Before, in.Limit})
		if r.Header.Get("X-MTD-Retained-Signature") != retainedSignature([]byte("synthetic-retained-secret-32-bytes"), signed) {
			w.WriteHeader(401)
			return
		}
	}
	if snapshot {
		out.Reason = "retained_traded_observations"
		out.Verified = false
	}
	for _, b := range s.rows[preopenKey(in.Key)] {
		date := time.Unix(b.Candle.Ts, 0).UTC().Format("2006-01-02")
		if snapshot && (in.Key.Timeframe != "D" && b.Candle.Volume <= 0 || in.Before != "" && date >= in.Before || strings.HasSuffix(in.Key.Timeframe, "m") && b.Candle.Ts > now.Unix()) {
			continue
		}
		if strings.HasSuffix(in.Key.Timeframe, "m") {
			b.Settlement = b.Candle.Ts + 180
		} else {
			day, _ := time.Parse("2006-01-02", date)
			b.Settlement = day.Add(16 * time.Hour).Unix()
			if in.Key.Market == "us" {
				day, _ = time.ParseInLocation("2006-01-02", date, ussession.Location())
				b.Settlement = day.Add(16 * time.Hour).Unix()
			}
		}
		b.CurrentBar = now.Unix() < b.Settlement
		b.State = "Closed"
		if b.CurrentBar {
			b.State = "Forming"
		}
		out.Bars = append(out.Bars, b)
	}
	sort.Slice(out.Bars, func(i, j int) bool { return out.Bars[i].Candle.Ts < out.Bars[j].Candle.Ts })
	if snapshot && in.Limit > 0 && len(out.Bars) > in.Limit {
		out.Bars = out.Bars[len(out.Bars)-in.Limit:]
	}
	_ = json.NewEncoder(w).Encode(out)
}
func preopenDeps(t *testing.T, market, core string) *Deps {
	t.Helper()
	now, _ := time.Parse(time.RFC3339, "2026-11-11T22:19:00Z")
	if market == "us" {
		now, _ = time.Parse(time.RFC3339, "2026-11-12T08:59:00Z")
	}
	root := t.TempDir()
	catalog := filepath.Join(root, "shared/catalog/us")
	_ = os.MkdirAll(catalog, 0755)
	_ = os.WriteFile(filepath.Join(catalog, "symbols.json"), []byte(`[{"symbol":"AAPL","exchange":"NAS"}]`), 0640)
	record := n14BRecord("kr", "000660", "unified", "2026-11-11", "2026-11-11T10:59:59Z", 1290000)
	record.Payload["change"], record.Payload["change_pct"], record.Payload["strength"] = "78000", "6.44", "114.73"
	return &Deps{DataRoot: root, RustEngine: core, RetainedHistory: newRetainedHistoryReader(core, []byte("synthetic-retained-secret-32-bytes")), LastKnownQuotes: n14BWriteRecords(t, record), projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
}
func TestPreopenLastValueUsesActualTradesAndPriorRegularClose(t *testing.T) {
	data := preopenData()
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	for _, tc := range []struct {
		market, axis    string
		price, previous float64
	}{{"kr", "krx", 1291000, 1212000}, {"kr", "nxt", 1290000, 1212000}, {"kr", "unified", 1290000, 1212000}, {"us", "daytime", 356.01, 355.53}, {"us", "premarket", 351.25, 348.5}, {"us", "regular", 355.53, 348.5}, {"us", "after", 355.83, 348.5}} {
		t.Run(tc.market+"/"+tc.axis, func(t *testing.T) {
			d := preopenDeps(t, tc.market, core.URL)
			code := "000660"
			if tc.market == "us" {
				code = "AAPL"
			}
			q := selectLastKnownPrice(context.Background(), d, tc.market, tc.axis, code, marketdata.Quote{}, d.OrderAuthority.Now())
			if q.Price == nil || *q.Price != tc.price || q.PreviousClose == nil || *q.PreviousClose != tc.previous || q.ChangePct == nil || *q.ChangePct == 0 || q.PriceDate == "2026-11-12" && tc.axis != "daytime" || q.QuoteAxis != tc.axis || !q.DisplayOnly {
				t.Fatalf("placeholder/current-day basis won: %+v", q)
			}
			if tc.axis == "krx" && (q.Source != "minute_close" || q.BasisSession != "after" || q.BasisStart == nil || *q.BasisStart != "2026-11-11T10:57:00Z" || q.QuotedAt != nil) {
				t.Fatalf("bar basis was relabelled as a tick: %+v", q)
			}
			if tc.axis == "unified" && (q.Source != "feed_snapshot" || q.QuotedAt == nil || *q.QuotedAt != "2026-11-11T10:59:59Z" || q.Strength == nil || *q.Strength != 114.73) {
				t.Fatalf("actual native trade was discarded: %+v", q)
			}
		})
	}
}

// Existing offline E2E transport: only synthetic core responses and this product
// handler are exposed on a job-owned loopback port; no broker client is created.
func TestPreopenE2EGateway(t *testing.T) {
	listen := os.Getenv("WTS_PREOPEN_E2E_LISTEN")
	if listen == "" {
		t.Skip("manual isolated E2E fixture")
	}
	if !strings.HasPrefix(listen, "127.0.0.1:") {
		t.Fatal("loopback only")
	}
	data := preopenData()
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	kr, us := preopenDeps(t, "kr", core.URL), preopenDeps(t, "us", core.URL)
	staleData, freshData := intradayData(false), intradayData(true)
	staleCore := httptest.NewServer(http.HandlerFunc(staleData.serve))
	defer staleCore.Close()
	freshCore := httptest.NewServer(http.HandlerFunc(freshData.serve))
	defer freshCore.Close()
	intradayAt, _ := time.Parse(time.RFC3339, "2026-11-12T01:51:22Z")
	staleDeps, freshDeps := intradayDeps(t, staleCore.URL, intradayAt), intradayDeps(t, freshCore.URL, intradayAt)
	basisData := preopenData()
	delete(basisData.rows, preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: "regular", Timeframe: "D"}))
	basisCore := httptest.NewServer(http.HandlerFunc(basisData.serve))
	defer basisCore.Close()
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/api/markets/realtime/prices", func(c *fiber.Ctx) error {
		d := kr
		if c.Query("fixture_case") == "intraday-stalled" {
			d = staleDeps
		}
		if c.Query("fixture_case") == "intraday-cached" {
			d = freshDeps
		}
		if c.Query("market") == "us" {
			d = us
		}
		if stamp := c.Query("fixture_asof"); stamp != "" {
			at, err := time.Parse(time.RFC3339, stamp)
			if err != nil {
				return c.SendStatus(400)
			}
			copy := *d
			copy.OrderAuthority = &OrderAuthority{Now: func() time.Time { return at }}
			d = &copy
		}
		if c.Query("fixture_case") == "r2-closed" {
			at := lastKnownNow(d)
			d = intradayDeps(t, staleCore.URL, at)
			local := at.In(kstZone)
			ownedAt := time.Date(local.Year(), local.Month(), local.Day(), 15, 30, 0, 0, kstZone)
			own := n14BRecord("kr", "000660", "krx", local.Format("2006-01-02"), ownedAt.UTC().Format(time.RFC3339), 1271000)
			own.Payload["change"], own.Payload["change_pct"] = "-6000", "-0.47"
			current := n14BRecord("kr", "000660", "unified", local.Format("2006-01-02"), at.Add(-10*time.Second).UTC().Format(time.RFC3339), 1285000)
			current.Payload["change"], current.Payload["change_pct"] = "8000", "0.63"
			d.LastKnownQuotes = n14BWriteRecords(t, own, current)
		}
		if c.Query("fixture_case") == "us-reference" {
			at := lastKnownNow(d)
			d = preopenDeps(t, "us", basisCore.URL)
			d.OrderAuthority = &OrderAuthority{Now: func() time.Time { return at }, Calendar: n6Calendar{state: map[string]string{"regular": "KnownOpen"}}}
			record := n14BRecord("us", "AAPL", "daytime", "2026-11-11", "2026-11-12T01:01:00Z", 356.01)
			record.Payload["change"], record.Payload["change_pct"] = "7.51", "2.15"
			d.LastKnownQuotes = n14BWriteRecords(t, record)
		}
		return marketRedisLastKnownPrices(c, d)
	})
	app.Get("/health", func(c *fiber.Ctx) error { return c.SendString("preopen-fixture") })
	fmt.Println("isolated preopen fixture ready", listen)
	if err := app.Listen(listen); err != nil {
		t.Fatal(err)
	}
}

// Manual evidence replay reads public cache files only; the product selector
// still runs unchanged against an isolated core transport and real journal data.
func TestPreopenPersonalCacheReplay(t *testing.T) {
	root := os.Getenv("WTS_PREOPEN_CACHE_ROOT")
	if root == "" {
		t.Skip("manual read-only personal cache replay")
	}
	data := preopenSources{rows: map[string][]chartCacheBar{}, observed: map[string]string{}}
	manifest := []map[string]any{}
	for _, axis := range []string{"J", "NX", "UN"} {
		for _, period := range []string{"D", "3m"} {
			for _, adjusted := range []bool{false, true} {
				if period == "3m" && adjusted {
					continue
				}
				key := chartCacheKey{Market: "kr", Axis: axis, Symbol: "000660", Timeframe: period, Adjusted: adjusted, Session: axis}
				rawKey, _ := json.Marshal(key)
				sum := sha256.Sum256(rawKey)
				path := filepath.Join(root, fmt.Sprintf("%x.json", sum))
				raw, err := os.ReadFile(path)
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				var saved struct {
					Key  chartCacheKey     `json:"key"`
					Bars []json.RawMessage `json:"bars"`
				}
				if err = json.Unmarshal(raw, &saved); err != nil || saved.Key != key {
					t.Fatal(path, err)
				}
				rows := []chartCacheBar{}
				for _, item := range saved.Bars {
					var bar chartCacheBar
					if err = json.Unmarshal(item, &bar.Candle); err != nil {
						t.Fatal(err)
					}
					rows = append(rows, bar)
				}
				data.rows[preopenKey(key)] = rows
				if info, e := os.Stat(path); e == nil {
					data.observed[preopenKey(key)] = info.ModTime().UTC().Format(time.RFC3339Nano)
				}
				digest := sha256.Sum256(raw)
				manifest = append(manifest, map[string]any{"path": path, "sha256": fmt.Sprintf("%x", digest), "key": key, "rows": len(rows)})
			}
		}
	}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	if input := os.Getenv("WTS_PREOPEN_RECORD_INPUT"); input != "" {
		raw, err := os.ReadFile(input)
		if err != nil {
			t.Fatal(err)
		}
		var captured struct {
			TradeRecords map[string]marketdata.LastKnownRecord `json:"trade_records"`
		}
		if err = json.Unmarshal(raw, &captured); err != nil {
			t.Fatal(err)
		}
		records := []marketdata.LastKnownRecord{}
		for _, record := range captured.TradeRecords {
			record.SchemaVersion, record.AssetKind, record.Market, record.Symbol, record.RecordKind = marketdata.LastKnownSchema, "equity", "kr", "000660", "trade"
			records = append(records, record)
		}
		d.LastKnownQuotes = n14BWriteRecords(t, records...)
	} else if journal := os.Getenv("WTS_PREOPEN_JOURNAL_ROOT"); journal != "" {
		d.LastKnownQuotes = marketdata.NewLastKnownReader(journal)
	}
	if os.Getenv("WTS_PREOPEN_REPLAY_NOW") == "current" {
		at := time.Now()
		d.OrderAuthority.Now = func() time.Time { return at }
	}
	if raw := os.Getenv("WTS_PREOPEN_REPLAY_ASOF"); raw != "" {
		at, e := time.Parse(time.RFC3339Nano, raw)
		if e != nil {
			t.Fatal(e)
		}
		d.OrderAuthority.Now = func() time.Time { return at }
	}
	result := map[string]any{"as_of": d.OrderAuthority.Now().UTC().Format(time.RFC3339), "cache_inputs": manifest}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		q := selectLastKnownPrice(context.WithValue(context.Background(), lastKnownPollKey{}, time.Minute), d, "kr", axis, "000660", marketdata.Quote{}, d.OrderAuthority.Now())
		result[axis] = q
		if q.Price == nil || q.PriceDate == "" {
			t.Fatalf("no real observation for %s: %+v", axis, q)
		}
		if os.Getenv("WTS_PREOPEN_ASSERT_FROZEN") == "1" {
			want := 1290000.0
			if axis == "krx" {
				want = 1291000
			}
			if *q.Price != want || q.PriceDate != "2026-11-11" || q.PreviousClose == nil || *q.PreviousClose != 1212000 || q.ChangePct == nil || *q.ChangePct == 0 {
				t.Fatalf("real-cache replay %s: %+v", axis, q)
			}
		}
	}
	raw, _ := json.MarshalIndent(result, "", "  ")
	if out := os.Getenv("WTS_PREOPEN_REPLAY_OUT"); out != "" {
		if err := os.WriteFile(out, raw, 0640); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println(string(raw))
}
