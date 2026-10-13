package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestN14BLastKnownWriterRestoresExactAxesAfterFsync(t *testing.T) {
	root := t.TempDir()
	writer, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 19, 1, 2, 3, 0, time.UTC)
	writer.now = func() time.Time { return now }
	trade := map[string]string{"shcode": "005930", "market": "kospi", "feed_mode": "nxt", "kind": "trade", "price": "81200", "date": "20260919", "trade_time": "101112", "tz": "Asia/Seoul", "recv_ts": "1789780000000"}
	if err := writer.Observe(trade); err != nil {
		t.Fatal(err)
	}
	writer.flush()
	writer.Close()
	restored, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	restored.mu.Lock()
	record, ok := restored.latest["equity\x00kr\x00005930\x00nxt\x00trade"]
	restored.mu.Unlock()
	if !ok || record.DurableAt != now.Format(time.RFC3339Nano) || record.QuotedAt == nil {
		t.Fatalf("restored record=%#v ok=%v", record, ok)
	}
}

func TestN14BLastKnownWriterFansOutOnlyActualOrderbookAxes(t *testing.T) {
	records, err := lastKnownRecords(map[string]string{"shcode": "000001", "market": "kosdaq", "feed_mode": "unified", "kind": "orderbook", "axes": "krx,unified", "date": "20260919", "hotime": "120000", "tz": "Asia/Seoul", "recv_ts": "1789780000000"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].QuoteAxis != "krx" || records[1].QuoteAxis != "unified" {
		t.Fatalf("axes=%#v", records)
	}
	if records, err := lastKnownRecords(map[string]string{"shcode": "AAPL", "market": "us-nasdaq", "kind": "orderbook", "date": "20260919", "hotime": "120000", "tz": "America/New_York"}, time.Now()); err != nil || len(records) != 0 {
		t.Fatal("US orderbook without an exact session axis was persisted")
	}
}

func TestN14BLastKnownWriterRejectsCorruptAndOversizedFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "journal.jsonl"), []byte("not-json\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLastKnownWriter(root); err == nil {
		t.Fatal("corrupt journal accepted")
	}
	if lastKnownMaxKeys != 200000 || lastKnownMaxRecord != 4096 || lastKnownMaxDirty != 256<<20 || lastKnownMaxDirectory != 1<<30 || lastKnownFlushEvery != time.Second {
		t.Fatal("fixed B0 caps changed")
	}
}

func TestN14BLastKnownWriterDoesNotRegressOnLateTick(t *testing.T) {
	writer, err := OpenLastKnownWriter(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	base := map[string]string{"shcode": "005930", "market": "kospi", "feed_mode": "krx", "kind": "trade", "date": "20260919", "tz": "Asia/Seoul", "recv_ts": "1789780000000"}
	newer := make(map[string]string, len(base)+2)
	older := make(map[string]string, len(base)+2)
	for key, value := range base {
		newer[key] = value
		older[key] = value
	}
	newer["price"], newer["trade_time"] = "82000", "120000"
	older["price"], older["trade_time"] = "81000", "115959"
	if err := writer.Observe(newer); err != nil {
		t.Fatal(err)
	}
	if err := writer.Observe(older); err != nil {
		t.Fatal(err)
	}
	writer.mu.Lock()
	record := writer.dirty["equity\x00kr\x00005930\x00krx\x00trade"]
	writer.mu.Unlock()
	if record.Payload["price"] != "82000" {
		t.Fatalf("late tick regressed durable candidate: %#v", record)
	}
}
