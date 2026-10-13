package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestN7S9LRHPersistenceCoverageFallbacksAndExtras(t *testing.T) {
	old := normalizePersistenceCoverage(nil).(map[string]any)
	if old["reason"] != "old_server_or_not_supported" || old["coverage_complete"] != false {
		t.Fatalf("old server fallback=%#v", old)
	}
	future := normalizePersistenceCoverage(json.RawMessage(`{"schema_version":2}`)).(map[string]any)
	if future["reason"] != "unsupported_version" {
		t.Fatalf("future fallback=%#v", future)
	}
	valid := json.RawMessage(`{"schema_version":1,"scope":"returned_confirmed_history","identity":{"asset":"equity_kr","market":"kr","venue":"krx","symbol":"005930","timeframe":"D","market_timezone":"Asia/Seoul"},"requested_range":{"from_ts":null,"to_ts":null},"evaluated_range":null,"status":"unavailable","coverage_state":"unavailable","coverage_complete":false,"reason":"evidence_unavailable","observed_at":null,"historical_rows":null,"excluded_live_rows":null,"source_mix":null,"missing_buckets":null,"generation":{"snapshot_id":null,"calendar":null,"slot_contract":null},"segments":[],"rows_sha256":null,"truncated":false,"extension":{"kept":true}}`)
	decoded := normalizePersistenceCoverage(valid).(map[string]any)
	if decoded["reason"] != "evidence_unavailable" || decoded["extension"] == nil {
		t.Fatalf("valid additive metadata was not preserved: %#v", decoded)
	}
	tooLarge := normalizePersistenceCoverage(json.RawMessage(`{"padding":"` + strings.Repeat("x", persistenceCoverageMaxBytes) + `"}`)).(map[string]any)
	if tooLarge["reason"] != "metadata_too_large" || tooLarge["truncated"] != true {
		t.Fatalf("metadata cap fallback=%#v", tooLarge)
	}
}

func TestN7S9HPersistenceSharedFixtureParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "fixtures", "persistence-coverage-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Valid   []map[string]any `json:"valid"`
		Invalid []struct {
			Case  string         `json:"case"`
			Patch map[string]any `json:"patch"`
		} `json:"invalid"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for index, value := range fixture.Valid {
		encoded, _ := json.Marshal(value)
		if normalized := normalizePersistenceCoverage(encoded).(map[string]any); normalized["reason"] == "invalid_metadata" {
			t.Fatalf("valid[%d] rejected: %#v", index, normalized)
		}
	}
	positive := fixture.Valid[1]
	for _, item := range fixture.Invalid {
		encoded, _ := json.Marshal(positive)
		var candidate map[string]any
		_ = json.Unmarshal(encoded, &candidate)
		for key, value := range item.Patch {
			if value == "__DELETE__" {
				delete(candidate, key)
			} else {
				candidate[key] = value
			}
		}
		encoded, _ = json.Marshal(candidate)
		if normalized := normalizePersistenceCoverage(encoded).(map[string]any); normalized["reason"] != "invalid_metadata" {
			t.Fatalf("%s accepted: %#v", item.Case, normalized)
		}
	}
	for _, field := range []string{"ledger_epoch", "metadata_generation"} {
		encoded, _ := json.Marshal(positive)
		var candidate map[string]any
		_ = json.Unmarshal(encoded, &candidate)
		segments := candidate["segments"].([]any)
		delete(segments[0].(map[string]any), field)
		encoded, _ = json.Marshal(candidate)
		if normalized := normalizePersistenceCoverage(encoded).(map[string]any); normalized["reason"] != "invalid_metadata" {
			t.Fatalf("missing segment %s accepted: %#v", field, normalized)
		}
	}
}
