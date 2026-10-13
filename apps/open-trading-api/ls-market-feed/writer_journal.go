package main

// F1 §3.8 — writer authority ledger journal.
//
// The ledger used to be rewritten whole and fsynced on every allocation, owner
// binding, activation, invalidation and retirement. One registration costs
// about four of those, so opening a session of a few hundred registrations
// wrote the whole ledger (tens of MB at the 9/23 size) hundreds of times.
//
// Each of those mutations is now one fsynced JSON line appended to
// authority-ledger.journal: the cost follows the change, not the ledger. The
// snapshot (authority-ledger.json) is rewritten only when the journal grows past
// writerJournalCompactBytes, on open, and for epoch changes. Durability is the
// same as before: a mutation is durable before the caller sees success.
//
// Replay is idempotent, because a crash between the snapshot rename and the
// journal removal replays operations the snapshot already holds. A torn last
// line is the one write that never returned success, so it is dropped; any
// other unreadable line fails the open closed.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	writerAuthorityJournalName = "authority-ledger.journal"
	writerJournalCompactBytes  = 8 << 20
	writerJournalMaxBytes      = 256 << 20
)

type writerJournalEntry struct {
	Op                   string               `json:"op"` // allocate|bind|activate|retire|drop
	Counter              uint64               `json:"counter,omitempty"`
	Records              []writerLedgerRecord `json:"records,omitempty"`
	Drop                 []string             `json:"drop,omitempty"` // tokens
	Token                string               `json:"token,omitempty"`
	OwnerID              string               `json:"owner_id,omitempty"`
	At                   string               `json:"at,omitempty"`
	ProcessBootID        string               `json:"process_boot_id,omitempty"`
	ShardID              int                  `json:"shard_id,omitempty"`
	SocketGeneration     uint64               `json:"socket_generation,omitempty"`
	RegistrationRevision uint64               `json:"registration_revision,omitempty"`
}

func (a *WriterAuthority) journalPath() string {
	return filepath.Join(a.cfg.Dir, writerAuthorityJournalName)
}

