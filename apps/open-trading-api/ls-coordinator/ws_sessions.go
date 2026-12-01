package main

// LS connection reservations are durable facts. Time and control-channel
// failures never release one; only an owner's completed close or new boot does.
import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const lsSocketLimit = 3

type wsSessionRequest struct {
	SchemaVersion  int    `json:"schema_version"`
	Caller         string `json:"caller"`
	Action         string `json:"action"`
	BootID         string `json:"boot_id,omitempty"`
	PreviousBootID string `json:"previous_boot_id,omitempty"`
	Slot           string `json:"slot,omitempty"`
	Revision       uint64 `json:"revision,omitempty"`
	CloseCompleted bool   `json:"close_completed,omitempty"`
}
type wsSessionSlot struct {
	Caller     string `json:"caller"`
	BootID     string `json:"boot_id"`
	Slot       string `json:"slot"`
	Revision   uint64 `json:"revision"`
	State      string `json:"state"`
	ReservedAt string `json:"reserved_at,omitempty"`
	ClosedAt   string `json:"closed_at,omitempty"`
}
type wsSessionState struct {
	SchemaVersion int                      `json:"schema_version"`
	Owners        map[string]string        `json:"owners"`
	Slots         map[string]wsSessionSlot `json:"slots"`
}
type wsSessionSnapshot struct {
	SchemaVersion int               `json:"schema_version"`
	ObservedAt    string            `json:"observed_at"`
	Limit         int               `json:"limit"`
	Occupied      int               `json:"occupied"`
	Complete      bool              `json:"complete"`
	State         string            `json:"state"`
	Owners        map[string]string `json:"owners"`
	Slots         []wsSessionSlot   `json:"slots"`
}
type wsSessions struct {
	mu          sync.Mutex // Control requests only; no market-frame path takes this lock.
	coordinator *Coordinator
	keyID       string
	state       wsSessionState
	now         func() time.Time
}

func validWSOwner(caller string) bool {
	switch caller {
	case "ls-market-feed", "core-engine", "ls-socket-probe", "ls-investor-trkey-verify":
		return true
	}
	return false
}

func validWSSlot(caller, slot string) bool {
	switch caller {
	case "ls-market-feed", "ls-socket-probe":
		return slot == "0" || slot == "1" || slot == "2"
	case "core-engine":
		return slot == "fills"
	case "ls-investor-trkey-verify":
		return slot == "0"
	}
	return false
}

