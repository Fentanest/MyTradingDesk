package main

// The feed adds the PROD key itself. WTS has no additional WS keys.
func (e *Egress) wsKeyInventory() []map[string]any {
	return []map[string]any{}
}
