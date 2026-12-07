package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestMinuteControlServerLimitOwnerAndCancelRace(t *testing.T) {
	now := time.Now()
	s := &WebSessions{now: func() time.Time { return now }}
	session := &WebSession{minuteOwner: minuteID()}
	q := minuteInput{RequestID: minuteID()}
	e, err := minuteRegister(s, session, q, false)
	if err != nil {
		t.Fatal(err)
	}
	if e.wire.Started != now.UnixMilli() || e.wire.Deadline != now.UnixMilli()+20000 {
		t.Fatal("the server did not own the start and the 20 s limit", e.wire)
	}
	originalDeadline := e.wire.Deadline
	now = now.Add(2 * time.Second)
	if got, err := minuteRegister(s, session, q, true); err != nil || got != e || got.wire.Deadline != originalDeadline {
		t.Fatal("registered cancel moved or lost the original request", err)
	}
	if _, err := minuteRegister(s, session, q, false); err == nil {
		t.Fatal("a second read reused a registered request id")
	}
	other := &WebSession{minuteOwner: minuteID()}
	if o, err := minuteRegister(s, other, q, true); err != nil || o == e {
		t.Fatal("another session reached the owner's request", err)
	}
	q = minuteInput{RequestID: minuteID()}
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
	if _, err := minuteRegister(s, session, minuteInput{}, true); err == nil {
		t.Fatal("empty request id registered")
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
	q := minuteInput{RequestID: minuteID()}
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
		if wire.RequestID != q.RequestID || wire.OwnerID == "" || wire.Deadline-wire.Started != 20000 {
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
	response := webDo(t, app, webRequest("GET", path, "", cookie), 200)
	response.Body.Close()
	if count, _ := counts(); count != 1 {
		t.Fatal("today allowlist rejected validated control")
	}
	response = webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
	defer response.Body.Close()
	var ack map[string]any
	_ = json.NewDecoder(response.Body).Decode(&ack)
	_, cancelCount := counts()
	if cancelCount != 1 || ack["core_ack"] != true || ack["gate_closed"] != true {
		t.Fatal("unconfirmed ACK")
	}
}

func TestMinuteCancelHTTPStatus(t *testing.T) {
	routes := []struct{ name, path, market, axis, period string }{
		{"kr", "/api/markets/realtime/minute-candles/005930?", "kr", "UN", "1m"},
		{"kr-today", "/api/markets/realtime/minute-candles/005930?window=today&market=J&period=3m&", "kr", "J", "3m"},
		{"us-desk", "/api/markets/overseas/candles/AAPL?exchange=NAS&period=5m&view=desk_all_sessions_v1&session=all&", "us", "NAS", "5m"},
	}
	for _, route := range routes {
		for _, outcome := range []string{"cancel", "core-500", "query-failed"} {
			t.Run(route.name+"/"+outcome, func(t *testing.T) {
				app, sessions, now := webSessionFixture(t)
				*now = time.Now().UTC()
				cookie := webLogin(t, app, "")
				q := minuteInput{RequestID: minuteID()}
				entered, release := make(chan struct{}, 1), make(chan struct{})
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/history-cache/cancel" {
						fmt.Fprint(w, `{"cancelled":true}`)
						return
					}
					var in chartSeriesRequest
					if r.URL.Path != "/api/history-cache" || json.NewDecoder(r.Body).Decode(&in) != nil ||
						in.Control == nil || in.Key.Market != route.market || in.Key.Axis != route.axis || in.Key.Timeframe != route.period {
						t.Error("unexpected Core history request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					entered <- struct{}{}
					switch outcome {
					case "cancel":
						select {
						case <-r.Context().Done():
						case <-release:
						}
					case "core-500":
						w.WriteHeader(http.StatusInternalServerError)
					case "query-failed":
						json.NewEncoder(w).Encode(chartCacheResponse{
							Key: in.Key, AsOf: in.AsOf, Source: chartSeriesPolicies[in.Key.Market].provider,
							Bars: []chartCacheBar{}, Health: "query_failed", Reason: "provider_query_failed",
						})
					}
				}))
				defer core.Close()
				defer close(release)
				d := &Deps{WebSessions: sessions, RustEngine: core.URL}
				RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
				RegisterOverseasChart(app.Group("/api/markets/overseas"), d)
				req := webRequest("GET", route.path+"request_id="+q.RequestID, "", cookie)
				if outcome != "cancel" {
					resp := webDo(t, app, req, http.StatusBadGateway)
					select {
					case <-entered:
					default:
						t.Fatal("query did not reach Core")
					}
					if outcome == "query-failed" {
						var body struct {
							Details struct {
								ProviderErrorClass string `json:"provider_error_class"`
							} `json:"details"`
						}
						if json.NewDecoder(resp.Body).Decode(&body) != nil || body.Details.ProviderErrorClass != "query_failed" {
							t.Fatal("response lost Core's query_failed classification")
						}
					}
					return
				}
				type result struct {
					resp *http.Response
					err  error
				}
				done := make(chan result, 1)
				go func() {
					resp, err := app.Test(req, -1)
					done <- result{resp, err}
				}()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("query did not reach Core before cancel")
				}
				raw, _ := json.Marshal(q)
				webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
				select {
				case out := <-done:
					if out.err != nil {
						t.Fatal(out.err)
					}
					defer out.resp.Body.Close()
					if out.resp.StatusCode != 499 {
						t.Fatalf("cancelled GET status=%d want=499", out.resp.StatusCode)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("cancelled GET did not return")
				}
			})
		}
	}
}

func TestMinuteSharedCancelAndDeadlineHTTPStatus(t *testing.T) {
	previousTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = previousTTL }()

	for _, scenario := range []string{"cancel", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			app, sessions, now := webSessionFixture(t)
			*now = time.Now().UTC()
			if scenario == "deadline" {
				// Use the real server timer and shorten its remaining time with
				// the fixture clock. The wire still has the production limit.
				*now = now.Add(-minuteLimit + 3*time.Second)
			}
			cookie := webLogin(t, app, "")
			entered := make(chan chartSeriesRequest, 1)
			release := make(chan struct{})
			var reads atomic.Int32
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/history-cache/cancel" {
					fmt.Fprint(w, `{"cancelled":true}`)
					return
				}
				var in chartSeriesRequest
				if r.URL.Path != "/api/history-cache" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == nil {
					t.Error("unexpected Core chart request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if reads.Add(1) == 1 {
					entered <- in
				}
				select {
				case <-r.Context().Done():
				case <-release:
					json.NewEncoder(w).Encode(chartCacheResponse{
						Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{},
					})
				}
			}))
			defer core.Close()
			defer unblock()
			d := p3cPinnedDeps(core.URL)
			d.WebSessions = sessions
			RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
			const path = "/api/markets/realtime/minute-candles/"
			type result struct {
				status int
				err    error
			}
			get := func(id string) <-chan result {
				done := make(chan result, 1)
				go func() {
					resp, err := app.Test(webRequest("GET", path+"005930?request_id="+id, "", cookie), -1)
					if err != nil {
						done <- result{err: err}
						return
					}
					resp.Body.Close()
					done <- result{status: resp.StatusCode}
				}()
				return done
			}
			wantStatus := func(done <-chan result, want int) {
				t.Helper()
				select {
				case got := <-done:
					if got.err != nil || got.status != want {
						t.Errorf("GET status=%d want=%d err=%v", got.status, want, got.err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("GET did not finish")
				}
			}

			idA, idB := minuteID(), minuteID()
			first := get(idA)
			var in chartSeriesRequest
			select {
			case in = <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("GET did not reach Core")
			}
			second := get(idB)
			key := chartSeriesCacheKey(d, in, mustChartAsOf(in.AsOf))
			n7WaitUsers(t, key, 2)
			chartMinuteCache.Lock()
			f := chartMinuteCache.flights[key]
			chartMinuteCache.Unlock()
			if f == nil {
				t.Fatal("shared flight missing")
			}
			// The flight owns the mock Core read and the asynchronous producer
			// cancel confirmation. Wait for both before the server closes, so no
			// goroutine survives into the next test's log capture.
			defer func() {
				unblock()
				select {
				case <-f.done:
				case <-time.After(5 * time.Second):
					t.Error("shared flight did not finish")
				}
				chartMinuteCache.Lock()
				retiring := f.retiring
				chartMinuteCache.Unlock()
				if retiring {
					select {
					case <-f.stopped:
					case <-time.After(5 * time.Second):
						t.Error("shared flight stop confirmation did not finish")
					}
				}
			}()
			if in.Control.RequestID == idA || in.Control.RequestID == idB {
				t.Fatal("Core did not receive an independent shared producer wire")
			}
			if scenario == "cancel" {
				raw, _ := json.Marshal(minuteInput{RequestID: idA})
				webDo(t, app, webRequest("POST", path+"cancel", string(raw), cookie), 200)
				wantStatus(first, httpStatusClientClosedRequest)
				unblock()
				wantStatus(second, http.StatusOK)
			} else {
				wantStatus(first, http.StatusBadGateway)
				wantStatus(second, http.StatusBadGateway)
			}
			if got := reads.Load(); got != 1 {
				t.Errorf("Core reads=%d want=1", got)
			}
		})
	}
}

