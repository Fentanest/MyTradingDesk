package orderguard

// Order responses have one decision function. Provider differences are data in
// contracts/order-response-contract.json; adapters only collect evidence.
import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

const ResponseAccepted = "accepted"
const ResponseRejected = "rejected"
const ResponseUnknown = "outcome_unknown"

type ResponseDecision struct {
	IdentifierRedacted  bool   `json:"received_order_id_redacted,omitempty"`
	EvidenceUnavailable bool   `json:"evidence_unavailable,omitempty"`
	IdentifierValid     bool   `json:"received_order_id_valid,omitempty"`
	InvalidIdentifier   bool   `json:"invalid_order_id_received,omitempty"`
	EvidenceRef         string `json:"evidence_ref,omitempty"`
	Category            string `json:"category,omitempty"`
	Version             int    `json:"version"`
	Outcome             string `json:"outcome"`
	Reason              string `json:"reason"`
	OrderID             string `json:"order_id,omitempty"`
	ReceivedOrderID     string `json:"received_order_id,omitempty"`
	Code                string `json:"code,omitempty"`
	Message             string `json:"message,omitempty"`
}

type ResponseInput struct {
	HTTPStatus                               int
	TimeoutStatus, TimeoutRejectionConfirmed bool
	UndefinedResultCode                      bool
	IdentifierExpected                       bool
	Category                                 string
	Conflicting                              bool
	Available, Complete                      bool
	Success, Failure, RejectionConfirmed     bool
	IdentifierProvided, IdentifierValid      bool
	InvalidIdentifier                        bool
	Identifier, Code, Message                string
}

// DecideOrderResponse is the sole semantic order-response decision in Go.
func DecideOrderResponse(in ResponseInput) ResponseDecision {
	d := ResponseDecision{IdentifierValid: in.IdentifierValid, InvalidIdentifier: in.InvalidIdentifier || in.IdentifierProvided && !in.IdentifierValid, Category: in.Category, Version: 1, Outcome: ResponseUnknown, Reason: "response_unproven", ReceivedOrderID: in.Identifier, Code: in.Code, Message: ""}
	if !in.Available {
		d.Reason = "response_contract_unavailable"
		return d
	}
	if !in.Complete {
		d.Reason = "response_incomplete"
		return d
	}
	if in.Conflicting || (in.UndefinedResultCode && in.IdentifierProvided) || (in.Failure && in.IdentifierProvided) || (in.Success && in.Failure) {
		d.Reason = "response_contradiction"
		return d
	}
	if in.UndefinedResultCode {
		d.Reason = "response_result_code_undefined"
		return d
	}
	if in.Success && in.IdentifierExpected && !in.IdentifierValid {
		d.Reason = "response_success_without_valid_identifier"
		return d
	}
	if in.IdentifierValid {
		d.Outcome = ResponseAccepted
		d.Reason = "broker_identifier_received"
		d.OrderID = in.Identifier
		return d
	}
	if in.Success && !in.IdentifierExpected && in.HTTPStatus >= 200 && in.HTTPStatus < 300 {
		d.Outcome = ResponseAccepted
		d.Reason = "broker_success_without_declared_identifier"
		return d
	}
	if in.TimeoutStatus && !in.TimeoutRejectionConfirmed {
		d.Reason = "response_timeout_unproven"
		return d
	}
	if in.RejectionConfirmed {
		d.Outcome = ResponseRejected
		d.Reason = "broker_rejected"
		return d
	}
	return d
}

type responseIdentifier struct {
	Paths     [][]string `json:"paths"`
	Format    string     `json:"format"`
	MinLength int        `json:"min_length"`
	MaxLength int        `json:"max_length"`
	JSONTypes []string   `json:"json_types"`
}
type responseCode struct {
	Path         []string `json:"path"`
	Type         string   `json:"type"`
	Success      []string `json:"success"`
	Reject       []string `json:"reject"`
	OtherFailure bool     `json:"other_is_failure"`
	MaxLength    int      `json:"max_length"`
}
type responseDetail struct {
	Path     []string `json:"path"`
	Values   []string `json:"values"`
	Statuses []int    `json:"statuses"`
}
type responseProfile struct {
	IdentifierDeclared  *bool             `json:"identifier_declared"`
	CodeCategories      map[string]string `json:"code_categories"`
	ExclusiveFields     []string          `json:"exclusive_fields"`
	Name                string            `json:"name"`
	Provider            string            `json:"provider"`
	Paths, TRs          []string
	Identifier          responseIdentifier `json:"identifier"`
	Codes               []responseCode     `json:"codes"`
	DisplayCodePath     []string           `json:"display_code_path"`
	MessagePaths        [][]string         `json:"message_paths"`
	KnownHTTPRejections []int              `json:"known_http_rejections"`
	DetailFailures      []responseDetail   `json:"detail_failures"`
	Sources             []string           `json:"sources"`
}
type responseTimeoutException struct {
	Provider string   `json:"provider"`
	Status   int      `json:"status"`
	CodePath []string `json:"code_path"`
	Code     string   `json:"code"`
	Sources  []string `json:"sources"`
}
type ResponseContract struct {
	TimeoutStatuses            []int                      `json:"timeout_statuses"`
	TimeoutRejectionExceptions []responseTimeoutException `json:"timeout_rejection_exceptions"`
	FailureStatuses            []int                      `json:"failure_statuses"`
	Version                    int                        `json:"version"`
	Profiles                   []responseProfile          `json:"profiles"`
	Rules                      []string                   `json:"rules"`
}

