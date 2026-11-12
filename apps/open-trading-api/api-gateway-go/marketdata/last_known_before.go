package marketdata

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReadManyBefore reads the existing captured journal only; it never changes
// the durable store or treats the current checkpoint as historical evidence.
func (r *LastKnownReader) ReadManyBefore(assetKind, market string, symbols, axes []string, kind string, before time.Time) (map[string]map[string]LastKnownRecord, error) {
	if r == nil {
		return nil, errors.New("last-known reader unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]map[string]LastKnownRecord{}
	wanted := map[string]bool{}
	allowed := map[string]bool{}
	for _, symbol := range symbols {
		symbol = strings.ToUpper(symbol)
		wanted[symbol] = true
		out[symbol] = map[string]LastKnownRecord{}
	}
	for _, axis := range axes {
		allowed[strings.ToLower(axis)] = true
	}
	info, err := os.Lstat(r.root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("last-known root is not a regular directory")
	}
	fingerprint, files, total, err := r.statLocked()
	if err != nil {
		return nil, err
	}
	if total > lastKnownMaxDirectory {
		return nil, errors.New("last-known store exceeds reader bound")
	}
	var sums [2][sha256.Size]byte
	for i, name := range []string{"checkpoint.jsonl", "journal.jsonl"} {
		info := files[i]
		if info == nil {
			continue
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("store file is not regular")
		}
		sums[i], _, err = readLastKnownReaderSnapshot(filepath.Join(r.root, name), info, 0, [sha256.Size]byte{}, func(record LastKnownRecord) error {
			if record.AssetKind != assetKind || record.Market != market || record.RecordKind != kind || !wanted[record.Symbol] || !allowed[record.QuoteAxis] || record.QuotedAt == nil {
				return nil
			}
			at, e := time.Parse(time.RFC3339Nano, *record.QuotedAt)
			if e != nil || !at.Before(before) {
				return nil
			}
			old, ok := out[record.Symbol][record.QuoteAxis]
			if !ok || lastKnownReaderRecordAfter(record, old) {
				out[record.Symbol][record.QuoteAxis] = record
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	valid, err := r.capturedGenerationValid(fingerprint, files, sums)
	if err != nil {
		return nil, err
	}
	if !valid {
		return nil, errors.New("last-known files changed during historical read")
	}
	return out, nil
}
