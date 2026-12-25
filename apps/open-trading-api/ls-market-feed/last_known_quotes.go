package main

// This sidecar persists only frames already accepted by the LS feed. It never
// performs a broker read. A one-second coalescing window bounds write load and
// durable_at is assigned only after the append journal has been fsynced.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	"github.com/fentanest/mytradingdesk/pkg/svckit/et"
	"github.com/fentanest/mytradingdesk/pkg/svckit/fsutil"
	"github.com/fentanest/mytradingdesk/pkg/svckit/kst"
)

const (
	lastKnownSchema       = "n14-last-known-quote-v1"
	lastKnownMaxKeys      = 200_000
	lastKnownMaxRecord    = 4 << 10
	lastKnownMaxDirty     = 256 << 20
	lastKnownMaxDirectory = 1 << 30
	lastKnownCompactAt    = 64 << 20
	lastKnownFlushEvery   = time.Second
)

type lastKnownRecord struct {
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

func (r lastKnownRecord) key() string {
	return strings.Join([]string{r.AssetKind, r.Market, r.Symbol, r.QuoteAxis, r.RecordKind}, "\x00")
}

type LastKnownWriter struct {
	root        string
	now         func() time.Time
	mu          sync.Mutex
	latest      map[string]lastKnownRecord
	dirty       map[string]lastKnownRecord
	dirtyBytes  int64
	lastError   string
	lastRun     time.Time // loop activity, including idle market hours
	lastObserve time.Time
	lastDurable time.Time
	stop        chan struct{}
	done        chan struct{}
	closeOnce   sync.Once
}

func OpenLastKnownWriter(root string) (*LastKnownWriter, error) {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "." || root == "" {
		return nil, errors.New("last-known quote directory is required")
	}
	if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("last-known quote directory must not be a symlink")
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	w := &LastKnownWriter{root: root, now: time.Now, lastRun: time.Now(), latest: map[string]lastKnownRecord{}, dirty: map[string]lastKnownRecord{}, stop: make(chan struct{}), done: make(chan struct{})}
	if err := w.restore(); err != nil {
		return nil, err
	}
	go w.run()
	return w, nil
}

func (w *LastKnownWriter) Observe(snap map[string]string) error {
	records, err := lastKnownRecords(snap, w.now())
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.stop:
		w.lastError = "writer_stopped"
		return errors.New("last-known quote writer stopped")
	default:
	}
	w.lastObserve = time.Now()
	for _, record := range records {
		raw, err := json.Marshal(record)
		if err != nil || len(raw)+1 > lastKnownMaxRecord {
			return errors.New("last-known quote record exceeds 4 KiB")
		}
		key := record.key()
		if old, ok := w.dirty[key]; ok && !lastKnownRecordAfter(record, old) {
			continue
		}
		if old, ok := w.latest[key]; ok && !lastKnownRecordAfter(record, old) {
			continue
		}
		if _, exists := w.latest[key]; !exists {
			if _, pending := w.dirty[key]; !pending && len(w.latest)+len(w.dirty) >= lastKnownMaxKeys {
				return errors.New("last-known quote key cap reached")
			}
		}
		previous := 0
		if old, ok := w.dirty[key]; ok {
			oldRaw, _ := json.Marshal(old)
			previous = len(oldRaw) + 1
		}
		projected := w.dirtyBytes - int64(previous) + int64(len(raw)+1)
		if projected > lastKnownMaxDirty {
			return errors.New("last-known quote dirty-byte cap reached")
		}
		w.dirty[key], w.dirtyBytes = record, projected
	}
	return nil
}

func lastKnownRecordAfter(candidate, current lastKnownRecord) bool {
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

func (w *LastKnownWriter) run() {
	defer close(w.done)
	ticker := time.NewTicker(lastKnownFlushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			w.flush()
		case <-w.stop:
			w.flush()
			return
		}
	}
}

func (w *LastKnownWriter) Close() {
	if w != nil {
		w.closeOnce.Do(func() { close(w.stop); <-w.done })
	}
}

func (w *LastKnownWriter) Status() map[string]any {
	return w.statusWithInput(time.Now(), time.Time{})
}

// A live loop is insufficient: recent in-session trades must reach Observe.
// lastTrade is zero when the existing session authority says no market is open.
func (w *LastKnownWriter) statusWithInput(now, lastTrade time.Time) map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	status := "ok"
	errorClass := w.lastError
	select {
	case <-w.stop:
		errorClass = "writer_stopped"
	default:
		if now.Sub(w.lastRun) > 5*lastKnownFlushEvery {
			errorClass = "writer_stalled"
		} else if errorClass == "" && lastTrade.After(w.lastObserve) &&
			now.Sub(lastTrade) <= 5*lastKnownFlushEvery && now.Sub(w.lastObserve) > 5*lastKnownFlushEvery {
			errorClass = "writer_input_stalled"
		}
	}
	if errorClass != "" {
		status = "degraded"
	}
	stamp := func(at time.Time) string {
		if at.IsZero() {
			return ""
		}
		return at.UTC().Format(time.RFC3339Nano)
	}
	return map[string]any{"status": status, "keys": len(w.latest), "dirty_keys": len(w.dirty), "last_error_class": errorClass,
		"last_activity_at": stamp(w.lastRun), "last_observed_at": stamp(w.lastObserve), "last_durable_at": stamp(w.lastDurable)}
}

