package marketdata

// LastKnownReader is a bounded, exact-key reader for the LS feed's local
// journal. It has no network client. Reload is atomic: a corrupt replacement
// cannot erase an already validated in-memory generation.

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	LastKnownSchema       = "n14-last-known-quote-v1"
	lastKnownMaxKeys      = 200_000
	lastKnownMaxRecord    = 4 << 10
	lastKnownMaxDirectory = 1 << 30
)

type LastKnownRecord struct {
	SchemaVersion  string            `json:"schema_version"`
	AssetKind      string            `json:"asset_kind"`
	Market         string            `json:"market"`
	Symbol         string            `json:"symbol"`
	QuoteAxis      string            `json:"quote_axis"`
	RecordKind     string            `json:"record_kind"`
	OriginalMarket string            `json:"original_market"`
	PriceDate      string            `json:"price_date"`
	QuotedAt       *string           `json:"quoted_at"`
	ObservedAt     string            `json:"observed_at"`
	DurableAt      string            `json:"durable_at"`
	Payload        map[string]string `json:"payload"`
}

func (r LastKnownRecord) key() string {
	return strings.Join([]string{r.AssetKind, r.Market, r.Symbol, r.QuoteAxis, r.RecordKind}, "\x00")
}

type lastKnownFingerprint struct {
	checkpointSize, journalSize int64
	checkpointTime, journalTime time.Time
}

type LastKnownReader struct {
	displayStates     map[string]string
	root              string
	mu                sync.Mutex
	records           map[string]LastKnownRecord
	fingerprint       lastKnownFingerprint
	loaded            bool
	files             [2]os.FileInfo
	journalHash       [sha256.Size]byte
	journalTerminated bool
}

func NewLastKnownReader(root string) *LastKnownReader {
	return &LastKnownReader{root: filepath.Clean(strings.TrimSpace(root)), records: map[string]LastKnownRecord{}}
}

func (r *LastKnownReader) Read(assetKind, market, symbol, axis, recordKind string) (LastKnownRecord, bool, error) {
	records, err := r.ReadMany(assetKind, market, []string{symbol}, []string{axis}, recordKind)
	record, ok := records[strings.ToUpper(symbol)][strings.ToLower(axis)]
	return record, ok, err
}

