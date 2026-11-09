package handlers

// Request-local minute control. Internal callers retain the existing host/network trust boundary.
import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

type minuteWire struct {
	RequestID string `json:"request_id"`
	OwnerID   string `json:"owner_id"`
	Started   int64  `json:"started_at_ms"`
	Deadline  int64  `json:"deadline_ms"`
}
type minuteInput struct {
	RequestID string  `json:"request_id"`
	Started   int64   `json:"started_at_ms"`
	Deadline  int64   `json:"deadline_ms"`
	AnchorID  string  `json:"anchor_id"`
	Elapsed   float64 `json:"elapsed_ms"`
	RTT       float64 `json:"rtt_ms"`
}

var minuteFields = []string{"request_id", "started_at_ms", "deadline_ms", "anchor_id", "elapsed_ms", "rtt_ms"}

type minuteEntry struct {
	wire         minuteWire
	input        minuteInput
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex // Serializes transport dispatch against the close barrier.
	closed       bool
	acquisition  *minuteAcquisition
	scope, token string
	generation   uint64
}
type minuteContextKey struct{}

var minuteRegistry = struct {
	sync.Mutex
	entries map[string]*minuteEntry
}{entries: map[string]*minuteEntry{}}

func minuteID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}
func minuteKey(c minuteWire) string { return c.OwnerID + ":" + c.RequestID }
func (e *minuteEntry) stop()        { e.cancel(); e.mu.Lock(); e.closed = true; e.mu.Unlock() }
func (e *minuteEntry) send(do func() (*http.Response, error)) (*http.Response, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.ctx.Err() != nil {
		return nil, fmt.Errorf("minute request ended")
	}
	log.Printf("minute-control request_id=%q event=dispatch at_ms=%d", e.wire.RequestID, time.Now().UnixMilli())
	return do()
}
func minuteContext(c *fiber.Ctx) context.Context {
	if e, ok := c.Locals("minute-control").(*minuteEntry); ok {
		ctx := context.WithValue(e.ctx, minuteContextKey{}, e)
		if option, ok := c.Locals("minute-acquisition").(*minuteAcquisitionRequest); ok {
			ctx = context.WithValue(ctx, minuteAcquisitionContextKey{}, option)
		}
		return ctx
	}
	return context.Background()
}
func minuteRegister(s *WebSessions, session *WebSession, q minuteInput, cancel bool) (*minuteEntry, error) {
	now := s.now()
	s.mu.Lock()
	owner := session.minuteOwner
	stamp, anchorOK := session.minuteAnchors[q.AnchorID]
	s.mu.Unlock()
	if owner == "" || q.RequestID == "" || len(q.RequestID) > 64 || q.Deadline <= now.UnixMilli() {
		return nil, fmt.Errorf("minute control expired or invalid")
	}
	wire := minuteWire{q.RequestID, owner, q.Started, q.Deadline}
	key := minuteKey(wire)
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	for k, e := range minuteRegistry.entries {
		if e.wire.Deadline <= now.UnixMilli() {
			e.cancel()
			delete(minuteRegistry.entries, k)
		}
	}
	if e := minuteRegistry.entries[key]; e != nil {
		if e.input != q {
			return nil, fmt.Errorf("minute control mismatch")
		}
		if !cancel {
			return nil, fmt.Errorf("minute request already registered")
		}
		return e, nil
	}
	start := float64(stamp.UnixMilli()) + q.Elapsed - q.RTT
	if !anchorOK || now.Sub(stamp) < 0 || now.Sub(stamp) > 20*time.Second || math.IsNaN(start) || math.IsInf(start, 0) || q.RTT < 0 || math.IsNaN(q.RTT) || math.IsInf(q.RTT, 0) ||
		q.Started != int64(math.Floor(start)) || q.Deadline-q.Started != 20000 || q.Started > now.UnixMilli() || q.Deadline-now.UnixMilli() > 20000 {
		return nil, fmt.Errorf("clock_unverified")
	}
	ctx, done := context.WithDeadline(context.Background(), time.UnixMilli(q.Deadline))
	e := &minuteEntry{wire: wire, input: q, ctx: ctx, cancel: done, closed: cancel}
	if cancel {
		done()
	}
	minuteRegistry.entries[key] = e
	return e, nil
}
func minuteQuery(raw string) (minuteInput, bool, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return minuteInput{}, true, err
	}
	present := false
	for _, k := range minuteFields {
		if _, ok := values[k]; ok {
			present = true
		}
	}
	if _, ok := values["owner_id"]; ok {
		return minuteInput{}, true, fmt.Errorf("owner is server assigned")
	}
	if !present {
		return minuteInput{}, false, nil
	}
	for _, k := range minuteFields {
		if len(values[k]) != 1 || values.Get(k) == "" {
			return minuteInput{}, true, fmt.Errorf("partial minute control")
		}
	}
	q := minuteInput{RequestID: values.Get("request_id"), AnchorID: values.Get("anchor_id")}
	if q.Started, err = strconv.ParseInt(values.Get("started_at_ms"), 10, 64); err != nil {
		return q, true, err
	}
	if q.Deadline, err = strconv.ParseInt(values.Get("deadline_ms"), 10, 64); err != nil {
		return q, true, err
	}
	if q.Elapsed, err = strconv.ParseFloat(values.Get("elapsed_ms"), 64); err != nil {
		return q, true, err
	}
	q.RTT, err = strconv.ParseFloat(values.Get("rtt_ms"), 64)
	return q, true, err
}
func controlledMinute(d *Deps, next fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		option, optionErr := minuteAcquisitionQuery(c)
		if optionErr != nil {
			return errJSON(c, 400, "invalid chart acquisition")
		}
		q, present, err := minuteQuery(string(c.Request().URI().QueryString()))
		if err != nil {
			return errJSON(c, 400, "invalid minute control")
		}
		if !present {
			if option != nil {
				return errJSON(c, 400, "minute control required")
			}
			return next(c)
		}
		if d.WebSessions == nil {
			return errJSON(c, 503, "web_auth_unavailable")
		}
		session, err := d.WebSessions.Validate(c, c.Method(), "")
		if session == nil {
			return err
		}
		var e *minuteEntry
		if option != nil && option.Continuation != "" {
			minuteRegistry.Lock()
			e = minuteRegistry.entries[minuteKey(minuteWire{OwnerID: session.minuteOwner, RequestID: q.RequestID})]
			minuteRegistry.Unlock()
			if e == nil || q.Deadline <= d.WebSessions.now().UnixMilli() {
				return errJSON(c, 410, "acquisition_expired")
			}
			e.mu.Lock()
			valid := e.input == q && e.scope == option.scope && e.generation == option.RequestGeneration && e.token == option.Continuation
			ended := e.closed || e.ctx.Err() != nil
			e.mu.Unlock()
			if !valid {
				return errJSON(c, 400, "acquisition_rejected")
			}
			if ended {
				return errJSON(c, 410, "acquisition_expired")
			}
		} else {
			e, err = minuteRegister(d.WebSessions, session, q, false)
		}
		if err != nil {
			return errJSON(c, 400, err.Error())
		}
		defer func() {
			e.mu.Lock()
			attached := e.acquisition != nil
			e.mu.Unlock()
			if option == nil || !attached {
				e.stop()
			}
		}()
		c.Locals("minute-control", e)
		if option != nil {
			option.consumer = e
			c.Locals("minute-acquisition", option)
		}
		if err := next(c); err != nil {
			return err
		}
		if option != nil && option.result != nil {
			return minuteAcquisitionResponse(c, *option.result)
		}
		return nil
	}
}
func cancelMinute(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d.WebSessions == nil {
			return errJSON(c, 503, "web_auth_unavailable")
		}
		session, err := d.WebSessions.Validate(c, c.Method(), "")
		if session == nil {
			return err
		}
		dec := json.NewDecoder(bytes.NewReader(c.Body()))
		token, err := dec.Token()
		if err != nil || token != json.Delim('{') {
			return errJSON(c, 400, "invalid cancel")
		}
		fields := map[string]json.RawMessage{}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return errJSON(c, 400, "invalid cancel")
			}
			key := k.(string)
			if _, ok := fields[key]; ok {
				return errJSON(c, 400, "duplicate cancel control")
			}
			var v json.RawMessage
			if dec.Decode(&v) != nil {
				return errJSON(c, 400, "invalid cancel")
			}
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return errJSON(c, 400, "invalid cancel control")
			}
			fields[key] = v
		}
		if _, err = dec.Token(); err != nil {
			return errJSON(c, 400, "invalid cancel")
		}
		if _, err = dec.Token(); err != io.EOF {
			return errJSON(c, 400, "invalid cancel")
		}
		body, _ := json.Marshal(fields)
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		var q minuteInput
		if decoder.Decode(&q) != nil || len(fields) != len(minuteFields) {
			return errJSON(c, 400, "invalid cancel")
		}
		e, err := minuteRegister(d.WebSessions, session, q, true)
		if err != nil {
			return errJSON(c, 400, err.Error())
		}
		accepted := time.Now().UnixMilli()
		log.Printf("minute-control request_id=%q event=cancel_accepted at_ms=%d", q.RequestID, accepted)
		e.stop()
		e.mu.Lock()
		a := e.acquisition
		e.mu.Unlock()
		if a != nil {
			a.attach.Lock()
			defer a.attach.Unlock()
		}
		payload, _ := json.Marshal(e.wire)
		ctx, done := context.WithDeadline(context.Background(), time.UnixMilli(e.wire.Deadline))
		defer done()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache/cancel", bytes.NewReader(payload))
		if err != nil {
			return errJSON(c, 503, "cancel unconfirmed")
		}
		req.Header.Set("Content-Type", "application/json")
		response, err := httpClientFactory(20 * time.Second).Do(req)
		if err != nil {
			return errJSON(c, 503, "cancel unconfirmed")
		}
		defer response.Body.Close()
		var ack struct {
			Cancelled bool `json:"cancelled"`
		}
		if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&ack) != nil || !ack.Cancelled {
			return errJSON(c, 503, "cancel unconfirmed")
		}
		if a != nil {
			minuteAcquisitions.Lock()
			delete(a.consumers, e)
			if len(a.consumers) == 0 {
				a.server.stop()
			}
			minuteAcquisitions.Unlock()
		}
		ackAt := time.Now().UnixMilli()
		log.Printf("minute-control request_id=%q event=cancel_ack at_ms=%d", q.RequestID, ackAt)
		return c.JSON(fiber.Map{"request_id": q.RequestID, "state": "cancelled", "gate_closed": true, "core_ack": true, "accepted_at_ms": accepted, "ack_at_ms": ackAt})
	}
}