// The acquisition first page is the screen minute tab's path. A fast tab switch
// (cancel POST) and a Core that never answers within the page wire's 20 s limit
// must not look alike: the general path's 499 and failed-read 502 apply, and the
// existing 400/expired-body contracts stay.
func TestMinuteAcquisitionCancelAndDeadlineHTTPStatus(t *testing.T) {
	previousTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = previousTTL }()

	for _, market := range []string{"kr", "us"} {
		for _, scenario := range []string{"cancel", "deadline"} {
			t.Run(market+"/"+scenario, func(t *testing.T) {
				app, sessions, now := webSessionFixture(t)
				*now = time.Now().UTC()
				if scenario == "deadline" {
					// Keep the production 20 s wire but leave 3 s so the real timer fires.
					*now = now.Add(-minuteLimit + 3*time.Second)
				}
				cookie := webLogin(t, app, "")
				var logs bytes.Buffer
				previous := log.Writer()
				log.SetOutput(&logs)
				defer log.SetOutput(previous)

				entered := make(chan chartSeriesRequest, 1)
				release := make(chan struct{})
				var releaseOnce sync.Once
				unblock := func() { releaseOnce.Do(func() { close(release) }) }
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/history-cache/cancel" {
						fmt.Fprint(w, `{"cancelled":true}`)
						return
					}
					var in chartSeriesRequest
					if r.URL.Path != "/api/history-cache" || json.NewDecoder(r.Body).Decode(&in) != nil ||
						in.Control == nil || in.DisplayAcquisition == nil || in.DisplayAcquisition.Continuation != "" ||
						in.Key.Market != market {
						t.Error("unexpected Core acquisition request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					entered <- in
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}))
				defer core.Close()
				defer unblock()
				d := &Deps{WebSessions: sessions, RustEngine: core.URL}
				RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
				RegisterOverseasChart(app.Group("/api/markets/overseas"), d)
				defer func() {
					minuteRegistry.Lock()
					for _, a := range minuteRegistry.acquisitions {
						if strings.HasPrefix(a.binding, "|"+core.URL+"|") {
							a.expire()
						}
					}
					minuteRegistry.Unlock()
				}()

				q := minuteInput{RequestID: minuteID()}
				values := url.Values{"market": {"J"}, "period": {"1m"}, "acquisition": {"first_page_v1"},
					"request_generation": {"7"}, "request_id": {q.RequestID}}
				base := "/api/markets/realtime/minute-candles/005930?"
				if market == "us" {
					values = url.Values{"view": {"desk_all_sessions_v1"}, "session": {"all"}, "exchange": {"NAS"},
						"period": {"1m"}, "limit": {"1680"}, "acquisition": {"first_page_v1"},
						"request_generation": {"7"}, "request_id": {q.RequestID}}
					base = "/api/markets/overseas/candles/AAPL?"
				}
				path := base + values.Encode()
				type result struct {
					status int
					err    error
				}
				done := make(chan result, 1)
				go func() {
					resp, err := app.Test(webRequest("GET", path, "", cookie), -1)
					if err != nil {
						done <- result{err: err}
						return
					}
					resp.Body.Close()
					done <- result{status: resp.StatusCode}
				}()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("GET did not reach Core")
				}
				want := httpStatusClientClosedRequest
				if scenario == "cancel" {
					raw, _ := json.Marshal(q)
					webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200).Body.Close()
				} else {
					want = http.StatusBadGateway
				}
				select {
				case got := <-done:
					if got.err != nil || got.status != want {
						t.Fatalf("GET status=%d want=%d err=%v", got.status, want, got.err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("GET did not finish")
				}
				logged := logs.String()
				if scenario == "cancel" {
					if strings.Contains(logged, "chart lookup failed") || strings.Contains(logged, "chart read failure") {
						t.Fatalf("client cancel logged as a failure: %s", logged)
					}
				} else if got := strings.Count(logged, "시세 조회 기한 만료"); !strings.Contains(logged, "chart lookup failed") || got != 1 {
					t.Fatalf("deadline reason logged %d times (want 1): %s", got, logged)
				}
			})
		}
	}

	t.Run("rejected", func(t *testing.T) {
		now := time.Now()
		s := &WebSessions{now: func() time.Time { return now }}
		session := &WebSession{}
		q := minuteInput{RequestID: minuteID()}
		o := &minuteAcquisitionRequest{scope: "/minutes?period=1m", RequestGeneration: 7}
		page, status, err := acquisitionMinute(s, session, q, o)
		if err != nil || status != 0 || page == nil {
			t.Fatalf("first page admission failed: status=%d err=%v", status, err)
		}
		defer page.stop()
		_, status, err = acquisitionMinute(s, session, q, &minuteAcquisitionRequest{scope: o.scope, RequestGeneration: 8})
		if status != 400 || err == nil || err.Error() != "acquisition_rejected" {
			t.Fatalf("generation mismatch: status=%d err=%v", status, err)
		}
	})

	t.Run("expiredRows", func(t *testing.T) {
		app := fiber.New()
		app.Get("/", func(c *fiber.Ctx) error {
			out := chartCacheResponse{Acquisition: &chartAcquisition{State: "expired"}, Bars: []chartCacheBar{p3cBar(60, 1, "Closed")}}
			return minuteAcquisitionResponse(c, out, "acquisition_expired")
		})
		res, err := app.Test(httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Candles     []minuteOutCandle `json:"candles"`
			Acquisition chartAcquisition  `json:"chart_acquisition"`
		}
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if err != nil || res.StatusCode != 410 || body.Acquisition.State != "expired" || len(body.Candles) != 1 {
			t.Fatalf("expired rows contract changed: status=%d body=%+v err=%v", res.StatusCode, body, err)
		}
	})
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
			var mu sync.Mutex
			var server, consumer minuteWire
			var originalAsOf string
			calls, reads := 0, 0
			var cancelled []minuteWire
			finished := false
			var releaseOnce sync.Once
			cleaned := make(chan struct{})
			entered, release := make(chan struct{}, 1), make(chan struct{})
			releasePage := func() { releaseOnce.Do(func() { close(release) }) }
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
					var wire minuteWire
					if json.NewDecoder(r.Body).Decode(&wire) != nil {
						t.Error("missing cancel wire")
						w.WriteHeader(400)
						return
					}
					mu.Lock()
					cancelled = append(cancelled, wire)
					producer := wire == server
					mu.Unlock()
					if lastCancel && producer {
						releasePage()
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
				consumer = *in.Control
				if calls == 0 {
					server, originalAsOf, calls = in.DisplayAcquisition.AcquisitionControl, in.AsOf, 1
				}
				if in.DisplayAcquisition.Continuation != "" {
					server = in.DisplayAcquisition.AcquisitionControl
				}
				activeServer := server
				if activeServer != in.DisplayAcquisition.AcquisitionControl || activeServer == *in.Control || in.AsOf != originalAsOf {
					t.Error("owner or original clock changed")
				}
				mu.Unlock()
				checkBarrier(activeServer, 200)
				if in.DisplayAcquisition.Continuation != "" {
					entered <- struct{}{}
					<-release
					mu.Lock()
					calls++
					finished = true
					if lastCancel {
						close(cleaned)
					}
					mu.Unlock()
				}
				mu.Lock()
				done, total := finished, calls
				mu.Unlock()
				token := strings.Repeat(in.Control.RequestID[:1], 64)
				a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "shared", Revision: 1, Continuation: &token, Authority: time.Now().Unix() / 60 * 60, Generation: in.DisplayAcquisition.RequestGeneration, Deadline: activeServer.Deadline, Calls: total, Rows: json.RawMessage(fmt.Sprintf(`[{"ts":%d,"open":100,"high":100,"low":100,"close":100,"volume":1}]`, time.Now().Unix()/60*60-60))}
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
			defer releasePage()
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
				minuteRegistry.Lock()
				for _, a := range minuteRegistry.acquisitions {
					if strings.HasPrefix(a.binding, "|"+core.URL+"|") {
						a.expire()
					}
				}
				minuteRegistry.Unlock()
			}()
			q := minuteInput{RequestID: minuteID()}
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
			mu.Lock()
			firstWire := consumer
			mu.Unlock()
			cached := cacheCount()
			if cached != 0 {
				t.Fatal("partial cached")
			}
			if lastCancel {
				result := make(chan map[string]any, 1)
				// The in-flight continuation GET was reading when the tab cancelled:
				// the general path's 499, not an acquisition expiry.
				go func() { result <- read(path(q, token), httpStatusClientClosedRequest) }()
				<-entered
				raw, _ := json.Marshal(q)
				res := webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200)
				res.Body.Close()
				mu.Lock()
				got := append([]minuteWire(nil), cancelled...)
				activeConsumer, activeServer := consumer, server
				mu.Unlock()
				if len(got) != 2 || got[0] != activeConsumer || got[1] != activeServer || activeConsumer == firstWire {
					t.Fatalf("current page cancel ACKs: got %v, want consumer %v and producer %v", got, activeConsumer, activeServer)
				}
				select {
				case <-cleaned:
				default:
					t.Fatal("ACK before future/permit cleanup")
				}
				<-result
				checkBarrier(activeConsumer, 410)
				checkBarrier(activeServer, 410)
				read(path(q, token), 410)
				read(path(q, ""), 410)
				mu.Lock()
				actualReads := reads
				mu.Unlock()
				if actualReads != 2 {
					t.Fatalf("cancelled request replay reached Core: %d reads", actualReads)
				}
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
			read(path(q, token)+"&owner_id=forged", 400)
			params.Set("request_generation", "9")
			read(path(q, token), 400)
			params.Set("request_generation", "7")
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
			mu.Lock()
			if reads != 2 || len(cancelled) != 1 || cancelled[0] != firstWire {
				t.Errorf("A cancel or replay affected B: reads=%d, cancelled=%v", reads, cancelled)
			}
			mu.Unlock()
			params.Set("request_generation", "8")
			continuation := path(b, second["continuation"].(string))
			releasePage()
			body := read(continuation, 200)
			if body["chart_acquisition"].(map[string]any)["state"] != "finished" {
				t.Fatal("continue failed")
			}
			read(continuation, 410)
			mu.Lock()
			total, actualReads := calls, reads
			mu.Unlock()
			if total != 2 || actualReads != 3 {
				t.Fatal("finished replay sent to Core", total, actualReads)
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

// WTS #103: the today 3m read enters the same first-page acquisition as the
// screen minute tab. A date-less partial page must continue, the finished page
// must keep its today fields, and cancel/expiry keep their existing status.
func TestTodayMinuteAcquisitionPartialContinuationCancelExpire(t *testing.T) {
	token := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var continued int
	app, sessions, now := webSessionFixture(t)
	*now = time.Now().UTC()
	cookie := webLogin(t, app, "")
	// The chart read clock is deterministic: the today window must not depend on
	// how near the host wall clock is to KST midnight.
	chartNow := time.Date(2026, 12, 7, 10, 30, 0, 0, kstZone)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/history-cache/cancel" {
			fmt.Fprint(w, `{"cancelled":true}`)
			return
		}
		var in chartSeriesRequest
		if r.URL.Path != "/api/history-cache" || json.NewDecoder(r.Body).Decode(&in) != nil ||
			in.Control == nil || in.DisplayAcquisition == nil || in.Key.Market != "kr" || in.Key.Axis != "NX" || in.Key.Timeframe != "3m" {
			t.Error("unexpected today acquisition request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wire := in.DisplayAcquisition.AcquisitionControl
		authority := wire.Started / 60000 * 60000
		if in.DisplayAcquisition.Continuation == "" {
			a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "today",
				Revision: 1, Continuation: func() *string { return &token }(), Authority: authority,
				Generation: in.DisplayAcquisition.RequestGeneration, Deadline: wire.Deadline, Calls: 1, Rows: json.RawMessage(`[]`)}
			json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS",
				Health: "unverified", Bars: []chartCacheBar{}, ProviderCalls: 1, Acquisition: a})
			return
		}
		continued++
		if in.DisplayAcquisition.Continuation != token {
			t.Error("continuation token changed")
		}
		// Bars belong to the restored acquisition's own as_of, which is the time
		// the split read started — not the continuation request's wall clock.
		asOf, err := time.Parse(time.RFC3339, in.AsOf)
		if err != nil {
			t.Errorf("continuation as_of=%q: %v", in.AsOf, err)
		}
		bars := []chartCacheBar{
			p3cBar(asOf.Add(-6*time.Minute).Unix(), 1, "Closed"),
			p3cBar(asOf.Add(-3*time.Minute).Unix(), 1, "Closed"),
			p3cBar(asOf.Add(-time.Minute).Unix(), 1, "Closed"),
		}
		a := &chartAcquisition{Contract: "minute_first_page_v1", State: "finished", ID: "today",
			Revision: 2, Continuation: nil, Authority: authority, Generation: in.DisplayAcquisition.RequestGeneration,
			Deadline: wire.Deadline, Calls: 2, Complete: true, PaginationComplete: true, Rows: json.RawMessage(`[]`)}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS",
			Health: "healthy", Verified: true, Bars: bars, ProviderCalls: 2, Acquisition: a})
	}))
	defer core.Close()
	defer expireAcquisitions(t, core.URL)
	d := &Deps{WebSessions: sessions, RustEngine: core.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return chartNow }}}
	RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
	page := func(code, id, continuation string, want int) map[string]any {
		t.Helper()
		values := url.Values{"market": {"NX"}, "period": {"3m"}, "window": {"today"},
			"acquisition": {"first_page_v1"}, "request_generation": {"1"}, "request_id": {id}}
		if continuation != "" {
			values.Set("continuation", continuation)
		}
		res := webDo(t, app, webRequest("GET", "/api/markets/realtime/minute-candles/"+code+"?"+values.Encode(), "", cookie), want)
		defer res.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	partial := func(body map[string]any) string {
		t.Helper()
		a, ok := body["chart_acquisition"].(map[string]any)
		if !ok || a["state"] != "partial" || body["empty_kind"] != "acquisition_partial" || body["empty_reason"] != "불러오는 중" {
			t.Fatalf("partial page contract: %v", body)
		}
		if _, present := body["trading_date"]; present {
			t.Fatalf("partial page fabricated a trading date: %v", body)
		}
		token, _ := a["continuation"].(string)
		return token
	}

	// Finished: partial -> continuation -> finished keeps the today window.
	id := minuteID()
	next := partial(page("005930", id, "", 200))
	if next != token {
		t.Fatalf("continuation token=%q", next)
	}
	finished := page("005930", id, next, 200)
	a := finished["chart_acquisition"].(map[string]any)
	if a["state"] != "finished" || continued != 1 {
		t.Fatalf("continuation did not finish: %v continued=%d", finished, continued)
	}
	if finished["trading_date"] == nil || finished["as_of"] == nil || finished["window"] == nil ||
		finished["execution_windows"] == nil || len(finished["candles"].([]any)) != 3 {
		t.Fatalf("finished today payload lost its window: %v", finished)
	}

	// Cancel after the first page: the continuation can no longer be admitted.
	expireAcquisitions(t, core.URL)
	cancelID := minuteID()
	cancelToken := partial(page("000660", cancelID, "", 200))
	raw, _ := json.Marshal(minuteInput{RequestID: cancelID})
	webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200).Body.Close()
	page("000660", cancelID, cancelToken, 410)

	// Expiry after the first page: the idle acquisition is pruned before the next page.
	expireAcquisitions(t, core.URL)
	expireID := minuteID()
	expireToken := partial(page("035420", expireID, "", 200))
	*now = now.Add(41 * time.Second)
	page("035420", expireID, expireToken, 410)
	if continued != 1 {
		t.Fatalf("cancel/expiry reached Core: %d continuations", continued)
	}

	// A split acquisition started before KST midnight and finished after it keeps
	// the acquisition's own day, window and as_of instead of the review clock's.
	t.Run("cross_midnight_continuation", func(t *testing.T) {
		chartNow = time.Date(2026, 12, 7, 23, 59, 55, 0, kstZone)
		id := minuteID()
		next := partial(page("051910", id, "", 200))
		chartNow = time.Date(2026, 12, 8, 0, 0, 5, 0, kstZone)
		finished := page("051910", id, next, 200)
		a, _ := finished["chart_acquisition"].(map[string]any)
		if a["state"] != "finished" {
			t.Fatalf("continuation after midnight did not finish: %v", finished)
		}
		if finished["trading_date"] != "2026-12-07" {
			t.Fatalf("trading_date followed the review clock: %v", finished["trading_date"])
		}
		if finished["as_of"] != "2026-12-07T14:59:55Z" {
			t.Fatalf("as_of=%v", finished["as_of"])
		}
		candles, _ := finished["candles"].([]any)
		if len(candles) != 3 {
			t.Fatalf("candles=%d", len(candles))
		}
		for _, raw := range candles {
			candle, _ := raw.(map[string]any)
			ts, _ := candle["ts"].(float64)
			if day := time.Unix(int64(ts), 0).In(kstZone).Format("2006-01-02"); day != "2026-12-07" {
				t.Fatalf("candle left the acquisition day: %s", day)
			}
		}
	})
}

