package handlers

// Request-local minute control. Internal callers retain the existing host/network trust boundary.
import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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

// The client names its request; the server owns the owner id and the 20 s limit.
type minuteInput struct {
	RequestID string `json:"request_id"`
}

const minuteLimit = 20 * time.Second

var minuteFields = []string{"request_id"}

type minuteEntry struct {
	wire        minuteWire
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex // Serializes transport dispatch against the close barrier.
	closed      bool
	consumer    *minuteConsumer
	chartWaiter *chartFlightWaiter
	pageFlight  *minutePageFlight // Guarded by minuteRegistry.
	pageReaders int               // Active Core reads on a producer wire, guarded by minuteRegistry.
}
type minuteContextKey struct{}

var minuteRegistry = struct {
	sync.Mutex
	entries      map[string]*minuteEntry
	consumers    map[string]*minuteConsumer
	acquisitions map[string]*minuteAcquisition
}{
	entries:      map[string]*minuteEntry{},
	consumers:    map[string]*minuteConsumer{},
	acquisitions: map[string]*minuteAcquisition{},
}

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
func minuteOwner(s *WebSessions, session *WebSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.minuteOwner == "" {
		session.minuteOwner = minuteID()
	}
	return session.minuteOwner
}

func minuteRegister(s *WebSessions, session *WebSession, q minuteInput, cancel bool) (*minuteEntry, error) {
	now := s.now().UnixMilli()
	owner := minuteOwner(s, session)
	if owner == "" || q.RequestID == "" || len(q.RequestID) > 64 {
		return nil, fmt.Errorf("minute control invalid")
	}
	wire := minuteWire{q.RequestID, owner, now, now + minuteLimit.Milliseconds()}
	key := minuteKey(wire)
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	pruneMinuteRegistry(now)
	if c := minuteRegistry.consumers[key]; c != nil {
		if !cancel {
			return nil, fmt.Errorf("minute request already registered")
		}
		c.cancelled = true
		return c.active, nil
	}
	if e := minuteRegistry.entries[key]; e != nil {
		if !cancel {
			return nil, fmt.Errorf("minute request already registered")
		}
		return e, nil
	}
	ctx, done := context.WithDeadline(context.Background(), time.UnixMilli(wire.Deadline))
	e := &minuteEntry{wire: wire, ctx: ctx, cancel: done, closed: cancel}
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
	return minuteInput{RequestID: values.Get("request_id")}, true, nil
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
		if option != nil {
			var status int
			e, status, err = acquisitionMinute(d.WebSessions, session, q, option)
			if err != nil {
				return errJSON(c, status, err.Error())
			}
			c.Locals("minute-acquisition", option)
			defer func() {
				minuteRegistry.Lock()
				attached := e.consumer.acquisition != nil
				minuteRegistry.Unlock()
				if !attached {
					e.stop()
				}
			}()
		} else {
			e, err = minuteRegister(d.WebSessions, session, q, false)
			if err != nil {
				return errJSON(c, 400, err.Error())
			}
			defer e.stop()
		}
		c.Locals("minute-control", e)
		if err := next(c); err != nil {
			return err
		}
		if option != nil && option.result != nil {
			return minuteAcquisitionResponse(c, *option.result, option.failure)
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
		minuteRegistry.Lock()
		var a *minuteAcquisition
		if e.consumer != nil {
			a = e.consumer.acquisition
		}
		minuteRegistry.Unlock()
		if a != nil {
			err = a.confirmCancel(d, e)
		} else {
			ctx, done := context.WithDeadline(context.Background(), time.UnixMilli(e.wire.Deadline))
			defer done()
			e.mu.Lock()
			shared := e.chartWaiter
			e.mu.Unlock()
			handled := false
			if shared != nil {
				handled, err = shared.confirmCancel(ctx)
			}
			if err == nil && !handled {
				err = confirmMinuteCancel(d, e.wire)
			}
		}
		if err != nil {
			return errJSON(c, 503, "cancel unconfirmed")
		}
		ackAt := time.Now().UnixMilli()
		log.Printf("minute-control request_id=%q event=cancel_ack at_ms=%d", q.RequestID, ackAt)
		return c.JSON(fiber.Map{"request_id": q.RequestID, "state": "cancelled", "gate_closed": true, "core_ack": true, "accepted_at_ms": accepted, "ack_at_ms": ackAt})
	}
}

