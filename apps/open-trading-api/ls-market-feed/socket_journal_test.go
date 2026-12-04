package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSocketJournalDisconnect(t *testing.T) {
	var anchor sync.Once
	var clockStart time.Time
	boundary := time.Now().Truncate(time.Minute).Add(time.Minute)
	clock := func() time.Time {
		anchor.Do(func() { clockStart = time.Now() })
		return boundary.Add(-100 * time.Millisecond).Add(time.Since(clockStart))
	}
	store := newObservationStoreWithClock(clock)
	bus, _ := observationTestBus(t, store)
	cfg := Config{SocketJournalDir: filepath.Join(t.TempDir(), "socket-journal"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20, KISHTSID: "fixtureHTS"}
	shard := NewKISShard(3, cfg, kisKey{ID: kisOrderKeyID}, nil, nil, nil, bus, nil)
	shard.kis.approval = "fixtureSocketCredential"
	shard.token = "fixtureAccess"
	shard.noticeClock = clock
	shard.setPlannedRegistrations(sessionPlan{Rows: []plannedRegistration{{
		Sub: Sub{kisKRXTradeTR, "005930"}, Symbol: Symbol{Market: "kospi", Shcode: "005930"},
	}}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shard.socketJournal = startSocketJournal(ctx, cfg, store.bootID, time.Now())
	client, peer := observationPair(t)
	served := make(chan error, 1)
	go func() { served <- shard.serveConn(context.Background(), client) }()
	_ = peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
	if _, _, err := peer.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, _, err := peer.ReadMessage(); err != nil {
				return
			}
		}
	}()
	waitProbe(t, func() bool {
		generations := store.SubscriptionFacts().Generations
		return len(generations) == 1 && generations[0].PongRepliesMatched > 0
	})

	const returnedNoticeKey = "fixtureOtherHTS"
	private := strings.Join([]string{cfg.KISHTSID, shard.kis.approval, shard.token, returnedNoticeKey}, " ")
	for _, frame := range []string{
		`{"header":{"tr_id":"H0STCNT0","tr_key":"005930"},"body":{"rt_cd":"0","msg_cd":"OPSP0000"}}`,
		`{"header":{"tr_id":"H0STCNI0","tr_key":"` + returnedNoticeKey + `"},"body":{"rt_cd":"1","msg_cd":"OPSP0008","msg1":"MAX SUBSCRIBE OVER ` + private + `"}}`,
		`{"header":{"tr_id":"PINGPONG"}}`,
		`{"header":{"tr_id":"H0UNASP0","tr_key":"005930"},"body":{"rt_cd":"0","msg_cd":"OPSP0003","msg1":"UNSUBSCRIBE SUCCESS"}}`,
	} {
		if err := peer.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
	closeBody := websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "ALREADY IN USE "+private)
	if err := peer.WriteControl(websocket.CloseMessage, closeBody, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-served:
		var closeErr *websocket.CloseError
		if !errors.As(err, &closeErr) {
			t.Fatal("expected peer close")
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("socket did not disconnect")
	}
	shard.socketJournal.emit(time.Now(), socketJournalEvent{Event: "process_stop", Intentional: true})
	stopSocketJournalTest(t, shard.socketJournal, cancel)

	paths, err := filepath.Glob(filepath.Join(cfg.SocketJournalDir, "socket-events-*.jsonl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no journal files: %v", err)
	}
	events := map[string]socketJournalEvent{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range strings.Fields(private) {
			if bytes.Contains(raw, []byte(secret)) {
				t.Error("credential in socket journal")
			}
		}
		for _, line := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
			event := socketJournalEvent{socketJournalDisconnect: new(socketJournalDisconnect), socketJournalRegistration: new(socketJournalRegistration)}
			if err := json.Unmarshal(line, &event); err != nil {
				t.Fatal(err)
			}
			at, err := time.Parse(time.RFC3339Nano, event.AtKST)
			if err != nil || at.UnixMilli() != event.AtUnixMS || at.Format("-07:00") != "+09:00" ||
				filepath.Base(path) != "socket-events-"+at.Format("20060102")+".jsonl" ||
				event.Schema != socketJournalSchema || event.ProcessBootID != store.bootID {
				t.Fatalf("bad event envelope: %+v", event)
			}
			events[event.Event] = event
		}
	}
	got := events["disconnect"]
	if got.socketJournalDisconnect == nil || got.CloseCode == nil || *got.CloseCode != websocket.ClosePolicyViolation ||
		got.CloseText != "session_in_use" || got.Provider != "kis" || got.KeyID != "kis:0" ||
		got.Intentional || got.ErrorClass != "read_error" || got.SocketGeneration == nil || *got.SocketGeneration != 1 ||
		got.Registered != 0 || got.Probe.PingsSent < 1 || got.Probe.PongRepliesMatched < 1 || got.Probe.LastPongReceivedAt == nil ||
		got.LastReadUnixMS == nil || got.KISPongUnixMS == nil || got.ReadGapMaxUS <= 0 ||
		got.FrameHandleMaxUS <= 0 || got.FrameHandleMaxAt == nil || got.FrameHandleMaxTR == "" {
		t.Fatalf("bad disconnect: %+v / %+v", got, got.socketJournalDisconnect)
	}
	if got.LastReadTR != kisDomesticQuoteTR || shard.subscribed.Load() != 0 {
		t.Errorf("KIS unsubscribe: last TR=%q, legacy subscribed=%d", got.LastReadTR, shard.subscribed.Load())
	}
	if refusal := events["registration_refused"]; refusal.TRID != "H0STCNI0" || refusal.MsgCD != "OPSP0008" ||
		!strings.HasPrefix(refusal.Msg1, "MAX SUBSCRIBE OVER ") {
		t.Fatalf("bad refusal: %+v", refusal)
	}
	if summary := events["registration_summary"].socketJournalRegistration; summary == nil || !summary.Complete ||
		summary.Sent != 1 || summary.Total != 1 || summary.SentByTR[kisKRXTradeTR] != 1 {
		t.Fatalf("bad registration summary: %+v", summary)
	}
	if events["process_start"].Revision != buildRevision || !events["process_stop"].Intentional ||
		events["connect_ok"].ConnectMS == nil {
		t.Fatal("missing process or connection events")
	}
}

func stopSocketJournalTest(t *testing.T, j *socketJournal, cancel context.CancelFunc) {
	t.Helper()
	cancel()
	select {
	case <-j.done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("journal writer did not stop")
	}
}

func TestSocketJournalFullQueue(t *testing.T) {
	j := &socketJournal{queue: make(chan socketJournalEvent, 1)}
	shard := &Shard{socketJournal: j}
	shard.journalConnected(1, time.Now(), time.Now())
	done := make(chan struct{})
	go func() {
		defer close(done)
		shard.journalConnectFailed(context.Background(), time.Now(), errLSInvalidToken)
	}()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("full queue blocked socket event producer")
	}
	if j.health().Dropped != 1 || len(j.queue) != 1 {
		t.Fatal(j.health())
	}
}

