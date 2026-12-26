package main

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func auctionTestShard() (*Shard, *SessionState) {
	w := auctionWindow{Phase: KrxOpeningAuction, Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}
	state := &SessionState{CalendarState: "KnownOpen", MarketTradingDate: "20260925", KrxPhase: KrxOpeningAuction, AuctionWindows: map[string][]auctionWindow{"krx": {w}, "unified": {w}}, NextBoundary: map[string]time.Time{"krx": w.End, "unified": w.End}}
	s := NewShard(7, Config{AuctionIndication: true, Subscribe: []string{"trade"}, FeedMode: "unified"}, "", []Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "000660", Market: "kospi"}}, nil, nil, false)
	s.domesticSession = func() SessionState { return *state }
	return s, state
}
func auctionTestBody(code, hotime string) map[string]any {
	return map[string]any{"shcode": code, "hotime": hotime, "yeprice": "70000", "yevolume": "0", "ybidrem0": "0", "yofferrem0": "0", "ex_shcode": "U" + code}
}
func beginTestAuction(t *testing.T, s *Shard, sub Sub, generation uint64, now time.Time) {
	t.Helper()
	if err := s.beginAuction(context.Background(), sub, generation, now); err != nil {
		t.Fatal(err)
	}
}
func testAuctionFrame(s *Shard, sub Sub, generation uint64, hotime string, now time.Time) bool {
	return s.auctionFrame(context.Background(), generation, sub.TrCd, map[string]any{"tr_key": sub.TrKey}, auctionTestBody(auctionCode(sub), hotime), now)
}

