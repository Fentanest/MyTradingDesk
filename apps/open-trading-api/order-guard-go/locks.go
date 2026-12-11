package orderguard

// D2 (2026-12-11 D526) separates a single order whose broker outcome is
// unknown from damaged sender evidence. A complete, hash-verified
// outcome_unknown record blocks only its (provider, profile, account, market,
// symbol) scope; damaged evidence still halts the whole connection. D1 keeps
// resumption an explicit, generation-guarded operator action: nothing here
// auto-releases a lock.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const accountRefDomain = "mytradingdesk:order-reconcile:account-ref:v1\x00"

// accountScopeKeyFile is the owner-only HMAC key (32 random bytes) for
// account_ref. It is separate from the portfolio HMAC key.
const accountScopeKeyFile = "account-scope.key"

// AccountRefWithKey is the non-secret keyed account scope used in every
// persistent key. A short key yields "" and never falls back to an unkeyed hash.
func AccountRefWithKey(key []byte, provider, profile, account string) string {
	if len(key) < 32 {
		return ""
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(accountRefDomain + provider + "\x00" + profile + "\x00" + account))
	return hex.EncodeToString(m.Sum(nil))[:16]
}

// ScopeKeyWithKey is the wire-stable symbol scope from PLAN.md §3.1.
func ScopeKeyWithKey(key []byte, provider, profile, account, market, symbol string) string {
	return provider + "|" + profile + "|" + AccountRefWithKey(key, provider, profile, account) + "|" + market + "|" + strings.ToUpper(symbol)
}

// LoadOrCreateAccountScopeKey loads the 32-byte owner-only key, creating it
// atomically (O_EXCL, 0600) when absent. Any permission or length anomaly is
// an error.
func LoadOrCreateAccountScopeKey(path string) ([]byte, error) {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := exclusiveFile(path, key); err != nil && !os.IsExist(err) {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	raw, err := privateRead(path, 32)
	if err != nil {
		return nil, err
	}
	if len(raw) != 32 {
		return nil, errors.New("n18_account_scope_key_invalid")
	}
	return raw, nil
}

type SymbolLock struct {
	ScopeKey   string `json:"scope_key"`
	Provider   string `json:"provider"`
	Profile    string `json:"profile"`
	AccountRef string `json:"account_ref"`
	Market     string `json:"market"`
	Symbol     string `json:"symbol"`
	Locked     bool   `json:"locked"`
	Resumable  bool   `json:"resumable"`
	Generation int64  `json:"generation"`
	Reason     string `json:"reason"`
	LockedAt   string `json:"locked_at"`
}

// StoreStatus is the order-guard view of global halt and symbol locks. The
// gateway ledger keeps its own authoritative copy for the read-only desk API.
type StoreStatus struct {
	Halted      bool         `json:"halted"`
	Generation  int64        `json:"generation"`
	SymbolLocks []SymbolLock `json:"symbol_locks"`
}

func locksDir(root string) string { return filepath.Join(root, "locks") }
func lockPath(root, scopeKey string) string {
	return filepath.Join(locksDir(root), Digest([]byte(scopeKey))+".json")
}

// commandScope derives the symbol scope for a sender command. Account is the
// raw broker account identifier and never leaves this package in a public form.
func (s *EvidenceStore) commandScope(c Command) SymbolLock {
	market := string(c.Market)
	return SymbolLock{
		ScopeKey:   ScopeKeyWithKey(s.scopeKey, c.Provider, c.Profile, c.Account, market, c.Symbol),
		Provider:   c.Provider,
		Profile:    c.Profile,
		AccountRef: AccountRefWithKey(s.scopeKey, c.Provider, c.Profile, c.Account),
		Market:     market,
		Symbol:     strings.ToUpper(c.Symbol),
	}
}

func atomicPrivateFile(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := privateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err = tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	return syncDir(dir)
}

func readLockFile(path string) (*SymbolLock, error) {
	raw, err := privateRead(path, MaxCommandBytes)
	if err != nil {
		return nil, err
	}
	var l SymbolLock
	if StrictDecode(raw, &l) != nil || l.ScopeKey == "" || l.Generation <= 0 {
		return nil, errors.New("n18_symbol_lock_invalid")
	}
	return &l, nil
}

func (s *EvidenceStore) loadLocksLocked() {
	entries, err := os.ReadDir(locksDir(s.root))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if l, err := readLockFile(filepath.Join(locksDir(s.root), entry.Name())); err == nil && l.Locked {
			s.locks[l.ScopeKey] = l
			if l.Generation > s.lockGeneration {
				s.lockGeneration = l.Generation
			}
		}
	}
}

// persistLockLocked writes the lock with the current generation. The caller
// holds s.mu.
func (s *EvidenceStore) persistLockLocked(l *SymbolLock) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return atomicPrivateFile(lockPath(s.root, l.ScopeKey), raw)
}