func TestMinuteAcquisitionRenewsPageWiresAndPreservesOriginal(t *testing.T) {
	app, sessions, now := webSessionFixture(t)
	*now = time.Now().UTC()
	cookie := webLogin(t, app, "")
	firstStart := *now
	authority := firstStart.Unix() / 60 * 60

	barrier := fiber.New()
	barrier.Get("/send", func(c *fiber.Ctx) error {
		e, err := internalMinute(c)
		if err != nil || e == nil {
			return c.SendStatus(410)
		}
		return c.SendStatus(204)
	})
	checkWire := func(w minuteWire, status int) {
		t.Helper()
		q := url.Values{"request_id": {w.RequestID}, "owner_id": {w.OwnerID}, "started_at_ms": {fmt.Sprint(w.Started)}, "deadline_ms": {fmt.Sprint(w.Deadline)}}
		webDo(t, barrier, httptest.NewRequest("GET", "/send?"+q.Encode(), nil), status).Body.Close()
	}

	var original, previous chartSeriesRequest
	reads := 0
	ids := map[string]bool{}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == nil || in.DisplayAcquisition == nil {
			t.Error("missing page controls")
			w.WriteHeader(400)
			return
		}
		o := in.DisplayAcquisition
		reads++
		wireStart := firstStart.Add(time.Duration(reads-1) * 21 * time.Second).UnixMilli()
		for _, wire := range []minuteWire{*in.Control, o.AcquisitionControl} {
			if wire.Started != wireStart || wire.Deadline-wire.Started != 20_000 || ids[wire.RequestID] || wire.RequestID == "public-request" {
				t.Errorf("page %d has an invalid or reused wire: %+v", reads, wire)
			}
			ids[wire.RequestID] = true
			checkWire(wire, 204)
		}
		if reads == 1 {
			original = in
		} else {
			checkWire(*previous.Control, 410)
			checkWire(previous.DisplayAcquisition.AcquisitionControl, 410)
			if in.Key != original.Key || in.From != original.From || in.To != original.To || in.AsOf != original.AsOf ||
				in.MinBars != original.MinBars || in.Control.OwnerID != original.Control.OwnerID ||
				o.LogicalConsumerID != original.DisplayAcquisition.LogicalConsumerID ||
				o.Continuation != fmt.Sprintf("%064x", reads-1) {
				t.Error("continuation changed the original request or logical consumer")
			}
		}
		previous = in
		if o.LogicalConsumerID == "" || o.LogicalConsumerID == "browser-id" || o.RequestGeneration != 7 {
			t.Error("missing server logical identity or original generation")
		}
		token := fmt.Sprintf("%064x", reads)
		a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "fixture", Revision: reads, Continuation: &token,
			Authority: authority, Generation: 7, Deadline: o.AcquisitionControl.Deadline, Calls: reads}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "unverified",
			Bars: []chartCacheBar{}, ProviderCalls: reads, Acquisition: a})
	}))
	defer core.Close()
	defer func() {
		minuteRegistry.Lock()
		for _, a := range minuteRegistry.acquisitions {
			if strings.HasPrefix(a.binding, "|"+core.URL+"|") {
				a.expire()
			}
		}
		minuteRegistry.Unlock()
	}()
	d := &Deps{WebSessions: sessions, RustEngine: core.URL}
	app.Get("/minutes", controlledMinute(d, func(c *fiber.Ctx) error {
		ctx := minuteContext(c)
		// Every browser round trip would otherwise rebuild a newer range and as_of.
		planned := firstStart.AddDate(0, 0, int(now.Sub(firstStart)/(21*time.Second)))
		key := chartCacheKey{Market: "kr", Axis: "J", Symbol: "005930", Timeframe: "1m"}
		in := planChartRequest(ctx, key, planned.AddDate(0, 0, -2), planned, planned)
		serveChartSeriesCached(ctx, d, in, planned)
		return nil
	}))
	base := "/minutes?period=1m&request_id=public-request&request_generation=7&acquisition=first_page_v1&logical_consumer_id=browser-id"
	path := base
	for page := 1; page <= 8; page++ {
		prevPath := path
		res := webDo(t, app, webRequest("GET", path, "", cookie), 200)
		var body struct {
			Acquisition chartAcquisition `json:"chart_acquisition"`
		}
		err := json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		a := body.Acquisition
		if err != nil || a.Revision != page || a.Authority != authority || a.Continuation == nil || a.Deadline != now.UnixMilli()+20_000 {
			t.Fatalf("page %d lost its envelope: %+v (decode error %v)", page, a, err)
		}
		path = base + "&continuation=" + *a.Continuation
		if page > 1 {
			webDo(t, app, webRequest("GET", prevPath, "", cookie), 410).Body.Close()
		}
		if page > 2 {
			older := base + "&continuation=" + fmt.Sprintf("%064x", page-2)
			webDo(t, app, webRequest("GET", older, "", cookie), 400).Body.Close()
		}
		if page < 8 {
			*now = now.Add(21 * time.Second)
			webDo(t, app, webRequest("GET", prevPath, "", cookie), 410).Body.Close()
		}
	}
	*now = now.Add(40 * time.Second)
	webDo(t, app, webRequest("GET", path, "", cookie), 410).Body.Close()
	checkWire(*previous.Control, 410)
	checkWire(previous.DisplayAcquisition.AcquisitionControl, 410)
	if reads != 8 || len(ids) != 16 {
		t.Fatalf("got %d Core requests and %d wire IDs", reads, len(ids))
	}
}