func requiredWSOwnersComplete(owners map[string]string) bool {
	return owners["ls-market-feed"] != "" && owners["core-engine"] != ""
}
func validWSBoot(s string) bool {
	if len(s) != 32 && len(s) != 36 {
		return false
	}
	for i, ch := range s {
		if len(s) == 36 && (i == 8 || i == 13 || i == 18 || i == 23) {
			if ch != '-' {
				return false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", ch) {
			return false
		}
	}
	return true
}
func newWSSessions(c *Coordinator, keyID string) (*wsSessions, error) {
	r := &wsSessions{coordinator: c, keyID: keyID, now: time.Now, state: wsSessionState{SchemaVersion: 1, Owners: map[string]string{}, Slots: map[string]wsSessionSlot{}}}
	var restoreErr error
	c.readRateLedger(func(raw []byte) {
		var row struct {
			Kind  string         `json:"kind"`
			KeyID string         `json:"key_id"`
			State wsSessionState `json:"state"`
		}
		if json.Unmarshal(raw, &row) != nil || row.Kind != "ws_session_state" || row.KeyID != keyID {
			return
		}
		if err := validateWSSessionState(row.State); err != nil {
			restoreErr = err
			return
		}
		r.state = row.State
	})
	if restoreErr != nil {
		return nil, fmt.Errorf("LS websocket reservation replay: %w", restoreErr)
	}
	return r, nil
}
func validateWSSessionState(s wsSessionState) error {
	if s.SchemaVersion != 1 || s.Owners == nil || s.Slots == nil {
		return errors.New("unsupported reservation state")
	}
	for owner, boot := range s.Owners {
		if !validWSOwner(owner) || !validWSBoot(boot) {
			return errors.New("invalid owner boot")
		}
	}
	count := 0
	for key, row := range s.Slots {
		if !validWSSlot(row.Caller, row.Slot) || row.BootID != s.Owners[row.Caller] || row.Revision == 0 || key != row.Caller+"|"+row.Slot || (row.State != "reserved" && row.State != "released") {
			return errors.New("invalid reservation slot")
		}
		if row.State == "reserved" {
			count++
		}
	}
	if count > lsSocketLimit {
		return errors.New("reservation capacity exceeded")
	}
	return nil
}
func cloneWSSessionState(s wsSessionState) wsSessionState {
	out := wsSessionState{SchemaVersion: 1, Owners: map[string]string{}, Slots: map[string]wsSessionSlot{}}
	for key, value := range s.Owners {
		out.Owners[key] = value
	}
	for key, value := range s.Slots {
		out.Slots[key] = value
	}
	return out
}
func wsOccupied(s wsSessionState) int {
	count := 0
	for _, row := range s.Slots {
		if row.State == "reserved" {
			count++
		}
	}
	return count
}
func (r *wsSessions) snapshotLocked() wsSessionSnapshot {
	s := cloneWSSessionState(r.state)
	view := wsSessionSnapshot{SchemaVersion: 1, ObservedAt: r.now().UTC().Format(time.RFC3339Nano), Limit: lsSocketLimit, Occupied: wsOccupied(s), Complete: requiredWSOwnersComplete(s.Owners), Owners: s.Owners, Slots: []wsSessionSlot{}}
	view.State = "available"
	if !view.Complete {
		view.State = "owner_unconfirmed"
	} else if view.Occupied == lsSocketLimit {
		view.State = "at_capacity"
	}
	if r.coordinator.Ready() != nil {
		view.State = "unavailable"
	}
	for _, row := range s.Slots {
		view.Slots = append(view.Slots, row)
	}
	sort.Slice(view.Slots, func(i, j int) bool {
		a, b := view.Slots[i], view.Slots[j]
		return a.Caller+"|"+a.Slot < b.Caller+"|"+b.Slot
	})
	return view
}
func (r *wsSessions) Snapshot() wsSessionSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked()
}
func (r *wsSessions) Apply(q wsSessionRequest) (wsSessionSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fail := func(reason string) (wsSessionSnapshot, error) { return r.snapshotLocked(), errors.New(reason) }
	if q.SchemaVersion != 1 || !validWSOwner(q.Caller) {
		return fail("unsupported_ws_session_contract")
	}
	if q.Action == "status" {
		return r.snapshotLocked(), nil
	}
	if !validWSBoot(q.BootID) {
		return fail("invalid_process_boot_id")
	}
	next := cloneWSSessionState(r.state)
	currentBoot := next.Owners[q.Caller]
	if q.Action == "start" {
		if currentBoot == q.BootID {
			return r.snapshotLocked(), nil
		}
		if currentBoot != q.PreviousBootID {
			return fail("owner_boot_mismatch")
		}
		next.Owners[q.Caller] = q.BootID
		for key, row := range next.Slots {
			if row.Caller == q.Caller {
				delete(next.Slots, key)
			}
		}
	} else {
		if currentBoot != q.BootID {
			return fail("owner_boot_mismatch")
		}
		if !validWSSlot(q.Caller, q.Slot) || q.Revision == 0 {
			return fail("invalid_socket_slot")
		}
		key := q.Caller + "|" + q.Slot
		previous, exists := next.Slots[key]
		if exists && q.Revision < previous.Revision {
			return fail("stale_socket_revision")
		}
		at := r.now().UTC().Format(time.RFC3339Nano)
		switch q.Action {
		case "reserve":
			if !requiredWSOwnersComplete(next.Owners) {
				return fail("owner_unconfirmed")
			}
			if err := r.coordinator.Ready(); err != nil {
				return fail("coordinator_unavailable")
			}
			if exists && q.Revision == previous.Revision {
				if previous.State == "reserved" {
					return r.snapshotLocked(), nil
				}
				return fail("socket_revision_already_closed")
			}
			if exists && previous.State == "reserved" {
				return fail("socket_close_unconfirmed")
			}
			if wsOccupied(next) >= lsSocketLimit {
				return fail("ws_session_capacity_unavailable")
			}
			next.Slots[key] = wsSessionSlot{Caller: q.Caller, BootID: q.BootID, Slot: q.Slot, Revision: q.Revision, State: "reserved", ReservedAt: at}
		case "release":
			if !q.CloseCompleted {
				return fail("socket_close_unconfirmed")
			}
			if exists && q.Revision == previous.Revision && previous.State == "released" {
				return r.snapshotLocked(), nil
			}
			if exists && q.Revision > previous.Revision && previous.State == "reserved" {
				return fail("socket_close_unconfirmed")
			}
			// A close before the grant reply also fences a delayed reserve of this
			// revision. It cannot release a different, still-reserved revision.
			row := wsSessionSlot{Caller: q.Caller, BootID: q.BootID, Slot: q.Slot, Revision: q.Revision, State: "released", ClosedAt: at}
			if exists && q.Revision == previous.Revision {
				row.ReservedAt = previous.ReservedAt
			}
			next.Slots[key] = row
		default:
			return fail("unsupported_ws_session_action")
		}
	}
	if err := r.coordinator.appendEntry(map[string]any{"kind": "ws_session_state", "key_id": r.keyID, "timestamp": r.now().UTC().Format(time.RFC3339Nano), "state": next}); err != nil {
		return fail("ws_session_persistence_unavailable")
	}
	r.state = next
	return r.snapshotLocked(), nil
}