func internalMinute(c *fiber.Ctx) (*minuteEntry, error) {
	present := false
	for _, k := range []string{"owner_id", "request_id", "started_at_ms", "deadline_ms"} {
		if c.Query(k) != "" {
			present = true
		}
	}
	if !present {
		return nil, nil
	}
	v, err := url.ParseQuery(string(c.Request().URI().QueryString()))
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"owner_id", "request_id", "started_at_ms", "deadline_ms"} {
		if len(v[k]) != 1 || v.Get(k) == "" {
			return nil, fmt.Errorf("partial internal control")
		}
	}
	start, err := strconv.ParseInt(v.Get("started_at_ms"), 10, 64)
	if err != nil {
		return nil, err
	}
	deadline, err := strconv.ParseInt(v.Get("deadline_ms"), 10, 64)
	if err != nil {
		return nil, err
	}
	w := minuteWire{v.Get("request_id"), v.Get("owner_id"), start, deadline}
	minuteRegistry.Lock()
	e := minuteRegistry.entries[minuteKey(w)]
	minuteRegistry.Unlock()
	if e == nil || e.wire != w || e.ctx.Err() != nil {
		return nil, fmt.Errorf("minute request ended")
	}
	return e, nil
}

// Only screen-minute requests opt into this lifetime. Core owns revision
// snapshots and the shared future; HTTP requests are never its owners.
type minuteAcquisitionContextKey struct{}
type minuteAcquisitionRequest struct {
	RequestGeneration  uint64     `json:"request_generation"`
	Continuation       string     `json:"continuation,omitempty"`
	AcquisitionControl minuteWire `json:"acquisition_control"`
	scope              string
	consumer           *minuteEntry
	result             *chartCacheResponse
}
type chartAcquisition struct {
	Contract           string          `json:"contract"`
	State              string          `json:"state"`
	ID                 string          `json:"acquisition_id"`
	Revision           int             `json:"revision"`
	Continuation       *string         `json:"continuation"`
	Authority          int64           `json:"api_authority_before"`
	Generation         uint64          `json:"request_generation"`
	Deadline           int64           `json:"deadline_ms"`
	Calls              int             `json:"provider_calls_total"`
	Rows               json.RawMessage `json:"display_rows"`
	Complete           bool            `json:"complete"`
	PaginationComplete bool            `json:"pagination_complete"`
}
type minuteAcquisition struct {
	attach    sync.Mutex // Register starts before a detach may remove the last core consumer.
	cached    sync.Once
	server    *minuteEntry
	original  chartSeriesRequest
	consumers map[*minuteEntry]bool
}

