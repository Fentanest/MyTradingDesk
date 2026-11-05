package handlers

import (
	"testing"
	"time"
)

func TestNormalizedMinuteSeriesMergeState(t *testing.T) {
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			provider := minuteOutCandle{Ts: 120, O: 10, H: 15, L: 9, C: 12, V: 50, CaptureCoverage: "complete", Finality: "final", Source: "provider"}
			feed := minuteOutCandle{Ts: 120, O: 11, H: 12, L: 11, C: 12, V: 2, CaptureCoverage: "partial", Finality: "forming", Source: "feed"}
			window := minuteSeriesWindow{Limit: 2, DateOf: chartSeriesPolicies[market].minuteDate,
				RangeDate: func(at time.Time) string { return at.UTC().Format("20060102") }}
			view := projectMinuteSeries([]minuteSeriesLeg{
				{Rows: []minuteOutCandle{{Ts: 60, Finality: "provisional"}}, Available: true, Required: true, Source: "cache"},
				{Rows: []minuteOutCandle{provider}, Available: true},
				{Rows: []minuteOutCandle{feed}, Available: true, Required: true, Source: "feed", RepairPartial: true},
			}, window)
			if view.Failed || view.Partial || view.Source != "cache+feed" || len(view.Rows) != 2 || view.Current == nil {
				t.Fatalf("projection: %+v", view)
			}
			if view.Current.V != 50 || view.Current.Finality != "forming" || view.Current.CaptureCoverage != "complete" {
				t.Fatalf("correction retains independent coverage/finality: %+v", view.Current)
			}
			partial := projectMinuteSeries([]minuteSeriesLeg{
				{Required: true}, {Rows: []minuteOutCandle{provider}, Required: true, Available: true, Source: "feed"},
				{Failure: "correction failed"},
			}, window)
			if partial.Failed || !partial.Partial || partial.Current != nil || partial.Source != "feed" || len(partial.Rows) != 1 {
				t.Fatalf("partial is neither complete failure nor current: %+v", partial)
			}
			failed := projectMinuteSeries([]minuteSeriesLeg{{Required: true}, {Required: true}}, window)
			if !failed.Failed || !failed.Partial || failed.Source != "none" || failed.Rows == nil {
				t.Fatalf("failed empty: %+v", failed)
			}
		})
	}
}
