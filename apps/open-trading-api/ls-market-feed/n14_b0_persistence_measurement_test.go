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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	n14B0FixtureSeed       = 20260908
	n14B0KRCount           = 4306
	n14B0USCount           = 12228
	n14B0ExpectedTradeKeys = n14B0KRCount*3 + n14B0USCount*4
	n14B0ExpectedBookKeys  = n14B0ExpectedTradeKeys
	n14B0ExpectedTotalKeys = n14B0ExpectedTradeKeys + n14B0ExpectedBookKeys
	n14B0FlushInterval     = time.Second
)

var n14B0USSymbolLengths = []struct {
	width int
	count int
}{
	{width: 1, count: 21},
	{width: 2, count: 278},
	{width: 3, count: 2775},
	{width: 4, count: 8634},
	{width: 5, count: 520},
}

type n14B0CatalogSymbol struct {
	market         string
	originalMarket string
	symbol         string
}

type n14B0PersistedRecord struct {
	SchemaVersion  string            `json:"schema_version"`
	AssetKind      string            `json:"asset_kind"`
	Market         string            `json:"market"`
	Symbol         string            `json:"symbol"`
	QuoteAxis      string            `json:"quote_axis"`
	RecordKind     string            `json:"record_kind"`
	OriginalMarket string            `json:"original_market"`
	ObservedAt     string            `json:"observed_at"`
	DurableAt      string            `json:"durable_at"`
	Payload        map[string]string `json:"payload"`
}

type n14B0ByteStats struct {
	Count int `json:"count"`
	P50   int `json:"p50"`
	P95   int `json:"p95"`
	Max   int `json:"max"`
}

func n14B0Key(r n14B0PersistedRecord) string {
	return strings.Join([]string{r.AssetKind, r.Market, r.Symbol, r.QuoteAxis, r.RecordKind}, "\x00")
}

func n14B0AlphaSymbol(width, ordinal int) string {
	capacity := 1
	for range width {
		capacity *= 26
	}
	n := (n14B0FixtureSeed + ordinal) % capacity
	out := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		out[i] = byte('A' + n%26)
		n /= 26
	}
	return string(out)
}

func n14B0Catalog() []n14B0CatalogSymbol {
	out := make([]n14B0CatalogSymbol, 0, n14B0KRCount+n14B0USCount)
	for i := 1; i <= n14B0KRCount; i++ {
		originalMarket := "kospi"
		if i > 2483 {
			originalMarket = "kosdaq"
		}
		out = append(out, n14B0CatalogSymbol{
			market:         "kr",
			originalMarket: originalMarket,
			symbol:         fmt.Sprintf("%06d", i),
		})
	}

	usOrdinal := 0
	for _, bucket := range n14B0USSymbolLengths {
		for i := 0; i < bucket.count; i++ {
			originalMarket := "us-amex"
			switch {
			case usOrdinal < 4580:
				originalMarket = "us-amex"
			case usOrdinal < 4580+5234:
				originalMarket = "us-nasdaq"
			default:
				originalMarket = "us-nyse"
			}
			out = append(out, n14B0CatalogSymbol{
				market:         "us",
				originalMarket: originalMarket,
				symbol:         n14B0AlphaSymbol(bucket.width, i),
			})
			usOrdinal++
		}
	}
	return out
}

func n14B0Axes(market string) []string {
	if market == "kr" {
		return []string{"krx", "nxt", "unified"}
	}
	return []string{"daytime", "premarket", "regular", "after"}
}

func n14B0SessionLabel(axis string) string {
	switch axis {
	case "krx", "regular":
		return "정규장"
	case "nxt":
		return "NXT"
	case "unified":
		return "통합"
	case "daytime":
		return "주간거래"
	case "premarket":
		return "프리마켓"
	default:
		return "애프터마켓"
	}
}

func n14B0TradePayload(s n14B0CatalogSymbol, axis string) map[string]string {
	payload := map[string]string{
		"shcode":           s.symbol,
		"market":           s.originalMarket,
		"feed_mode":        axis,
		"kind":             "trade",
		"session":          n14B0SessionLabel(axis),
		"session_code":     axis,
		"date":             "20260908",
		"recv_ts":          "1788796799999",
		"price":            "99999999.999999",
		"sign":             "5",
		"change":           "-99999999.999999",
		"change_pct":       "-999.99",
		"trade_volume":     "9999999999",
		"acc_volume":       "999999999999999",
		"open":             "99999999.999999",
		"high":             "99999999.999999",
		"low":              "99999999.999999",
		"trade_time":       "235959",
		"last_trade_venue": "NXT",
	}
	if s.market == "us" {
		payload["tz"] = "America/New_York"
		payload["kor_date"] = "20260909"
		payload["kor_time"] = "125959"
		delete(payload, "last_trade_venue")
	} else {
		payload["tz"] = "Asia/Seoul"
		payload["open_time"] = "080000"
		payload["turnover"] = "999999999999000000"
		payload["strength"] = "999999.99"
	}
	return payload
}

