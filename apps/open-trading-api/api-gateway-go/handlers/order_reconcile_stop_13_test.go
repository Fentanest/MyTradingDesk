package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

// WTS #16 x WTS #13-1: kiwoom/us broker-stop registration and cancellation must
// pass through #16 reconcile pre-registration, HMAC authentication, and the
// independent-cancel-passes-during-HALT contract with zero bypasses.
func TestKiwoomUSStopRespectsReconcilePreRegistrationHMACAndHaltCancel(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	for _, mode := range []string{"baseline", "bad_hmac", "symbol_lock", "connection_halt", "key_permission"} {
		t.Run(mode, func(t *testing.T) {
			h := newUSStopHarness(t, regular, n6Calendar{})
			h.d.OrderReconcile = NewOrderReconcileService(h.d.DataRoot)
			ref := h.d.reconcileAccountRef("kiwoom", "prod")

			// Seed a verified preflight proof so dependent_stop_cancel can run under
			// lock/HALT without requiring a live preflight read during the fault.
			preflightEvidence := stopPreflightEvidence{
				Proof: stopPreflight{
					Scope: usStopScopeFixture, TradingDate: "20261210", Symbol: "AAPL",
					Side: "SELL", OrderType: "34", Complete: true, PossibleQty: 5,
					Stop: stopOrder{OrderNo: "000000283", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500},
				},
				Query: stopEvidence{Scope: usStopScopeFixture, Complete: true},
			}
			evidenceRef, err := h.ledger.evidence(preflightEvidence)
			if err != nil {
				t.Fatal(err)
			}

			switch mode {
			case "symbol_lock":
				scope := "kiwoom|prod|" + ref + "|us|AAPL"
				h.d.OrderReconcile.mu.Lock()
				h.d.OrderReconcile.locks[scope] = &ReconcileSymbolLock{ScopeKey: scope, Provider: "kiwoom", Profile: "prod", AccountRef: ref, Market: "us", Symbol: "AAPL", Generation: 1, Locked: true}
				h.d.OrderReconcile.mu.Unlock()
			case "connection_halt":
				haltReconcileConnection(h.d.OrderReconcile, "kiwoom", "prod")
			case "key_permission":
				if err := os.Chmod(filepath.Join(h.d.DataRoot, "order-reconcile-ops", "account-scope.key"), 0644); err != nil {
					t.Fatal(err)
				}
				h.d.OrderReconcile = NewOrderReconcileService(h.d.DataRoot)
				if h.d.OrderReconcile.Writable() {
					t.Fatal("0644 account-scope.key must make reconcile ledger unwritable")
				}
			}

			end := regular.Add(time.Minute).Unix()
			cmd := h.initialStop("us-stop-"+mode, end)
			if mode == "bad_hmac" {
				cmd.Endpoint = cmd.Purpose
				raw, _ := json.Marshal(cmd)
				req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+cmd.Endpoint, bytes.NewReader(raw))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-User-Id", "fixture")
				req.Header.Set("X-Trade-Mode", "prod")
				req.Header.Set("X-Execution-Broker", "kiwoom")
				req.Header.Set("X-Execution-Profile", "prod")
				req.Header.Set(orderInputSignature, "0000bad-signature")
				res, err := h.app.Test(req, -1)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if ids, _ := h.wire(); res.StatusCode != 403 || !strings.Contains(string(body), "stop_input_auth_failed") || len(ids) != 0 {
					t.Fatalf("bad HMAC must be 403 with 0 wire sends: status=%d ids=%v body=%s", res.StatusCode, ids, body)
				}
				return
			}

			status, body := h.send(cmd)
			ids, _ := h.wire()
			if mode == "baseline" {
				if status != 200 || len(ids) != 1 || ids[0] != "ust20001" {
					t.Fatalf("baseline kiwoom/us stop: status=%d ids=%v body=%s", status, ids, body)
				}
				h.d.OrderReconcile.mu.Lock()
				var found *ReconcileOperation
				for _, op := range h.d.OrderReconcile.ops {
					if op.Operation == reconcileOperationStopNew && op.Actor == "watch_bot" && op.Provider == "kiwoom" && op.Market == "us" {
						found = op
					}
				}
				h.d.OrderReconcile.mu.Unlock()
				if found == nil || found.C1Outcome != orderguard.ResponseAccepted || found.BrokerOrderNo == "" {
					t.Fatalf("baseline kiwoom/us stop was not pre-registered/accepted: %+v", found)
				}
				return
			}

			if len(ids) != 0 || !strings.Contains(body, `"sent":false`) {
				t.Fatalf("%s: kiwoom/us stop new must be blocked with 0 wire sends: status=%d ids=%v body=%s", mode, status, ids, body)
			}

			// Dependent stop cancel (ust20003) MUST still pass through during symbol
			// lock, connection HALT, and 0644 account-key failure.
			cancelCmd := stopCommand{
				Scope: usStopScopeFixture, OperationID: "us-cancel-" + mode,
				Purpose: orderguard.DependentStopCancel, Symbol: "AAPL", TradingDate: "20261210",
				Stop:        &preflightEvidence.Proof.Stop,
				EvidenceRef: evidenceRef, InputEnd: &end,
			}
			if err := h.ledger.register(cancelCmd, h.clock.Wall()); err != nil {
				t.Fatal(err)
			}
			cStatus, cBody := h.send(cancelCmd)
			cIDs, _ := h.wire()
			if cStatus != 200 || len(cIDs) != 1 || cIDs[0] != "ust20003" {
				t.Fatalf("%s: kiwoom/us cancel must pass through HALT/lock once: status=%d ids=%v body=%s", mode, cStatus, cIDs, cBody)
			}
		})
	}
}

