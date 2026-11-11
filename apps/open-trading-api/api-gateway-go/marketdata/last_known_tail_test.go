package marketdata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func tailLine(record LastKnownRecord) []byte {
	raw, _ := json.Marshal(record)
	return append(raw, '\n')
}
func tailAppend(t *testing.T, path string, raw []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		t.Fatal(err)
	}
}
func tailRead(t *testing.T, r *LastKnownReader, axis, price string) {
	t.Helper()
	record, ok, err := r.Read("equity", "kr", "005930", axis, "trade")
	if err != nil || !ok || record.Payload["price"] != price {
		t.Fatalf("%s: %+v %v %v", axis, record, ok, err)
	}
}

func TestLastKnownTailDecodesOnlyAppendAndPreservesSnapshot(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "journal.jsonl")
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "70000"))
	r := NewLastKnownReader(root)
	tailRead(t, r, "krx", "70000")
	first, _ := r.ReadMany("equity", "kr", []string{"005930"}, []string{"krx"}, "trade")
	key := n14BReaderRecord("krx", "").key()
	cached := r.records[key]
	cached.OriginalMarket = "tail-only-tripwire"
	r.records[key] = cached
	tailAppend(t, path, tailLine(n14BReaderRecord("nxt", "71000")))
	tailRead(t, r, "nxt", "71000")
	if r.records[key].OriginalMarket != "tail-only-tripwire" {
		t.Fatal("prefix JSON was decoded again")
	}
	tailAppend(t, path, tailLine(n14BReaderRecord("krx", "72000")))
	tailRead(t, r, "krx", "72000")
	if first["005930"]["krx"].Payload["price"] != "70000" {
		t.Fatal("held request changed")
	}
}

func TestLastKnownTailPartialFinalLineRetainsValidatedGeneration(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "journal.jsonl")
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "70000"))
	r := NewLastKnownReader(root)
	tailRead(t, r, "krx", "70000")
	offset := r.fingerprint.journalSize
	line := tailLine(n14BReaderRecord("krx", "72000"))
	split := len(line) / 2
	tailAppend(t, path, line[:split])
	rec, ok, err := r.Read("equity", "kr", "005930", "krx", "trade")
	if err == nil || !ok || rec.Payload["price"] != "70000" || r.fingerprint.journalSize != offset {
		t.Fatal("partial record published", rec, err)
	}
	tailAppend(t, path, line[split:])
	tailRead(t, r, "krx", "72000")
}

func TestLastKnownTailFallsBackOnPrefixEditReplacementShrinkAndCheckpoint(t *testing.T) {
	for _, mode := range []string{"prefix-edit-and-append", "replace-same-fingerprint", "shrink", "checkpoint-rotation"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "journal.jsonl")
			original := append(tailLine(n14BReaderRecord("krx", "70000")), tailLine(n14BReaderRecord("nxt", "71000"))...)
			if err := os.WriteFile(path, original, 0640); err != nil {
				t.Fatal(err)
			}
			r := NewLastKnownReader(root)
			tailRead(t, r, "nxt", "71000")
			old := r.files[1]
			switch mode {
			case "prefix-edit-and-append":
				changed := append(tailLine(n14BReaderRecord("krx", "73000")), tailLine(n14BReaderRecord("nxt", "71000"))...)
				changed = append(changed, tailLine(n14BReaderRecord("unified", "74000"))...)
				if err := os.WriteFile(path, changed, 0640); err != nil {
					t.Fatal(err)
				}
			case "replace-same-fingerprint":
				temp := filepath.Join(root, "replacement")
				changed := append(tailLine(n14BReaderRecord("krx", "73000")), tailLine(n14BReaderRecord("nxt", "71000"))...)
				if err := os.WriteFile(temp, changed, 0640); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(temp, old.ModTime(), old.ModTime()); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(temp, path); err != nil {
					t.Fatal(err)
				}
			case "shrink":
				n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "73000"))
			case "checkpoint-rotation":
				n14BWriteRecord(t, root, "checkpoint.jsonl", n14BReaderRecord("krx", "73000"))
				if err := os.Truncate(path, 0); err != nil {
					t.Fatal(err)
				}
			}
			tailRead(t, r, "krx", "73000")
			if mode == "shrink" || mode == "checkpoint-rotation" {
				if _, ok, _ := r.Read("equity", "kr", "005930", "nxt", "trade"); ok {
					t.Fatal("removed key survived full reload")
				}
			}
		})
	}
}

func TestLastKnownTailAppendDuringCapturedReadIsBoundedAndNextReadFresh(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "journal.jsonl")
	n14BWriteRecord(t, root, "journal.jsonl", n14BReaderRecord("krx", "70000"))
	r := NewLastKnownReader(root)
	tailRead(t, r, "krx", "70000")
	tailAppend(t, path, tailLine(n14BReaderRecord("nxt", "71000")))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	_, _, err = readLastKnownReaderSnapshot(path, info, r.fingerprint.journalSize, r.journalHash, func(rec LastKnownRecord) error {
		seen++
		tailAppend(t, path, tailLine(n14BReaderRecord("unified", "72000")))
		return nil
	})
	if err != nil || seen != 1 {
		t.Fatal("read escaped captured file boundary", seen, err)
	}
	tailRead(t, r, "nxt", "71000")
	tailRead(t, r, "unified", "72000")
}
