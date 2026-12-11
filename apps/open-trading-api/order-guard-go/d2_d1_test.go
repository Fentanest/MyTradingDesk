package orderguard

// D2/D1 contract: a complete private outcome_unknown record locks only its own
// symbol; damaged evidence halts the connection; resume is explicit and
// generation-guarded.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func craftCommand(t *testing.T, store *EvidenceStore, clock Clock, symbol string, op Operation) (Command, []byte, []byte) {
	t.Helper()
	c := Command{
		Provider: "ls", Profile: "prod", Account: "fixture-account", Market: Domestic,
		Venue: "KRX", Phase: "after", Symbol: symbol, Side: "BUY", Operation: op,
		Quantity: "1", Price: "70000", OrderType: "00", Path: "/stock/order", TR: "CSPAT00601",
		Egress: "ls-coordinator", EgressBoot: store.Boot(), IssuerBoot: "fixture-issuer",
		PolicyRevision: "fixture-revision", ExpiresAt: clock.Wall().Add(30 * time.Second),
		NamedExemption: "n18_supervised_legacy_phase_only",
	}
	if op == Revise || op == Cancel {
		c.OriginalOrder = "123"
	}
	id, err := ID()
	if err != nil {
		t.Fatal(err)
	}
	c.ID = id
	body, credential := []byte(`{"fixture":true}`), []byte(`{"binding":true}`)
	c.BodyDigest, c.CredentialDigest = Digest(body), Digest(credential)
	return c, body, credential
}

func TestD2CompleteUnknownLocksOnlyItsSymbol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rsp_cd":"00000"}`)) // no order number -> outcome_unknown
	}))
	defer server.Close()
	book, issuer, submission, clock := preparedFixture(t, server.URL)
	attempt, request, err := book.Claim(context.Background(), submission)
	if err != nil {
		t.Fatal(err)
	}
	result, err := attempt.Send(server.Client(), request, issuer.Consume)
	if err != nil || result.Outcome != "outcome_unknown" || !result.EvidencePersisted {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if !book.store.Available() {
		t.Fatal("D2 complete unknown halted the connection")
	}
	if !book.store.SymbolLocked(submission.Command) {
		t.Fatal("D2 complete unknown did not lock its symbol")
	}
	other, body, credential := craftCommand(t, book.store, clock, "000660", New)
	if book.store.SymbolLocked(other) {
		t.Fatal("other symbol inherited the lock")
	}
	if _, err := book.store.Prepare(other, body, credential); err != nil {
		t.Fatalf("other symbol prepare was blocked: %v", err)
	}
	// Same symbol cannot open a new order.
	same, body, credential := craftCommand(t, book.store, clock, "005930", New)
	if _, err := book.store.Prepare(same, body, credential); err == nil || err.Error() != "n18_symbol_reconcile_locked" {
		t.Fatalf("locked symbol accepted a new order: %v", err)
	}
	// Independent cancel on the locked symbol remains allowed.
	cancel, body, credential := craftCommand(t, book.store, clock, "005930", Cancel)
	if _, err := book.store.Prepare(cancel, body, credential); err != nil {
		t.Fatalf("independent cancel was blocked by a symbol lock: %v", err)
	}
	restarted, err := NewEvidenceStore(book.store.root, clock)
	if err != nil || !restarted.Available() || !restarted.SymbolLocked(submission.Command) {
		t.Fatalf("symbol lock did not survive restart: %v", err)
	}
}

func TestD2DamagedEvidenceStillHaltsConnection(t *testing.T) {
	for _, mutation := range []string{"missing_response", "changed_response", "missing_result", "incomplete_dir"} {
		t.Run(mutation, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`{"rsp_cd":"00000"}`))
			}))
			defer server.Close()
			book, issuer, submission, clock := preparedFixture(t, server.URL)
			attempt, request, err := book.Claim(context.Background(), submission)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = attempt.Send(server.Client(), request, issuer.Consume); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(book.store.root, submission.Command.ID)
			switch mutation {
			case "missing_response":
				err = os.Remove(filepath.Join(dir, "response.private.bin"))
			case "changed_response":
				err = os.WriteFile(filepath.Join(dir, "response.private.bin"), []byte("corrupt"), 0600)
			case "missing_result":
				err = os.Remove(filepath.Join(dir, "result.json"))
			case "incomplete_dir":
				if err = os.RemoveAll(dir); err == nil {
					err = privateDir(dir)
				}
				if err == nil {
					err = exclusiveFile(filepath.Join(dir, "attempt.json"), []byte(`{}`))
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			restarted, err := NewEvidenceStore(book.store.root, clock)
			if err != nil || restarted.Available() {
				t.Fatalf("damaged evidence %s did not halt: available=%v err=%v", mutation, restarted != nil && restarted.Available(), err)
			}
		})
	}
}

