package marketdata

import (
	"testing"
	"time"
)

func TestLastKnownBeforeReadsHistoricalTradeNotLatestCheckpoint(t *testing.T) {
	root := t.TempDir()
	at := "2026-11-12T06:30:11Z"
	old := n14BReaderRecord("unified", "1254000")
	old.QuotedAt = &at
	old.ObservedAt = at
	old.DurableAt = at
	nextAt := "2026-11-12T06:40:00Z"
	newer := n14BReaderRecord("unified", "1251000")
	newer.QuotedAt = &nextAt
	newer.ObservedAt = nextAt
	newer.DurableAt = nextAt
	n14BWriteRecord(t, root, "checkpoint.jsonl", newer)
	n14BWriteRecord(t, root, "journal.jsonl", old)
	r := NewLastKnownReader(root)
	before, _ := time.Parse(time.RFC3339, nextAt)
	rows, err := r.ReadManyBefore("equity", "kr", []string{"005930"}, []string{"unified"}, "trade", before)
	if err != nil || rows["005930"]["unified"].Payload["price"] != "1254000" {
		t.Fatal(rows, err)
	}
	latest, _, err := r.Read("equity", "kr", "005930", "unified", "trade")
	if err != nil || latest.Payload["price"] != "1251000" {
		t.Fatal("historical lookup changed latest store", latest, err)
	}
}