func TestMinuteAcquisitionDuplicatePageAndProducerOverlap(t *testing.T) {
	now := time.Now().UTC()
	clock := now
	s := &WebSessions{now: func() time.Time { return clock }}
	session := &WebSession{minuteOwner: minuteID()}
	var reads atomic.Int32
	entered := make(chan chartSeriesRequest, 8)
	advance := make(chan struct{}, 2)
	releaseB := make(chan struct{}, 1)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == nil || in.DisplayAcquisition == nil {
			t.Error("missing page request")
			w.WriteHeader(400)
			return
		}
		reads.Add(1)
		entered <- in
		o := in.DisplayAcquisition
		gate := advance
		if o.RequestGeneration == 8 {
			gate = releaseB
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		revision := 1
		if o.Continuation != "" {
			revision = 2
		}
		token := fmt.Sprintf("%064x", int(o.RequestGeneration)*10+revision)
		a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "fixture", Revision: revision,
			Authority: now.Unix() / 60 * 60, Continuation: &token, Generation: o.RequestGeneration, Deadline: o.AcquisitionControl.Deadline,
			Calls: revision, Rows: json.RawMessage(`[{"close":101}]`)}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "unverified",
			Bars: []chartCacheBar{}, ProviderCalls: revision, Acquisition: a})
	}))
	defer core.Close()
	defer func() {
		minuteRegistry.Lock()
		for _, a := range minuteRegistry.acquisitions {
			if strings.HasPrefix(a.binding, "|"+core.URL+"|") {
				a.expire()
			}
		}
		minuteRegistry.Unlock()
	}()
	d := &Deps{RustEngine: core.URL}
	key := chartCacheKey{Market: "kr", Axis: "J", Symbol: "005930", Timeframe: "1m"}
	admit := func(id string, generation uint64, token string, want int) *minuteAcquisitionRequest {
		t.Helper()
		o := &minuteAcquisitionRequest{scope: "/minutes?period=1m", RequestGeneration: generation, Continuation: token}
		_, status, err := acquisitionMinute(s, session, minuteInput{RequestID: id}, o)
		if (err != nil) != (want != 0) || status != want {
			t.Fatalf("admission for %s: status=%d, error=%v, want %d", id, status, err, want)
		}
		return o
	}
	read := func(o *minuteAcquisitionRequest) <-chan chartCacheResponse {
		result := make(chan chartCacheResponse, 1)
		go func() {
			in := planChartRequest(o.page.ctx, key, now, now, now)
			out, _ := serveMinuteAcquisition(o.page.ctx, d, in, now, o)
			result <- out
		}()
		return result
	}
	verify := func(result <-chan chartCacheResponse, generation uint64, revision int, deadline int64) *chartAcquisition {
		t.Helper()
		out := <-result
		a := out.Acquisition
		if a == nil || a.Generation != generation || a.Revision != revision || a.Deadline != deadline || a.Continuation == nil ||
			*a.Continuation != fmt.Sprintf("%064x", int(generation)*10+revision) || string(a.Rows) != `[{"close":101}]` {
			t.Fatalf("consumer %d page %d: status %d, envelope %+v", generation, revision, out.HTTPStatus, a)
		}
		return a
	}
	aID, bID := minuteID(), minuteID()
	first := read(admit(aID, 7, "", 0))
	firstDTO := <-entered
	firstDuplicate := read(admit(aID, 7, "", 0))
	advance <- struct{}{}
	oldWire := firstDTO.DisplayAcquisition.AcquisitionControl
	token := *verify(first, 7, 1, oldWire.Deadline).Continuation
	verify(firstDuplicate, 7, 1, oldWire.Deadline)
	admit(aID, 7, "", 410)

	b := read(admit(bID, 8, "", 0))
	if dto := <-entered; dto.DisplayAcquisition.AcquisitionControl != oldWire {
		t.Fatal("B did not use the previous page producer")
	}
	minuteRegistry.Lock()
	oldServer := minuteRegistry.entries[minuteKey(oldWire)]
	minuteRegistry.Unlock()
	clock = clock.Add(time.Second)
	second := read(admit(aID, 7, token, 0))
	newWire := (<-entered).DisplayAcquisition.AcquisitionControl
	secondDuplicate := read(admit(aID, 7, token, 0))
	if oldServer == nil || oldServer.ctx.Err() != nil || oldWire.Deadline >= newWire.Deadline || oldWire.RequestID == newWire.RequestID {
		t.Fatal("advancing A closed B's previous page or reused its producer")
	}
	advance <- struct{}{}
	page := verify(second, 7, 2, newWire.Deadline)
	page.Rows[0] = 'X'
	*page.Continuation = "modified copy"
	verify(secondDuplicate, 7, 2, newWire.Deadline)
	admit(aID, 7, token, 410)
	if reads.Load() != 3 || oldServer.ctx.Err() != nil {
		t.Fatalf("duplicate reached Core or interfered with B: %d reads", reads.Load())
	}
	releaseB <- struct{}{}
	verify(b, 8, 1, oldWire.Deadline)
	if oldServer.ctx.Err() == nil {
		t.Fatal("previous page producer retained after its last read")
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

func TestMinuteExpiredRequestIDCannotRestart(t *testing.T) {
	for _, state := range []string{"completed", "cancel-first", "expired"} {
		t.Run(state, func(t *testing.T) {
			now := time.Now()
			s := &WebSessions{now: func() time.Time { return now }}
			session := &WebSession{}
			q := minuteInput{RequestID: minuteID()}
			e, err := minuteRegister(s, session, q, state == "cancel-first")
			if err != nil {
				t.Fatal(err)
			}
			deadline := e.wire.Deadline
			if state != "expired" {
				e.stop()
			}
			now = now.Add(21 * time.Second)
			if late, err := minuteRegister(s, session, q, false); err == nil {
				t.Cleanup(late.stop)
				t.Fatalf("same request restarted: deadline delta=%d ms, context error=%v", late.wire.Deadline-deadline, late.ctx.Err())
			}
			fresh, err := minuteRegister(s, session, minuteInput{RequestID: minuteID()}, false)
			if err != nil {
				t.Fatal("new ID rejected:", err)
			}
			fresh.stop()
			// A new registration prunes expired control records after one extra limit.
			now = now.Add(minuteLimit)
			pruner, err := minuteRegister(s, session, minuteInput{RequestID: minuteID()}, false)
			if err != nil {
				t.Fatal(err)
			}
			pruner.stop()
			minuteRegistry.Lock()
			retained := minuteRegistry.entries[minuteKey(e.wire)] != nil
			minuteRegistry.Unlock()
			if retained {
				t.Fatal("ended ID retained beyond the short retention window")
			}
		})
	}
}

func TestMinuteLazyOwnerConcurrentContinuation(t *testing.T) {
	for i := 0; i < 300; i++ {
		app, s, now := webSessionFixture(t)
		*now = time.Now().UTC()
		cookie := webLogin(t, app, "")
		var session *WebSession
		s.mu.Lock()
		for _, v := range s.sessions {
			session = v
		}
		s.mu.Unlock()
		app.Get("/probe", controlledMinute(&Deps{WebSessions: s}, func(c *fiber.Ctx) error { return c.SendStatus(204) }))
		gate := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-gate
			e, err := minuteRegister(s, session, minuteInput{RequestID: minuteID()}, false)
			if err != nil {
				t.Error(err)
			} else {
				e.stop()
			}
		}()
		go func() {
			defer wg.Done()
			<-gate
			req := webRequest("GET", "/probe?period=1m&acquisition=first_page_v1&request_generation=1&request_id=unknown&continuation="+strings.Repeat("a", 64), "", cookie)
			res, err := app.Test(req, -1)
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			if res.StatusCode != 410 {
				t.Errorf("unknown continuation status=%d", res.StatusCode)
			}
		}()
		close(gate)
		wg.Wait()
	}
}