var minuteAcquisitions = struct {
	sync.Mutex
	entries map[string]*minuteAcquisition
}{entries: map[string]*minuteAcquisition{}}

func minuteAcquisitionQuery(c *fiber.Ctx) (*minuteAcquisitionRequest, error) {
	q, err := url.ParseQuery(string(c.Request().URI().QueryString()))
	if err != nil {
		return nil, err
	}
	_, mode := q["acquisition"]
	_, token := q["continuation"]
	if !mode && !token {
		return nil, nil
	}
	if len(q["acquisition"]) != 1 || q.Get("acquisition") != "first_page_v1" || len(q["request_generation"]) != 1 ||
		(token && (len(q["continuation"]) != 1 || len(q.Get("continuation")) != 64)) {
		return nil, fmt.Errorf("invalid acquisition")
	}
	g, err := strconv.ParseUint(q.Get("request_generation"), 10, 64)
	if err != nil {
		return nil, err
	}
	// The alternate US feed route, daily paths, and validation reads do not
	// consume display-only input. KR and US history use the same option.
	if !strings.HasSuffix(c.Query("period", "1m"), "m") || c.Query("validation") != "" ||
		(strings.Contains(c.Path(), "/overseas/") && (c.Query("view") != "desk_all_sessions_v1" || c.Query("session") != "all")) ||
		usMinuteCandlesRequested(c.Query("market")) {
		return nil, fmt.Errorf("minute display required")
	}
	o := &minuteAcquisitionRequest{RequestGeneration: g, Continuation: q.Get("continuation")}
	for _, k := range append(append([]string{}, minuteFields...), "acquisition", "continuation", "request_generation") {
		q.Del(k)
	}
	o.scope = c.Path() + "?" + q.Encode()
	return o, nil
}

