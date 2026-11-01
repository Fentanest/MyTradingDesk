package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestMinuteControlAnchorLifetimeOwnerAndCancelRace(t *testing.T) {
	now := time.Now()
	s := &WebSessions{now: func() time.Time { return now }}
	session := &WebSession{minuteOwner: minuteID(), minuteAnchors: map[string]time.Time{"anchor": now.Add(-19 * time.Second)}}
	stamp := session.minuteAnchors["anchor"].UnixMilli()
	q := minuteInput{RequestID: minuteID(), AnchorID: "anchor", Elapsed: 18000, RTT: 100, Started: stamp + 17900, Deadline: stamp + 37900}
	e, err := minuteRegister(s, session, q, false)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	delete(session.minuteAnchors, "anchor")
	if got, err := minuteRegister(s, session, q, true); err != nil || got != e {
		t.Fatal("registered cancel depended on expired anchor", err)
	}
	altered := q
	altered.Deadline++
	if _, err := minuteRegister(s, session, altered, true); err == nil {
		t.Fatal("deadline extension accepted")
	}
	other := &WebSession{minuteOwner: minuteID(), minuteAnchors: map[string]time.Time{}}
	if _, err := minuteRegister(s, other, q, true); err == nil {
		t.Fatal("other session cancelled owner")
	}
	session.minuteAnchors["fresh"] = now
	q = minuteInput{RequestID: minuteID(), AnchorID: "fresh", RTT: 100, Elapsed: -100, Started: now.UnixMilli() - 200, Deadline: now.UnixMilli() + 19800}
	first, err := minuteRegister(s, session, q, true)
	if err != nil {
		t.Fatal(err)
	}
	if first.ctx.Err() == nil {
		t.Fatal("cancel-first gate remained open")
	}
	if _, err := minuteRegister(s, session, q, false); err == nil {
		t.Fatal("late read restarted cancelled key")
	}
	q.RequestID = minuteID()
	q.Started = now.Add(-21 * time.Second).UnixMilli()
	q.Deadline = q.Started + 20000
	if _, err := minuteRegister(s, session, q, true); err == nil {
		t.Fatal("expired input registered")
	}
	if _, present, err := minuteQuery("request_id=x&request_id=y"); !present || err == nil {
		t.Fatal("partial/duplicate query became legacy")
	}
	// A transport already through the gate may finish; stop waits for that dispatch and bars the next one.
	ctx, cancel := context.WithCancel(context.Background())
	gate := &minuteEntry{ctx: ctx, cancel: cancel}
	entered := make(chan struct{})
	finished := make(chan struct{})
	calls := 0
	go func() {
		defer close(finished)
		_, _ = gate.send(func() (*http.Response, error) { calls++; close(entered); <-ctx.Done(); return nil, ctx.Err() })
	}()
	<-entered
	gate.stop()
	<-finished
	_, _ = gate.send(func() (*http.Response, error) { calls++; return nil, nil })
	if calls != 1 {
		t.Fatalf("post-close sends=%d", calls-1)
	}
}

func TestMinuteAuthenticatedHTTPWireAndConfirmedAck(t *testing.T) {
	app, s, now := webSessionFixture(t)
	*now = time.Now().UTC()
	cookie := webLogin(t, app, "")
	response := webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
	var status struct {
		Anchor struct {
			ID    string `json:"anchor_id"`
			Stamp int64  `json:"server_ms"`
		} `json:"time_anchor"`
	}
	if json.NewDecoder(response.Body).Decode(&status) != nil {
		t.Fatal("status anchor")
	}
	response.Body.Close()
	q := minuteInput{RequestID: minuteID(), AnchorID: status.Anchor.ID, Started: status.Anchor.Stamp, Deadline: status.Anchor.Stamp + 20000}
	var wire minuteWire
	reads, cancels := 0, 0
	var coreMu sync.Mutex
	counts := func() (int, int) { coreMu.Lock(); defer coreMu.Unlock(); return reads, cancels }
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		coreMu.Lock()
		defer coreMu.Unlock()
		if r.URL.Path == "/api/history-cache/cancel" {
			cancels++
			var c minuteWire
			_ = json.NewDecoder(r.Body).Decode(&c)
			if c != wire {
				t.Error("cancel changed original wire")
			}
			fmt.Fprint(w, `{"cancelled":true}`)
			return
		}
		reads++
		var body struct {
			Key     chartCacheKey `json:"key"`
			AsOf    string        `json:"as_of"`
			Control minuteWire    `json:"control"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("read wire")
		}
		wire = body.Control
		if wire.RequestID != q.RequestID || wire.OwnerID == "" || wire.Started != q.Started || wire.Deadline != q.Deadline {
			t.Error("control was not propagated")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"key": body.Key, "as_of": body.AsOf, "source": "KIS", "health": "healthy", "verified": true, "bars": []any{}})
	}))
	defer core.Close()
	d := &Deps{WebSessions: s, RustEngine: core.URL + "/"}
	RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
	values := url.Values{"market": {"J"}, "period": {"3m"}, "window": {"today"}}
	raw, _ := json.Marshal(q)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	for k, v := range fields {
		var value string
		if json.Unmarshal(v, &value) != nil {
			value = string(v)
		}
		values.Set(k, value)
	}
	path := "/api/markets/realtime/minute-candles/005930?" + values.Encode()
	denied := webDo(t, app, webRequest("GET", path, "", ""), 401)
	denied.Body.Close()
	if count, _ := counts(); count != 0 {
		t.Fatal("unauthenticated control reached core")
	}
	response = webDo(t, app, webRequest("GET", path, "", cookie), 200)
	response.Body.Close()
	if count, _ := counts(); count != 1 {
		t.Fatal("today allowlist rejected validated control")
	}
	s.mu.Lock()
	for _, session := range s.sessions {
		session.minuteAnchors = nil
	}
	s.mu.Unlock()
	response = webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
	defer response.Body.Close()
	var ack map[string]any
	_ = json.NewDecoder(response.Body).Decode(&ack)
	_, cancelCount := counts()
	if cancelCount != 1 || ack["core_ack"] != true || ack["gate_closed"] != true {
		t.Fatal("unconfirmed ACK")
	}
}
