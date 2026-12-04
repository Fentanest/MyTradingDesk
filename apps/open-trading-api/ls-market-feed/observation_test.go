package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

// N16-A0 exercises the real receive, Redis pipeline, Lua invocation, roller and
// health paths against local fixtures. Success in one path cannot stand in for
// another. Broker sockets and Redis servers are deliberately never contacted.
// The retained original LS examples are independent of normalization code.
type observationFrame struct {
	TR       string `json:"tr"`
	Response struct {
		Header map[string]any `json:"header"`
		Body   map[string]any `json:"body"`
	} `json:"response"`
}

func observationFrames(t *testing.T) []observationFrame {
	t.Helper()
	raw, err := os.ReadFile("testdata/observation/ls-frames.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Frames []observationFrame `json:"frames"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Frames) != 10 {
		t.Fatalf("fixture selection=%d, want 10", len(fixture.Frames))
	}
	return fixture.Frames
}
func observationFixture(t *testing.T, tr string) observationFrame {
	t.Helper()
	for _, f := range observationFrames(t) {
		if f.TR == tr {
			return f
		}
	}
	t.Fatal("missing fixture", tr)
	return observationFrame{}
}
func observationTestStore() *observationStore {
	var tick atomic.Int64
	base := time.Date(2026, 9, 5, 10, 0, 0, 123456789, time.FixedZone("KST", 9*3600))
	return newObservationStoreWithClock(func() time.Time { return base.Add(time.Duration(tick.Add(1)) * time.Nanosecond) })
}
func observationRegister(s *observationStore, shard int, gen uint64, code, tr string) observationRef {
	return s.PrepareRegistration(shard, gen, Sub{tr, code}, "unified", []Symbol{{Market: "kospi", Shcode: code}})[0]
}
func observationRecordCopy(t *testing.T, s *observationStore, ref observationRef) observationRecord {
	t.Helper()
	s.mu.RLock()
	defer s.mu.RUnlock()
	r := s.records[ref.id]
	if r == nil {
		t.Fatal("record not retained", ref)
	}
	return *r
}
func observationQueryFor(market, codes string) url.Values {
	return url.Values{"observations": {"1"}, "market": {market}, "codes": {codes}}
}

// Redis hooks intercept actual production calls, including the whole Lua input
// vector. An accidental network fallthrough fails before dialing any server.
type observationRedisHook struct {
	mu            sync.Mutex
	pipelineErr   error
	flushErr      error
	flushResult   []any
	flushes       [][]any
	pipelineCalls int
	published     []string
	statusRows    map[string]string
	statusErr     error
}

func (h *observationRedisHook) DialHook(redis.DialHook) redis.DialHook {
	return func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("test attempted Redis network access")
	}
}
func (h *observationRedisHook) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch cmd.Name() {
		case "hget":
			if h.statusErr != nil {
				cmd.SetErr(h.statusErr)
				return h.statusErr
			}
			if row, ok := h.statusRows[fmt.Sprint(cmd.Args()[2])]; ok {
				cmd.(*redis.StringCmd).SetVal(row)
				return nil
			}
			cmd.SetErr(redis.Nil)
			return redis.Nil
		case "evalsha", "eval":
			args := append([]any(nil), cmd.Args()...)
			if fmt.Sprint(args[3]) == viActiveKey {
				// Ordering is exercised by the Redis-backed VI tests.
				cmd.(*redis.Cmd).SetVal(int64(1))
				return nil
			}
			if fmt.Sprint(args[3]) == marketStatusKey {
				// Market-status merge script: the mock echoes the incoming row.
				row := fmt.Sprint(args[5])
				if h.statusRows == nil {
					h.statusRows = map[string]string{}
				}
				h.statusRows[fmt.Sprint(args[4])] = row
				cmd.(*redis.Cmd).SetVal(row)
				return nil
			}
			if raw, ok := args[4].([]byte); ok {
				args[4] = append([]byte(nil), raw...)
			}
			h.flushes = append(h.flushes, args)
			cmd.(*redis.Cmd).SetVal(h.flushResult)
			cmd.SetErr(h.flushErr)
			return h.flushErr
		case "ping":
			cmd.(*redis.StatusCmd).SetVal("PONG")
			return nil
		default:
			return fmt.Errorf("unexpected Redis single command: %s", cmd.Name())
		}
	}
}
func (h *observationRedisHook) ProcessPipelineHook(redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.pipelineCalls++
		for _, cmd := range cmds {
			if cmd.Name() == "publish" {
				h.published = append(h.published, fmt.Sprint(cmd.Args()[1])+"|"+fmt.Sprint(cmd.Args()[2]))
			}
			cmd.SetErr(h.pipelineErr)
		}
		return h.pipelineErr
	}
}
func observationTestBus(t *testing.T, s *observationStore) (*RedisBus, *observationRedisHook) {
	t.Helper()
	h := &observationRedisHook{flushResult: []any{"append", int64(1), int64(0), int64(0)}}
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	rdb.AddHook(h)
	t.Cleanup(func() { _ = rdb.Close() })
	return &RedisBus{rdb: rdb, roller: newMinuteRollerWithObservations(rdb, s), observations: s}, h
}
func observationPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if e == nil {
			accepted <- c
		}
	}))
	t.Cleanup(server.Close)
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-accepted
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	return client, peer
}
func observationDeliver(t *testing.T, shard *Shard, gen uint64, frames ...any) {
	t.Helper()
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- shard.receive(context.Background(), client, gen) }()
	for _, frame := range frames {
		if e := peer.WriteJSON(frame); e != nil {
			t.Fatal(e)
		}
	}
	_ = peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("local receive did not stop")
	}
}

