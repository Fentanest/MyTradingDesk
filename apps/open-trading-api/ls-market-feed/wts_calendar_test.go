package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// These responses are exported by the gateway's before/after artifact test.
// Exercise the real HTTP input adapter, including unknown and absent windows.
func TestP2BGatewayArtifactProjectionFeedsSession(t *testing.T) {
	fixture := "../contracts/fixtures/wts-calendar/projections.json"
	if path := os.Getenv("W1_FEED_PROJECTIONS"); path != "" {
		fixture = path
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name       string          `json:"name"`
		At         string          `json:"at"`
		Projection json.RawMessage `json:"projection"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors) != 7 {
		t.Fatalf("fixture %d: %v", len(vectors), err)
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write(v.Projection)
			}))
			defer server.Close()
			at, err := time.Parse(time.RFC3339, v.At)
			if err != nil {
				t.Fatal(err)
			}
			state := readOrderSession(context.Background(), server.Client(), server.URL, at, time.FixedZone("KST", 9*3600))
			var want orderSessionProjection
			json.Unmarshal(v.Projection, &want)
			if state.CalendarState != want.CalendarState || state.MarketTradingDate != want.MarketTradingDate {
				t.Fatal(state, want)
			}
			for axis, phase := range map[string]string{"krx": state.KrxPhase, "nxt": state.NxtPhase} {
				expected := "closed"
				if want.Venues[axis].State == "KnownOpen" {
					expected = want.Venues[axis].Phase
				}
				if phase != expected {
					t.Fatalf("%s got %s want %s", axis, phase, expected)
				}
			}
			if want.CalendarState == "Unknown" && state.Tradeable {
				t.Fatal("unknown became tradeable")
			}
		})
	}
}
