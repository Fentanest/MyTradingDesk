package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
)

func TestOrderRoutingContractParityCases(t *testing.T) {
	path := filepath.Join(slotContractDir(), "order-session-routing-contract.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for _, r := range string(raw) {
		if unicode.In(r, unicode.Hangul) {
			t.Fatalf("contract JSON must contain 0 Hangul bytes, found %q", r)
		}
	}
	if regexp.MustCompile(`\b\d{1,2}:\d{2}\b`).Match(raw) {
		t.Fatalf("contract JSON must contain 0 HH:MM clock literals")
	}
	var doc orderSessionRoutingContract
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	if doc.Version != 1 || len(doc.ParityCases) == 0 {
		t.Fatalf("invalid contract version=%d parity_cases=%d", doc.Version, len(doc.ParityCases))
	}
	for _, tc := range doc.ParityCases {
		t.Run(tc.ID, func(t *testing.T) {
			got := evaluateDomesticRouting(tc.Input)
			if got != tc.Expected {
				t.Fatalf("parity mismatch for %s\ninput=%+v\n got=%+v\nwant=%+v", tc.ID, tc.Input, got, tc.Expected)
			}
		})
	}
}

func TestOrderRoutingContractExecutionWindowParityCases(t *testing.T) {
	contract, err := loadOrderSessionRoutingContract()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	if len(contract.ExecutionWindowParityCases) == 0 {
		t.Fatalf("execution_window_parity_cases must not be empty")
	}
	for _, tc := range contract.ExecutionWindowParityCases {
		t.Run(tc.ID, func(t *testing.T) {
			in := tc.Input
			got := executionWindowPhaseAllowedByContract(in.Broker, in.Market, in.Axis, in.Venue, in.CodeOrSession, in.WindowCode)
			if got != tc.Expected {
				t.Fatalf("window parity mismatch for %s: input=%+v got=%v want=%v", tc.ID, in, got, tc.Expected)
			}
		})
	}
}

func TestOrderRoutingContractD3CalendarProjection(t *testing.T) {
	// pre_offhours_close + opening_auction overlap (both orders) must preserve
	// primary opening_auction AND set KrxPreOffhoursActive=true.
	at0835, _ := time.Parse(time.RFC3339, "2026-10-06T08:35:00+09:00")
	for _, reversed := range []bool{false, true} {
		windows := []boundaryWindow{
			{WindowCode: "opening_auction", Start: "08:30:00", End: "09:00:00"},
			{WindowCode: "pre_offhours_close", Start: "08:30:00", End: "08:40:00"},
		}
		if reversed {
			windows[0], windows[1] = windows[1], windows[0]
		}
		snap := hotfixBSpecialEntry("kr", "krx", "20261006", windows, nil)
		p := ProjectMarketSession(snap, "kr", at0835)
		if p.Venues["krx"].Phase != "opening_auction" || !p.KrxPreOffhoursActive {
			t.Fatalf("reversed=%v krx=%+v pre_active=%v", reversed, p.Venues["krx"], p.KrxPreOffhoursActive)
		}
	}

	// NXT after_order_entry -> "after" and closing_price must never overwrite "after".
	at1535, _ := time.Parse(time.RFC3339, "2026-10-06T15:35:00+09:00")
	for _, reversed := range []bool{false, true} {
		windows := []boundaryWindow{
			{WindowCode: "after_order_entry", Start: "15:30:00", End: "20:00:00"},
			{WindowCode: "closing_price", Start: "15:30:00", End: "16:00:00"},
		}
		if reversed {
			windows[0], windows[1] = windows[1], windows[0]
		}
		snap := hotfixBSpecialEntry("kr", "nxt", "20261006", windows, nil)
		p := ProjectMarketSession(snap, "kr", at1535)
		if p.Venues["nxt"].Phase != "after" || !venueOpen(p.Venues["nxt"]) {
			t.Fatalf("reversed=%v nxt=%+v", reversed, p.Venues["nxt"])
		}
	}

	// NXT restricted_order_entry must remain closed for venueOpen.
	at1525, _ := time.Parse(time.RFC3339, "2026-10-06T15:25:00+09:00")
	restrictedSnap := hotfixBSpecialEntry("kr", "nxt", "20261006",
		[]boundaryWindow{{WindowCode: "restricted_order_entry", Start: "15:20:00", End: "15:30:00"}}, nil)
	pRestricted := ProjectMarketSession(restrictedSnap, "kr", at1525)
	if pRestricted.Venues["nxt"].Phase != "restricted_order_entry" || venueOpen(pRestricted.Venues["nxt"]) {
		t.Fatalf("restricted nxt=%+v", pRestricted.Venues["nxt"])
	}
}