func TestObservationFactsSeparateSentReceivedPersisted(t *testing.T) {
	t.Run("wire_uses_exact_utc_nanos_and_nulls", func(t *testing.T) {
		s := observationTestStore()
		ref := observationRegister(s, 0, s.BeginGeneration(0), "005930", "US3")
		s.MarkWriteStarted([]observationRef{ref})
		r := observationRecordCopy(t, s, ref)
		wire := observationRecordWire(&r)
		// New connection-start/request facts consume two clock samples before the write.
		if wire.WriteStartedAt == nil || *wire.WriteStartedAt != "2026-09-05T01:00:00.123456792Z" {
			t.Fatal("timestamp unit/zone/precision", wire.WriteStartedAt)
		}
		raw, _ := json.Marshal(wire)
		for _, field := range []string{"write_completed_at", "first_valid_received_at", "first_candle_persist_accepted_at", "ended_at", "end_reason", "write_error_at", "write_error_kind"} {
			if !bytes.Contains(raw, []byte(`"`+field+`":null`)) {
				t.Fatal("missing fact must be null", field)
			}
		}
		if !bytes.Contains(raw, []byte(`"shard_id":0`)) {
			t.Fatal("zero shard identity omitted")
		}
	})
	t.Run("original_payload_families_and_malformed_frames", func(t *testing.T) {
		for _, f := range observationFrames(t) {
			t.Run(f.TR, func(t *testing.T) {
				body := f.Response.Body
				code := codeFromFrame(f.TR, f.Response.Header, body)
				market := "kospi"
				if f.TR == "K3_" || f.TR == "HA_" {
					market = "kosdaq"
				}
				if isOverseasTR(f.TR) {
					market = "us-amex"
				}
				var snap map[string]string
				if observationChannelForTR(f.TR) == "trade" {
					snap = normalizeTrade(code, market, body, krSessionStamp("본장"), "unified")
				} else {
					snap = normalizeQuote(code, market, body, "unified")
				}
				if !validObservationPayload(f.TR, body, snap) {
					t.Fatalf("preserved %s fixture rejected", f.TR)
				}
				body["price"] = "NaN"
				if observationChannelForTR(f.TR) == "trade" && validObservationPayload(f.TR, body, snap) {
					t.Fatal("raw NaN accepted using old normalized price")
				}
				if observationChannelForTR(f.TR) == "quote" {
					body["offerrem1"] = "garbage"
					snap = normalizeQuote(code, market, body, "unified")
					if validObservationPayload(f.TR, body, snap) {
						t.Fatal("normalization's zero fallback became receive evidence")
					}
				}
			})
		}
		for _, tr := range []string{"JIF", "VI_", "UBT", "UNKNOWN"} {
			if observationChannelForTR(tr) != "unverified_payload" {
				t.Fatal(tr)
			}
		}
		for _, clock := range []string{"250000", "126000", "125960", "123456bad", "", "NaN"} {
			if validHHMMSS(clock) {
				t.Fatal("invalid time", clock)
			}
		}
	})
	t.Run("write_receive_order_and_keyless_ack_quote_only", func(t *testing.T) {
		s := observationTestStore()
		bus, _ := observationTestBus(t, s)
		gen := s.BeginGeneration(0)
		sym := Symbol{Shcode: "005930", Market: "kospi"}
		trade := s.PrepareRegistration(0, gen, Sub{"US3", "U005930   "}, "unified", []Symbol{sym})[0]
		quote := s.PrepareRegistration(0, gen, Sub{"UH1", "U005930   "}, "unified", []Symbol{sym})[0]
		s.MarkWriteStarted([]observationRef{trade, quote})
		shard := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "fixture", []Symbol{sym}, bus, func() string { return "본장" }, false)
		shard.quotes.setLive(symbolIdentityKey(sym), true)
		ack := map[string]any{"header": map[string]string{"tr_cd": "US3", "rsp_cd": "00000"}}
		observationDeliver(t, shard, gen, ack, observationFixture(t, "UH1").Response)
		tr := observationRecordCopy(t, s, trade)
		qr := observationRecordCopy(t, s, quote)
		if !tr.FirstValidReceivedAt.IsZero() || !tr.FirstPersistAcceptedAt.IsZero() || qr.FirstValidReceivedAt.IsZero() || !qr.FirstPersistAcceptedAt.IsZero() {
			t.Fatal("ACK/quote contaminated trade facts")
		}
		// Receive can win the race against the writer's success callback.
		observationDeliver(t, shard, gen, observationFixture(t, "US3").Response)
		before := observationRecordCopy(t, s, trade)
		s.MarkWriteCompleted([]observationRef{trade, quote})
		after := observationRecordCopy(t, s, trade)
		if before.FirstValidReceivedAt.IsZero() || before.FirstPersistAcceptedAt.IsZero() || !after.FirstValidReceivedAt.Before(after.WriteCompletedAt) {
			t.Fatalf("independent event ordering: %+v", after)
		}
		observationDeliver(t, shard, gen, observationFixture(t, "US3").Response)
		final := observationRecordCopy(t, s, trade)
		if final.FirstValidReceivedAt != before.FirstValidReceivedAt || final.FirstPersistAcceptedAt != before.FirstPersistAcceptedAt {
			t.Fatal("first timestamps moved")
		}
		// Wrong echo key and absent body symbol are not guessed from header text.
		other := observationRegister(s, 0, gen, "000001", "US3")
		frame := observationFixture(t, "US3")
		frame.Response.Body["shcode"] = "000001"
		observationDeliver(t, shard, gen, frame.Response)
		if !observationRecordCopy(t, s, other).FirstValidReceivedAt.IsZero() {
			t.Fatal("wrong registration echo attributed")
		}
		delete(frame.Response.Body, "shcode")
		snap := normalizeTrade("005930", "kospi", frame.Response.Body, krSessionStamp("본장"), "unified")
		if validObservationPayload("US3", frame.Response.Body, snap) {
			t.Fatal("header-inferred symbol accepted")
		}
	})
	t.Run("pipeline_and_lua_outcomes_are_independent", func(t *testing.T) {
		for _, tc := range []struct {
			name                  string
			pipelineErr, flushErr error
			result                []any
			accepted              bool
		}{
			{"pipeline_failure_candle_append", errors.New("pipeline failure"), nil, []any{"append", int64(1), int64(0), int64(0)}, true},
			{"pipeline_success_candle_update", nil, nil, []any{"update", int64(1), int64(0), int64(0)}, true},
			{"pipeline_success_candle_timeout", nil, context.DeadlineExceeded, nil, false},
			{"redis_nil_even_with_success_shape", nil, redis.Nil, []any{"append", int64(1), int64(0), int64(0)}, false},
			{"stale", nil, nil, []any{"stale", int64(1), int64(0), int64(0)}, false},
			{"malformed", nil, nil, []any{"append", "1", int64(0), int64(0)}, false},
			{"unknown_mode", nil, nil, []any{"bogus", int64(1), int64(0), int64(0)}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := observationTestStore()
				gen := s.BeginGeneration(0)
				ref := observationRegister(s, 0, gen, "SOXL", "GSC")
				owner := s.MarkValidReceived(0, gen, "kospi", "SOXL", "GSC", "trade")
				bus, h := observationTestBus(t, s)
				h.pipelineErr, h.flushErr, h.flushResult = tc.pipelineErr, tc.flushErr, tc.result
				f := observationFixture(t, "GSC")
				snap := normalizeTrade("SOXL", "us-amex", f.Response.Body, usSessionFromFrame(f.Response.Body), "unified")
				err := bus.publishTickObserved(context.Background(), snap, owner)
				if !errors.Is(err, tc.pipelineErr) {
					t.Fatal("original publish error changed", err)
				}
				r := observationRecordCopy(t, s, ref)
				if r.FirstPersistAcceptedAt.IsZero() == tc.accepted {
					t.Fatalf("persist accepted=%v record=%+v", tc.accepted, r)
				}
				if len(h.flushes) != 1 || h.pipelineCalls != 1 {
					t.Fatalf("calls flush=%d pipeline=%d", len(h.flushes), h.pipelineCalls)
				}
				if s.pipelineSuccesses.Load()+s.pipelineFailures.Load() != 1 {
					t.Fatal("pipeline counter")
				}
			})
		}
	})
}

