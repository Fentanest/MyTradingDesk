package reconcile

import (
	"encoding/json"
	"errors"
)

type Profile struct {
	Kind             string              `json:"kind"`
	RowKeyStatus     string              `json:"row_key_status"`
	RowKeyCandidates [][]string          `json:"row_key_candidates"`
	RowKeySource     string              `json:"row_key_source"`
	FieldSemantics   map[string]string   `json:"field_semantics"`
	StateEvidence    string              `json:"state_evidence"`
	RowKind          string              `json:"row_kind"`
	QuantityEvidence string              `json:"quantity_evidence"`
	Provider         string              `json:"provider"`
	Markets          []string            `json:"markets"`
	Selector         string              `json:"selector"`
	Method           string              `json:"method"`
	Resource         string              `json:"resource"`
	Source           string              `json:"source"`
	TPS              *int                `json:"tps"`
	ExecYN           map[string]string   `json:"exec_yn"`
	Rows             []string            `json:"rows"`
	Fields           map[string][]string `json:"fields"`
	Scope            string              `json:"scope"`
	Continuation     map[string][]string `json:"continuation"`
}

// Page retains named source facts exactly; absent is absent, never a computed
// remainder or a fabricated zero. Coverage belongs to the actual query runner,
// not to the presence/length of the returned array. B1 does not perform I/O.
type Page struct {
	Kind             string                       `json:"kind"`
	QuantityEvidence string                       `json:"quantity_evidence"`
	Profile          string                       `json:"profile"`
	Scope            string                       `json:"scope"`
	Rows             []map[string]json.RawMessage `json:"rows"`
	Continuation     map[string]json.RawMessage   `json:"continuation"`
}

func at(raw json.RawMessage, path []string) (json.RawMessage, bool) {
	for _, key := range path {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return nil, false
		}
		var ok bool
		raw, ok = object[key]
		if !ok {
			return nil, false
		}
	}
	return raw, len(raw) > 0
}

// PreservePage is an additive read adapter. The existing conflicting HTTP
// adapters will call it at integration; no transport or display DTO is copied.
func PreservePage(c Contract, profile string, raw []byte) (Page, error) {
	out := Page{Profile: profile, Rows: []map[string]json.RawMessage{}}
	p, ok := c.Profiles[profile]
	if c.Version != 1 || !ok || (len(p.Rows) == 0 && p.RowKind != "object") || len(p.Fields) == 0 {
		return out, errors.New("reconcile_profile_unknown")
	}
	if p.RowKeyStatus == "unverified" {
		return out, errors.New("reconcile_row_key_unverified")
	}
	out.Scope = p.Scope
	out.Kind, out.QuantityEvidence = p.Kind, p.QuantityEvidence
	out.Continuation = map[string]json.RawMessage{}
	for name, path := range p.Continuation {
		if value, present := at(raw, path); present {
			out.Continuation[name] = append(json.RawMessage(nil), value...)
		}
	}
	rowsRaw, ok := at(raw, p.Rows)
	if !ok || string(rowsRaw) == "null" {
		return out, errors.New("reconcile_rows_missing")
	}
	var rows []json.RawMessage
	if p.RowKind == "object" {
		rows = []json.RawMessage{rowsRaw}
	} else if json.Unmarshal(rowsRaw, &rows) != nil {
		return out, errors.New("reconcile_rows_invalid")
	}
	for _, row := range rows {
		var object map[string]json.RawMessage
		if json.Unmarshal(row, &object) != nil || object == nil {
			return out, errors.New("reconcile_row_invalid")
		}
		facts := map[string]json.RawMessage{}
		for name, path := range p.Fields {
			if value, present := at(row, path); present {
				facts[name] = append(json.RawMessage(nil), value...)
			}
		}
		out.Rows = append(out.Rows, facts)
	}
	return out, nil
}
