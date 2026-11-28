package orderguard

// Compatibility adapters for LS query metadata and existing callers. Semantic
// order decisions are made only by DecideOrderResponse in order_response.go.
import (
	"bytes"
	"encoding/json"
)

func LSResponseCode(raw []byte) string {
	if StrictJSON(raw) != nil {
		return ""
	}
	var body any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&body) != nil {
		return ""
	}
	for _, p := range responseContract().Profiles {
		if p.Provider == "ls" {
			code, _ := responseCodeValue(responseValue(body, p.DisplayCodePath, ""), "string", 0)
			return code
		}
	}
	return ""
}
func LSSuccessResponseCode(code string) bool {
	for _, p := range responseContract().Profiles {
		if p.Provider == "ls" {
			for _, rule := range p.Codes {
				if responseHas(rule.Success, code) {
					return true
				}
			}
			return false
		}
	}
	return false
}
func LSOrderNumber(raw []byte, tr string) string {
	in := responseContract().Adapt("ls", "", tr, 200, raw, true)
	if in.IdentifierValid {
		return in.Identifier
	}
	return ""
}
func LSOrderResponse(status int, raw []byte, tr string) (string, string) {
	d := ClassifyOrderResponse("ls", "", tr, status, raw, true)
	return d.Outcome, d.Code
}
