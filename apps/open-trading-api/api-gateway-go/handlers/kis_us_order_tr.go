package handlers

import (
	_ "embed"
)

//go:embed generated_kis_us_order_tr.json
var kisUSOrderTRRaw []byte

// Values originate only in tr_registry.overrides.yaml; no T-to-V inference.
func kisUSOrderTRIDs(path, side string) (string, string) {
	return lookupKISOrderTRIDs(kisUSOrderTRRaw, path, side)
}