func TestN13U10SelectionBudgetAndBotOwnership(t *testing.T) {
	s, _ := auctionTestShard()
	demand := map[string]time.Time{}
	for i := 0; i < 8; i++ {
		sym := Symbol{Shcode: fmt.Sprintf("%06d", i), Market: "kospi"}
		s.AddSymbols([]Symbol{sym})
		demand["kr:"+sym.Shcode+"|krx"] = testkit.KST(2026, time.September, 25, 8, 50, 0).Add(time.Duration(i) * time.Second)
	}
	demand["kr:005930|unified"] = testkit.KST(2026, time.September, 25, 8, 59, 0)
	demand["kr:005930|nxt"] = testkit.KST(2026, time.September, 25, 8, 59, 1)
	s.setAuctionDemand(demand)
	if len(s.auctionSubscriptions()) != 5 || s.auctionSubscriptions()[0].TrCd != "UYS" {
		t.Fatal(s.auctionSubscriptions())
	}
	before := fmt.Sprint(s.auctionSubscriptions())
	s.quotes.setLive("kr:005930", true)
	s.setAuctionDemand(demand)
	if fmt.Sprint(s.auctionSubscriptions()) != before {
		t.Fatal("bot start changed auction selection")
	}
	s.quotes.setLive("kr:005930", false)
	s.setAuctionDemand(demand)
	if fmt.Sprint(s.auctionSubscriptions()) != before {
		t.Fatal("bot stop changed auction selection")
	}
	s.setAuctionDemand(nil)
	if len(s.auctionSubscriptions()) != 0 {
		t.Fatal("closed desk retained auction")
	}
	s.setAuctionDemand(demand)
	if len(s.auctionSubscriptions()) != 5 {
		t.Fatal("desk reentry")
	}
	if auctionPlanningBudget(false) != 195 || auctionPlanningBudget(true) != 190 {
		t.Fatal("planning reserve")
	}
	s.auction.enabled = false
	s.setAuctionDemand(demand)
	for _, sub := range s.registrations() {
		if auctionIndicationTRs[sub.TrCd] {
			t.Fatal("off registered", sub)
		}
	}
	if s.subscriptionBudget() != 195 {
		t.Fatal("off changed budget")
	}
}
func TestN13U10KeylessACKNeverClaimsSymbolAndNoFrame(t *testing.T) {
	s, _ := auctionTestShard()
	a, b := Sub{"YS3", "005930"}, Sub{"YS3", "000660"}
	ctx := context.Background()
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	beginTestAuction(t, s, a, 1, now)
	beginTestAuction(t, s, b, 1, now)
	s.auctionACK(ctx, 1, "YS3", registerOK, now)
	for _, v := range s.auction.active {
		if v.Fields["state"] != "pending" {
			t.Fatal("ACK attributed", v)
		}
	}
	s.maintainAuctions(ctx, now.Add(auctionNoFrameTimeout))
	for _, v := range s.auction.active {
		if v.Fields["reason"] != "no_frame" {
			t.Fatal(v.Fields)
		}
	}
	s.auctionACK(ctx, 1, "YS3", "99999", now)
	for _, v := range s.auction.active {
		if v.Fields["reason"] != "provider_error_ack" {
			t.Fatal(v.Fields)
		}
	}
	if s.auction.acks["1:YS3"].Accepted != 1 || s.auction.acks["1:YS3"].Errors != 1 {
		t.Fatal(s.auction.acks)
	}
	ids := s.auction.active[a].ID
	s.setAuctionDemand(map[string]time.Time{"kr:005930|krx": now.Add(time.Minute)})
	s.maintainAuctions(ctx, now.Add(time.Minute))
	if s.auction.active[a].ID != ids {
		t.Fatal("heartbeat retried failed registration")
	}
	if !testAuctionFrame(s, a, 1, "085100", now.Add(time.Minute)) {
		t.Fatal("valid frame cannot recover unconfirmed")
	}
	s.auctionACK(ctx, 1, "YS3", "99999", now.Add(time.Minute))
	if s.auction.active[a].Fields["state"] != "available" {
		t.Fatal("error ACK invalidated confirmed symbol")
	}
	s.endAuctions(ctx, 1)
	beginTestAuction(t, s, a, 2, now.Add(2*time.Minute))
	if s.auction.active[a].ID == ids || !s.auction.active[a].Boundary.IsZero() {
		t.Fatal("reconnect activation")
	}
}
func TestN13U10FourOrderingCounterexamples(t *testing.T) {
	ctx := context.Background()
	s, _ := auctionTestShard()
	a, b := Sub{"YS3", "005930"}, Sub{"YS3", "000660"}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	beginTestAuction(t, s, a, 1, now)
	s.retireAuction(ctx, a, "selection_changed")
	beginTestAuction(t, s, b, 1, now.Add(time.Second))
	if testAuctionFrame(s, a, 1, "085001", now.Add(time.Second)) {
		t.Fatal("late A adopted by B")
	}
	beginTestAuction(t, s, a, 1, now.Add(1100*time.Millisecond))
	if got := s.auction.active[a].Boundary; !got.Equal(now.Add(4 * time.Second)) {
		t.Fatal("ceil(send+2s)", got)
	}
	for _, tc := range []struct {
		hotime string
		recv   time.Duration
	}{{"085000", 1500 * time.Millisecond}, {"085002", 1500 * time.Millisecond}, {"085004", 4 * time.Second}} {
		if testAuctionFrame(s, a, 1, tc.hotime, now.Add(tc.recv)) {
			t.Fatalf("old K adopted: %+v", tc)
		}
	}
	if !testAuctionFrame(s, a, 1, "085005", now.Add(5*time.Second)) {
		t.Fatal("fresh K rejected")
	}
	// B SET / A late DELETE and A late write are exercised against the actual
	// Lua scripts by the offline Lua harness; a real Redis run is separate evidence.
}
func TestN13U10TimeAndValueBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, hotime string
		offset       time.Duration
		want         bool
	}{
		{"future_poison", "085900", 0, false}, {"normal_after_future", "085000", 0, true}, {"same_second", "085000", time.Second, true}, {"regression", "084959", time.Second, false}, {"stale", "085001", 12 * time.Second, false}, {"badtime", "256099", time.Second, false}, {"empty", "", time.Second, false}, {"future_limit", "085003", time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := auctionTestShard()
			sub := Sub{"YS3", "005930"}
			now := testkit.KST(2026, time.September, 25, 8, 50, 0)
			beginTestAuction(t, s, sub, 1, now)
			if !testAuctionFrame(s, sub, 1, "085000", now) {
				t.Fatal("setup")
			}
			if got := testAuctionFrame(s, sub, 1, tc.hotime, now.Add(tc.offset)); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			if tc.name == "future_poison" && !testAuctionFrame(s, sub, 1, "085001", now.Add(time.Second)) {
				t.Fatal("future poisoned baseline")
			}
		})
	}
	for _, qty := range []string{"", "-1", "NaN", "bad"} {
		s, _ := auctionTestShard()
		sub := Sub{"YS3", "005930"}
		now := testkit.KST(2026, time.September, 25, 8, 50, 0)
		beginTestAuction(t, s, sub, 1, now)
		body := auctionTestBody("005930", "085000")
		body["yevolume"] = qty
		s.auctionFrame(context.Background(), 1, "YS3", map[string]any{"tr_key": "005930"}, body, now)
		if s.auction.active[sub].Fields["reason"] != "invalid_quantity" {
			t.Fatal(qty)
		}
	}
	s, _ := auctionTestShard()
	sub := Sub{"YS3", "005930"}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	beginTestAuction(t, s, sub, 1, now)
	body := auctionTestBody("005930", "085000")
	body["yeprice"] = "0"
	s.auctionFrame(context.Background(), 1, "YS3", map[string]any{"tr_key": "005930"}, body, now)
	if s.auction.active[sub].Fields["reason"] != "sentinel" {
		t.Fatal("zero price")
	}
}
func TestN13U10OfficialAndSyntheticFixtures(t *testing.T) {
	for _, name := range []string{"YS3-official", "YK3-official", "UYS-official", "NYS-synthetic"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", "auction", name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var fixture struct {
				Provenance string                                `json:"provenance"`
				Frame      struct{ Header, Body map[string]any } `json:"frame"`
			}
			if json.Unmarshal(raw, &fixture) != nil {
				t.Fatal("decode")
			}
			tr := toStr(fixture.Frame.Header["tr_cd"])
			code := toStr(fixture.Frame.Body["shcode"])
			market := "kospi"
			if tr == "YK3" {
				market = "kosdaq"
			}
			sub, ok := auctionIndicationSubscriptionFor(Symbol{Shcode: code, Market: market}, auctionVenue(tr))
			if tr == "NYS" {
				if ok || !strings.Contains(fixture.Provenance, "SYNTHETIC") {
					t.Fatal("NYS promoted")
				}
				return
			}
			if !ok || sub.TrKey != toStr(fixture.Frame.Header["tr_key"]) {
				t.Fatal(sub)
			}
			s, state := auctionTestShard()
			now, err := auctionSourceTime(toStr(fixture.Frame.Body["hotime"]), testkit.KST(2026, time.September, 25, 8, 50, 0))
			if err != nil {
				t.Fatal(err)
			}
			// The official UYS sample is OUTSIDE the ordinary closing window. Do not
			// infer a schedule from it: only an explicit override admits this fixture.
			if tr == "UYS" {
				state.KrxPhase = KrxClosingAuction
				state.AuctionWindows["unified"] = []auctionWindow{{Phase: KrxClosingAuction, Start: testkit.KST(2026, time.September, 25, 15, 20, 0), End: testkit.KST(2026, time.September, 25, 15, 31, 0)}}
			}
			beginTestAuction(t, s, sub, 1, now)
			if !s.auctionFrame(context.Background(), 1, tr, fixture.Frame.Header, fixture.Frame.Body, now) {
				t.Fatal("official fixture rejected")
			}
			if tr != "UYS" && s.auction.active[sub].Fields["exchange_name"] != "" {
				t.Fatal("invented exchname")
			}
			fixture.Frame.Body["shcode"] = "000000"
			if s.auctionFrame(context.Background(), 1, tr, fixture.Frame.Header, fixture.Frame.Body, now) {
				t.Fatal("wrong shcode")
			}
			fixture.Frame.Body["shcode"] = code
			if tr == "UYS" {
				fixture.Frame.Body["ex_shcode"] = "U000000"
				if s.auctionFrame(context.Background(), 1, tr, fixture.Frame.Header, fixture.Frame.Body, now) {
					t.Fatal("wrong ex_shcode")
				}
				fixture.Frame.Body["ex_shcode"] = "U" + code
				fixture.Frame.Header["tr_key"] = "U" + code
				if s.auctionFrame(context.Background(), 1, tr, fixture.Frame.Header, fixture.Frame.Body, now) {
					t.Fatal("missing padding")
				}
			}
		})
	}
}