func serveMinuteAcquisition(ctx context.Context, d *Deps, in chartSeriesRequest, now time.Time, o *minuteAcquisitionRequest) (out chartCacheResponse, failure string) {
	defer func() { o.result = &out }()
	e := o.consumer
	key := chartSeriesCacheKey(d, in, now)
	if o.Continuation == "" {
		chartMinuteCache.Lock()
		cached, hit := chartMinuteCache.entries[key]
		chartMinuteCache.Unlock()
		if hit && chartSeriesReusable(cached, now) {
			out = cached.out
			out.Acquisition = nil // Completed cache hits use the existing decoder, without old control metadata.
			return out, ""
		}
	}
	minuteAcquisitions.Lock()
	e.mu.Lock()
	a := e.acquisition
	if a == nil && o.Continuation == "" {
		binding := d.DataRoot + "|" + key
		a = minuteAcquisitions.entries[binding]
		if a == nil {
			if len(minuteAcquisitions.entries) >= 8 {
				e.mu.Unlock()
				minuteAcquisitions.Unlock()
				return chartCacheResponse{HTTPStatus: 503}, "획득 용량 초과"
			}
			wire := minuteWire{RequestID: minuteID(), OwnerID: minuteID(), Started: e.wire.Started, Deadline: e.wire.Deadline}
			serverCtx, cancel := context.WithDeadline(context.Background(), time.UnixMilli(wire.Deadline))
			server := &minuteEntry{wire: wire, ctx: serverCtx, cancel: cancel}
			minuteRegistry.Lock()
			minuteRegistry.entries[minuteKey(wire)] = server
			minuteRegistry.Unlock()
			// Fiber query/param strings borrow a reusable request buffer. Retain owned DTO bytes.
			encoded, _ := json.Marshal(in)
			var original chartSeriesRequest
			_ = json.Unmarshal(encoded, &original)
			a = &minuteAcquisition{server: server, original: original, consumers: map[*minuteEntry]bool{}}
			minuteAcquisitions.entries[binding] = a
			go func() {
				<-serverCtx.Done()
				server.stop()
				minuteAcquisitions.Lock()
				delete(minuteAcquisitions.entries, binding)
				minuteAcquisitions.Unlock()
				minuteRegistry.Lock()
				delete(minuteRegistry.entries, minuteKey(wire))
				minuteRegistry.Unlock()
			}()
		}
		e.acquisition, e.scope, e.generation = a, o.scope, o.RequestGeneration
	}
	e.mu.Unlock()
	if a == nil || a.server.ctx.Err() != nil || e.ctx.Err() != nil {
		minuteAcquisitions.Unlock()
		return chartCacheResponse{HTTPStatus: 410}, "acquisition_expired"
	}
	minuteAcquisitions.Unlock()
	if o.Continuation == "" {
		a.attach.Lock()
		defer a.attach.Unlock()
	}
	if e.ctx.Err() != nil || a.server.ctx.Err() != nil {
		return chartCacheResponse{HTTPStatus: 410}, "acquisition_expired"
	}
	minuteAcquisitions.Lock()
	if !a.consumers[e] && len(a.consumers) >= 1024 {
		minuteAcquisitions.Unlock()
		return chartCacheResponse{HTTPStatus: 503}, "획득 용량 초과"
	}
	a.consumers[e] = true
	minuteAcquisitions.Unlock()
	// Restore B0/range/as_of after a browser round trip, even across a minute.
	in = a.original
	in.Control = &e.wire
	option := *o
	option.AcquisitionControl = a.server.wire
	in.DisplayAcquisition = &option
	out, failure = serveChartSeries(a.server.ctx, d, in, mustChartAsOf(in.AsOf))
	if out.Acquisition != nil {
		e.mu.Lock()
		if out.Acquisition.Continuation != nil {
			e.token = *out.Acquisition.Continuation
		}
		e.mu.Unlock()
	}
	if e.ctx.Err() != nil {
		if len(out.Bars) == 0 {
			return chartCacheResponse{HTTPStatus: 410}, "조회 시간이 지났습니다"
		}
		out.Verified, out.Health, out.Reason = false, "query_failed", "history_consumer_expired"
		if out.Acquisition != nil {
			expired := *out.Acquisition
			expired.State, expired.Continuation = "expired", nil
			out.Acquisition = &expired
		}
	}
	if out.Acquisition != nil && out.Acquisition.State == "finished" {
		a.cached.Do(func() { storeChartSeriesResult(a.server.ctx, d, in, mustChartAsOf(in.AsOf), out, failure) })
	}
	return out, failure
}
func mustChartAsOf(raw string) time.Time { at, _ := time.Parse(time.RFC3339, raw); return at }