func n14B0Repeated(value string) string {
	values := make([]string, 10)
	for i := range values {
		values[i] = value
	}
	return "[" + strings.Join(values, ",") + "]"
}

func n14B0BookPayload(s n14B0CatalogSymbol, axis string) map[string]string {
	price := "9999999"
	volume := "999999999"
	total := "999999999"
	if s.market == "us" {
		price = "99999999.999999"
		volume = "9999999999"
		total = "9999999999"
	}
	askPrices := n14B0Repeated(price)
	bidPrices := n14B0Repeated(price)
	askVolumes := n14B0Repeated(volume)
	bidVolumes := n14B0Repeated(volume)
	payload := map[string]string{
		"shcode":           s.symbol,
		"market":           s.originalMarket,
		"feed_mode":        axis,
		"kind":             "orderbook",
		"ask_prices":       askPrices,
		"bid_prices":       bidPrices,
		"ask_volumes":      askVolumes,
		"bid_volumes":      bidVolumes,
		"total_ask_volume": total,
		"total_bid_volume": total,
		"hotime":           "235959",
		"date":             "20260908",
		"recv_ts":          "1788796799999",
		"axis":             axis,
		"axes":             axis,
	}
	if s.market == "us" {
		payload["tz"] = "America/New_York"
		payload["kor_time"] = "125959"
	} else {
		payload["tz"] = "Asia/Seoul"
		payload[axis+"_ask_volumes"] = askVolumes
		payload[axis+"_bid_volumes"] = bidVolumes
		payload[axis+"_total_ask_volume"] = total
		payload[axis+"_total_bid_volume"] = total
		payload[axis+"_donsigubun"] = "1"
	}
	return payload
}

func n14B0ForEachRecord(fn func(n14B0PersistedRecord, []byte) error) error {
	for _, symbol := range n14B0Catalog() {
		for _, axis := range n14B0Axes(symbol.market) {
			for _, kind := range []string{"trade", "orderbook"} {
				payload := n14B0TradePayload(symbol, axis)
				if kind == "orderbook" {
					payload = n14B0BookPayload(symbol, axis)
				}
				record := n14B0PersistedRecord{
					SchemaVersion:  "n14-last-known-quote-candidate-v1",
					AssetKind:      "equity",
					Market:         symbol.market,
					Symbol:         symbol.symbol,
					QuoteAxis:      axis,
					RecordKind:     kind,
					OriginalMarket: symbol.originalMarket,
					ObservedAt:     "2026-09-08T23:59:59.999999999Z",
					DurableAt:      "2026-09-09T00:00:00.999999999Z",
					Payload:        payload,
				}
				raw, err := json.Marshal(record)
				if err != nil {
					return err
				}
				if err := fn(record, raw); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func n14B0Stats(values []int) n14B0ByteStats {
	sort.Ints(values)
	percentile := func(p int) int {
		index := (len(values)*p + 99) / 100
		if index < 1 {
			index = 1
		}
		return values[index-1]
	}
	return n14B0ByteStats{
		Count: len(values),
		P50:   percentile(50),
		P95:   percentile(95),
		Max:   values[len(values)-1],
	}
}

func n14B0LogMetric(t *testing.T, metric map[string]any) {
	t.Helper()
	raw, err := json.Marshal(metric)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("N14B0_METRIC %s", raw)
}

func TestN14B0KeyCardinalityAndRecordBytes(t *testing.T) {
	seen := make(map[string]struct{}, n14B0ExpectedTotalKeys)
	sizes := map[string][]int{
		"trade":     make([]int, 0, n14B0ExpectedTradeKeys),
		"orderbook": make([]int, 0, n14B0ExpectedBookKeys),
	}
	digest := sha256.New()
	err := n14B0ForEachRecord(func(record n14B0PersistedRecord, raw []byte) error {
		key := n14B0Key(record)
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

	n14B0LogMetric(t, map[string]any{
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
			"trade":     n14B0Stats(sizes["trade"]),
			"orderbook": n14B0Stats(sizes["orderbook"]),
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
	if err := n14B0ForEachRecord(func(record n14B0PersistedRecord, raw []byte) error {
		key := n14B0Key(record)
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
	stats := n14B0Stats(latencies)
	if stats.Max > int((5 * time.Second).Microseconds()) {
		t.Fatalf("writer flush exceeded measurement safety bound: %d us", stats.Max)
	}
	journalInfo, err := os.Stat(journalPath)
	if err != nil {
		t.Fatal(err)
	}

	n14B0LogMetric(t, map[string]any{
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