func TestMinuteCancelSameIDOtherSessionSurvives(t *testing.T) {
	app, s, now := webSessionFixture(t)
	*now = time.Now().UTC()
	firstCookie, secondCookie := webLogin(t, app, ""), webLogin(t, app, "")
	var first, second *WebSession
	app.Get("/owner", func(c *fiber.Ctx) error {
		session, err := s.Validate(c, c.Method(), "")
		if session == nil {
			return err
		}
		if first == nil {
			first = session
		} else {
			second = session
		}
		return c.SendStatus(204)
	})
	webDo(t, app, webRequest("GET", "/owner", "", firstCookie), 204).Body.Close()
	webDo(t, app, webRequest("GET", "/owner", "", secondCookie), 204).Body.Close()
	if first == second {
		t.Fatal("fixture did not create two sessions")
	}
	q := minuteInput{RequestID: minuteID()}
	a, err := minuteRegister(s, first, q, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.stop()
	b, err := minuteRegister(s, second, q, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.stop()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire minuteWire
		if json.NewDecoder(r.Body).Decode(&wire) != nil || wire != a.wire {
			t.Error("wrong cancel wire")
		}
		fmt.Fprint(w, `{"cancelled":true}`)
	}))
	defer core.Close()
	app.Post("/cancel", cancelMinute(&Deps{WebSessions: s, RustEngine: core.URL}))
	raw, _ := json.Marshal(q)
	webDo(t, app, webRequest("POST", "/cancel", string(raw), firstCookie), 200).Body.Close()
	if a.ctx.Err() == nil {
		t.Fatal("owner was not cancelled")
	}
	if b.ctx.Err() != nil {
		t.Fatal("another session with the same request id was cancelled")
	}
}