func TestD1ResumeIsExplicitAndGenerationGuarded(t *testing.T) {
	store, err := NewEvidenceStore(filepath.Join(t.TempDir(), "evidence"), nil)
	if err != nil {
		t.Fatal(err)
	}
	clock := store.clock
	command, _, _ := craftCommand(t, store, clock, "005930", New)
	if err := store.LockSymbol(command, "주문 결과 미확인"); err != nil {
		t.Fatal(err)
	}
	scope := commandScope(command).ScopeKey
	status := store.Status()
	if len(status.SymbolLocks) != 1 || status.SymbolLocks[0].Locked != true {
		t.Fatalf("status=%+v", status)
	}
	generation := status.SymbolLocks[0].Generation
	if err := store.ResumeSymbolLock(scope, generation+1); err == nil {
		t.Fatal("stale generation resumed a lock")
	}
	// A concurrent new unknown increments the generation and defeats the stale
	// operator request.
	if err := store.ResumeSymbolLock(scope, generation); err != nil {
		t.Fatal(err)
	}
	if store.SymbolLocked(command) {
		t.Fatal("resume did not release the symbol")
	}
	if err := store.ResumeSymbolLock(scope, generation); err == nil {
		t.Fatal("removed lock was resumable again")
	}
}

func TestD1ResumeSystemHaltRequiresIntegrityAndAudits(t *testing.T) {
	root := filepath.Join(t.TempDir(), "evidence")
	store, err := NewEvidenceStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	store.halt()
	if store.Available() {
		t.Fatal("halt did not take effect")
	}
	status := store.Status()
	if err := store.ResumeSystemHalt(status.Generation + 1); err == nil {
		t.Fatal("stale halt generation resumed")
	}
	if err := store.ResumeSystemHalt(status.Generation); err != nil {
		t.Fatal(err)
	}
	if !store.Available() {
		t.Fatal("resume did not clear the halt")
	}
	if _, err := os.Stat(filepath.Join(root, "HALTED")); !os.IsNotExist(err) {
		t.Fatal("HALTED marker survived resume")
	}
	raw, err := os.ReadFile(filepath.Join(root, "recovery.log.jsonl"))
	if err != nil || !json.Valid(firstJSONLine(raw)) {
		t.Fatalf("recovery audit missing: %v", err)
	}
	restarted, err := NewEvidenceStore(root, nil)
	if err != nil || !restarted.Available() {
		t.Fatalf("resumed store must stay available across restart (metadata files intact): available=%v err=%v", restarted != nil && restarted.Available(), err)
	}

	// Damaged artifacts forbid a system-halt resume.
	broken := filepath.Join(t.TempDir(), "evidence")
	store2, err := NewEvidenceStore(broken, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(broken, "fixture")
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := exclusiveFile(filepath.Join(dir, "attempt.json"), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	store2.halt()
	if err := store2.ResumeSystemHalt(store2.Status().Generation); err == nil {
		t.Fatal("resume ignored damaged evidence")
	}
	if store2.Available() {
		t.Fatal("failed resume cleared the halt")
	}

	// Foreign file or symlink under evidence root also blocks system-halt resume.
	foreign := filepath.Join(t.TempDir(), "evidence")
	store3, err := NewEvidenceStore(foreign, nil)
	if err != nil {
		t.Fatal(err)
	}
	store3.halt()
	if err := os.WriteFile(filepath.Join(foreign, ".tmp-stray"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store3.ResumeSystemHalt(store3.Status().Generation); err == nil {
		t.Fatal("resume ignored foreign file under evidence root")
	}
}

func firstJSONLine(raw []byte) []byte {
	for i, b := range raw {
		if b == '\n' {
			return raw[:i]
		}
	}
	return raw
}