func ParseResponseContract(raw []byte) (ResponseContract, error) {
	var c ResponseContract
	if StrictJSON(raw) != nil {
		return c, errors.New("invalid order response contract JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, err
	}
	if c.Version != 1 || len(c.Profiles) == 0 {
		return c, errors.New("unsupported order response contract")
	}
	for _, p := range c.Profiles {
		if p.IdentifierDeclared == nil || p.Provider == "" || p.Name == "" || len(p.Paths)+len(p.TRs) == 0 || p.Identifier.MinLength < 1 || p.Identifier.MaxLength < 0 || p.Identifier.MaxLength > 0 && p.Identifier.MaxLength < p.Identifier.MinLength {
			return c, errors.New("invalid order response profile")
		}
	}
	return c, nil
}

var responseContractOnce sync.Once
var defaultResponseContract ResponseContract
var responseContractLoadError error

func responseContract() ResponseContract {
	responseContractOnce.Do(func() {
		paths := []string{"/app/contracts/order-response-contract.json"}
		dir, _ := os.Getwd()
		for i := 0; i < 8; i++ {
			paths = append(paths, filepath.Join(dir, "contracts/order-response-contract.json"))
			dir = filepath.Dir(dir)
		}
		for _, p := range paths {
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			c, err := ParseResponseContract(raw)
			if err == nil {
				defaultResponseContract = c
			} else {
				responseContractLoadError = fmt.Errorf("order response contract %s: %w", p, err)
			}
			return
		}
		if defaultResponseContract.Version != 1 && responseContractLoadError == nil {
			responseContractLoadError = errors.New("order response contract is not installed")
		}
	})
	return defaultResponseContract
}
func responseHas[T comparable](values []T, v T) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}
func responsePathMatches(pattern, path string) bool {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.HasPrefix(a[i], "{") && strings.HasSuffix(a[i], "}") {
			if b[i] == "" {
				return false
			}
		} else if a[i] != b[i] {
			return false
		}
	}
	return true
}
func responseValue(body any, path []string, tr string) any {
	v, _ := responsePresent(body, path, tr)
	return v
}
func responsePresent(body any, path []string, tr string) (any, bool) {
	v := body
	for _, key := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok = m[strings.ReplaceAll(key, "{tr}", tr)]
		if !ok {
			return nil, false
		}
	}
	return v, true
}

func responseCodeValue(v any, typ string, max int) (string, bool) {
	switch typ {
	case "string":
		s, ok := v.(string)
		return s, ok && s != "" && s == strings.TrimSpace(s) && (max == 0 || len(s) <= max)
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return "", false
		}
		s := n.String()
		parsedInt, err := strconv.ParseInt(s, 10, 32)
		return strconv.FormatInt(parsedInt, 10), err == nil
	}
	return "", false
}
func responseIdentifierValue(v any, spec responseIdentifier) (string, bool, bool) {
	var s, typ string
	switch x := v.(type) {
	case string:
		s = x
		typ = "string"
	case json.Number:
		s = x.String()
		typ = "number"
	case nil:
		return "", false, false
	default:
		return "", true, false
	}
	// Zero/empty placeholders in refusal envelopes are not an order identifier.
	provided := strings.TrimSpace(s) != "" && (spec.Format != "decimal" || strings.Trim(s, "0") != "")
	valid := provided && responseHas(spec.JSONTypes, typ) && s == strings.TrimSpace(s) && len(s) >= spec.MinLength && (spec.MaxLength == 0 || len(s) <= spec.MaxLength)
	if spec.Format == "decimal" {
		for _, r := range s {
			if r < '0' || r > '9' {
				valid = false
			}
		}
	} else if spec.Format != "string" {
		valid = false
	}
	return s, provided, valid
}