func minuteAcquisitionResponse(c *fiber.Ctx, out chartCacheResponse) error {
	if out.HTTPStatus != 0 {
		return errJSON(c, out.HTTPStatus, "acquisition_rejected")
	}
	if out.Acquisition == nil {
		return nil
	} // An existing complete cache hit.
	a := out.Acquisition
	if a.State != "finished" {
		status, kind, reason := 200, "acquisition_partial", "불러오는 중"
		if a.State == "expired" {
			status, kind, reason = 410, "acquisition_expired", "조회 만료"
		}
		if a.State == "failed" {
			status, kind, reason = 502, "query_failed", "조회 실패"
		}
		failure := ""
		if status != 200 {
			failure = reason
		}
		return c.Status(status).JSON(fiber.Map{"candles": chartCacheMinutes(out), "cache_verified": false, "chart_acquisition": a, "empty_kind": kind, "empty_reason": reason, "error": failure})
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(c.Response().Body(), &body) != nil {
		return errJSON(c, 502, "시세 응답 확인 실패")
	}
	body["chart_acquisition"], _ = json.Marshal(a)
	return c.JSON(body)
}

// RejectDisplayAcquisition reserves the query option for the two screen-minute
// ingresses. In particular an order/watchbot/daily request cannot consume it.
func RejectDisplayAcquisition(c *fiber.Ctx) error {
	q := c.Request().URI().QueryArgs()
	if q.Has("acquisition") || q.Has("continuation") {
		allowed := false
		for _, prefix := range []string{"/api/markets/realtime/minute-candles/", "/api/markets/overseas/candles/"} {
			tail := strings.TrimPrefix(c.Path(), prefix)
			if c.Method() == "GET" && tail != c.Path() && tail != "" && !strings.Contains(tail, "/") {
				allowed = true
			}
		}
		if !allowed {
			return errJSON(c, 400, "acquisition_rejected")
		}
	}
	return c.Next()
}
