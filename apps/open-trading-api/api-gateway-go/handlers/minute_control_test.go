package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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

// The two mock physical pages mirror W1's LS/KIS split. Core owns the
// idempotent revision snapshot; this test exercises the real authenticated GW
// ingress, response decoder, consumer detach and internal KIS send barrier.
func TestMinuteFirstPageSharedLifetimeAndReplay(t *testing.T) {
	previousTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = previousTTL }()
	for _, scenario := range []string{"kr", "us", "kr-last-cancel"} {
		t.Run(scenario, func(t *testing.T) {
			market, lastCancel := strings.Split(scenario, "-")[0], strings.HasSuffix(scenario, "last-cancel")
			app, sessions, now := webSessionFixture(t)
			*now = time.Now().UTC()
			cookie := webLogin(t, app, "")
			r := webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
			var auth struct {
				Anchor struct {
					ID    string `json:"anchor_id"`
					Stamp int64  `json:"server_ms"`
				} `json:"time_anchor"`
			}
			_ = json.NewDecoder(r.Body).Decode(&auth)
			r.Body.Close()
			var mu sync.Mutex
			var server minuteWire
			var originalAsOf string
			calls, reads, detached := 0, 0, 0
			finished := false
			var finishOnce sync.Once
			cleaned := make(chan struct{})
			entered, release := make(chan struct{}, 2), make(chan struct{})
			barrier := fiber.New()
			barrier.Get("/send", func(c *fiber.Ctx) error {
				e, err := internalMinute(c)
				if err != nil {
					return c.SendStatus(410)
				}
				_, err = e.send(func() (*http.Response, error) { return &http.Response{}, nil })
				if err != nil {
					return c.SendStatus(410)
				}
				return c.SendStatus(200)
			})
			checkBarrier := func(wire minuteWire, want int) {
				t.Helper()
				values := url.Values{"request_id": {wire.RequestID}, "owner_id": {wire.OwnerID}, "started_at_ms": {fmt.Sprint(wire.Started)}, "deadline_ms": {fmt.Sprint(wire.Deadline)}}
				response, err := barrier.Test(httptest.NewRequest("GET", "/send?"+values.Encode(), nil))
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if response.StatusCode != want {
					t.Errorf("internal barrier: %d want %d", response.StatusCode, want)
				}
			}
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/history-cache/cancel" {
					mu.Lock()
					detached++
					mu.Unlock()
					if lastCancel {
						close(release)
						<-cleaned
					}
					fmt.Fprint(w, `{"cancelled":true}`)
					return
				}
				var in chartSeriesRequest
				if json.NewDecoder(r.Body).Decode(&in) != nil || in.DisplayAcquisition == nil {
					t.Error("missing acquisition DTO")
					w.WriteHeader(400)
					return
				}
				mu.Lock()
				reads++
				if calls == 0 {
					server, originalAsOf, calls = in.DisplayAcquisition.AcquisitionControl, in.AsOf, 1
				}
				if server != in.DisplayAcquisition.AcquisitionControl || server == *in.Control || in.AsOf != originalAsOf {
					t.Error("owner or original clock changed")
				}
				mu.Unlock()
				checkBarrier(server, 200)
				if in.DisplayAcquisition.Continuation != "" {
					entered <- struct{}{}
					<-release
					mu.Lock()
					finishOnce.Do(func() { calls++; finished = true })
					if lastCancel {
						close(cleaned)
					}
					mu.Unlock()
				}
				mu.Lock()
				done, total := finished, calls
				mu.Unlock()
				token := strings.Repeat(in.Control.RequestID[:1], 64)
				a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "shared", Revision: 1, Continuation: &token, Authority: time.Now().Unix() / 60 * 60, Generation: in.DisplayAcquisition.RequestGeneration, Deadline: server.Deadline, Calls: total, Rows: json.RawMessage(fmt.Sprintf(`[{"ts":%d,"open":100,"high":100,"low":100,"close":100,"volume":1}]`, time.Now().Unix()/60*60-60))}
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: chartSeriesPolicies[market].provider, Bars: []chartCacheBar{}, Health: "unverified", Acquisition: a, ProviderCalls: total}
				if done {
					a.State, a.Revision, a.Continuation = "finished", 2, nil
					out.Verified, out.Health = true, "healthy"
				}
				if market == "us" && done {
					out.DeskChartResponse = json.RawMessage(`{"symbol":"AAPL","period":"1m","session":"all","candles":[],"desk_chart":{"schema_version":1,"state":"unavailable","reason":"evidence_unavailable"}}`)
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer core.Close()
			cacheCount := func() int {
				chartMinuteCache.Lock()
				defer chartMinuteCache.Unlock()
				count := 0
				for key := range chartMinuteCache.entries {
					if strings.HasPrefix(key, core.URL+"|") {
						count++
					}
				}
				return count
			}
			d := &Deps{WebSessions: sessions, RustEngine: core.URL}
			RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
			RegisterOverseasChart(app.Group("/api/markets/overseas"), d)
			defer func() {
				minuteAcquisitions.Lock()
				for _, a := range minuteAcquisitions.entries {
					if a.original.Key.Market == market {
						a.server.cancel()
					}
				}
				minuteAcquisitions.Unlock()
			}()
			q := minuteInput{RequestID: minuteID(), AnchorID: auth.Anchor.ID, Started: auth.Anchor.Stamp, Deadline: auth.Anchor.Stamp + 20000}
			base := "/api/markets/realtime/minute-candles/005930"
			params := url.Values{"market": {"J"}, "period": {"1m"}, "acquisition": {"first_page_v1"}, "request_generation": {"7"}}
			if market == "us" {
				base = "/api/markets/overseas/candles/AAPL"
				params = url.Values{"view": {"desk_all_sessions_v1"}, "session": {"all"}, "exchange": {"NAS"}, "period": {"1m"}, "limit": {"1680"}, "acquisition": {"first_page_v1"}, "request_generation": {"7"}}
			}
			path := func(q minuteInput, token string) string {
				v, _ := url.ParseQuery(params.Encode())
				raw, _ := json.Marshal(q)
				fields := map[string]json.RawMessage{}
				json.Unmarshal(raw, &fields)
				for k, value := range fields {
					var s string
					if json.Unmarshal(value, &s) != nil {
						s = string(value)
					}
					v.Set(k, s)
				}
				if token != "" {
					v.Set("continuation", token)
				}
				return base + "?" + v.Encode()
			}
			read := func(path string, want int) map[string]any {
				t.Helper()
				res := webDo(t, app, webRequest("GET", path, "", cookie), want)
				defer res.Body.Close()
				var body map[string]any
				json.NewDecoder(res.Body).Decode(&body)
				return body
			}
			first := read(path(q, ""), 200)
			a := first["chart_acquisition"].(map[string]any)
			if a["state"] != "partial" || first["empty_kind"] != "acquisition_partial" || len(first["candles"].([]any)) != 0 || len(a["display_rows"].([]any)) != 1 {
				t.Fatal("partial promoted or failed")
			}
			token := a["continuation"].(string)
			cached := cacheCount()
			if cached != 0 {
				t.Fatal("partial cached")
			}
			// An attached, idle partial control cannot renew its original deadline.
			clock := *now
			mu.Lock()
			beforeDeadline := reads
			mu.Unlock()
			*now = now.Add(21 * time.Second)
			read(path(q, token), 410)
			mu.Lock()
			if reads != beforeDeadline {
				t.Error("expired partial dispatched")
			}
			mu.Unlock()
			*now = clock
			if lastCancel {
				result := make(chan map[string]any, 1)
				go func() { result <- read(path(q, token), 410) }()
				<-entered
				raw, _ := json.Marshal(q)
				res := webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
				res.Body.Close()
				select {
				case <-cleaned:
				default:
					t.Fatal("ACK before future/permit cleanup")
				}
				<-result
				checkBarrier(server, 410)
				read(path(q, token), 410)
				return
			}
			// B attaches after the first HTTP has returned, with its own generation/token.
			b := q
			b.RequestID = minuteID()
			params.Set("request_generation", "8")
			second := read(path(b, ""), 200)["chart_acquisition"].(map[string]any)
			if second["generation"] != nil || second["request_generation"] != float64(8) {
				t.Fatal("generation not consumer-local")
			}
			params.Set("request_generation", "7")
			read(path(q, strings.Repeat("z", 64)), 400)
			oldLimit := params.Get("limit")
			params.Set("limit", "99")
			read(path(q, token), 400)
			params.Del("limit")
			if oldLimit != "" {
				params.Set("limit", oldLimit)
			}
			raw, _ := json.Marshal(q)
			res := webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
			res.Body.Close()
			read(path(q, token), 410)
			checkBarrier(server, 200)
			params.Set("request_generation", "8")
			continuation := path(b, second["continuation"].(string))
			results := make(chan map[string]any, 2)
			for i := 0; i < 2; i++ {
				go func() { results <- read(continuation, 200) }()
			}
			<-entered
			<-entered
			close(release)
			for i := 0; i < 2; i++ {
				body := <-results
				if body["chart_acquisition"].(map[string]any)["state"] != "finished" {
					t.Fatal("continue failed")
				}
			}
			read(continuation, 200)
			mu.Lock()
			total, cancels := calls, detached
			mu.Unlock()
			if total != 2 || cancels != 1 {
				t.Fatal("duplicate send or detach missing", total, cancels)
			}
			cached = cacheCount()
			if cached != 1 {
				t.Fatal("finished cache missing", cached)
			}
			// Same binding restart reuses completion; W1's occupied terminal slot cannot cause a 400.
			fresh := b
			fresh.RequestID = minuteID()
			if body := read(path(fresh, ""), 200); body["chart_acquisition"] != nil {
				t.Error("completed cache missed")
			}
			raw, _ = json.Marshal(b)
			res = webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
			res.Body.Close()
			checkBarrier(server, 410)
			mu.Lock()
			before := reads
			mu.Unlock()
			*now = now.Add(21 * time.Second)
			read(continuation, 410)
			mu.Lock()
			if reads != before {
				t.Error("expired request dispatched")
			}
			mu.Unlock()
		})
	}
}

func TestMinuteAcquisitionIngressRejectsOtherConsumers(t *testing.T) {
	app := fiber.New()
	app.Use(RejectDisplayAcquisition)
	calls := 0
	app.All("/*", func(c *fiber.Ctx) error { calls++; return c.SendStatus(202) })
	for _, input := range []struct {
		path   string
		status int
	}{
		{"/api/orders?acquisition=first_page_v1", 400},
		{"/api/orders", 202},
	} {
		res, err := app.Test(httptest.NewRequest("GET", input.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != input.status {
			t.Fatal("acquisition admission changed existing handler")
		}
	}
	if calls != 1 {
		t.Fatal("unsupported acquisition reached consumer")
	}
}
