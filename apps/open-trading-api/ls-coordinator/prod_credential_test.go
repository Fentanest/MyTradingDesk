package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func chartRequest(id string) ExecuteRequest {
	r := executeFixture("t8451", "interactive", map[string]any{"t8451InBlock": map[string]string{"shcode": "005930", "exchgubun": "K"}})
	r.RequestID = id
	return r
}
func mockToken(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/oauth2/token" {
		return false
	}
	_ = r.ParseForm()
	_, _ = fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600}`, "token-"+r.PostForm.Get("appkey"))
	return true
}

// The WTS identity and order/account boundary survives removal of numbered slots.
func TestMK1ClosedProdIdentity(t *testing.T) {
	p := newProdCredentialState(" prod ", "sec")
	if p.key == nil || p.key.ID != keyFingerprint("prod") || !p.key.Prod {
		t.Fatal("PROD identity lost")
	}
	if _, ok := p.credential(keyFingerprint("extra")); ok {
		t.Fatal("foreign credential admitted")
	}
	if newProdCredentialState("prod", "").key != nil {
		t.Fatal("unpaired credential admitted")
	}
}

// Preserve key_pool_test.go's disclosure assertion on the surviving PROD response.
func TestMK1ProdCapabilitiesNeverExposeCredentials(t *testing.T) {
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if !mockToken(w, r) {
			t.Error("unexpected business send")
		}
	})
	token, err := e.token(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if token != "token-test-app" {
		t.Fatal("PROD token fixture was not prepared")
	}
	caps, err := json.Marshal(e.Capabilities())
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{e.appKey, e.appSecret, token, "extra-app", "secret", "token-"} {
		if strings.Contains(string(caps), forbidden) {
			t.Fatal("capabilities leaked credential")
		}
	}
}

func TestMK1ProdFailureNeverRoutesOrdersOrAccountsToExtra(t *testing.T) {
	var business atomic.Int64
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if mockToken(w, r) {
			return
		}
		business.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	})
	e.coordinator.quarantine(keyFingerprint(e.appKey))
	for _, tr := range []string{"CSPAT00801", "COSAT00301", "COSAT00311", "t0424", "t0425", "CSPAQ12200", "CSPAQ13700", "COSAQ00102", "COSOQ00201", "COSOQ02701"} {
		// Additional rates are configured before any request under scheduler ownership.
		e.coordinator.stateOp(func(_ map[string]*trState) { e.coordinator.rates[tr] = time.Millisecond })
		lane := "execution"
		if !e.contracts[tr].Order {
			lane = "interactive"
		}
		req := executeFixture(tr, lane, map[string]any{tr + "InBlock1": map[string]string{}})
		req.RequestID = tr
		out, err := e.Execute(context.Background(), req)
		if err != nil { // account authorization may reject the disguised lane before admission
			if !strings.Contains(err.Error(), "lane") {
				t.Fatal(err)
			}
			continue
		}
		if out.Result != "credential_unavailable" || !out.AllEligibleUnavailable || out.Attempts != 0 {
			t.Fatalf("%s %+v", tr, out)
		}
	}
	if business.Load() != 0 {
		t.Fatal("PROD outage sent a business request")
	}
	for _, tr := range []string{"CSPAT00601", "CSPAT00701"} {
		req := executeFixture(tr, "interactive", map[string]any{tr + "InBlock1": map[string]string{}})
		if _, err := e.Execute(context.Background(), req); err == nil {
			t.Fatal("order lane forgery admitted")
		}
	}
}
func TestMK1BoundaryRejectsMismatchedCredentialWithoutSend(t *testing.T) {
	e, count := testEgress(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected physical send") })
	p, err := e.coordinator.Acquire(context.Background(), AcquireRequest{Caller: "test", TR: "t8451", Lane: "interactive", hold: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.coordinator.Release(p)
	r, _ := http.NewRequest("POST", "http://mock/stock/chart", nil)
	r.Header.Set("Authorization", "Bearer wrong")
	for _, entry := range []tokenEntry{{keyID: keyFingerprint("extra-app"), value: "wrong"}, {keyID: p.KeyID, value: "correct"}} {
		if e.checkCredentialBoundary(p, entry, r) == nil {
			t.Fatal("mismatch accepted")
		}
	}
	if count.Load() != 0 {
		t.Fatal("boundary sent")
	}
}
func TestMK1RESTWSExpirySingleflightAndStaleGeneration(t *testing.T) {
	var issued atomic.Int64
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			issued.Add(1)
			time.Sleep(15 * time.Millisecond)
			_, _ = w.Write([]byte(`{"access_token":"same-token","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	})
	id := keyFingerprint(e.appKey)
	old := tokenEntry{keyID: id, generation: 7, value: "same-token", expires: time.Now().Add(time.Minute)}
	e.tokens[id] = old
	var wg sync.WaitGroup
	for n := 0; n < 12; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				if _, err := e.Execute(context.Background(), chartRequest(fmt.Sprint(n))); err != nil {
					t.Error(err)
				}
			} else {
				if _, err := e.WSToken(context.Background(), "core-engine", "prod"); err != nil {
					t.Error(err)
				}
			}
		}(n)
	}
	wg.Wait()
	if issued.Load() != 1 {
		t.Fatalf("refresh count %d", issued.Load())
	}
	if e.invalidateGeneration(old) {
		t.Fatal("old generation invalidated new token with same token text")
	}
	if _, err := e.token(context.Background(), "prod"); err != nil {
		t.Fatal(err)
	}
	if issued.Load() != 1 {
		t.Fatal("late error reminted")
	}
}
func TestMK1RecoveryProbeIsSingleAndBusinessWaits(t *testing.T) {
	var issued, business atomic.Int64
	entered := make(chan struct{})
	resume := make(chan struct{})
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			if issued.Add(1) == 1 {
				close(entered)
			}
			<-resume
			mockToken(w, r)
			return
		}
		business.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	})
	e.pool.cooldown = time.Millisecond
	e.coordinator.quarantine(keyFingerprint(e.appKey))
	time.Sleep(2 * time.Millisecond)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = e.Execute(context.Background(), chartRequest("probe")) }()
	<-entered
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out, err := e.Execute(context.Background(), chartRequest(fmt.Sprint(i)))
			if err != nil || out.Result != "credential_unavailable" || !out.AllEligibleUnavailable {
				t.Errorf("during probe %+v %v", out, err)
			}
		}(i)
	}
	wg.Wait()
	if business.Load() != 0 || issued.Load() != 1 {
		t.Fatal("business or duplicate probe sent")
	}
	close(resume)
	<-done
	if business.Load() != 1 || !e.pool.healthy(keyFingerprint(e.appKey)) {
		t.Fatal("probe did not recover")
	}
}
func TestMK1RequestFirstSchedulingAndAging(t *testing.T) {
	now := time.Now()
	pool := newProdCredentialState("prod", "sec")
	c := &Coordinator{pool: pool}
	states := map[string]*trState{}
	// Interactive precedes a fresh background request on the same PROD key.
	background := &pending{ctx: context.Background(), lane: LaneBackground, enqueued: now, request: AcquireRequest{TR: "t8451"}}
	interactive := &pending{ctx: context.Background(), lane: LaneInteractive, enqueued: now, request: AcquireRequest{TR: "t8451"}}
	i, key, _ := c.choosePool([]*pending{background, interactive}, states, now)
	if i != 1 || key != pool.key.ID {
		t.Fatal("request/key selection order")
	}
	// Each later interactive arrival loses to the aged background, even with a
	// finite older execution request ahead of it. No fixed wait bound asserted.
	older := &pending{ctx: context.Background(), lane: LaneExecution, enqueued: now.Add(-time.Second), request: AcquireRequest{TR: "t8451"}}
	queue := []*pending{older, background}
	progress := false
	for step := 0; step < 4; step++ {
		at := now.Add(time.Minute + time.Duration(step)*time.Second)
		queue = append(queue, &pending{ctx: context.Background(), lane: LaneInteractive, enqueued: at, request: AcquireRequest{TR: "t8451"}})
		i, _, _ = c.choosePool(queue, states, at)
		if queue[i] == background {
			progress = true
			break
		}
		queue = append(queue[:i], queue[i+1:]...)
	}
	if !progress {
		t.Fatal("background starved")
	}
	states = map[string]*trState{}
	_, key, _ = c.choosePool([]*pending{interactive}, states, now)
	if key != pool.key.ID {
		t.Fatal("tie not PROD")
	}
}
func TestMK1RestoreLegacyFingerprintCircuitAndHealth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	now := time.Now()
	raw, _ := json.Marshal(map[string]any{"kind": "grant", "tr": "t8451", "timestamp": now.UTC().Format(time.RFC3339Nano)})
	if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	rates := map[string]time.Duration{"t8451": time.Second}
	c := NewCoordinator(path, rates)
	p := newProdCredentialState("prod", "sec")
	c.setPool(p)
	c.stateOp(func(states map[string]*trState) {
		if !poolState(states, p.key.ID, "t8451").nextAllowed.After(now) {
			t.Error("legacy not PROD")
		}
		s := poolState(states, p.key.ID, "t8451")
		s.nextAllowed = now.Add(2 * time.Second)
		s.circuitOpen = now.Add(3 * time.Second)
		s.failures = 12
		_ = c.persistRate(p.key.ID, "t8451", s)
	})
	c.quarantine(p.key.ID)
	c.Close()
	next := NewCoordinator(path, rates)
	defer next.Close()
	moved := newProdCredentialState("prod", "sec")
	next.setPool(moved)
	next.stateOp(func(states map[string]*trState) {
		s := poolState(states, moved.key.ID, "t8451")
		if !s.circuitOpen.Equal(now.Add(3*time.Second)) || s.failures != 12 || !s.nextAllowed.Equal(now.Add(2*time.Second)) {
			t.Error("lost keyed restore")
		}
	})
	if moved.healthy(p.key.ID) {
		t.Fatal("restart lost health or duplicated budget")
	}
}
func TestMK1SlowTokenPreparationDoesNotBurst(t *testing.T) {
	// The spacing is measured on the egress's own durable send_started marks.
	// Each is written after the request's grant and before its BeginSend, so
	// every pair of marks spans one full rate interval. Server arrival times
	// also carry client/server scheduling jitter, which flaked under CPU load.
	var mu sync.Mutex
	var sent []time.Time
	var arrived atomic.Int32
	e, _ := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			time.Sleep(80 * time.Millisecond)
			mockToken(w, r)
			return
		}
		arrived.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	}, func(event map[string]any) error {
		if event["kind"] == "send_started" && event["tr"] == "t8451" {
			at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(event["timestamp"]))
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			sent = append(sent, at)
			mu.Unlock()
		}
		return nil
	})
	e.coordinator.stateOp(func(_ map[string]*trState) { e.coordinator.rates["t8451"] = 40 * time.Millisecond })
	var wg sync.WaitGroup
	for n := 0; n < 3; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if _, err := e.Execute(context.Background(), chartRequest(fmt.Sprint(n))); err != nil {
				t.Error(err)
			}
		}(n)
	}
	wg.Wait()
	if len(sent) != 3 || arrived.Load() != 3 {
		t.Fatal(sent, arrived.Load())
	}
	for n := 1; n < len(sent); n++ {
		if sent[n].Sub(sent[n-1]) < 39*time.Millisecond {
			t.Fatal("token delay caused burst")
		}
	}
}