func TestOrderRoutingContractD1SuneungAndStopReconcile(t *testing.T) {
	// D1 counterexample: Suneung 15:50 KST (regular 10:00~16:30) with MarketData==nil
	// must route Kiwoom to KRX/0 (NOT 81) and pass stop reconcile forwarding.
	suneungAt, _ := time.Parse(time.RFC3339, "2026-11-19T15:50:00+09:00")
	suneungSnap := hotfixBSpecialEntry("kr", "krx", "20261119",
		[]boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "16:30:00"}}, nil)

	suneungDeps := &Deps{
		OrderAuthority: &OrderAuthority{Calendar: suneungSnap, Now: func() time.Time { return suneungAt }},
	}
	route := resolveKiwoomRouting(suneungDeps, "limit", "", "")
	if route.Block || route.DmstStex != "KRX" || route.TrdeTp != "0" || route.ZeroPrice {
		t.Fatalf("suneung 15:50 kiwoom route=%+v; want KRX/0 zero=false", route)
	}

	runForward := func(t *testing.T, cal LiveCalendarReader, at time.Time, orderType, venue string) (int, *orderInputEnvelope, string) {
		t.Helper()
		root := t.TempDir()
		ledger := stopLedgerAt(root)
		key := bytes.Repeat([]byte("k"), 64)
		scope := stopScope{User: "fixture", Job: "job", Provider: "kiwoom", Profile: "prod", Account: "1234567890", Symbol: "005930", TradingDate: at.In(kstZone).Format("20060102"), Market: "kr"}
		scopeBytes, err := json.Marshal([]string{scope.User, scope.Job, scope.Provider, scope.Profile, scope.Account, scope.Symbol, scope.TradingDate})
		if err != nil {
			t.Fatal(err)
		}
		scopeKey := string(scopeBytes)
		inputEnd := at.Add(5 * time.Minute).Unix()
		cmd := stopCommand{
			Scope:       scopeKey,
			OperationID: "op-cm02-d1",
			Purpose:     "exit",
			Side:        "SELL",
			OrderType:   orderType,
			Quantity:    1,
			LimitPrice:  70000,
			Venue:       venue,
			InputEnd:    &inputEnd,
		}
		if err := ledger.write(stopRecord{Command: cmd}); err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{KiwoomProdAccount: "1234567890"}
		d := &Deps{
			DataRoot:       root,
			Auth:           authpkg.NewManager(cfg),
			Kiwoom:         kiwoom.NewClient(cfg),
			FillStream:     &FillStreamControl{key: key},
			OrderAuthority: &OrderAuthority{Calendar: cal, Now: func() time.Time { return at }},
			// MarketData is intentionally nil (D1).
		}
		var captured *orderInputEnvelope
		app := fiber.New()
		app.Post("/forward", func(c *fiber.Ctx) error {
			return ledger.forwardRegisteredStop(c, d, scope, cmd)
		})
		app.Post("/internal/watch-bot/order", func(c *fiber.Ctx) error {
			var env orderInputEnvelope
			if err := json.Unmarshal(c.Body(), &env); err != nil {
				return c.Status(500).SendString(err.Error())
			}
			captured = &env
			return c.SendStatus(200)
		})
		req := httptest.NewRequest(http.MethodPost, "/forward", nil)
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, captured, readBody(t, resp.Body)
	}

	// 1. Suneung 15:50 (regular 10:00~16:30) with Venue="" and Venue="KRX" both pass with SessionEnd=16:30.
	suneungEnd, _ := time.Parse(time.RFC3339, "2026-11-19T16:30:00+09:00")
	for _, venue := range []string{"", "KRX"} {
		status, env, body := runForward(t, suneungSnap, suneungAt, "limit", venue)
		if status != 200 || env == nil || env.SessionEnd != suneungEnd.Unix() {
			t.Fatalf("suneung forward venue=%q status=%d env=%+v body=%s", venue, status, env, body)
		}
	}

	// 2. Ordinary day 15:45 (post_offhours_close) explicit KRX limit -> trde_tp="81" window ends 16:00;
	// explicit KRX market -> fail-closed 422 (P3-PostClose-A).
	at1545, _ := time.Parse(time.RFC3339, "2026-10-06T15:45:00+09:00")
	end1600, _ := time.Parse(time.RFC3339, "2026-10-06T16:00:00+09:00")
	status, env, body := runForward(t, n6Calendar{}, at1545, "limit", "KRX")
	if status != 200 || env == nil || env.SessionEnd != end1600.Unix() {
		t.Fatalf("15:45 KRX limit forward status=%d env=%+v body=%s", status, env, body)
	}
	statusMkt, envMkt, bodyMkt := runForward(t, n6Calendar{}, at1545, "market", "KRX")
	if statusMkt != 422 || envMkt != nil || !strings.Contains(bodyMkt, "order_session_unavailable") {
		t.Fatalf("15:45 KRX market must fail closed: status=%d env=%+v body=%s", statusMkt, envMkt, bodyMkt)
	}
}

