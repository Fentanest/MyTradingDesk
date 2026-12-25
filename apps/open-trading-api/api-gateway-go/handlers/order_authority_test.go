package handlers

// N6 regressions have one transport boundary: an in-process coordinator mock.
// It has no broker transport or credentials. Every case asserts real sends=0;
// invalid mutations additionally assert mock coordinator calls=0 and audit 400.
import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	lsbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
)

type n6Calendar struct{ state map[string]string }

func (c n6Calendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	state := c.state[venue]
	if state == "Unknown" {
		return marketCalendarLedgerEntry{}, fmt.Errorf("calendar_unverified")
	}
	e := marketCalendarLedgerEntry{Market: market, Venue: venue, Date: date, State: calendarRuleOpen, Basis: "rule_projected"}
	if state == "KnownClosed" {
		e.State = calendarRuleClosed
	}
	e.Proof.ProofID = "test-proof"
	return e, nil
}

type n6Transport struct {
	calls, realSends atomic.Int64
	bodies           []map[string]any
	reply            func(map[string]any) (map[string]any, map[string]string)
}

func n6Harness(t *testing.T) (*Deps, *fiber.App, *n6Transport, *time.Time) {
	t.Helper()
	transport := &n6Transport{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		transport.calls.Add(1)
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		transport.bodies = append(transport.bodies, req)
		tr := asString(req["tr"])
		body := map[string]any{"rsp_cd": "00000", tr + "OutBlock1": map[string]any{"MbrNo": "999"}, tr + "OutBlock2": map[string]any{"OrdNo": 123}}
		headers := map[string]string{"tr_cont": "N", "tr_cont_key": ""}
		if transport.reply != nil {
			body, headers = transport.reply(req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": req["request_id"], "tr": tr, "status": 200, "result": "success", "headers": headers, "payload": body})
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	secret := filepath.Join(root, "secret")
	if err := os.WriteFile(secret, []byte(strings.Repeat("m", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", server.URL)
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	t.Setenv("DATA_ROOT", root)
	cfg := &config.Config{LSProdAccount: "12345678", LSProdAccountPassword: "test-password"}
	now, _ := time.Parse(time.RFC3339, "2026-09-04T10:00:00+09:00")
	d := &Deps{DataRoot: root, LS: lsbroker.NewClient(cfg), Auth: authpkg.NewManager(cfg)}
	d.OrderAuthority = &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return now }, Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{MembershipAsOfTradingDate: "20260904", KSPComplete: true, KSDComplete: true, SnapshotRevision: "membership-test", Codes: map[string]bool{"005930": true, "123456": false}}}}
	app := fiber.New()
	attachTrustedInputFixture(app, d)
	RegisterOrders(app.Group("/api/domestic-stock/order"), d)
	RegisterAccount(app.Group("/api/domestic-stock/account"), d)
	t.Cleanup(func() {
		if transport.realSends.Load() != 0 || d.Kiwoom != nil || d.KIS != nil {
			t.Fatal("실전송 0 계약 위반")
		}
		t.Logf("실주문=0 키움=0 LS/KIS 실전송=%d mock coordinator=%d", transport.realSends.Load(), transport.calls.Load())
	})
	return d, app, transport, &now
}
func n6Request(t *testing.T, app *fiber.App, path, provider string, body any) (int, []byte) {
	t.Helper()
	raw, _ := json.Marshal(body)
	method := http.MethodPost
	if strings.Contains(path, "/account/order-resv-ccnl") {
		method = http.MethodGet
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", provider)
	req.Header.Set("X-Execution-Profile", "prod")
	req.Header.Set("X-Confirm-Live", "yes")
	if strings.Contains(path, "/execute-prepared") {
		req.Header.Set("X-Unit-Trusted-Input", "yes")
	}
	response, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode, []byte(mustReadBody(t, response.Body))
}
func n6Snapshot() OrderResolutionRequest {
	return OrderResolutionRequest{Operation: "new", Market: "kr", StockCode: "005930", Action: "BUY", Quantity: 2, Price: 70000, OrderType: "limit", RequestedVenue: "NXT"}
}
func n6Preview(t *testing.T, app *fiber.App, req OrderResolutionRequest) OrderResolution {
	t.Helper()
	status, body := n6Request(t, app, "/api/domestic-stock/order/preview", "ls", req)
	if status != 200 {
		t.Fatalf("preview HTTP %d: %s", status, body)
	}
	var r OrderResolution
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	return r
}
func TestN6InvalidVenueHTTPAuditAndZeroCalls(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, venue := range []string{"", "SOR", "bogus", "nxt", " KRX"} {
		for _, dry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", venue, dry), func(t *testing.T) {
				d, app, transport, _ := n6Harness(t)
				status, body := n6Request(t, app, "/api/domestic-stock/order/execute", "ls", map[string]any{"stock_code": "005930", "action": "BUY", "order_type": "limit", "quantity": 1, "price": 70000, "venue": venue, "dry_run": dry})
				if status != 400 || transport.calls.Load() != 0 {
					t.Fatalf("HTTP=%d coordinator=%d body=%s", status, transport.calls.Load(), body)
				}
				files, _ := filepath.Glob(filepath.Join(d.DataRoot, "diagnostics", "api-gateway", "write-audit", "*"))
				var audit strings.Builder
				for _, file := range files {
					raw, _ := os.ReadFile(file)
					audit.Write(raw)
				}
				if !strings.Contains(audit.String(), `"status_code":400`) {
					t.Fatalf("audit 400 missing: %s", audit.String())
				}
			})
		}
	}
}
func TestN6ResolutionRevisionAndSerialization(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, kind := range []string{"missing", "mismatch", "boundary", "dry-run", "submit", "offhours"} {
		t.Run(kind, func(t *testing.T) {
			_, app, transport, now := n6Harness(t)
			req := n6Snapshot()
			if kind == "offhours" {
				*now, _ = time.Parse(time.RFC3339, "2026-09-04T15:45:00+09:00")
				req.RequestedVenue = "KRX"
			}
			preview := n6Preview(t, app, req)
			if transport.calls.Load() != 0 {
				t.Fatal("new preview called coordinator")
			}
			revision := preview.CapabilityRevision
			if kind == "missing" {
				revision = ""
			}
			if kind == "mismatch" {
				revision = "bad"
			}
			if kind == "boundary" {
				*now = now.Add(6 * time.Hour)
			}
			status, body := n6Request(t, app, "/api/domestic-stock/order/execute", "ls", map[string]any{"stock_code": req.StockCode, "action": req.Action, "order_type": req.OrderType, "quantity": req.Quantity, "price": req.Price, "venue": req.RequestedVenue, "capability_revision": revision, "dry_run": kind == "dry-run"})
			if kind == "submit" || kind == "offhours" {
				if status != 200 || transport.calls.Load() != 1 {
					t.Fatalf("HTTP=%d calls=%d body=%s", status, transport.calls.Load(), body)
				}
				block := asMap(asMap(transport.bodies[0]["body"])["CSPAT00601InBlock1"])
				wantCode := "00"
				if kind == "offhours" {
					wantCode = "81"
					if block["OrdPrc"] != float64(0) {
						t.Fatal("offhours price must be zero", block)
					}
				}
				if block["MbrNo"] != req.RequestedVenue || block["OrdprcPtnCode"] != wantCode {
					t.Fatal(block)
				}
				if strings.Contains(string(body), "accepted_venue") || !strings.Contains(string(body), `"echoed_mbr_no":"999"`) {
					t.Fatal(string(body))
				}
			} else if kind == "dry-run" {
				if status != 200 || transport.calls.Load() != 0 {
					t.Fatalf("dry-run HTTP=%d calls=%d body=%s", status, transport.calls.Load(), body)
				}
			} else if status != 400 || transport.calls.Load() != 0 {
				t.Fatalf("HTTP=%d calls=%d body=%s", status, transport.calls.Load(), body)
			}
		})
	}
}
func TestN6SessionVenueTypeBoundaries(t *testing.T) {
	d, _, transport, now := n6Harness(t)
	for _, tc := range []struct {
		clock   string
		venues  string
		krxType string
	}{{"08:00:00", "NXT", ""}, {"08:30:00", "KRX,NXT", "00"}, {"09:00:00", "KRX", "00"}, {"09:00:30", "KRX,NXT", "00"}, {"15:20:00", "KRX", "00"}, {"15:30:00", "NXT", ""}, {"15:40:00", "KRX,NXT", "81"}, {"16:00:00", "KRX,NXT", "82"}, {"18:00:00", "NXT", ""}, {"20:00:00", "", ""}} {
		*now, _ = time.Parse(time.RFC3339, "2026-09-04T"+tc.clock+"+09:00")
		cap := d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "BUY", "")
		if strings.Join(cap.AllowedVenues, ",") != tc.venues {
			t.Fatalf("%s %+v", tc.clock, cap)
		}
		if tc.krxType != "" {
			code, _, err := resolveLsVenueType(cap, "KRX", "limit", 70000)
			if err != nil || code != tc.krxType {
				t.Fatalf("%s %s %v", tc.clock, code, err)
			}
		}
		// D517 P3-PostClose-A & D518: 15:40 post_offhours_close and 16:00 legacy post_offhours_single reject market.
		if tc.clock == "15:40:00" || tc.clock == "16:00:00" {
			if _, _, err := resolveLsVenueType(cap, "KRX", "market", 0); err == nil {
				t.Fatalf("%s KRX market must be rejected", tc.clock)
			}
		}
		if containsVenue(cap.AllowedVenues, "NXT") {
			code, _, err := resolveLsVenueType(cap, "NXT", "limit", 70000)
			if err != nil || code != "00" {
				t.Fatal(code, err)
			}
		}
	}
	// D516 P2-A: post-cutover krx_aftermarket DefaultVenue is KRX for KIS and "" for Kiwoom/LS.
	*now, _ = time.Parse(time.RFC3339, "2026-09-14T16:30:00+09:00")
	d.OrderAuthority.Membership.snapshot.MembershipAsOfTradingDate = "20260914"
	for provider, wantDefault := range map[string]string{"kis": "KRX", "kiwoom": "", "ls": ""} {
		cap := d.OrderAuthority.Capability(provider, "prod", "kr", "005930", "BUY", "")
		if cap.DefaultVenue != wantDefault {
			t.Fatalf("D516 %s DefaultVenue=%q want %q", provider, cap.DefaultVenue, wantDefault)
		}
	}
	if transport.calls.Load() != 0 {
		t.Fatal("session test called coordinator")
	}
}
func TestN6UnknownReductionMembershipAndHoliday(t *testing.T) {
	d, _, transport, _ := n6Harness(t)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"nxt": "Unknown"}}
	for _, intent := range []string{"", "scale-out", "take-profit", "stop-loss", "forced-exit", "risk-management"} {
		cap := d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "SELL", intent)
		if !containsVenue(cap.AllowedVenues, "KRX") || cap.ConfirmationScopeID != "" {
			t.Fatalf("reduction %s: %+v", intent, cap)
		}
	}
	if !containsVenue(d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "BUY", "scale-in").AllowedVenues, "KRX") {
		t.Fatal("Unknown NXT axis blocked independently known KRX")
	}
	for _, state := range []string{"Unknown", "KnownClosed"} {
		d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": state, "nxt": state}}
		for _, side := range []string{"BUY", "SELL"} {
			if len(d.OrderAuthority.Capability("ls", "prod", "kr", "005930", side, "").AllowedVenues) != 0 {
				t.Fatal(state, side)
			}
		}
	}
	d.OrderAuthority.Calendar = n6Calendar{}
	for _, code := range []string{"123456", "missing"} {
		cap := d.OrderAuthority.Capability("ls", "prod", "kr", code, "BUY", "")
		if containsVenue(cap.AllowedVenues, "NXT") || code == "missing" && cap.DefaultVenue != "" {
			t.Fatal(cap)
		}
	}
	if transport.calls.Load() != 0 {
		t.Fatal("policy test called coordinator")
	}
}
func TestN6ReservationThreePathsBlocked(t *testing.T) {
	_, app, transport, _ := n6Harness(t)
	for _, provider := range []string{"ls", "kiwoom", "toss"} {
		for _, path := range []string{"order/order-resv", "order/order-resv-rvsecncl", "account/order-resv-ccnl"} {
			for _, query := range []string{"", "?execution_provider=kis"} {
				status, body := n6Request(t, app, "/api/domestic-stock/"+path+query, provider, map[string]any{})
				if status != 400 || transport.calls.Load() != 0 {
					t.Fatalf("%s/%s%s HTTP %d calls %d %s", provider, path, query, status, transport.calls.Load(), body)
				}
			}
		}
	}
}
func TestN6ConfirmationScopeKRAndUSDST(t *testing.T) {
	d, _, transport, _ := n6Harness(t)
	for _, tc := range []struct {
		market, left, right string
		equal               bool
	}{{"kr", "2026-09-04T07:59:59+09:00", "2026-09-04T08:00:00+09:00", false}, {"us", "2026-09-03T19:59:59-04:00", "2026-09-03T20:00:00-04:00", true}, {"us", "2026-09-04T03:59:59-04:00", "2026-09-04T04:00:00-04:00", false}, {"us", "2026-03-08T01:30:00-05:00", "2026-03-08T03:30:00-04:00", true}, {"us", "2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00", true}} {
		left, _ := time.Parse(time.RFC3339, tc.left)
		right, _ := time.Parse(time.RFC3339, tc.right)
		a, b := d.OrderAuthority.Session(tc.market, left), d.OrderAuthority.Session(tc.market, right)
		if (a.ConfirmationScopeID == b.ConfirmationScopeID) != tc.equal {
			t.Fatalf("%+v scopes %s/%s", tc, a.ConfirmationScopeID, b.ConfirmationScopeID)
		}
	}
	if transport.calls.Load() != 0 {
		t.Fatal("scope test called coordinator")
	}
}

