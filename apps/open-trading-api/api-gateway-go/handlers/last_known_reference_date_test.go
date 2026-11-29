package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

func TestLastKnownReferenceDateNormalizesNativeAndLegacyJournalOnlyForPriorClose(t *testing.T) {
	cases := []struct {
		name, etDate, etTime, axis, reference, previousDate string
		price, previous                                     float64
	}{
		{"daytime-2359", "2026-11-11", "23:59:00", "daytime", "2026-11-12", "2026-11-11", 356.01, 355.53},
		{"daytime-0001", "2026-11-12", "00:01:00", "daytime", "2026-11-12", "2026-11-11", 356.01, 355.53},
		{"daytime-0359", "2026-11-12", "03:59:00", "daytime", "2026-11-12", "2026-11-11", 356.01, 355.53},
		{"daytime-rollover", "2026-11-11", "20:01:00", "daytime", "2026-11-12", "2026-11-11", 356.01, 355.53},
		{"after-before-rollover", "2026-11-11", "19:59:00", "after", "2026-11-11", "2026-11-10", 355.99, 348.5},
		{"sunday-to-monday", "2026-11-15", "20:01:00", "daytime", "2026-11-16", "2026-11-13", 361, 360},
	}
	for _, tc := range cases {
		for _, origin := range []string{"live", "legacy-journal"} {
			t.Run(tc.name+"/"+origin, func(t *testing.T) {
				quoted, err := time.ParseInLocation("2006-01-02 15:04:05", tc.etDate+" "+tc.etTime, ussession.Location())
				if err != nil {
					t.Fatal(err)
				}
				now := quoted.Add(5 * time.Second)
				data := preopenData()
				if tc.name == "sunday-to-monday" {
					for _, adjusted := range []bool{false, true} {
						key := preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: "regular", Timeframe: "D", Adjusted: adjusted})
						data.rows[key] = []chartCacheBar{preopenBar("2026-11-12T00:00:00Z", 350, 100), preopenBar("2026-11-13T00:00:00Z", 360, 100), preopenBar("2026-11-16T00:00:00Z", 360, 0)}
					}
				}
				core := httptest.NewServer(http.HandlerFunc(data.serve))
				defer core.Close()
				d := preopenDeps(t, "us", core.URL)
				d.OrderAuthority.Now = func() time.Time { return now }
				var live marketdata.Quote
				records := map[string]marketdata.LastKnownRecord{}
				originalClock := quoted.UTC().Format(time.RFC3339)
				if origin == "live" {
					live = marketdata.Quote{Code: "AAPL", Market: "us-nasdaq", SessionCode: tc.axis, Present: true, Price: tc.price, Date: quoted.Format("20060102"), TradeTime: quoted.Format("150405"), TZ: "America/New_York", KorDate: quoted.In(kstZone).Format("20060102"), KorTime: quoted.In(kstZone).Format("150405"), RecvTs: now.UnixMilli(), Change: tc.price - 348.5, ChangePct: (tc.price - 348.5) / 348.5 * 100}
					if day := lastKnownReferenceTradingDate(lastKnownLiveDTO(live, "us", tc.axis)); day != tc.reference {
						t.Fatal(day, tc.reference)
					}
				} else {
					record := n14BRecord("us", "AAPL", tc.axis, tc.etDate, originalClock, tc.price)
					records[tc.axis] = record
					dto, ok := lastKnownRecordDTO(record)
					if !ok || lastKnownReferenceTradingDate(dto) != tc.reference {
						t.Fatal(dto, ok)
					}
				}
				got := selectLastKnownPriceFromRecords(context.Background(), d, "us", tc.axis, "AAPL", live, now, records, nil, false)
				if got.Price == nil || *got.Price != tc.price || got.PreviousClose == nil || *got.PreviousClose != tc.previous || got.PreviousCloseDate != tc.previousDate || got.ChangePct == nil || math.Abs(*got.ChangePct-(tc.price-tc.previous)/tc.previous*100) > 1e-12 {
					t.Fatalf("wrong regular basis: %+v", got)
				}
				if got.PriceDate != tc.etDate || got.QuotedAt == nil || *got.QuotedAt != originalClock {
					t.Fatalf("native display date/time changed: %+v", got)
				}
			})
		}
	}
}

func TestDomesticReferenceDateHasNoOvernightShift(t *testing.T) {
	at := "2026-11-11T10:59:59Z"
	for _, axis := range []string{"krx", "nxt", "unified"} {
		q := lastKnownPriceDTO{Market: "kr", QuoteAxis: axis, PriceDate: "2026-11-11", QuotedAt: &at}
		if lastKnownReferenceTradingDate(q) != "2026-11-11" {
			t.Fatal(axis)
		}
	}
}