func TestOrderRoutingContractResolveD515ToD518N2N3N6(t *testing.T) {
	setupApp := func(t *testing.T, cal LiveCalendarReader, instant string) *fiber.App {
		t.Helper()
		at, err := time.Parse(time.RFC3339, instant)
		if err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		// Populate domestic catalog so aftermarket ETP check passes for 005930 stock.
		catPath := filepath.Join(root, "shared", "catalog", "kr", "symbols.json")
		if err := os.MkdirAll(filepath.Dir(catPath), 0o755); err != nil {
			t.Fatal(err)
		}
		catRaw, _ := json.Marshal([]Symbol{{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"}})
		if err := os.WriteFile(catPath, catRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		dateStr := at.In(kstZone).Format("20060102")
		authority := &OrderAuthority{
			Calendar: cal,
			Now:      func() time.Time { return at },
			Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{
				MembershipAsOfTradingDate: dateStr,
				KSPComplete:               true,
				KSDComplete:               true,
				SnapshotRevision:          "cm02-test",
				Codes:                     map[string]bool{"005930": true},
			}},
		}
		d := &Deps{DataRoot: root, OrderAuthority: authority}
		app := fiber.New()
		RegisterOrderAuthority(app.Group("/order"), d)
		return app
	}

	preview := func(t *testing.T, app *fiber.App, provider string, req OrderResolutionRequest) (int, OrderResolution, string) {
		t.Helper()
		status, body := n6Request(t, app, "/order/preview", provider, req)
		var out OrderResolution
		_ = json.Unmarshal(body, &out)
		return status, out, string(body)
	}

	baseReq := func(orderType, intent, venue string) OrderResolutionRequest {
		price := 70000.0
		if orderType == "market" {
			price = 0
		}
		return OrderResolutionRequest{
			Operation: "new", Market: "kr", StockCode: "005930", Action: "BUY",
			Quantity: 1, Price: price, OrderType: orderType, Intent: intent, RequestedVenue: venue,
		}
	}

	t.Run("D515_0835_all_brokers", func(t *testing.T) {
		app := setupApp(t, n6Calendar{}, "2026-10-06T08:35:00+09:00")
		// Auto limit -> KRX auction (00 / 0), price preserved.
		for provider, wantCode := range map[string]string{"kis": "00", "kiwoom": "0"} {
			status, res, body := preview(t, app, provider, baseReq("limit", "", ""))
			if status != 200 || res.ResolvedVenue != "KRX" || res.ResolvedOrderTypeCode != wantCode || res.NormalizedPrice != 70000 {
				t.Fatalf("%s 08:35 auto: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
		}
		// Explicit pre_offhours_close -> 05 / 61 / 61, price 0.
		for provider, wantCode := range map[string]string{"kis": "05", "kiwoom": "61", "ls": "61"} {
			status, res, body := preview(t, app, provider, baseReq("limit", "pre_offhours_close", "KRX"))
			if status != 200 || res.ResolvedVenue != "KRX" || res.ResolvedOrderTypeCode != wantCode || res.NormalizedPrice != 0 {
				t.Fatalf("%s 08:35 pre_offhours_close: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
		}
		// Explicit NXT + limit_gtp -> 27 / 40.
		for provider, wantCode := range map[string]string{"kis": "27", "kiwoom": "40"} {
			status, res, body := preview(t, app, provider, baseReq("limit", "limit_gtp", "NXT"))
			if status != 200 || res.ResolvedVenue != "NXT" || res.ResolvedOrderTypeCode != wantCode {
				t.Fatalf("%s 08:35 NXT GTP: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
		}
	})

	t.Run("D516_1700_aftermarket_and_N3", func(t *testing.T) {
		app := setupApp(t, n6Calendar{}, "2026-10-06T17:00:00+09:00")
		// Auto: KIS -> KRX/41, Kiwoom -> unconfirmed, LS -> requires explicit venue.
		if status, res, body := preview(t, app, "kis", baseReq("limit", "", "")); status != 200 || res.ResolvedVenue != "KRX" || res.ResolvedOrderTypeCode != "41" {
			t.Fatalf("kis 17:00 auto: HTTP=%d res=%+v body=%s", status, res, body)
		}
		if status, _, body := preview(t, app, "kiwoom", baseReq("limit", "", "")); status != 400 || !strings.Contains(body, "kiwoom_aftermarket_order_code_unconfirmed") {
			t.Fatalf("kiwoom 17:00 auto: HTTP=%d body=%s", status, body)
		}
		if status, _, body := preview(t, app, "ls", baseReq("limit", "", "KRX")); status != 422 || !strings.Contains(body, "ls_aftermarket_ordptncode_unconfirmed") {
			t.Fatalf("ls 17:00 KRX: HTTP=%d body=%s", status, body)
		}
		// Explicit NXT + market allowed across KIS/Kiwoom/LS (D516 + N3).
		for provider, wantCode := range map[string]string{"kis": "01", "kiwoom": "3", "ls": "03"} {
			status, res, body := preview(t, app, provider, baseReq("market", "", "NXT"))
			if status != 200 || res.ResolvedVenue != "NXT" || res.ResolvedOrderTypeCode != wantCode || res.NormalizedPrice != 0 {
				t.Fatalf("%s 17:00 NXT market: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
		}
		// Special day NXT closed: explicit NXT blocked for all brokers.
		nxtClosedApp := setupApp(t, n6Calendar{state: map[string]string{"nxt": "KnownClosed"}}, "2026-10-06T17:00:00+09:00")
		for _, provider := range []string{"kis", "kiwoom", "ls"} {
			if status, _, body := preview(t, nxtClosedApp, provider, baseReq("limit", "", "NXT")); status != 400 {
				t.Fatalf("%s 17:00 NXT closed must block: HTTP=%d body=%s", provider, status, body)
			}
		}
	})

	t.Run("D517_fail_closed_SOR_and_post_close", func(t *testing.T) {
		leadApp := setupApp(t, n6Calendar{}, "2026-10-06T09:00:15+09:00")
		for _, provider := range []string{"kis", "kiwoom"} {
			for _, venue := range []string{"NXT", "SOR"} {
				if status, _, body := preview(t, leadApp, provider, baseReq("limit", "", venue)); status != 400 {
					t.Fatalf("%s 09:00:15 %s must block: HTTP=%d body=%s", provider, venue, status, body)
				}
			}
		}
		regApp := setupApp(t, n6Calendar{}, "2026-10-06T10:00:00+09:00")
		for provider, wantCode := range map[string]string{"kis": "00", "kiwoom": "0"} {
			if status, res, body := preview(t, regApp, provider, baseReq("limit", "", "SOR")); status != 200 || res.ResolvedVenue != "SOR" || res.ResolvedOrderTypeCode != wantCode {
				t.Fatalf("%s 10:00 SOR: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
		}
		postCloseApp := setupApp(t, n6Calendar{}, "2026-10-06T15:45:00+09:00")
		for provider, wantCode := range map[string]string{"kis": "06", "kiwoom": "81", "ls": "81"} {
			if status, res, body := preview(t, postCloseApp, provider, baseReq("limit", "", "KRX")); status != 200 || res.ResolvedVenue != "KRX" || res.ResolvedOrderTypeCode != wantCode || res.NormalizedPrice != 0 {
				t.Fatalf("%s 15:45 KRX limit: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
			if status, _, body := preview(t, postCloseApp, provider, baseReq("market", "", "KRX")); status != 400 {
				t.Fatalf("%s 15:45 KRX market must reject: HTTP=%d body=%s", provider, status, body)
			}
		}
	})

	t.Run("D518_legacy_post_single", func(t *testing.T) {
		legacyApp := setupApp(t, n6Calendar{}, "2026-09-04T17:00:00+09:00")
		if status, res, body := preview(t, legacyApp, "ls", baseReq("limit", "", "KRX")); status != 200 || res.ResolvedOrderTypeCode != "82" || res.NormalizedPrice != 70000 {
			t.Fatalf("ls legacy 82 limit: HTTP=%d res=%+v body=%s", status, res, body)
		}
		if status, _, body := preview(t, legacyApp, "ls", baseReq("market", "", "KRX")); status != 400 {
			t.Fatalf("ls legacy 82 market must reject: HTTP=%d body=%s", status, body)
		}
		if status, _, body := preview(t, legacyApp, "kiwoom", baseReq("limit", "", "KRX")); status != 400 || !strings.Contains(body, "abolished_kiwoom_trde_tp_62") {
			t.Fatalf("kiwoom legacy must reject abolished: HTTP=%d body=%s", status, body)
		}
		if status, _, body := preview(t, legacyApp, "kis", baseReq("limit", "", "KRX")); status != 400 {
			t.Fatalf("kis legacy must reject: HTTP=%d body=%s", status, body)
		}
	})

	t.Run("N2_N6_axis_unknown_independence", func(t *testing.T) {
		// krx=Unknown, nxt=KnownOpen/pre: auto blocked (N2), explicit NXT allowed (N6).
		krxUnknownApp := setupApp(t, n6Calendar{state: map[string]string{"krx": "Unknown"}}, "2026-10-06T08:10:00+09:00")
		for _, provider := range []string{"kis", "kiwoom", "toss"} {
			if status, _, body := preview(t, krxUnknownApp, provider, baseReq("limit", "", "")); status != 400 {
				t.Fatalf("%s N2 krx=Unknown auto must block: HTTP=%d body=%s", provider, status, body)
			}
		}
		for _, provider := range []string{"kis", "kiwoom", "ls"} {
			if status, res, body := preview(t, krxUnknownApp, provider, baseReq("limit", "", "NXT")); status != 200 || res.ResolvedVenue != "NXT" {
				t.Fatalf("%s N6 krx=Unknown explicit NXT must pass: HTTP=%d res=%+v body=%s", provider, status, res, body)
			}
		}
		// krx=KnownOpen/regular, nxt=Unknown: auto and KRX allowed (N6), NXT and SOR blocked.
		nxtUnknownApp := setupApp(t, n6Calendar{state: map[string]string{"nxt": "Unknown"}}, "2026-10-06T10:00:00+09:00")
		for _, provider := range []string{"kis", "kiwoom", "toss"} {
			if status, _, body := preview(t, nxtUnknownApp, provider, baseReq("limit", "", "")); status != 200 {
				t.Fatalf("%s N6 nxt=Unknown auto must pass: HTTP=%d body=%s", provider, status, body)
			}
		}
		for _, provider := range []string{"kis", "kiwoom"} {
			for _, venue := range []string{"NXT", "SOR"} {
				if status, _, body := preview(t, nxtUnknownApp, provider, baseReq("limit", "", venue)); status != 400 {
					t.Fatalf("%s N6 nxt=Unknown %s must block: HTTP=%d body=%s", provider, venue, status, body)
				}
			}
		}
	})
}

func TestOrderRoutingContractTossPreviewNxtMembershipPreGate(t *testing.T) {
	setupTossApp := func(t *testing.T, instant string) *fiber.App {
		t.Helper()
		at, err := time.Parse(time.RFC3339, instant)
		if err != nil {
			t.Fatal(err)
		}
		dateStr := at.In(kstZone).Format("20060102")
		authority := &OrderAuthority{
			Calendar: n6Calendar{},
			Now:      func() time.Time { return at },
			Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{
				MembershipAsOfTradingDate: dateStr,
				KSPComplete:               true,
				KSDComplete:               true,
				SnapshotRevision:          "toss-nxt-membership-test",
				Codes:                     map[string]bool{"005930": true, "123456": false},
			}},
		}
		d := &Deps{DataRoot: t.TempDir(), OrderAuthority: authority}
		app := fiber.New()
		RegisterOrderAuthority(app.Group("/order"), d)
		return app
	}

	// 15:45 KST (krx=post_offhours_close, nxt=after):
	// NXT non-listed symbol must be blocked, while NXT listed symbol must pass.
	app1545 := setupTossApp(t, "2026-10-06T15:45:00+09:00")
	nonListedReq := OrderResolutionRequest{
		Operation: "new", Market: "kr", StockCode: "123456", Action: "BUY",
		Quantity: 1, Price: 70000, OrderType: "limit",
	}
	if status, body := n6Request(t, app1545, "/order/preview", "toss", nonListedReq); status != 400 {
		t.Fatalf("15:45 toss preview for non-NXT symbol must block: HTTP=%d body=%s", status, body)
	}
	listedReq := nonListedReq
	listedReq.StockCode = "005930"
	if status, body := n6Request(t, app1545, "/order/preview", "toss", listedReq); status != 200 {
		t.Fatalf("15:45 toss preview for NXT-listed symbol must pass: HTTP=%d body=%s", status, body)
	}

	// 10:00 KST (krx=regular): non-NXT symbol must still pass via KRX axis.
	app1000 := setupTossApp(t, "2026-10-06T10:00:00+09:00")
	if status, body := n6Request(t, app1000, "/order/preview", "toss", nonListedReq); status != 200 {
		t.Fatalf("10:00 toss preview for non-NXT symbol must pass: HTTP=%d body=%s", status, body)
	}
}

func TestOrderRoutingContractMarketWithLimitPriceIntentBlocked(t *testing.T) {
	setupApp := func(t *testing.T, instant string) (*OrderAuthority, *fiber.App) {
		t.Helper()
		at, err := time.Parse(time.RFC3339, instant)
		if err != nil {
			t.Fatal(err)
		}
		dateStr := at.In(kstZone).Format("20060102")
		authority := &OrderAuthority{
			Calendar: n6Calendar{},
			Now:      func() time.Time { return at },
			Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{
				MembershipAsOfTradingDate: dateStr,
				KSPComplete:               true,
				KSDComplete:               true,
				SnapshotRevision:          "market-intent-test",
				Codes:                     map[string]bool{"005930": true},
			}},
		}
		d := &Deps{DataRoot: t.TempDir(), OrderAuthority: authority}
		app := fiber.New()
		RegisterOrderAuthority(app.Group("/order"), d)
		return authority, app
	}

	// 08:35 KST: market + pre_offhours_close must be blocked across KIS/Kiwoom/LS,
	// and LS Capability VenueOrderTypes["KRX"] for pre_offhours_close must not include "market".
	auth0835, app0835 := setupApp(t, "2026-10-06T08:35:00+09:00")
	preCloseMarket := OrderResolutionRequest{
		Operation: "new", Market: "kr", StockCode: "005930", Action: "BUY",
		Quantity: 1, Price: 0, OrderType: "market", Intent: "pre_offhours_close", RequestedVenue: "KRX",
	}
	for _, provider := range []string{"kis", "kiwoom", "ls"} {
		status, body := n6Request(t, app0835, "/order/preview", provider, preCloseMarket)
		if status != 400 || !strings.Contains(string(body), "invalid_order_intent") {
			t.Fatalf("%s 08:35 market+pre_offhours_close must fail with invalid_order_intent: HTTP=%d body=%s", provider, status, body)
		}
	}
	lsCap := auth0835.Capability("ls", "prod", "kr", "005930", "BUY", "pre_offhours_close")
	if containsVenue(lsCap.VenueOrderTypes["KRX"], "market") || !containsVenue(lsCap.VenueOrderTypes["KRX"], "limit") {
		t.Fatalf("08:35 LS Capability VenueOrderTypes[KRX]=%v; want [limit] without market", lsCap.VenueOrderTypes["KRX"])
	}

	// 08:10 KST: market + limit_gtp must be blocked for KIS/Kiwoom.
	_, app0810 := setupApp(t, "2026-10-06T08:10:00+09:00")
	gtpMarket := OrderResolutionRequest{
		Operation: "new", Market: "kr", StockCode: "005930", Action: "BUY",
		Quantity: 1, Price: 0, OrderType: "market", Intent: "limit_gtp", RequestedVenue: "NXT",
	}
	for _, provider := range []string{"kis", "kiwoom"} {
		status, body := n6Request(t, app0810, "/order/preview", provider, gtpMarket)
		if status != 400 || !strings.Contains(string(body), "invalid_order_intent") {
			t.Fatalf("%s 08:10 market+limit_gtp must fail with invalid_order_intent: HTTP=%d body=%s", provider, status, body)
		}
	}

	// 10:00 KST: position intents (non-price-condition) must still permit market orders.
	_, app1000 := setupApp(t, "2026-10-06T10:00:00+09:00")
	for _, posIntent := range []string{"", "scale-out", "take-profit", "stop-loss", "forced-exit", "risk-management"} {
		req := OrderResolutionRequest{
			Operation: "new", Market: "kr", StockCode: "005930", Action: "SELL",
			Quantity: 1, Price: 0, OrderType: "market", Intent: posIntent, RequestedVenue: "KRX",
		}
		if status, body := n6Request(t, app1000, "/order/preview", "kis", req); status != 200 {
			t.Fatalf("kis 10:00 market+%q must pass: HTTP=%d body=%s", posIntent, status, body)
		}
	}
}
