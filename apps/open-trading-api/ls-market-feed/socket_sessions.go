package main

// These are connection reservations, never subscription or coverage evidence.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

var lsSocketBoot = sync.OnceValues(newAuthorityUUID)

type socketSessionSnapshot struct {
	SchemaVersion int                `json:"schema_version"`
	ObservedAt    string             `json:"observed_at"`
	Limit         int                `json:"limit"`
	Occupied      int                `json:"occupied"`
	Complete      bool               `json:"complete"`
	State         string             `json:"state"`
	Owners        map[string]string  `json:"owners"`
	Slots         []socketSessionRow `json:"slots"`
}
type socketSessionRow struct {
	Caller   string `json:"caller"`
	BootID   string `json:"boot_id"`
	Slot     string `json:"slot"`
	Revision uint64 `json:"revision"`
	State    string `json:"state"`
}
type socketSessionView struct {
	SchemaVersion int                    `json:"schema_version"`
	ProcessBootID string                 `json:"process_boot_id"`
	State         string                 `json:"state"`
	Message       string                 `json:"message,omitempty"`
	Slots         map[string]string      `json:"slots"`
	LastObserved  *socketSessionSnapshot `json:"last_observed,omitempty"`
}
type localSocketReservation struct {
	revision uint64
	state    string
}
type socketSessionError struct {
	code     string
	snapshot *socketSessionSnapshot
	cause    error
}

func (e *socketSessionError) Unwrap() error { return e.cause }
func (e *socketSessionError) Error() string {
	if e.snapshot != nil {
		return fmt.Sprintf("LS 소켓 예약: %s (%d/%d)", e.code, e.snapshot.Occupied, e.snapshot.Limit)
	}
	return fmt.Sprintf("LS 소켓 예약: %s: %v", e.code, e.cause)
}

type socketSessions struct {
	mu                 sync.Mutex // Control only. Atomic view reads never wait for HTTP.
	boot               string
	bootErr            error
	started, attempted bool
	previous           string
	sequence           uint64
	slots              map[string]localSocketReservation
	last               *socketSessionSnapshot
	view               atomic.Pointer[socketSessionView]
	post               func(context.Context, string, any, any) error
}

func newSocketSessions() *socketSessions {
	boot, err := lsSocketBoot()
	m := &socketSessions{boot: boot, bootErr: err, slots: map[string]localSocketReservation{}, post: coordinatorPost}
	m.publishLocked("unconfirmed", "")
	return m
}
func (m *socketSessions) View() *socketSessionView {
	if m == nil {
		return nil
	}
	return m.view.Load()
}
func (m *socketSessions) publishLocked(state, message string) {
	rows := map[string]string{}
	for slot, row := range m.slots {
		rows[slot] = row.state
	}
	// Keep unresolved close facts visible across unrelated control replies.
	// Publishing an attempt must not flash the stable outcome back to waiting.
	for _, row := range m.slots {
		if row.state == "close_unconfirmed" {
			state = "close_unconfirmed"
			break
		}
		if row.state == "release_pending" {
			state = "release_pending"
		}
	}
	if state == "released" || state == "registered" {
		if m.last != nil && m.last.Complete && m.last.Occupied > 0 {
			state = "reserved"
		}
	}
	m.view.Store(&socketSessionView{SchemaVersion: 1, ProcessBootID: m.boot, State: state, Message: message, Slots: rows, LastObserved: m.last})
}
func (m *socketSessions) requestLocked(ctx context.Context, action, slot string, revision uint64, closed bool) error {
	q := map[string]any{"schema_version": 1, "caller": "ls-market-feed", "action": action, "boot_id": m.boot}
	if action == "start" {
		q["previous_boot_id"] = m.previous
	}
	if slot != "" {
		q["slot"] = slot
		q["revision"] = revision
	}
	if closed {
		q["close_completed"] = true
	}
	var reply socketSessionSnapshot
	err := m.post(ctx, "/v2/ws-sessions", q, &reply)
	if err != nil {
		var httpErr *coordinatorHTTPError
		code := "control_unavailable"
		var observed *socketSessionSnapshot
		if errors.As(err, &httpErr) {
			var failure struct {
				Code    string `json:"code"`
				Details struct {
					Sessions *socketSessionSnapshot `json:"ws_sessions"`
				} `json:"details"`
			}
			if json.Unmarshal([]byte(httpErr.Body), &failure) == nil {
				if failure.Code != "" {
					code = failure.Code
				}
				if s := failure.Details.Sessions; s != nil && s.SchemaVersion == 1 && s.Limit == 3 {
					observed = s
					m.last = s
				}
			}
		}
		e := &socketSessionError{code: code, snapshot: observed, cause: err}
		m.publishLocked("unavailable", e.Error())
		return e
	}
	if reply.SchemaVersion != 1 || reply.Limit != 3 || reply.Owners == nil {
		e := &coordinatorConfigError{message: "unsupported LS socket reservation contract"}
		m.publishLocked("unavailable", e.Error())
		return e
	}
	m.last = &reply
	for slot, row := range m.slots {
		if row.state == "release_pending" && m.confirmedSlotLocked(slot, row.revision, "released") {
			m.slots[slot] = localSocketReservation{revision: row.revision, state: "released"}
		}
	}
	return nil
}
func (m *socketSessions) ensureBootLocked(ctx context.Context) error {
	if m.bootErr != nil {
		return &coordinatorConfigError{message: "LS socket process boot identity unavailable"}
	}
	if m.started {
		return nil
	}
	if m.view.Load().State == "unconfirmed" {
		m.publishLocked("boot_unconfirmed", "")
	}
	if !m.attempted {
		if err := m.requestLocked(ctx, "status", "", 0, false); err != nil {
			return err
		}
		m.previous = m.last.Owners["ls-market-feed"]
		m.attempted = true // Retries keep this CAS predecessor, never adopt a newer boot.
	}
	if err := m.requestLocked(ctx, "start", "", 0, false); err != nil {
		return err
	}
	if m.last.Owners["ls-market-feed"] != m.boot {
		return &coordinatorConfigError{message: "LS socket boot registration unconfirmed"}
	}
	m.started = true
	m.publishLocked("registered", "")
	return nil
}
func (m *socketSessions) EnsureBoot(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureBootLocked(ctx)
}
func (m *socketSessions) releaseLocked(ctx context.Context, slot string, row localSocketReservation) error {
	m.slots[slot] = localSocketReservation{revision: row.revision, state: "release_pending"}
	m.publishLocked("release_pending", "")
	if err := m.requestLocked(ctx, "release", slot, row.revision, true); err != nil {
		m.publishLocked("release_pending", err.Error())
		return err
	}
	if !m.confirmedSlotLocked(slot, row.revision, "released") {
		e := &socketSessionError{code: "release_unconfirmed", snapshot: m.last}
		m.publishLocked("release_pending", e.Error())
		return e
	}
	m.slots[slot] = localSocketReservation{revision: row.revision, state: "released"}
	m.publishLocked("released", "")
	return nil
}
func (m *socketSessions) confirmedSlotLocked(slot string, revision uint64, state string) bool {
	if m.last == nil || m.last.Owners["ls-market-feed"] != m.boot {
		return false
	}
	for _, row := range m.last.Slots {
		if row.Caller == "ls-market-feed" && row.BootID == m.boot && row.Slot == slot && row.Revision == revision && row.State == state {
			return true
		}
	}
	return false
}

