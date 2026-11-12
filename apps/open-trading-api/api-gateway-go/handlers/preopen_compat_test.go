package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestRetainedModeOldCoreRejectsBeforeProviderAndNewGatewayKeepsValues(t *testing.T) {
	data := preopenData()
	var rejected, normal atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		// Exact pre-mode serde admission: deny_unknown_fields rejects the new field
		// before entering the old provider-backed handler.
		var legacy struct {
			Key     chartCacheKey `json:"key"`
			From    string        `json:"from"`
			To      string        `json:"to"`
			AsOf    string        `json:"as_of"`
			MinBars int           `json:"min_bars"`
		}
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&legacy) != nil {
			rejected.Add(1)
			http.Error(w, "unknown field retained_snapshot", 400)
			return
		}
		normal.Add(1)
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		data.serve(w, r)
	}))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	if _, ok := lastKnownTradedSnapshot(context.Background(), d, "kr", "krx", "000660", "3m", "", d.OrderAuthority.Now()); ok || normal.Load() != 0 {
		t.Fatal("old core triggered a provider read", normal.Load())
	}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		q := selectLastKnownPrice(context.Background(), d, "kr", axis, "000660", marketdata.Quote{}, d.OrderAuthority.Now())
		want := 1290000.0
		if axis == "krx" {
			want = 1277000
		}
		if q.Price == nil || *q.Price != want || q.PriceDate != "2026-11-11" || q.ChangePct == nil || *q.ChangePct == 0 || !q.DisplayOnly {
			t.Fatalf("mixed version blanked/relabelled prior data: %+v", q)
		}
	}
	if rejected.Load() == 0 || normal.Load() == 0 {
		t.Fatal("compatibility paths were not exercised")
	}
}

func TestRetainedModeSignatureHasStableDomainAndRequestBinding(t *testing.T) {
	body := []byte(`{"key":{"market":"kr","axis":"J","symbol":"000660","timeframe":"D","adjusted":false,"session":"J"},"as_of":"2026-11-11T22:19:00Z","limit":2}`)
	if retainedSignature([]byte("synthetic-retained-secret-32-bytes"), body) != "5858d292d20b93b71a5b20fe94116a0b886dc58bf38a2d4ee1c42433d64ef311" {
		t.Fatal("cross-language signature changed")
	}
	if newRetainedHistoryReader("http://127.0.0.1:1", []byte("short")) != nil {
		t.Fatal("short/absent credentials enabled internal reads")
	}
}

func TestNewCoreLegacyHistoryReplyKeepsOriginalZeroRowsForOldGateway(t *testing.T) {
	// The extension never changes the ordinary history response. This documents
	// the known old selection bug, so core-first alone is NOT a release fix.
	data := preopenData()
	input := `{"key":{"market":"kr","axis":"J","symbol":"000660","timeframe":"D","adjusted":true,"session":"J"},"as_of":"2026-11-11T22:19:00Z","from":"2026-11-10","to":"2026-11-12","min_bars":1}`
	recorder := httptest.NewRecorder()
	data.serve(recorder, httptest.NewRequest("POST", "/api/history-cache", strings.NewReader(input)))
	var response chartCacheResponse
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	last := response.Bars[len(response.Bars)-1]
	if last.Candle.Close != 1277000 || last.Candle.Volume != 0 || !last.CurrentBar || time.Unix(last.Candle.Ts, 0).UTC().Format("2006-01-02") != "2026-11-12" {
		t.Fatal("ordinary source was altered to hide the placeholder")
	}
}
