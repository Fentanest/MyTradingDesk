package handlers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

type fakeFillBus struct {
	live        chan string
	recent      []string
	status      map[string]string
	statusSeq   []map[string]string
	statusCalls int
	order       []string
	subscribed  bool
	recentErr   error
}

func (b *fakeFillBus) FillSubscribe(context.Context, string) (<-chan string, func(), error) {
	b.order = append(b.order, "subscribe")
	b.subscribed = true
	return b.live, func() {}, nil
}
func (b *fakeFillBus) FillRecent(_ context.Context, _ string, n int) ([]string, error) {
	b.order = append(b.order, "recent")
	if !b.subscribed || n != 200 {
		return nil, errors.New("subscribe/order or replay limit")
	}
	return b.recent, b.recentErr
}
func (b *fakeFillBus) FillStatus(context.Context, string) (map[string]string, error) {
	b.order = append(b.order, "status")
	if len(b.statusSeq) > 0 {
		index := b.statusCalls
		if index >= len(b.statusSeq) {
			index = len(b.statusSeq) - 1
		}
		b.statusCalls++
		return b.statusSeq[index], nil
	}
	return b.status, nil
}

func fillFixture(session string, seq int, body string) string {
	return fmt.Sprintf(`{"provider":"ls","tr_cd":"SC1","recv_ts":1790208000000,"seq":%d,"session_id":%q,"body":{"account":%q}}`, seq, session, body)
}

func TestF2FixtureGatewayForwardsKISProducerDecoderOutput(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "tests", "fixtures", "f2_kis_notice_decoder.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 2 {
		t.Fatalf("producer fixture rows=%d err=%v", len(rows), err)
	}
	bus := &fakeFillBus{live: make(chan string), status: map[string]string{
		"session_state": "registered", "session_id": "SYNTHETIC_SESSION_SENTINEL",
		"registrations": `["H0STCNI0","H0GSCNI0"]`,
	}}
	for _, row := range rows {
		bus.recent = append(bus.recent, string(row))
	}
	close(bus.live)
	var output bytes.Buffer
	runFillStream(context.Background(), &sseStream{w: bufio.NewWriter(&output),
		Heartbeat: make(chan time.Time)}, bus, "kis", 200)
	for _, row := range rows {
		compact, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		want := "event: notice\ndata: " + string(compact) + "\n\n"
		if !strings.Contains(output.String(), want) {
			t.Fatal("gateway did not preserve one producer notice as an SSE data frame")
		}
	}
	if strings.Count(output.String(), "event: notice") != 2 {
		t.Fatal("gateway did not forward both domestic and overseas producer notices")
	}
}

func TestFillInternalAuth(t *testing.T) {
	key := bytes.Repeat([]byte("k"), 32)
	path := t.TempDir() + "/fill-key"
	if err := os.WriteFile(path, key, 0600); err != nil {
		t.Fatal(err)
	}
	d := &Deps{FillStream: NewFillStreamControl(path)}
	d.FillStream.Now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	app := fiber.New()
	RegisterFillStreamInternal(app, d)
	for _, tc := range []struct {
		name, ts, sig string
		want          int
	}{
		{"unsigned", "", "", http.StatusForbidden},
		{"stale", "1799999939", FillStreamSign(key, "GET", fillStreamPath, "provider=ls", "1799999939"), http.StatusForbidden},
		{"bad signature", "1800000000", "deadbeef", http.StatusForbidden},
		{"valid signature invalid provider", "1800000000", FillStreamSign(key, "GET", fillStreamPath, "provider=ls%26kis", "1800000000"), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := "provider=ls"
			if tc.want == http.StatusBadRequest {
				query = "provider=ls%26kis"
			}
			req := httptest.NewRequest("GET", fillStreamPath+"?"+query, nil)
			req.Header.Set(fillTimestampHeader, tc.ts)
			req.Header.Set(fillSignatureHeader, tc.sig)
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status=%d want=%d", resp.StatusCode, tc.want)
			}
		})
	}
	if got := FillStreamCanonical("GET", fillStreamPath, "provider=ls", "1800000000"); got != "GET\n"+fillStreamPath+"\nprovider=ls\n1800000000" {
		t.Fatalf("canonical=%q", got)
	}
	d.FillStream = NewFillStreamControl(t.TempDir() + "/absent")
	resp, err := app.Test(httptest.NewRequest("GET", fillStreamPath+"?provider=ls", nil), testWaitLimitMS(t))
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("missing file: status=%v err=%v", resp, err)
	}
	resp.Body.Close()
}

