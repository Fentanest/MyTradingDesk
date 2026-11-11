package marketdata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func n14BWriteRecord(t *testing.T, root, name string, record LastKnownRecord) {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, name), append(raw, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
}

func n14BReaderRecord(axis, price string) LastKnownRecord {
	return LastKnownRecord{SchemaVersion: LastKnownSchema, AssetKind: "equity", Market: "kr", Symbol: "005930", QuoteAxis: axis, RecordKind: "trade", OriginalMarket: "kospi", PriceDate: "2026-09-19", ObservedAt: "2026-09-19T01:00:00Z", DurableAt: "2026-09-19T01:00:01Z", Payload: map[string]string{"shcode": "005930", "kind": "trade", "price": price}}
}

func TestN14BLastKnownReaderUsesExactAxisAndJournalWins(t *testing.T) {
	root := t.TempDir()
	n14BWriteRecord(t, root, "checkpoint.jsonl", n14BReaderRecord("krx", "70000"))
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "71000"))
	reader := NewLastKnownReader(root)
	record, ok, err := reader.Read("equity", "kr", "005930", "krx", "trade")
	if err != nil || !ok || record.Payload["price"] != "71000" {
		t.Fatalf("record=%#v ok=%v err=%v", record, ok, err)
	}
	if _, ok, _ := reader.Read("equity", "kr", "005930", "nxt", "trade"); ok {
		t.Fatal("wrong-axis fallback occurred")
	}
}

func TestN14BLastKnownReaderRetainsLastGoodGenerationOnCorruption(t *testing.T) {
	root := t.TempDir()
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "70000"))
	reader := NewLastKnownReader(root)
	if _, ok, err := reader.Read("equity", "kr", "005930", "krx", "trade"); err != nil || !ok {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "journal.jsonl"), []byte("corrupt and changed\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	record, ok, err := reader.Read("equity", "kr", "005930", "krx", "trade")
	if err == nil || !ok || record.Payload["price"] != "70000" {
		t.Fatalf("last-good record=%#v ok=%v err=%v", record, ok, err)
	}
}

func TestLastKnownBatchKeepsOneGenerationAndSeesCompletedWrite(t *testing.T) {
	root := t.TempDir()
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "71000"))
	reader := NewLastKnownReader(root)
	first, err := reader.ReadMany("equity", "kr", []string{"005930", "NEW"}, []string{"KRX", "nxt"}, "trade")
	if err != nil || first["005930"]["krx"].Payload["price"] != "71000" || len(first["NEW"]) != 0 {
		t.Fatal(first, err)
	}
	// Tripwire on the private validated generation: unchanged files must not be decoded again.
	key := n14BReaderRecord("krx", "71000").key()
	cached := reader.records[key]
	cached.OriginalMarket = "cached-tripwire"
	reader.records[key] = cached
	unchanged, err := reader.ReadMany("equity", "kr", []string{"005930"}, []string{"krx"}, "trade")
	if err != nil || unchanged["005930"]["krx"].OriginalMarket != "cached-tripwire" {
		t.Fatal("unchanged journal was decoded again", err)
	}
	next := n14BReaderRecord("krx", "72000")
	raw, _ := json.Marshal(next)
	file, err := os.OpenFile(filepath.Join(root, "journal.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	// A request already holding its snapshot stays consistent; the very next read is fresh.
	if first["005930"]["krx"].Payload["price"] != "71000" {
		t.Fatal("request snapshot changed")
	}
	record, found, err := reader.Read("equity", "kr", "005930", "KRX", "trade")
	if err != nil || !found || record.Payload["price"] != "72000" {
		t.Fatalf("write was hidden by cache: %+v %v %v", record, found, err)
	}
}