func TestN6MembershipCompleteSnapshotAndFailureIsolation(t *testing.T) {
	for _, kind := range []string{"complete", "partial", "invalid-flag", "conflict", "continuation", "date-boundary"} {
		t.Run(kind, func(t *testing.T) {
			d, _, transport, now := n6Harness(t)
			d.OrderAuthority.Membership = &NxtOrderMembership{}
			transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
				gubun := asString(asMap(asMap(req["body"])["t9945InBlock"])["gubun"])
				code, flag := "005930", "1"
				if gubun == "2" {
					code = "000660"
				}
				if kind == "date-boundary" && gubun == "2" {
					*now = now.AddDate(0, 0, 1)
				}
				if kind == "conflict" && gubun == "2" {
					code = "005930"
					flag = "0"
				}
				if kind == "invalid-flag" {
					flag = "?"
				}
				payload := map[string]any{"rsp_cd": "00000", "t9945OutBlock": []any{map[string]any{"shcode": code, "nxt_chk": flag}}}
				if kind == "partial" && gubun == "2" {
					delete(payload, "t9945OutBlock")
				}
				headers := map[string]string{"tr_cont": "N"}
				if kind == "continuation" {
					headers["tr_cont"] = "Y"
				}
				return payload, headers
			}
			err := d.OrderAuthority.Membership.Collect(context.Background(), d)
			verdict, date, revision := d.OrderAuthority.Membership.Verdict("005930", "20260904")
			if kind == "complete" {
				if err != nil || verdict != "Listed" || date != "20260904" || revision == "" || transport.calls.Load() != 2 {
					t.Fatalf("%v %s %s %s calls=%d", err, verdict, date, revision, transport.calls.Load())
				}
				if v, _, _ := d.OrderAuthority.Membership.Verdict("005930", "20260905"); v != "Unknown" {
					t.Fatal("stale day carried forward")
				}
			} else if err == nil || verdict != "Unknown" {
				t.Fatalf("partial snapshot published: %v %s", err, verdict)
			}
			for _, req := range transport.bodies {
				if req["tr"] != "t9945" {
					t.Fatal("membership called non-master TR")
				}
			}
		})
	}
}