// ReadMany captures one validated generation per request. The existing file
// fingerprint skips unchanged journals; a later request observes a completed write.
func (r *LastKnownReader) ReadMany(assetKind, market string, symbols, axes []string, recordKind string) (map[string]map[string]LastKnownRecord, error) {
	if r == nil {
		return nil, errors.New("last-known reader unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	reloadErr := r.reloadLocked()
	out := make(map[string]map[string]LastKnownRecord, len(symbols))
	for _, symbol := range symbols {
		symbol = strings.ToUpper(symbol)
		records := make(map[string]LastKnownRecord, len(axes))
		for _, axis := range axes {
			axis = strings.ToLower(axis)
			key := strings.Join([]string{strings.ToLower(assetKind), strings.ToLower(market), symbol, axis, strings.ToLower(recordKind)}, "\x00")
			if record, ok := r.records[key]; ok {
				records[axis] = record
			}
		}
		out[symbol] = records
	}
	return out, reloadErr
}

func (r *LastKnownReader) reloadLocked() error {
	info, err := os.Lstat(r.root)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("last-known root is not a regular directory")
	}
	// Retry once if the writer changes either captured file during a read.
	for attempt := 0; attempt < 2; attempt++ {
		fp, files, total, err := r.statLocked()
		if err != nil {
			return err
		}
		if total > lastKnownMaxDirectory {
			return errors.New("last-known directory cap exceeded")
		}
		sameFiles := sameLastKnownFiles(files, r.files)
		if r.loaded && fp == r.fingerprint && sameFiles {
			return nil
		}
		incremental := r.loaded && sameFiles && r.journalTerminated &&
			fp.checkpointSize == r.fingerprint.checkpointSize && fp.checkpointTime == r.fingerprint.checkpointTime &&
			fp.journalSize >= r.fingerprint.journalSize && files[1] != nil
		next := map[string]LastKnownRecord{}
		accept := func(record LastKnownRecord) error {
			key := record.key()
			current, ok := next[key]
			if !ok && incremental {
				current, ok = r.records[key]
			}
			if !ok || lastKnownReaderRecordAfter(record, current) {
				next[key] = record
			}
			if len(next) > lastKnownMaxKeys {
				return errors.New("last-known key cap exceeded")
			}
			return nil
		}
		var sum [sha256.Size]byte
		var terminated bool
		if incremental {
			sum, terminated, err = readLastKnownReaderSnapshot(filepath.Join(r.root, "journal.jsonl"), files[1], r.fingerprint.journalSize, r.journalHash, accept)
		}
		// Prefix changes, truncation, replacement and an incomplete old final line
		// always use the full checkpoint+journal path. Never publish a partial tail.
		if !incremental || err != nil {
			incremental = false
			next = map[string]LastKnownRecord{}
			for i, name := range []string{"checkpoint.jsonl", "journal.jsonl"} {
				var fileSum [sha256.Size]byte
				var complete bool
				fileSum, complete, err = readLastKnownReaderSnapshot(filepath.Join(r.root, name), files[i], 0, [sha256.Size]byte{}, accept)
				if err != nil {
					break
				}
				if i == 1 {
					sum, terminated = fileSum, complete
				}
			}
		}
		valid, statErr := r.capturedGenerationValid(fp, files, [2][sha256.Size]byte{{}, sum})
		if statErr != nil {
			return statErr
		}
		if !valid {
			continue
		}
		if err != nil {
			return err
		}
		if incremental {
			added := 0
			for key := range next {
				if _, ok := r.records[key]; !ok {
					added++
				}
			}
			if len(r.records)+added > lastKnownMaxKeys {
				return errors.New("last-known key cap exceeded")
			}
			for key, record := range next {
				r.records[key] = record
			}
		} else {
			r.records = next
		}
		r.fingerprint, r.files, r.journalHash, r.journalTerminated, r.loaded = fp, files, sum, terminated, true
		return nil
	}
	return errors.New("last-known files changed during read")
}

func sameLastKnownFiles(a, b [2]os.FileInfo) bool {
	for i := range a {
		if a[i] == nil || b[i] == nil {
			if a[i] != nil || b[i] != nil {
				return false
			}
			continue
		}
		if !os.SameFile(a[i], b[i]) {
			return false
		}
	}
	return true
}

// Hashing the previous prefix detects in-place edits as well as append. Only
// the bounded tail is JSON decoded; a captured partial record fails atomically.
func readLastKnownReaderSnapshot(path string, info os.FileInfo, offset int64, prefix [sha256.Size]byte, accept func(LastKnownRecord) error) ([sha256.Size]byte, bool, error) {
	var sum [sha256.Size]byte
	if info == nil {
		return sum, true, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return sum, false, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return sum, false, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() < info.Size() {
		return sum, false, errors.New("store file changed")
	}
	hash := sha256.New()
	if offset > 0 {
		if _, err = io.Copy(hash, io.NewSectionReader(file, 0, offset)); err != nil {
			return sum, false, err
		}
		copy(sum[:], hash.Sum(nil))
		if sum != prefix {
			return sum, false, errors.New("journal prefix changed")
		}
	}
	err = scanLastKnownReader(io.TeeReader(io.NewSectionReader(file, offset, info.Size()-offset), hash), accept)
	if err != nil {
		return sum, false, err
	}
	copy(sum[:], hash.Sum(nil))
	if info.Size() == 0 {
		return sum, true, nil
	}
	var last [1]byte
	if _, err = file.ReadAt(last[:], info.Size()-1); err != nil {
		return sum, false, err
	}
	return sum, last[0] == '\n', nil
}

func lastKnownReaderRecordAfter(candidate, current LastKnownRecord) bool {
	if candidate.QuotedAt != nil && current.QuotedAt != nil {
		candidateTime, candidateErr := time.Parse(time.RFC3339Nano, *candidate.QuotedAt)
		currentTime, currentErr := time.Parse(time.RFC3339Nano, *current.QuotedAt)
		if candidateErr == nil && currentErr == nil {
			return !candidateTime.Before(currentTime)
		}
	}
	if candidate.PriceDate != current.PriceDate {
		return candidate.PriceDate > current.PriceDate
	}
	if candidate.QuotedAt != nil && current.QuotedAt == nil {
		return true
	}
	if candidate.QuotedAt == nil && current.QuotedAt != nil {
		return false
	}
	return true
}

func (r *LastKnownReader) statLocked() (lastKnownFingerprint, [2]os.FileInfo, int64, error) {
	var files [2]os.FileInfo
	var fp lastKnownFingerprint
	var total int64
	entries, err := os.ReadDir(r.root)
	if err != nil {
		return fp, files, 0, err
	}
	for _, entry := range entries {
		info, e := entry.Info()
		if e != nil {
			return fp, files, 0, e
		}
		if !info.Mode().IsRegular() {
			return fp, files, 0, errors.New("non-regular last-known entry")
		}
		total += info.Size()
		switch entry.Name() {
		case "checkpoint.jsonl":
			files[0] = info
			fp.checkpointSize, fp.checkpointTime = info.Size(), info.ModTime()
		case "journal.jsonl":
			files[1] = info
			fp.journalSize, fp.journalTime = info.Size(), info.ModTime()
		}
	}
	return fp, files, total, nil
}

func readLastKnownReaderFile(path string, accept func(LastKnownRecord) error) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("store file is not regular")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return scanLastKnownReader(file, accept)
}

func scanLastKnownReader(input io.Reader, accept func(LastKnownRecord) error) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, lastKnownMaxRecord), lastKnownMaxRecord)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 || len(scanner.Bytes())+1 > lastKnownMaxRecord {
			return errors.New("invalid record size")
		}
		var record LastKnownRecord
		if json.Unmarshal(scanner.Bytes(), &record) != nil || !validLastKnownReaderRecord(record) {
			return errors.New("invalid record")
		}
		if err := accept(record); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func validLastKnownReaderRecord(r LastKnownRecord) bool {
	if r.SchemaVersion != LastKnownSchema || r.AssetKind != "equity" || (r.Market != "kr" && r.Market != "us") || r.Symbol == "" || (r.RecordKind != "trade" && r.RecordKind != "orderbook") || r.Payload == nil {
		return false
	}
	if r.Market == "kr" && r.QuoteAxis != "krx" && r.QuoteAxis != "nxt" && r.QuoteAxis != "unified" {
		return false
	}
	if r.Market == "us" && r.QuoteAxis != "daytime" && r.QuoteAxis != "premarket" && r.QuoteAxis != "regular" && r.QuoteAxis != "after" {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, r.ObservedAt); err != nil {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, r.DurableAt); err != nil {
		return false
	}
	if _, err := time.Parse("2006-01-02", r.PriceDate); err != nil {
		return false
	}
	if r.QuotedAt != nil {
		if _, err := time.Parse(time.RFC3339Nano, *r.QuotedAt); err != nil {
			return false
		}
	}
	return r.Payload["shcode"] == r.Symbol && r.Payload["kind"] == r.RecordKind
}
