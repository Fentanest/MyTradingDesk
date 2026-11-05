package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMinuteDisplayProviderInputIsSeparateFromOfficialGap(t *testing.T) {
	for _, verified := range []bool{true, false} {
		core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var in struct {
				Key  chartCacheKey `json:"key"`
				AsOf string        `json:"as_of"`
			}
			if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
				t.Error(err)
				return
			}
			health := "gap"
			if !verified {
				health = "query_failed"
			}
			json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Verified: verified, Health: health, Bars: []chartCacheBar{}, MinuteDisplay: json.RawMessage(`{"minutes":[],"sessions":[],"api_authority_before":0}`)})
		}))
		bars, failure, facts := fetchStoreMinuteCandles(p3cPinnedDeps(core.URL), "010130", "unified", "60m", 12, "20261021", "20261021")
		core.Close()
		if failure != "" || len(bars) != 0 || facts.EmptyReason == "" {
			t.Fatalf("official gap changed: %+v %s %+v", bars, failure, facts)
		}
		if (facts.MinuteDisplay != nil) != verified {
			t.Fatalf("provider failure gained display authority: %+v", facts)
		}
	}
}