type auctionRoundTripper func(*http.Request) (*http.Response, error)

func (f auctionRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestN13U10OverrideProjectionSurvivesFeedSessionPublication(t *testing.T) {
	payload := `{"basis":"confirmed","calendar_state":"KnownOpen","market_trading_date":"20260925","venues":{"krx":{"state":"KnownOpen","phase":"opening_auction"}},"auction_windows":{"krx":[{"phase":"opening_auction","start":"2026-09-25T09:30:00+09:00","end":"2026-09-25T10:00:00+09:00"}]},"next_boundary":{"krx":"2026-09-25T10:00:00+09:00"}}`
	client := &http.Client{Transport: auctionRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	state := readOrderSession(context.Background(), client, "http://fixture.invalid/order-session", testkit.KST(2026, time.September, 25, 9, 45, 0), kstZone)
	raw, _ := json.Marshal(state)
	var published SessionState
	_ = json.Unmarshal(raw, &published)
	if !published.InAuction || !published.Tradeable || published.NextBoundary["krx"].Format("15:04:05") != "10:00:00" {
		t.Fatal(string(raw))
	}
	s, _ := auctionTestShard()
	s.domesticSession = func() SessionState { return published }
	sub := Sub{"YS3", "005930"}
	beginTestAuction(t, s, sub, 1, testkit.KST(2026, time.September, 25, 9, 44, 59))
	if !testAuctionFrame(s, sub, 1, "094500", testkit.KST(2026, time.September, 25, 9, 45, 0)) {
		t.Fatal("override lost")
	}
	if testAuctionFrame(s, sub, 1, "085000", testkit.KST(2026, time.September, 25, 9, 45, 0)) {
		t.Fatal("old phase frame")
	}
	s.maintainAuctions(context.Background(), testkit.KST(2026, time.September, 25, 10, 0, 0))
	if s.auction.active[sub].Fields["expected_price"] != "70000" {
		t.Fatal("calendar edge hid observation")
	}
	published.CalendarState = "Unknown"
	s.maintainAuctions(context.Background(), testkit.KST(2026, time.September, 25, 10, 0, 1))
	if s.auction.active[sub].Fields["expected_price"] != "70000" {
		t.Fatal("unknown calendar hid observation")
	}
}

func TestN13U10AtomicLuaOrderingOffline(t *testing.T) {
	output, err := exec.Command("python3", "testdata/auction/check_lua.py").CombinedOutput()
	t.Log(string(output))
	if err != nil {
		t.Fatalf("atomic script check failed/unavailable: %v", err)
	}
}

// Exercise the actual paced writer with in-memory net.Pipe, no listening socket.
func TestN13U10WriterSerialReleaseAndNoACKResend(t *testing.T) {
	clientSide, serverSide := net.Pipe()
	defer serverSide.Close()
	type request struct {
		Kind string
		Sub  Sub
	}
	requests := make(chan request, 16)
	serverErr := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(serverSide)
		req, err := http.ReadRequest(reader)
		if err != nil {
			serverErr <- err
			return
		}
		sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		if _, err = fmt.Fprintf(serverSide, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:])); err != nil {
			serverErr <- err
			return
		}
		for {
			var head [2]byte
			if _, err := io.ReadFull(reader, head[:]); err != nil {
				return
			}
			length := int(head[1] & 127)
			if length == 126 {
				var ext [2]byte
				if _, err := io.ReadFull(reader, ext[:]); err != nil {
					return
				}
				length = int(binary.BigEndian.Uint16(ext[:]))
			}
			if length == 127 || head[1]&128 == 0 {
				serverErr <- fmt.Errorf("unexpected test frame")
				return
			}
			var mask [4]byte
			if _, err := io.ReadFull(reader, mask[:]); err != nil {
				return
			}
			body := make([]byte, length)
			if _, err := io.ReadFull(reader, body); err != nil {
				return
			}
			for i := range body {
				body[i] ^= mask[i%4]
			}
			var packet struct {
				Header map[string]string
				Body   map[string]string
			}
			if err := json.Unmarshal(body, &packet); err != nil {
				serverErr <- err
				return
			}
			requests <- request{packet.Header["tr_type"], Sub{packet.Body["tr_cd"], packet.Body["tr_key"]}}
		}
	}()
	endpoint, _ := url.Parse("ws://offline.invalid/socket")
	conn, _, err := websocket.NewClient(clientSide, endpoint, nil, 1024, 1024)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s, _ := auctionTestShard()
	s.kinds = nil
	s.regInterval = time.Millisecond
	a, b := Sub{"YS3", "005930"}, Sub{"YS3", "000660"}
	s.auction.selected = []Sub{a, b}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.register(ctx, conn, 1) }()
	take := func(want request) {
		t.Helper()
		select {
		case got := <-requests:
			if got != want {
				t.Fatalf("got %+v want %+v", got, want)
			}
		case err := <-serverErr:
			t.Fatal(err)
		case <-time.After(testWaitLimit(t)):
			t.Fatal("writer timeout")
		}
	}
	take(request{"3", a})
	take(request{"3", b})
	s.auctionACK(ctx, 1, "YS3", "99999", time.Now())
	s.wakeRegistrations()
	select {
	case got := <-requests:
		t.Fatal("error ACK auto resend", got)
	case <-time.After(60 * time.Millisecond):
	}
	s.auction.mu.Lock()
	s.auction.selected = []Sub{b}
	s.auction.mu.Unlock()
	s.wakeRegistrations()
	take(request{"4", a})
	// A new UYS channel is independent of the YS3 backoff.
	c := Sub{"UYS", "U005930   "}
	s.auction.mu.Lock()
	s.auction.selected = []Sub{a, b, c}
	s.auction.mu.Unlock()
	s.wakeRegistrations()
	take(request{"3", c})
	// The backoff is tested separately; make this timing-independent ordering test eligible now.
	s.auction.mu.Lock()
	s.auction.retry["YS3"] = auctionRetry{}
	s.auction.selected = []Sub{a, b}
	s.auction.mu.Unlock()
	s.wakeRegistrations()
	take(request{"4", c})
	take(request{"3", a})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("writer did not stop")
	}
	s.auction.mu.Lock()
	defer s.auction.mu.Unlock()
	if s.auction.active[a].Boundary.IsZero() {
		t.Fatal("same-connection boundary missing")
	}
}
func TestN13U10AmbiguousReactivationStaysUnconfirmedUntilReconnect(t *testing.T) {
	s, _ := auctionTestShard()
	sub := Sub{"YS3", "005930"}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	beginTestAuction(t, s, sub, 1, now)
	s.retireAuction(context.Background(), sub, "selection_changed")
	beginTestAuction(t, s, sub, 1, now.Add(time.Second))
	if testAuctionFrame(s, sub, 1, "bad", now.Add(time.Second)) {
		t.Fatal("bad time accepted")
	}
	if s.auction.active[sub].Fields["reason"] != "reactivation_ambiguous" {
		t.Fatal(s.auction.active[sub].Fields)
	}
	if testAuctionFrame(s, sub, 1, "085010", now.Add(10*time.Second)) {
		t.Fatal("ambiguous activation recovered before reconnect")
	}
	s.endAuctions(context.Background(), 1)
	beginTestAuction(t, s, sub, 2, now.Add(10*time.Second))
	if !testAuctionFrame(s, sub, 2, "085010", now.Add(10*time.Second)) {
		t.Fatal("new connection failed")
	}
}

