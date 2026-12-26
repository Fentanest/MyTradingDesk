package handlers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	lsbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func auctionGatewayFixture() (marketdata.AuctionSnapshot, map[string]any, time.Time) {
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	session := map[string]any{"calendar_state": "KnownOpen", "market_trading_date": "20260925", "ts_kst": now.Format(time.RFC3339), "krx_phase": "opening_auction", "auction_windows": map[string][]AuctionWindow{"krx": {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}}, "unified": {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}}}}
	fields := map[string]string{"symbol": "005930", "venue": "krx", "activation_id": "boot:7:1:1", "state": "available", "source_time": now.Format(time.RFC3339), "recv_ts": "1790293800000", "expected_price": "72400", "expected_volume": "0", "expected_ask_qty": "0", "expected_bid_qty": "0", "phase": "opening_auction", "trading_date": "20260925", "window_start": testkit.KST(2026, time.September, 25, 8, 30, 0).Format(time.RFC3339), "window_end": testkit.KST(2026, time.September, 25, 9, 0, 0).Format(time.RFC3339)}
	fields["recv_ts"] = jsonNumber(now.UnixMilli())
	return marketdata.AuctionSnapshot{Active: fields["activation_id"], Fields: fields}, session, now
}
func jsonNumber(v int64) string { raw, _ := json.Marshal(v); return string(raw) }
func TestN13U10PublicDTOStatesClearAllValues(t *testing.T) {
	for _, tc := range []struct {
		name, state, reason string
		mutate              func(*marketdata.AuctionSnapshot, map[string]any)
	}{
		{"valid_zero", "available", "", func(*marketdata.AuctionSnapshot, map[string]any) {}},
		{"pending", "pending", "", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields["state"] = "pending" }},
		{"no_frame", "unconfirmed", "no_frame", func(s *marketdata.AuctionSnapshot, _ map[string]any) {
			s.Fields["state"] = "unconfirmed"
			s.Fields["reason"] = "no_frame"
		}},
		{"invalidated", "invalidated", "no_activation", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Active = "" }},
		{"new_owner", "invalidated", "activation_mismatch", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Active = "B" }},
		{"expired", "stale", "expired", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields = nil }},
		{"axis", "unavailable", "axis_mismatch", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields["venue"] = "unified" }},
		{"unknown", "available", "", func(_ *marketdata.AuctionSnapshot, s map[string]any) { s["calendar_state"] = "Unknown" }},
		{"missing_authority", "available", "", func(_ *marketdata.AuctionSnapshot, s map[string]any) { delete(s, "auction_windows") }},
		{"sentinel", "unavailable", "sentinel", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields["expected_price"] = "0" }},
		{"bad_quantity", "unavailable", "invalid_quantity", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields["expected_volume"] = "NaN" }},
		{"negative_quantity", "unavailable", "invalid_quantity", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields["expected_volume"] = "-1" }},
		{"missing_quantity", "unavailable", "invalid_quantity", func(s *marketdata.AuctionSnapshot, _ map[string]any) { delete(s.Fields, "expected_volume") }},
		{"old_date", "available", "", func(s *marketdata.AuctionSnapshot, _ map[string]any) { s.Fields["trading_date"] = "20260924" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap, session, now := auctionGatewayFixture()
			tc.mutate(&snap, session)
			out := resolveAuction("005930", "krx", true, snap, session, now)
			if out.State != tc.state || (out.Reason != nil && *out.Reason != tc.reason) {
				t.Fatalf("%+v", out)
			}
			raw, _ := json.Marshal(out)
			var dto map[string]any
			_ = json.Unmarshal(raw, &dto)
			for _, key := range []string{"expected_price", "expected_volume", "change_sign", "change", "change_rate", "expected_ask", "expected_bid", "expected_ask_qty", "expected_bid_qty"} {
				if out.State != "available" && dto[key] != nil {
					t.Fatal("leaked value", key)
				}
			}
			if out.State == "available" && (out.ExpectedVolume == nil || *out.ExpectedVolume != "0") {
				t.Fatal("zero coerced to missing")
			}
			if snap.Active == "" && out.ActivationID != nil {
				t.Fatal("non-null inactive ID")
			}
		})
	}
}
func TestN13U10NoFrameEndUnknownAndOverride(t *testing.T) {
	snap, session, now := auctionGatewayFixture()
	end := testkit.KST(2026, time.September, 25, 9, 0, 0)
	session["next_boundary"] = map[string]time.Time{"krx": end}
	session["ts_kst"] = end.Add(-time.Second).Format(time.RFC3339)
	if got := auctionWakeDelay(session, "krx", end.Add(-100*time.Millisecond)); got != 100*time.Millisecond {
		t.Fatal(got)
	}
	if out := resolveAuction("005930", "krx", true, snap, session, end); out.State != "ended" || out.ExpectedPrice == nil || *out.ExpectedPrice != "72400" {
		t.Fatal(out)
	}
	if out := resolveAuction("005930", "krx", true, snap, nil, now); out.State != "available" {
		t.Fatal(out)
	}
	session["ts_kst"] = now.Format(time.RFC3339)
	session["auction_windows"] = map[string][]AuctionWindow{"krx": {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 9, 30, 0), End: testkit.KST(2026, time.September, 25, 10, 0, 0)}}}
	if out := resolveAuction("005930", "krx", true, snap, session, now); out.State != "ended" {
		t.Fatal("known override outside window", out)
	}
}