// A mock RoundTripper proves transport loss keeps the order's physical budget
// at one, even when an additional credential is available for chart reads.
type mkTransport func(*http.Request) (*http.Response, error)

func (f mkTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestMK1UnknownOrderNeverSwitchesKey(t *testing.T) {
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) { mockToken(w, r) })
	var sent atomic.Int64
	e.http.Transport = mkTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth2/token" {
			_ = r.ParseForm()
			if r.PostForm.Get("appkey") != "test-app" {
				t.Error("order OAuth not PROD")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"prod-only","expires_in":3600}`)), Header: http.Header{}}, nil
		}
		sent.Add(1)
		if r.Header.Get("Authorization") != "Bearer prod-only" {
			t.Error("order switched credential")
		}
		return nil, errors.New("mock response lost")
	})
	req := executeFixture("COSAT00301", "execution", map[string]any{"COSAT00301InBlock": map[string]string{}})
	out, err := e.Execute(context.Background(), req)
	if err != nil || !out.OutcomeUnknown || out.Attempts != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	_, _ = e.Execute(context.Background(), req)
	if sent.Load() != 1 {
		t.Fatal("outcome unknown replayed")
	}
}

func TestMK1ThrottleIsKeyTRLocalAndExpiredCircuitResumes(t *testing.T) {
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if mockToken(w, r) {
			return
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	})
	prod := keyFingerprint(e.appKey)
	e.coordinator.stateOp(func(states map[string]*trState) {
		for n := 0; n < 12; n++ {
			e.coordinator.applyReport(states, Report{KeyID: prod, TR: "t8451", Sent: true, Result: "throttle"})
		}
		if !poolState(states, prod, "t8451").circuitOpen.After(time.Now()) {
			t.Error("throttle circuit absent")
		}
		if !poolState(states, prod, "g3204").circuitOpen.IsZero() {
			t.Error("throttle escaped key/TR")
		}
	})
	e.coordinator.stateOp(func(states map[string]*trState) {
		s := poolState(states, prod, "t8451")
		s.circuitOpen = time.Now().Add(-time.Second)
		s.nextAllowed = time.Time{}
	})
	out, err := e.Execute(context.Background(), chartRequest("resumed-prod"))
	if err != nil || out.KeyID != prod {
		t.Fatalf("%+v %v", out, err)
	}
}
func TestMK1CanceledAcquisitionDoesNotLeakHeldPermit(t *testing.T) {
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if mockToken(w, r) {
			return
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	})
	for n := 0; n < 40; n++ {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel()
		p, err := e.coordinator.Acquire(ctx, AcquireRequest{Caller: "test", TR: "t8451", Lane: "interactive", hold: true})
		if err == nil {
			e.coordinator.Release(p)
		}
	}
	// A leaked held permit never expires, so a bound far beyond any busy-host
	// delay still catches it (a 1s bound expired under load with no leak).
	ctx, cancel := context.WithTimeout(context.Background(), testWaitLimit(t))
	defer cancel()
	out, err := e.Execute(ctx, chartRequest("after-cancels"))
	if err != nil || out.Result != "success" {
		t.Fatalf("reservation leaked %+v %v", out, err)
	}
}

func TestMK1IdleHealthAndCircuitSurviveAllLedgerRotations(t *testing.T) {
	ledger := filepath.Join(t.TempDir(), "ledger.jsonl")
	rates := map[string]time.Duration{"t8451": time.Millisecond}
	c := NewCoordinator(ledger, rates)
	pool := newProdCredentialState("prod", "sec")
	c.setPool(pool)
	id := pool.key.ID
	c.quarantine(id)
	until := time.Now().Add(time.Minute)
	c.stateOp(func(states map[string]*trState) {
		s := poolState(states, id, "t8451")
		s.circuitOpen = until
		s.failures = 12
		_ = c.persistRate(id, "t8451", s)
	})
	c.mu.Lock()
	c.ledgerMaxBytes = 512
	c.ledgerKeep = 1
	c.mu.Unlock()
	for n := 0; n < 10; n++ {
		if err := c.appendEntry(map[string]any{"kind": "unrelated", "padding": strings.Repeat("x", 600)}); err != nil {
			t.Fatal(err)
		}
	}
	c.Close()
	restored := NewCoordinator(ledger, rates)
	defer restored.Close()
	p := newProdCredentialState("prod", "sec")
	restored.setPool(p)
	if p.healthy(id) {
		t.Fatal("rotation forgot idle quarantine")
	}
	restored.stateOp(func(states map[string]*trState) {
		if !poolState(states, id, "t8451").circuitOpen.Equal(until) {
			t.Error("rotation forgot idle circuit")
		}
	})
}

func TestMK1QuarantineAfterTokenPreparationReselectsBeforePhysicalSend(t *testing.T) {
	var business atomic.Int64
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if mockToken(w, r) {
			return
		}
		business.Add(1)
		if r.Header.Get("Authorization") != "Bearer token-test-app" {
			t.Error("quarantined credential was sent")
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
	})
	checks := 0
	e.now = func() time.Time {
		checks++
		if checks == 1 { // send_started clock, after token preparation
			e.coordinator.quarantine(keyFingerprint(e.appKey))
		}
		return time.Now()
	}
	req := chartRequest("quarantine-race")
	req.MaxPhysicalAttempts = 1
	out, err := e.Execute(context.Background(), req)
	if err != nil || out.Result != "credential_unavailable" || out.Attempts != 0 || business.Load() != 0 {
		t.Fatalf("quarantined PROD sent: %+v %v count=%d", out, err, business.Load())
	}
}

// WTS-KEY-FILES: the coordinator reads its PROD pair from owner files; a
// missing file keeps the env result (unset = not configured), a bad file fails.
func TestLoadProdCredentialPrefersOwnerFilesAndKeepsMissingAsUnconfigured(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]string{"ls-prod-app": "file-app\n", "ls-prod-sec": "file-sec\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app, sec, err := loadProdCredential(dir, "env-app", "env-sec")
	if err != nil || app != "file-app" || sec != "file-sec" {
		t.Fatalf("file pair not used: app=%q sec=%q err=%v", app, sec, err)
	}
	app, sec, err = loadProdCredential(t.TempDir(), "", "")
	if err != nil || app != "" || sec != "" {
		t.Fatalf("missing files must stay unconfigured: app=%q sec=%q err=%v", app, sec, err)
	}
	if newProdCredentialState(app, sec).key != nil {
		t.Fatal("missing files must not configure a credential")
	}
	if err := os.Chmod(filepath.Join(dir, "ls-prod-sec"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadProdCredential(dir, "", ""); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("world-readable credential file must fail closed: %v", err)
	}
}

func TestLoadProdCredentialRejectsSymlinkAndEmptyOwnerFiles(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "real-app")
	if err := os.WriteFile(outside, []byte("linked-app"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "ls-prod-app")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadProdCredential(dir, "", ""); err == nil {
		t.Fatal("symlinked credential file must fail closed")
	}
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "ls-prod-sec"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadProdCredential(empty, "", ""); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty credential file must fail closed: %v", err)
	}
}

func TestLoadProdCredentialFailsClosedOnUnreadableOwnerFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ls-prod-app")
	if err := os.WriteFile(path, []byte("unreadable-app"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0o600)
	if _, _, err := loadProdCredential(dir, "", ""); err == nil || !strings.Contains(err.Error(), "open credential file") {
		t.Fatalf("unreadable credential file must fail closed, not look unset: %v", err)
	}
}
