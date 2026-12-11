package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/gofiber/fiber/v2"
)

const stopScopeFixture = `["fixture","job","kis","prod","12345678","005930","20261006"]`

func preserveStopFixture(t *testing.T, contract reconcile.Contract, profile, raw string) reconcile.Page {
	t.Helper()
	page, err := reconcile.PreservePage(contract, profile, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestStopQueryProvesLegacyExchangeFromNativePage(t *testing.T) {
	scope, err := parseStopScope(stopScopeFixture)
	if err != nil {
		t.Fatal(err)
	}
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	page := preserveStopFixture(t, contract, "kis_kr_possible", `{"output":[{"odno":"0000011","pdno":"005930","sll_buy_dvsn_cd":"01",
		"ord_dvsn_cd":"22","ord_qty":"10","psbl_qty":"7","ord_unpr":"92","stpm_cndt_pric":"93",
		"ord_gno_brno":"06010","excg_dvsn_cd":"01","excg_id_dvsn_cd":"KRX","excg_id_dvsn_name":"한국거래소"}]}`)
	evidence := stopEvidence{Scope: stopScopeFixture, Complete: true, Pages: []reconcile.Page{page}}
	proof, err := proveStopPreflight(scope, evidence, "0000011", "", "")
	if err != nil || proof.Stop.Venue != "KRX" || proof.Stop.OrganizationNo != "06010" ||
		proof.Stop.Ordered != 10 || proof.PossibleQty != 7 ||
		proof.Stop.TriggerPrice != 93 || proof.Stop.LimitPrice != 92 {
		t.Fatalf("legacy stop identity and prices: %+v %v", proof, err)
	}
	page.Rows[0]["exchange_division"] = json.RawMessage(`"55"`)
	if _, err := proveStopPreflight(scope, evidence, "0000011", "", ""); err == nil {
		t.Fatal("US listing division accepted as a KRX order")
	}
	page.Rows[0]["exchange_division"] = json.RawMessage(`"01"`)
	page.Rows[0]["exchange_name"] = json.RawMessage(`"NXT"`)
	if _, err := proveStopPreflight(scope, evidence, "0000011", "", ""); err == nil {
		t.Fatal("contradictory native exchange fields authorized cancellation")
	}
}

func TestStopHistoryRequiresExplicitCancelledQuantityAndRealAmount(t *testing.T) {
	scope, _ := parseStopScope(stopScopeFixture)
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	original := stopOrder{OrderNo: "0000011", OrganizationNo: "06010", Venue: "KRX",
		ExchangeDivision: "01", Ordered: 10, TriggerPrice: 93, LimitPrice: 92}
	rec := stopRecord{Command: stopCommand{Scope: stopScopeFixture, OperationID: "cancel",
		Purpose: orderguard.DependentStopCancel, Stop: &original}}
	ack := &stopOwnerAck{OrderNo: original.OrderNo, CumulativeCursor: 3, CumulativeAmount: 300, OwnerAccountingRevision: 7}
	want := uint64(7)
	ack.CancelledQuantity = &want
	page := preserveStopFixture(t, contract, "kis_kr_history", `{"output1":[{"odno":"0000011","ord_dt":"20261006","pdno":"005930",
		"sll_buy_dvsn_cd":"01","ord_dvsn_cd":"22","ord_qty":"10","tot_ccld_qty":"3","tot_ccld_amt":"300","rmn_qty":"0",
		"cncl_cfrm_qty":"7","cncl_yn":"Y","ord_orgno":"06010","excg_dvsn_cd":"01","excg_id_dvsn_Cd":"KRX"}]}`)
	evidence := stopEvidence{Scope: stopScopeFixture, Complete: false, QueryVenue: "KRX"}
	if obs := assembleStopObservation(contract, scope, rec, evidence); obs.Decision.Status == "confirmed" {
		t.Fatal("ack alone reconciled")
	}
	evidence.Complete, evidence.Pages = true, []reconcile.Page{page}
	observe := func() stopObservation {
		obs := assembleStopObservation(contract, scope, rec, evidence)
		obs.Revision = 7
		return obs
	}
	obs := observe()
	if !stopObservationMatches(&obs, ack) {
		t.Fatalf("exact native quantities and amount did not reconcile: %+v", obs)
	}
	for _, field := range []string{"cancelled_qty", "filled_qty", "cumulative_filled_amount"} {
		prior := page.Rows[0][field]
		page.Rows[0][field] = json.RawMessage("null")
		obs := observe()
		if stopObservationMatches(&obs, ack) {
			t.Fatalf("null %s released the order branch", field)
		}
		page.Rows[0][field] = prior
	}
}

func TestStopRegisterRestorePermitSingleUse(t *testing.T) {
	ledger := stopLedgerAt(t.TempDir())
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	quantity := uint64(7)
	filled := uint64(3)
	amount := uint64(300)
	ordered := stopOrder{OrderNo: "0000011", Venue: "KRX", Ordered: 10, TriggerPrice: 93, LimitPrice: 92}
	observation := stopObservation{
		Input: reconcile.Input{OperationID: "cancel"}, Decision: reconcile.Decision{Status: "confirmed"},
		OrderNo: ordered.OrderNo, ChildrenComplete: true, FilledQty: &filled, CancelledQty: &quantity,
		CumulativeAmount: &amount, Revision: 1,
	}
	var err error
	observation.EvidenceRef, err = ledger.evidence(stopHistoryEvidence{
		Query: stopEvidence{Scope: stopScopeFixture}, Observation: observation,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel := stopRecord{Command: stopCommand{Scope: stopScopeFixture, OperationID: "cancel",
		Purpose: orderguard.DependentStopCancel, Stop: &ordered}, ExitOperation: "sell", Observation: &observation}
	exit := stopRecord{Command: stopCommand{Scope: stopScopeFixture, OperationID: "sell", OwnerAck: &stopOwnerAck{
		OrderNo: ordered.OrderNo, CancelledQuantity: &quantity, CumulativeCursor: filled,
		CumulativeAmount: amount, OwnerAccountingRevision: 1,
	}}, Receipt: json.RawMessage(`{"sent":false,"blocked":true,"phase":"admission_rejected","code":"order_input_expired"}`)}
	for _, fixture := range []stopRecord{cancel, exit} {
		if err := ledger.write(fixture); err != nil {
			t.Fatal(err)
		}
	}
	makeCommand := func(id string) stopCommand {
		return stopCommand{OperationID: id, Purpose: orderguard.StopRestore, Scope: stopScopeFixture,
			Symbol: "005930", TradingDate: "20261006", OwnerRevision: 1, EvidenceRef: observation.EvidenceRef,
			Venue: "KRX", TriggerPrice: 93, LimitPrice: 92, Quantity: 7,
			Permit: &stopPermit{CancelOperationID: "cancel", ResolvedObservationRevision: 1}}
	}
	changed := makeCommand("changed-price")
	changed.LimitPrice++
	if err := ledger.register(changed, now); err == nil {
		t.Fatal("different limit price admitted")
	}
	var accepted atomic.Int32
	var group sync.WaitGroup
	for _, id := range []string{"first", "same-permit-new-id"} {
		group.Add(1)
		go func(id string) {
			defer group.Done()
			if ledger.register(makeCommand(id), now) == nil {
				accepted.Add(1)
			}
		}(id)
	}
	group.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("the same durable permit released %d registrations", accepted.Load())
	}
	reopened := stopLedger{root: ledger.root}
	if reopened.register(makeCommand("after-restart"), now) == nil {
		t.Fatal("restart repeated the consumed permit")
	}
}

// This child exposes the production signed routes and file-backed ledger to
// the Rust stop-wire test. Only the already-reconciled broker facts are seeded.
func TestKisStopEgressServer(t *testing.T) {
	root := os.Getenv("WTS_KIS_STOP_FIXTURE_ROOT")
	if root == "" {
		t.Skip("Rust KIS stop-wire fixture initializes this child")
	}
	key, err := os.ReadFile(filepath.Join(root, "fixture-key"))
	if err != nil || len(key) != 64 {
		t.Fatalf("fixture key unavailable: %v", err)
	}
	goRoot := filepath.Join(root, "gateway")
	ledger := stopLedgerAt(goRoot)
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	commands := make(map[string]stopCommand)
	for _, id := range []string{"restore", "storage-failure", "receipt-failure", "unknown-receipt-failure", "invalid-wire", "invalid-kind", "cancel"} {
		stop := stopOrder{OrderNo: "0000011", OrganizationNo: "06010", Venue: "KRX",
			ExchangeDivision: "02", Ordered: 10, TriggerPrice: 93, LimitPrice: 92}
		if id == "invalid-wire" {
			stop.Venue = "NXT"
		}
		cancelID := "cancel-" + id
		if id == "cancel" {
			preflight := stopPreflight{Scope: stopScopeFixture, Complete: true, PossibleQty: 5, Stop: stop}
			ref, err := ledger.evidence(stopPreflightEvidence{preflight, stopEvidence{Scope: stopScopeFixture, Complete: true}})
			if err != nil {
				t.Fatal(err)
			}
			until := now.Unix() + 60
			cmd := stopCommand{OperationID: cancelID, Scope: stopScopeFixture, Symbol: "005930",
				TradingDate: "20261006", Purpose: orderguard.DependentStopCancel, InputEnd: &until, Stop: &stop, EvidenceRef: ref}
			if err := ledger.register(cmd, now); err != nil {
				t.Fatal(err)
			}
			commands[id] = cmd
			continue
		}
		qty, filled, amount := uint64(5), uint64(5), uint64(504)
		observation := stopObservation{Input: reconcile.Input{OperationID: cancelID},
			Decision: reconcile.Decision{Status: "confirmed"}, OrderNo: stop.OrderNo,
			ChildrenComplete: true, FilledQty: &filled, CancelledQty: &qty, CumulativeAmount: &amount, Revision: 1}
		ref, err := ledger.evidence(stopHistoryEvidence{stopEvidence{Scope: stopScopeFixture}, observation})
		if err != nil {
			t.Fatal(err)
		}
		observation.EvidenceRef = ref
		exitID := "sell-" + id
		if err := ledger.write(stopRecord{Command: stopCommand{Scope: stopScopeFixture, OperationID: cancelID,
			Purpose: orderguard.DependentStopCancel, Stop: &stop}, ExitOperation: exitID, Observation: &observation}); err != nil {
			t.Fatal(err)
		}
		if err := ledger.write(stopRecord{Command: stopCommand{Scope: stopScopeFixture, OperationID: exitID,
			OwnerAck: &stopOwnerAck{OrderNo: stop.OrderNo, CancelledQuantity: &qty,
				CumulativeCursor: filled, CumulativeAmount: amount, OwnerAccountingRevision: 1}},
			Receipt: json.RawMessage(`{"sent":false,"blocked":true,"code":"order_input_expired"}`)}); err != nil {
			t.Fatal(err)
		}
		cmd := stopCommand{OperationID: id, Purpose: orderguard.StopRestore, Scope: stopScopeFixture,
			Symbol: "005930", TradingDate: "20261006", OwnerRevision: 1, EvidenceRef: ref,
			Venue: stop.Venue, TriggerPrice: stop.TriggerPrice, LimitPrice: stop.LimitPrice, Quantity: qty,
			Permit: &stopPermit{CancelOperationID: cancelID, ResolvedObservationRevision: 1}}
		if err := ledger.register(cmd, now); err != nil {
			t.Fatal(err)
		}
		if id == "invalid-kind" {
			// Inject a mislabeled already-registered command to reach the
			// independent Rust final-wire safeguard. Normal registration
			// itself rejects a restore with these order fields.
			cmd.TriggerPrice, cmd.OrderDivision = 0, "00"
			if err := ledger.write(stopRecord{Command: cmd}); err != nil {
				t.Fatal(err)
			}
		}
		commands[id] = cmd
	}
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	RegisterOrderInputInternal(app, &Deps{DataRoot: goRoot, FillStream: &FillStreamControl{key: key},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ready, err := json.Marshal(map[string]any{"address": listener.Addr().String(), "commands": commands})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "gateway-ready.tmp"), ready, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "gateway-ready.tmp"), filepath.Join(root, "gateway-ready.json")); err != nil {
		t.Fatal(err)
	}
	if err := app.Listener(listener); err != nil {
		t.Fatal(err)
	}
}

func TestStopReceiptRejectsCoreNoSendAfterKiwoomAttempt(t *testing.T) {
	root := t.TempDir()
	ledger := stopLedgerAt(root)
	key := bytes.Repeat([]byte("k"), 64)
	scope := `["fixture","job","kiwoom","prod","1234567890","005930","20261006"]`
	app := fiber.New()
	RegisterOrderInputInternal(app, &Deps{DataRoot: root, FillStream: &FillStreamControl{key: key}})
	jsonReceipt := json.RawMessage(`{"sent":false,"blocked":true,"code":"stale_candles","phase":"admission_rejected"}`)
	send := func(t *testing.T, id string, receipt json.RawMessage, want int) {
		t.Helper()
		raw, err := json.Marshal(stopCommand{Endpoint: "receipt", Scope: scope, OperationID: id,
			Receipt: receipt})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/internal/watch-bot/stop/receipt", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Id", "fixture")
		req.Header.Set("X-Trade-Mode", "prod")
		req.Header.Set("X-Execution-Broker", "kiwoom")
		req.Header.Set("X-Execution-Profile", "prod")
		req.Header.Set(orderInputSignature, orderguard.Sign(key, orderInputPurpose, raw))
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s: HTTP %d, want %d: %s", id, res.StatusCode, want, body)
		}
	}
	for _, attempted := range []bool{false, true} {
		id := "unattempted"
		want := 200
		if attempted {
			id, want = "attempted", 409
		}
		if err := ledger.write(stopRecord{Command: stopCommand{Scope: scope, OperationID: id},
			Attempted: attempted}); err != nil {
			t.Fatal(err)
		}
		send(t, id, jsonReceipt, want)
		record, err := ledger.read(id)
		if err != nil || (len(record.Receipt) == 0) != attempted {
			t.Fatalf("attempted=%t: unexpected persisted receipt: %s (%v)", attempted, record.Receipt, err)
		}
	}
	t.Run("exact replay after attempted egress", func(t *testing.T) {
		const id = "recorded-by-gateway"
		if err := ledger.write(stopRecord{Command: stopCommand{Scope: scope, OperationID: id},
			Attempted: true, Receipt: jsonReceipt}); err != nil {
			t.Fatal(err)
		}
		send(t, id, jsonReceipt, 200)
		changed := json.RawMessage(`{"sent":false,"blocked":true,"code":"stale_candles","phase":"admission_rejected","message":"changed"}`)
		send(t, id, changed, 409)
		record, err := ledger.read(id)
		if err != nil || !record.Attempted || !bytes.Equal(record.Receipt, jsonReceipt) {
			t.Fatalf("replay changed the stored receipt: %s (%v)", record.Receipt, err)
		}
	})
}
