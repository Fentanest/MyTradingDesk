package handlers

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestChartSeriesFactsPeriodWireParity(t *testing.T) {
	// A historical provisional row is not a current row. Both wire adapters
	// must preserve this distinction, provider evidence and nullable fields.
	raw := []byte(`{"empty_reason":"partial page","empty_kind":"not_ingested","current_bar_state":"not_expected","current_bar_ts":null,"current_bar_finality":"provisional","provider_finality":"provisional","current_bar_source":"provider","trading_date":"2026-11-05","period_seed":{"kind":"display_only"}}`)
	var kr engineSeriesFacts
	var us overseasChartEngineResponse
	if json.Unmarshal(raw, &kr) != nil || json.Unmarshal(raw, &us) != nil {
		t.Fatal("fixture decode")
	}
	domestic := fiber.Map{}
	seriesFactsJSON(kr, domestic)
	overseas := renderOverseasChartPayload(&us)
	// Compare decoded JSON, not RawMessage object identity.
	wire := func(v any) map[string]any {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		var out map[string]any
		if json.Unmarshal(b, &out) != nil {
			t.Fatal("render decode")
		}
		return out
	}
	a, b := wire(domestic), wire(overseas)
	for _, key := range []string{"empty_reason", "empty_kind", "persistence_coverage", "intraday_evidence", "current_bar_state", "current_bar_ts", "current_bar_finality", "provider_finality", "provider_captured_at", "period_seed", "current_bar_source", "trading_date"} {
		if !reflect.DeepEqual(a[key], b[key]) {
			t.Fatalf("%s: KR=%v US=%v", key, a[key], b[key])
		}
	}
	if a["current_bar_state"] != "not_expected" || a["current_bar_ts"] != nil || a["current_bar_finality"] != "provisional" {
		t.Fatal("historical provisional promoted", a)
	}
	if a["provider_captured_at"] != nil || a["period_seed"].(map[string]any)["kind"] != "display_only" {
		t.Fatal("evidence changed", a)
	}
	// Old cores cannot acquire a finality or capture timestamp by omission.
	empty := wire(renderOverseasChartPayload(&overseasChartEngineResponse{}))
	if empty["provider_finality"] != "unknown" || empty["provider_captured_at"] != nil || empty["period_seed"] != nil {
		t.Fatal("invented authority", empty)
	}
}

func TestChartViewEmptyPartialAndWireShape(t *testing.T) {
	for _, test := range []struct {
		name    string
		rows    []minuteOutCandle
		failure string
	}{
		{name: "empty-success"},
		{name: "empty-failed", failure: "조회 실패"},
		{name: "partial", rows: []minuteOutCandle{{Ts: 100, Finality: "provisional"}}, failure: "조회 실패"},
	} {
		t.Run(test.name, func(t *testing.T) {
			facts := ChartSeriesFacts{CurrentBarState: "not_expected", CurrentBarFinality: "provisional"}
			if len(test.rows) > 0 {
				facts.EmptyReason = "공급사 데이터 없음"
			}
			kr := renderChartSeries(test.rows, fiber.Map{"venue": "unified"}, chartSeriesView{Facts: &facts, FactsJSON: seriesFactsJSON, Failure: &test.failure})
			us := renderChartSeries(test.rows, fiber.Map{"venue": "us"}, chartSeriesView{Facts: &facts, FactsJSON: chartSeriesFactsJSON, Count: true})
			if kr["candles"] == nil || us["count"] != len(test.rows) {
				t.Fatal("row shape", kr, us)
			}
			if _, exists := kr["count"]; exists {
				t.Fatal("new key in legacy response")
			}
			if currentMinuteBar(test.rows) != nil || kr["current_bar_state"] != "not_expected" || us["current_bar_ts"] != (*int64)(nil) {
				t.Fatal("historical provisional became current", kr, us)
			}
			if test.failure != "" && len(test.rows) == 0 {
				if kr["empty_kind"] != "fetch_failed" || kr["empty_reason"] != test.failure {
					t.Fatal("failure lost", kr)
				}
			} else if kr["empty_kind"] != "" {
				t.Fatal("partial rows became empty failure", kr)
			}
			if len(test.rows) > 0 && (kr["empty_reason"] != "" || us["empty_reason"] != "" || kr["error"] != test.failure) {
				t.Fatal("empty-only reason or failure changed", kr, us)
			}
			if us["empty_kind"] != "" {
				t.Fatal("overseas original facts changed", us)
			}
		})
	}
}