func (m *socketSessions) Reserve(ctx context.Context, slot string) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureBootLocked(ctx); err != nil {
		return 0, err
	}
	if row, ok := m.slots[slot]; ok {
		if row.state == "reserved" || row.state == "close_unconfirmed" {
			return 0, &socketSessionError{code: "socket_close_unconfirmed", snapshot: m.last}
		}
		if row.state == "release_pending" {
			if err := m.releaseLocked(ctx, slot, row); err != nil {
				return 0, err
			}
		}
	}
	m.sequence++
	revision := m.sequence
	if err := m.requestLocked(ctx, "reserve", slot, revision, false); err != nil {
		state := "rejected"
		if !socketReservationNotGranted(err) {
			state = "release_pending"
		}
		row := localSocketReservation{revision: revision, state: state}
		m.slots[slot] = row
		m.publishLocked("unavailable", err.Error())
		if state == "release_pending" {
			// No dial occurred. Complete the local close (there is no socket)
			// and explicitly return this exact revision, even after cancellation.
			if closeErr := m.releaseLocked(closedSocketContext(ctx), slot, row); closeErr != nil {
				joined := errors.Join(err, closeErr)
				m.publishLocked("release_pending", joined.Error())
				return 0, joined
			}
		}
		return 0, err
	}
	confirmed := m.last.Complete && m.last.Occupied > 0 && m.last.Occupied <= m.last.Limit && m.confirmedSlotLocked(slot, revision, "reserved")
	if !confirmed {
		row := localSocketReservation{revision: revision, state: "release_pending"}
		m.slots[slot] = row
		e := &socketSessionError{code: "reservation_unconfirmed", snapshot: m.last}
		m.publishLocked("unavailable", e.Error())
		if closeErr := m.releaseLocked(closedSocketContext(ctx), slot, row); closeErr != nil {
			return 0, errors.Join(e, closeErr)
		}
		return 0, e
	}
	m.slots[slot] = localSocketReservation{revision: revision, state: "reserved"}
	m.publishLocked("reserved", "")
	return revision, nil
}
func (m *socketSessions) Closed(ctx context.Context, slot string, revision uint64, confirmed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.slots[slot]
	if !ok || row.revision != revision {
		return &socketSessionError{code: "stale_local_reservation", snapshot: m.last}
	}
	if !confirmed {
		m.slots[slot] = localSocketReservation{revision: revision, state: "close_unconfirmed"}
		e := &socketSessionError{code: "socket_close_unconfirmed", snapshot: m.last}
		m.publishLocked("close_unconfirmed", e.Error())
		return e
	}
	return m.releaseLocked(ctx, slot, row)
}

// Resource cleanup must still be deliverable after the shard context is
// cancelled. The existing coordinator HTTP timeout bounds this control call.
func closedSocketContext(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

// Persistence/transport failures can leave an unacknowledged durable grant.
// Only explicit semantic denials prove that no reservation was made.
func socketReservationNotGranted(err error) bool {
	var response *socketSessionError
	if !errors.As(err, &response) || response.snapshot == nil {
		return false
	}
	switch response.code {
	case "ws_session_capacity_unavailable", "owner_unconfirmed", "owner_boot_mismatch", "socket_close_unconfirmed", "stale_socket_revision", "socket_revision_already_closed", "invalid_socket_slot", "invalid_process_boot_id", "unsupported_ws_session_contract", "coordinator_unavailable":
		return true
	default:
		return false
	}
}
