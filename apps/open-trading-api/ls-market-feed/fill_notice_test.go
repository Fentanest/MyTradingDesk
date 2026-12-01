package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Exact production headers (probe 2026-09-26 10:31 KST, one socket).
func productionAccountACK(rspCd, rspMsg string) map[string]any {
	return map[string]any{"header": map[string]any{"rsp_cd": rspCd, "rsp_msg": rspMsg, "tr_cd": nil, "tr_type": "1"}, "body": nil}
}

func productionQuoteACK(trCd string) map[string]any {
	return map[string]any{"header": map[string]any{"rsp_cd": registerOK, "rsp_msg": "정상처리되었습니다", "tr_cd": trCd, "tr_type": "3"}, "body": nil}
}

func ackAllLSAccountTRs(shard *Shard, at time.Time) {
	for _, trCd := range lsAccountTROrder {
		shard.noticeACK(context.Background(), trCd, true, at)
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(old) })
	return &logged
}

func TestLSNoticeRegistrationAndReceiptIsolation(t *testing.T) {
	shard := NewShard(0, Config{}, "token", nil, nil, nil, true)
	subs := shard.registrations()
	want := make([]Sub, 0, len(lsAccountTROrder))
	for _, trCd := range lsAccountTROrder {
		want = append(want, Sub{trCd, ""})
	}
	if len(subs) < len(want) || !reflect.DeepEqual(subs[:len(want)], want) {
		t.Fatalf("account registrations must lead system shard: %v", subs)
	}
	if len(lsAccountTROrder) != 16 || lsAccountTROrder[0] != "SC1" || lsAccountTROrder[1] != "AS1" {
		t.Fatalf("account TR table changed: %v", lsAccountTROrder)
	}
	for _, trCd := range lsAccountTROrder {
		_, carried := shard.carriesRegistration(trCd, "", trCd)
		if tradeTRs[trCd] || quoteTRs[trCd] || carried {
			t.Fatalf("%s entered symbol/N17 path", trCd)
		}
		msg := shard.registrationMessage(Sub{trCd, ""})
		if msg["header"].(map[string]string)["tr_type"] != "1" || msg["body"].(map[string]string)["tr_key"] != "" || lsRegistrationType(trCd, false) != "2" {
			t.Fatalf("%s account register/release type", trCd)
		}
	}
	published := []string{}
	for _, trCd := range lsAccountTROrder {
		if lsPublishedNoticeTRs[trCd] {
			published = append(published, trCd)
		}
	}
	if !reflect.DeepEqual(published, []string{"SC1", "AS1"}) {
		t.Fatalf("only the stock fill TRs may be published: %v", published)
	}
	if lsRegistrationType("S3_", true) != "3" || lsRegistrationType("S3_", false) != "4" {
		t.Fatal("market registration type changed")
	}
}

// Each account TR is checked against the checked-in LS spec: it exists as a
// realtime TR and registers with tr_type "1" (reqExample, or the props when
// the reqExample is absent — SC4) and an empty or optional tr_key.
func TestLSAccountTRTableMatchesOfficialSpec(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "broker-apis", "ls-sec-openapi-tr-field-spec.json"))
	if err != nil {
		t.Fatal(err)
	}
	var groups []struct {
		Group string `json:"group"`
		URL   string `json:"url"`
		TRs   []struct {
			TrCode     string `json:"trCode"`
			TrName     string `json:"trName"`
			ReqExample string `json:"reqExample"`
			Props      any    `json:"props"`
		} `json:"trs"`
	}
	if err := json.Unmarshal(raw, &groups); err != nil {
		t.Fatal(err)
	}
	trType := regexp.MustCompile(`"tr_type"\s*:\s*"([^"]*)"`)
	trKey := regexp.MustCompile(`"tr_key"\s*:\s*"([^"]*)"`)
	found := map[string]bool{}
	for _, group := range groups {
		if !strings.HasPrefix(group.URL, "/websocket/") {
			continue
		}
		for _, tr := range group.TRs {
			if !accountTRs[tr.TrCode] {
				continue
			}
			found[tr.TrCode] = true
			if m := trType.FindStringSubmatch(tr.ReqExample); m != nil {
				if m[1] != "1" {
					t.Errorf("%s reqExample tr_type=%s", tr.TrCode, m[1])
				}
				if k := trKey.FindStringSubmatch(tr.ReqExample); k == nil || k[1] != "" {
					t.Errorf("%s reqExample tr_key=%v", tr.TrCode, k)
				}
				continue
			}
			props, _ := json.Marshal(tr.Props)
			if !strings.Contains(string(props), "1: 계좌등록") {
				t.Errorf("%s has neither reqExample nor account-registration props", tr.TrCode)
			}
		}
	}
	for _, trCd := range lsAccountTROrder {
		if !found[trCd] {
			t.Errorf("%s missing from the LS websocket spec", trCd)
		}
	}
}

func TestLSNoticeStateAndMasking(t *testing.T) {
	shard := NewShard(0, Config{}, "token", nil, nil, nil, true)
	now := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(context.Background(), now)
	firstID := shard.noticeStatus()["session_id"]
	if firstID == "" || shard.noticeStatus()["session_state"] != "reconnecting" {
		t.Fatal("notice generation did not start")
	}
	shard.noticeACK(context.Background(), "SC1", true, now)
	if shard.noticeStatus()["session_state"] != "registered_partial" {
		t.Fatal("one account ACK cannot register every notice")
	}
	ackAllLSAccountTRs(shard, now)
	if shard.noticeStatus()["session_state"] != "registered" || shard.noticeStatus()["gap_since"] != "0" {
		t.Fatal("every account ACK must close the gap")
	}
	logged := captureLog(t)
	const account = "fixture-account-99001122"
	shard.publishNotice(context.Background(), "SC1", map[string]any{"accno": account}, now)
	if strings.Contains(logged.String(), account) {
		t.Fatal("account number leaked to logs")
	}
	if shard.noticeStatus()["last_notice_at"] != "1700000000000" {
		t.Fatal("notice timestamp not recorded")
	}
	shard.noticeState(context.Background(), "closed", now.Add(time.Second))
	if shard.noticeStatus()["gap_since"] == "0" {
		t.Fatal("socket close must expose a gap")
	}
	shard.beginNotices(context.Background(), now.Add(2*time.Second))
	if shard.noticeStatus()["session_id"] == firstID || shard.noticeStatus()["registrations"] != "[]" {
		t.Fatal("reconnect retained prior generation identity or ACKs")
	}
	_ = shard.handleFrame(context.Background(), 0, nil, "UNKNOWN", map[string]any{"tr_cd": "UNKNOWN"}, map[string]any{"x": "y"}, now)
	if shard.unknownFrames.Load() != 1 {
		t.Fatal("unclassified frame was silent")
	}
}

func TestRejectedNoticeACKDiagnostics(t *testing.T) {
	shard := NewShard(7, Config{}, "fixture-secret-token", nil, nil, nil, true)
	at := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(context.Background(), at)
	logged := captureLog(t)
	const account = "12345678901"
	if !shard.claimAccountSlot(context.Background(), "SC1", at) {
		t.Fatal("empty session must grant the account slot")
	}
	shard.noticeSent("SC1", at)
	header := map[string]any{"tr_cd": nil, "tr_type": "1", "rsp_cd": "10003", "rsp_msg": "rate account=" + account + " token=fixture-secret-token"}
	if err := shard.handleFrame(context.Background(), 0, nil, "", header, nil, at); err != nil {
		t.Fatal(err)
	}
	status := shard.noticeStatus()
	if status["last_rsp_cd"] != "10003" || status["last_ack_at"] != "1700000000000" || status["session_state"] != "reconnecting" || status["sc1_state"] != "unavailable" {
		t.Fatalf("rejected ACK status: %v", status)
	}
	if !strings.Contains(status["last_rsp_msg"], "rate account=[redacted]") || strings.Contains(status["last_rsp_msg"], account) || strings.Contains(status["last_rsp_msg"], "fixture-secret-token") {
		t.Fatalf("unmasked ACK status: %q", status["last_rsp_msg"])
	}
	if status["sc1_rsp_msg"] != status["last_rsp_msg"] || shard.fillNoticeSummary().TRStates["SC1"].RspMsg != status["last_rsp_msg"] {
		t.Fatalf("TR-specific ACK was not masked and preserved: %v", status)
	}
	if strings.Contains(status["sc1_last_ack_header"], account) || !strings.Contains(status["sc1_last_ack_header"], `"tr_type":"1"`) || !strings.Contains(status["sc1_last_ack_header"], `"tr_cd":""`) {
		t.Fatalf("last ACK header: %q", status["sc1_last_ack_header"])
	}
	for _, field := range []string{"provider=ls", "shard=7", "tr_cd=SC1", "rsp_cd=10003", "rsp_msg="} {
		if !strings.Contains(logged.String(), field) {
			t.Fatalf("missing %s in rejection log: %q", field, logged.String())
		}
	}
	if strings.Contains(logged.String(), account) || strings.Contains(logged.String(), "fixture-secret-token") {
		t.Fatalf("secret in ACK log: %q", logged.String())
	}
	shard.noticeACKResponse(context.Background(), "SC1", registerOK, "정상처리되었습니다", at.Add(time.Second))
	if shard.noticeStatus()["last_rsp_cd"] != registerOK || shard.noticeStatus()["last_ack_at"] != "1700000001000" {
		t.Fatal("success ACK did not replace diagnostics")
	}
	shard.beginNotices(context.Background(), at.Add(time.Minute))
	if shard.noticeStatus()["last_rsp_cd"] != "" || shard.noticeStatus()["last_ack_at"] != "0" {
		t.Fatal("new socket retained previous ACK")
	}
	kis := &Shard{id: 8, notice: newNoticeSession(providerKIS), registerWake: make(chan struct{}, 1)}
	kis.beginNotices(context.Background(), at)
	kis.noticeACKResponse(context.Background(), "H0STCNI0", "OPSP0008", "MAX SUBSCRIBE OVER", at)
	if kis.noticeStatus()["last_rsp_cd"] != "OPSP0008" || kis.fillNoticeSummary().LastRspMsg != "MAX SUBSCRIBE OVER" {
		t.Fatal("KIS rejection diagnostics missing")
	}
	if _, ok := kis.nextNoticeRetry(at); ok {
		t.Fatal("KIS notice unexpectedly entered LS account retry")
	}
}