// WTS #16 x WTS #13-2: toss/kr conditional-order broker stop registration and
// cancellation must pass through #16 reconcile pre-registration, HMAC, and the
// independent-cancel-passes-during-HALT contract (including 204 cancel recording).
func TestTossKRStopRespectsReconcilePreRegistrationHMACAndHaltCancel(t *testing.T) {
	regular := kstInstant(t, "2026-12-11 10:30:00")
	for _, mode := range []string{"baseline", "bad_hmac", "symbol_lock", "connection_halt", "key_permission"} {
		t.Run(mode, func(t *testing.T) {
			h := newTossStopHarness(t, regular, n6Calendar{})
			h.d.OrderReconcile = NewOrderReconcileService(h.d.DataRoot)
			// Prime the Toss cached account so reconcileAccountRef resolves the real
			// non-secret account hash before locks are seeded.
			if _, err := h.d.Toss.Account(context.Background(), "prod"); err != nil {
				t.Fatal(err)
			}
			ref := h.d.reconcileAccountRef("toss", "prod")

			preflightEvidence := stopPreflightEvidence{
				Proof: stopPreflight{
					Scope: tossStopScopeFixture, TradingDate: "20261211", Symbol: "005930",
					Side: "SELL", OrderType: "STOP", Complete: true, PossibleQty: 10,
					Stop: stopOrder{OrderNo: "CO-1", Venue: "KRX", Ordered: 10, TriggerPrice: 68_000, LimitPrice: 67_500},
				},
				Query: stopEvidence{Scope: tossStopScopeFixture, Complete: true},
			}
			evidenceRef, err := h.ledger.evidence(preflightEvidence)
			if err != nil {
				t.Fatal(err)
			}

			switch mode {
			case "symbol_lock":
				scope := "toss|prod|" + ref + "|kr|005930"
				h.d.OrderReconcile.mu.Lock()
				h.d.OrderReconcile.locks[scope] = &ReconcileSymbolLock{ScopeKey: scope, Provider: "toss", Profile: "prod", AccountRef: ref, Market: "kr", Symbol: "005930", Generation: 1, Locked: true}
				h.d.OrderReconcile.mu.Unlock()
			case "connection_halt":
				haltReconcileConnection(h.d.OrderReconcile, "toss", "prod")
			case "key_permission":
				if err := os.Chmod(filepath.Join(h.d.DataRoot, "order-reconcile-ops", "account-scope.key"), 0644); err != nil {
					t.Fatal(err)
				}
				h.d.OrderReconcile = NewOrderReconcileService(h.d.DataRoot)
				if h.d.OrderReconcile.Writable() {
					t.Fatal("0644 account-scope.key must make reconcile ledger unwritable")
				}
			}

			end := regular.Add(time.Minute).Unix()
			cmd := stopCommand{
				Scope: tossStopScopeFixture, OperationID: "toss-stop-" + mode,
				Purpose: orderguard.DecisionInput, Symbol: "005930", TradingDate: "20261211",
				Venue: "KRX", Side: "SELL", Quantity: 10, TriggerPrice: 68_000, LimitPrice: 67_500, InputEnd: &end,
			}
			if err := h.ledger.register(cmd, h.clock.Wall()); err != nil {
				t.Fatal(err)
			}

			if mode == "bad_hmac" {
				cmd.Endpoint = cmd.Purpose
				raw, _ := json.Marshal(cmd)
				req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+cmd.Endpoint, bytes.NewReader(raw))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-User-Id", "fixture")
				req.Header.Set("X-Trade-Mode", "prod")
				req.Header.Set("X-Execution-Broker", "toss")
				req.Header.Set("X-Execution-Profile", "prod")
				req.Header.Set(orderInputSignature, "0000bad-signature")
				res, err := h.app.Test(req, -1)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if muts := h.mutations(); res.StatusCode != 403 || !strings.Contains(string(body), "stop_input_auth_failed") || len(muts) != 0 {
					t.Fatalf("bad HMAC must be 403 with 0 mutations: status=%d muts=%v body=%s", res.StatusCode, muts, body)
				}
				return
			}

			status, body := h.request(orderguard.DecisionInput, cmd)
			muts := h.mutations()
			if mode == "baseline" {
				if status != 200 || len(muts) != 1 || muts[0] != "POST /api/v1/conditional-orders" {
					t.Fatalf("baseline toss/kr stop: status=%d muts=%v body=%s", status, muts, body)
				}
				h.d.OrderReconcile.mu.Lock()
				var foundNew *ReconcileOperation
				for _, op := range h.d.OrderReconcile.ops {
					if op.Operation == reconcileOperationStopNew && op.Actor == "watch_bot" && op.Provider == "toss" && op.Market == "kr" {
						foundNew = op
					}
				}
				h.d.OrderReconcile.mu.Unlock()
				if foundNew == nil || foundNew.C1Outcome != orderguard.ResponseAccepted || foundNew.BrokerOrderNo != "CO-1" {
					t.Fatalf("baseline toss/kr stop was not pre-registered/accepted with CO-1: %+v", foundNew)
				}
				// Verify baseline 204 DELETE also records accepted (not unknown!).
				cancelCmd := stopCommand{
					Scope: tossStopScopeFixture, OperationID: "toss-cancel-baseline",
					Purpose: orderguard.DependentStopCancel, Symbol: "005930", TradingDate: "20261211",
					Stop: &preflightEvidence.Proof.Stop, EvidenceRef: evidenceRef, InputEnd: &end,
				}
				if err := h.ledger.register(cancelCmd, h.clock.Wall()); err != nil {
					t.Fatal(err)
				}
				cStatus, cBody := h.request(orderguard.DependentStopCancel, cancelCmd)
				if cStatus != 200 {
					t.Fatalf("baseline toss/kr cancel failed: status=%d body=%s", cStatus, cBody)
				}
				h.d.OrderReconcile.mu.Lock()
				var foundCancel *ReconcileOperation
				for _, op := range h.d.OrderReconcile.ops {
					if op.Operation == reconcileOperationCancel && op.Actor == "watch_bot" && op.Provider == "toss" && op.Market == "kr" {
						foundCancel = op
					}
				}
				h.d.OrderReconcile.mu.Unlock()
				if foundCancel == nil || foundCancel.C1Outcome != orderguard.ResponseAccepted {
					t.Fatalf("baseline toss/kr 204 cancel must record accepted (not unknown): %+v", foundCancel)
				}
				return
			}

			if len(muts) != 0 || !strings.Contains(body, `"sent":false`) {
				t.Fatalf("%s: toss/kr stop new must be blocked with 0 mutations: status=%d muts=%v body=%s", mode, status, muts, body)
			}

			// Dependent stop cancel (DELETE /api/v1/conditional-orders/CO-1) MUST
			// still pass through during symbol lock, connection HALT, and 0644 key.
			cancelCmd := stopCommand{
				Scope: tossStopScopeFixture, OperationID: "toss-cancel-" + mode,
				Purpose: orderguard.DependentStopCancel, Symbol: "005930", TradingDate: "20261211",
				Stop: &preflightEvidence.Proof.Stop, EvidenceRef: evidenceRef, InputEnd: &end,
			}
			if err := h.ledger.register(cancelCmd, h.clock.Wall()); err != nil {
				t.Fatal(err)
			}
			cStatus, cBody := h.request(orderguard.DependentStopCancel, cancelCmd)
			cMuts := h.mutations()
			if cStatus != 200 || len(cMuts) != 1 || cMuts[0] != "DELETE /api/v1/conditional-orders/CO-1" {
				t.Fatalf("%s: toss/kr cancel must pass through HALT/lock once: status=%d muts=%v body=%s", mode, cStatus, cMuts, cBody)
			}
		})
	}
}