func confirmMinuteCancel(d *Deps, wire minuteWire) error {
	payload, _ := json.Marshal(wire)
	ctx, done := context.WithDeadline(context.Background(), time.UnixMilli(wire.Deadline))
	defer done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache/cancel", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := httpClientFactory(minuteLimit).Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var ack struct {
		Cancelled bool `json:"cancelled"`
	}
	if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&ack) != nil || !ack.Cancelled {
		return fmt.Errorf("cancel unconfirmed")
	}
	return nil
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
	LogicalConsumerID  string     `json:"logical_consumer_id,omitempty"`
	scope              string
	page               *minuteEntry
	flight             *minutePageFlight
	result             *chartCacheResponse
	failure            string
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

// The registry lock protects the logical consumer and shared page state.
type minuteConsumer struct {
	id, scope        string
	generation       uint64
	token, pageToken string
	revision         int
	cancelled        bool
	superseded       bool // A newer first-page request from this session replaced its acquisition.
	active           *minuteEntry
	acquisition      *minuteAcquisition
}

type minuteAcquisition struct {
	cancelMu  sync.Mutex // Serialize detach acknowledgements and selection of the last consumer.
	closing   bool       // Guarded by minuteRegistry. A producer cancel is pending.
	cached    sync.Once
	binding   string
	server    *minuteEntry
	page      int
	idleUntil int64
	idleTimer *time.Timer
	original  chartSeriesRequest
	consumers map[*minuteConsumer]struct{}
}

type minutePageFlight struct {
	once    sync.Once
	out     chartCacheResponse
	failure string
}

func (a *minuteAcquisition) confirmCancel(d *Deps, e *minuteEntry) error {
	a.cancelMu.Lock()
	defer a.cancelMu.Unlock()

	minuteRegistry.Lock()
	var server *minuteEntry
	c := e.consumer
	if c.acquisition == a && len(a.consumers) == 1 {
		a.closing = true
		server = a.server
	}
	minuteRegistry.Unlock()
	if server != nil {
		server.stop()
	}
	consumerErr := confirmMinuteCancel(d, e.wire)
	if server != nil {
		if err := confirmMinuteCancel(d, server.wire); err != nil {
			return err
		}
	}
	if consumerErr != nil {
		return consumerErr
	}
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	if c.acquisition == a {
		delete(a.consumers, c)
		c.acquisition = nil
		if server != nil {
			a.expire()
		}
	}
	return nil
}

func pruneMinuteRegistry(now int64) {
	for _, a := range minuteRegistry.acquisitions {
		if a.idleUntil <= now {
			a.expire()
		}
	}
	for k, c := range minuteRegistry.consumers {
		if c.acquisition == nil && c.active.wire.Deadline+minuteLimit.Milliseconds() <= now {
			delete(minuteRegistry.consumers, k)
		}
	}
	for k, e := range minuteRegistry.entries {
		// The context owns expiry. Cancelling here could replace DeadlineExceeded
		// with Canceled before its timer runs. Keep IDs reserved one more limit.
		if e.wire.Deadline+minuteLimit.Milliseconds() <= now {
			delete(minuteRegistry.entries, k)
		}
	}
}

func registerAcquisitionWire(owner string, started int64, c *minuteConsumer) *minuteEntry {
	wire := minuteWire{minuteID(), owner, started, started + minuteLimit.Milliseconds()}
	ctx, cancel := context.WithDeadline(context.Background(), time.UnixMilli(wire.Deadline))
	e := &minuteEntry{wire: wire, ctx: ctx, cancel: cancel, consumer: c}
	key := minuteKey(wire)
	minuteRegistry.entries[key] = e
	context.AfterFunc(ctx, func() {
		minuteRegistry.Lock()
		if minuteRegistry.entries[key] == e {
			delete(minuteRegistry.entries, key)
		}
		minuteRegistry.Unlock()
	})
	return e
}