func TestFillReplayThenLiveDedupAndNoBodyLog(t *testing.T) {
	const sensitive = "SYNTHETIC_ACCOUNT_SENTINEL_123"
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	b := &fakeFillBus{
		live: make(chan string, 3),
		recent: []string{
			fillFixture("s1", 1, sensitive),
			strings.Replace(fillFixture("s1", 99, sensitive), `"seq":99`, `"seq":"99"`, 1),
			fillFixture("s1", 2, sensitive),
		},
		status: map[string]string{"session_state": "registered", "session_id": "s1"},
	}
	b.live <- fillFixture("s1", 2, sensitive)
	b.live <- fillFixture("s1", 3, sensitive)
	close(b.live)
	var output bytes.Buffer
	s := &sseStream{w: bufio.NewWriter(&output), Heartbeat: make(chan time.Time)}
	runFillStream(context.Background(), s, b, "ls", 200)
	got := output.String()
	if strings.Join(b.order, ",") != "subscribe,recent,status" {
		t.Fatalf("bus order=%v", b.order)
	}
	if strings.Count(got, "event: notice") != 3 || strings.Count(got, `"seq":2`) != 1 {
		t.Fatalf("notice count or dedupe failed: %s", got)
	}
	if !(strings.Index(got, `"seq":1`) < strings.Index(got, `"seq":2`) && strings.Index(got, `"seq":2`) < strings.Index(got, `"seq":3`)) {
		t.Fatalf("replay/live order: %s", got)
	}
	if !strings.Contains(got, "event: status") || strings.Contains(got, "event: replay") {
		t.Fatalf("event contract: %s", got)
	}
	if strings.Contains(logs.String(), sensitive) {
		t.Fatalf("body appeared in log")
	}
}

