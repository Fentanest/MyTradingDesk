package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The market-data transport ledger rotates by traffic volume. Order idempotency
// must not inherit that short retention window, so it owns a compact, non-expiring
// journal. Compaction drops superseded events, never request IDs.
const (
	defaultOrderJournalCompactBytes int64 = 8 << 20
	maxOrderJournalLineBytes              = 64 << 10
)

type orderJournal struct {
	path     string
	maxBytes int64
	mu       sync.Mutex
	healthy  atomic.Bool
}

type orderJournalEvent struct {
	Version     int                   `json:"version"`
	Kind        string                `json:"kind"`
	Timestamp   string                `json:"timestamp"`
	Caller      string                `json:"caller"`
	RequestID   string                `json:"request_id"`
	TR          string                `json:"tr"`
	Fingerprint string                `json:"fingerprint_sha256,omitempty"`
	Response    *orderJournalResponse `json:"response,omitempty"`
}

// Order responses are small and contain the broker order number a caller needs
// on an idempotent retry. The request body/query is deliberately never stored.
type orderJournalResponse struct {
	PrivateResponseSHA     string                       `json:"private_response_sha256,omitempty"`
	Decision               *orderguard.ResponseDecision `json:"order_response,omitempty"`
	Sent                   *bool                        `json:"sent,omitempty"`
	Code                   string                       `json:"code,omitempty"`
	Session                *orderguard.ResponseTiming   `json:"session,omitempty"`
	KeyID                  string                       `json:"key_id,omitempty"`
	AllEligibleUnavailable bool                         `json:"all_eligible_unavailable,omitempty"`
	ProjectionVersion      int                          `json:"projection_version"`
	Status                 int                          `json:"status"`
	Headers                map[string]string            `json:"headers,omitempty"`
	Payload                json.RawMessage              `json:"payload,omitempty"`
	SentAt                 string                       `json:"sent_at,omitempty"`
	Result                 string                       `json:"result"`
	OutcomeUnknown         bool                         `json:"outcome_unknown"`
	QueueWaitMS            int64                        `json:"queue_wait_ms"`
	BrokerWaitMS           int64                        `json:"broker_wait_ms"`
	Attempts               int                          `json:"attempts"`
	Error                  string                       `json:"error,omitempty"`
}

func newOrderJournal(dataRoot string) *orderJournal {
	journal := &orderJournal{
		path:     filepath.Join(dataRoot, "repair-ledger", "ls-order-dedupe-journal.jsonl"),
		maxBytes: defaultOrderJournalCompactBytes,
	}
	journal.healthy.Store(true)
	return journal
}

func (j *orderJournal) Ready() error {
	if !j.healthy.Load() {
		return errors.New("LS order dedupe journal is not durable")
	}
	return nil
}

func orderKey(caller, requestID string) string {
	return strings.TrimSpace(caller) + "|" + strings.TrimSpace(requestID)
}

func (j *orderJournal) appendStarted(req ExecuteRequest, fingerprint [sha256.Size]byte) error {
	return j.append(orderJournalEvent{
		Version: 1, Kind: "send_started", Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Caller: req.Caller, RequestID: req.RequestID, TR: req.TR,
		Fingerprint: hex.EncodeToString(fingerprint[:]),
	})
}

func (j *orderJournal) appendTerminal(req ExecuteRequest, fingerprint [sha256.Size]byte, response ExecuteResponse) error {
	// executeOwned created the projection once before the first caller, memory
	// dedupe and both durable ledgers diverge. This sink only serializes it.
	copyResponse := response
	copyResponse.Retryable = false
	return j.append(orderJournalEvent{
		Version: 1, Kind: "send_terminal", Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Caller: req.Caller, RequestID: req.RequestID, TR: req.TR,
		Fingerprint: hex.EncodeToString(fingerprint[:]),
		Response: &orderJournalResponse{Decision: response.Decision, PrivateResponseSHA: response.privateResponseSHA,
			Sent: copyResponse.Sent, Code: copyResponse.Code, Session: copyResponse.Session, ProjectionVersion: orderTerminalProjectionVersion, KeyID: copyResponse.KeyID, AllEligibleUnavailable: copyResponse.AllEligibleUnavailable,
			Status: copyResponse.Status, Headers: copyResponse.Headers, Payload: copyResponse.Payload,
			SentAt: copyResponse.SentAt, Result: copyResponse.Result,
			OutcomeUnknown: copyResponse.OutcomeUnknown, QueueWaitMS: copyResponse.QueueWaitMS,
			BrokerWaitMS: copyResponse.BrokerWaitMS, Attempts: copyResponse.Attempts, Error: copyResponse.Error,
		},
	})
}

func (j *orderJournal) appendLegacy(key string, entry dedupeEntry) error {
	parts := strings.SplitN(key, "|", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid legacy order dedupe key %q", key)
	}
	fingerprint := ""
	if entry.fingerprintKnown {
		fingerprint = hex.EncodeToString(entry.fingerprint[:])
	}
	response, err := normalizeOrderTerminalResponse(entry.response)
	if err != nil {
		response = orderProjectionFailure(entry.response)
	}
	return j.append(orderJournalEvent{
		Version: 1, Kind: "send_terminal", Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Caller: parts[0], RequestID: parts[1], TR: response.TR, Fingerprint: fingerprint,
		Response: &orderJournalResponse{Decision: response.Decision, PrivateResponseSHA: response.privateResponseSHA,
			Sent: response.Sent, Code: response.Code, Session: response.Session, ProjectionVersion: orderTerminalProjectionVersion, KeyID: response.KeyID, AllEligibleUnavailable: response.AllEligibleUnavailable,
			Status: response.Status, Headers: response.Headers, Payload: response.Payload,
			SentAt: response.SentAt, Result: response.Result, OutcomeUnknown: response.OutcomeUnknown,
			QueueWaitMS: response.QueueWaitMS, BrokerWaitMS: response.BrokerWaitMS,
			Attempts: response.Attempts, Error: response.Error,
		},
	})
}

