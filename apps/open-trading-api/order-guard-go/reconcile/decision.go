// Package reconcile contains the N21 pure decision boundary, without transport,
// ledger writes, HALT release or order sending. Callers supply verified evidence.
package reconcile

import (
	"encoding/json"
	"math/big"
	"strings"
	"time"
)

type Assertion struct {
	Order  bool   `json:"order"`
	Qty    bool   `json:"qty"`
	Filled bool   `json:"filled"`
	Effect string `json:"effect"`
}

type Contract struct {
	Version    int                  `json:"version"`
	Assertions map[string]Assertion `json:"operator_assertions"`
	Profiles   map[string]Profile   `json:"profiles"`
}

// Resolution is internal evidence, never an authority supplied by browser JSON.
// B2 must verify the existing admin session, evidence bytes/hash and assertion
// content before setting Verified. A syntactically valid reference is not proof.
type Resolution struct {
	OperationID string `json:"operation_id"`
	Scope       string `json:"scope"`
	Actor       string `json:"actor"`
	Explicit    bool   `json:"explicit"`
	Verified    bool   `json:"verified"`
	EvidenceRef string `json:"evidence_ref"`
	EvidenceSHA string `json:"evidence_sha256"`
	Reason      string `json:"reason"`
	At          string `json:"at"`
	Assertion   string `json:"assertion"`
	OrderNo     string `json:"order_no"`
	Quantity    string `json:"quantity"`
	Filled      string `json:"filled"`
}

type Input struct {
	OperationID       string      `json:"operation_id"`
	Version           int         `json:"version"`
	Operation         string      `json:"operation"`
	ExpectedScope     string      `json:"expected_scope"`
	ObservedScope     string      `json:"observed_scope"`
	ExpectedOrderNo   string      `json:"expected_order_no"`
	OrderNo           string      `json:"order_no"`
	ReadOK            bool        `json:"read_ok"`
	Complete          bool        `json:"complete"`
	Stale             bool        `json:"stale"`
	Conflicting       bool        `json:"conflicting"`
	Candidates        int         `json:"candidates"`
	Identity          string      `json:"identity"`
	State             string      `json:"state"`
	Ordered           string      `json:"ordered"`
	Filled            string      `json:"filled"`
	Remaining         string      `json:"remaining"`
	Cancelled         string      `json:"cancelled"`
	CancelConfirmed   bool        `json:"cancel_confirmed"`
	MutationConfirmed bool        `json:"mutation_confirmed"`
	StopVerified      bool        `json:"stop_verified"`
	Resolution        *Resolution `json:"resolution,omitempty"`
}

type Decision struct {
	Status       string `json:"status"`
	Reason       string `json:"reason"`
	OrderState   string `json:"order_state"`
	LedgerEffect string `json:"ledger_effect"`
}

func result(status, reason, state, effect string) Decision {
	return Decision{status, reason, state, effect}
}

// quantity accepts the same bounded exact decimal syntax as the Rust consumer.
// Missing, negative, exponent, non-finite and over-precision values stay unknown.
func quantity(s string) *big.Rat {
	parts := strings.Split(s, ".")
	if len(s) > 64 || len(parts) > 2 || s == "" || (len(parts) == 2 && (parts[1] == "" || len(parts[1]) > 9)) {
		return nil
	}
	for _, part := range parts {
		if part == "" {
			return nil
		}
		for _, ch := range part {
			if ch < '0' || ch > '9' {
				return nil
			}
		}
	}
	if len(strings.TrimLeft(parts[0], "0")) > 18 {
		return nil
	}
	v, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil
	}
	return v
}

