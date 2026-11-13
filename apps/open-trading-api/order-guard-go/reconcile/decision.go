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
	Order             bool   `json:"order"`
	Qty               bool   `json:"qty"`
	Filled            bool   `json:"filled"`
	Effect            string `json:"effect"`
	QuantitySemantics string `json:"quantity_semantics"`
	FilledSemantics   string `json:"filled_semantics"`
}

type Contract struct {
	Version    int                  `json:"version"`
	Vocabulary map[string]string    `json:"vocabulary"`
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
	OperationID        string      `json:"operation_id"`
	Version            int         `json:"version"`
	Operation          string      `json:"operation"`
	ExpectedScope      string      `json:"expected_scope"`
	ObservedScope      string      `json:"observed_scope"`
	ExpectedOrderNo    string      `json:"expected_order_no"`
	OrderNo            string      `json:"order_no"`
	OriginalOrderNo    string      `json:"original_order_no"`
	ReplacementOrderNo string      `json:"replacement_order_no"`
	ReadOK             bool        `json:"read_ok"`
	Complete           bool        `json:"complete"`
	Stale              bool        `json:"stale"`
	Conflicting        bool        `json:"conflicting"`
	Candidates         int         `json:"candidates"`
	Identity           string      `json:"identity"`
	State              string      `json:"state"`
	Ordered            string      `json:"ordered"`
	Filled             string      `json:"filled"`
	Remaining          string      `json:"remaining"`
	Cancelled          string      `json:"cancelled"`
	CancelConfirmed    bool        `json:"cancel_confirmed"`
	MutationConfirmed  bool        `json:"mutation_confirmed"`
	StopVerified       bool        `json:"stop_verified"`
	Resolution         *Resolution `json:"resolution,omitempty"`
}

type Decision struct {
	Status          string `json:"status"`
	Reason          string `json:"reason"`
	OrderState      string `json:"order_state"`
	LedgerEffect    string `json:"ledger_effect"`
	OriginalOrderNo string `json:"original_order_no,omitempty"`
	ActiveOrderNo   string `json:"active_order_no,omitempty"`
}