func minuteAcquisitionByCore(t *testing.T, coreURL string) *minuteAcquisition {
	t.Helper()
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	var found *minuteAcquisition
	for _, a := range minuteRegistry.acquisitions {
		if strings.HasPrefix(a.binding, "|"+coreURL+"|") {
			if found != nil {
				t.Fatalf("multiple acquisitions for %s", coreURL)
			}
			found = a
		}
	}
	return found
}

func expireAcquisitions(t *testing.T, coreURL string) {
	t.Helper()
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	for _, a := range minuteRegistry.acquisitions {
		if strings.HasPrefix(a.binding, "|"+coreURL+"|") {
			a.expire()
		}
	}
}

// The binding key uses the wall-clock minute while a producer page wire ends
// 20 s after the session clock. Start 18 s behind the wall clock so the real
// deadline passes in about 2 s, and wait until the shifted start and the later
// request still fall inside one minute.
func minuteFixtureBars(asOf string) []chartCacheBar {
	at, err := time.Parse(time.RFC3339, asOf)
	if err != nil {
		at = time.Now().UTC()
	}
	return []chartCacheBar{
		p3cBar(at.Add(-3*time.Minute).Unix(), 1, "Closed"),
		p3cBar(at.Add(-2*time.Minute).Unix(), 1, "Closed"),
		p3cBar(at.Add(-time.Minute).Unix(), 1, "Closed"),
	}
}

