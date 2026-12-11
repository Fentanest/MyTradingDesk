package main

import (
	"bytes"
	"context"
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestN18LSSignedRPCToSolePhysicalEgressOnce(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "physical_once", true: "expiry_after_acquire"}[late], func(t *testing.T) { n18LSActualCase(t, late) })
	}
}
func TestN18LSUnknownResponseStaysUnknownInCoordinatorAndJournal(t *testing.T) {
	n18LSActualCase(t, false, true)
}
func n18LSActualCase(t *testing.T, late bool, unknownResponse ...bool) {
	unknown := len(unknownResponse) > 0 && unknownResponse[0]
	clock := &n18Clock{wall: time.Now().UTC()}
	var oauth, posts atomic.Int64
	e, _ := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			oauth.Add(1)
			_ = r.ParseForm()
			if r.PostForm.Get("appkey") != "test-app" {
				t.Error("N18 OAuth must use PROD")
			}
			w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
			return
		}
		if r.URL.Path != "/stock/order" {
			t.Error(r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("N18 Authorization mismatch")
		}
		posts.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if !bytes.Contains(raw, []byte("fixture-password")) {
			t.Error("LS password not bound")
		}
		if unknown {
			w.Write([]byte(`{"rsp_cd":"00000"}`))
			return
		}
		w.Write([]byte(`{"rsp_cd":"00000","rsp_msg":"fixture-password","CSPAT00601OutBlock2":{"OrdNo":123}}`))
	}, func(event map[string]any) error {
		if late && event["kind"] == "send_started" && event["tr"] == "CSPAT00601" {
			clock.mu.Lock()
			clock.wall = clock.wall.Add(61 * time.Second)
			clock.mono += 61 * time.Second
			clock.mu.Unlock()
		}
		return nil
	})
	store, err := orderguard.NewEvidenceStore(filepath.Join(t.TempDir(), "evidence"), clock)
	if err != nil {
		t.Fatal(err)
	}
	e.orderGuard.Clock = clock
	e.n18Book = orderguard.NewPreparedBook(store)
	key := bytes.Repeat([]byte("k"), 64)
	e.authSecrets = map[string][]byte{"api-gateway": key}
	issuer, err := orderguard.NewIssuer(orderguard.DefaultPolicy(), clock)
	if err != nil {
		t.Fatal(err)
	}
	issuerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if !orderguard.Verify(key, "consume", raw, r.Header.Get("X-N18-Signature")) {
			w.WriteHeader(403)
			return
		}
		var q orderguard.Claim
		err := orderguard.StrictDecode(raw, &q)
		if err == nil {
			err = issuer.Consume(q)
		}
		payload, sig := orderguard.RPCResponse(key, "consume", raw, map[string]bool{"consumed": err == nil}, err)
		w.Header().Set("X-N18-Signature", sig)
		w.Write(payload)
	}))
	defer issuerServer.Close()
	t.Setenv("N18_ISSUER_URL", issuerServer.URL)
	mux := http.NewServeMux()
	e.registerN18(mux)
	receiver := httptest.NewServer(mux)
	defer receiver.Close()
	draft := orderguard.Draft{Provider: "ls", Profile: "prod", Venue: "KRX", Phase: "after", Symbol: "005930", Side: "BUY", Operation: orderguard.New, Quantity: 1, Price: 70000, OrderType: "00"}
	body, _ := json.Marshal(map[string]any{"CSPAT00601InBlock1": map[string]any{"AcntNo": "fixture-account", "InptPwd": "fixture-password", "IsuNo": "A005930", "OrdQty": 1, "OrdPrc": 70000, "BnsTpCode": "2", "OrdprcPtnCode": "00", "MgntrnCode": "000", "LoanDt": "", "OrdCndiTpCode": "0", "MbrNo": "KRX"}})
	preparation := orderguard.LSPreparation{Draft: draft, TR: "CSPAT00601", Body: body, ExecutionWindow: &ExecutionWindow{StartUTC: clock.Wall().Add(-time.Hour).Unix(), EndUTC: clock.Wall().Add(time.Hour).Unix()}}
	var prepared orderguard.Prepared
	if err = orderguard.CallRPC(context.Background(), receiver.Client(), receiver.URL, "prepare", bytes.Repeat([]byte("x"), 64), preparation, &prepared); err == nil || oauth.Load() != 0 {
		t.Fatal("unsigned/wrong signer prepared")
	}
	if err = orderguard.CallRPC(context.Background(), receiver.Client(), receiver.URL, "prepare", key, preparation, &prepared); err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 0 {
		t.Fatal("prepare sent")
	}
	command, err := issuer.Prepare(prepared.Command)
	if err != nil {
		t.Fatal(err)
	}
	if err = issuer.Arm(orderguard.ClaimFor(command)); err != nil {
		t.Fatal(err)
	}
	submission := orderguard.Submission{Handle: prepared.Handle, Command: command}
	var wg sync.WaitGroup
	var winners atomic.Int64
	for n := 0; n < 16; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var result orderguard.Result
			if err := orderguard.CallRPC(context.Background(), receiver.Client(), receiver.URL, "submit", key, submission, &result); err == nil {
				winners.Add(1)
				raw, _ := json.Marshal(result)
				wantOutcome := "observed"
				if unknown {
					wantOutcome = "outcome_unknown"
				}
				if (!late && (!result.Sent || result.Outcome != wantOutcome)) || (late && (result.Sent || result.Outcome != "not_sent")) || bytes.Contains(raw, []byte("fixture-password")) {
					t.Errorf("result metadata %s", raw)
				}
			}
		}()
	}
	wg.Wait()
	if late {
		if posts.Load() != 0 || winners.Load() != 1 || !store.Available() {
			t.Fatalf("late posts=%d winners=%d available=%v", posts.Load(), winners.Load(), store.Available())
		}
		return
	}
	if posts.Load() != 1 || winners.Load() != 1 {
		t.Fatalf("posts=%d winners=%d", posts.Load(), winners.Load())
	}
	if unknown {
		// D2: complete evidence + outcome_unknown locks only this symbol scope;
		// the connection stays available and other symbols/cancels are allowed.
		if !store.Available() {
			t.Fatal("complete-evidence unknown must not HALT the connection (D2)")
		}
		if !store.SymbolLocked(command) {
			t.Fatal("unknown physical response did not lock its symbol scope")
		}
		other := command
		other.Symbol = "000660"
		if store.SymbolLocked(other) {
			t.Fatal("other symbol must not be locked")
		}
		e.coordinator.mu.RLock()
		unknownReports := e.coordinator.results[rateKey(e.pool.key.ID, "CSPAT00601")+"|outcome_unknown"]
		rejectedReports := e.coordinator.results[rateKey(e.pool.key.ID, "CSPAT00601")+"|broker_rejected"]
		e.coordinator.mu.RUnlock()
		if unknownReports != 1 || rejectedReports != 0 {
			t.Fatalf("supervised report unknown=%d rejected=%d", unknownReports, rejectedReports)
		}
		for _, path := range []string{e.orderJournal.path, e.coordinator.ledger} {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, line := range bytes.Split(raw, []byte("\n")) {
				var event struct {
					Kind      string                `json:"kind"`
					RequestID string                `json:"request_id"`
					Response  *orderJournalResponse `json:"response"`
				}
				if json.Unmarshal(line, &event) != nil || event.Kind != "send_terminal" || event.RequestID != command.ID {
					continue
				}
				count++
				if event.Response == nil || event.Response.Result != "outcome_unknown" || !event.Response.OutcomeUnknown || event.Response.Decision == nil || event.Response.Decision.Outcome != orderguard.ResponseUnknown {
					t.Fatalf("unknown terminal altered in %s: %s", filepath.Base(path), line)
				}
			}
			if count != 1 {
				t.Fatalf("%s terminal count=%d", filepath.Base(path), count)
			}
		}
		t.Log("physical POST=1; RPC outcome_unknown; report+both terminals outcome_unknown/U=true/Decision unknown; supervisor HALT")
	}
	t.Logf("GW-signed prepare/submit -> LC Acquire+journal -> online issuer consume -> physical POST=%d; OAuth=%d; 16 callers", posts.Load(), oauth.Load())
}
