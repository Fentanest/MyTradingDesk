package main

import (
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func (e *Egress) wsSessionSnapshot() wsSessionSnapshot {
	if e.wsSessions == nil {
		return wsSessionSnapshot{SchemaVersion: 1, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), Limit: lsSocketLimit, Complete: false, State: "unavailable", Owners: map[string]string{}, Slots: []wsSessionSlot{}}
	}
	return e.wsSessions.Snapshot()
}
func writeWSSessionFailure(w http.ResponseWriter, status int, code string, view wsSessionSnapshot) {
	writeJSON(w, status, map[string]any{"code": code, "message": code, "details": map[string]any{"ws_sessions": view}})
}
func (e *Egress) registerWSSessions(mux *http.ServeMux) {
	mux.HandleFunc("POST /v2/ws-sessions", e.serveWSSessions)
	// Like credential diagnostics, this contains no broker keys or token bytes.
	mux.HandleFunc("GET /diagnostics/ws-sessions", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, e.wsSessionSnapshot()) })
}
func (e *Egress) serveWSSessions(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid LS socket reservation request"})
		return
	}
	var q wsSessionRequest
	if json.Unmarshal(raw, &q) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid LS socket reservation request"})
		return
	}
	if !e.Authenticate(raw, r.Header.Get("X-LS-Signature"), q.Caller) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid LS caller signature"})
		return
	}
	if e.wsSessions == nil {
		writeWSSessionFailure(w, http.StatusServiceUnavailable, "ws_session_state_unavailable", e.wsSessionSnapshot())
		return
	}
	view, err := e.wsSessions.Apply(q)
	if err != nil {
		status := http.StatusConflict
		if err.Error() == "owner_unconfirmed" || err.Error() == "coordinator_unavailable" || err.Error() == "ws_session_persistence_unavailable" {
			status = http.StatusServiceUnavailable
		}
		writeWSSessionFailure(w, status, err.Error(), view)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
func (e *Egress) validateWSTokenSessionContract(caller, boot string, version int) (wsSessionSnapshot, string) {
	view := e.wsSessionSnapshot()
	if version != 1 || !validWSOwner(caller) {
		return view, "unsupported_ws_session_contract"
	}
	if !view.Complete || view.Owners[caller] != boot || !validWSBoot(boot) {
		return view, "ws_session_owner_unconfirmed"
	}
	return view, ""
}