func acquisitionMinute(s *WebSessions, session *WebSession, q minuteInput, o *minuteAcquisitionRequest) (*minuteEntry, int, error) {
	owner, now := minuteOwner(s, session), s.now().UnixMilli()
	if owner == "" || q.RequestID == "" || len(q.RequestID) > 64 {
		return nil, 400, fmt.Errorf("minute control invalid")
	}
	key := minuteKey(minuteWire{OwnerID: owner, RequestID: q.RequestID})
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	pruneMinuteRegistry(now)
	c := minuteRegistry.consumers[key]
	if c == nil {
		if o.Continuation != "" {
			return nil, 410, fmt.Errorf("acquisition_expired")
		}
		if minuteRegistry.entries[key] != nil {
			return nil, 400, fmt.Errorf("minute request already registered")
		}
		c = &minuteConsumer{id: minuteID(), scope: o.scope, generation: o.RequestGeneration}
		minuteRegistry.consumers[key] = c
	} else {
		if c.scope != o.scope || c.generation != o.RequestGeneration {
			return nil, 400, fmt.Errorf("acquisition_rejected")
		}
		if c.cancelled || (c.acquisition == nil && o.Continuation != "") {
			if c.superseded && !c.cancelled {
				return nil, httpStatusClientClosedRequest, fmt.Errorf("조회 취소")
			}
			return nil, 410, fmt.Errorf("acquisition_expired")
		}
		if c.pageToken == o.Continuation {
			if c.active.ctx.Err() != nil || c.active.pageFlight == nil {
				if c.superseded && !c.cancelled {
					return nil, httpStatusClientClosedRequest, fmt.Errorf("조회 취소")
				}
				return nil, 410, fmt.Errorf("acquisition_expired")
			}
			o.page, o.flight = c.active, c.active.pageFlight
			return c.active, 0, nil
		}
		if o.Continuation == "" || c.token != o.Continuation || c.revision+1 < c.acquisition.page {
			return nil, 400, fmt.Errorf("acquisition_rejected")
		}
		c.active.cancel()
	}
	c.pageToken = strings.Clone(o.Continuation)
	c.token = ""
	c.active = registerAcquisitionWire(owner, now, c)
	c.active.pageFlight = &minutePageFlight{}
	o.page, o.flight = c.active, c.active.pageFlight
	return c.active, 0, nil
}

func (a *minuteAcquisition) openPage(started int64, revision int) {
	if a.server != nil {
		if a.server.pageReaders == 0 {
			a.server.cancel()
		}
		a.idleTimer.Stop()
	}
	server := registerAcquisitionWire(minuteID(), started, nil)
	a.server, a.page = server, revision
	a.idleUntil = server.wire.Deadline + minuteLimit.Milliseconds()
	a.idleTimer = time.AfterFunc(time.Until(time.UnixMilli(a.idleUntil)), func() {
		minuteRegistry.Lock()
		defer minuteRegistry.Unlock()
		if minuteRegistry.acquisitions[a.binding] == a && a.server == server {
			a.expire()
		}
	})
}

func (a *minuteAcquisition) expire() {
	a.idleTimer.Stop()
	a.server.cancel()
	for c := range a.consumers {
		c.active.cancel()
		c.acquisition = nil
	}
	// A replacement acquisition may already own this binding.
	if minuteRegistry.acquisitions[a.binding] == a {
		delete(minuteRegistry.acquisitions, a.binding)
	}
}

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
	defer func() { o.result, o.failure = &out, failure }()
	e := o.page
	flight := o.flight
	flight.once.Do(func() {
		flight.out, flight.failure = readMinuteAcquisition(ctx, d, in, now, o)
		minuteRegistry.Lock()
		c := e.consumer
		if a := flight.out.Acquisition; a != nil && c.active == e && !c.cancelled && c.acquisition != nil {
			c.revision = a.Revision
			if a.State == "partial" && a.Continuation != nil {
				c.token = *a.Continuation
			}
		}
		// Requests already admitted retain the flight. A later replay cannot join it.
		e.pageFlight = nil
		minuteRegistry.Unlock()
	})
	return copyChartResult(flight.out), flight.failure
}