// lockSymbolLocked records a symbol lock but never a global halt. A failure to
// persist the lock is itself evidence damage, so the caller halts instead.
func (s *EvidenceStore) lockSymbolLocked(c Command, reason string) error {
	scope := s.commandScope(c)
	if existing, ok := s.locks[scope.ScopeKey]; ok && existing.Locked {
		return nil
	}
	s.lockGeneration++
	scope.Locked = true
	scope.Resumable = false
	scope.Generation = s.lockGeneration
	scope.Reason = reason
	scope.LockedAt = s.clock.Wall().UTC().Format(time.RFC3339Nano)
	if err := s.persistLockLocked(&scope); err != nil {
		return err
	}
	s.locks[scope.ScopeKey] = &scope
	return nil
}

// LockSymbol exposes the lock action for senders that already persisted a
// complete outcome_unknown record (e.g. the gateway applying a broker result).
func (s *EvidenceStore) LockSymbol(c Command, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.halted {
		return errors.New("n18_supervised_halted")
	}
	return s.lockSymbolLocked(c, reason)
}

func (s *EvidenceStore) symbolLockedLocked(c Command) bool {
	l, ok := s.locks[s.commandScope(c).ScopeKey]
	return ok && l.Locked
}

// SymbolLocked reports whether the given command's symbol scope is locked.
func (s *EvidenceStore) SymbolLocked(c Command) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.symbolLockedLocked(c)
}

// AccountRef returns the keyed account scope for the command ("" when the key
// is unavailable).
func (s *EvidenceStore) AccountRef(c Command) string {
	return AccountRefWithKey(s.scopeKey, c.Provider, c.Profile, c.Account)
}

// Status returns a copy of the halt state and symbol locks.
func (s *EvidenceStore) Status() StoreStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := StoreStatus{Halted: s.halted, Generation: s.haltGeneration}
	for _, l := range s.locks {
		if l.Locked {
			out.SymbolLocks = append(out.SymbolLocks, *l)
		}
	}
	return out
}

// ResumeSymbolLock releases exactly one symbol scope when the caller-supplied
// generation still matches. A newer unknown outcome increments the generation
// and the stale resume is refused (D1).
func (s *EvidenceStore) ResumeSymbolLock(scopeKey string, generation int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.halted {
		return errors.New("n18_supervised_halted")
	}
	l, ok := s.locks[scopeKey]
	if !ok || !l.Locked {
		return errors.New("n18_symbol_lock_absent")
	}
	if generation != l.Generation {
		return errors.New("n18_symbol_lock_generation_mismatch")
	}
	l.Locked = false
	l.Resumable = false
	s.lockGeneration++
	l.Generation = s.lockGeneration
	if err := s.persistLockLocked(l); err != nil {
		return err
	}
	delete(s.locks, scopeKey)
	return nil
}

// ResumeSystemHalt clears the global halt only after every evidence directory
// is either absent of transmission artifacts or a complete, self-consistent
// record. It never deletes evidence or reopens consumed grants and appends a
// recovery audit entry instead.
func (s *EvidenceStore) ResumeSystemHalt(generation int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.halted {
		return errors.New("n18_system_halt_absent")
	}
	if generation != s.haltGeneration {
		return errors.New("n18_system_halt_generation_mismatch")
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "HALTED" {
			continue
		}
		if name == "locks" {
			if raw, err := privateRead(filepath.Join(s.root, "locks", accountScopeKeyFile), 32); err != nil || len(raw) != 32 {
				return errors.New("n18_evidence_integrity_failed")
			}
			continue
		}
		full := filepath.Join(s.root, name)
		if name == "halt.state.json" {
			raw, err := privateRead(full, MaxCommandBytes)
			var state struct {
				Generation int64 `json:"generation"`
			}
			if err != nil || StrictDecode(raw, &state) != nil || state.Generation <= 0 {
				return errors.New("n18_evidence_integrity_failed")
			}
			continue
		}
		if name == "recovery.log.jsonl" {
			if _, err := privateRead(full, MaxResponseBytes); err != nil {
				return errors.New("n18_evidence_integrity_failed")
			}
			continue
		}
		info, err := os.Lstat(full)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("n18_evidence_integrity_failed")
		}
		dir := full
		hasArtifact := false
		for _, name := range []string{"attempt.json", "result.json", "response.private.bin"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				hasArtifact = true
			}
		}
		if !hasArtifact {
			continue
		}
		unknown, valid := resolveEvidence(dir)
		if !valid {
			return errors.New("n18_evidence_integrity_failed")
		}
		// Unknown records stay protected by their symbol scope, not by the
		// connection-wide halt.
		if unknown {
			if err := s.lockFileLocked(dir); err != nil {
				return err
			}
		}
	}
	recovery := map[string]any{"event": "system_halt_resume", "at": s.clock.Wall().UTC().Format(time.RFC3339Nano), "previous_generation": s.haltGeneration}
	raw, _ := json.Marshal(recovery)
	f, err := os.OpenFile(filepath.Join(s.root, "recovery.log.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(raw, '\n')); err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(s.root, "HALTED")); err != nil {
		return err
	}
	if err = syncDir(s.root); err != nil {
		return err
	}
	s.halted = false
	s.haltGeneration++
	return nil
}