func TestNoticeRegistrationStatesArePerTR(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_000)
	for _, tc := range []struct{ name, sc, as, state, registrations, asState string }{
		{"sc1-only", registerOK, "fixture-denied", "registered_partial", `["SC1"]`, "unavailable"},
		{"both-success", registerOK, registerOK, "registered_partial", `["SC1","AS1"]`, "registered"},
		{"both-rejected", "fixture-denied", "fixture-denied", "reconnecting", `[]`, "unavailable"},
		{"as1-only", "fixture-denied", registerOK, "registered_partial", `["AS1"]`, "registered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shard := &Shard{id: 1, notice: newNoticeSession(providerLS), registerWake: make(chan struct{}, 1)}
			shard.beginNotices(context.Background(), at)
			shard.noticeACKResponse(context.Background(), "SC1", tc.sc, "fixture", at)
			shard.noticeACKResponse(context.Background(), "AS1", tc.as, "fixture", at)
			status := shard.noticeStatus()
			if status["session_state"] != tc.state || status["registrations"] != tc.registrations || status["as1_state"] != tc.asState || status["as1_rsp_cd"] != tc.as {
				t.Fatalf("per-TR status: %v", status)
			}
			if status["sc0_state"] != "pending" || status["tc3_state"] != "pending" {
				t.Fatalf("other account TRs changed: %v", status)
			}
			if tc.as != registerOK {
				if wait, ok := shard.nextNoticeRetry(at); !ok || wait != noticeRetryInitial {
					t.Fatalf("AS1 retry=%v ok=%v", wait, ok)
				}
			}
			if shard.fillNoticeSummary().TRStates["AS1"].State != tc.asState {
				t.Fatal("key summary lost AS1 state")
			}
		})
	}
	all := &Shard{id: 1, notice: newNoticeSession(providerLS), registerWake: make(chan struct{}, 1)}
	all.beginNotices(context.Background(), at)
	ackAllLSAccountTRs(all, at)
	if status := all.noticeStatus(); status["session_state"] != "registered" || len(all.fillNoticeSummary().TRCds) != len(lsAccountTROrder) {
		t.Fatalf("all account TRs: %v", status["session_state"])
	}
	kis := &Shard{id: 2, notice: newNoticeSession(providerKIS), registerWake: make(chan struct{}, 1)}
	kis.beginNotices(context.Background(), at)
	kis.noticeACKResponse(context.Background(), "H0STCNI0", registerOK, "ok", at)
	kis.noticeACKResponse(context.Background(), "H0GSCNI0", "fixture-denied", "fixture", at)
	if status := kis.noticeStatus(); status["session_state"] != "registered_partial" || status["h0gscni0_state"] != "unavailable" || status["h0stcni0_state"] != "registered" {
		t.Fatalf("KIS per-TR status: %v", status)
	}
	kis.noticeACKResponse(context.Background(), "H0GSCNI0", registerOK, "ok", at)
	if status := kis.noticeStatus(); status["session_state"] != "registered" || status["sc1_state"] != "" {
		t.Fatalf("KIS registered or LS fields leaked into KIS status: %v", status)
	}
}

func TestRejectedTRMessageSurvivesOtherTRSuccess(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_000)
	for _, tc := range []struct{ provider, denied, accepted string }{
		{providerLS, "AS1", "SC1"},
		{providerLS, "O01", "SC0"},
		{providerKIS, "H0GSCNI0", "H0STCNI0"},
	} {
		t.Run(tc.provider+"-"+tc.denied, func(t *testing.T) {
			shard := &Shard{id: 1, notice: newNoticeSession(tc.provider), registerWake: make(chan struct{}, 1)}
			shard.beginNotices(context.Background(), at)
			shard.noticeACKResponse(context.Background(), tc.denied, "fixture-denied", "overseas notice permission denied", at)
			shard.noticeACKResponse(context.Background(), tc.accepted, registerOK, "domestic registered", at.Add(time.Second))
			states := shard.fillNoticeSummary().TRStates
			if rejected := states[tc.denied]; rejected.State != "unavailable" || rejected.RspCd != "fixture-denied" || rejected.RspMsg != "overseas notice permission denied" || rejected.AckAt != at.UnixMilli() {
				t.Fatalf("rejection was overwritten by other TR ACK: %+v", rejected)
			}
			if accepted := states[tc.accepted]; accepted.RspMsg != "domestic registered" || accepted.AckAt != at.Add(time.Second).UnixMilli() {
				t.Fatalf("success ACK missing from its TR: %+v", accepted)
			}
			if summary := shard.fillNoticeSummary(); summary.LastRspMsg != "domestic registered" {
				t.Fatalf("compatibility last response changed: %+v", summary)
			}
			shard.noticeACKResponse(context.Background(), tc.accepted, "fixture-domestic-denied", "domestic notice permission denied", at.Add(2*time.Second))
			states = shard.fillNoticeSummary().TRStates
			if states[tc.denied].RspMsg != "overseas notice permission denied" || states[tc.accepted].RspMsg != "domestic notice permission denied" {
				t.Fatalf("two TR rejections were not kept separately: %+v", states)
			}
			status := shard.noticeStatus()
			prefix := strings.ToLower(tc.denied)
			if status[prefix+"_rsp_msg"] != "overseas notice permission denied" || status[prefix+"_ack_at"] != "1700000000000" {
				t.Fatalf("per-TR Redis fields missing: %v", status)
			}
			shard.beginNotices(context.Background(), at.Add(time.Minute))
			if got := shard.fillNoticeSummary().TRStates[tc.denied].RspMsg; got != "" {
				t.Fatalf("new socket retained previous TR response: %q", got)
			}
		})
	}
}

func TestNoticeReconnectingKeepsPriorTRForDisplayOnly(t *testing.T) {
	shard := &Shard{id: 1, notice: newNoticeSession(providerLS), registerWake: make(chan struct{}, 1)}
	at := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(context.Background(), at)
	shard.noticeACKResponse(context.Background(), "SC1", registerOK, "domestic registered", at)
	shard.noticeState(context.Background(), "reconnecting", at.Add(time.Second))
	if summary := shard.fillNoticeSummary(); summary.SessionState != "reconnecting" || summary.TRStates["SC1"].State != "registered" || summary.TRStates["SC1"].AckAt != at.UnixMilli() {
		t.Fatalf("disconnected status did not preserve last registration metadata: %+v", summary)
	}
}

// fakeLSAccountBroker is the LS side of one socket. It answers every
// registration with the exact production header shapes and records whether
// two account registrations were ever outstanding at the same time.
type fakeLSAccountBroker struct {
	t       *testing.T
	peer    *websocket.Conn
	writeMu sync.Mutex
	mu      sync.Mutex
	order   []string // "1:SC1", "3:S3_"
	// awaiting is the account registration the broker has not answered yet
	// but will answer; a second account registration meanwhile is a violation.
	awaiting   string
	violations []string
	respond    func(trType, trCd string) (header map[string]any, ok bool)
	// ackAfterQuote holds the account ACKs until the first market-data (tr_type
	// 3) registration arrives; the held ACK is then written before the quote's
	// own ACK. A market-data registration queued behind account ACKs would
	// therefore never arrive and the session would never register.
	ackAfterQuote bool
	quoteSeen     bool
	heldACK       any
}

func (b *fakeLSAccountBroker) write(frame any) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	_ = b.peer.WriteJSON(frame)
}

