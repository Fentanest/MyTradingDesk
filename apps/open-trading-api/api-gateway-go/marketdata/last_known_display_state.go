package marketdata

// Reuse this reader's lifetime for state-change-only display diagnostics. No
// file, Redis key or new log stream is created.
func (r *LastKnownReader) DisplayStateChanged(market, symbol, axis, state string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.displayStates == nil {
		r.displayStates = map[string]string{}
	}
	key := market + "/" + symbol + "/" + axis
	old := r.displayStates[key]
	if state == "" {
		delete(r.displayStates, key)
		return old != ""
	}
	if old == state {
		return false
	}
	r.displayStates[key] = state
	return true
}