// Only case aliases explicitly named by this response profile may coexist.
// Exact duplicate keys were already rejected before decoding the map.
func responseAliasesConflict(value any, prefix []string, allowed [][]string) bool {
	allowedPath := func(path []string) bool {
		for _, field := range allowed {
			if reflect.DeepEqual(path, field) {
				return true
			}
		}
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		seen := map[string]string{}
		for key, child := range v {
			path := append(append([]string{}, prefix...), key)
			folded := strings.ToLower(key)
			if old, present := seen[folded]; present && old != key {
				oldPath := append(append([]string{}, prefix...), old)
				if !allowedPath(path) || !allowedPath(oldPath) {
					return true
				}
			}
			seen[folded] = key
			if responseAliasesConflict(child, path, allowed) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if responseAliasesConflict(child, append(append([]string{}, prefix...), "[]"), allowed) {
				return true
			}
		}
	}
	return false
}

func (c ResponseContract) Adapt(provider, path, tr string, status int, raw []byte, complete bool) ResponseInput {
	in := ResponseInput{Complete: complete, HTTPStatus: status}
	if c.Version != 1 {
		return in
	}
	var p *responseProfile
	for i := range c.Profiles {
		x := &c.Profiles[i]
		if x.Provider != provider {
			continue
		}
		match := responseHas(x.TRs, tr)
		for _, pattern := range x.Paths {
			match = match || responsePathMatches(pattern, path)
		}
		if match {
			p = x
			break
		}
	}
	if p == nil {
		return in
	}
	in.Available = true
	in.TimeoutStatus = responseHas(c.TimeoutStatuses, status)
	in.IdentifierExpected = *p.IdentifierDeclared
	var body any
	if len(raw) <= MaxResponseBytes && strictJSONKeys(raw, false) == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&body)
	}
	allowedPaths := make([][]string, 0, len(p.Identifier.Paths))
	for _, field := range p.Identifier.Paths {
		resolved := make([]string, len(field))
		for i, key := range field {
			resolved[i] = strings.ReplaceAll(key, "{tr}", tr)
		}
		allowedPaths = append(allowedPaths, resolved)
	}
	in.Conflicting = responseAliasesConflict(body, nil, allowedPaths)
	if m, ok := body.(map[string]any); ok {
		count := 0
		for _, key := range p.ExclusiveFields {
			if _, present := m[key]; present {
				count++
			}
		}
		in.Conflicting = in.Conflicting || count > 1
	}
	first := true
	var observedCandidate any
	hadCandidate := false
	for _, field := range p.Identifier.Paths {
		candidate, present := responsePresent(body, field, tr)
		if present {
			if hadCandidate && !reflect.DeepEqual(observedCandidate, candidate) {
				in.Conflicting = true
			}
			if !hadCandidate {
				observedCandidate = candidate
				hadCandidate = true
			}
		}
		id, provided, valid := responseIdentifierValue(candidate, p.Identifier)
		in.InvalidIdentifier = in.InvalidIdentifier || candidate != nil && !valid
		if !provided {
			continue
		}
		if first || !in.IdentifierValid && valid {
			in.Identifier = id
			in.IdentifierProvided = true
			in.IdentifierValid = valid
			first = false
		} else if id != in.Identifier {
			in.Conflicting = true
		}
	}
	for _, rule := range p.Codes {
		code, ok := responseCodeValue(responseValue(body, rule.Path, tr), rule.Type, rule.MaxLength)
		if !ok {
			continue
		}
		success := responseHas(rule.Success, code)
		failure := responseHas(rule.Reject, code) || rule.OtherFailure && !success
		in.UndefinedResultCode = in.UndefinedResultCode || !success && !failure
		in.Success = in.Success || success
		in.Failure = in.Failure || failure
		in.RejectionConfirmed = in.RejectionConfirmed || failure && responseHas(c.FailureStatuses, status)
	}
	for _, rule := range p.DetailFailures {
		v := responseValue(body, rule.Path, tr)
		code, ok := responseCodeValue(v, "string", 0)
		if !ok {
			code, ok = responseCodeValue(v, "integer", 0)
		}
		if ok && responseHas(rule.Values, code) {
			in.Failure = true
			in.RejectionConfirmed = in.RejectionConfirmed || responseHas(rule.Statuses, status)
		}
	}
	if responseHas(p.KnownHTTPRejections, status) {
		in.Failure = true
		in.RejectionConfirmed = true
	}
	for _, exception := range c.TimeoutRejectionExceptions {
		if exception.Provider == provider && exception.Status == status {
			code, valid := responseCodeValue(responseValue(body, exception.CodePath, tr), "string", 0)
			in.TimeoutRejectionConfirmed = in.TimeoutRejectionConfirmed || valid && code == exception.Code
		}
	}
	display := responseValue(body, p.DisplayCodePath, tr)
	in.Code, _ = responseCodeValue(display, "string", 0)
	if in.Code == "" {
		in.Code, _ = responseCodeValue(display, "integer", 0)
	}
	in.Category = p.CodeCategories[in.Code]
	for _, field := range p.MessagePaths {
		if m, ok := responseValue(body, field, tr).(string); ok && m != "" {
			in.Message = m
			break
		}
	}
	return in
}
func ClassifyOrderResponse(provider, path, tr string, status int, raw []byte, complete bool) ResponseDecision {
	return DecideOrderResponse(responseContract().Adapt(provider, path, tr, status, raw, complete)).PublicProjection()
}

