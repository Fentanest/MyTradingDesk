package marketdata

import (
	"crypto/sha256"
	"path/filepath"
	"testing"
)

func TestLastKnownCapturedCompletePrefixSurvivesAppend(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "journal.jsonl")
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("unified", "1241000"))
	r := NewLastKnownReader(root)
	fp, files, _, err := r.statLocked()
	if err != nil {
		t.Fatal(err)
	}
	var sums [2][sha256.Size]byte
	seen := 0
	sums[1], _, err = readLastKnownReaderSnapshot(path, files[1], 0, [sha256.Size]byte{}, func(record LastKnownRecord) error {
		seen++
		tailAppend(t, path, tailLine(n14BReaderRecord("unified", "1242000")))
		return nil
	})
	if err != nil || seen != 1 {
		t.Fatal("escaped captured prefix", seen, err)
	}
	valid, err := r.capturedGenerationValid(fp, files, sums)
	if err != nil || !valid {
		t.Fatal("healthy append reported as query failure", valid, err)
	}
	record, ok, err := r.Read("equity", "kr", "005930", "unified", "trade")
	if err != nil || !ok || record.Payload["price"] != "1242000" {
		t.Fatal(record, ok, err)
	}
}
