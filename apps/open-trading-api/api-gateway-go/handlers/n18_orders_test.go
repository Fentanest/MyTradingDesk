package handlers

import (
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"testing"
)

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