func (j *orderJournal) append(event orderJournalEvent) (err error) {
	defer func() {
		if err != nil {
			j.healthy.Store(false)
		}
	}()
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(j.path), 0o750); err != nil {
		return err
	}
	if info, err := os.Lstat(j.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("order dedupe journal must not be a symlink")
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if len(body)+1 > maxOrderJournalLineBytes {
		return fmt.Errorf("order dedupe journal event exceeds %d bytes", maxOrderJournalLineBytes)
	}
	file, err := os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if err := os.Chmod(j.path, 0o640); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(append(body, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	info, err := os.Stat(j.path)
	if err != nil || j.maxBytes <= 0 || info.Size() <= j.maxBytes {
		return err
	}
	return j.compactLocked()
}

func (j *orderJournal) readLatestLocked() (map[string]orderJournalEvent, error) {
	events := map[string]orderJournalEvent{}
	file, err := os.Open(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return events, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 16<<10), maxOrderJournalLineBytes)
	line := 0
	for scanner.Scan() {
		line++
		if len(strings.TrimSpace(scanner.Text())) == 0 {
			continue
		}
		var event orderJournalEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return nil, fmt.Errorf("invalid order dedupe journal line %d: %w", line, err)
		}
		if event.Version != 1 || event.Caller == "" || event.RequestID == "" || event.TR == "" {
			return nil, fmt.Errorf("invalid order dedupe journal contract at line %d", line)
		}
		if event.Kind != "send_started" && event.Kind != "send_terminal" {
			return nil, fmt.Errorf("invalid order dedupe journal kind at line %d", line)
		}
		events[orderKey(event.Caller, event.RequestID)] = event
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func (j *orderJournal) restore(contracts map[string]trContract) (map[string]dedupeEntry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if info, err := os.Lstat(j.path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("order dedupe journal must not be a symlink")
		}
		if err := os.Chmod(j.path, 0o640); err != nil {
			return nil, err
		}
	}
	events, err := j.readLatestLocked()
	if err != nil {
		return nil, err
	}
	restored := make(map[string]dedupeEntry, len(events))
	for key, event := range events {
		contract, ok := contracts[event.TR]
		if !ok || !contract.Order {
			return nil, fmt.Errorf("non-order TR %s found in order dedupe journal", event.TR)
		}
		entry := dedupeEntry{response: ExecuteResponse{
			RequestID: event.RequestID, TR: event.TR, Result: "outcome_unknown",
			OutcomeUnknown: true, Retryable: false,
			Error: "send_started was durable but no terminal result survived coordinator restart",
		}}
		if event.Fingerprint != "" {
			digest, decodeErr := hex.DecodeString(event.Fingerprint)
			if decodeErr != nil || len(digest) != sha256.Size {
				return nil, fmt.Errorf("invalid order fingerprint for %s", key)
			}
			copy(entry.fingerprint[:], digest)
			entry.fingerprintKnown = true
		}
		if event.Kind == "send_terminal" && event.Response != nil {
			response := event.Response
			restoredResponse := ExecuteResponse{Decision: response.Decision, privateResponseSHA: response.PrivateResponseSHA, Sent: response.Sent, Code: response.Code, Session: response.Session, KeyID: response.KeyID, AllEligibleUnavailable: response.AllEligibleUnavailable,
				RequestID: event.RequestID, TR: event.TR, Status: response.Status,
				Headers: response.Headers, Payload: response.Payload, SentAt: response.SentAt,
				Result: response.Result, Retryable: false, OutcomeUnknown: response.OutcomeUnknown,
				QueueWaitMS: response.QueueWaitMS, BrokerWaitMS: response.BrokerWaitMS,
				Attempts: response.Attempts, Error: response.Error,
			}
			normalized, normalizeErr := normalizeOrderTerminalResponse(restoredResponse)
			if normalizeErr != nil {
				normalized = orderProjectionFailure(restoredResponse)
			}
			entry.response = normalized
			entry.terminalDurable = true
		}
		restored[key] = entry
	}
	return restored, nil
}

func (j *orderJournal) compactLocked() error {
	events, err := j.readLatestLocked()
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(events))
	for key := range events {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	temporary := fmt.Sprintf("%s.%d.tmp", j.path, os.Getpid())
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = file.Close()
		if !ok {
			_ = os.Remove(temporary)
		}
	}()
	for _, key := range keys {
		body, marshalErr := json.Marshal(events[key])
		if marshalErr != nil {
			return marshalErr
		}
		if len(body)+1 > maxOrderJournalLineBytes {
			return fmt.Errorf("compacted order dedupe journal event exceeds %d bytes", maxOrderJournalLineBytes)
		}
		if _, err := file.Write(append(body, '\n')); err != nil {
			return err
		}
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, j.path); err != nil {
		return err
	}
	if err := os.Chmod(j.path, 0o640); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(j.path))
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil {
		return err
	}
	ok = true
	return nil
}