func TestN6ModifyFreshPaginationProvenanceAndRevision(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, kind := range []string{"modify", "duplicate", "missing", "wrong-side", "wrong-code", "unknown-venue", "fresh-failure", "revision", "requested-venue"} {
		t.Run(kind, func(t *testing.T) {
			d, app, transport, _ := n6Harness(t)
			transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
				if req["tr"] == "CSPAT00701" {
					return map[string]any{"rsp_cd": "00000", "CSPAT00701OutBlock2": map[string]any{"OrdNo": 456}}, map[string]string{"tr_cont": "N"}
				}
				cursor := asString(asMap(asMap(req["body"])["t0425InBlock"])["cts_ordno"])
				item := map[string]any{"ordno": 123, "orgordno": 0, "expcode": "005930", "medosu": "매수", "exchname": "NXT", "hogagb": "00"}
				if kind == "wrong-side" {
					item["medosu"] = "매도"
				}
				if kind == "wrong-code" {
					item["expcode"] = "000660"
				}
				if kind == "unknown-venue" {
					item["exchname"] = "?"
				}
				rows := []any{item}
				if kind == "missing" || cursor == "" && kind != "duplicate" {
					rows = []any{}
				}
				next := ""
				if cursor == "" {
					next = "500"
				}
				body := map[string]any{"rsp_cd": "00000", "t0425OutBlock": map[string]any{"cts_ordno": next}, "t0425OutBlock1": rows}
				if kind == "fresh-failure" {
					body["rsp_cd"] = "ERR"
				}
				headers := map[string]string{"tr_cont": "N"}
				if next != "" {
					headers = map[string]string{"tr_cont": "Y", "tr_cont_key": "page-2"}
				}
				return body, headers
			}
			req := n6Snapshot()
			req.Operation = "modify"
			req.OrderNo = "123"
			req.RequestedVenue = ""
			if kind == "requested-venue" {
				req.RequestedVenue = "NXT"
			}
			status, body := n6Request(t, app, "/api/domestic-stock/order/preview", "ls", req)
			if kind != "modify" && kind != "revision" {
				if status != 400 {
					t.Fatalf("%s HTTP %d %s", kind, status, body)
				}
				for _, call := range transport.bodies {
					if call["tr"] != "t0425" {
						t.Fatal("blocked modify sent order")
					}
				}
				return
			}
			if status != 200 {
				t.Fatalf("preview HTTP %d %s", status, body)
			}
			var resolution OrderResolution
			json.Unmarshal(body, &resolution)
			if resolution.ResolvedVenue != "NXT" || resolution.ResolvedOrderTypeCode != "00" {
				t.Fatal(resolution)
			}
			if kind == "revision" {
				resolution.CapabilityRevision = "mismatch"
			}
			status, body = n6Request(t, app, "/api/domestic-stock/order/cancel", "ls", map[string]any{"order_no": "123", "stock_code": "005930", "qty": 2, "price": 70000, "action": "BUY", "order_type": "limit", "rvse_cncl_dvsn_cd": "01", "capability_revision": resolution.CapabilityRevision})
			if kind == "modify" {
				if status != 200 || transport.calls.Load() != 5 {
					t.Fatalf("HTTP %d calls %d %s", status, transport.calls.Load(), body)
				}
				block := asMap(asMap(transport.bodies[4]["body"])["CSPAT00701InBlock1"])
				if _, ok := block["MbrNo"]; ok {
					t.Fatal("modify sends forbidden MbrNo")
				}
				if block["OrdprcPtnCode"] != "00" {
					t.Fatal(block)
				}
			} else if status != 400 || transport.calls.Load() != 4 {
				t.Fatalf("revision HTTP %d calls %d %s", status, transport.calls.Load(), body)
			}
			_ = d
		})
	}
}