func TestObservationGenerationLifecycle(t *testing.T) {
	t.Run("late_old_callbacks_and_boot_reset", func(t *testing.T) {
		s := observationTestStore()
		a := s.BeginGeneration(0)
		old := observationRegister(s, 0, a, "005930", "US3")
		s.MarkValidReceived(0, a, "kospi", "005930", "US3", "trade")
		s.EndGeneration(0, a, "context_canceled")
		b := s.BeginGeneration(0)
		current := observationRegister(s, 0, b, "005930", "US3")
		if b <= a {
			t.Fatal("generation did not increase")
		}
		s.MarkPersistAccepted(old)
		s.MarkWriteCompleted([]observationRef{old})
		if !s.MarkValidReceived(0, a, "kospi", "005930", "US3", "trade").single() {
			// Ended generations reject new receive; their in-flight flush is still owned.
		} else {
			t.Fatal("ended generation accepted a new frame")
		}
		oldRecord := observationRecordCopy(t, s, old)
		newRecord := observationRecordCopy(t, s, current)
		if oldRecord.FirstPersistAcceptedAt.IsZero() || !newRecord.FirstPersistAcceptedAt.IsZero() || oldRecord.EndedAt.IsZero() {
			t.Fatal("late callback moved owner")
		}
		reset := observationTestStore()
		resetGen := reset.BeginGeneration(0)
		resetRef := observationRegister(reset, 0, resetGen, "005930", "US3")
		reset.MarkPersistAccepted(old)
		if reset.bootID == s.bootID || len(reset.bootID) != 36 || !observationRecordCopy(t, reset, resetRef).FirstPersistAcceptedAt.IsZero() {
			t.Fatal("boot identity collision")
		}
		health := reset.Health(observationQueryFor("kospi", "000001"))
		if health["previous_process_records"] != "not_retained" {
			t.Fatal("restart lost history mislabeled")
		}
		// Contend receive and end; after EndGeneration returns, no receipt may start.
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					s.MarkValidReceived(0, b, "kospi", "005930", "US3", "trade")
				}
			}()
		}
		s.EndGeneration(0, b, "read_error")
		wg.Wait()
		before := observationRecordCopy(t, s, current)
		for i := 0; i < 100; i++ {
			if s.MarkValidReceived(0, b, "kospi", "005930", "US3", "trade").single() {
				t.Fatal("received after end")
			}
		}
		if observationRecordCopy(t, s, current).FirstValidReceivedAt != before.FirstValidReceivedAt {
			t.Fatal("late receipt moved first")
		}
	})
	t.Run("AddSymbols_preserves_existing_registration", func(t *testing.T) {
		s := observationTestStore()
		bus, _ := observationTestBus(t, s)
		gen := s.BeginGeneration(0)
		symbol := Symbol{Market: "kospi", Shcode: "005930"}
		shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "unified"}, "fixture", []Symbol{symbol}, bus, func() string { return "본장" }, false)
		client, peer := observationPair(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() { shard.register(ctx, client, gen); close(done) }()
		_ = peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
		if _, _, e := peer.ReadMessage(); e != nil {
			t.Fatal(e)
		}
		first := s.MarkValidReceived(0, gen, "kospi", "005930", "US3", "trade")
		before := observationRecordCopy(t, s, first)
		if n := shard.AddSymbols([]Symbol{symbol, {Market: "kospi", Shcode: "000660"}}); n != 1 {
			t.Fatal("AddSymbols", n)
		}
		if _, _, e := peer.ReadMessage(); e != nil {
			t.Fatal(e)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("writer did not stop")
		}
		if len(s.records) != 2 {
			t.Fatalf("records=%d", len(s.records))
		}
		if after := observationRecordCopy(t, s, first); after.FirstValidReceivedAt != before.FirstValidReceivedAt || after.RegistrationRevision != before.RegistrationRevision {
			t.Fatal("AddSymbols moved old fact")
		}
	})
	t.Run("writer_failure_terminates_reader_with_typed_error", func(t *testing.T) {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprint(enabled), func(t *testing.T) {
				var s *observationStore
				gen := uint64(0)
				if enabled {
					s = observationTestStore()
					gen = s.BeginGeneration(0)
				}
				bus, _ := observationTestBus(t, s)
				shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "unified"}, "fixture", []Symbol{{Market: "kospi", Shcode: "005930"}}, bus, func() string { return "본장" }, false)
				client, peer := observationPair(t)
				defer peer.Close()
				// An expired write deadline fails the writer while the read half is healthy.
				_ = client.SetWriteDeadline(time.Now().Add(-time.Second))
				err := shard.register(context.Background(), client, gen)
				var typed *registrationWriteError
				if !errors.As(err, &typed) || typed.Kind != "authority_unavailable" {
					t.Fatal("writer error was not terminal typed unavailable", err)
				}
				if enabled {
					if len(s.records) != 1 {
						t.Fatal("missing write intent")
					}
					for _, r := range s.records {
						if r.WriteErrorAt.IsZero() || r.WriteStartedAt.IsZero() || !r.WriteCompletedAt.IsZero() || !r.EndedAt.IsZero() {
							t.Fatal("writer failure facts", r)
						}
					}
					if s.passiveWriterTerminalErrors.Load() != 1 {
						t.Fatal("missing terminal writer counter")
					}
				}
			})
		}
	})
	t.Run("serve_context_cancel_closes_generation", func(t *testing.T) {
		registered := make(chan struct{})
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if e != nil {
				return
			}
			defer c.Close()
			_, _, e = c.ReadMessage()
			if e == nil {
				close(registered)
			}
			<-release
		}))
		defer server.Close()
		defer close(release)
		s := observationTestStore()
		bus, _ := observationTestBus(t, s)
		cfg := Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http"), FeedMode: "unified", Subscribe: []string{"trade"}}
		shard := NewShard(0, cfg, "fixture", []Symbol{{Market: "kospi", Shcode: "005930"}}, bus, func() string { return "본장" }, false)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- shard.serve(ctx) }()
		select {
		case <-registered:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("no registration")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("serve stuck")
		}
		s.mu.RLock()
		defer s.mu.RUnlock()
		if len(s.generations) != 0 || s.activeRecords != 0 || s.closedRecords != 1 {
			t.Fatalf("generation not closed: active=%d closed=%d", s.activeRecords, s.closedRecords)
		}
		for _, r := range s.records {
			if r.EndReason != "context_canceled" || r.EndedAt.IsZero() {
				t.Fatal("wrong close fact")
			}
		}
	})
	t.Run("ambiguous_and_unverified_intents", func(t *testing.T) {
		s := observationTestStore()
		gen := s.BeginGeneration(0)
		shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "unified"}, "fixture", []Symbol{
			{Market: "kospi", Shcode: "005930", RealtimeKey: "shared"},
			{Market: "kospi", Shcode: "000660", RealtimeKey: "shared"},
		}, nil, func() string { return "본장" }, false)
		sub := Sub{"US3", "shared"}
		syms := shard.symbolsForRegistration(sub)
		if len(syms) != 2 {
			t.Fatal("did not retain original Symbol candidates")
		}
		refs := s.PrepareRegistration(0, gen, sub, "unified", syms)
		for _, ref := range refs {
			r := observationRecordCopy(t, s, ref)
			if r.Status != "ambiguous" || s.MarkValidReceived(0, gen, r.Market, r.Code, r.TR, r.Channel).single() {
				t.Fatal("ambiguous success")
			}
		}
		ref := observationRegister(s, 0, gen, "000001", "NEW_TR")
		if r := observationRecordCopy(t, s, ref); r.Status != "unverified_payload" || r.Channel != "unverified_payload" {
			t.Fatal("unknown TR was verified")
		}
		observationRegister(s, 0, gen, "000002", "US3")
		observationRegister(s, 0, gen, "000002", "US3")
		if s.MarkValidReceived(0, gen, "kospi", "000002", "US3", "trade").single() {
			t.Fatal("duplicate intent chose arbitrary registration")
		}
	})
	t.Run("retention_delta_and_late_callback", func(t *testing.T) {
		s := observationTestStore()
		gen := s.BeginGeneration(0)
		ref := observationRegister(s, 0, gen, "005930", "US3")
		size := s.payloadBytes
		s.recordByteLimit = size
		// The first timestamp grows the actual serialized payload beyond capacity.
		s.MarkWriteStarted([]observationRef{ref})
		s.MarkPersistAccepted(ref)
		if len(s.records) != 0 || s.payloadBytes != 0 || s.unavailableRecords != 1 || s.activeRecords != 0 {
			t.Fatal("delta accounting or resurrection")
		}
		h := s.Health(observationQueryFor("kospi", "005930"))
		raw, _ := json.Marshal(h)
		if !bytes.Contains(raw, []byte(`"status":"unavailable"`)) {
			t.Fatal("capacity failure mislabeled", string(raw))
		}
		s = observationTestStore()
		a := s.BeginGeneration(0)
		old := observationRegister(s, 0, a, "005930", "US3")
		s.EndGeneration(0, a, "read_error")
		s.recordByteLimit = s.payloadBytes + 10
		b := s.BeginGeneration(0)
		current := observationRegister(s, 0, b, "000660", "US3")
		if !current.single() || s.records[old.id] != nil || s.droppedRecords != 1 {
			t.Fatal("oldest closed record was not evicted")
		}
		s.MarkWriteCompleted([]observationRef{old})
		s.MarkPersistAccepted(old)
		if s.records[old.id] != nil {
			t.Fatal("evicted callback resurrected")
		}
		raw, _ = json.Marshal(s.Health(observationQueryFor("kospi", "005930")))
		if !bytes.Contains(raw, []byte(`"status":"not_retained"`)) {
			t.Fatal("eviction mislabeled")
		}
		// Ambiguous receive-index entries are bounded by retained records too.
		s = observationTestStore()
		gen = s.BeginGeneration(0)
		one := observationRegister(s, 0, gen, "005930", "US3")
		two := observationRegister(s, 0, gen, "005930", "US3")
		s.recordByteLimit = 1
		s.MarkWriteStarted([]observationRef{one, two})
		if len(s.records) != 0 || len(s.receiveIndex) != 0 {
			t.Fatal("ambiguous index outlived all retained records")
		}
	})
	t.Run("bounded_payload_sorted_health_and_http_envelope", func(t *testing.T) {
		s := observationTestStore()
		gen := s.BeginGeneration(0)
		// Same selector with different shard/axis identities fills the production cap.
		for i := 0; i < 20000; i++ {
			sub := Sub{"US3", fmt.Sprintf("U005930-%05d", i)}
			s.PrepareRegistration(0, gen, sub, []string{"unified", "nxt", "krx"}[i%3], []Symbol{{Market: "kospi", Shcode: "005930"}})
		}
		total := 0
		for _, r := range s.records {
			total += observationRecordSize(r)
		}
		if total != s.payloadBytes || total > observationRecordByteLimit || s.unavailableRecords == 0 {
			t.Fatalf("record cap: measured=%d accounted=%d unavailable=%d", total, s.payloadBytes, s.unavailableRecords)
		}
		indexed := 0
		for _, entry := range s.receiveIndex {
			indexed += entry.users
		}
		if indexed != len(s.records) {
			t.Fatal("receive index retention accounting", indexed, len(s.records))
		}
		base := s.Health(nil)
		if _, ok := base["observations"]; ok {
			t.Fatal("basic health serialized records")
		}
		query := observationQueryFor("kospi", "005930")
		h := s.Health(query)
		raw, _ := json.Marshal(h)
		if len(raw) > observationHealthByteLimit || h["truncated"] != true || h["returned"].(int) == 0 || h["matched"].(int) <= h["returned"].(int) {
			t.Fatalf("health cap: bytes=%d matched=%v returned=%v", len(raw), h["matched"], h["returned"])
		}
		for i := 0; i < 4; i++ {
			again, _ := json.Marshal(s.Health(query))
			if !bytes.Equal(raw, again) {
				t.Fatal("unstable identity sort")
			}
		}
		// Measure only map bucket allocations separately: values and keys refer to
		// existing retained state, so no record/string payload is charged twice.
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		recordMap := make(map[uint64]*observationRecord, len(s.records))
		for k, v := range s.records {
			recordMap[k] = v
		}
		indexMap := make(map[string]observationReceiveEntry, len(s.receiveIndex))
		for k, v := range s.receiveIndex {
			indexMap[k] = v
		}
		tombMap := make(map[string]string, len(s.droppedSelectors))
		for k, v := range s.droppedSelectors {
			tombMap[k] = v
		}
		runtime.ReadMemStats(&after)
		runtime.KeepAlive(recordMap)
		runtime.KeepAlive(indexMap)
		runtime.KeepAlive(tombMap)
		t.Logf("record_payload=%d health_added_area=%d matched=%v returned=%v unavailable=%d map_bucket_alloc_bytes=%d (Go runtime sample; record structs and string backing allocations excluded)", total, len(raw), h["matched"], h["returned"], s.unavailableRecords, after.TotalAlloc-before.TotalAlloc)
		bus, _ := observationTestBus(t, s)
		feed := &Feed{bus: bus}
		feed.setInitState("streaming", nil)
		shard := NewShard(0, Config{}, "fixture", nil, bus, func() string { return "본장" }, false)
		shard.connected.Store(true)
		shards := []*Shard{shard}
		feed.shards.Store(&shards)
		mux := http.NewServeMux()
		mux.HandleFunc("/health", feed.readyHealthHandler)
		mux.HandleFunc("/health/ready", feed.readyHealthHandler)
		mux.HandleFunc("/health/live", feed.liveHealthHandler)
		for _, ready := range []bool{true, false} {
			shard.connected.Store(ready)
			for _, path := range []string{"/health", "/health/ready", "/health/live"} {
				baseline := httptest.NewRecorder()
				mux.ServeHTTP(baseline, httptest.NewRequest("GET", path, nil))
				var original map[string]any
				if e := json.Unmarshal(baseline.Body.Bytes(), &original); e != nil {
					t.Fatal(e)
				}
				for _, query := range []string{"?observations=1&market=kospi&codes=005930", "?observations=1&market=bad&codes=005930", "?observations=2"} {
					response := httptest.NewRecorder()
					mux.ServeHTTP(response, httptest.NewRequest("GET", path+query, nil))
					var detail map[string]any
					if e := json.Unmarshal(response.Body.Bytes(), &detail); e != nil {
						t.Fatal(e)
					}
					if response.Code != baseline.Code {
						t.Fatal("query changed HTTP status")
					}
					for key, value := range original {
						if !reflect.DeepEqual(detail[key], value) {
							t.Fatal("query changed original envelope", key)
						}
					}
					if strings.Contains(query, "bad") || strings.Contains(query, "=2") {
						if detail["observation_status"] != "invalid_query" {
							t.Fatal("invalid query mislabeled")
						}
					}
				}
			}
		}
		for _, codes := range []string{"", strings.Repeat("A", 4097), "A,B,C,D,E,F,G,H,I,J,K,L,M,N,O,P,Q,R,S,T,U"} {
			if parseObservationQuery(observationQueryFor("us-nasdaq", codes)).valid {
				t.Fatal("invalid selector admitted")
			}
		}
		q := parseObservationQuery(observationQueryFor("us-nasdaq", " aapl, AAPL,msft "))
		if !q.valid || !reflect.DeepEqual(q.codes, []string{"AAPL", "MSFT"}) {
			t.Fatal("canonical selector normalization")
		}
	})
}

