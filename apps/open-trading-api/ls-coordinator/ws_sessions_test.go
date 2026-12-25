package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

func TestWSSessionsKeepOneDurableLimitAcrossOwnersAndBoots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	c := NewCoordinator(path, nil)
	r, err := newWSSessions(c, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	boot := map[string]string{"ls-market-feed": strings.Repeat("a", 32), "core-engine": strings.Repeat("b", 32)}
	call := func(action, caller, slot string, rev uint64, closed bool) wsSessionRequest {
		return wsSessionRequest{SchemaVersion: 1, Action: action, Caller: caller, BootID: boot[caller], Slot: slot, Revision: rev, CloseCompleted: closed}
	}
	apply := func(q wsSessionRequest, want int, success bool) {
		t.Helper()
		v, e := r.Apply(q)
		if (e == nil) != success || v.Occupied != want {
			t.Fatalf("%s %s/%s rev%d: count=%d err=%v", q.Action, q.Caller, q.Slot, q.Revision, v.Occupied, e)
		}
	}
	apply(call("start", "ls-market-feed", "", 0, false), 0, true)
	apply(call("reserve", "ls-market-feed", "0", 1, false), 0, false) // Core boot is still unconfirmed.
	apply(call("start", "core-engine", "", 0, false), 0, true)
	apply(call("reserve", "ls-market-feed", "0", 1, false), 1, true)
	// Spare capacity cannot replace the live revision of the same slot.
	rejected, err := r.Apply(call("reserve", "ls-market-feed", "0", 2, false))
	if err == nil || err.Error() != "socket_close_unconfirmed" || rejected.Occupied != 1 || len(rejected.Slots) != 1 {
		t.Fatalf("new revision before close: view=%+v err=%v", rejected, err)
	}
	if slot := rejected.Slots[0]; slot.Caller != "ls-market-feed" || slot.Slot != "0" || slot.Revision != 1 || slot.State != "reserved" {
		t.Fatalf("live revision changed: %+v", slot)
	}
	apply(call("reserve", "core-engine", "fills", 1, false), 2, true)
	apply(call("reserve", "ls-market-feed", "1", 2, false), 3, true)
	apply(call("reserve", "ls-market-feed", "1", 2, false), 3, true) // Lost reply: no fourth grant.
	apply(call("reserve", "ls-market-feed", "2", 3, false), 3, false)
	r.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
	if v := r.Snapshot(); v.Occupied != 3 || !v.Complete {
		t.Fatal("time released a reservation", v)
	}
	apply(call("release", "ls-market-feed", "0", 1, false), 3, false)
	apply(call("release", "ls-market-feed", "0", 1, true), 2, true)
	apply(call("release", "ls-market-feed", "0", 1, true), 2, true)
	apply(call("reserve", "ls-market-feed", "0", 1, false), 2, false)
	apply(call("reserve", "ls-market-feed", "0", 4, false), 3, true)
	apply(call("release", "ls-market-feed", "0", 1, true), 3, false)
	previous := boot["core-engine"]
	boot["core-engine"] = strings.Repeat("c", 32)
	q := call("start", "core-engine", "", 0, false)
	apply(q, 3, false)
	q.PreviousBootID = previous
	apply(q, 2, true)
	old := call("release", "core-engine", "fills", 1, true)
	old.BootID = previous
	apply(old, 2, false)
	apply(call("reserve", "core-engine", "fills", 1, false), 3, true)
	// A delayed startup acknowledgement for this same boot never clears its slot.
	apply(q, 3, true)
	// A close can arrive before a delayed reserve request; it fences that revision.
	apply(call("release", "ls-market-feed", "1", 2, true), 2, true)
	apply(call("release", "ls-market-feed", "2", 8, true), 2, true)
	apply(call("reserve", "ls-market-feed", "2", 8, false), 2, false)
	apply(call("reserve", "ls-market-feed", "2", 9, false), 3, true)
	c.ledgerMu.Lock()
	_, retained := c.durableStates["ws_session_state|fixture|"]
	c.ledgerMu.Unlock()
	if !retained {
		t.Fatal("reservation snapshot not retained across ledger rotation")
	}
	c.Close()
	c2 := NewCoordinator(path, nil)
	defer c2.Close()
	restored, e := newWSSessions(c2, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	if v := restored.Snapshot(); v.Occupied != 3 || len(v.Slots) != 4 || v.Owners["core-engine"] != boot["core-engine"] {
		t.Fatal("restart lost reservation facts", v)
	}
	c2.appendFailure = func(row map[string]any) error {
		if row["kind"] == "ws_session_state" {
			return errors.New("fixture persist failure")
		}
		return nil
	}
	view, e := restored.Apply(call("release", "ls-market-feed", "0", 4, true))
	if e == nil || view.Occupied != 3 {
		t.Fatal("failed durable release freed a slot", view, e)
	}
}

func TestWSSessionHTTPAuthenticatesOwnerAndRejectsLegacyTokenRequests(t *testing.T) {
	e, calls := n9PeerEgress(t, n9Token)
	e.authSecrets["ls-market-feed"] = []byte(strings.Repeat("a", 32))
	e.authSecrets["core-engine"] = []byte(strings.Repeat("b", 32))
	if e.wsSessions == nil {
		var err error
		e.wsSessions, err = newWSSessions(e.coordinator, keyFingerprint(e.appKey))
		if err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	e.registerWSSessions(mux)
	mux.HandleFunc("POST /v2/ws-token", e.serveWSToken)
	app := httperr.StandardizeHTTPErrors(mux)
	send := func(path string, body any, signer string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		mac := hmac.New(sha256.New, e.authSecrets[signer])
		mac.Write(raw)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("X-LS-Signature", hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}
	feedBoot, coreBoot := strings.Repeat("a", 32), strings.Repeat("b", 32)
	q := wsSessionRequest{SchemaVersion: 1, Caller: "ls-market-feed", BootID: feedBoot, Action: "start"}
	if w := send("/v2/ws-sessions", q, "core-engine"); w.Code != 403 || len(e.wsSessionSnapshot().Owners) != 0 {
		t.Fatal("another principal registered an owner", w.Code, w.Body.String())
	}
	if w := send("/v2/ws-sessions", q, "ls-market-feed"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	q.Action = "reserve"
	q.Slot = "0"
	q.Revision = 1
	if w := send("/v2/ws-sessions", q, "ls-market-feed"); w.Code != 503 || e.wsSessionSnapshot().Occupied != 0 {
		t.Fatal("unknown core boot permitted a reservation", w.Code, w.Body.String())
	}
	if w := send("/v2/ws-sessions", wsSessionRequest{SchemaVersion: 1, Caller: "core-engine", BootID: coreBoot, Action: "start"}, "core-engine"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := send("/v2/ws-sessions", q, "ls-market-feed"); w.Code != 200 || e.wsSessionSnapshot().Occupied != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	q.Action = "release"
	q.CloseCompleted = true
	if w := send("/v2/ws-sessions", q, "core-engine"); w.Code != 403 || e.wsSessionSnapshot().Occupied != 1 {
		t.Fatal("another principal returned a socket", w.Code, w.Body.String())
	}
	if w := send("/v2/ws-token", map[string]any{"caller": "ls-market-feed", "profile": "prod"}, "ls-market-feed"); w.Code != 409 || calls.Load() != 0 {
		t.Fatal("legacy token request reached broker", w.Code, calls.Load())
	}
	if w := send("/v2/ws-sessions", q, "ls-market-feed"); w.Code != 200 || e.wsSessionSnapshot().Occupied != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestManualOwnersShareCapacityAndReplaceOnlyTheirPreviousBoot(t *testing.T) {
	c := NewCoordinator(filepath.Join(t.TempDir(), "ledger.jsonl"), nil)
	defer c.Close()
	r, err := newWSSessions(c, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	call := func(caller, boot, action, slot, previous, code string, occupied int, complete bool) {
		t.Helper()
		view, err := r.Apply(wsSessionRequest{
			SchemaVersion: 1, Caller: caller, BootID: strings.Repeat(boot, 32),
			Action: action, Slot: slot, Revision: 1, PreviousBootID: strings.Repeat(previous, 32),
		})
		if (code == "" && err != nil) || (code != "" && (err == nil || err.Error() != code)) ||
			view.Occupied != occupied || view.Complete != complete {
			t.Fatalf("%s %s/%s: got occupied=%d complete=%t err=%v", action, caller, slot, view.Occupied, view.Complete, err)
		}
	}
	call("ls-market-feed", "a", "start", "", "", "", 0, false)
	call("ls-socket-probe", "c", "start", "", "", "", 0, false)
	call("ls-socket-probe", "c", "reserve", "0", "", "owner_unconfirmed", 0, false)
	call("core-engine", "b", "start", "", "", "", 0, true)
	call("ls-socket-probe", "c", "reserve", "2", "", "", 1, true)
	call("ls-socket-probe", "c", "reserve", "0", "", "", 2, true)
	call("ls-investor-trkey-verify", "d", "start", "", "", "unsupported_ws_session_contract", 2, true)
	call("ls-investor-trkey-verify", "d", "reserve", "0", "", "unsupported_ws_session_contract", 2, true)
	call("core-engine", "b", "reserve", "fills", "", "", 3, true)
	call("ls-market-feed", "a", "reserve", "0", "", "ws_session_capacity_unavailable", 3, true)
	call("ls-socket-probe", "e", "start", "", "f", "owner_boot_mismatch", 3, true)
	call("ls-socket-probe", "e", "start", "", "c", "", 1, true)
	call("ls-socket-probe", "c", "reserve", "0", "", "owner_boot_mismatch", 1, true)
	call("ls-market-feed", "a", "reserve", "0", "", "", 2, true)
	call("ls-market-feed", "a", "reserve", "1", "", "", 3, true)
}