func TestN13U10ImmediateACKSerializedWithActivation(t *testing.T) {
	s, _ := auctionTestShard()
	sub := Sub{"YS3", "005930"}
	ctx := context.Background()
	// Existing counters/backoff must survive the first activation allocation.
	s.auctionACK(ctx, 1, "UYS", "99999", time.Now())
	ackStarted, ackDone := make(chan struct{}), make(chan struct{})
	err := s.sendAuctionRegistration(ctx, sub, 1, func() error {
		go func() {
			close(ackStarted)
			s.auctionACK(ctx, 1, "YS3", "99999", time.Now())
			close(ackDone)
		}()
		<-ackStarted
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-ackDone
	if s.auction.active[sub].Fields["reason"] != "provider_error_ack" {
		t.Fatal("immediate ACK lost before activation", s.auction.active[sub].Fields)
	}
	if s.auction.acks["1:UYS"].Errors != 1 || s.auction.retry["UYS"].Failures != 1 {
		t.Fatal("first activation erased counters/backoff")
	}
}

func TestAuctionReceivedValuesSurviveMissingAndClosedCalendar(t *testing.T) {
	for _, calendar := range []string{"Unknown", "KnownClosed"} {
		t.Run(calendar, func(t *testing.T) {
			s, state := auctionTestShard()
			*state = SessionState{CalendarState: calendar}
			now := testkit.KST(2026, time.September, 25, 8, 50, 0)
			sub := Sub{"YS3", "005930"}
			beginTestAuction(t, s, sub, 1, now)
			if !testAuctionFrame(s, sub, 1, "085000", now) {
				t.Fatal("received frame hidden")
			}
			s.maintainAuctions(context.Background(), now.Add(time.Minute))
			f := s.auction.active[sub].Fields
			if f["state"] != "available" || f["expected_price"] != "70000" || f["expected_volume"] != "0" {
				t.Fatalf("received values lost: %v", f)
			}
		})
	}
}
