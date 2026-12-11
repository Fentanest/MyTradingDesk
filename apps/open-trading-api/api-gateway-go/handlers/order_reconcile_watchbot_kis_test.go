package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

// M3: the #17 watch-bot KIS path (/internal/watch-bot/order) must pass through
// the #16 reconcile pre-registration with no bypass. New/modify are blocked with
// zero core calls under symbol lock, connection HALT and a 0644 account key; an
// independent cancel is still sent exactly once.
func TestWatchBotKISInternalOrderCannotBypassReconcile(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 21, 0, 0, 0, kstZone)
	for _, mode := range []string{"baseline", "symbol_lock", "connection_halt", "key_permission"} {
		t.Run(mode, func(t *testing.T) {
			key := bytes.Repeat([]byte("k"), 64)
			var coreCalls atomic.Int64
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				coreCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"status":"success","rt_cd":"0","output":{"ODNO":"17"}}`)
			}))
			defer core.Close()
			clock := &inputClock{now: now}
			d := &Deps{DataRoot: t.TempDir(), Auth: newDryRunTestManager(t), RustEngine: core.URL, FillStream: &FillStreamControl{key: key}, OrderAuthority: &OrderAuthority{Now: clock.Wall}}
			d.OrderReconcile = NewOrderReconcileService(d.DataRoot)
			app := fiber.New()
			RegisterOrderInputInternal(app, d)
			RegisterOverseasStockOrderGenerated(app.Group("/api/overseas-stock/order"), d)

			ref := d.reconcileAccountRef("kis", "prod")
			switch mode {
			case "symbol_lock":
				scope := "kis|prod|" + ref + "|us|AAPL"
				d.OrderReconcile.mu.Lock()
				d.OrderReconcile.locks[scope] = &ReconcileSymbolLock{ScopeKey: scope, Provider: "kis", Profile: "prod", AccountRef: ref, Market: "us", Symbol: "AAPL", Generation: 1, Locked: true}
				d.OrderReconcile.mu.Unlock()
			case "connection_halt":
				haltReconcileConnection(d.OrderReconcile, "kis", "prod")
			case "key_permission":
				if err := os.Chmod(filepath.Join(d.DataRoot, "order-reconcile-ops", "account-scope.key"), 0644); err != nil {
					t.Fatal(err)
				}
				d.OrderReconcile = NewOrderReconcileService(d.DataRoot)
				if d.OrderReconcile.Writable() {
					t.Fatal("0644 key must make the ledger unwritable")
				}
			}

			order := json.RawMessage(`{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"1","OVRS_ORD_UNPR":"100.0000","ORD_DVSN":"00","ORD_SVR_DVSN_CD":"0","CTAC_TLNO":"","MGCO_APTM_ODNO":"","SLL_TYPE":"00","ord_dv":"sell","order_dv":"sell","session":"pre"}`)
			raw, _ := json.MarshalIndent(orderInputEnvelope{Version: 1, RequestID: "wb-kis-" + mode, IssuedAt: now.Unix(), SessionEnd: now.Add(time.Hour).Unix(), InputEnd: now.Add(time.Minute).Unix(), Reason: "decision_input", Market: "us", Provider: "kis", Profile: "prod", UserID: "fixture", Order: order}, "", " ")
			req := httptest.NewRequest("POST", "/internal/watch-bot/order", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(orderInputSignature, orderguard.Sign(key, orderInputPurpose, raw))
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if mode == "baseline" {
				if coreCalls.Load() != 1 {
					t.Fatalf("baseline new must reach the core once: calls=%d body=%s", coreCalls.Load(), body)
				}
				d.OrderReconcile.mu.Lock()
				found := false
				for _, op := range d.OrderReconcile.ops {
					if op.Operation == reconcileOperationNew && op.Actor == "watch_bot" && op.UserID == "fixture" && op.Provider == "kis" {
						found = true
					}
				}
				d.OrderReconcile.mu.Unlock()
				if !found {
					t.Fatal("watch-bot KIS order was not pre-registered with actor watch_bot and user_id")
				}
				return
			}
			if coreCalls.Load() != 0 || !strings.Contains(string(body), `"sent":false`) {
				t.Fatalf("%s: new must be blocked before the core: calls=%d status=%d body=%s", mode, coreCalls.Load(), resp.StatusCode, body)
			}
			// Modify (replace) through the same generated proxy route.
			post := func(path string, payload string) (int, string) {
				r := httptest.NewRequest("POST", path, strings.NewReader(payload))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-Trade-Mode", "prod")
				r.Header.Set("X-Confirm-Live", "yes")
				res, err := app.Test(r, -1)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				b, _ := io.ReadAll(res.Body)
				return res.StatusCode, string(b)
			}
			base := `{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"1","OVRS_ORD_UNPR":"100","ORGN_ODNO":"17","RVSE_CNCL_DVSN_CD":"%s"}`
			status, out := post("/api/overseas-stock/order/order-rvsecncl?execution_provider=kis&execution_profile=prod", strings.Replace(base, "%s", "01", 1))
			if coreCalls.Load() != 0 {
				t.Fatalf("%s: modify reached the core: status=%d body=%s", mode, status, out)
			}
			status, out = post("/api/overseas-stock/order/order-rvsecncl?execution_provider=kis&execution_profile=prod", strings.Replace(base, "%s", "02", 1))
			if coreCalls.Load() != 1 {
				t.Fatalf("%s: independent cancel must be sent once: calls=%d status=%d body=%s", mode, coreCalls.Load(), status, out)
			}
		})
	}
}