// ClassifyTossConditionalCancel decides DELETE /api/v1/conditional-orders/{id}.
// The official success is 204 No Content with an empty body, which no JSON
// profile field can express; every other status or any body goes through the
// shared contract profile (409 already-processing stays outcome_unknown).
func ClassifyTossConditionalCancel(path string, status int, raw []byte, complete bool) ResponseDecision {
	if complete && status == 204 && len(bytes.TrimSpace(raw)) == 0 &&
		responseContract().Version == 1 {
		return DecideOrderResponse(ResponseInput{Available: true, Complete: true, HTTPStatus: status, Success: true}).PublicProjection()
	}
	return ClassifyOrderResponse("toss", path, "", status, raw, complete)
}

// ResponseError carries a sent broker result; it is never a Denial/no-send.
type ResponseError struct {
	Decision ResponseDecision
	Provider string
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("%s order response: %s", e.Provider, e.Decision.Reason)
}
func (d ResponseDecision) Err(provider string) error {
	if d.Outcome == ResponseAccepted {
		return nil
	}
	return &ResponseError{Decision: d, Provider: provider}
}

// Unproven preserves a received identifier when transport/persistence proof
// fails. It cannot turn a sent attempt into a Denial or revive its grant.
func (d ResponseDecision) Unproven() ResponseDecision {
	d.Outcome, d.Reason, d.OrderID = ResponseUnknown, "response_incomplete", ""
	return d
}
func (d ResponseDecision) ErrorPayload() map[string]any {
	d = d.PublicProjection()
	sent := any(nil)
	code := "result_indeterminate"
	message := "주문 결과를 확인하지 못했습니다 · 주문 내역과 대사해 주세요."
	if d.Outcome == ResponseRejected {
		sent = true
		code = "upstream_rejected"
		message = "증권사가 주문을 거절했습니다"
		if d.Category == "quota" {
			message = "증권사가 거절함(호출 한도)"
		}
		if d.Category == "token_invalid" {
			message = "증권사가 거절함(토큰 무효)"
		}
	}
	p := map[string]any{"status": "error", "sent": sent, "outcome": d.Outcome, "error_code": code, "code": d.Reason, "broker_code": d.Code, "message": message, "retryable": false, "order_response": d}
	if d.Outcome == ResponseUnknown && d.ReceivedOrderID != "" {
		p["received_order_id"] = d.ReceivedOrderID
	}
	return p
}

// Supported validates a serialized result without reinterpreting broker fields.
func (d ResponseDecision) Supported() bool {
	return d.Version == 1 && (d.Outcome == ResponseAccepted || d.Outcome == ResponseRejected || d.Outcome == ResponseUnknown)
}

// Startup validation prevents a deployment omission from surfacing only after
// an order has already reached the broker. There is no runtime override.
func CheckResponseContract() error { _ = responseContract(); return responseContractLoadError }

// PublicProjection preserves the outcome but never exports an invalid candidate.
// Original response bytes belong to the sender's private evidence, not this DTO.
func (d ResponseDecision) PublicProjection() ResponseDecision {
	p := d
	p.Message = ""
	if !p.IdentifierValid || len(p.ReceivedOrderID) > 2048 {
		p.IdentifierRedacted = p.IdentifierRedacted || p.InvalidIdentifier || p.ReceivedOrderID != ""
		p.ReceivedOrderID = ""
	}
	if len(p.OrderID) > 2048 {
		p.IdentifierRedacted = true
		p.OrderID = ""
	}
	if len(p.Code) > 2048 {
		p.Code = ""
	}
	return p
}
