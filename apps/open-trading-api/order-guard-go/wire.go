package orderguard

// Classify the exact outgoing URL/TR/body, never the public route's name.
// Unknown mutation routes and ambiguous JSON fail before authentication.
import (
	_ "embed"
	"encoding/json"
	"net/url"
	"path"
	"strings"
)

//go:embed generated_kis_domestic_order_tr.json
var kisDomesticOrderTRRaw []byte

var kisDomesticOrderTRMatrix = func() map[string]map[string]struct{ Real string } {
	var matrix map[string]map[string]struct{ Real string }
	if err := json.Unmarshal(kisDomesticOrderTRRaw, &matrix); err != nil {
		panic("invalid generated KIS domestic order TR matrix: " + err.Error())
	}
	return matrix
}()

func allowsKISDomesticOrderTR(resource, tr string) bool {
	for _, row := range kisDomesticOrderTRMatrix[resource] {
		if row.Real == tr {
			return true
		}
	}
	return false
}

type Classification struct {
	Market    Market
	Operation Operation
}

func CleanPath(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "" && u.Host == "" && u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" && u.Path == raw && strings.HasPrefix(raw, "/") && !strings.ContainsAny(raw, "%\\") && path.Clean(raw) == raw
}
func Classify(provider, method, resource, tr string, body []byte) (Classification, error) {
	fail := func() (Classification, error) { return Classification{}, Invalid() }
	// This classifier owns mutation wires only. Read clients keep their own
	// registered read paths; treating arbitrary GET as authority was rejected.
	if provider == "toss" && method == "DELETE" {
		return classifyTossConditionalDelete(resource, body)
	}
	if method != "POST" || !CleanPath(resource) || StrictJSON(body) != nil {
		return fail()
	}
	var b map[string]json.RawMessage
	if json.Unmarshal(body, &b) != nil || b == nil {
		return fail()
	}
	c := Classification{Domestic, New}
	switch provider {
	case "ls":
		switch tr {
		case "CSPAT00601":
		case "CSPAT00701":
			c.Operation = Revise
		case "CSPAT00801":
			c.Operation = Cancel
		default:
			return fail()
		}
		if resource != "/stock/order" {
			return fail()
		}
		block, ok := b[tr+"InBlock1"]
		var fields map[string]json.RawMessage
		if !ok || len(b) != 1 || json.Unmarshal(block, &fields) != nil || fields == nil || !scalarFields(fields) {
			return fail()
		}
	case "kiwoom":
		if !scalarFields(b) {
			return fail()
		}
		if resource == "/api/us/ordr" {
			switch tr {
			case "ust20000", "ust20001":
				return Classification{Foreign, New}, nil
			case "ust20002":
				return Classification{Foreign, Revise}, nil
			case "ust20003":
				return Classification{Foreign, Cancel}, nil
			default:
				return fail()
			}
		}
		if resource != "/api/dostk/ordr" {
			return fail()
		}
		switch tr {
		case "kt10000", "kt10001":
		case "kt10002":
			c.Operation = Revise
		case "kt10003":
			c.Operation = Cancel
		default:
			return fail()
		}
	case "toss":
		c.Market = Unknown
		if strings.HasPrefix(resource, "/api/v1/conditional-orders") {
			op, ok := tossConditionalOperation(resource)
			if !ok || !tossConditionalBody(b) {
				return fail()
			}
			c.Operation = op
			return c, nil
		}
		if !scalarFields(b) {
			return fail()
		}
		switch {
		case resource == "/api/v1/orders":
		case strings.HasPrefix(resource, "/api/v1/orders/"):
			parts := strings.Split(resource, "/")
			if len(parts) != 6 || parts[4] == "" {
				return fail()
			}
			switch parts[5] {
			case "modify":
				c.Operation = Revise
			case "cancel":
				c.Operation = Cancel
			default:
				return fail()
			}
		default:
			return fail()
		}
	case "kis":
		if !scalarFields(b) {
			return fail()
		}
		prefix := "/uapi/domestic-stock/v1/trading/"
		if !strings.HasPrefix(resource, prefix) {
			return fail()
		}
		switch strings.TrimPrefix(resource, prefix) {
		case "order-cash", "order-credit":
			if !allowsKISDomesticOrderTR(resource, tr) {
				return fail()
			}
		case "order-rvsecncl":
			if !allowsKISDomesticOrderTR(resource, tr) {
				return fail()
			}
			var value string
			if json.Unmarshal(b["RVSE_CNCL_DVSN_CD"], &value) != nil {
				return fail()
			}
			switch value {
			case "01":
				c.Operation = Revise
			case "02":
				c.Operation = Cancel
			default:
				return fail()
			}
		case "order-resv":
			if tr != "CTSC0008U" {
				return fail()
			}
			c.Operation = Reserve
		case "order-resv-rvsecncl":
			switch tr {
			case "CTSC0009U":
				c.Operation = Cancel
			case "CTSC0013U":
				c.Operation = Revise
			default:
				return fail()
			}
		default:
			return fail()
		}
	default:
		return fail()
	}
	return c, nil
}

// The documented mutation fields are scalar. Wrappers must be resolved once
// before this boundary, with collisions rejected; nested operation selectors
// are not an alternative authority to the final TR or top-level selector.
func scalarFields(fields map[string]json.RawMessage) bool {
	for _, raw := range fields {
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		switch value.(type) {
		case map[string]any, []any:
			return false
		}
	}
	return true
}

// tossConditionalOperation maps the official conditional-order mutation paths
// (toss_openapi.json): POST create, POST {id}/modify, DELETE {id}. Anything else
// under the prefix is unknown and fails closed.
func tossConditionalOperation(resource string) (Operation, bool) {
	if resource == "/api/v1/conditional-orders" {
		return New, true
	}
	parts := strings.Split(resource, "/")
	if len(parts) == 6 && parts[1] == "api" && parts[2] == "v1" && parts[3] == "conditional-orders" && parts[4] != "" && parts[5] == "modify" {
		return Revise, true
	}
	return "", false
}

// classifyTossConditionalDelete accepts only DELETE /api/v1/conditional-orders/{id}
// with no request body (the call layer marshals an absent body as null).
func classifyTossConditionalDelete(resource string, body []byte) (Classification, error) {
	parts := strings.Split(resource, "/")
	trimmed := strings.TrimSpace(string(body))
	if !CleanPath(resource) || len(parts) != 5 || parts[1] != "api" || parts[2] != "v1" || parts[3] != "conditional-orders" || parts[4] == "" ||
		(trimmed != "" && trimmed != "null" && trimmed != "{}") {
		return Classification{}, Invalid()
	}
	return Classification{Unknown, Cancel}, nil
}

// tossConditionalBody is the only nested-object exception to scalarFields:
// top-level scalars plus `first` (required object) and optional `second`, each
// holding scalar fields only. Any other object/array stays rejected.
func tossConditionalBody(b map[string]json.RawMessage) bool {
	if _, ok := b["first"]; !ok {
		return false
	}
	for key, raw := range b {
		if key == "first" || key == "second" {
			var leg map[string]json.RawMessage
			if json.Unmarshal(raw, &leg) != nil || leg == nil || !scalarFields(leg) {
				return false
			}
			continue
		}
		if !scalarFields(map[string]json.RawMessage{key: raw}) {
			return false
		}
	}
	return true
}