func waitForMinuteReuseWindow(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		if second := time.Now().UTC().Second(); second >= 18 && second <= 52 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("minute reuse window never opened")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// A new first-page consumer (new request_id) in the same minute must not inherit
// a producer page wire that already ended: the wire ends after 20 s while the
// acquisition stays resident until its idle limit (20 s more). KR and US share
// the same acquisition path.
func TestMinuteFirstPageStartsNewAcquisitionAfterWireDeadline(t *testing.T) {
	waitForMinuteReuseWindow(t)
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			app, sessions, now := webSessionFixture(t)
			*now = time.Now().UTC().Add(-18 * time.Second)
			cookie := webLogin(t, app, "")
			provider := "KIS"
			base := "/api/markets/realtime/minute-candles/005930"
			values := url.Values{"market": {"J"}, "period": {"1m"}}
			if market == "us" {
				provider = "LS"
				base = "/api/markets/overseas/candles/AAPL"
				values = url.Values{"view": {"desk_all_sessions_v1"}, "session": {"all"}, "exchange": {"NAS"}, "period": {"1m"}, "limit": {"1680"}}
			}

			var mu sync.Mutex
			var servers, consumers []minuteWire
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in chartSeriesRequest
				if json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == nil || in.DisplayAcquisition == nil {
					t.Error("missing first page controls")
					w.WriteHeader(400)
					return
				}
				mu.Lock()
				consumers = append(consumers, *in.Control)
				servers = append(servers, in.DisplayAcquisition.AcquisitionControl)
				mu.Unlock()
				token := strings.Repeat(in.Control.RequestID[:1], 64)
				a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "fixture", Revision: 1,
					Continuation: &token, Authority: time.Now().Unix() / 60 * 60, Generation: in.DisplayAcquisition.RequestGeneration,
					Deadline: in.DisplayAcquisition.AcquisitionControl.Deadline, Calls: 1}
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: provider, Health: "unverified", ProviderCalls: 1,
					Bars: minuteFixtureBars(in.AsOf), Acquisition: a}
				json.NewEncoder(w).Encode(out)
			}))
			defer core.Close()
			defer expireAcquisitions(t, core.URL)

			d := &Deps{WebSessions: sessions, RustEngine: core.URL}
			RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
			RegisterOverseasChart(app.Group("/api/markets/overseas"), d)
			page := func(id, token string) string {
				query := url.Values{}
				for k, v := range values {
					query[k] = v
				}
				query.Set("acquisition", "first_page_v1")
				query.Set("request_generation", "7")
				query.Set("request_id", id)
				if token != "" {
					query.Set("continuation", token)
				}
				return base + "?" + query.Encode()
			}
			read := func(id, token string, want int) map[string]any {
				t.Helper()
				res := webDo(t, app, webRequest("GET", page(id, token), "", cookie), want)
				var body map[string]any
				json.NewDecoder(res.Body).Decode(&body)
				return body
			}
			threeBars := func(body map[string]any) {
				t.Helper()
				rows, ok := body["candles"].([]any)
				if !ok || len(rows) != 3 {
					t.Fatalf("first page candles=%v want 3", body["candles"])
				}
			}

			firstID := minuteID()
			first := read(firstID, "", 200)
			threeBars(first)
			acquired := first["chart_acquisition"].(map[string]any)
			oldToken := acquired["continuation"].(string)
			deadline := int64(acquired["deadline_ms"].(float64))
			old := minuteAcquisitionByCore(t, core.URL)
			if old == nil {
				t.Fatal("first page did not register an acquisition")
			}
			// The real wire deadline must pass before the second request.
			time.Sleep(time.Until(time.UnixMilli(deadline)) + 300*time.Millisecond)
			*now = time.Now().UTC()

			// Same URL, same minute, new request id: the retired acquisition must
			// not turn this into 410.
			second := read(minuteID(), "", 200)
			threeBars(second)
			fresh := minuteAcquisitionByCore(t, core.URL)
			if fresh == nil || fresh == old || fresh.binding != old.binding {
				t.Fatalf("second request did not start a new acquisition: old=%p fresh=%p", old, fresh)
			}
			if old.server.ctx.Err() == nil {
				t.Fatal("retired acquisition still owns its producer wire")
			}
			mu.Lock()
			if len(servers) != 2 || servers[0].RequestID == servers[1].RequestID {
				t.Fatalf("second request reused the retired producer wire: %+v", servers)
			}
			mu.Unlock()

			// Repeated first-page loads through the window edge all stay 200 and share
			// the live acquisition.
			for i := 0; i < 3; i++ {
				threeBars(read(minuteID(), "", 200))
				if got := minuteAcquisitionByCore(t, core.URL); got != fresh {
					t.Fatalf("repeat %d registered another acquisition", i)
				}
			}
			mu.Lock()
			for i := 2; i < len(servers); i++ {
				if servers[i] != servers[1] {
					t.Errorf("repeat %d left the shared producer page", i)
				}
			}
			reads := len(consumers)
			mu.Unlock()

			// The replaced acquisition's late continuation keeps the #29 contract.
			read(firstID, oldToken, 410)
			if reads != 5 {
				t.Fatalf("retired continuation reached Core: %d reads", reads)
			}
		})
	}
}

// While the last consumer's cancel is being confirmed the acquisition is
// closing. A new first-page consumer must start its own acquisition, and the
// old cleanup must not remove it from the registry.
func TestMinuteFirstPageStartsNewAcquisitionWhileClosing(t *testing.T) {
	app, sessions, now := webSessionFixture(t)
	*now = time.Now().UTC()
	cookie := webLogin(t, app, "")

	var mu sync.Mutex
	var serverWire minuteWire
	reads := 0
	var blockOnce sync.Once
	cancelEntered := make(chan struct{})
	releaseCancel := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCancel) }) }
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/history-cache/cancel" {
			var wire minuteWire
			json.NewDecoder(r.Body).Decode(&wire)
			mu.Lock()
			producer := wire == serverWire
			mu.Unlock()
			if producer {
				blockOnce.Do(func() { close(cancelEntered) })
				<-releaseCancel
			}
			fmt.Fprint(w, `{"cancelled":true}`)
			return
		}
		var in chartSeriesRequest
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == nil || in.DisplayAcquisition == nil {
			t.Error("missing first page controls")
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		reads++
		serverWire = in.DisplayAcquisition.AcquisitionControl
		wire := serverWire
		mu.Unlock()
		o := in.DisplayAcquisition
		state, revision := "partial", 1
		var token *string
		if o.Continuation == "" {
			value := strings.Repeat(in.Control.RequestID[:1], 64)
			token = &value
		} else {
			state, revision = "finished", 2
		}
		a := &chartAcquisition{Contract: "minute_first_page_v1", State: state, ID: "fixture", Revision: revision,
			Continuation: token, Authority: time.Now().Unix() / 60 * 60, Generation: o.RequestGeneration,
			Deadline: wire.Deadline, Calls: revision}
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "unverified", ProviderCalls: revision,
			Bars: minuteFixtureBars(in.AsOf), Acquisition: a}
		if state == "finished" {
			out.Verified, out.Health = true, "healthy"
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	defer expireAcquisitions(t, core.URL)
	defer release()

	d := &Deps{WebSessions: sessions, RustEngine: core.URL}
	RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
	page := func(id, token string) string {
		values := url.Values{"market": {"J"}, "period": {"1m"}, "acquisition": {"first_page_v1"},
			"request_generation": {"7"}, "request_id": {id}}
		if token != "" {
			values.Set("continuation", token)
		}
		return "/api/markets/realtime/minute-candles/005930?" + values.Encode()
	}
	read := func(id, token string, want int) map[string]any {
		t.Helper()
		res := webDo(t, app, webRequest("GET", page(id, token), "", cookie), want)
		var body map[string]any
		json.NewDecoder(res.Body).Decode(&body)
		return body
	}

	firstID := minuteID()
	first := read(firstID, "", 200)
	if rows, ok := first["candles"].([]any); !ok || len(rows) != 3 {
		t.Fatalf("first page candles=%v want 3", first["candles"])
	}
	old := minuteAcquisitionByCore(t, core.URL)
	if old == nil {
		t.Fatal("first page did not register an acquisition")
	}

	type cancelResult struct {
		status int
		err    error
	}
	cancelled := make(chan cancelResult, 1)
	raw, _ := json.Marshal(minuteInput{RequestID: firstID})
	go func() {
		res, err := app.Test(webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), -1)
		if err != nil {
			cancelled <- cancelResult{err: err}
			return
		}
		res.Body.Close()
		cancelled <- cancelResult{status: res.StatusCode}
	}()
	select {
	case <-cancelEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("producer cancel was not reached")
	}

	secondID := minuteID()
	second := read(secondID, "", 200)
	if rows, ok := second["candles"].([]any); !ok || len(rows) != 3 {
		t.Fatalf("closing-window candles=%v want 3", second["candles"])
	}
	fresh := minuteAcquisitionByCore(t, core.URL)
	if fresh == nil || fresh == old || fresh.binding != old.binding {
		t.Fatalf("closing window did not start a new acquisition: old=%p fresh=%p", old, fresh)
	}

	release()
	select {
	case got := <-cancelled:
		if got.err != nil || got.status != 200 {
			t.Fatalf("cancel status=%d err=%v", got.status, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not finish")
	}

	if got := minuteAcquisitionByCore(t, core.URL); got != fresh {
		t.Fatal("old acquisition cleanup removed the replacement")
	}
	if old.server.ctx.Err() == nil {
		t.Fatal("old producer wire survived its cancel")
	}

	// The replacement still serves its next page after the old cleanup.
	next := read(secondID, second["chart_acquisition"].(map[string]any)["continuation"].(string), 200)
	if next["chart_acquisition"].(map[string]any)["state"] != "finished" {
		t.Fatal("replacement continuation failed")
	}
	mu.Lock()
	total := reads
	mu.Unlock()
	if total != 3 {
		t.Fatalf("core reads=%d want 3", total)
	}
}

// The idle cancel arrives after the page wire's 20 s deadline. The confirmation
// must still reach Core on its own lifetime, release the retired acquisition, and
// keep a real Core failure visible as a 503.
func TestMinuteCancelAfterPageWireDeadline(t *testing.T) {
	previousTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = previousTTL }()

	for _, outcome := range []string{"confirmed", "core-failure"} {
		t.Run(outcome, func(t *testing.T) {
			app, sessions, now := webSessionFixture(t)
			*now = time.Now().UTC()
			cookie := webLogin(t, app, "")
			var mu sync.Mutex
			var cancelled []minuteWire
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/history-cache/cancel" {
					var wire minuteWire
					if json.NewDecoder(r.Body).Decode(&wire) != nil || wire.RequestID == "" || wire.Deadline-wire.Started != 20000 {
						t.Error("cancel did not carry the original wire")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					mu.Lock()
					cancelled = append(cancelled, wire)
					mu.Unlock()
					if outcome == "core-failure" {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					fmt.Fprint(w, `{"cancelled":true}`)
					return
				}
				var in chartSeriesRequest
				if r.URL.Path != "/api/history-cache" || json.NewDecoder(r.Body).Decode(&in) != nil ||
					in.Control == nil || in.DisplayAcquisition == nil {
					t.Error("unexpected Core read")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				token := strings.Repeat(in.Control.RequestID[:1], 64)
				a := &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "retired", Revision: 1,
					Continuation: &token, Deadline: in.DisplayAcquisition.AcquisitionControl.Deadline,
					Generation: in.DisplayAcquisition.RequestGeneration, Calls: 1}
				json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS",
					Health: "unverified", Bars: []chartCacheBar{}, Acquisition: a, ProviderCalls: 1})
			}))
			defer core.Close()
			defer expireAcquisitions(t, core.URL)
			d := &Deps{WebSessions: sessions, RustEngine: core.URL}
			RegisterMarketRedis(app.Group("/api/markets/realtime"), d)

			id := minuteID()
			values := url.Values{"market": {"J"}, "period": {"1m"}, "acquisition": {"first_page_v1"},
				"request_generation": {"7"}, "request_id": {id}}
			webDo(t, app, webRequest("GET", "/api/markets/realtime/minute-candles/005930?"+values.Encode(), "", cookie), 200).Body.Close()
			a := minuteAcquisitionByCore(t, core.URL)
			if a == nil {
				t.Fatal("first page did not register an acquisition")
			}

			minuteRegistry.Lock()
			var page *minuteEntry
			for _, c := range minuteRegistry.consumers {
				if c.acquisition == a {
					page = c.active
					break
				}
			}
			if page != nil {
				started := time.Now().Add(-21 * time.Second).UnixMilli()
				page.wire.Started, page.wire.Deadline = started, started+minuteLimit.Milliseconds()
			}
			minuteRegistry.Unlock()
			if page == nil {
				t.Fatal("page wire missing")
			}

			raw, _ := json.Marshal(minuteInput{RequestID: id})
			status := 200
			if outcome == "core-failure" {
				status = 503
			}
			webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), status).Body.Close()

			if outcome == "core-failure" {
				if got := minuteAcquisitionByCore(t, core.URL); got != a {
					t.Fatal("unconfirmed cancel dropped the acquisition")
				}
				return
			}
			if got := minuteAcquisitionByCore(t, core.URL); got != nil {
				t.Fatal("retired last consumer's acquisition stayed registered")
			}
			mu.Lock()
			count := len(cancelled)
			mu.Unlock()
			if count != 2 {
				t.Fatalf("confirmed cancels=%d want 2 (consumer and producer)", count)
			}
		})
	}
}