// Decide is the sole Go reconciliation decision function. No result grants a
// send/retry or releases HALT; ledger effects are commands for the owning writer.
func Decide(c Contract, in Input) Decision {
	unknown := func(reason string) Decision { return result("unresolved", reason, "unknown", "none") }
	if c.Version != 1 || in.Version != c.Version {
		return unknown("contract_version")
	}
	switch in.Operation {
	case "new", "replace", "cancel", "stop_new", "stop_cancel", "orphan_cancel":
	default:
		return unknown("operation")
	}
	if in.Conflicting {
		return result("contradiction", "conflicting_evidence", "unknown", "reopen")
	}
	if r := in.Resolution; r != nil {
		a, ok := c.Assertions[r.Assertion]
		_, dateErr := time.Parse("2006-01-02T15:04:05Z", r.At)
		validSHA := len(r.EvidenceSHA) == 64 && strings.Trim(r.EvidenceSHA, "0123456789abcdef") == ""
		if !ok || a.Effect == "" || r.Actor != "admin_session" || !r.Explicit || !r.Verified ||
			strings.TrimSpace(r.EvidenceRef) == "" || strings.TrimSpace(r.Reason) == "" || !validSHA || len(r.At) != 20 || dateErr != nil ||
			in.OperationID == "" || r.OperationID != in.OperationID || in.ExpectedScope == "" || r.Scope != in.ExpectedScope {
			return unknown("operator_evidence_invalid")
		}
		q, f := quantity(r.Quantity), quantity(r.Filled)
		if (a.Order && strings.TrimSpace(r.OrderNo) == "") || (a.Qty && (q == nil || q.Sign() <= 0)) ||
			(a.Filled && f == nil) || (in.ExpectedOrderNo != "" && r.OrderNo != "" && in.ExpectedOrderNo != r.OrderNo) ||
			(r.Assertion == "no_such_order_confirmed" && (r.OrderNo != "" || r.Quantity != "" || r.Filled != "")) {
			return unknown("operator_values_invalid")
		}
		return result("operator_closed", r.Assertion, "operator_asserted", a.Effect)
	}
	if !in.ReadOK || in.Stale {
		return unknown("read_unverified")
	}
	if in.ExpectedScope == "" || in.ExpectedScope != in.ObservedScope {
		return unknown("scope_mismatch")
	}
	if !in.Complete {
		return unknown("coverage_incomplete")
	}
	if in.Candidates == 0 {
		return unknown("no_matching_evidence")
	}
	if in.Candidates != 1 {
		return unknown("ambiguous")
	}
	if in.Identity != "order_number" || in.ExpectedOrderNo == "" || in.OrderNo != in.ExpectedOrderNo {
		return unknown("identity_unproven")
	}
	if in.Operation == "replace" && !in.MutationConfirmed {
		return unknown("mutation_unproven")
	}
	if in.Operation == "stop_new" && !in.StopVerified {
		return unknown("stop_type_unverified")
	}
	ordered, filled, remaining := quantity(in.Ordered), quantity(in.Filled), quantity(in.Remaining)
	if ordered == nil || ordered.Sign() <= 0 || filled == nil || remaining == nil || filled.Cmp(ordered) > 0 || remaining.Cmp(ordered) > 0 {
		return unknown("quantity_unverified")
	}
	sum := new(big.Rat).Add(filled, remaining)
	if in.Cancelled != "" {
		cancelled := quantity(in.Cancelled)
		if cancelled == nil {
			return unknown("quantity_unverified")
		}
		sum.Add(sum, cancelled)
	}
	if sum.Cmp(ordered) > 0 {
		return result("contradiction", "quantity_conflict", "unknown", "reopen")
	}
	if in.State == "filled" && filled.Cmp(ordered) == 0 && remaining.Sign() == 0 {
		return result("confirmed", "broker_terminal", "filled", "apply_cumulative_fill")
	}
	// Kiwoom kt00007 has no cancellation quantity: retain that absence. Its
	// explicit cancel confirmation + zero remainder is separate positive proof.
	if in.State == "cancelled" && in.CancelConfirmed && remaining.Sign() == 0 && filled.Cmp(ordered) < 0 && (in.Cancelled == "" || sum.Cmp(ordered) == 0) {
		return result("confirmed", "broker_terminal", "cancelled", "apply_cancel_with_fills")
	}
	if in.State == "live" && sum.Cmp(ordered) == 0 && remaining.Sign() > 0 {
		if in.Operation == "cancel" || in.Operation == "stop_cancel" || in.Operation == "orphan_cancel" {
			return unknown("mutation_unproven")
		}
		return result("confirmed", "broker_live", "live", "bind_and_apply_cumulative_fill")
	}
	return unknown("terminal_unproven")
}

func DecodeContract(raw []byte) (Contract, error) {
	var c Contract
	err := json.Unmarshal(raw, &c)
	return c, err
}