// NXT/unified non-auction inputs must never expose a value. The decision uses
// the provider frame (HOUR_CLS_CODE) and the session windows, never the venue name.
func TestAuctionNXTAndUnifiedNonAuctionClearValues(t *testing.T) {
	nxtWindows := map[string][]AuctionWindow{
		"krx":     {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}},
		"unified": {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}},
		"nxt":     {},
	}
	// NXT pre-market with an empty call-auction window list.
	snap, session, now := auctionGatewayFixture()
	snap.Fields["venue"] = "nxt"
	session["auction_windows"] = nxtWindows
	if out := resolveAuction("005930", "nxt", true, snap, session, now); out.State != "ended" || out.Reason == nil ||
		*out.Reason != "outside_auction" || out.ExpectedPrice != nil || out.ExpectedVolume != nil || out.Phase != nil {
		t.Fatalf("nxt no-window leaked a value: %+v", out)
	}
	// NXT with no activation at all is invalidated, not a value.
	snap, session, now = auctionGatewayFixture()
	snap.Active = ""
	snap.Fields["venue"] = "nxt"
	session["auction_windows"] = nxtWindows
	if out := resolveAuction("005930", "nxt", true, snap, session, now); out.State != "invalidated" || out.Reason == nil ||
		*out.Reason != "no_activation" || out.ExpectedPrice != nil || out.ExpectedVolume != nil {
		t.Fatalf("nxt inactive leaked a value: %+v", out)
	}
	// Unified frame whose own HOUR_CLS_CODE says "no expected execution".
	snap, session, now = auctionGatewayFixture()
	snap.Fields["venue"] = "unified"
	snap.Fields["hour_cls_code"] = "0"
	if out := resolveAuction("005930", "unified", true, snap, session, now); out.State != "ended" || out.Reason == nil ||
		*out.Reason != "outside_auction" || out.ExpectedPrice != nil || out.ExpectedVolume != nil {
		t.Fatalf("unified regular leaked a value: %+v", out)
	}
	// Unified on the common path: a valid opening-auction frame is available.
	snap, session, now = auctionGatewayFixture()
	snap.Fields["venue"] = "unified"
	snap.Fields["hour_cls_code"] = "B"
	if out := resolveAuction("005930", "unified", true, snap, session, now); out.State != "available" ||
		out.ExpectedPrice == nil || *out.ExpectedPrice != "72400" {
		t.Fatalf("unified available=%+v", out)
	}
}

