package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMinute60UsesCorePeriodCacheAndKeepsHealthGate(t *testing.T) {
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = 0 }()
	for _, health := range []string{"healthy", "gap", "unverified"} {
		t.Run(health, func(t *testing.T) {
			calls := 0
			ts := time.Date(2026, 10, 21, 10, 0, 0, 0, kstZone).Unix()
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
					From string        `json:"from"`
					To   string        `json:"to"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				if in.Key.Timeframe != "60m" || in.Key.Axis != "UN" || in.Key.Session != "UN" || in.From != "2026-10-21" || in.To != "2026-10-21" {
					t.Errorf("60m must use its exact core cache coordinate/range: %+v", in)
				}
				bar := p3cBar(ts, 123, "Forming")
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Verified: health != "unverified", Health: health, Bars: []chartCacheBar{bar}})
			}))
			defer core.Close()
			for repeat := 0; repeat < 2; repeat++ {
				bars, failure, facts := fetchStoreMinuteCandles(p3cPinnedDeps(core.URL), "000660", "unified", "60m", 400, "20261021", "20261021")
				if failure != "" {
					t.Fatal(failure)
				}
				if health == "healthy" {
					if len(bars) != 1 || bars[0].Ts != ts || bars[0].V != 123 || bars[0].Finality != "forming" || bars[0].CaptureCoverage != "complete" || facts.CurrentBarTs == nil || *facts.CurrentBarTs != ts {
						t.Fatalf("core aggregate/authority changed: bars=%+v facts=%+v", bars, facts)
					}
				} else if len(bars) != 0 || facts.EmptyReason == "" {
					t.Fatalf("large-minute gap guard weakened: bars=%+v facts=%+v", bars, facts)
				}
			}
			wantCalls := 1
			if health == "unverified" {
				wantCalls = 2
			}
			if calls != wantCalls {
				t.Fatalf("upstream calls=%d want=%d", calls, wantCalls)
			}
		})
	}
}

func TestMinute60PartialDisplayRequiresClosedBucketProof(t *testing.T) {
	for _, health := range []string{"gap", "unverified", "query_failed"} {
		t.Run(health, func(t *testing.T) {
			ts := time.Date(2026, 10, 21, 8, 0, 0, 0, kstZone).Unix()
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				forming := p3cBar(ts+3*3600, 40, "Forming")
				forming.CurrentBar = true
				_ = json.NewEncoder(w).Encode(chartCacheResponse{
					Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: health, Verified: health == "gap",
					Bars:       []chartCacheBar{p3cBar(ts, 10, "Closed"), p3cBar(ts+3600, 20, "Closed"), p3cBar(ts+2*3600, 30, "Closed"), forming},
					Continuity: []chartCacheContinuity{{Ts: ts, State: "healthy"}, {Ts: ts + 3600, State: "gap"}},
				})
			}))
			defer core.Close()
			bars, failure, facts := fetchStoreMinuteCandles(p3cPinnedDeps(core.URL), "035420", "unified", "60m", 400, "20261021", "20261021")
			if failure != "" {
				t.Fatal(failure)
			}
			if health == "gap" {
				if len(bars) != 1 || bars[0].Ts != ts || bars[0].V != 10 || bars[0].Finality != "final" || facts.EmptyReason != "일부 데이터 없음" || facts.ProviderErrorClass != "gap" || facts.CurrentBarTs != nil {
					t.Fatalf("partial display lost proof/state: bars=%+v facts=%+v", bars, facts)
				}
			} else if len(bars) != 0 {
				t.Fatalf("unverified/failed series leaked bars: %+v", bars)
			}
		})
	}
}

func TestMinute60FirstWindowAndExplicitHistory(t *testing.T) {
	contract, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	doc, err := buildWTSCalendar(contract, table, nil, nil, p3cPinnedNow)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := writeCalendarAtomic(NewWTSCalendar(root).path(), doc); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, clock, period, to, wantFrom, wantTo string }{
		{"first", "2026-10-21T18:00:00+09:00", "60m", "", "2026-10-21", "2026-10-21"},
		{"holiday", "2026-10-04T12:00:00+09:00", "60m", "", "2026-10-02", "2026-10-02"},
		{"before_open", "2026-10-21T00:10:00+09:00", "60m", "", "2026-10-20", "2026-10-20"},
		{"monday_before_open", "2026-10-26T00:10:00+09:00", "60m", "", "2026-10-23", "2026-10-23"},
		{"before_first_hour", "2026-10-21T08:30:00+09:00", "60m", "", "2026-10-20", "2026-10-20"},
		{"first_hour_complete", "2026-10-21T09:00:00+09:00", "60m", "", "2026-10-21", "2026-10-21"},
		{"drag", "2026-10-21T18:00:00+09:00", "60m", "20261020", "2026-10-19", "2026-10-20"},
		{"other_period", "2026-10-21T18:00:00+09:00", "3m", "", "2026-10-20", "2026-10-21"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.clock)
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
					From string        `json:"from"`
					To   string        `json:"to"`
				}
				if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				if in.From != tc.wantFrom || in.To != tc.wantTo {
					t.Errorf("range=%s..%s want=%s..%s", in.From, in.To, tc.wantFrom, tc.wantTo)
				}
				json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{}})
			}))
			defer core.Close()
			_, failure := fetchChartCache(&Deps{RustEngine: core.URL, DataRoot: root}, "005930", "unified", tc.period, "", tc.to, false, now)
			if failure != "" {
				t.Fatal(failure)
			}
		})
	}
}