func readMinuteAcquisition(ctx context.Context, d *Deps, in chartSeriesRequest, now time.Time, o *minuteAcquisitionRequest) (out chartCacheResponse, failure string) {
	e := o.page
	c := e.consumer
	if err := ctx.Err(); err != nil {
		status, failure := minutePageEnded(err, minuteClientEnded(c), "acquisition_expired")
		return chartCacheResponse{HTTPStatus: status}, failure
	}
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
	minuteRegistry.Lock()
	a := c.acquisition
	if a == nil && o.Continuation == "" && !c.cancelled && e.ctx.Err() == nil {
		binding := d.DataRoot + "|" + key
		a = minuteRegistry.acquisitions[binding]
		// A first-page consumer that arrives after the producer page wire ended
		// (or while the last consumer's cancel is being confirmed) cannot read
		// through the retired acquisition. Start the same minute's sharing slot
		// over instead of reporting the old acquisition's expiry.
		if a != nil && (a.closing || a.server.ctx.Err() != nil) {
			// The replacement is this session's newer request, so a late page
			// request from the retired acquisition is a client cancel, not an
			// acquisition expiry.
			for other := range a.consumers {
				if other.active != nil && other.active.wire.OwnerID == e.wire.OwnerID {
					other.superseded = true
				}
			}
			a.expire()
			a = nil
		}
		if a == nil {
			if len(minuteRegistry.acquisitions) >= 8 {
				minuteRegistry.Unlock()
				return chartCacheResponse{HTTPStatus: 503}, "획득 용량 초과"
			}
			// Fiber query/param strings borrow a reusable request buffer. Retain owned DTO bytes.
			in.Control, in.DisplayAcquisition = nil, nil
			encoded, _ := json.Marshal(in)
			var original chartSeriesRequest
			_ = json.Unmarshal(encoded, &original)
			a = &minuteAcquisition{binding: binding, original: original, consumers: map[*minuteConsumer]struct{}{}}
			a.openPage(e.wire.Started, 1)
			minuteRegistry.acquisitions[binding] = a
		}
		if a.closing || a.server.ctx.Err() != nil {
			minuteRegistry.Unlock()
			return chartCacheResponse{HTTPStatus: 410}, "acquisition_expired"
		}
		if len(a.consumers) >= 1024 {
			minuteRegistry.Unlock()
			return chartCacheResponse{HTTPStatus: 503}, "획득 용량 초과"
		}
		c.acquisition = a
		a.consumers[c] = struct{}{}
	}
	if c.cancelled || c.superseded {
		minuteRegistry.Unlock()
		return chartCacheResponse{HTTPStatus: httpStatusClientClosedRequest}, "조회 취소"
	}
	if a == nil || a.closing || c.active != e {
		minuteRegistry.Unlock()
		return chartCacheResponse{HTTPStatus: 410}, "acquisition_expired"
	}
	if err := e.ctx.Err(); err != nil {
		status, failure := minutePageEnded(err, c.cancelled || c.superseded, "acquisition_expired")
		minuteRegistry.Unlock()
		return chartCacheResponse{HTTPStatus: status}, failure
	}
	if o.Continuation != "" {
		if c.revision+1 < a.page {
			minuteRegistry.Unlock()
			return chartCacheResponse{HTTPStatus: 400}, "acquisition_rejected"
		}
		if c.revision+1 > a.page {
			a.openPage(e.wire.Started, c.revision+1)
		}
	}
	server := a.server
	server.pageReaders++
	minuteRegistry.Unlock()
	defer func() {
		minuteRegistry.Lock()
		server.pageReaders--
		if server.pageReaders == 0 && a.server != server {
			server.cancel()
		}
		minuteRegistry.Unlock()
	}()
	if err := e.ctx.Err(); err != nil {
		status, failure := minutePageEnded(err, minuteClientEnded(c), "acquisition_expired")
		return chartCacheResponse{HTTPStatus: status}, failure
	}
	if server.ctx.Err() != nil {
		if minuteClientEnded(c) {
			return chartCacheResponse{HTTPStatus: httpStatusClientClosedRequest}, "조회 취소"
		}
		return chartCacheResponse{HTTPStatus: 410}, "acquisition_expired"
	}
	// Restore B0/range/as_of after a browser round trip, even across a minute.
	in = a.original
	in.Control = &e.wire
	option := *o
	option.AcquisitionControl = server.wire
	option.LogicalConsumerID = c.id
	in.DisplayAcquisition = &option
	readCtx, cancel := context.WithCancel(server.ctx)
	defer cancel()
	stop := context.AfterFunc(e.ctx, cancel)
	defer stop()
	out, failure = serveChartSeries(readCtx, d, in, mustChartAsOf(in.AsOf))
	if err := e.ctx.Err(); err != nil {
		if len(out.Bars) == 0 {
			status, failure := minutePageEnded(err, minuteClientEnded(c), "조회 시간이 지났습니다")
			return chartCacheResponse{HTTPStatus: status}, failure
		}
		out.Verified, out.Health, out.Reason = false, "query_failed", "history_consumer_expired"
		if out.Acquisition != nil {
			expired := *out.Acquisition
			expired.State, expired.Continuation = "expired", nil
			out.Acquisition = &expired
		}
	}
	if out.Acquisition != nil && out.Acquisition.State == "finished" {
		a.cached.Do(func() { storeChartSeriesResult(server.ctx, d, in, mustChartAsOf(in.AsOf), out, failure) })
	}
	return out, failure
}
func mustChartAsOf(raw string) time.Time { at, _ := time.Parse(time.RFC3339, raw); return at }

