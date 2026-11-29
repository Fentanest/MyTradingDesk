package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func usSymbol(exchange, symbol string) Symbol {
	return ParseOverseasSymbols([]string{exchange + ":" + symbol})[0]
}

func TestCaptureCoverageAndFinalityAreIndependentFields(t *testing.T) {
	bucket := time.Date(2026, 9, 5, 9, 1, 0, 0, kstZone)
	roller := NewMinuteRoller(nil)
	roller.captureStartedAt["005930"] = bucket.Add(-time.Second)
	if got := roller.captureCoverageLocked("005930", bucket.Unix()); got != "complete" {
		t.Fatalf("coverage=%q, want complete", got)
	}
	roller.captureStartedAt["005930"] = bucket.Add(time.Second)
	if got := roller.captureCoverageLocked("005930", bucket.Unix()); got != "partial" {
		t.Fatalf("coverage=%q, want partial", got)
	}

	bar := minuteBar{
		Ts: bucket.Unix(), Open: 1, High: 2, Low: 1, Cls: 2, Vol: 3,
		Sess: "regular", CaptureCoverage: "partial", Finality: "forming", Source: "ls_realtime_capture",
	}
	raw, err := json.Marshal(bar)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["capture_coverage"] != "partial" || fields["finality"] != "forming" {
		t.Fatalf("independent metadata missing: %s", raw)
	}
}

func TestN15WriterPublishesActualObservationTimeWithoutRequestFallback(t *testing.T) {
	observed := time.Date(2026, 9, 18, 19, 1, 2, 345_000_000, time.UTC)
	bar := minuteBar{
		Ts: 1_789_758_000, Open: 1, High: 2, Low: 1, Cls: 2, Vol: 3,
		Sess: "regular", CaptureCoverage: "complete", Finality: "final",
		Source: "ls_realtime_capture", ObservedAt: observed.Format(time.RFC3339Nano),
	}
	raw, err := json.Marshal(bar)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["observed_at"] != "2026-09-18T19:01:02.345Z" {
		t.Fatalf("writer observation missing: %s", raw)
	}
	if got := snapshotObservedAt(map[string]string{"recv_ts": "1789758062345"}); !got.Equal(observed) {
		t.Fatalf("recv_ts=%s, want %s", got.Format(time.RFC3339Nano), observed.Format(time.RFC3339Nano))
	}
	if got := snapshotObservedAt(map[string]string{}); !got.IsZero() {
		t.Fatalf("missing recv_ts invented observation time: %s", got)
	}
	if output := os.Getenv("N15_WRITER_BAR_FILE"); output != "" {
		bars := []minuteBar{
			{Ts: 1_789_758_000, Open: 1, High: 2, Low: 1, Cls: 2, Vol: 3, Sess: "regular", CaptureCoverage: "complete", Finality: "final", Source: "ls_realtime_capture", ObservedAt: "2026-09-18T19:01:00Z", OwnerID: "owner-old", FlushSeq: 16, Origin: "observed"},
			{Ts: 1_789_758_060, Open: 2, High: 3, Low: 2, Cls: 3, Vol: 4, Sess: "regular", CaptureCoverage: "complete", Finality: "final", Source: "ls_realtime_capture", ObservedAt: "2026-09-18T19:02:00Z", OwnerID: "owner-new", FlushSeq: 17, Origin: "observed"},
			{Ts: 1_789_758_120, Open: 3, High: 4, Low: 3, Cls: 4, Vol: 5, Sess: "regular", CaptureCoverage: "complete", Finality: "forming", Source: "ls_realtime_capture", ObservedAt: "2026-09-18T19:03:00Z"},
		}
		payload, err := json.Marshal(bars)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, payload, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestN15CWriterCreatesAndStoresReceiptBackedBar is the producer leg of the
// cross-language W-N15-c round trip.  The runner supplies an isolated Redis and
// durable receipt directories, then the production MinuteRoller creates and
// stores the bars from ticks.  No prebuilt bar JSON is inserted into Redis.
func TestN15CWriterCreatesAndStoresReceiptBackedBar(t *testing.T) {
	authorityDir := os.Getenv("W_N15_C_AUTHORITY_DIR")
	receiptDir := os.Getenv("W_N15_C_RECEIPT_DIR")
	metadataFile := os.Getenv("W_N15_C_METADATA_FILE")
	if authorityDir == "" || receiptDir == "" || metadataFile == "" {
		t.Skip("W-N15-c cross-process runner not requested")
	}
	rdb := testRedis(t)
	ctx := context.Background()
	if err := os.MkdirAll(receiptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := WriterAuthorityConfig{
		Dir: authorityDir, ExpectedUID: os.Geteuid(), ExpectedGID: os.Getegid(),
		ReceiptDir: receiptDir, ProducerRevision: "w-n15-c-roundtrip",
		ContractSHA256: n17WriterReceiptContractSHA256,
	}
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()

	const symbol = "N15C"
	sink := WriterSink{
		Provider: "ls", Market: "us", ListingExchange: "us-nasdaq", Symbol: symbol,
		FeedAxis: "us-nasdaq", TR: "GSC", Channel: "trade",
	}
	receipt := allocateAuthorityReceipt(t, authority, sink)
	if err := authority.BindOwner(receipt, writerOwnerBinding{
		ProcessBootID: "15151515-1515-4515-8515-151515151515",
		ShardID:       15, SocketGeneration: 1, RegistrationRevision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authority.Activate(ctx, receipt); err != nil {
		t.Fatal(err)
	}

	et, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	local := now.In(et)
	base := time.Date(local.Year(), local.Month(), local.Day(), 10, 0, 0, 0, et)
	if !base.Before(now) {
		base = base.AddDate(0, 0, -1)
	}
	for base.Weekday() == time.Saturday || base.Weekday() == time.Sunday {
		base = base.AddDate(0, 0, -1)
	}

	roller := newMinuteRollerWithObservations(rdb, nil)
	roller.authority = authority
	configureTestLegacyCandleDefault(roller)
	roller.MarkCaptureStartAuthorized(ctx, symbol, base.Add(-time.Second), receipt)
	roller.observeWithAuthorityAt(ctx, symbol, 100, 3, base.Add(10*time.Second), now, "regular", observationRef{}, receipt)
	roller.observeWithAuthorityAt(ctx, symbol, 102, 4, base.Add(70*time.Second), now.Add(time.Millisecond), "regular", observationRef{}, receipt)
	if err := authority.publisher.PublishNow(); err != nil {
		t.Fatal(err)
	}

	rows, err := rdb.LRange(ctx, candleKey(symbol), 0, -1).Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("production writer stored %d rows, want 2", len(rows))
	}
	var first minuteBar
	if err := json.Unmarshal([]byte(rows[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.Ts != base.Unix() || first.Finality != "final" || first.OwnerID != receipt.OwnerID || first.FlushSeq == 0 || first.ObservedAt == "" {
		t.Fatalf("production writer metadata missing: %+v", first)
	}

	metadata, err := json.Marshal(map[string]any{
		"symbol":  symbol,
		"base_ts": base.Unix(),
		"as_of":   base.Add(90 * time.Second).UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metadataFile, metadata, 0o600); err != nil {
		t.Fatal(err)
	}
}
