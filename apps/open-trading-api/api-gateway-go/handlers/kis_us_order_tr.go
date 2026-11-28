package handlers

import (
	_ "embed"
	"encoding/json"
)

//go:embed generated_kis_us_order_tr.json
var kisUSOrderTRRaw []byte

// Values originate only in tr_registry.overrides.yaml; no T-to-V inference.
func kisUSOrderTRIDs(path, side string) (string, string) {
	var matrix map[string]map[string]TRID
	if json.Unmarshal(kisUSOrderTRRaw, &matrix) != nil {
		return "", ""
	}
	row := matrix[path][side]
	return row.Real, row.Paper
}