func result(status, reason, state, effect string) Decision {
	return Decision{Status: status, Reason: reason, OrderState: state, LedgerEffect: effect}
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

var vocabularyKeys = []string{
	"actor_admin_session", "assert_no_such", "effect_apply_cancel_with_fills", "effect_apply_cumulative_fill",
	"effect_bind_and_apply_cumulative_fill", "effect_bind_replacement_and_apply_cumulative_fill", "effect_close_keep_reservation", "effect_none",
	"effect_reopen", "identity_order_number", "op_cancel", "op_new",
	"op_orphan_cancel", "op_replace", "op_stop_cancel", "op_stop_new",
	"reason_ambiguous", "reason_broker_live", "reason_broker_replaced", "reason_broker_terminal",
	"reason_conflicting_evidence", "reason_contract_effect_mismatch", "reason_contract_version", "reason_coverage_incomplete",
	"reason_identity_unproven", "reason_mutation_unproven", "reason_no_matching_evidence", "reason_operation",
	"reason_operator_evidence_invalid", "reason_operator_values_invalid", "reason_quantity_conflict", "reason_quantity_unverified",
	"reason_read_unverified", "reason_replacement_unproven", "reason_scope_mismatch", "reason_stop_type_unverified",
	"reason_terminal_unproven", "state_cancelled", "state_filled", "state_live",
	"state_operator_asserted", "state_replaced", "state_unknown", "status_confirmed",
	"status_contradiction", "status_operator_closed", "status_unresolved",
}

func vocabularyReady(v map[string]string) bool {
	if len(v) != len(vocabularyKeys) {
		return false
	}
	for _, k := range vocabularyKeys {
		if v[k] == "" {
			return false
		}
	}
	return true
}

// Decide is the sole Go reconciliation decision function. No result grants a
// send/retry or releases HALT; ledger effects are commands for the owning writer.
func Decide(c Contract, in Input) Decision {
	if c.Version != 1 || in.Version != c.Version {
		return result("unresolved", "contract_version", "unknown", "none")
	}
	if !vocabularyReady(c.Vocabulary) {
		return result("unresolved", "contract_vocabulary", "unknown", "none")
	}
	v := c.Vocabulary
	unknown := func(reason string) Decision {
		return result(v["status_unresolved"], reason, v["state_unknown"], v["effect_none"])
	}
	switch in.Operation {
	case v["op_new"], v["op_replace"], v["op_cancel"], v["op_stop_new"], v["op_stop_cancel"], v["op_orphan_cancel"]:
	default:
		return unknown(v["reason_operation"])
	}
	if in.Conflicting {
		return result(v["status_contradiction"], v["reason_conflicting_evidence"], v["state_unknown"], v["effect_reopen"])
	}
	if r := in.Resolution; r != nil {
		a, ok := c.Assertions[r.Assertion]
		_, dateErr := time.Parse("2006-01-02T15:04:05Z", r.At)
		validSHA := len(r.EvidenceSHA) == 64 && strings.Trim(r.EvidenceSHA, "0123456789abcdef") == ""
		if !ok || a.Effect == "" || r.Actor != v["actor_admin_session"] || !r.Explicit || !r.Verified ||
			strings.TrimSpace(r.EvidenceRef) == "" || strings.TrimSpace(r.Reason) == "" || !validSHA || len(r.At) != 20 || dateErr != nil ||
			in.OperationID == "" || r.OperationID != in.OperationID || in.ExpectedScope == "" || r.Scope != in.ExpectedScope {
			return unknown(v["reason_operator_evidence_invalid"])
		}
		if r.Assertion == v["assert_no_such"] && a.Effect != "close_keep_reservation" {
			return unknown(v["reason_contract_effect_mismatch"])
		}
		q, f := quantity(r.Quantity), quantity(r.Filled)
		if (a.Order && strings.TrimSpace(r.OrderNo) == "") || (a.Qty && (q == nil || q.Sign() <= 0)) ||
			(a.Filled && f == nil) || (in.ExpectedOrderNo != "" && r.OrderNo != "" && in.ExpectedOrderNo != r.OrderNo) ||
			(r.Assertion == v["assert_no_such"] && (r.OrderNo != "" || r.Quantity != "" || r.Filled != "")) {
			return unknown(v["reason_operator_values_invalid"])
		}
		return result(v["status_operator_closed"], r.Assertion, v["state_operator_asserted"], a.Effect)
	}
	if !in.ReadOK || in.Stale {
		return unknown(v["reason_read_unverified"])
	}
	if in.ExpectedScope == "" || in.ExpectedScope != in.ObservedScope {
		return unknown(v["reason_scope_mismatch"])
	}
	if !in.Complete {
		return unknown(v["reason_coverage_incomplete"])
	}
	if in.Candidates == 0 {
		return unknown(v["reason_no_matching_evidence"])
	}
	if in.Candidates != 1 {
		return unknown(v["reason_ambiguous"])
	}
	replacement := in.Operation == v["op_replace"] && in.State == v["state_replaced"]
	if in.Identity != v["identity_order_number"] || in.ExpectedOrderNo == "" {
		return unknown(v["reason_identity_unproven"])
	}
	if replacement {
		if in.OriginalOrderNo != in.ExpectedOrderNo || in.ReplacementOrderNo == "" || in.ReplacementOrderNo == in.OriginalOrderNo || in.OrderNo != in.ReplacementOrderNo {
			return unknown(v["reason_replacement_unproven"])
		}
	} else if in.OrderNo != in.ExpectedOrderNo {
		return unknown(v["reason_identity_unproven"])
	}
	if in.Operation == v["op_replace"] && !in.MutationConfirmed {
		return unknown(v["reason_mutation_unproven"])
	}
	if in.Operation == v["op_stop_new"] && !in.StopVerified {
		return unknown(v["reason_stop_type_unverified"])
	}
	ordered, filled, remaining := quantity(in.Ordered), quantity(in.Filled), quantity(in.Remaining)
	if ordered == nil || ordered.Sign() <= 0 || filled == nil || remaining == nil || filled.Cmp(ordered) > 0 || remaining.Cmp(ordered) > 0 {
		return unknown(v["reason_quantity_unverified"])
	}
	sum := new(big.Rat).Add(filled, remaining)
	if in.Cancelled != "" {
		cancelled := quantity(in.Cancelled)
		if cancelled == nil {
			return unknown(v["reason_quantity_unverified"])
		}
		sum.Add(sum, cancelled)
	}
	if sum.Cmp(ordered) > 0 {
		return result(v["status_contradiction"], v["reason_quantity_conflict"], v["state_unknown"], v["effect_reopen"])
	}
	if replacement && sum.Cmp(ordered) == 0 {
		d := result(v["status_confirmed"], v["reason_broker_replaced"], v["state_replaced"], v["effect_bind_replacement_and_apply_cumulative_fill"])
		d.OriginalOrderNo, d.ActiveOrderNo = in.OriginalOrderNo, in.ReplacementOrderNo
		return d
	}
	if in.State == v["state_filled"] && filled.Cmp(ordered) == 0 && remaining.Sign() == 0 {
		return result(v["status_confirmed"], v["reason_broker_terminal"], v["state_filled"], v["effect_apply_cumulative_fill"])
	}
	// Kiwoom kt00007 has no cancellation quantity: retain that absence. Its
	// explicit cancel confirmation + zero remainder is separate positive proof.
	if in.State == v["state_cancelled"] && in.CancelConfirmed && remaining.Sign() == 0 && filled.Cmp(ordered) < 0 && (in.Cancelled == "" || sum.Cmp(ordered) == 0) {
		return result(v["status_confirmed"], v["reason_broker_terminal"], v["state_cancelled"], v["effect_apply_cancel_with_fills"])
	}
	if in.State == v["state_live"] && sum.Cmp(ordered) == 0 && remaining.Sign() > 0 {
		if in.Operation == v["op_cancel"] || in.Operation == v["op_stop_cancel"] || in.Operation == v["op_orphan_cancel"] {
			return unknown(v["reason_mutation_unproven"])
		}
		return result(v["status_confirmed"], v["reason_broker_live"], v["state_live"], v["effect_bind_and_apply_cumulative_fill"])
	}
	return unknown(v["reason_terminal_unproven"])
}

func DecodeContract(raw []byte) (Contract, error) {
	var c Contract
	err := json.Unmarshal(raw, &c)
	return c, err
}