func TestUnsettledNewestRegularTradeBlocksOlderBasis(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone)
	old := preopenBar("2026-11-13T00:00:00Z", 172500, 100)
	provisional := preopenBar("2026-11-26T00:00:00Z", 160200, 100)
	provisional.State = "Forming"
	price, previous, rate := 164000.0, 160200.0, 2.37
	q := lastKnownPriceDTO{Market: "kr", QuoteAxis: "unified", PriceDate: "2026-11-27",
		Price: &price, PreviousClose: &previous, ChangePct: &rate, regularBars: []chartCacheBar{old, provisional}}
	lastKnownRegularBasis(context.Background(), nil, &q, now, 0)
	if q.PreviousClose == nil || *q.PreviousClose != 160200 || q.PreviousCloseDate != "" || q.ChangePct == nil || *q.ChangePct != 2.37 {
		t.Fatalf("provisional prior date let the older close overwrite the durable basis: %+v", q)
	}
	// A zero-volume row is not evidence of a newer regular trade.
	q.regularBars[1].Candle.Volume, q.regularBars[1].State = 0, "Closed"
	lastKnownRegularBasis(context.Background(), nil, &q, now, 0)
	if q.PreviousClose == nil || *q.PreviousClose != 172500 || q.PreviousCloseDate != "2026-11-13" {
		t.Fatalf("zero-volume row displaced the latest traded close: %+v", q)
	}
}

func TestRegularBasisComparesRawAndCanonicalDates(t *testing.T) {
	raw := chartCacheKey{Market: "kr", Axis: "J", Session: "J", Timeframe: "D"}
	canonical := raw
	canonical.Adjusted = true
	old := preopenBar("2026-11-13T00:00:00Z", 172500, 100)
	data := preopenSources{rows: map[string][]chartCacheBar{
		preopenKey(raw):       {old},
		preopenKey(canonical): {preopenBar("2026-11-26T00:00:00Z", 160200, 100)},
	}}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone)
	price := 164000.0
	q := lastKnownPriceDTO{Market: "kr", Symbol: "035420", QuoteAxis: "unified", PriceDate: "2026-11-27",
		Price: &price, regularBars: []chartCacheBar{old}}
	lastKnownRegularBasis(context.Background(), d, &q, now, 0)
	if q.PreviousClose == nil || *q.PreviousClose != 160200 || q.PreviousCloseDate != "2026-11-26" ||
		q.ChangePct == nil || math.Abs(*q.ChangePct-3800.0/160200*100) > 1e-12 {
		t.Fatalf("newer canonical prior close was overlooked: %+v", q)
	}
}

func TestNAVERReferenceBasisAcrossMidnight(t *testing.T) {
	for _, tc := range []struct {
		name, beforeBasisDate, afterBasisDate string
		newBar, oldBar                        bool
		beforeBase, afterBase                 float64
	}{
		{"latest regular bar available", "2026-11-13", "2026-11-26", true, true, 172500, 160200},
		{"latest regular bar missing", "2026-11-13", "2026-11-13", false, true, 172500, 172500},
		{"no regular bars", "", "", false, false, 172500, 160200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := preopenKey(chartCacheKey{Market: "kr", Axis: "J", Session: "J", Timeframe: "D"})
			var rows []chartCacheBar
			if tc.oldBar {
				rows = append(rows, preopenBar("2026-11-13T00:00:00Z", 172500, 100))
			}
			if tc.newBar {
				rows = append(rows, preopenBar("2026-11-26T00:00:00Z", 160200, 100))
			}
			data := preopenSources{rows: map[string][]chartCacheBar{key: rows}}
			updated := preopenSources{rows: map[string][]chartCacheBar{key: append(append([]chartCacheBar(nil), rows...), preopenBar("2026-11-26T00:00:00Z", 160200, 100))}}
			var latestArrived atomic.Bool
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if latestArrived.Load() {
					updated.serve(w, r)
				} else {
					data.serve(w, r)
				}
			}))
			defer core.Close()
			d := preopenDeps(t, "kr", core.URL)
			check := func(at, date, quoted, change, rate, basisDate string, base float64) {
				t.Helper()
				now, err := time.Parse(time.RFC3339, at)
				if err != nil {
					t.Fatal(err)
				}
				d.OrderAuthority.Now = func() time.Time { return now }
				record := n14BRecord("kr", "035420", "unified", date, quoted, 164000)
				record.Payload["change"] = change
				record.Payload["change_pct"] = rate
				q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "unified", "035420", marketdata.Quote{}, now, map[string]marketdata.LastKnownRecord{"unified": record}, nil, true)
				wantRate := (164000 - base) / base * 100
				if q.PriceDate != date || q.ReferenceTradingDate != date || q.PreviousCloseDate != basisDate ||
					q.PreviousClose == nil || *q.PreviousClose != base || q.ChangePct == nil || math.Abs(*q.ChangePct-wantRate) > 1e-9 || q.QueryFailed {
					t.Fatalf("at %s: price date=%q reference=%q prior date=%q prior=%v rate=%v failed=%t; want date=%q prior date=%q prior=%g rate=%g", at, q.PriceDate, q.ReferenceTradingDate, q.PreviousCloseDate, q.PreviousClose, q.ChangePct, q.QueryFailed, date, basisDate, base, wantRate)
				}
				t.Logf("at %s: price date=%s reference=%s prior date=%q prior=%g rate=%.6f", at, q.PriceDate, q.ReferenceTradingDate, q.PreviousCloseDate, *q.PreviousClose, *q.ChangePct)
			}
			check("2026-11-26T23:59:59+09:00", "2026-11-26", "2026-11-26T19:59:59+09:00", "-8500", "-4.927536231884058", tc.beforeBasisDate, tc.beforeBase)
			check("2026-11-27T00:00:01+09:00", "2026-11-26", "2026-11-26T19:59:59+09:00", "-8500", "-4.927536231884058", tc.beforeBasisDate, tc.beforeBase)
			check("2026-11-27T23:59:59+09:00", "2026-11-27", "2026-11-27T19:59:59+09:00", "3800", "2.372034956304619", tc.afterBasisDate, tc.afterBase)
			check("2026-11-28T00:00:01+09:00", "2026-11-27", "2026-11-27T19:59:59+09:00", "3800", "2.372034956304619", tc.afterBasisDate, tc.afterBase)
			if tc.oldBar && !tc.newBar {
				latestArrived.Store(true)
				check("2026-11-28T00:00:07+09:00", "2026-11-27", "2026-11-27T19:59:59+09:00", "3800", "2.372034956304619", "2026-11-26", 160200)
			}
		})
	}
}