func TestN6RoutingCapabilityHTTPMatrix(t *testing.T) {
	_, app, transport, _ := n6Harness(t)
	for provider, want := range map[string]BrokerRoutingMode{"ls": RoutingExplicit, "kis": RoutingSOR, "kiwoom": RoutingSOR, "toss": RoutingAccount} {
		req := httptest.NewRequest("GET", "/api/domestic-stock/order/capability?market=kr&stock_code=005930&action=SELL", nil)
		req.Header.Set("X-Execution-Broker", provider)
		response, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var cap OrderCapability
		err = json.NewDecoder(response.Body).Decode(&cap)
		response.Body.Close()
		if err != nil || response.StatusCode != 200 || cap.RoutingMode != want || cap.Action != "SELL" || cap.StockCode != "005930" {
			t.Fatalf("%s HTTP=%d cap=%+v err=%v", provider, response.StatusCode, cap, err)
		}
		if transport.calls.Load() != 0 || transport.realSends.Load() != 0 {
			t.Fatal("capability 실전송 0")
		}
	}
}

func TestN6KnownNxtRuleAuthoritySurvivesMissingKrxRaw(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	d, app, transport, _ := n6Harness(t)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "Unknown"}}
	cap := d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "BUY", "")
	if len(cap.AllowedVenues) != 1 || cap.AllowedVenues[0] != "NXT" || cap.DefaultVenue != "NXT" || cap.Basis != "rule_projected" {
		t.Fatalf("%+v", cap)
	}
	if membershipDate(cap.OrderSessionProjection) != "20260904" {
		t.Fatal("KRX Unknown invalidated known NXT master date")
	}
	preview := n6Preview(t, app, n6Snapshot())
	if preview.Capability.Basis != "rule_projected" || transport.calls.Load() != 0 {
		t.Fatal("preview authority or no-call contract")
	}
	status, _ := n6Request(t, app, "/api/domestic-stock/order/execute", "ls", map[string]any{"stock_code": "005930", "action": "BUY", "order_type": "limit", "quantity": 2, "price": 70000, "venue": "KRX", "capability_revision": preview.CapabilityRevision})
	if status != 400 || transport.calls.Load() != 0 {
		t.Fatalf("unverified KRX HTTP=%d calls=%d", status, transport.calls.Load())
	}
}