// The general path's last consumer also confirms through its shared flight after
// the consumer wire has retired; the fresh confirmation lifetime must reach
// Core instead of failing on the old deadline.
func TestMinuteSharedCancelAfterWireDeadline(t *testing.T) {
	previousTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = previousTTL }()

	app, sessions, now := webSessionFixture(t)
	*now = time.Now().UTC()
	cookie := webLogin(t, app, "")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var producer minuteWire
	var cancelled []minuteWire
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/history-cache/cancel" {
			var wire minuteWire
			if json.NewDecoder(r.Body).Decode(&wire) == nil {
				mu.Lock()
				cancelled = append(cancelled, wire)
				mu.Unlock()
			}
			fmt.Fprint(w, `{"cancelled":true}`)
			return
		}
		var in chartSeriesRequest
		if r.URL.Path != "/api/history-cache" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == nil {
			t.Error("unexpected Core read")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		producer = *in.Control
		mu.Unlock()
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer core.Close()
	defer once.Do(func() { close(release) })
	d := p3cPinnedDeps(core.URL)
	d.WebSessions = sessions
	RegisterMarketRedis(app.Group("/api/markets/realtime"), d)

	id := minuteID()
	type result struct {
		status int
		err    error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := app.Test(webRequest("GET", "/api/markets/realtime/minute-candles/005930?request_id="+id, "", cookie), -1)
		if err != nil {
			done <- result{err: err}
			return
		}
		resp.Body.Close()
		done <- result{status: resp.StatusCode}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("GET did not reach Core")
	}

	mu.Lock()
	producerWire := producer
	mu.Unlock()
	if producerWire.RequestID == "" || producerWire.RequestID == id {
		t.Fatalf("Core did not receive an independent shared producer wire: %+v", producerWire)
	}

	minuteRegistry.Lock()
	var entry *minuteEntry
	for _, e := range minuteRegistry.entries {
		if e.wire.RequestID == id {
			entry = e
			break
		}
	}
	if entry != nil {
		started := time.Now().Add(-21 * time.Second).UnixMilli()
		entry.wire.Started, entry.wire.Deadline = started, started+minuteLimit.Milliseconds()
	}
	minuteRegistry.Unlock()
	if entry == nil {
		t.Fatal("consumer wire missing")
	}
	entry.mu.Lock()
	waiter := entry.chartWaiter
	entry.mu.Unlock()
	if waiter == nil || waiter.flight == nil {
		t.Fatal("consumer did not join a shared flight")
	}
	flight := waiter.flight
	// The flight runs the producer read and the producer cancel confirmation in
	// the background. Both must end before the mock Core closes.
	defer func() {
		once.Do(func() { close(release) })
		select {
		case <-flight.done:
		case <-time.After(5 * time.Second):
			t.Error("shared flight did not finish")
		}
		select {
		case <-flight.stopped:
		case <-time.After(5 * time.Second):
			t.Error("shared flight stop confirmation did not finish")
		}
	}()

	raw, _ := json.Marshal(minuteInput{RequestID: id})
	webDo(t, app, webRequest("POST", "/api/markets/realtime/minute-candles/cancel", string(raw), cookie), 200).Body.Close()
	select {
	case got := <-done:
		if got.err != nil || got.status != httpStatusClientClosedRequest {
			t.Fatalf("cancelled GET status=%d err=%v want=%d", got.status, got.err, httpStatusClientClosedRequest)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled GET did not finish")
	}

	mu.Lock()
	confirmedCancels := append([]minuteWire(nil), cancelled...)
	mu.Unlock()
	confirmed := false
	for _, wire := range confirmedCancels {
		if wire == producerWire {
			confirmed = true
		}
	}
	if !confirmed {
		t.Fatalf("shared producer wire was not confirmed: producer=%+v cancels=%+v", producerWire, confirmedCancels)
	}
}