func TestFillHeartbeatAndStatusChange(t *testing.T) {
	if sseHeartbeatInterval != 5*time.Second {
		t.Fatalf("production heartbeat=%v", sseHeartbeatInterval)
	}
	partial := map[string]string{"session_state": "registered_partial", "registrations": `["SC1"]`, "sc1_state": "registered", "as1_state": "unavailable", "as1_rsp_cd": "fixture-denied"}
	b := &fakeFillBus{live: make(chan string), statusSeq: []map[string]string{
		partial, partial, {"session_state": "closed", "gap_since": "1790208001000"},
	}}
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output bytes.Buffer
	done := make(chan struct{})
	go func() {
		runFillStream(ctx, &sseStream{w: bufio.NewWriter(&output), Heartbeat: ticks}, b, "ls", 200)
		close(done)
	}()
	// First tick sees unchanged status; second tick sees a closed session.
	for i := 0; i < 2; i++ {
		select {
		case ticks <- time.Now():
		case <-time.After(testWaitLimit(t)):
			t.Fatal("stream did not start")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("stream did not stop")
	}
	got := output.String()
	if strings.Count(got, "event: hb") != 2 || !strings.Contains(got, `"session_state":"closed"`) {
		t.Fatalf("heartbeat/status: %s", got)
	}
	if strings.Count(got, "event: status") < 2 {
		t.Fatalf("status change missing: %s", got)
	}
	for _, field := range []string{`"session_state":"registered_partial"`, `"registrations":"[\"SC1\"]"`, `"as1_state":"unavailable"`, `"as1_rsp_cd":"fixture-denied"`} {
		if !strings.Contains(got, field) {
			t.Fatalf("partial TR status was not forwarded: %s", got)
		}
	}
}

func TestFillReplayReadFailureEndsStream(t *testing.T) {
	b := &fakeFillBus{live: make(chan string), recentErr: io.ErrUnexpectedEOF}
	var output bytes.Buffer
	runFillStream(context.Background(), &sseStream{w: bufio.NewWriter(&output), Heartbeat: make(chan time.Time)}, b, "ls", 200)
	if strings.Contains(output.String(), "event: status") {
		t.Fatal("read failure was presented as a healthy stream")
	}
}

// F2-18: the feed registers 16 LS account TRs but only SC1/AS1 are fills.
// Any other TR that reaches md:fill:ls (an older or faulty producer) is
// dropped here and never forwarded to the core fill runtime.
func TestFillStreamForwardsOnlyFillTRs(t *testing.T) {
	const sensitive = "SYNTHETIC_ACCOUNT_SENTINEL_F218"
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	nonFill := []string{"SC0", "SC2", "SC3", "SC4", "AS0", "AS2", "AS3", "AS4", "O01", "C01", "H01", "TC1", "TC2", "TC3", "H0STCNI0"}
	recent := []string{}
	for i, tr := range nonFill {
		recent = append(recent, strings.Replace(fillFixture("s1", i+1, sensitive), `"tr_cd":"SC1"`, `"tr_cd":"`+tr+`"`, 1))
	}
	recent = append(recent, fillFixture("s1", 100, sensitive))
	recent = append(recent, strings.Replace(fillFixture("s1", 101, sensitive), `"tr_cd":"SC1"`, `"tr_cd":"AS1"`, 1))
	b := &fakeFillBus{live: make(chan string), recent: recent, status: map[string]string{"session_state": "registered", "session_id": "s1"}}
	close(b.live)
	var output bytes.Buffer
	s := &sseStream{w: bufio.NewWriter(&output), Heartbeat: make(chan time.Time)}
	runFillStream(context.Background(), s, b, "ls", 200)
	got := output.String()
	if strings.Count(got, "event: notice") != 2 || !strings.Contains(got, `"seq":100`) || !strings.Contains(got, `"seq":101`) {
		t.Fatalf("only SC1/AS1 may be forwarded: %s", got)
	}
	for _, tr := range nonFill {
		if strings.Contains(got, `"tr_cd":"`+tr+`"`) {
			t.Fatalf("%s forwarded to the core", tr)
		}
		if !strings.Contains(logs.String(), `reason=non_fill_tr tr_cd="`+tr+`"`) {
			t.Fatalf("%s drop not logged: %s", tr, logs.String())
		}
	}
	if strings.Contains(logs.String(), sensitive) {
		t.Fatal("body appeared in log")
	}
	kis := &fakeFillBus{live: make(chan string), recent: []string{
		strings.Replace(strings.Replace(fillFixture("k1", 1, sensitive), `"tr_cd":"SC1"`, `"tr_cd":"H0STCNI0"`, 1), `"provider":"ls"`, `"provider":"kis"`, 1),
		strings.Replace(strings.Replace(fillFixture("k1", 2, sensitive), `"tr_cd":"SC1"`, `"tr_cd":"SC1"`, 1), `"provider":"ls"`, `"provider":"kis"`, 1),
	}, status: map[string]string{"session_state": "registered", "session_id": "k1"}}
	close(kis.live)
	output.Reset()
	s = &sseStream{w: bufio.NewWriter(&output), Heartbeat: make(chan time.Time)}
	runFillStream(context.Background(), s, kis, "kis", 200)
	if got := output.String(); strings.Count(got, "event: notice") != 1 || !strings.Contains(got, `"tr_cd":"H0STCNI0"`) {
		t.Fatalf("KIS stream must forward only KIS fill TRs: %s", got)
	}
}