func TestSocketJournalWriteFailureDoesNotAffectReady(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	j := startSocketJournal(ctx, Config{SocketJournalDir: filepath.Join(blocked, "journal"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}, "fixture", time.Now())
	stopSocketJournalTest(t, j, cancel)
	bus, _ := observationTestBus(t, nil)
	f := newFeed(Config{}, bus, kstZone)
	f.setInitState("streaming", nil)
	f.socketJournal = j
	shard := NewShard(0, Config{}, "fixture", nil, bus, nil, true)
	shard.connected.Store(true)
	shards := []*Shard{shard}
	f.shards.Store(&shards)
	response := httptest.NewRecorder()
	f.readyHealthHandler(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	var got struct {
		Ready   bool                `json:"ready"`
		Journal socketJournalHealth `json:"socket_journal"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !got.Ready || got.Journal != (socketJournalHealth{
		Dir: j.dir, LastError: "not_a_directory", Dropped: 1,
	}) {
		t.Fatalf("HTTP %d: %+v", response.Code, got)
	}
}

func TestSocketJournalPrunesOldestKSTFiles(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 1, 0, 0, time.UTC) // 12/06 in KST
	j := &socketJournal{dir: t.TempDir(), days: 3, maxBytes: 8}
	for _, name := range []string{"socket-events-20261203.jsonl", "socket-events-20261204.jsonl", "socket-events-20261205.jsonl",
		"socket-events-20261206.jsonl", "socket-events-20261301.jsonl", "ticks-v1.jsonl"} {
		if err := os.WriteFile(filepath.Join(j.dir, name), []byte("1234"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.prune(now, 0); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if got, want := strings.Join(names, " "), "socket-events-20261205.jsonl socket-events-20261206.jsonl socket-events-20261301.jsonl ticks-v1.jsonl"; got != want {
		t.Fatalf("retained %q; want %q", got, want)
	}
	if err := j.prune(now.AddDate(0, 0, 2), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(j.dir, "socket-events-20261205.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired file survived: %v", err)
	}
}

func TestSocketJournalProducerIgnoresSymbolLock(t *testing.T) {
	shard := NewShard(1, Config{}, "", nil, nil, nil, false)
	shard.setPlannedRegistrations(sessionPlan{Symbols: []Symbol{usSymbol("NAS", "AAPL")}})
	shard.AddSymbols([]Symbol{{Market: "kospi", Shcode: "005930"}})
	j := &socketJournal{queue: make(chan socketJournalEvent, 3)}
	shard.socketJournal = j
	shard.symbolsMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		now := time.Now()
		shard.journalConnectFailed(context.Background(), now, errLSInvalidToken)
		shard.journalConnected(1, now, now)
		j.emit(now, shard.journalEvent("reconnect_scheduled"))
	}()
	select {
	case <-done:
		shard.symbolsMu.Unlock()
	case <-time.After(250 * time.Millisecond):
		shard.symbolsMu.Unlock()
		<-done
		t.Fatal("socket event producer waited on symbolsMu")
	}
	for _, want := range []string{"connect_failed", "connect_ok", "reconnect_scheduled"} {
		event := <-j.queue
		if event.Event != want || event.Market != "mixed" {
			t.Errorf("event=%q market=%q, want %q mixed", event.Event, event.Market, want)
		}
	}
	shard.RemoveSymbols([]Symbol{{Market: "kospi", Shcode: "005930"}})
	if got := shard.journalEvent("connect_ok").Market; got != "us" {
		t.Errorf("market after removing domestic demand = %q", got)
	}
}

func TestSocketJournalRegistrationSummaryStaysWithGeneration(t *testing.T) {
	bus, _ := observationTestBus(t, newObservationStore())
	shard := NewKISShard(3, Config{}, kisKey{ID: kisOrderKeyID}, nil, nil, nil, bus, nil)
	shard.setPlannedRegistrations(sessionPlan{Rows: []plannedRegistration{{
		Sub: Sub{kisKRXTradeTR, "005930"}, Symbol: Symbol{Market: "kospi", Shcode: "005930"},
	}}})
	j := &socketJournal{queue: make(chan socketJournalEvent, 8)}
	shard.socketJournal = j
	writerBlocked, resume := make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	release := func() { unblock.Do(func() { close(resume) }) }
	t.Cleanup(release)
	shard.afterRegistrationWrite = func(Sub) {
		close(writerBlocked)
		<-resume
	}
	client, peer := observationPair(t)
	served := make(chan error, 1)
	go func() { served <- shard.serveConn(context.Background(), client) }()
	select {
	case <-writerBlocked:
	case <-time.After(3 * time.Second):
		t.Fatal("registration writer did not reach barrier")
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("socket close waited for the registration writer")
	}
	// This shard-wide value now belongs to the next connection.
	shard.subscribed.Store(1)
	release()
	for _, want := range []string{"connect_ok", "disconnect", "registration_summary"} {
		select {
		case event := <-j.queue:
			if event.Event != want || event.SocketGeneration == nil || *event.SocketGeneration != 1 {
				t.Fatalf("expected %s in generation 1, got %+v", want, event)
			}
			if want == "disconnect" && event.Registered != 0 {
				t.Errorf("disconnect registered=%d without an ACK", event.Registered)
			}
			if want == "registration_summary" && event.Acknowledged != 0 {
				t.Errorf("summary acknowledged=%d from a later generation", event.Acknowledged)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %s", want)
		}
	}
}

func TestSocketJournalLSReleaseAckDoesNotCountAsSubscription(t *testing.T) {
	bus, _ := observationTestBus(t, newObservationStore())
	shard := NewShard(1, Config{}, "", nil, bus, nil, false)
	j := &socketJournal{queue: make(chan socketJournalEvent, 8)}
	shard.socketJournal = j
	client, peer := observationPair(t)
	served := make(chan error, 1)
	go func() { served <- shard.serveConn(context.Background(), client) }()
	for _, msg := range []string{
		`{"header":{"tr_cd":"H1_","tr_type":"3","rsp_cd":"00000"}}`,
		`{"header":{"tr_cd":"H1_","tr_type":"4","rsp_cd":"00000"}}`,
	} {
		if err := peer.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	if err := peer.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("socket did not close")
	}
	for len(j.queue) > 0 {
		event := <-j.queue
		if event.Event != "disconnect" {
			continue
		}
		if event.Registered != 0 || shard.subscribed.Load() != 2 {
			t.Errorf("subscribe then release ACK: journal=%d legacy=%d, want 0 and 2", event.Registered, shard.subscribed.Load())
		}
		return
	}
	t.Fatal("missing disconnect")
}

func TestSocketJournalHandshakeRejectBeforeEOF(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, writer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack fixture connection: %v", err)
			return
		}
		defer conn.Close()
		// The server closes before the terminating blank line.
		_, _ = writer.WriteString("HTTP/1.1 403 FULL\r\nX-Reason: FULL\r\n")
		if err := writer.Flush(); err != nil {
			t.Errorf("write partial header: %v", err)
		}
	}))
	defer server.Close()
	journal, stop := startSocketDiagnosticTest(t)
	shard := NewShard(1, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http")}, "", nil, nil, nil, false)
	shard.socketJournal = journal
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := shard.serve(ctx)
	var reject *handshakeRejectError
	if !errors.As(err, &reject) || reject.reason != "full" {
		t.Fatalf("expected classified rejection, got %v", err)
	}
	got := readSocketDiagnosticTest(t, journal, stop, "connect_failed")
	if got.Error != "websocket handshake rejected: full" {
		t.Errorf("connect_failed.error = %q, want handshake rejection full", got.Error)
	}
}

func TestSocketJournalCloseDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, reason, want string
		code               int
	}{
		{"session_conflict", "ALREADY IN USE", "session_in_use", websocket.ClosePolicyViolation},
		{"capacity", "MAX SUBSCRIBE OVER", "subscribe_limit", websocket.ClosePolicyViolation},
		{"full", "[FULL]", "full", websocket.ClosePolicyViolation},
		{"unrecognized", "unrecognized detail", "broker close reason withheld", websocket.ClosePolicyViolation},
		{"graceful_shutdown", "server shutting down gracefully", "broker close reason withheld", websocket.CloseGoingAway},
		{"full_inside_identifier", "unrecognized ref-FULL-key", "broker close reason withheld", websocket.ClosePolicyViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const private = "fixtureCloseIdentifier"
			journal, stop := startSocketDiagnosticTest(t)
			bus, _ := observationTestBus(t, newObservationStore())
			shard := NewShard(1, Config{}, "", nil, bus, nil, false)
			shard.socketJournal = journal
			client, peer := observationPair(t)
			served := make(chan error, 1)
			go func() { served <- shard.serveConn(context.Background(), client) }()
			payload := websocket.FormatCloseMessage(tc.code, tc.reason+" "+private)
			if err := peer.WriteControl(websocket.CloseMessage, payload, time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-served:
				var closeErr *websocket.CloseError
				if !errors.As(err, &closeErr) {
					t.Fatal("expected peer close")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("socket did not close")
			}
			got := readSocketDiagnosticTest(t, journal, stop, "disconnect", private)
			if got.CloseCode == nil || *got.CloseCode != tc.code {
				t.Fatalf("missing close code %d", tc.code)
			}
			if got.CloseText != tc.want {
				t.Errorf("close %d reason = %q, want %q", tc.code, got.CloseText, tc.want)
			}
		})
	}
}

func TestSocketJournalKISApprovalHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"unauthorized", http.StatusUnauthorized, "kis approval unavailable: http 401"},
		{"throttled", http.StatusTooManyRequests, "kis approval unavailable: http 429"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const app, secret, bodyKey = "fixtureApp", "fixtureSecret", "fixtureBodyKey"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/oauth2/Approval" || r.Method != http.MethodPost {
					t.Errorf("unexpected approval request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"approval_key":"` + bodyKey + `","detail":"fixtureBodyDetail"}`))
			}))
			defer server.Close()
			journal, stop := startSocketDiagnosticTest(t)
			key := kisKey{ID: kisOrderKeyID, App: app, Sec: secret}
			shard := NewKISShard(3, Config{}, key, newKISApprovals(server.URL), nil, nil, nil, nil)
			shard.socketJournal = journal
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := shard.serveKIS(ctx); !errors.Is(err, errKISApproval) {
				t.Fatal("expected KIS approval error")
			}
			got := readSocketDiagnosticTest(t, journal, stop, "connect_failed", app, secret, bodyKey, "fixtureBodyDetail")
			if got.ErrorClass != "kis_approval_failed" || got.Error != tc.want {
				t.Errorf("KIS approval class/error = %q / %q, want kis_approval_failed / %q", got.ErrorClass, got.Error, tc.want)
			}
		})
	}
}

func startSocketDiagnosticTest(t *testing.T) (*socketJournal, context.CancelFunc) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	cfg := Config{SocketJournalDir: t.TempDir(), SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}
	return startSocketJournal(ctx, cfg, "fixture", time.Now()), stop
}

func readSocketDiagnosticTest(t *testing.T, journal *socketJournal, stop context.CancelFunc, kind string, private ...string) socketJournalEvent {
	t.Helper()
	stopSocketJournalTest(t, journal, stop)
	paths, err := filepath.Glob(filepath.Join(journal.dir, "socket-events-*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var got socketJournalEvent
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range private {
			if bytes.Contains(raw, []byte(value)) {
				t.Error("credential or broker body in socket journal")
			}
		}
		for _, line := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
			event := socketJournalEvent{socketJournalDisconnect: new(socketJournalDisconnect), socketJournalRegistration: new(socketJournalRegistration)}
			if err := json.Unmarshal(line, &event); err != nil {
				t.Fatal(err)
			}
			if event.Event == kind {
				if got.Event != "" {
					t.Fatalf("duplicate %s", kind)
				}
				got = event
			}
		}
	}
	if got.Event == "" {
		t.Fatalf("missing %s", kind)
	}
	return got
}