// WTS #16 x WTS #13-3: toss/us conditional-order broker stop registration and
// cancellation must pass through #16 reconcile pre-registration (as stop_new),
// HMAC authentication, and the independent-cancel-passes-during-HALT contract
// (including 204 cancel recording).
func TestTossUSStopRespectsReconcilePreRegistrationHMACAndHaltCancel(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	for _, mode := range []string{"baseline", "bad_hmac", "symbol_lock", "connection_halt", "key_permission"} {
		t.Run(mode, func(t *testing.T) {
			h, scopeStr, date := newTossUSStopHarness(t, regular, n6Calendar{})
			h.d.OrderReconcile = NewOrderReconcileService(h.d.DataRoot)
			if _, err := h.d.Toss.Account(context.Background(), "prod"); err != nil {
				t.Fatal(err)
			}
			ref := h.d.reconcileAccountRef("toss", "prod")
			dateCompact := strings.ReplaceAll(date, "-", "")

			preflightEvidence := stopPreflightEvidence{
				Proof: stopPreflight{
					Scope: scopeStr, TradingDate: dateCompact, Symbol: "AAPL",
					Side: "SELL", OrderType: "STOP", Complete: true, PossibleQty: 5,
					Stop: stopOrder{OrderNo: "CO-1", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500},
				},
				Query: stopEvidence{Scope: scopeStr, Complete: true},
			}
			evidenceRef, err := h.ledger.evidence(preflightEvidence)
			if err != nil {
				t.Fatal(err)
			}

			switch mode {
			case "symbol_lock":
				scope := "toss|prod|" + ref + "|us|AAPL"
				h.d.OrderReconcile.mu.Lock()
				h.d.OrderReconcile.locks[scope] = &ReconcileSymbolLock{ScopeKey: scope, Provider: "toss", Profile: "prod", AccountRef: ref, Market: "us", Symbol: "AAPL", Generation: 1, Locked: true}
				h.d.OrderReconcile.mu.Unlock()
			case "connection_halt":
				haltReconcileConnection(h.d.OrderReconcile, "toss", "prod")
			case "key_permission":
				if err := os.Chmod(filepath.Join(h.d.DataRoot, "order-reconcile-ops", "account-scope.key"), 0644); err != nil {
					t.Fatal(err)
				}
				h.d.OrderReconcile = NewOrderReconcileService(h.d.DataRoot)
				if h.d.OrderReconcile.Writable() {
					t.Fatal("0644 account-scope.key must make reconcile ledger unwritable")
				}
			}

			end := regular.Add(time.Minute).Unix()
			cmd := h.usInitialStop(scopeStr, date, "toss-us-stop-"+mode, end)

			if mode == "bad_hmac" {
				cmd.Endpoint = cmd.Purpose
				raw, _ := json.Marshal(cmd)
				req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+cmd.Endpoint, bytes.NewReader(raw))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-User-Id", "fixture")
				req.Header.Set("X-Trade-Mode", "prod")
				req.Header.Set("X-Execution-Broker", "toss")
				req.Header.Set("X-Execution-Profile", "prod")
				req.Header.Set(orderInputSignature, "0000bad-signature")
				res, err := h.app.Test(req, -1)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if muts := h.mutations(); res.StatusCode != 403 || !strings.Contains(string(body), "stop_input_auth_failed") || len(muts) != 0 {
					t.Fatalf("bad HMAC must be 403 with 0 mutations: status=%d muts=%v body=%s", res.StatusCode, muts, body)
				}
				return
			}

			status, body := h.request(orderguard.DecisionInput, cmd)
			muts := h.mutations()
			if mode == "baseline" {
				if status != 200 || len(muts) != 1 || muts[0] != "POST /api/v1/conditional-orders" {
					t.Fatalf("baseline toss/us stop: status=%d muts=%v body=%s", status, muts, body)
				}
				h.d.OrderReconcile.mu.Lock()
				var foundNew *ReconcileOperation
				for _, op := range h.d.OrderReconcile.ops {
					if op.Operation == reconcileOperationStopNew && op.Actor == "watch_bot" && op.Provider == "toss" && op.Market == "us" {
						foundNew = op
					}
				}
				h.d.OrderReconcile.mu.Unlock()
				if foundNew == nil || foundNew.C1Outcome != orderguard.ResponseAccepted || foundNew.BrokerOrderNo != "CO-1" {
					t.Fatalf("baseline toss/us stop was not pre-registered/accepted as stop_new with CO-1: %+v", foundNew)
				}
				cancelCmd := stopCommand{
					Scope: scopeStr, OperationID: "toss-us-cancel-baseline",
					Purpose: orderguard.DependentStopCancel, Symbol: "AAPL", TradingDate: dateCompact,
					Stop: &preflightEvidence.Proof.Stop, EvidenceRef: evidenceRef, InputEnd: &end,
				}
				if err := h.ledger.register(cancelCmd, h.clock.Wall()); err != nil {
					t.Fatal(err)
				}
				cStatus, cBody := h.request(orderguard.DependentStopCancel, cancelCmd)
				if cStatus != 200 {
					t.Fatalf("baseline toss/us cancel failed: status=%d body=%s", cStatus, cBody)
				}
				h.d.OrderReconcile.mu.Lock()
				var foundCancel *ReconcileOperation
				for _, op := range h.d.OrderReconcile.ops {
					if op.Operation == reconcileOperationCancel && op.Actor == "watch_bot" && op.Provider == "toss" && op.Market == "us" {
						foundCancel = op
					}
				}
				h.d.OrderReconcile.mu.Unlock()
				if foundCancel == nil || foundCancel.C1Outcome != orderguard.ResponseAccepted {
					t.Fatalf("baseline toss/us 204 cancel must record accepted (not unknown): %+v", foundCancel)
				}
				return
			}

			if len(muts) != 0 || !strings.Contains(body, `"sent":false`) {
				t.Fatalf("%s: toss/us stop new must be blocked with 0 mutations: status=%d muts=%v body=%s", mode, status, muts, body)
			}

			// Dependent stop cancel (DELETE /api/v1/conditional-orders/CO-1) MUST
			// still pass through during symbol lock, connection HALT, and 0644 key.
			cancelCmd := stopCommand{
				Scope: scopeStr, OperationID: "toss-us-cancel-" + mode,
				Purpose: orderguard.DependentStopCancel, Symbol: "AAPL", TradingDate: dateCompact,
				Stop: &preflightEvidence.Proof.Stop, EvidenceRef: evidenceRef, InputEnd: &end,
			}
			if err := h.ledger.register(cancelCmd, h.clock.Wall()); err != nil {
				t.Fatal(err)
			}
			cStatus, cBody := h.request(orderguard.DependentStopCancel, cancelCmd)
			cMuts := h.mutations()
			if cStatus != 200 || len(cMuts) != 1 || cMuts[0] != "DELETE /api/v1/conditional-orders/CO-1" {
				t.Fatalf("%s: toss/us cancel must pass through HALT/lock once: status=%d muts=%v body=%s", mode, cStatus, cMuts, cBody)
			}
		})
	}
}
