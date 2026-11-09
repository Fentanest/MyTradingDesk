package handlers

import (
	"bytes"
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Deliberately absent Auth/broker objects are a tripwire: these actual HTTP
// handlers must return the policy denial before dereferencing any of them.
func TestN18DomesticHTTPBeforeAuthAccountOriginalAndDryRun(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now, _ := time.Parse(time.RFC3339, "2026-09-14T07:00:00Z")
	d := &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	app := fiber.New()
	RegisterOrders(app.Group("/orders"), d)
	count := 0
	for _, provider := range []string{"kis", "ls", "kiwoom", "toss"} {
		for _, venue := range []string{"KRX", "NXT", "SOR", ""} {
			for _, action := range []string{"BUY", "SELL"} {
				for _, dry := range []bool{false, true} {
					body, _ := json.Marshal(map[string]any{"execution_provider": provider, "execution_profile": "prod", "stock_code": "005930", "action": action, "quantity": 1, "price": 70000, "venue": venue, "dry_run": dry, "market": "us", "manual": true, "permit": true})
					req := httptest.NewRequest("POST", "/orders/execute", bytes.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					resp, e := app.Test(req, testWaitLimitMS(t))
					if e != nil {
						t.Fatal(e)
					}
					raw, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					if resp.StatusCode != 422 || !bytes.Contains(raw, []byte(`"code":"n18_domestic_evening_blocked"`)) || !bytes.Contains(raw, []byte(`"sent":false`)) {
						t.Fatalf("provider=%s venue=%s status=%d body=%s", provider, venue, resp.StatusCode, raw)
					}
					count++
				}
			}
		}
	}
	for _, selector := range []string{"01", "bad"} {
		body := []byte(`{"rvse_cncl_dvsn_cd":"` + selector + `","order_no":"fixture"}`)
		req := httptest.NewRequest("POST", "/orders/cancel", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, e := app.Test(req, testWaitLimitMS(t))
		if e != nil {
			t.Fatal(e)
		}
		if resp.StatusCode != 422 {
			t.Fatal(resp.StatusCode)
		}
		resp.Body.Close()
		count++
	}
	t.Logf("actual HTTP denials=%d; auth/account/original objects untouched", count)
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
