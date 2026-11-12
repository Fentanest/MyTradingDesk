package orderguard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

// LS response truth is read from rsp_cd, never from diagnostic prose.
func LSResponseCode(raw []byte) string {
	if StrictJSON(raw) != nil {
		return ""
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	var code string
	if json.Unmarshal(body["rsp_cd"], &code) != nil {
		return ""
	}
	return code
}
func LSSuccessResponseCode(code string) bool {
	switch code {
	case "00000", "00001", "00040", "00136", "00156":
		return true
	}
	return false
}

// HTTP 200 is LS's business envelope; 429 corroborates its quota error.
// Every other status/code pairing stays unknown, including proxy failures.
func LSOrderResponse(status int, raw []byte, tr string) (outcome, code string) {
	code = LSResponseCode(raw)
	if code == "IGW00201" && (status == http.StatusOK || status == http.StatusTooManyRequests) {
		return "rejected", code
	}
	// Preserve baseline business rejection semantics for every readable error
	// code. LS has nonzero success codes, so the success set is checked first.
	if status == http.StatusOK && strings.TrimSpace(code) != "" && !LSSuccessResponseCode(code) {
		return "rejected", code
	}
	if status != http.StatusOK || !LSSuccessResponseCode(code) {
		return "outcome_unknown", code
	}
	var body map[string]json.RawMessage
	_ = json.Unmarshal(raw, &body)
	var block map[string]json.RawMessage
	if json.Unmarshal(body[tr+"OutBlock2"], &block) != nil {
		return "outcome_unknown", code
	}
	decoder := json.NewDecoder(bytes.NewReader(block["OrdNo"]))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return "outcome_unknown", code
	}
	var number string
	switch v := value.(type) {
	case string:
		number = v
	case json.Number:
		number = v.String()
	default:
		return "outcome_unknown", code
	}
	number = strings.TrimSpace(number)
	if number == "" || strings.Trim(number, "0") == "" {
		return "outcome_unknown", code
	}
	for _, c := range number {
		if c < '0' || c > '9' {
			return "outcome_unknown", code
		}
	}
	return "accepted", code
}