func TestReferenceBasisKeepsCanonicalRowsWhenReadonlyCacheIsEmpty(t *testing.T) {
	data := preopenData()
	delete(data.rows, preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: "regular", Timeframe: "D"}))
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var input struct {
			Key      chartCacheKey   `json:"key"`
			Retained json.RawMessage `json:"retained_snapshot"`
		}
		_ = json.Unmarshal(raw, &input)
		if len(input.Retained) > 0 && input.Key.Adjusted {
			http.Error(w, "synthetic readonly miss", 503)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		data.serve(w, r)
	}))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	quoted, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-11-11 20:01:00", ussession.Location())
	now := quoted.Add(time.Second)
	d.OrderAuthority.Now = func() time.Time { return now }
	record := n14BRecord("us", "AAPL", "daytime", "2026-11-11", quoted.UTC().Format(time.RFC3339), 356.01)
	got := selectLastKnownPriceFromRecords(context.Background(), d, "us", "daytime", "AAPL", marketdata.Quote{}, now, map[string]marketdata.LastKnownRecord{"daytime": record}, nil, true)
	if got.PreviousClose == nil || *got.PreviousClose != 355.53 || got.PreviousCloseDate != "2026-11-11" || got.PriceDate != "2026-11-11" {
		t.Fatalf("available canonical basis was erased: %+v", got)
	}
}