func TestN13U10PollOffCapabilityAndNoDemand(t *testing.T) {
	t.Setenv("FEED_AUCTION_INDICATION", "")
	if !auctionEnabled() || len(auctionCapabilities()) != 1 {
		t.Fatal("unset must default on")
	}
	t.Setenv("FEED_AUCTION_INDICATION", "invalid")
	if auctionEnabled() || len(auctionCapabilities()) != 0 {
		t.Fatal("unknown value must fail closed off")
	}
	t.Setenv("FEED_AUCTION_INDICATION", "off")
	d := &Deps{DataRoot: t.TempDir()}
	app := fiber.New()
	app.Get("/auction", marketAuctionIndication(d))
	resp, err := app.Test(httptest.NewRequest("GET", "/auction?codes=005930,000660&market=J", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		Version      int `json:"schema_version"`
		Capabilities []string
		Items        []AuctionDTO
	}
	if json.Unmarshal(raw, &out) != nil {
		t.Fatal(string(raw))
	}
	if resp.StatusCode != 200 || out.Version != 1 || len(out.Capabilities) != 0 || len(out.Items) != 2 || out.Items[0].Symbol != "005930" || out.Items[1].Symbol != "000660" {
		t.Fatal(string(raw))
	}
	for _, v := range out.Items {
		if v.State != "unavailable" || *v.Reason != "disabled" {
			t.Fatal(v)
		}
	}
	if _, err := os.Stat(filepath.Join(d.DataRoot, "shared")); !os.IsNotExist(err) {
		t.Fatal("off created demand")
	}
	t.Setenv("FEED_AUCTION_INDICATION", "on")
	if len(auctionCapabilities()) != 1 {
		t.Fatal("capability")
	}
	snap, session, now := auctionGatewayFixture()
	// NXT uses the same resolveAuction path as KRX/unified now. With no NXT
	// call-auction window the shared precedence must not surface a value.
	snap.Fields["venue"] = "nxt"
	session["auction_windows"] = map[string][]AuctionWindow{
		"krx":     {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}},
		"unified": {{Phase: "opening_auction", Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}},
		"nxt":     {},
	}
	nxtOut := resolveAuction("005930", "nxt", true, snap, session, now)
	if nxtOut.Reason == nil || *nxtOut.Reason != "outside_auction" || nxtOut.State != "ended" || nxtOut.ExpectedPrice != nil || nxtOut.ExpectedVolume != nil {
		t.Fatalf("nxt must go through the common path without a value: %+v", nxtOut)
	}
}
func TestN13U10PollDemandRefreshAndSelectedAxis(t *testing.T) {
	t.Setenv("FEED_AUCTION_INDICATION", "on")
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	noteDeskAuctionDemand(d, []string{"005930"}, "krx", now)
	noteDeskAuctionDemand(d, []string{"005930"}, "krx", now.Add(80*time.Second))
	raw, err := os.ReadFile(filepath.Join(root, "shared", "market-feed", "desk-auction-demand.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Entries map[string]time.Time }
	_ = json.Unmarshal(raw, &file)
	if len(file.Entries) != 1 || !file.Entries["kr:005930|krx"].After(now.Add(90*time.Second)) {
		t.Fatal(string(raw))
	}
	// New poll works without any stream. The bus default unified cannot override J.
	app := fiber.New()
	app.Get("/auction", marketAuctionIndication(d))
	resp, err := app.Test(httptest.NewRequest("GET", "/auction?codes=000660&market=J", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	raw, _ = os.ReadFile(filepath.Join(root, "shared", "market-feed", "desk-auction-demand.json"))
	if !strings.Contains(string(raw), "kr:000660|krx") {
		t.Fatal(string(raw))
	}
	items := readAuctions(context.Background(), d, []string{"005930", "000660"}, "krx", now)
	for _, v := range items {
		if v.State != "invalidated" || v.Reason == nil || *v.Reason != "no_activation" || v.ExpectedPrice != nil || len(v.CalendarDiagnostics) == 0 {
			t.Fatal(v)
		}
	}
}

type auctionOverrideReader struct{}

func (auctionOverrideReader) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	e, _ := (n6Calendar{}).MarketLiveEntry(market, venue, date)
	if venue == "krx" {
		e.BoundaryOverrides = &boundaryOverrides{Windows: []boundaryWindow{{WindowCode: "opening_auction", Start: "09:30:00", End: "10:00:00"}, {WindowCode: "closing_auction", Start: "15:20:00", End: "15:30:00"}}}
	}
	return e, nil
}
func TestN13U10OrderSessionExtensionAndStableRevision(t *testing.T) {
	now := testkit.KST(2026, time.September, 25, 9, 45, 0)
	a := &OrderAuthority{Calendar: auctionOverrideReader{}, Now: func() time.Time { return now }}
	before := a.Session("kr", now)
	after := a.Session("kr", now.Add(time.Second))
	if before.Revision != after.Revision || before.Venues["krx"].Phase != "opening_auction" || before.AuctionWindows["krx"][0].Start.Format("15:04:05") != "09:30:00" || before.NextBoundary["krx"].Format("15:04:05") != "10:00:00" {
		t.Fatalf("%+v\n%+v", before, after)
	}
	preview := a.Capability("ls", "prod", "kr", "005930", "BUY", "new")
	now = now.Add(time.Second)
	execute := a.Capability("ls", "prod", "kr", "005930", "BUY", "new")
	if preview.CapabilityRevision == "" || preview.CapabilityRevision != execute.CapabilityRevision {
		t.Fatal("preview/execute authority drift")
	}
	raw, _ := json.Marshal(before)
	var old struct {
		Market            string
		MarketTradingDate string `json:"market_trading_date"`
		Venues            map[string]struct{ State, Phase string }
	}
	_ = json.Unmarshal(raw, &old)
	if old.Market != "kr" || old.MarketTradingDate != "20260925" || old.Venues["krx"].Phase != "opening_auction" {
		t.Fatal("old fields lost", string(raw))
	}
	unknown := ProjectMarketSession(nil, "kr", now)
	if len(unknown.AuctionWindows) != 0 {
		t.Fatal("guessed authority")
	}
}

func TestN13U10SSESnapshotAndNoFrameTransitionsMatchPoll(t *testing.T) {
	snap, session, now := auctionGatewayFixture()
	var wire bytes.Buffer
	stream := &sseStream{w: bufio.NewWriter(&wire)}
	emitter := auctionEmitter{}
	poll := resolveAuction("005930", "krx", true, snap, session, now)
	if !emitter.emit(stream, []AuctionDTO{poll}) {
		t.Fatal("snapshot")
	}
	raw, _ := json.Marshal(poll)
	if wire.String() != "event: auction\ndata: "+string(raw)+"\n\n" {
		t.Fatal(wire.String())
	}
	if !emitter.emit(stream, []AuctionDTO{poll}) || strings.Count(wire.String(), "event: auction") != 1 {
		t.Fatal("duplicate snapshot")
	}
	for _, kind := range []string{"invalidated", "expired", "unknown", "ended"} {
		snap, session, now = auctionGatewayFixture()
		switch kind {
		case "invalidated":
			snap.Active = ""
		case "expired":
			snap.Fields = nil
		case "unknown":
			session = nil
		case "ended":
			now = testkit.KST(2026, time.September, 25, 9, 0, 0)
			session["ts_kst"] = now.Format(time.RFC3339)
		}
		item := resolveAuction("005930", "krx", true, snap, session, now)
		if !emitter.emit(stream, []AuctionDTO{item}) {
			t.Fatal(kind)
		}
		if kind == "unknown" || kind == "ended" {
			want := "available"
			if kind == "ended" {
				want = "ended"
			}
			if item.State != want || item.ExpectedPrice == nil || *item.ExpectedPrice != "72400" || item.Phase == nil || *item.Phase != "opening_auction" || len(item.CalendarDiagnostics) == 0 {
				t.Fatal("calendar hid received value", kind, item)
			}
		} else if item.ExpectedPrice != nil {
			t.Fatal("invalidated observation leaked value", kind)
		}
	}
	if strings.Count(wire.String(), "event: auction") != 5 {
		t.Fatal(wire.String())
	}
}

func TestN13U10PreviewExecuteHTTPRevisionDryRunOffline(t *testing.T) {
	root := t.TempDir()
	secret := filepath.Join(root, "synthetic-coordinator-key")
	if err := os.WriteFile(secret, []byte(strings.Repeat("x", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", "http://offline.invalid")
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	t.Setenv("DATA_ROOT", root)
	cfg := &config.Config{LSProdAccount: "12345678", LSProdAccountPassword: "test-only"}
	now := testkit.KST(2026, time.September, 25, 9, 45, 0)
	d := &Deps{DataRoot: root, Auth: authpkg.NewManager(cfg), LS: lsbroker.NewClient(cfg), OrderAuthority: &OrderAuthority{Calendar: auctionOverrideReader{}, Now: func() time.Time { return now }}}
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), d)
	request := func(path string, body any) (int, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Execution-Broker", "ls")
		req.Header.Set("X-Execution-Profile", "prod")
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, payload
	}
	snapshot := n6Snapshot()
	snapshot.RequestedVenue = "KRX"
	status, raw := request("/api/domestic-stock/order/preview", snapshot)
	if status != 200 {
		t.Fatalf("preview %d %s", status, raw)
	}
	var preview OrderResolution
	if json.Unmarshal(raw, &preview) != nil || preview.CapabilityRevision == "" {
		t.Fatal(string(raw))
	}
	now = now.Add(time.Second)
	body := map[string]any{"stock_code": "005930", "action": "BUY", "order_type": "limit", "quantity": 2, "price": 70000, "venue": "KRX", "capability_revision": preview.CapabilityRevision, "dry_run": true}
	status, raw = request("/api/domestic-stock/order/execute", body)
	if status != 200 || !strings.Contains(string(raw), `"dry_run":true`) {
		t.Fatalf("execute dry-run %d %s", status, raw)
	}
	body["capability_revision"] = "wrong"
	status, raw = request("/api/domestic-stock/order/execute", body)
	if status != 400 {
		t.Fatalf("wrong revision %d %s", status, raw)
	}
	t.Log("preview + execute dry-run share stable revision; no live confirmation, sockets denied by offline runner")
}

func TestAuctionCalendarDiagnosticsKeepReceivedValues(t *testing.T) {
	for _, state := range []string{"Unknown", "KnownClosed"} {
		snap, session, now := auctionGatewayFixture()
		session["calendar_state"] = state
		session["market_trading_date"] = "20260924"
		session["auction_windows"] = map[string][]AuctionWindow{"krx": {{Phase: "closing_auction", Start: testkit.KST(2026, time.September, 25, 15, 20, 0), End: testkit.KST(2026, time.September, 25, 15, 30, 0)}}}
		// The feed's phase and time are observations, independent of the calendar.
		out := resolveAuction("005930", "krx", true, snap, session, now)
		if out.State != "available" || out.ExpectedPrice == nil || *out.ExpectedPrice != "72400" || out.ExpectedVolume == nil || *out.ExpectedVolume != "0" || out.SourceTime == nil || *out.SourceTime != snap.Fields["source_time"] || out.Phase == nil || *out.Phase != "opening_auction" || out.CalendarState == nil || *out.CalendarState != state || len(out.CalendarDiagnostics) == 0 {
			t.Fatalf("calendar hid or rewrote observation: %+v", out)
		}
	}
}

func TestAuctionIntegrityStillRejectsMismatchedObservations(t *testing.T) {
	for _, field := range []string{"activation_id", "symbol", "venue"} {
		snap, _, now := auctionGatewayFixture()
		snap.Fields[field] = "other"
		out := resolveAuction("005930", "krx", true, snap, nil, now)
		want := "axis_mismatch"
		if field == "activation_id" {
			want = "activation_mismatch"
		}
		if out.Reason == nil || *out.Reason != want || out.ExpectedPrice != nil || out.ExpectedVolume != nil || out.Phase != nil {
			t.Fatalf("mismatch leaked values: %s %+v", field, out)
		}
	}
}