func (s *EvidenceStore) lockFileLocked(dir string) error {
	raw, err := privateRead(filepath.Join(dir, "command.private.json"), MaxCommandBytes)
	if err != nil {
		return err
	}
	var c Command
	if StrictDecode(raw, &c) != nil {
		return errors.New("n18_evidence_invalid")
	}
	return s.lockSymbolLocked(c, "주문 결과 미확인")
}

// resolveEvidence proves the six files are internally consistent. It returns
// unknown=true for a complete outcome_unknown record (symbol scope only) and
// valid=false for any damaged or contradictory record (global halt on restart).
func resolveEvidence(dir string) (unknown bool, valid bool) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return false, false
	}
	files := make(map[string][]byte)
	for _, name := range []string{"command.private.json", "request.private.json", "binding.private.json", "attempt.json", "response.private.bin", "result.json"} {
		limit := int64(MaxCommandBytes)
		if name == "response.private.bin" {
			limit = MaxResponseBytes
		}
		raw, err := privateRead(filepath.Join(dir, name), limit)
		if err != nil {
			return false, false
		}
		files[name] = raw
	}
	var c Command
	var marker attemptMarker
	var result Result
	if StrictDecode(files["command.private.json"], &c) != nil || StrictDecode(files["attempt.json"], &marker) != nil || StrictDecode(files["result.json"], &result) != nil {
		return false, false
	}
	if len(c.ID) != 64 || strings.Trim(c.ID, "0123456789abcdef") != "" || c.ID != filepath.Base(dir) || c.IssuerBoot == "" || c.EgressBoot == "" || c.PolicyRevision == "" ||
		marker.ID != c.ID || marker.Digest != c.Digest() || marker.IssuerBoot != c.IssuerBoot || marker.EgressBoot != c.EgressBoot || marker.AttemptAt.IsZero() ||
		result.ID != c.ID || result.RequestSHA != c.BodyDigest || result.ResponseSHA != Digest(files["response.private.bin"]) ||
		VerifyWire(c, files["request.private.json"], files["binding.private.json"]) != nil {
		return false, false
	}
	if result.Outcome == "not_sent" {
		completed, e := time.Parse(time.RFC3339Nano, result.CompletedAt)
		if e != nil || marker.Phase != "pre_send" || result.Phase != "pre_send_rejected" || result.Sent || result.SentAt != "" || result.Status != 0 ||
			(result.Code != "order_session_ended" && result.Code != "order_input_expired") || completed.Before(marker.AttemptAt) ||
			c.ExecutionWindow == nil || c.ExecutionWindow.ExpiredDenial(completed) == nil || c.ExecutionWindow.ExpiredDenial(completed).Code != result.Code || len(files["response.private.bin"]) != 0 {
			return false, false
		}
		return false, true
	}
	sent, e1 := time.Parse(time.RFC3339Nano, result.SentAt)
	completed, e2 := time.Parse(time.RFC3339Nano, result.CompletedAt)
	if e1 != nil || e2 != nil || !result.Sent || sent.Before(marker.AttemptAt) || completed.Before(sent) || !sent.Before(c.ExpiresAt) || c.ExpiresAt.Sub(marker.AttemptAt) > 60*time.Second {
		return false, false
	}
	switch result.Outcome {
	case "outcome_unknown":
		if result.Status < 0 || result.Status > 599 {
			return false, false
		}
		if result.Decision != nil && result.Decision.Outcome != ResponseUnknown {
			// An old record claiming unknown but carrying a terminal decision is
			// contradictory; do not turn it into a symbol-only lock.
			decision := ClassifyOrderResponse(c.Provider, c.Path, c.TR, result.Status, files["response.private.bin"], true)
			if decision.Outcome != ResponseUnknown {
				return false, false
			}
		}
		return true, true
	case "observed", "rejected":
		if result.Status < 100 || result.Status > 599 {
			return false, false
		}
		decision := ClassifyOrderResponse(c.Provider, c.Path, c.TR, result.Status, files["response.private.bin"], true)
		if decision.Outcome == ResponseUnknown || (result.Outcome == "rejected" && decision.Outcome != ResponseRejected) {
			return false, false
		}
		if result.Decision != nil {
			saved, _ := json.Marshal(result.Decision)
			expected, _ := json.Marshal(decision)
			if string(saved) != string(expected) {
				return false, false
			}
		}
		return false, true
	}
	return false, false
}