// The real N1 fixture and Go reader connect verified KRX raw to N6 authority.
// Membership remains an offline snapshot; capability/preview never submit orders.
func TestN6VerifiedKrxRuleProjectionOpensMondayCapability(t *testing.T) {
	d, app, transport, now := n6Harness(t)
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/nxt-calendar/krx-rule-projection-fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var packet struct {
		Entries []marketCalendarLedgerEntry `json:"entries"`
	}
	if err = json.Unmarshal(raw, &packet); err != nil {
		t.Fatal(err)
	}
	service := &MarketCalendarService{root: t.TempDir()}
	if err = writeCalendarAtomic(filepath.Join(service.root, "market-ledger.json"), marketCalendarLedger{SchemaVersion: 2, Entries: packet.Entries}); err != nil {
		t.Fatal(err)
	}
	d.OrderAuthority.Calendar = service
	*now, _ = time.Parse(time.RFC3339, "2026-09-07T10:00:00+09:00")
	d.OrderAuthority.Membership.snapshot.MembershipAsOfTradingDate = "20260907"
	cap := d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "BUY", "")
	if len(cap.AllowedVenues) != 2 || cap.Basis != "rule_projected" || cap.OrderSessionProjection.Venues["krx"].State != "KnownOpen" {
		t.Fatalf("KRX Monday capability: %+v", cap)
	}
	request := n6Snapshot()
	request.RequestedVenue = "KRX"
	preview := n6Preview(t, app, request)
	if preview.ResolvedVenue != "KRX" || preview.Capability.Basis != "rule_projected" || transport.calls.Load() != 0 {
		t.Fatalf("preview=%+v mock calls=%d", preview, transport.calls.Load())
	}
	if _, err = service.MarketDateEntry("kr", "krx", "20260907"); err == nil {
		t.Fatal("rule projection confirmed a historical candle")
	}
	*now, _ = time.Parse(time.RFC3339, "2026-09-24T10:00:00+09:00")
	if cap = d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "BUY", ""); len(cap.AllowedVenues) != 0 {
		t.Fatalf("Chuseok opened a venue: %+v", cap)
	}
}

// Adapter/revision tests receive a fake authenticated upstream context. Actual
// HMAC, replay and public rejection are exercised by order_input_internal_test.
// This header exists only in this test app; product routing never reads it.
func attachTrustedInputFixture(app *fiber.App, d *Deps) {
	app.Use(func(c *fiber.Ctx) error {
		if c.Get("X-Unit-Trusted-Input") == "yes" && strings.HasSuffix(c.Path(), "/execute-prepared") {
			end := clockNow(d).Add(24 * time.Hour).Unix()
			c.Locals(orderInputKey{}, trustedInputBounds{SessionEnd: end, InputEnd: end, Reason: "decision_input"})
		}
		return c.Next()
	})
}