func (w *LastKnownWriter) reportAdmissionError() {
	w.mu.Lock()
	w.lastError = "admission_error"
	w.mu.Unlock()
}

func (w *LastKnownWriter) flush() {
	w.mu.Lock()
	w.lastRun = time.Now()
	if len(w.dirty) == 0 {
		w.mu.Unlock()
		return
	}
	pending := w.dirty
	w.dirty = map[string]lastKnownRecord{}
	w.dirtyBytes = 0
	w.mu.Unlock()
	keys := make([]string, 0, len(pending))
	for key := range pending {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	durableAt := w.now().UTC().Format(time.RFC3339Nano)
	journal := filepath.Join(w.root, "journal.jsonl")
	file, err := openRegularAppend(journal)
	var directoryBytes int64
	if err == nil {
		directoryBytes, err = regularDirectoryBytes(w.root)
	}
	for _, key := range keys {
		if err != nil {
			break
		}
		record := pending[key]
		record.DurableAt = durableAt
		pending[key] = record
		raw, marshalErr := json.Marshal(record)
		if marshalErr != nil || len(raw)+1 > lastKnownMaxRecord || directoryBytes+int64(len(raw)+1) > lastKnownMaxDirectory {
			err = errors.New("record or directory cap reached")
			break
		}
		if _, err = file.Write(append(raw, '\n')); err == nil {
			directoryBytes += int64(len(raw) + 1)
		}
	}
	if err == nil {
		err = file.Sync()
	}
	if file != nil {
		_ = file.Close()
	}
	if err == nil {
		w.mu.Lock()
		for key, record := range pending {
			w.latest[key] = record
		}
		w.lastError = ""
		w.lastDurable = time.Now()
		w.mu.Unlock()
		if info, statErr := os.Stat(journal); statErr == nil && info.Size() >= lastKnownCompactAt {
			if compactErr := w.compact(); compactErr != nil {
				w.mu.Lock()
				w.lastError = "compact_error"
				w.mu.Unlock()
			}
		}
		return
	}
	w.mu.Lock()
	for key, record := range pending {
		if _, newer := w.dirty[key]; !newer {
			w.dirty[key] = record
			raw, _ := json.Marshal(record)
			w.dirtyBytes += int64(len(raw) + 1)
		}
	}
	w.lastError = "write_error"
	w.mu.Unlock()
}

func (w *LastKnownWriter) compact() error {
	w.mu.Lock()
	records := make([]lastKnownRecord, 0, len(w.latest))
	for _, record := range w.latest {
		records = append(records, record)
	}
	w.mu.Unlock()
	sort.Slice(records, func(i, j int) bool { return records[i].key() < records[j].key() })
	var raw []byte
	for _, record := range records {
		line, marshalErr := json.Marshal(record)
		if marshalErr != nil || len(line)+1 > lastKnownMaxRecord {
			return errors.New("checkpoint record invalid")
		}
		raw = append(raw, line...)
		raw = append(raw, '\n')
	}
	if err := atomicfile.WriteFile(filepath.Join(w.root, "checkpoint.jsonl"), raw, atomicfile.Options{
		Mode:        0o640,
		TempPattern: ".checkpoint-*.tmp",
		SyncDir:     true,
	}); err != nil {
		return err
	}
	journal, err := os.OpenFile(filepath.Join(w.root, "journal.jsonl"), os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if err = journal.Sync(); err != nil {
		_ = journal.Close()
		return err
	}
	if err = journal.Close(); err != nil {
		return err
	}
	return fsutil.SyncDir(w.root)
}

func (w *LastKnownWriter) restore() error {
	for _, name := range []string{"checkpoint.jsonl", "journal.jsonl"} {
		err := readLastKnownFile(filepath.Join(w.root, name), func(record lastKnownRecord) error {
			w.latest[record.key()] = record
			if len(w.latest) > lastKnownMaxKeys {
				return errors.New("key cap exceeded")
			}
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("restore %s: %w", name, err)
		}
	}
	return nil
}

func readLastKnownFile(path string, accept func(lastKnownRecord) error) error {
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
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, lastKnownMaxRecord), lastKnownMaxRecord)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 || len(scanner.Bytes())+1 > lastKnownMaxRecord {
			return errors.New("invalid record size")
		}
		var record lastKnownRecord
		if json.Unmarshal(scanner.Bytes(), &record) != nil || !validLastKnownRecord(record) || !validPersistedLastKnownRecord(record) {
			return errors.New("invalid record")
		}
		if err := accept(record); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func validPersistedLastKnownRecord(r lastKnownRecord) bool {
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
	return true
}

func validLastKnownRecord(r lastKnownRecord) bool {
	if r.SchemaVersion != lastKnownSchema || r.AssetKind != "equity" || (r.Market != "kr" && r.Market != "us") || r.Symbol == "" || (r.RecordKind != "trade" && r.RecordKind != "orderbook") || r.Payload == nil {
		return false
	}
	if r.Market == "kr" && r.QuoteAxis != "krx" && r.QuoteAxis != "nxt" && r.QuoteAxis != "unified" {
		return false
	}
	if r.Market == "us" && r.QuoteAxis != "daytime" && r.QuoteAxis != "premarket" && r.QuoteAxis != "regular" && r.QuoteAxis != "after" {
		return false
	}
	return r.Payload["shcode"] == r.Symbol && r.Payload["kind"] == r.RecordKind
}

func openRegularAppend(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return nil, errors.New("store file is not regular")
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
}

func regularDirectoryBytes(root string) (int64, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		info, e := entry.Info()
		if e != nil {
			return 0, e
		}
		if !info.Mode().IsRegular() {
			return 0, errors.New("non-regular store entry")
		}
		total += info.Size()
	}
	return total, nil
}

func lastKnownRecords(snap map[string]string, now time.Time) ([]lastKnownRecord, error) {
	original := strings.ToLower(strings.TrimSpace(snap["market"]))
	market := "kr"
	if isOverseasMarket(original) {
		market = "us"
	}
	kind := strings.ToLower(strings.TrimSpace(snap["kind"]))
	if kind != "trade" && kind != "orderbook" {
		return nil, errors.New("unsupported record kind")
	}
	symbol := strings.ToUpper(strings.TrimSpace(snap["shcode"]))
	if symbol == "" {
		return nil, errors.New("symbol is required")
	}
	if kind == "trade" {
		price, e := strconv.ParseFloat(strings.TrimSpace(snap["price"]), 64)
		if e != nil || price <= 0 {
			return nil, errors.New("trade price is invalid")
		}
	}
	var axes []string
	if market == "us" {
		axis := strings.ToLower(strings.TrimSpace(snap["session_code"]))
		if axis != "daytime" && axis != "premarket" && axis != "regular" && axis != "after" {
			return nil, nil
		}
		axes = []string{axis}
	} else if axis := snap["verified_axis"]; axis != "" {
		axes = []string{axis}
	} else if kind == "orderbook" {
		for _, axis := range strings.Split(snap["axes"], ",") {
			axis = strings.ToLower(strings.TrimSpace(axis))
			if axis != "" {
				axes = append(axes, axis)
			}
		}
		if len(axes) == 0 {
			axes = []string{strings.ToLower(strings.TrimSpace(snap["feed_mode"]))}
		}
	} else {
		axes = []string{strings.ToLower(strings.TrimSpace(snap["feed_mode"]))}
	}
	observed := now.UTC()
	if millis, e := strconv.ParseInt(snap["recv_ts"], 10, 64); e == nil && millis > 0 {
		observed = time.UnixMilli(millis).UTC()
	}
	date := strings.TrimSpace(snap["date"])
	if len(date) == 8 {
		date = date[:4] + "-" + date[4:6] + "-" + date[6:]
	}
	payload := make(map[string]string, len(snap))
	for key, value := range snap {
		payload[key] = value
	}
	if payload["source"] == "" {
		payload["source"] = providerLS
	}
	quoted := lastKnownQuotedAt(snap, kind)
	out := make([]lastKnownRecord, 0, len(axes))
	for _, axis := range axes {
		record := lastKnownRecord{SchemaVersion: lastKnownSchema, AssetKind: "equity", Market: market, Symbol: symbol, QuoteAxis: axis, RecordKind: kind, OriginalMarket: original, PriceDate: date, QuotedAt: quoted, ObservedAt: observed.Format(time.RFC3339Nano), Payload: payload}
		if !validLastKnownRecord(record) {
			return nil, fmt.Errorf("invalid exact quote axis %q", axis)
		}
		out = append(out, record)
	}
	return out, nil
}

func lastKnownQuotedAt(snap map[string]string, kind string) *string {
	date, clock, zone := snap["date"], snap["trade_time"], snap["tz"]
	if kind == "orderbook" {
		clock = snap["hotime"]
	}
	if snap["kor_date"] != "" && snap["kor_time"] != "" {
		date, clock, zone = snap["kor_date"], snap["kor_time"], "Asia/Seoul"
	}
	date = strings.ReplaceAll(strings.TrimSpace(date), "-", "")
	clock = strings.ReplaceAll(strings.TrimSpace(clock), ":", "")
	if len(clock) > 6 {
		clock = clock[:6]
	}
	if len(date) != 8 || len(clock) != 6 {
		return nil
	}
	location := lastKnownZone(zone)
	if location == nil {
		return nil
	}
	parsed, err := time.ParseInLocation("20060102150405", date+clock, location)
	if err != nil {
		return nil
	}
	value := parsed.UTC().Format(time.RFC3339Nano)
	return &value
}

func lastKnownZone(zone string) *time.Location {
	switch strings.TrimSpace(zone) {
	case "Asia/Seoul":
		return kst.Location()
	case "America/New_York":
		return et.Location()
	default:
		location, err := time.LoadLocation(strings.TrimSpace(zone))
		if err != nil {
			return nil
		}
		return location
	}
}