// Manual read-only evidence replay; regular D rows and native journal records
// come from copied public files, never a provider or a canned result DTO.
func TestPersonalUSReferenceDateReplay(t *testing.T) {
	root := os.Getenv("WTS_US_BASIS_REPLAY_ROOT")
	if root == "" {
		t.Skip("manual read-only US reference replay")
	}
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		CapturedAt string `json:"captured_at"`
		Files      []struct {
			Key     chartCacheKey `json:"key"`
			Missing bool          `json:"missing"`
		} `json:"files"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, manifest.CapturedAt)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(root, "records.json"))
	if err != nil {
		t.Fatal(err)
	}
	var captured map[string]map[string]marketdata.LastKnownRecord
	if err = json.Unmarshal(raw, &captured); err != nil {
		t.Fatal(err)
	}
	result := map[string]any{"captured_at": manifest.CapturedAt}
	for _, symbol := range []string{"MSFT", "AMZN"} {
		data := preopenSources{rows: map[string][]chartCacheBar{}, observed: map[string]string{}}
		inputs := []map[string]any{}
		for _, file := range manifest.Files {
			if file.Missing || file.Key.Symbol != symbol {
				continue
			}
			keyBytes, _ := json.Marshal(file.Key)
			sum := sha256.Sum256(keyBytes)
			path := filepath.Join(root, fmt.Sprintf("%x.json", sum))
			content, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			var saved struct {
				Key  chartCacheKey     `json:"key"`
				Bars []json.RawMessage `json:"bars"`
			}
			if e = json.Unmarshal(content, &saved); e != nil || saved.Key != file.Key {
				t.Fatal(path, e)
			}
			rows := []chartCacheBar{}
			for _, row := range saved.Bars {
				var bar chartCacheBar
				if e = json.Unmarshal(row, &bar.Candle); e != nil {
					t.Fatal(e)
				}
				rows = append(rows, bar)
			}
			data.rows[preopenKey(file.Key)] = rows
			info, e := os.Stat(path)
			if e != nil {
				t.Fatal(e)
			}
			data.observed[preopenKey(file.Key)] = info.ModTime().UTC().Format(time.RFC3339Nano)
			digest := sha256.Sum256(content)
			inputs = append(inputs, map[string]any{"key": file.Key, "sha256": fmt.Sprintf("%x", digest), "rows": len(rows)})
		}
		core := httptest.NewServer(http.HandlerFunc(data.serve))
		d := preopenDeps(t, "us", core.URL)
		d.OrderAuthority.Now = func() time.Time { return at }
		catalog, _ := json.Marshal([]map[string]string{{"symbol": symbol, "exchange": "NAS"}})
		if e := os.WriteFile(filepath.Join(d.DataRoot, "shared/catalog/us/symbols.json"), catalog, 0640); e != nil {
			t.Fatal(e)
		}
		records := captured[symbol]
		native, ok := records["daytime"]
		if !ok {
			t.Fatal("no actual daytime record", symbol)
		}
		got := selectLastKnownPriceFromRecords(context.Background(), d, "us", "daytime", symbol, marketdata.Quote{}, at, records, nil, true)
		if got.Price == nil || got.PreviousClose == nil || got.ChangePct == nil || got.PriceDate != native.PriceDate || got.QuotedAt == nil || native.QuotedAt == nil || *got.QuotedAt != *native.QuotedAt {
			t.Fatalf("missing/relabeled evidence %s: %+v", symbol, got)
		}
		result[symbol] = map[string]any{"selected": got, "reference_trading_date": lastKnownReferenceTradingDate(got), "cache_inputs": inputs}
		core.Close()
	}
	resultBytes, _ := json.MarshalIndent(result, "", "  ")
	if path := os.Getenv("WTS_US_BASIS_REPLAY_OUT"); path != "" {
		if e := os.WriteFile(path, resultBytes, 0640); e != nil {
			t.Fatal(e)
		}
	}
	fmt.Println(string(resultBytes))
}

func TestReferenceBasisReadsExistingCanonicalCacheDuringStoredOnlyStage(t *testing.T) {
	data := preopenData()
	delete(data.rows, preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: "regular", Timeframe: "D"}))
	var ordinary atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-MTD-Retained-Signature") == "" {
			ordinary.Add(1)
		}
		data.serve(w, r)
	}))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	quoted, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-11-11 20:01:00", ussession.Location())
	now := quoted.Add(time.Second)
	d.OrderAuthority.Now = func() time.Time { return now }
	record := n14BRecord("us", "AAPL", "daytime", "2026-11-11", quoted.UTC().Format(time.RFC3339), 356.01)
	got := selectLastKnownPriceFromRecords(context.Background(), d, "us", "daytime", "AAPL", marketdata.Quote{}, now, map[string]marketdata.LastKnownRecord{"daytime": record}, nil, false)
	if got.PreviousClose == nil || *got.PreviousClose != 355.53 || got.PreviousCloseDate != "2026-11-11" || ordinary.Load() != 0 {
		t.Fatalf("stored-only lost known regular basis or fetched provider: %+v calls=%d", got, ordinary.Load())
	}
}

func TestShiftedDaytimeBasisDoesNotTrustUnverifiedOriginalETDayDelta(t *testing.T) {
	quoted := "2026-11-12T01:01:00Z"
	at, _ := time.Parse(time.RFC3339, quoted)
	record := n14BRecord("us", "AAPL", "daytime", "2026-11-11", quoted, 356.01)
	record.Payload["change"], record.Payload["change_pct"] = "7.51", "2.15"
	d := &Deps{LastKnownQuotes: n14BWriteRecords(t, record)}
	got := selectLastKnownPriceFromRecords(context.Background(), d, "us", "daytime", "AAPL", marketdata.Quote{}, at.Add(time.Second), map[string]marketdata.LastKnownRecord{"daytime": record}, nil, false)
	if got.Price == nil || *got.Price != 356.01 || got.PriceDate != "2026-11-11" || got.QuotedAt == nil || *got.QuotedAt != quoted || got.ReferenceTradingDate != "2026-11-12" || got.PreviousClose != nil || got.ChangePct != nil || got.Change != nil {
		t.Fatalf("unknown target basis became an old ratio: %+v", got)
	}
}