// persistJournal makes one ledger mutation durable. It compacts into the
// snapshot when the journal has grown enough.
func (a *WriterAuthority) persistJournal(entry writerJournalEntry) error {
	if len(a.ledger.Records) > writerAuthorityMaxRecords {
		return errors.New("authority ledger record cap reached")
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if a.journal == nil {
		file, err := os.OpenFile(a.journalPath(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return err
		}
		if err := syncDir(a.cfg.Dir); err != nil {
			file.Close()
			return err
		}
		a.journal, a.journalBytes = file, info.Size()
	}
	if _, err := a.journal.Write(raw); err != nil {
		a.abandonJournalTail()
		return err
	}
	if err := a.journal.Sync(); err != nil {
		a.abandonJournalTail()
		return err
	}
	a.journalBytes += int64(len(raw))
	if a.journalBytes >= writerJournalCompactBytes {
		// The entry is already durable; a failed compaction only leaves a
		// longer journal and is retried by the next mutation.
		if err := a.persistLedger(); err != nil {
			return fmt.Errorf("compact authority journal: %w", err)
		}
	}
	return nil
}

// abandonJournalTail cuts a partly written line so a later entry cannot be
// appended onto it, then reopens on the next mutation.
func (a *WriterAuthority) abandonJournalTail() {
	if a.journal == nil {
		return
	}
	_ = a.journal.Truncate(a.journalBytes)
	_ = a.journal.Close()
	a.journal = nil
}

// removeJournal forgets the journal after a snapshot made it redundant.
func (a *WriterAuthority) removeJournal() error {
	if a.journal != nil {
		a.journal.Close()
		a.journal, a.journalBytes = nil, 0
	}
	if err := os.Remove(a.journalPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = handle.Sync()
	closeErr := handle.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// replayWriterJournal applies the journal at path to ledger. It reports whether
// any entry was applied.
func replayWriterJournal(ledger *writerLedger, path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Size() > writerJournalMaxBytes {
		return false, fmt.Errorf("authority journal size %d is invalid", info.Size())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	lines := bytes.Split(raw, []byte{'\n'})
	applied := false
	for index, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		last := index == len(lines)-1 // no trailing newline: the write never returned
		var entry writerJournalEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			if last {
				break
			}
			return false, fmt.Errorf("authority journal line %d corrupt: %w", index+1, err)
		}
		if last {
			break
		}
		if err := applyWriterJournalEntry(ledger, entry); err != nil {
			return false, fmt.Errorf("authority journal line %d: %w", index+1, err)
		}
		applied = true
	}
	return applied, nil
}

func applyWriterJournalEntry(ledger *writerLedger, entry writerJournalEntry) error {
	find := func() *writerLedgerRecord {
		for index := range ledger.Records {
			record := &ledger.Records[index]
			if record.Token == entry.Token && record.OwnerID == entry.OwnerID {
				return record
			}
		}
		// Already dropped in a snapshot written after this entry: nothing to do.
		return nil
	}
	switch entry.Op {
	case "allocate":
		existing := make(map[string]bool, len(ledger.Records))
		for _, record := range ledger.Records {
			existing[record.Token] = true
		}
		for _, record := range entry.Records {
			if !existing[record.Token] && record.Counter > ledger.Counter {
				ledger.Records = append(ledger.Records, record)
			}
		}
		if entry.Counter > ledger.Counter {
			ledger.Counter = entry.Counter
		}
		dropWriterRecords(ledger, entry.Drop)
	case "bind":
		if record := find(); record != nil {
			record.Bound = true
			record.ProcessBootID = entry.ProcessBootID
			record.ShardID = entry.ShardID
			record.SocketGeneration = entry.SocketGeneration
			record.RegistrationRevision = entry.RegistrationRevision
		}
	case "activate":
		if record := find(); record != nil {
			record.ActivatedAt = entry.At
		}
	case "retire":
		if record := find(); record != nil && record.RetiredAt == "" {
			record.RetiredAt = entry.At
		}
	case "drop":
		dropWriterRecords(ledger, entry.Drop)
	default:
		return fmt.Errorf("unknown op %q", entry.Op)
	}
	return nil
}

func dropWriterRecords(ledger *writerLedger, tokens []string) {
	if len(tokens) == 0 {
		return
	}
	drop := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		drop[token] = true
	}
	kept := ledger.Records[:0]
	for _, record := range ledger.Records {
		if !drop[record.Token] {
			kept = append(kept, record)
		}
	}
	ledger.Records = kept
}

// writerJournalLines counts journal lines, for tests and diagnostics.
func writerJournalLines(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	count := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for scanner.Scan() {
		count++
	}
	return count, scanner.Err()
}

// readDurableWriterLedger reads what a reopening process would recover:
// the snapshot with the journal replayed on top.
func readDurableWriterLedger(dir string) (writerLedger, error) {
	ledger, err := readWriterLedger(filepath.Join(dir, writerAuthorityLedgerName))
	if err != nil {
		return writerLedger{}, err
	}
	if _, err := replayWriterJournal(&ledger, filepath.Join(dir, writerAuthorityJournalName)); err != nil {
		return writerLedger{}, err
	}
	return ledger, validateWriterLedgerRecords(ledger)
}

// sweepPreviousProcessRecords closes every record left by earlier processes.
// Open holds the authority lock and no generation of this process exists yet,
// so an unretired record belongs to a dead socket (its Redis token is recovered
// by the same open). Before F1 §3.8 such records were never retired and never
// expired: 19,646 of them sat in the 9/24 ledger. Records that never activated
// are dropped (nothing can name them); activated ones are retired now and keep
// the 26h retention for their bars.
func sweepPreviousProcessRecords(ledger *writerLedger, now time.Time) bool {
	at := now.Format(time.RFC3339Nano)
	kept := make([]writerLedgerRecord, 0, len(ledger.Records))
	changed := false
	for _, record := range ledger.Records {
		if record.ActivatedAt == "" {
			changed = true
			continue
		}
		if record.RetiredAt == "" {
			record.RetiredAt = at
			changed = true
		}
		kept = append(kept, record)
	}
	ledger.Records = kept
	return changed
}