func (b *fakeLSAccountBroker) run() {
	for {
		_, raw, err := b.peer.ReadMessage()
		if err != nil {
			return
		}
		var msg struct {
			Header map[string]string `json:"header"`
			Body   map[string]string `json:"body"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		trType, trCd := msg.Header["tr_type"], msg.Body["tr_cd"]
		frame, answer := b.respond(trType, trCd)
		b.mu.Lock()
		b.order = append(b.order, trType+":"+trCd)
		if trType == "1" {
			if b.awaiting != "" {
				b.violations = append(b.violations, b.awaiting+" still outstanding when "+trCd+" was sent")
			}
			if answer {
				b.awaiting = trCd
			}
		}
		b.mu.Unlock()
		if !answer {
			continue
		}
		if b.ackAfterQuote && !b.quoteSeen {
			if trType == "1" {
				b.heldACK = frame
				continue
			}
			if trType == "3" {
				b.quoteSeen = true
				if b.heldACK != nil {
					b.mu.Lock()
					b.awaiting = ""
					b.mu.Unlock()
					b.write(b.heldACK)
					b.heldACK = nil
				}
			}
		}
		b.mu.Lock()
		if trType == "1" {
			b.awaiting = ""
		}
		b.mu.Unlock()
		b.write(frame)
	}
}

func (b *fakeLSAccountBroker) sent() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.order...)
}

func productionResponder(reject map[string]string, silent map[string]bool) func(trType, trCd string) (map[string]any, bool) {
	return func(trType, trCd string) (map[string]any, bool) {
		if trType == "3" {
			return productionQuoteACK(trCd), true
		}
		if silent[trCd] {
			return nil, false
		}
		if code, ok := reject[trCd]; ok {
			return productionAccountACK(code, "계좌등록 거부 fixture"), true
		}
		return productionAccountACK(registerOK, "정상처리되었습니다"), true
	}
}

// startAccountSession runs the production writer and reader loops of one LS
// system session against the fake broker (no Redis, no writer authority).
func startAccountSession(t *testing.T, shard *Shard, broker *fakeLSAccountBroker) context.CancelFunc {
	t.Helper()
	client, peer := observationPair(t)
	broker.t, broker.peer = t, peer
	go broker.run()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = shard.register(ctx, client, 0) }()
	go func() { defer wg.Done(); _ = shard.receive(ctx, client, 0) }()
	t.Cleanup(func() {
		cancel()
		_ = client.Close()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(testWaitLimit(t)):
			t.Error("session loops did not stop")
		}
	})
	return cancel
}

func waitNoticeStatus(t *testing.T, shard *Shard, what string, ok func(map[string]string) bool) map[string]string {
	t.Helper()
	deadline := time.Now().Add(testWaitLimit(t))
	for {
		status := shard.noticeStatus()
		if ok(status) {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %v", what, status)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func newAccountTestShard() *Shard {
	shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "krx"}, "fixture-token",
		[]Symbol{{Shcode: "005930", Market: "kospi"}}, nil, nil, true)
	shard.regInterval = time.Millisecond
	shard.beginNotices(context.Background(), time.Now())
	return shard
}

// The production sequence: quote ACK names S3_ with tr_type 3; every account
// ACK has tr_cd null and tr_type 1. Serialized sends attribute each ACK to its
// own TR, and a market-data registration is not held behind account ACKs.
func TestLSAccountACKProductionSequenceRegistersEveryTR(t *testing.T) {
	shard := newAccountTestShard()
	// SC1's ACK is held until S3_ arrives, so S3_ is sent while SC1's ACK is
	// outstanding however the host schedules the pacer, and the interleaving
	// assertion is exact (a fixed 100 ms ACK delay raced the pacer under load).
	broker := &fakeLSAccountBroker{respond: productionResponder(nil, nil), ackAfterQuote: true}
	startAccountSession(t, shard, broker)
	status := waitNoticeStatus(t, shard, "every account TR registered", func(s map[string]string) bool { return s["session_state"] == "registered" })
	for _, trCd := range lsAccountTROrder {
		prefix := strings.ToLower(trCd)
		if status[prefix+"_state"] != "registered" || status[prefix+"_rsp_cd"] != registerOK || status[prefix+"_frame_confirmed"] != "0" {
			t.Fatalf("%s not ACK-registered: %v", trCd, status)
		}
		var header noticeFrameHeader
		if err := json.Unmarshal([]byte(status[prefix+"_last_ack_header"]), &header); err != nil || header.TrCd != "" || header.TrType != "1" || header.RspCd != registerOK || header.HasBody {
			t.Fatalf("%s last ACK header: %q err=%v", trCd, status[prefix+"_last_ack_header"], err)
		}
	}
	if status["unattributed_acks"] != "0" || status["outstanding_tr"] != "" {
		t.Fatalf("unexpected unattributed ACKs: %v", status)
	}
	broker.mu.Lock()
	violations := append([]string(nil), broker.violations...)
	broker.mu.Unlock()
	if len(violations) > 0 {
		t.Fatalf("two account registrations outstanding at once: %v", violations)
	}
	var accounts []string
	quoteAt, secondAccountAt := -1, -1
	for i, entry := range broker.sent() {
		if strings.HasPrefix(entry, "1:") {
			accounts = append(accounts, strings.TrimPrefix(entry, "1:"))
			if len(accounts) == 2 {
				secondAccountAt = i
			}
		}
		if entry == "3:S3_" {
			quoteAt = i
		}
	}
	if !reflect.DeepEqual(accounts, lsAccountTROrder) {
		t.Fatalf("account registrations order/count: %v", accounts)
	}
	if quoteAt < 0 || quoteAt > secondAccountAt {
		t.Fatalf("market-data registration waited behind account ACKs: %v", broker.sent())
	}
	for deadline := time.Now().Add(testWaitLimit(t)); shard.subscribed.Load() != int64(len(lsAccountTROrder)+2); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("registration slot count=%d", shard.subscribed.Load())
		}
	}
}

// An explicit failure rsp_cd (tr_cd still null) belongs to the outstanding TR
// only and keeps the existing retry backoff; every other TR registers.
// Token rejection (IGW00121) ends the whole socket and has separate recovery tests.
func TestLSAccountACKExplicitFailureMapsToOutstandingTR(t *testing.T) {
	shard := newAccountTestShard()
	broker := &fakeLSAccountBroker{respond: productionResponder(map[string]string{"SC0": "fixture-denied", "TC3": "fixture-no-futures"}, nil)}
	startAccountSession(t, shard, broker)
	status := waitNoticeStatus(t, shard, "all account ACKs", func(s map[string]string) bool {
		return s["tc3_state"] == "unavailable" && s["tc2_state"] == "registered"
	})
	for _, trCd := range lsAccountTROrder {
		prefix := strings.ToLower(trCd)
		switch trCd {
		case "SC0":
			if status[prefix+"_state"] != "unavailable" || status[prefix+"_rsp_cd"] != "fixture-denied" {
				t.Fatalf("SC0 failure not mapped: %v", status)
			}
		case "TC3":
			if status[prefix+"_state"] != "unavailable" || status[prefix+"_rsp_cd"] != "fixture-no-futures" {
				t.Fatalf("TC3 failure not mapped: %v", status)
			}
		default:
			if status[prefix+"_state"] != "registered" || status[prefix+"_rsp_cd"] != registerOK {
				t.Fatalf("%s affected by another TR's rejection: %v", trCd, status)
			}
		}
	}
	if status["session_state"] != "registered_partial" || status["registrations"] == "[]" {
		t.Fatalf("session state: %v", status)
	}
	if wait, ok := shard.nextNoticeRetry(time.Now()); !ok || wait > noticeRetryInitial {
		t.Fatalf("rejected TR retry wait=%v ok=%v", wait, ok)
	}
	shard.notice.mu.Lock()
	retries := len(shard.notice.retries)
	_, sc0 := shard.notice.retries["SC0"]
	_, tc3 := shard.notice.retries["TC3"]
	shard.notice.mu.Unlock()
	if retries != 2 || !sc0 || !tc3 {
		t.Fatal("retry schedule must hold exactly the rejected TRs")
	}
}

// Genuine silence: the TR becomes unconfirmed after the ACK deadline and is
// not resent on this connection. From then on every anonymous ACK is
// ambiguous: the remaining account TRs are sent without waiting, their ACKs
// are never attributed (they stay unconfirmed/ack_ambiguous), and only their
// own data frames confirm them (F218-R1).
func TestLSAccountSilenceBecomesUnconfirmedWithoutResend(t *testing.T) {
	shard := newAccountTestShard()
	start := time.UnixMilli(1_700_000_000_000)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	shard.noticeClock = func() time.Time { return time.Unix(0, clock.Load()) }
	broker := &fakeLSAccountBroker{respond: productionResponder(nil, map[string]bool{"SC0": true})}
	startAccountSession(t, shard, broker)
	waitNoticeStatus(t, shard, "SC0 outstanding", func(s map[string]string) bool {
		return s["outstanding_tr"] == "SC0" && s["sc0_sent_at"] != "0" && s["as1_state"] == "registered"
	})
	for _, entry := range broker.sent() {
		if entry == "1:SC2" {
			t.Fatal("next account TR sent while SC0 is outstanding")
		}
	}
	clock.Store(start.Add(accountACKTimeout).UnixNano())
	shard.wakeRegistrations()
	status := waitNoticeStatus(t, shard, "remaining TRs sent and answered", func(s map[string]string) bool {
		return s["unattributed_acks"] == "13" && s["tc3_sent_at"] != "0"
	})
	if status["sc0_state"] != "unconfirmed" || status["sc0_unconfirmed_reason"] != "ack_timeout" || status["ack_attribution"] != "ambiguous_after_timeout" {
		t.Fatalf("SC0 timeout: %v", status)
	}
	if status["session_state"] != "registered_partial" || status["registrations"] != `["SC1","AS1"]` || status["outstanding_tr"] != "" {
		t.Fatalf("silence on SC0 changed ACK-registered TRs: %v", status)
	}
	for _, trCd := range lsAccountTROrder[3:] {
		prefix := strings.ToLower(trCd)
		if status[prefix+"_state"] != "unconfirmed" || status[prefix+"_unconfirmed_reason"] != "ack_ambiguous" {
			t.Fatalf("%s must stay unconfirmed after the timeout: %v", trCd, status)
		}
	}
	counts := map[string]int{}
	for _, entry := range broker.sent() {
		counts[entry]++
	}
	for _, trCd := range lsAccountTROrder {
		if counts["1:"+trCd] != 1 {
			t.Fatalf("%s sent %d times on one connection", trCd, counts["1:"+trCd])
		}
	}
	// A data frame proves the registration. SC0 is not a fill: never published.
	broker.write(map[string]any{"header": map[string]any{"tr_cd": "SC0"}, "body": map[string]any{"ordno": "1001", "ordqty": "3"}})
	status = waitNoticeStatus(t, shard, "SC0 frame-confirmed", func(s map[string]string) bool { return s["sc0_frame_confirmed"] == "1" })
	if status["sc0_state"] != "registered" || status["sc0_unconfirmed_reason"] != "" || status["last_notice_at"] != "0" || status["non_fill_frames"] != "1" {
		t.Fatalf("frame confirmation: %v", status)
	}
	shard.notice.mu.Lock()
	seq := shard.notice.seq
	shard.notice.mu.Unlock()
	if seq != 0 {
		t.Fatal("SC0 frame was published as a fill notice")
	}
}

// F218-R1 exact counterexample: SC1 sent, its ACK deadline passes, AS1 is sent,
// then SC1's delayed anonymous success ACK arrives, then an anonymous failure.
// Neither may be attributed to AS1; AS1 is confirmed only by its data frame.
func TestLateAnonymousACKAfterTimeoutIsNeverAttributedToNextTR(t *testing.T) {
	shard := newAccountTestShard()
	logged := captureLog(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	if !shard.claimAccountSlot(ctx, "SC1", at) {
		t.Fatal("slot")
	}
	shard.noticeSent("SC1", at)
	shard.sweepNoticeDeadlines(ctx, at.Add(accountACKTimeout))
	next := at.Add(accountACKTimeout + time.Millisecond)
	if !shard.claimAccountSlot(ctx, "AS1", next) {
		t.Fatal("next account TR must still be sent after a timeout")
	}
	shard.noticeSent("AS1", next)
	status := shard.noticeStatus()
	if status["as1_state"] != "unconfirmed" || status["as1_unconfirmed_reason"] != "ack_ambiguous" || status["outstanding_tr"] != "" {
		t.Fatalf("AS1 after the timeout: %v", status)
	}
	// SC1's delayed success: anonymous, indistinguishable from AS1's ACK.
	shard.handleFrame(ctx, 0, nil, "", productionAccountACK(registerOK, "delayed SC1 ACK")["header"].(map[string]any), nil, next.Add(time.Millisecond))
	// Then an anonymous failure: also unattributable.
	shard.handleFrame(ctx, 0, nil, "", productionAccountACK("IGW00121", "delayed failure")["header"].(map[string]any), nil, next.Add(2*time.Millisecond))
	status = shard.noticeStatus()
	if status["as1_state"] != "unconfirmed" || status["sc1_state"] != "unconfirmed" || status["as1_rsp_cd"] != "" || status["sc1_rsp_cd"] != "" || status["unattributed_acks"] != "2" || status["registrations"] != "[]" {
		t.Fatalf("late anonymous ACK was attributed: %v", status)
	}
	if _, ok := shard.nextNoticeRetry(next); ok {
		t.Fatal("an unattributable failure scheduled a retry")
	}
	if strings.Count(logged.String(), "reason=ambiguous_after_timeout") != 2 || !strings.Contains(logged.String(), `rsp_cd="IGW00121"`) {
		t.Fatalf("ambiguous ACKs not logged: %q", logged.String())
	}
	shard.handleFrame(ctx, 0, nil, "AS1", map[string]any{"tr_cd": "AS1"}, map[string]any{"sOrdNo": "1"}, next.Add(time.Second))
	if status = shard.noticeStatus(); status["as1_state"] != "registered" || status["as1_frame_confirmed"] != "1" || status["sc1_state"] != "unconfirmed" {
		t.Fatalf("data frame confirmation: %v", status)
	}
	// Reconnect restores deterministic attribution.
	shard.beginNotices(ctx, next.Add(time.Minute))
	if status = shard.noticeStatus(); status["ack_attribution"] != "serialized" {
		t.Fatalf("new connection kept ambiguity: %v", status)
	}
}

// F218-R2: an explicit rejection, then a retry with no ACK. The retry send is
// pending; the missed ACK makes it unconfirmed, clears the retry schedule and
// stops resending on this connection. State, behaviour and log agree.
func TestRejectedRetryWithoutACKBecomesUnconfirmedAndStopsResending(t *testing.T) {
	shard := newAccountTestShard()
	logged := captureLog(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	shard.claimAccountSlot(ctx, "SC1", at)
	shard.noticeSent("SC1", at)
	shard.noticeAccountACK(ctx, productionAccountACK("10003", "rejected")["header"].(map[string]any), at)
	if st := shard.noticeStatus(); st["sc1_state"] != "unavailable" {
		t.Fatalf("rejection: %v", st)
	}
	retryAt := at.Add(noticeRetryInitial)
	if !shard.claimNoticeRetry(ctx, "SC1", retryAt) || !shard.claimAccountSlot(ctx, "SC1", retryAt) {
		t.Fatal("retry not claimed")
	}
	shard.noticeSent("SC1", retryAt)
	if st := shard.noticeStatus(); st["sc1_state"] != "pending" || st["sc1_rsp_cd"] != "10003" {
		t.Fatalf("retry send must be pending while keeping the previous response: %v", st)
	}
	shard.sweepNoticeDeadlines(ctx, retryAt.Add(accountACKTimeout))
	st := shard.noticeStatus()
	if st["sc1_state"] != "unconfirmed" || st["sc1_unconfirmed_reason"] != "ack_timeout" {
		t.Fatalf("silent retry state: %v", st)
	}
	if shard.noticeRetryDue("SC1", at.Add(noticeRetryMax*2)) {
		t.Fatal("another same-connection resend is scheduled")
	}
	if _, ok := shard.nextNoticeRetry(retryAt); ok {
		t.Fatal("retry schedule not cleared")
	}
	if !strings.Contains(logged.String(), "notice registration unconfirmed provider=ls shard=0 tr_cd=SC1") {
		t.Fatalf("log: %q", logged.String())
	}
}

// The same R2 sequence through the real writer: SC1 is sent exactly twice.
func TestRejectedRetryWithoutACKStopsTheWriter(t *testing.T) {
	shard := newAccountTestShard()
	start := time.UnixMilli(1_700_000_000_000)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	shard.noticeClock = func() time.Time { return time.Unix(0, clock.Load()) }
	var sc1 atomic.Int64
	base := productionResponder(nil, nil)
	broker := &fakeLSAccountBroker{respond: func(trType, trCd string) (map[string]any, bool) {
		if trType == "1" && trCd == "SC1" {
			if sc1.Add(1) == 1 {
				return productionAccountACK("10003", "rate"), true
			}
			return nil, false // the retry is never answered
		}
		return base(trType, trCd)
	}}
	startAccountSession(t, shard, broker)
	waitNoticeStatus(t, shard, "first pass", func(s map[string]string) bool {
		return s["sc1_state"] == "unavailable" && s["tc3_state"] == "registered"
	})
	clock.Store(start.Add(noticeRetryInitial).UnixNano())
	shard.wakeRegistrations()
	// Wait for noticeSent (the actual write) before moving the clock: the
	// ACK deadline starts at the send time.
	retrySentAt := strconv.FormatInt(start.Add(noticeRetryInitial).UnixMilli(), 10)
	waitNoticeStatus(t, shard, "retry sent", func(s map[string]string) bool {
		return s["sc1_state"] == "pending" && s["outstanding_tr"] == "SC1" && s["sc1_sent_at"] == retrySentAt
	})
	clock.Store(start.Add(noticeRetryInitial + accountACKTimeout).UnixNano())
	shard.wakeRegistrations()
	waitNoticeStatus(t, shard, "retry unconfirmed", func(s map[string]string) bool { return s["sc1_state"] == "unconfirmed" })
	for _, d := range []time.Duration{2 * noticeRetryInitial, 4 * noticeRetryInitial, noticeRetryMax, 2 * noticeRetryMax} {
		clock.Store(start.Add(d).UnixNano())
		shard.wakeRegistrations()
		time.Sleep(20 * time.Millisecond)
	}
	if n := sc1.Load(); n != 2 {
		t.Fatalf("SC1 sent %d times, want 2 (first + one retry)", n)
	}
}

// F218-R3 (feed side): a data frame before the ACK deadline registers the TR;
// the deadline makes ACKs ambiguous but never demotes it.
func TestDeadlineNeverDemotesFrameConfirmedTR(t *testing.T) {
	shard := newAccountTestShard()
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	shard.claimAccountSlot(ctx, "SC1", at)
	shard.noticeSent("SC1", at)
	shard.handleFrame(ctx, 0, nil, "SC1", map[string]any{"tr_cd": "SC1"}, map[string]any{"ordno": "1"}, at.Add(time.Second))
	shard.sweepNoticeDeadlines(ctx, at.Add(accountACKTimeout))
	st := shard.noticeStatus()
	if st["sc1_state"] != "registered" || st["sc1_frame_confirmed"] != "1" || st["ack_attribution"] != "ambiguous_after_timeout" {
		t.Fatalf("frame-confirmed TR demoted: %v", st)
	}
}

// Production evidence: the raw probe headers, a byte-identical copy of
// .sol-logs/f2-18/ls-account-ack-probe-20260926.log (sha256 8cf89546…c7db83;
// .txt because *.log is gitignored), replayed in their order.
// The fixture helpers above must equal the captured headers.
func TestProductionProbeHeadersReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "ls-account-ack-probe-20260926.txt"))
	if err != nil {
		t.Fatal(err)
	}
	shard := newAccountTestShard()
	ctx := context.Background()
	base := time.Unix(1_790_000_000, 0)
	sent := regexp.MustCompile(`^\s*([0-9.]+)s SENT tr_type=(\d) tr_cd=(\S+)`)
	recv := regexp.MustCompile(`^\s*([0-9.]+)s RECV header=(\{.*\}) body_keys=null$`)
	accountACKs := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if m := sent.FindStringSubmatch(line); m != nil {
			var sec float64
			fmt.Sscanf(m[1], "%f", &sec)
			at := base.Add(time.Duration(sec * float64(time.Second)))
			if m[2] == "1" {
				if !shard.claimAccountSlot(ctx, m[3], at) {
					t.Fatalf("slot busy for %s", m[3])
				}
				shard.noticeSent(m[3], at)
			}
			continue
		}
		m := recv.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		var sec float64
		fmt.Sscanf(m[1], "%f", &sec)
		var header map[string]any
		if err := json.Unmarshal([]byte(m[2]), &header); err != nil {
			t.Fatal(err)
		}
		if header["tr_type"] == "1" {
			accountACKs++
			if want := productionAccountACK(registerOK, "정상처리되었습니다")["header"]; !reflect.DeepEqual(header, want) {
				t.Fatalf("fixture helper differs from the captured header: %v vs %v", header, want)
			}
		}
		if err := shard.handleFrame(ctx, 0, nil, toStr(header["tr_cd"]), header, nil, base.Add(time.Duration(sec*float64(time.Second)))); err != nil {
			t.Fatal(err)
		}
	}
	st := shard.noticeStatus()
	if accountACKs != 2 || st["sc1_state"] != "registered" || st["sc0_state"] != "registered" || st["unattributed_acks"] != "0" {
		t.Fatalf("probe replay: acks=%d %v", accountACKs, st)
	}
	if !strings.Contains(st["sc1_last_ack_header"], `"tr_type":"1"`) || !strings.Contains(st["sc1_last_ack_header"], `"tr_cd":""`) {
		t.Fatalf("the tr_type 3 SC1 ACK must not overwrite the account ACK: %q", st["sc1_last_ack_header"])
	}
}

// An explicit rejection keeps the paced, serialized retry with exponential
// backoff on the same connection (30s, 60s), then the success ACK clears it.
func TestNoticeRejectionRetryUsesPacedSerializedWriter(t *testing.T) {
	shard := newAccountTestShard()
	start := time.UnixMilli(1_700_000_000_000)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	shard.noticeClock = func() time.Time { return time.Unix(0, clock.Load()) }
	var rejects atomic.Int64
	base := productionResponder(nil, nil)
	broker := &fakeLSAccountBroker{respond: func(trType, trCd string) (map[string]any, bool) {
		if trType == "1" && trCd == "SC1" && rejects.Load() < 2 {
			rejects.Add(1)
			return productionAccountACK("10003", "rate"), true
		}
		return base(trType, trCd)
	}}
	startAccountSession(t, shard, broker)
	waitNoticeStatus(t, shard, "first pass", func(s map[string]string) bool {
		return s["sc1_state"] == "unavailable" && s["tc3_state"] == "registered"
	})
	if wait, ok := shard.nextNoticeRetry(start); !ok || wait != noticeRetryInitial {
		t.Fatalf("first retry wait=%v ok=%v", wait, ok)
	}
	clock.Store(start.Add(noticeRetryInitial).UnixNano())
	shard.wakeRegistrations()
	// The broker counter moves on receive; wait until the feed has applied the
	// second rejection (retry send recorded, ACK attributed, slot free) before
	// jumping the clock, or the jump would expire the retry's ACK deadline.
	retrySentAt := strconv.FormatInt(start.Add(noticeRetryInitial).UnixMilli(), 10)
	waitNoticeStatus(t, shard, "second rejection", func(s map[string]string) bool {
		return rejects.Load() == 2 && s["sc1_state"] == "unavailable" && s["sc1_sent_at"] == retrySentAt && s["outstanding_tr"] == ""
	})
	waitNoticeStatus(t, shard, "second retry scheduled", func(map[string]string) bool {
		wait, ok := shard.nextNoticeRetry(start.Add(noticeRetryInitial))
		return ok && wait == 2*noticeRetryInitial
	})
	clock.Store(start.Add(3 * noticeRetryInitial).UnixNano())
	shard.wakeRegistrations()
	status := waitNoticeStatus(t, shard, "SC1 registered after retries", func(s map[string]string) bool { return s["sc1_state"] == "registered" })
	if status["session_state"] != "registered" {
		t.Fatalf("status: %v", status)
	}
	if _, ok := shard.nextNoticeRetry(start.Add(3 * noticeRetryInitial)); ok {
		t.Fatal("successful ACK retained retry")
	}
	count := 0
	for _, entry := range broker.sent() {
		if entry == "1:SC1" {
			count++
		}
	}
	broker.mu.Lock()
	violations := append([]string(nil), broker.violations...)
	broker.mu.Unlock()
	if count != 3 || len(violations) > 0 {
		t.Fatalf("SC1 sends=%d violations=%v", count, violations)
	}
}

// Regression for the production bug: the null-tr_cd ACK used to be dropped
// (header tr_cd lookup) and SC1 timed out as ack_timeout. Uses only the
// socket loops and noticeStatus so it also runs against the pre-F2-18 code.
func TestRegressionProductionNullTrCdAccountACKRegistersSC1(t *testing.T) {
	shard := NewShard(0, Config{}, "fixture-token", nil, nil, nil, true)
	shard.regInterval = time.Millisecond
	shard.beginNotices(context.Background(), time.Now())
	client, peer := observationPair(t)
	var writeMu sync.Mutex
	go func() {
		for {
			_, raw, err := peer.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Header map[string]string `json:"header"`
			}
			if json.Unmarshal(raw, &msg) != nil || msg.Header["tr_type"] != "1" {
				continue
			}
			writeMu.Lock()
			_ = peer.WriteMessage(websocket.TextMessage, []byte(`{"header":{"rsp_cd":"00000","rsp_msg":"정상처리되었습니다","tr_cd":null,"tr_type":"1"},"body":null}`))
			writeMu.Unlock()
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = shard.register(ctx, client, 0) }()
	go func() { _ = shard.receive(ctx, client, 0) }()
	deadline := time.Now().Add(testWaitLimit(t))
	for shard.noticeStatus()["sc1_state"] != "registered" || shard.noticeStatus()["as1_state"] != "registered" {
		if time.Now().After(deadline) {
			t.Fatalf("null tr_cd account ACK was dropped: sc1=%q as1=%q", shard.noticeStatus()["sc1_state"], shard.noticeStatus()["as1_state"])
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLSAccountACKWithNothingOutstandingIsLoggedAndIgnored(t *testing.T) {
	shard := NewShard(3, Config{}, "fixture-token", nil, nil, nil, true)
	at := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(context.Background(), at)
	logged := captureLog(t)
	ack := productionAccountACK(registerOK, "정상처리되었습니다")["header"].(map[string]any)
	if err := shard.handleFrame(context.Background(), 0, nil, "", ack, nil, at); err != nil {
		t.Fatal(err)
	}
	status := shard.noticeStatus()
	if status["registrations"] != "[]" || status["unattributed_acks"] != "1" || status["sc1_state"] != "pending" {
		t.Fatalf("extra ACK was attributed: %v", status)
	}
	if !strings.Contains(logged.String(), "notice account ACK ignored") || !strings.Contains(logged.String(), "reason=nothing_outstanding") {
		t.Fatalf("extra ACK not logged: %q", logged.String())
	}
	// A header that names a different TR than the outstanding one is not
	// trusted either way; the outstanding registration keeps waiting.
	if !shard.claimAccountSlot(context.Background(), "SC1", at) {
		t.Fatal("slot")
	}
	shard.noticeSent("SC1", at)
	if shard.claimAccountSlot(context.Background(), "AS1", at) {
		t.Fatal("a second account registration was granted while SC1 is outstanding")
	}
	named := map[string]any{"tr_cd": "AS1", "tr_type": "1", "rsp_cd": registerOK}
	_ = shard.handleFrame(context.Background(), 0, nil, "AS1", named, nil, at)
	if status := shard.noticeStatus(); status["as1_state"] != "pending" || status["sc1_state"] != "pending" || status["outstanding_tr"] != "SC1" || status["unattributed_acks"] != "2" {
		t.Fatalf("mismatched named ACK was attributed: %v", status)
	}
	if !strings.Contains(logged.String(), "reason=tr_cd_mismatch") {
		t.Fatalf("mismatch not logged: %q", logged.String())
	}
	// tr_type "3" ACKs (quote registrations) never touch account state.
	_ = shard.handleFrame(context.Background(), 0, nil, "SC1", map[string]any{"tr_cd": "SC1", "tr_type": "3", "rsp_cd": registerOK}, nil, at)
	if status := shard.noticeStatus(); status["sc1_state"] != "pending" || status["outstanding_tr"] != "SC1" {
		t.Fatalf("tr_type 3 ACK was treated as account ACK: %v", status)
	}
	_ = shard.handleFrame(context.Background(), 0, nil, "", ack, nil, at.Add(10*time.Millisecond))
	if status := shard.noticeStatus(); status["sc1_state"] != "registered" || status["outstanding_tr"] != "" || status["as1_state"] != "pending" {
		t.Fatalf("outstanding SC1 ACK: %v", status)
	}
}

// Every non-fill account TR (and the futures fills without a core ledger)
// confirms its own registration and is dropped at the feed: no seq, no
// publish, no body in logs. Only SC1/AS1 reach publishNotice.
func TestNonFillAccountFramesAreNeverPublished(t *testing.T) {
	shard := NewShard(0, Config{}, "fixture-token", nil, nil, nil, true)
	at := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(context.Background(), at)
	logged := captureLog(t)
	const sentinel = "SYNTHETIC_ACCOUNT_SENTINEL"
	fillLike := func() map[string]any {
		return map[string]any{"ordxctptncode": "11", "ordacntno": sentinel, "accno": sentinel, "ordno": "1001",
			"execno": "F001", "execqty": "3", "execprc": "71000", "sOrdxctPtnCode": "11", "sExecQty": "2"}
	}
	dropped := 0
	for _, trCd := range lsAccountTROrder {
		if lsPublishedNoticeTRs[trCd] {
			continue
		}
		dropped++
		if err := shard.handleFrame(context.Background(), 0, nil, trCd, map[string]any{"tr_cd": trCd}, fillLike(), at); err != nil {
			t.Fatal(err)
		}
		status := shard.noticeStatus()
		prefix := strings.ToLower(trCd)
		if status[prefix+"_state"] != "registered" || status[prefix+"_frame_confirmed"] != "1" || status[prefix+"_last_frame_at"] != "1700000000000" {
			t.Fatalf("%s frame did not confirm registration: %v", trCd, status)
		}
	}
	shard.notice.mu.Lock()
	seq, lastNotice := shard.notice.seq, shard.notice.lastNoticeAt
	shard.notice.mu.Unlock()
	if dropped != 14 || seq != 0 || lastNotice != 0 || shard.noticeStatus()["non_fill_frames"] != "14" {
		t.Fatalf("non-fill frames published: dropped=%d seq=%d last=%d", dropped, seq, lastNotice)
	}
	if shard.ticks.Load() != 0 || shard.unknownFrames.Load() != 0 {
		t.Fatal("account frames entered market-data paths")
	}
	for _, trCd := range []string{"SC1", "AS1"} {
		if err := shard.handleFrame(context.Background(), 0, nil, trCd, map[string]any{"tr_cd": trCd}, fillLike(), at); err != nil {
			t.Fatal(err)
		}
	}
	shard.notice.mu.Lock()
	seq = shard.notice.seq
	shard.notice.mu.Unlock()
	if seq != 2 {
		t.Fatalf("stock fill TRs must still publish: seq=%d", seq)
	}
	if strings.Contains(logged.String(), sentinel) || strings.Contains(logged.String(), "71000") {
		t.Fatalf("frame body reached the log: %q", logged.String())
	}
}

func TestAccountFrameHeaderDiagnosticsAreHeaderOnlyAndBounded(t *testing.T) {
	shard := NewShard(4, Config{}, "fixture-token", nil, nil, nil, true)
	at := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(context.Background(), at)
	logged := captureLog(t)
	const sentinel = "SYNTHETIC_BODY_VALUE"
	shard.claimAccountSlot(context.Background(), "SC1", at)
	shard.noticeSent("SC1", at)
	// In the window: the account ACK, a quote ACK and quote ticks.
	_ = shard.handleFrame(context.Background(), 0, nil, "", productionAccountACK(registerOK, "정상처리되었습니다")["header"].(map[string]any), nil, at.Add(10*time.Millisecond))
	_ = shard.handleFrame(context.Background(), 0, nil, "S3_", productionQuoteACK("S3_")["header"].(map[string]any), nil, at.Add(20*time.Millisecond))
	for i := 0; i < noticeDiagOtherFrameLimit+10; i++ {
		_ = shard.handleFrame(context.Background(), 0, nil, "S3_", map[string]any{"tr_cd": "S3_", "tr_key": "005930"}, map[string]any{"shcode": "005930", "price": sentinel}, at.Add(30*time.Millisecond))
	}
	window := strings.Count(logged.String(), "phase=window")
	if !strings.Contains(logged.String(), `phase=window tr_type="1" tr_cd="" tr_key="" rsp_cd="00000"`) || window != noticeDiagOtherFrameLimit+1 {
		t.Fatalf("window logging: count=%d log=%q", window, logged.String())
	}
	// The window closes with a summary on the next sweep.
	shard.sweepNoticeDeadlines(context.Background(), at.Add(noticeDiagWindow+time.Second))
	summary := shard.noticeStatus()["frame_diag_summary"]
	if !strings.Contains(logged.String(), "notice frame header summary") || !strings.Contains(summary, `"(null)|ack:1:00000":1`) || !strings.Contains(summary, `"S3_|data":`) {
		t.Fatalf("summary: %q", summary)
	}
	// Steady state: account frames are logged, rate-limited per TR.
	before := strings.Count(logged.String(), "phase=steady")
	steadyAt := at.Add(time.Minute)
	for i := 0; i < 5; i++ {
		_ = shard.handleFrame(context.Background(), 0, nil, "SC0", map[string]any{"tr_cd": "SC0"}, map[string]any{"ordno": sentinel}, steadyAt.Add(time.Duration(i)*time.Second))
	}
	_ = shard.handleFrame(context.Background(), 0, nil, "SC0", map[string]any{"tr_cd": "SC0"}, map[string]any{"ordno": sentinel}, steadyAt.Add(noticeHeaderLogInterval))
	if got := strings.Count(logged.String(), "phase=steady") - before; got != 2 || !strings.Contains(logged.String(), "suppressed=4") {
		t.Fatalf("steady rate limit: %d log=%q", got, logged.String())
	}
	if strings.Contains(logged.String(), sentinel) {
		t.Fatalf("body value in diagnostics: %q", logged.String())
	}
}

// Account TRs count against the order-key system session. The plan must never
// place symbols beyond the 195 budget on session 0 with all 16 account TRs.
func TestAccountNoticeTRsCountAgainstSystemSessionBudget(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}
	shard := NewShard(0, cfg, "token", nil, nil, nil, true)
	shard.indexObservations = &indexObservationCollector{}
	system := shard.registrations()
	accounts := 0
	for _, sub := range system {
		if accountTRs[sub.TrCd] {
			accounts++
		}
	}
	if accounts != 16 {
		t.Fatalf("account TRs on system session=%d", accounts)
	}
	if len(system) > lsSessionSubscriptionBudget {
		t.Fatalf("system rows %d exceed the %d budget", len(system), lsSessionSubscriptionBudget)
	}
	var master []Symbol
	var codes []string
	for i := 1; i <= 400; i++ {
		code := fmt.Sprintf("%06d", i)
		master = append(master, krSymbol(code))
		codes = append(codes, code)
	}
	plan := planSubscriptions(newDemandLookup(master, nil), demandInputs{watchDomestic: codes}, cfg.Subscribe, cfg.FeedMode, len(system))
	session := plan.Sessions[0]
	if session.Registrations > lsSessionSubscriptionBudget || session.Registrations < lsSessionSubscriptionBudget-2 {
		t.Fatalf("session 0 registrations=%d budget=%d", session.Registrations, lsSessionSubscriptionBudget)
	}
	placed := NewShard(0, cfg, "token", session.Symbols, nil, nil, true)
	placed.indexObservations = &indexObservationCollector{}
	if got := len(placed.registrations()); got != session.Registrations || got > lsSessionSubscriptionCap-lsDeskOrderbookSlots {
		t.Fatalf("actual registrations %d vs plan %d (cap %d)", got, session.Registrations, lsSessionSubscriptionCap)
	}
	t.Logf("system rows=%d (account=%d) symbols=%d registrations=%d/%d", len(system), accounts, len(session.Symbols), session.Registrations, lsSessionSubscriptionBudget)
}

func TestFillNoticeRedisContract(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	bus, err := NewRedisBus(url)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	ctx := context.Background()
	// This database is the isolated test Redis. Remove only the keys this test owns.
	defer bus.rdb.Del(ctx, "md:fill:ls:recent", "md:fill:status:ls")
	bus.rdb.Del(ctx, "md:fill:ls:recent", "md:fill:status:ls")
	shard := NewShard(0, Config{}, "token", nil, bus, nil, true)
	now := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(ctx, now)
	shard.noticeACKResponse(ctx, "SC1", "10003", "rate limited", now)
	if rejected := bus.rdb.HGetAll(ctx, "md:fill:status:ls").Val(); rejected["last_rsp_cd"] != "10003" || rejected["last_rsp_msg"] != "rate limited" || rejected["last_ack_at"] != "1700000000000" || rejected["sc1_rsp_msg"] != "rate limited" || rejected["sc1_ack_at"] != "1700000000000" || rejected["registrations"] != "[]" {
		t.Fatalf("rejected ACK missing from Redis: %v", rejected)
	}
	shard.noticeACK(ctx, "SC1", true, now)
	if partial := bus.rdb.HGetAll(ctx, "md:fill:status:ls").Val(); partial["session_state"] != "registered_partial" || partial["registrations"] != `["SC1"]` || partial["sc1_state"] != "registered" {
		t.Fatalf("SC1-only Redis status: %v", partial)
	}
	shard.noticeACKResponse(ctx, "AS1", "fixture-denied", "overseas permission denied", now)
	shard.noticeACKResponse(ctx, "SC1", registerOK, "domestic registered", now.Add(time.Second))
	if status := bus.rdb.HGetAll(ctx, "md:fill:status:ls").Val(); status["as1_rsp_msg"] != "overseas permission denied" || status["as1_ack_at"] != "1700000000000" || status["sc1_rsp_msg"] != "domestic registered" || status["last_rsp_msg"] != "domestic registered" {
		t.Fatalf("other TR ACK erased rejected message in Redis: %v", status)
	}
	// SC0 silence: unconfirmed, never registered, visible per TR in Redis.
	shard.claimAccountSlot(ctx, "SC0", now)
	shard.noticeSent("SC0", now)
	shard.sweepNoticeDeadlines(ctx, now.Add(accountACKTimeout))
	if status := bus.rdb.HGetAll(ctx, "md:fill:status:ls").Val(); status["sc0_state"] != "unconfirmed" || status["sc0_sent_at"] != "1700000000000" || status["sc0_frame_confirmed"] != "0" {
		t.Fatalf("SC0 unconfirmed missing from Redis: %v", status)
	}
	ackAllLSAccountTRs(shard, now)
	const account = "fixture-account-99001122"
	// Non-fill account frames never enter md:fill:ls.
	for _, trCd := range []string{"SC0", "SC3", "C01", "TC3"} {
		if err := shard.handleFrame(ctx, 0, nil, trCd, map[string]any{"tr_cd": trCd}, map[string]any{"accno": account, "ordxctptncode": "11"}, now); err != nil {
			t.Fatal(err)
		}
	}
	if n := bus.rdb.LLen(ctx, "md:fill:ls:recent").Val(); n != 0 {
		t.Fatalf("non-fill account frames reached md:fill:ls:recent: %d", n)
	}
	if err := shard.handleFrame(ctx, 0, nil, "SC1", map[string]any{"tr_cd": "SC1"}, map[string]any{"accno": account}, now); err != nil {
		t.Fatal(err)
	}
	if n := bus.rdb.LLen(ctx, "md:fill:ls:recent").Val(); n != 1 {
		t.Fatalf("SC1 recent entries=%d", n)
	}
	raw, err := bus.rdb.LIndex(ctx, "md:fill:ls:recent", -1).Result()
	if err != nil {
		t.Fatal(err)
	}
	var event fillNotice
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	if event.Provider != "ls" || event.TrCd != "SC1" || event.Seq != 1 || event.Body["accno"] != account || event.SessionID == "" {
		t.Fatalf("incorrect fill event metadata: provider=%s tr=%s seq=%d session=%q", event.Provider, event.TrCd, event.Seq, event.SessionID)
	}
	status, err := bus.rdb.HGetAll(ctx, "md:fill:status:ls").Result()
	if err != nil || status["session_state"] != "registered" || !strings.HasPrefix(status["registrations"], `["SC1","AS1","SC0"`) {
		t.Fatalf("status metadata: state=%q registrations=%q err=%v", status["session_state"], status["registrations"], err)
	}
	if status["last_rsp_cd"] != registerOK || status["last_ack_at"] != "1700000000000" || status["tc3_last_frame_at"] != "1700000000000" || status["non_fill_frames"] != "4" {
		t.Fatalf("ACK/frame fields missing from Redis: %v", status)
	}
	if strings.Contains(fmt.Sprint(status), account) {
		t.Fatal("account entered the status HASH")
	}
	if ttl := bus.rdb.TTL(ctx, "md:fill:status:ls").Val(); ttl <= 0 || ttl > fillStatusTTL {
		t.Fatalf("status TTL %v", ttl)
	}
	bus.rdb.Del(ctx, "md:fill:status:ls") // simulate Redis LRU/TTL loss
	shard.writeNoticeStatus(ctx)
	if state := bus.rdb.HGet(ctx, "md:fill:status:ls", "session_state").Val(); state != "registered" {
		t.Fatalf("expired status was not restored: %q", state)
	}
	replacement := NewShard(0, Config{}, "token", nil, bus, nil, true)
	replacement.beginNotices(ctx, now.Add(time.Minute))
	newID := replacement.noticeStatus()["session_id"]
	shard.noticeState(ctx, "closed", now.Add(time.Minute+time.Second))
	if got := bus.rdb.HGet(ctx, "md:fill:status:ls", "session_id").Val(); got != newID {
		t.Fatal("old socket close overwrote the replacement generation")
	}
}

func resetLSAccountBreakerForTest(t *testing.T) {
	t.Helper()
	reset := func() {
		lsAccountBreaker.mu.Lock()
		lsAccountBreaker.excluded = map[string]int64{}
		lsAccountBreaker.mu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// Coordinator item 4: a futures account TR sent shortly before LS closed the
// system socket, and not confirmed, is excluded for the process lifetime.
// Stock TRs, confirmed futures TRs and old sends are never excluded.
func TestFuturesAccountTRBreakerExcludesOnSocketClose(t *testing.T) {
	resetLSAccountBreakerForTest(t)
	logged := captureLog(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	shard := newAccountTestShard()
	// Real writer order: claim (marker) -> write -> noticeSent -> ACK frees slot.
	send := func(trCd string, at time.Time, ack string) {
		t.Helper()
		if !shard.claimAccountSlot(ctx, trCd, at) {
			t.Fatalf("slot for %s", trCd)
		}
		shard.noticeSent(trCd, at)
		if ack != "" {
			shard.noticeACKResponse(ctx, trCd, ack, "fixture", at)
		}
	}
	send("TC2", at.Add(-futuresBreakerWindow-time.Second), "fixture-denied") // too old, unconfirmed
	send("C01", at, "")
	shard.handleFrame(ctx, 0, nil, "C01", map[string]any{"tr_cd": "C01"}, map[string]any{"x": "1"}, at) // confirmed
	shard.noticeACKResponse(ctx, "C01", registerOK, "fixture", at)                                      // frees the slot
	send("SC0", at, "fixture-denied")                                                                   // stock, unconfirmed
	send("O01", at, "")
	shard.noticeSocketClosed(ctx, at.Add(2*time.Second))
	shard.noticeSocketClosed(ctx, at.Add(3*time.Second)) // logs once
	if got := lsAccountBreaker.list(); !reflect.DeepEqual(got, []string{"O01"}) {
		t.Fatalf("excluded=%v", got)
	}
	if strings.Count(logged.String(), "LS futures account TR O01 excluded") != 1 {
		t.Fatalf("breaker log: %q", logged.String())
	}
	st := shard.noticeStatus()
	if st["o01_state"] != "unavailable" || st["o01_rsp_cd"] != breakerRspCd || !strings.Contains(st["o01_rsp_msg"], "rejected:socket_closed") || st["o01_excluded"] != "1" || st["breaker_excluded"] != `["O01"]` {
		t.Fatalf("breaker status: %v", st)
	}
	for _, sub := range shard.registrations() {
		if sub.TrCd == "O01" {
			t.Fatal("excluded TR still registered")
		}
	}
	// A new socket (and a new shard after 07:55) keeps the exclusion.
	fresh := NewShard(0, Config{}, "fixture-token", nil, nil, nil, true)
	fresh.beginNotices(ctx, at.Add(time.Minute))
	subs := fresh.registrations()
	if len(subs) != len(lsAccountTROrder)-1+1 || subs[0] != (Sub{"SC1", ""}) || subs[1] != (Sub{"AS1", ""}) {
		t.Fatalf("registrations after exclusion: %v", subs)
	}
	if fresh.noticeStatus()["o01_excluded"] != "1" {
		t.Fatal("exclusion not visible on the new session")
	}
	// Every stock TR is refused by the breaker itself.
	for _, trCd := range lsAccountTROrder {
		if !lsFuturesAccountTRs[trCd] && lsAccountBreaker.exclude(trCd, at) {
			t.Fatalf("stock TR %s excluded", trCd)
		}
	}
	// With O01 excluded, the other 15 registered make the session "registered".
	for _, trCd := range lsAccountTROrder {
		if trCd != "O01" {
			fresh.noticeACK(ctx, trCd, true, at.Add(time.Minute))
		}
	}
	if fresh.noticeStatus()["session_state"] != "registered" {
		t.Fatalf("session state with an excluded TR: %v", fresh.noticeStatus()["session_state"])
	}
}

// The breaker wired through Shard.Run: the fake LS closes the socket when O01
// arrives. The reconnect registers every TR except O01. Needs Redis for the
// production serveConn path (writer generation, status HASH in DB 15).
func TestFuturesAccountTRBreakerThroughRunReconnect(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	resetLSAccountBreakerForTest(t)
	bus, err := NewRedisBus(url)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer bus.rdb.Del(context.Background(), "md:fill:status:ls", "md:fill:ls:recent")
	var mu sync.Mutex
	var connections [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		mu.Lock()
		connections = append(connections, nil)
		index := len(connections) - 1
		mu.Unlock()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Header map[string]string `json:"header"`
				Body   map[string]string `json:"body"`
			}
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			mu.Lock()
			connections[index] = append(connections[index], msg.Body["tr_cd"])
			mu.Unlock()
			if msg.Body["tr_cd"] == "O01" {
				return // LS drops the socket on the futures registration
			}
			if err := conn.WriteJSON(productionAccountACK(registerOK, "정상처리되었습니다")); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	shard := NewShard(0, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http")}, "fixture-token", nil, bus, nil, true)
	shard.regInterval = time.Millisecond
	done := make(chan struct{})
	go func() { defer close(done); shard.Run(ctx) }()
	deadline := time.Now().Add(testWaitLimit(t))
	for {
		mu.Lock()
		n := len(connections)
		var second []string
		if n >= 2 {
			second = append(second, connections[1]...)
		}
		mu.Unlock()
		// The system shard also registers the MK2 index (SW-P13-F3). MK2 shares
		// the breaker: it is excluded too when its unconfirmed send raced the
		// socket close, and its position among the account TRs varies. Both
		// outcomes are valid, so the second socket is judged by the account TRs
		// alone: every one except O01, as a set.
		var got, want []string
		for _, trCd := range second {
			if trCd == "O01" {
				t.Fatal("O01 sent after the breaker tripped")
			}
			if trCd != usIndexTR {
				got = append(got, trCd)
			}
		}
		for _, trCd := range lsAccountTROrder {
			if trCd != "O01" {
				want = append(want, trCd)
			}
		}
		sort.Strings(got)
		sort.Strings(want)
		if reflect.DeepEqual(got, want) && shard.noticeStatus()["session_state"] == "registered" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("connections=%d second=%v status=%v", n, second, shard.noticeStatus()["session_state"])
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := bus.rdb.HGet(context.Background(), "md:fill:status:ls", "breaker_excluded").Val(); got != `["O01"]` {
		t.Fatalf("breaker not exposed in md:fill:status:ls: %q", got)
	}
	cancel()
	<-done
}

// F218B-R1 unit form: the writer has claimed and written O01 but has not yet
// reached noticeSent when the reader ends the connection and the breaker
// runs. Uses only functions present at 451e1013, where it fails.
func TestFuturesBreakerSeesSendBeforeNoticeSent(t *testing.T) {
	resetLSAccountBreakerForTest(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	shard := newAccountTestShard()
	if !shard.claimAccountSlot(ctx, "O01", at) {
		t.Fatal("slot")
	}
	// (frame written here; noticeSent("O01") has not run)
	shard.noticeSocketClosed(ctx, at.Add(10*time.Millisecond))
	if !lsAccountBreaker.isExcluded("O01") {
		t.Fatal("breaker missed a futures registration closed before noticeSent")
	}
	for _, sub := range shard.registrations() {
		if sub.TrCd == "O01" {
			t.Fatal("O01 would be registered again on the next connection")
		}
	}
}

// F218B-R1 through the production serveConn: a barrier holds the writer after
// the O01 write and before noticeSent while the fake LS closes the socket and
// serveConn returns (reader path, writer not awaited). The breaker must still
// exclude O01, and the late noticeSent must not bring it back.
func TestFuturesBreakerReaderCloseBeforeNoticeSentBarrier(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	resetLSAccountBreakerForTest(t)
	bus, err := NewRedisBus(url)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	defer bus.rdb.Del(context.Background(), "md:fill:status:ls", "md:fill:ls:recent")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Body map[string]string `json:"body"`
			}
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			if msg.Body["tr_cd"] == "O01" {
				return // LS drops the socket on the futures registration
			}
			if err := conn.WriteJSON(productionAccountACK(registerOK, "정상처리되었습니다")); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	shard := NewShard(0, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http")}, "fixture-token", nil, bus, nil, true)
	shard.regInterval = time.Millisecond
	reached := make(chan struct{})
	release := make(chan struct{})
	shard.afterRegistrationWrite = func(sub Sub) {
		if sub.TrCd == "O01" {
			close(reached)
			<-release // hold the writer between the write and noticeSent
		}
	}
	conn, _, err := websocket.DefaultDialer.Dial(shard.wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- shard.serveConn(context.Background(), conn) }()
	select {
	case <-reached:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("writer never wrote O01")
	}
	// serveConn returns on the reader path while the writer is still held.
	select {
	case <-served:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("serveConn did not return on the reader close")
	}
	excludedBeforeLateSent := lsAccountBreaker.isExcluded("O01")
	close(release)
	// Wait for the held writer's late noticeSent (it stamps o01_sent_at) instead
	// of a fixed sleep that a loaded host can outrun.
	waitNoticeStatus(t, shard, "late noticeSent", func(st map[string]string) bool { return st["o01_sent_at"] != "0" })
	if !excludedBeforeLateSent || !lsAccountBreaker.isExcluded("O01") {
		t.Fatalf("breaker missed O01 closed between write and noticeSent: before=%v after=%v", excludedBeforeLateSent, lsAccountBreaker.isExcluded("O01"))
	}
	for _, sub := range shard.registrations() {
		if sub.TrCd == "O01" {
			t.Fatal("O01 is registered again on the next connection")
		}
	}
	if got := bus.rdb.HGet(context.Background(), "md:fill:status:ls", "breaker_excluded").Val(); got != `["O01"]` {
		t.Fatalf("breaker_excluded=%q", got)
	}
}

// F218C-R1 unit form: the claim-to-write time exceeds the 10 s window (long
// pacer wait on a virtual timeline). The window must run from the actual
// send, and an in-flight send must never expire. Uses only functions present
// at a3d9f17e, where both assertions fail.
func TestFuturesBreakerWindowRunsFromActualSendNotClaim(t *testing.T) {
	resetLSAccountBreakerForTest(t)
	ctx := context.Background()
	claim := time.Unix(1_700_000_000, 0)
	shard := newAccountTestShard()
	shard.claimAccountSlot(ctx, "O01", claim)
	sent := claim.Add(futuresBreakerWindow + 5*time.Second) // pacer wait > 10 s
	shard.noticeSent("O01", sent)
	shard.noticeSocketClosed(ctx, sent.Add(10*time.Millisecond)) // close right after the real send
	if !lsAccountBreaker.isExcluded("O01") {
		t.Fatal("close right after the actual send was missed: window measured from the claim")
	}
	// Still in flight (write not completed) long after the claim: always excluded.
	resetLSAccountBreakerForTest(t)
	inflight := newAccountTestShard()
	inflight.claimAccountSlot(ctx, "TC1", claim)
	inflight.noticeSocketClosed(ctx, claim.Add(time.Minute))
	if !lsAccountBreaker.isExcluded("TC1") {
		t.Fatal("an in-flight futures send expired by the time window")
	}
	// A completed send older than the window is not a suspect.
	resetLSAccountBreakerForTest(t)
	old := newAccountTestShard()
	old.claimAccountSlot(ctx, "C01", claim)
	old.noticeSent("C01", claim)
	old.noticeSocketClosed(ctx, claim.Add(futuresBreakerWindow+time.Second))
	if lsAccountBreaker.isExcluded("C01") {
		t.Fatal("a completed send older than the window was excluded")
	}
}

// F218C-R1 through the production writer and serveConn: the pacer "waits"
// 15 s on the injected clock between the O01 claim and its write (hook, no
// real sleep), the fake LS closes the socket on receiving O01, and the
// breaker must exclude O01 measured from the actual send.
func TestFuturesBreakerLongPacerWaitThenCloseBarrier(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	resetLSAccountBreakerForTest(t)
	var shardRef atomic.Pointer[Shard]
	var sentAt atomic.Pointer[string]
	var sentObserved atomic.Bool
	bus, err := NewRedisBus(url)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	defer bus.rdb.Del(context.Background(), "md:fill:status:ls", "md:fill:ls:recent")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Body map[string]string `json:"body"`
			}
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			if msg.Body["tr_cd"] == "O01" {
				// Close only after the feed recorded the completed write
				// (o01_sent_at = claim + 15 s): pins the post-write branch.
				for deadline := time.Now().Add(testWaitLimit(t)); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
					if sentAt.Load() != nil && shardRef.Load().noticeStatus()["o01_sent_at"] == *sentAt.Load() {
						sentObserved.Store(true)
						break
					}
				}
				return // LS drops the socket right after the actual O01 send
			}
			if err := conn.WriteJSON(productionAccountACK(registerOK, "정상처리되었습니다")); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	shard := NewShard(0, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http")}, "fixture-token", nil, bus, nil, true)
	shard.regInterval = time.Millisecond
	shardRef.Store(shard)
	start := time.Unix(1_700_000_000, 0)
	want := strconv.FormatInt(start.Add(futuresBreakerWindow+5*time.Second).UnixMilli(), 10)
	sentAt.Store(&want)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	shard.noticeClock = func() time.Time { return time.Unix(0, clock.Load()) }
	shard.beforeRegistrationWrite = func(sub Sub) {
		if sub.TrCd == "O01" {
			// The pacer held O01 for 15 s after its claim.
			clock.Add(int64(futuresBreakerWindow + 5*time.Second))
		}
	}
	conn, _, err := websocket.DefaultDialer.Dial(shard.wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- shard.serveConn(context.Background(), conn) }()
	select {
	case <-served:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("serveConn did not return on the LS close")
	}
	for deadline := time.Now().Add(testWaitLimit(t)); !lsAccountBreaker.isExcluded("O01") && time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
	} // the breaker runs on the reader path; wait for it instead of a fixed sleep
	if !sentObserved.Load() {
		t.Fatal("the fake LS closed before the completed write was recorded; post-write branch not exercised")
	}
	if !lsAccountBreaker.isExcluded("O01") {
		t.Fatal("breaker missed O01 closed right after its actual send (claim was >10 s earlier)")
	}
	for _, sub := range shard.registrations() {
		if sub.TrCd == "O01" {
			t.Fatal("O01 is registered again on the next connection")
		}
	}
}
