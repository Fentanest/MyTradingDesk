package handlers

import (
	_ "embed"
	"encoding/json"
)

//go:embed generated_kis_domestic_order_tr.json
var kisDomesticOrderTRRaw []byte

func kisDomesticOrderTRIDs(path, selector string) (string, string) {
	return lookupKISOrderTRIDs(kisDomesticOrderTRRaw, path, selector)
}

func lookupKISOrderTRIDs(raw []byte, path, selector string) (string, string) {
	var matrix map[string]map[string]TRID
	if json.Unmarshal(raw, &matrix) != nil {
		return "", ""
	}
	row := matrix[path][selector]
	return row.Real, row.Paper
}
