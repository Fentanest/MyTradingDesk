package handlers

import (
	"bytes"
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Same HTTP execute and real order resolver, with coordinator transmission mocked.
func TestDegateEveningHTTPKeepsVenueAndOrderTypeSafety(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, tc := range []struct {
		name        string
		hour        int
		venue, kind string
		sends       int64
	}{
		{"open", 17, "NXT", "limit", 1}, {"closed", 21, "NXT", "limit", 0}, {"unsupported", 17, "KRX", "limit", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, app, transport, now := n6Harness(t)
			path := filepath.Join(d.DataRoot, "shared", "catalog", "kr", "symbols.json")
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal([]Symbol{{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"}})
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			*now = time.Date(2026, 9, 14, tc.hour, 0, 0, 0, kstZone)
			d.OrderAuthority.Membership.snapshot.MembershipAsOfTradingDate = "20260914"
			cap := d.OrderAuthority.Capability("ls", "prod", "kr", "005930", "BUY", "")
			req := n6Snapshot()
			req.RequestedVenue = tc.venue
			req.OrderType = tc.kind
			// Preview may itself reject a closed/unsupported venue. The actual
			// execute must independently reject it even with a current capability.
			revision := cap.CapabilityRevision
			if tc.sends == 1 {
				revision = n6Preview(t, app, req).CapabilityRevision
			}
			status, body := n6Request(t, app, "/api/domestic-stock/order/execute", "ls", map[string]any{
				"stock_code": req.StockCode, "action": "BUY", "order_type": tc.kind, "quantity": 2, "price": 70000, "venue": tc.venue, "capability_revision": revision})
			if transport.calls.Load() != tc.sends || (tc.sends == 1 && status != 200) || (tc.sends == 0 && status == 200) {
				t.Fatalf("status=%d mock=%d body=%s", status, transport.calls.Load(), body)
			}
			if tc.sends == 0 && !bytes.Contains(body, []byte("venue_unavailable_for_symbol")) && !bytes.Contains(body, []byte("ls_aftermarket_ordptncode_unconfirmed")) {
				t.Fatalf("lost existing reason: %s", body)
			}
			t.Logf("%s: mock sends=%d", tc.name, transport.calls.Load())
		})
	}
}

func TestN18TypedCancelSelectorAliasesCannotBecomeDefaultCancel(t *testing.T) {
	for _, body := range []map[string]any{{"RVSE_CNCL_DVSN_CD": "01"}, {"request": map[string]any{"RVSE_CNCL_DVSN_CD": "01"}}, {"rvse_cncl_dvsn_cd": "03"}} {
		if _, e := n18CancelOperation(body); e == nil {
			t.Fatal("invalid selector became default cancel")
		}
	}
	for _, body := range []map[string]any{{}, {"rvse_cncl_dvsn_cd": "02"}} {
		op, e := n18CancelOperation(body)
		if e != nil || op != "cancel" {
			t.Fatal("normal cancel changed")
		}
	}
}

func TestN18ReadinessRequiresSameSupportedRevisionAtBothSenders(t *testing.T) {
	for _, revision := range []string{orderguard.DefaultPolicy().Revision, "old-revision", ""} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{"status": "ready", "temporary_order_policy": map[string]any{"supported": true, "policy_revision": revision}})
		}))
		app := fiber.New()
		RegisterHealth(app, &Deps{RustEngine: server.URL, LSCoordinator: server.URL, TradingAgents: server.URL, ContextService: server.URL}, true)
		response, e := app.Test(httptest.NewRequest("GET", "/health/ready", nil), -1)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
		server.Close()
		want := 200
		if revision != orderguard.DefaultPolicy().Revision {
			want = 503
		}
		if response.StatusCode != want {
			t.Fatalf("revision %s status=%d", revision, response.StatusCode)
		}
	}
}

func TestN18ProxyFlattensOnceAndRejectsConflicts(t *testing.T) {
	tr := TRID{Real: "TTTC0013U"}
	path := "/uapi/domestic-stock/v1/trading/order-rvsecncl"
	for _, raw := range []string{`{"RVSE_CNCL_DVSN_CD":"02","request":{"RVSE_CNCL_DVSN_CD":"01"}}`, `{"rvse_cncl_dvsn_cd":"02","request":{"RVSE_CNCL_DVSN_CD":"01"}}`, `{"request":{"RVSE_CNCL_DVSN_CD":"01","rvse_cncl_dvsn_cd":"02"}}`} {
		if _, _, _, e := prepareOrderProxyPayload([]byte(raw), path, "prod", tr); e == nil {
			t.Fatal("ambiguous wrapper accepted")
		}
	}
	p, _, _, e := prepareOrderProxyPayload([]byte(`{"request":{"RVSE_CNCL_DVSN_CD":"02"}}`), path, "prod", tr)
	if e != nil || p["RVSE_CNCL_DVSN_CD"] != "02" || p["request"] != nil {
		t.Fatalf("flat cancel %+v %v", p, e)
	}
}