func TestObservationLeavesCandleAndCorrectionUnchanged(t *testing.T) {
	t.Run("same_fixture_same_lua_and_candle_payload", func(t *testing.T) {
		s := observationTestStore()
		gen := s.BeginGeneration(0)
		ref := observationRegister(s, 0, gen, "SOXL", "GSC")
		s.MarkValidReceived(0, gen, "kospi", "SOXL", "GSC", "trade")
		enabled, on := observationTestBus(t, s)
		disabled, off := observationTestBus(t, nil)
		// Reuse one normalized preserved frame so volatile recv_ts is identical.
		f := observationFixture(t, "GSC")
		snap := normalizeTrade("SOXL", "us-amex", f.Response.Body, usSessionFromFrame(f.Response.Body), "unified")
		for _, bus := range []*RedisBus{enabled, disabled} {
			bus.MarkCandleCaptureStart(context.Background(), "SOXL", time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC))
		}
		if e := enabled.publishTickObserved(context.Background(), snap, ref); e != nil {
			t.Fatal(e)
		}
		if e := disabled.PublishTick(context.Background(), snap); e != nil {
			t.Fatal(e)
		}
		if !reflect.DeepEqual(on.flushes, off.flushes) || !reflect.DeepEqual(on.published, off.published) {
			t.Fatal("observation changed Lua arguments or tick payload")
		}
		if len(on.flushes) != 1 {
			t.Fatal("fixture did not reach Lua")
		}
		var bar map[string]any
		if e := json.Unmarshal(on.flushes[0][4].([]byte), &bar); e != nil {
			t.Fatal(e)
		}
		for _, k := range []string{"ts", "o", "h", "l", "c", "v", "s", "capture_coverage", "finality", "source"} {
			if _, ok := bar[k]; !ok {
				t.Fatal("fixture does not cover", k)
			}
		}
		for _, k := range []string{"observation", "process_boot_id", "socket_generation", "observedTrade"} {
			if _, ok := bar[k]; ok {
				t.Fatal("sidecar leaked into candle", k)
			}
		}
		t.Logf("unchanged Lua key=%v args=%d candle=%s; gateway correction fixture is executed separately by the canonical regression command", on.flushes[0][3], len(on.flushes[0]), on.flushes[0][4])
	})
	t.Run("previous_owner_mixed_and_unknown", func(t *testing.T) {
		quiet := log.Writer()
		log.SetOutput(io.Discard)
		defer log.SetOutput(quiet)
		s := observationTestStore()
		a := s.BeginGeneration(0)
		old := observationRegister(s, 0, a, "005930", "US3")
		s.MarkValidReceived(0, a, "kospi", "005930", "US3", "trade")
		bus, h := observationTestBus(t, s)
		roller := bus.roller
		at := time.Date(2026, 9, 4, 1, 0, 5, 0, time.UTC)
		h.flushErr = context.DeadlineExceeded
		roller.observeWithOwner(context.Background(), "005930", 100, 3, at, "regular", old)
		if !observationRecordCopy(t, s, old).FirstPersistAcceptedAt.IsZero() {
			t.Fatal("failed first flush accepted")
		}
		s.EndGeneration(0, a, "read_error")
		b := s.BeginGeneration(0)
		current := observationRegister(s, 0, b, "005930", "US3")
		s.MarkValidReceived(0, b, "kospi", "005930", "US3", "trade")
		// Alternate real Lua responses at the actual snapshot flush boundary.
		h.flushErr = nil
		hook := &observationSequenceHook{base: h, failForming: true}
		rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
		rdb.AddHook(hook)
		defer rdb.Close()
		roller.rdb = rdb
		roller.observeWithOwner(context.Background(), "005930", 101, 4, at.Add(time.Minute), "regular", current)
		if observationRecordCopy(t, s, old).FirstPersistAcceptedAt.IsZero() || !observationRecordCopy(t, s, current).FirstPersistAcceptedAt.IsZero() {
			t.Fatal("prev flush used new tick owner")
		}
		// A same-minute B/C mixture must not acquire either owner's persist fact.
		c := s.BeginGeneration(1)
		third := observationRegister(s, 1, c, "005930", "US3")
		s.MarkValidReceived(1, c, "kospi", "005930", "US3", "trade")
		roller.observeWithOwner(context.Background(), "005930", 102, 5, at.Add(time.Minute+time.Second), "regular", third)
		mixed := *roller.cur["005930"]
		hook.failForming = false
		roller.flush(context.Background(), "005930", &mixed)
		if !observationRecordCopy(t, s, current).FirstPersistAcceptedAt.IsZero() || !observationRecordCopy(t, s, third).FirstPersistAcceptedAt.IsZero() {
			t.Fatal("mixed owner attributed")
		}
		roller.observeWithOwner(context.Background(), "005930", 103, 6, at.Add(11*time.Minute), "regular", third)
		if observationRecordCopy(t, s, third).FirstPersistAcceptedAt.IsZero() {
			t.Fatal("next single-owner trade did not persist")
		}
		if mergeObservationOwner(current, observationRef{}).single() || mergeObservationOwner(observationRef{}, current).single() {
			t.Fatal("unknown contribution retained a single owner")
		}
	})
}

type observationSequenceHook struct {
	base        *observationRedisHook
	failForming bool
}

func (h *observationSequenceHook) DialHook(next redis.DialHook) redis.DialHook {
	return h.base.DialHook(next)
}
func (h *observationSequenceHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return h.base.ProcessPipelineHook(next)
}
func (h *observationSequenceHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	underlying := h.base.ProcessHook(next)
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "evalsha" || cmd.Name() == "eval" {
			var b minuteBar
			if e := json.Unmarshal(cmd.Args()[4].([]byte), &b); e != nil {
				return e
			}
			h.base.flushErr = nil
			if h.failForming && b.Finality == "forming" {
				h.base.flushErr = context.DeadlineExceeded
			}
		}
		return underlying(ctx, cmd)
	}
}
