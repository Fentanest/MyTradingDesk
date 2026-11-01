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
	wire   minuteWire
	input  minuteInput
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex // Serializes transport dispatch against the close barrier.
	closed bool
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
		return context.WithValue(e.ctx, minuteContextKey{}, e)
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
		q, present, err := minuteQuery(string(c.Request().URI().QueryString()))
		if err != nil {
			return errJSON(c, 400, "invalid minute control")
		}
		if !present {
			return next(c)
		}
		if d.WebSessions == nil {
			return errJSON(c, 503, "web_auth_unavailable")
		}
		session, err := d.WebSessions.Validate(c, c.Method(), "")
		if session == nil {
			return err
		}
		e, err := minuteRegister(d.WebSessions, session, q, false)
		if err != nil {
			return errJSON(c, 400, err.Error())
		}
		defer e.stop()
		c.Locals("minute-control", e)
		// Control is validated before the today parser accepts these exact fields.
		return next(c)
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
