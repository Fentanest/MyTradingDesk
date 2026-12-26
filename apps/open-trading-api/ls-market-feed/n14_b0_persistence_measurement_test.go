// N14-B0 is a measurement-only harness for the proposed last-known quote store.
//
// Conclusion: the full fixed catalog must be expanded across every supported
// quote axis and both record kinds before storage caps are chosen. The harness
// emits reproducible JSON metrics from a test-only JSONL candidate; it does not
// enable a writer or change the Redis/live-publish path.
//
// Rejected: treating the current md:last Redis hash size as a durable-store
// ceiling, or using candles_redis_test.go as a fake Redis runner. The former
// omits order books and axes; the latter is a real Redis integration test that
// skips without REDIS_TEST_URL.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	n14B0FixtureSeed       = testkit.MeasurementSeed
	n14B0KRCount           = testkit.MeasurementKRCount
	n14B0USCount           = testkit.MeasurementUSCount
	n14B0ExpectedTradeKeys = testkit.MeasurementExpectedTradeKeys
	n14B0ExpectedBookKeys  = testkit.MeasurementExpectedBookKeys
	n14B0ExpectedTotalKeys = testkit.MeasurementExpectedTotalKeys
	n14B0FlushInterval     = time.Second
)

type n14B0PersistedRecord = testkit.MeasurementRecord
type n14B0ByteStats = testkit.MeasurementStats

func TestN14B0KeyCardinalityAndRecordBytes(t *testing.T) {
	seen := make(map[string]struct{}, n14B0ExpectedTotalKeys)
	sizes := map[string][]int{
		"trade":     make([]int, 0, n14B0ExpectedTradeKeys),
		"orderbook": make([]int, 0, n14B0ExpectedBookKeys),
	}
	digest := sha256.New()
	err := testkit.ForEachMeasurementRecord(func(record n14B0PersistedRecord, raw []byte) error {
		key := testkit.MeasurementKey(record)
		if _, exists := seen[key]; exists {
			return fmt.Errorf("duplicate fixture key %q", key)
		}
		seen[key] = struct{}{}
		sizes[record.RecordKind] = append(sizes[record.RecordKind], len(raw))
		_, _ = digest.Write(raw)
		_, _ = digest.Write([]byte{'\n'})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != n14B0ExpectedTotalKeys {
		t.Fatalf("key cardinality = %d, want %d", len(seen), n14B0ExpectedTotalKeys)
	}
	if len(sizes["trade"]) != n14B0ExpectedTradeKeys || len(sizes["orderbook"]) != n14B0ExpectedBookKeys {
		t.Fatalf("record-kind counts = trade %d orderbook %d", len(sizes["trade"]), len(sizes["orderbook"]))
	}

	testkit.LogMetric(t, "N14B0_METRIC", map[string]any{
		"schema":      "n14-b0-measurement-v1",
		"measurement": "cardinality_record_bytes",
		"fixture": map[string]any{
			"seed":                        n14B0FixtureSeed,
			"kr_catalog_count":            n14B0KRCount,
			"us_catalog_count":            n14B0USCount,
			"kr_catalog_source_sha256":    "a6dc0ee8e2e21bf7f9c9949c639ff02c39e90a665c7241139be13c04c79b248b",
			"us_catalog_source_sha256":    "0a9a64c17e832b93dda7da989b88882fd197fc97408c5c1596a0d52fb29a7ea4",
			"expanded_records_sha256":     hex.EncodeToString(digest.Sum(nil)),
			"external_or_redis_calls":     0,
			"candidate_format":            "uncompressed-jsonl",
			"candidate_is_product_schema": false,
		},
		"key_cardinality": map[string]any{
			"kr_trade":         n14B0KRCount * 3,
			"kr_orderbook":     n14B0KRCount * 3,
			"us_trade":         n14B0USCount * 4,
			"us_orderbook":     n14B0USCount * 4,
			"trade_total":      n14B0ExpectedTradeKeys,
			"orderbook_total":  n14B0ExpectedBookKeys,
			"all_record_kinds": len(seen),
		},
		"record_bytes": map[string]any{
			"trade":     testkit.MeasurementStatsInt(sizes["trade"]),
			"orderbook": testkit.MeasurementStatsInt(sizes["orderbook"]),
		},
	})
}

type n14B0PendingRecord struct {
	raw        []byte
	observedAt time.Time
}

func TestN14B0WriterFlushLatency(t *testing.T) {
	pending := make(map[string]n14B0PendingRecord, n14B0ExpectedTotalKeys)
	keys := make([]string, 0, n14B0ExpectedTotalKeys)
	if err := testkit.ForEachMeasurementRecord(func(record n14B0PersistedRecord, raw []byte) error {
		key := testkit.MeasurementKey(record)
		pending[key] = n14B0PendingRecord{raw: raw}
		keys = append(keys, key)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(pending) != n14B0ExpectedTotalKeys {
		t.Fatalf("dirty keys = %d, want %d", len(pending), n14B0ExpectedTotalKeys)
	}

	startedAt := time.Now()
	flushAt := startedAt.Add(n14B0FlushInterval)
	for _, key := range keys {
		item := pending[key]
		item.observedAt = time.Now()
		pending[key] = item
		// A second update replaces the first in the dirty map. Only the latest
		// value and its timestamp are eligible for the durable watermark.
		item.observedAt = time.Now()
		pending[key] = item
	}
	coalesceCompletedAt := time.Now()
	if wait := time.Until(flushAt); wait > 0 {
		time.Sleep(wait)
	}

	journalPath := filepath.Join(t.TempDir(), "journal.jsonl")
	journal, err := os.OpenFile(journalPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	flushStartedAt := time.Now()
	buffered := bufio.NewWriterSize(journal, 1<<20)
	for _, key := range keys {
		if _, err := buffered.Write(pending[key].raw); err != nil {
			t.Fatal(err)
		}
		if err := buffered.WriteByte('\n'); err != nil {
			t.Fatal(err)
		}
	}
	if err := buffered.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	durableAt := time.Now()

	latencies := make([]int, 0, len(keys))
	for _, key := range keys {
		latencies = append(latencies, int(durableAt.Sub(pending[key].observedAt).Microseconds()))
	}
	stats := testkit.MeasurementStatsInt(latencies)
	if stats.Max > (5 * time.Second).Microseconds() {
		t.Fatalf("writer flush exceeded measurement safety bound: %d us", stats.Max)
	}
	journalInfo, err := os.Stat(journalPath)
	if err != nil {
		t.Fatal(err)
	}

	testkit.LogMetric(t, "N14B0_METRIC", map[string]any{
		"schema":                  "n14-b0-measurement-v1",
		"measurement":             "writer_flush_latency",
		"flush_interval_us":       n14B0FlushInterval.Microseconds(),
		"unique_dirty_keys":       len(keys),
		"input_updates":           len(keys) * 2,
		"coalesced_updates":       len(keys),
		"journal_bytes":           journalInfo.Size(),
		"coalesce_updates_us":     coalesceCompletedAt.Sub(startedAt).Microseconds(),
		"flush_write_sync_us":     durableAt.Sub(flushStartedAt).Microseconds(),
		"durable_after_tick_us":   durableAt.Sub(flushAt).Microseconds(),
		"latency_us":              stats,
		"external_or_redis_calls": 0,
	})
}