// A page wire that ends before any row arrives reports why it ended: an explicit
// client cancel is the general path's 499 and the server deadline is a failed
// read (502), so a slow Core no longer looks like a cancelled tab. Producer
// replacement and acquisition expiry keep their existing 410 contract.
func minutePageEnded(err error, cancelled bool, expired string) (int, string) {
	if !cancelled && !errors.Is(err, context.DeadlineExceeded) {
		return fiber.StatusGone, expired
	}
	failure := chartContextFailure(err)
	return chartSeriesHTTPStatus(failure, "", 0), failure
}

// The cancel POST clears the consumer under the registry lock, so an in-flight
// page read must take the same lock instead of racing it. A consumer whose
// acquisition was replaced by this session's newer first-page request is also
// a client cancel, not an acquisition expiry.
func minuteClientEnded(c *minuteConsumer) bool {
	minuteRegistry.Lock()
	defer minuteRegistry.Unlock()
	return c.cancelled || c.superseded
}

func minuteAcquisitionResponse(c *fiber.Ctx, out chartCacheResponse, failure string) error {
	if out.HTTPStatus != 0 {
		if failure == "" {
			failure = "acquisition_rejected"
		}
		return errJSON(c, out.HTTPStatus, failure)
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
			status, kind, reason = chartSeriesHTTPStatus("", "query_failed", len(out.Bars)), "query_failed", chartCacheReadFailure(out)
		}
		failure := ""
		if status != 200 || a.State == "failed" {
			failure = reason
		}
		return c.Status(status).JSON(fiber.Map{"candles": chartCacheMinutes(out), "cache_verified": false, "chart_acquisition": a, "empty_kind": kind, "empty_reason": reason, "error": failure, "provider_error_class": out.Health, "provider_error_message": out.Reason})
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
