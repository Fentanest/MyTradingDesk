package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

// The physical KIS sender (execute/cancel RPC) must check the reason-specific
// deadline, persist the attempt, and only then enter the core RPC.
func TestKISCorePathProofDeadlinePersistBeforeRPC(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	var rpc atomic.Int64
	var gotProof atomic.Bool
	var order []string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpc.Add(1)
		order = append(order, "rpc")
		var req map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&req)
		if string(req[orderInputRPCField]) != "" {
			gotProof.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"success"}`)
	}))
	defer core.Close()
	d := &Deps{DataRoot: t.TempDir(), Auth: newDryRunTestManager(t), RustEngine: core.URL,
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}

	run := func(path string, bounds trustedInputBounds, persist func() error) (state *orderguard.SubmissionState, err error) {
		state = &orderguard.SubmissionState{PersistAttempt: persist}
		app := fiber.New()
		app.Post("/x", func(c *fiber.Ctx) error {
			c.SetUserContext(orderguard.WithSubmissionState(c.UserContext(), state))
			c.Locals(orderInputKey{}, bounds)
			c.Locals(orderInputRoundtripKey{}, orderInputRoundtrip{RawBase64: "cmF3", Signature: "sig"})
			_, _, _, err = callJSONWithAuthMutate(c, d.RustEngine, d, path, nil)
			return c.SendStatus(200)
		})
		req := httptest.NewRequest("POST", "/x", strings.NewReader(`{"order_no":"1"}`))
		req.Header.Set("Content-Type", "application/json")
		if res, e := app.Test(req, -1); e != nil {
			t.Fatal(e)
		} else {
			res.Body.Close()
		}
		return state, err
	}
	ok := func() error { order = append(order, "persist"); return nil }
	future, past := now.Add(time.Minute).Unix(), now.Add(-time.Second).Unix()

	for _, tc := range []struct {
		name   string
		path   string
		bounds trustedInputBounds
		sent   bool
	}{
		{"cancel-dependent-valid", "/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel, InputEnd: future}, true},
		{"cancel-dependent-expired", "/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel, InputEnd: past}, false},
		{"cancel-dependent-no-bound", "/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel}, false},
		{"execute-restore-ended", "/api/orders/execute", trustedInputBounds{Reason: orderguard.StopRestore, SessionEnd: past}, false},
		{"execute-restore-valid", "/api/orders/execute", trustedInputBounds{Reason: orderguard.StopRestore, SessionEnd: future}, true},
		{"cancel-orphan-no-deadline", "/api/orders/cancel", trustedInputBounds{Reason: "orphan_cancel"}, true},
		{"execute-decision-expired", "/api/orders/execute", trustedInputBounds{Reason: orderguard.DecisionInput, SessionEnd: future, InputEnd: past}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpc.Store(0)
			gotProof.Store(false)
			order = nil
			state, err := run(tc.path, tc.bounds, ok)
			if tc.sent {
				if err != nil || rpc.Load() != 1 || !gotProof.Load() || !state.Dispatched.Load() || strings.Join(order, ",") != "persist,rpc" {
					t.Fatalf("err=%v rpc=%d proof=%v dispatched=%v order=%v", err, rpc.Load(), gotProof.Load(), state.Dispatched.Load(), order)
				}
				return
			}
			if err == nil || rpc.Load() != 0 || state.Dispatched.Load() || len(order) != 0 {
				t.Fatalf("blocked path leaked: err=%v rpc=%d dispatched=%v order=%v", err, rpc.Load(), state.Dispatched.Load(), order)
			}
		})
	}

	t.Run("persist-failure-sends-nothing", func(t *testing.T) {
		rpc.Store(0)
		state, err := run("/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel, InputEnd: future},
			func() error { return errors.New("disk full") })
		if err == nil || rpc.Load() != 0 || state.Dispatched.Load() {
			t.Fatalf("attempt not persisted yet sent: err=%v rpc=%d", err, rpc.Load())
		}
	})
}

func TestKISStopOrderJSONForCancelCarriesVenueAndStopDivision(t *testing.T) {
	cmd := stopCommand{Symbol: "005930", Stop: &stopOrder{OrderNo: "0000123", OrganizationNo: "06010", Venue: "NXT"}}
	raw, err := cmd.orderJSONFor("kis")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	for k, want := range map[string]any{"venue": "NXT", "ord_dvsn": "22", "krx_fwdg_ord_orgno": "06010", "orgn_odno": "0000123", "org_no": "06010", "order_no": "0000123", "rvse_cncl_dvsn_cd": "02", "qty_all_ord_yn": "Y", "stock_code": "005930"} {
		if got[k] != want {
			t.Errorf("%s=%v want %v", k, got[k], want)
		}
	}
}

func TestNormalizedPendingPreservesOrdDvsnCode(t *testing.T) {
	raw := []byte(`{"output1":[{"odno":"1","pdno":"005930","ord_qty":"2","rmn_qty":"2","ord_unpr":"70000","tot_ccld_qty":"0","ord_dvsn_cd":"00"},{"odno":"2","pdno":"005930","ord_qty":"1","rmn_qty":"1","ord_unpr":"70000","tot_ccld_qty":"0","ord_dvsn_cd":"22"}]}`)
	out, err := normalizedPending("TTTC0081R", raw)
	if err != nil {
		t.Fatal(err)
	}
	orders := out["data"].(fiber.Map)["orders"].([]fiber.Map)
	if len(orders) != 2 || orders[0]["ord_dvsn_cd"] != "00" || orders[1]["ord_dvsn_cd"] != "22" {
		t.Fatalf("ord_dvsn_cd lost: %#v", orders)
	}
}
