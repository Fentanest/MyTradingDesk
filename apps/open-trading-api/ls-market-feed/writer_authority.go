package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

// N17 writer authority is deliberately split across two stores:
//
//   - authority-ledger.json is the durable allocator. Its namespace and counter
//     are fsync'd before a token can be shown to Redis.
//   - Redis contains only the currently active token for each physical sink.
//     Losing Redis never makes the durable ledger itself an active authority.
//
// One process holds authority.lock for its whole lifetime. The lock inode is
// never renamed; only the adjacent ledger is replaced atomically. Shutdown
// drains every in-flight transition and closes Redis before releasing the lock.
// After a new process acquires that lock, it removes active tokens from the same
// namespace and atomically installs a fresh Redis incarnation fence: those
// tokens can only belong to the dead incarnation. Foreign namespaces are
// retained so activation still fails closed on a conflict. Every later Redis
// authority mutation must match both that incarnation and its durable token.
const (
	writerAuthoritySchema           = 2
	writerAuthorityLedgerName       = "authority-ledger.json"
	writerAuthorityLockName         = "authority.lock"
	writerAuthorityMaxLedgerSize    = 64 << 20
	writerAuthorityMaxRecords       = 65_536
	writerAuthorityMaxBatch         = 4_096
	writerAuthorityRedisRoot        = "md:writer-authority:root"
	writerAuthorityRedisActive      = "md:writer-authority:active"
	writerAuthorityRedisIncarnation = "md:writer-authority:incarnation"
	writerAuthorityActivateTimeout  = 5 * time.Second
)

var (
	errWriterAuthorityUnavailable = errors.New("writer authority unavailable")
	errWriterRetired              = errors.New("writer authority token retired")
	errWriterCommitUnknown        = errors.New("writer authority commit outcome unknown")
)

type WriterCommitOutcome string

const (
	WriterAccepted             WriterCommitOutcome = "accepted"
	WriterRejectedRetired      WriterCommitOutcome = "rejected_retired"
	WriterAuthorityUnavailable WriterCommitOutcome = "authority_unavailable"
	WriterCommitUnknown        WriterCommitOutcome = "commit_unknown"
)

// WriterSink records the provenance of one physical output. Listing
// exchange and feed axis are kept separate: a unified KRX/NXT feed can carry a
// KOSPI listing, while a US GSC registration carries its actual listing venue.
type WriterSink struct {
	Provider        string `json:"provider"`
	Market          string `json:"market"`
	ListingExchange string `json:"listing_exchange"`
	Symbol          string `json:"symbol"`
	FeedAxis        string `json:"feed_axis"`
	TR              string `json:"tr"`
	Channel         string `json:"channel"`
}

func (s WriterSink) valid() bool {
	return s.Provider != "" && s.Market != "" && s.ListingExchange != "" &&
		s.Symbol != "" && s.FeedAxis != "" && s.TR != "" && s.Channel != ""
}

func (s WriterSink) coordinate() marketdata.RealtimeCoordinate {
	return marketdata.RealtimeCoordinate{Market: s.Market, ListingExchange: s.ListingExchange, Symbol: s.Symbol, FeedAxis: s.FeedAxis}
}

func (s WriterSink) key() string {
	id, _ := s.coordinate().Identity()
	return id + ":" + s.Channel
}

type WriterReceipt struct {
	Namespace string     `json:"namespace"`
	Counter   uint64     `json:"counter"`
	Token     string     `json:"token"`
	Sink      WriterSink `json:"sink"`
	OwnerID   string     `json:"owner_id"`
}

func (r WriterReceipt) valid() bool {
	return r.Namespace != "" && r.Counter > 0 && r.Token != "" && r.Sink.valid() && r.OwnerID != ""
}

func (r WriterReceipt) same(other WriterReceipt) bool {
	return r.Token != "" && r.Token == other.Token && r.Sink.key() == other.Sink.key()
}

type writerLedgerRecord struct {
	Counter              uint64     `json:"counter"`
	Token                string     `json:"token"`
	Sink                 WriterSink `json:"sink"`
	OwnerID              string     `json:"owner_id"`
	AuthorityEpochID     string     `json:"authority_epoch_id"`
	AllocatedAt          string     `json:"allocated_at"`
	ActivatedAt          string     `json:"activated_at,omitempty"`
	RetiredAt            string     `json:"retired_at,omitempty"`
	Bound                bool       `json:"bound"`
	ProcessBootID        string     `json:"process_boot_id,omitempty"`
	ShardID              int        `json:"shard_id,omitempty"`
	SocketGeneration     uint64     `json:"socket_generation,omitempty"`
	RegistrationRevision uint64     `json:"registration_revision,omitempty"`
}

type writerEpochRecord struct {
	EpochID         string  `json:"epoch_id"`
	PreviousEpochID *string `json:"previous_epoch_id"`
	StartedAt       string  `json:"started_at"`
}

type writerLedger struct {
	SchemaVersion    int                  `json:"schema_version"`
	Namespace        string               `json:"namespace"`
	Counter          uint64               `json:"counter"`
	RedisSeen        bool                 `json:"redis_seen"`
	AuthorityEpochID string               `json:"authority_epoch_id"`
	PreviousEpochID  *string              `json:"previous_epoch_id"`
	EpochHistory     []writerEpochRecord  `json:"epoch_history"`
	Records          []writerLedgerRecord `json:"records"`
	migrated         bool                 `json:"-"`
}

type WriterAuthorityConfig struct {
	Dir              string
	ExpectedUID      int
	ExpectedGID      int
	ReceiptDir       string
	ProducerRevision string
	ContractSHA256   string
}

type WriterAuthority struct {
	cfg WriterAuthorityConfig
	// rdb is a dedicated no-retry client whose context deadlines reach socket
	// I/O. A read timeout after a mutating Lua script may mean Redis committed
	// but the reply was lost; transparently replaying that command can duplicate
	// Pub/Sub delivery.
	rdb      *redis.Client
	lockFile *os.File
	// readiness serializes the epoch+incarnation confirmation as one check. It
	// deliberately does not block an already-ready shard's transition RLock.
	readiness  sync.Mutex
	transition sync.RWMutex
	ledger     writerLedger
	// journal holds ledger mutations since the last snapshot (writer_journal.go).
	journal                *os.File
	journalBytes           int64
	incarnation            string
	publicationMu          sync.Mutex
	publicationRevision    uint64
	publicationStateWriter func(string, uint64) error
	publisher              *n17ReceiptPublisher
	ready                  atomic.Bool
	closed                 atomic.Bool
}

func newWriterAuthorityRedisClient(rdb *redis.Client) *redis.Client {
	options := *rdb.Options()
	options.MaxRetries = -1
	options.ContextTimeoutEnabled = true
	return redis.NewClient(&options)
}

func newAuthorityNamespace() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func newAuthorityUUID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}

func authorityFileOwner(path string) (uid, gid int, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("%s: owner metadata unavailable", path)
	}
	return int(stat.Uid), int(stat.Gid), nil
}

func validateAuthorityOwner(path string, cfg WriterAuthorityConfig) error {
	if os.Geteuid() != cfg.ExpectedUID || os.Getegid() != cfg.ExpectedGID {
		return fmt.Errorf("authority process owner is %d:%d; expected %d:%d", os.Geteuid(), os.Getegid(), cfg.ExpectedUID, cfg.ExpectedGID)
	}
	uid, gid, err := authorityFileOwner(path)
	if err != nil {
		return err
	}
	if uid != cfg.ExpectedUID || gid != cfg.ExpectedGID {
		return fmt.Errorf("authority path %s owner is %d:%d; expected %d:%d", path, uid, gid, cfg.ExpectedUID, cfg.ExpectedGID)
	}
	return nil
}

// InitializeWriterAuthority is the only path allowed to create the authority
// directory, stable lock inode, and first ledger. Normal service startup opens
// all three without O_CREATE and fails closed when any part is absent.
func InitializeWriterAuthority(cfg WriterAuthorityConfig) error {
	if strings.TrimSpace(cfg.Dir) == "" {
		return errors.New("authority directory is empty")
	}
	if os.Geteuid() != cfg.ExpectedUID || os.Getegid() != cfg.ExpectedGID {
		return fmt.Errorf("authority init must run as %d:%d (running %d:%d)", cfg.ExpectedUID, cfg.ExpectedGID, os.Geteuid(), os.Getegid())
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	if err := validateAuthorityOwner(cfg.Dir, cfg); err != nil {
		return err
	}
	lockPath := filepath.Join(cfg.Dir, writerAuthorityLockName)
	lock, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		lock, err = os.OpenFile(lockPath, os.O_RDWR, 0)
		if err != nil {
			return err
		}
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("authority lock is held: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if err := validateAuthorityOwner(lockPath, cfg); err != nil {
		return err
	}
	ledgerPath := filepath.Join(cfg.Dir, writerAuthorityLedgerName)
	if _, err := os.Stat(ledgerPath); err == nil {
		return fmt.Errorf("authority ledger already exists: %s", ledgerPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	namespace, err := newAuthorityNamespace()
	if err != nil {
		return err
	}
	epochID, err := newAuthorityUUID()
	if err != nil {
		return err
	}
	startedAt := time.Now().UTC().Format(time.RFC3339Nano)
	a := &WriterAuthority{cfg: cfg, ledger: writerLedger{
		SchemaVersion: writerAuthoritySchema, Namespace: namespace, AuthorityEpochID: epochID,
		EpochHistory: []writerEpochRecord{{EpochID: epochID, StartedAt: startedAt}},
	}}
	if err := a.persistLedger(); err != nil {
		return err
	}
	return initializeWriterPublicationState(cfg.Dir)
}

func readWriterLedger(path string) (writerLedger, error) {
	info, err := os.Stat(path)
	if err != nil {
		return writerLedger{}, err
	}
	if info.Size() <= 0 || info.Size() > writerAuthorityMaxLedgerSize {
		return writerLedger{}, fmt.Errorf("authority ledger size %d is invalid", info.Size())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return writerLedger{}, err
	}
	var ledger writerLedger
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return writerLedger{}, fmt.Errorf("authority ledger corrupt: %w", err)
	}
	if ledger.SchemaVersion != 1 && ledger.SchemaVersion != writerAuthoritySchema {
		return writerLedger{}, errors.New("authority ledger contract invalid")
	}
	if ledger.Namespace == "" || len(ledger.Records) > writerAuthorityMaxRecords {
		return writerLedger{}, errors.New("authority ledger contract invalid")
	}
	if ledger.SchemaVersion == 1 {
		epochID, createErr := newAuthorityUUID()
		if createErr != nil {
			return writerLedger{}, createErr
		}
		startedAt := time.Now().UTC().Format(time.RFC3339Nano)
		ledger.SchemaVersion = writerAuthoritySchema
		ledger.AuthorityEpochID = epochID
		ledger.EpochHistory = []writerEpochRecord{{EpochID: epochID, StartedAt: startedAt}}
		ledger.migrated = true
		for index := range ledger.Records {
			ownerID, createErr := newAuthorityUUID()
			if createErr != nil {
				return writerLedger{}, createErr
			}
			ledger.Records[index].OwnerID = ownerID
			ledger.Records[index].AuthorityEpochID = epochID
		}
	}
	if ledger.AuthorityEpochID == "" || len(ledger.EpochHistory) == 0 || len(ledger.EpochHistory) > 8 {
		return writerLedger{}, errors.New("authority ledger epoch contract invalid")
	}
	if err := validateWriterLedgerRecords(ledger); err != nil {
		return writerLedger{}, err
	}
	return ledger, nil
}

func validateWriterLedgerRecords(ledger writerLedger) error {
	if len(ledger.Records) > writerAuthorityMaxRecords {
		return errors.New("authority ledger contract invalid")
	}
	var previous uint64
	for _, record := range ledger.Records {
		if record.Counter <= previous || record.Counter > ledger.Counter || record.Token == "" || !record.Sink.valid() ||
			record.OwnerID == "" || record.AuthorityEpochID == "" {
			return errors.New("authority ledger record invalid")
		}
		previous = record.Counter
	}
	return nil
}

func OpenWriterAuthority(ctx context.Context, cfg WriterAuthorityConfig, rdb *redis.Client) (*WriterAuthority, error) {
	if rdb == nil {
		return nil, errors.New("authority redis client is nil")
	}
	if err := validateAuthorityOwner(cfg.Dir, cfg); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(cfg.Dir, writerAuthorityLockName)
	if err := validateAuthorityOwner(lockPath, cfg); err != nil {
		return nil, err
	}
	lockFile, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lockFile.Close()
		return nil, fmt.Errorf("authority lock is held: %w", err)
	}
	ledgerPath := filepath.Join(cfg.Dir, writerAuthorityLedgerName)
	if err := validateAuthorityOwner(ledgerPath, cfg); err != nil {
		syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		lockFile.Close()
		return nil, err
	}
	ledger, err := readWriterLedger(ledgerPath)
	if err != nil {
		syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		lockFile.Close()
		return nil, err
	}
	journalPath := filepath.Join(cfg.Dir, writerAuthorityJournalName)
	if _, statErr := os.Stat(journalPath); statErr == nil {
		if err := validateAuthorityOwner(journalPath, cfg); err != nil {
			syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			lockFile.Close()
			return nil, err
		}
	}
	replayed, err := replayWriterJournal(&ledger, journalPath)
	if err == nil {
		err = validateWriterLedgerRecords(ledger)
	}
	swept := false
	if err == nil {
		swept = sweepPreviousProcessRecords(&ledger, time.Now().UTC())
	}
	if err != nil {
		syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		lockFile.Close()
		return nil, err
	}
	incarnation, err := newAuthorityNamespace()
	if err != nil {
		syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		lockFile.Close()
		return nil, fmt.Errorf("create authority incarnation: %w", err)
	}
	a := &WriterAuthority{
		cfg: cfg, rdb: newWriterAuthorityRedisClient(rdb), lockFile: lockFile, ledger: ledger,
		incarnation: incarnation,
	}
	if ledger.migrated || replayed || swept {
		// Start every run from one snapshot and an empty journal.
		a.ledger.migrated = false
		if err := a.persistLedger(); err != nil {
			syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			lockFile.Close()
			return nil, fmt.Errorf("migrate authority ledger: %w", err)
		}
	}
	publicationRevision, err := openWriterPublicationState(cfg.Dir)
	if err != nil {
		syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		lockFile.Close()
		return nil, err
	}
	a.publicationRevision = publicationRevision
	if err := a.ensureRedisEpoch(ctx); err != nil {
		a.Close()
		return nil, err
	}
	previousIncarnation, err := a.readRedisIncarnation(ctx)
	if err != nil {
		a.Close()
		return nil, err
	}
	if err := a.recoverStaleNamespaceTokens(ctx, previousIncarnation); err != nil {
		a.Close()
		return nil, err
	}
	if err := a.installRedisIncarnation(ctx, previousIncarnation); err != nil {
		a.Close()
		return nil, err
	}
	a.ready.Store(true)
	if err := a.openReceiptPublisher(); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *WriterAuthority) ledgerPath() string {
	return filepath.Join(a.cfg.Dir, writerAuthorityLedgerName)
}

func (a *WriterAuthority) persistLedger() error {
	if len(a.ledger.Records) > writerAuthorityMaxRecords {
		return errors.New("authority ledger record cap reached")
	}
	raw, err := json.MarshalIndent(a.ledger, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if len(raw) > writerAuthorityMaxLedgerSize {
		return errors.New("authority ledger byte cap reached")
	}
	tmp, err := os.OpenFile(a.ledgerPath()+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		tmp.Close()
		if !ok {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), a.ledgerPath()); err != nil {
		return err
	}
	// The snapshot holds every journaled mutation; replay is idempotent if a
	// crash leaves the journal behind.
	if err := a.removeJournal(); err != nil {
		return err
	}
	dir, err := os.Open(a.cfg.Dir)
	if err != nil {
		return err
	}
	err = dir.Sync()
	closeErr := dir.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	ok = true
	return nil
}

var activateWriterEpochScript = redis.NewScript(`
local rootType = redis.call('TYPE', KEYS[1]).ok
if rootType ~= 'none' and rootType ~= 'string' then return {'wrongtype', ''} end
local current = redis.call('GET', KEYS[1])
if current and current ~= ARGV[1] then return {'conflict', current} end
if not current then redis.call('SET', KEYS[1], ARGV[1]) end
return {'ok', redis.call('GET', KEYS[1])}
`)

func parseAuthorityPair(raw any) (string, string, bool) {
	values, ok := raw.([]any)
	if !ok || len(values) != 2 {
		return "", "", false
	}
	first, ok1 := values[0].(string)
	second, ok2 := values[1].(string)
	return first, second, ok1 && ok2
}

func (a *WriterAuthority) rotateEpochLocked() error {
	namespace, err := newAuthorityNamespace()
	if err != nil {
		return err
	}
	epochID, err := newAuthorityUUID()
	if err != nil {
		return err
	}
	previous := a.ledger
	previousEpochID := a.ledger.AuthorityEpochID
	a.ledger.Namespace = namespace
	a.ledger.RedisSeen = false
	a.ledger.AuthorityEpochID = epochID
	a.ledger.PreviousEpochID = &previousEpochID
	a.ledger.EpochHistory = append(a.ledger.EpochHistory, writerEpochRecord{
		EpochID: epochID, PreviousEpochID: &previousEpochID, StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if excess := len(a.ledger.EpochHistory) - 8; excess > 0 {
		a.ledger.EpochHistory = append([]writerEpochRecord(nil), a.ledger.EpochHistory[excess:]...)
	}
	a.ledger.Records = nil
	if err := a.persistLedger(); err != nil {
		a.ledger = previous
		return err
	}
	if a.publisher != nil {
		a.publisher.syncLedger(a.ledger)
	}
	return nil
}

// ensureRedisEpoch makes a first activation explicit. If Redis lost a namespace
// that had previously been observed, a brand-new durable namespace is written
// before Redis is touched; old tokens can therefore never be re-installed.
func (a *WriterAuthority) ensureRedisEpoch(ctx context.Context) error {
	a.transition.Lock()
	defer a.transition.Unlock()
	if a.closed.Load() {
		a.ready.Store(false)
		return errWriterAuthorityUnavailable
	}
	rootType, err := a.rdb.Type(ctx, writerAuthorityRedisRoot).Result()
	if err != nil {
		a.ready.Store(false)
		return err
	}
	if rootType != "none" && rootType != "string" {
		a.ready.Store(false)
		return fmt.Errorf("authority root WRONGTYPE: %s", rootType)
	}
	current, err := a.rdb.Get(ctx, writerAuthorityRedisRoot).Result()
	if err == redis.Nil {
		current = ""
	} else if err != nil {
		a.ready.Store(false)
		return err
	}
	if current == "" && a.ledger.RedisSeen {
		if err := a.rotateEpochLocked(); err != nil {
			a.ready.Store(false)
			return err
		}
	}
	result, err := activateWriterEpochScript.Run(ctx, a.rdb, []string{writerAuthorityRedisRoot}, a.ledger.Namespace).Result()
	if err != nil {
		a.ready.Store(false)
		return err
	}
	status, readback, ok := parseAuthorityPair(result)
	if !ok || status != "ok" || readback != a.ledger.Namespace {
		a.ready.Store(false)
		return fmt.Errorf("authority epoch activation failed: status=%q readback=%q", status, readback)
	}
	if !a.ledger.RedisSeen {
		a.ledger.RedisSeen = true
		if err := a.persistLedger(); err != nil {
			a.ready.Store(false)
			return err
		}
	}
	return nil
}

var recoverStaleWriterTokensScript = redis.NewScript(`
local rootType = redis.call('TYPE', KEYS[1]).ok
local activeType = redis.call('TYPE', KEYS[2]).ok
local incarnationType = redis.call('TYPE', KEYS[3]).ok
if rootType ~= 'string' then return {'authority_unavailable', rootType} end
if activeType ~= 'none' and activeType ~= 'hash' then return {'authority_unavailable', activeType} end
if incarnationType ~= 'none' and incarnationType ~= 'string' then return {'authority_unavailable', incarnationType} end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return {'authority_unavailable', 'epoch'} end
local currentIncarnation = redis.call('GET', KEYS[3])
if (currentIncarnation or '') ~= ARGV[2] then return {'rejected_retired', 'incarnation'} end
if activeType == 'none' then return {'accepted', '0'} end
local prefix = ARGV[1] .. ':'
local entries = redis.call('HGETALL', KEYS[2])
local deleted = 0
for index = 2, #entries, 2 do
  if string.sub(entries[index], 1, string.len(prefix)) == prefix then
    deleted = deleted + redis.call('HDEL', KEYS[2], entries[index - 1])
  end
end
return {'accepted', tostring(deleted)}
`)

var installWriterIncarnationScript = redis.NewScript(`
local rootType = redis.call('TYPE', KEYS[1]).ok
local activeType = redis.call('TYPE', KEYS[2]).ok
local incarnationType = redis.call('TYPE', KEYS[3]).ok
if rootType ~= 'string' then return {'authority_unavailable', rootType} end
if activeType ~= 'none' and activeType ~= 'hash' then return {'authority_unavailable', activeType} end
if incarnationType ~= 'none' and incarnationType ~= 'string' then return {'authority_unavailable', incarnationType} end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return {'authority_unavailable', 'epoch'} end
local currentIncarnation = redis.call('GET', KEYS[3])
if (currentIncarnation or '') ~= ARGV[2] then return {'rejected_retired', 'incarnation'} end
if activeType == 'hash' then
  local prefix = ARGV[1] .. ':'
  local entries = redis.call('HGETALL', KEYS[2])
  for index = 2, #entries, 2 do
    if string.sub(entries[index], 1, string.len(prefix)) == prefix then
      redis.call('HDEL', KEYS[2], entries[index - 1])
    end
  end
end
redis.call('SET', KEYS[3], ARGV[3])
return {'accepted', ARGV[3]}
`)

func (a *WriterAuthority) readRedisIncarnation(ctx context.Context) (string, error) {
	keyType, err := a.rdb.Type(ctx, writerAuthorityRedisIncarnation).Result()
	if err != nil {
		a.ready.Store(false)
		return "", fmt.Errorf("read authority incarnation type: %w", err)
	}
	if keyType == "none" {
		return "", nil
	}
	if keyType != "string" {
		a.ready.Store(false)
		return "", fmt.Errorf("authority incarnation WRONGTYPE: %s", keyType)
	}
	incarnation, err := a.rdb.Get(ctx, writerAuthorityRedisIncarnation).Result()
	if err != nil {
		a.ready.Store(false)
		return "", fmt.Errorf("read authority incarnation: %w", err)
	}
	if incarnation == "" {
		a.ready.Store(false)
		return "", errors.New("authority incarnation is empty")
	}
	return incarnation, nil
}

// recoverStaleNamespaceTokens is called only while opening a newly locked
// process. The stable ledger lock proves that no live process can still own a
// token issued from this namespace, so removing only that prefix is safe.
func (a *WriterAuthority) recoverStaleNamespaceTokens(ctx context.Context, expectedIncarnation string) error {
	result, err := recoverStaleWriterTokensScript.Run(ctx, a.rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		a.ledger.Namespace, expectedIncarnation).Result()
	if err != nil {
		a.ready.Store(false)
		return fmt.Errorf("recover stale authority tokens: %w", err)
	}
	status, _, ok := parseAuthorityPair(result)
	if !ok || status != string(WriterAccepted) {
		a.ready.Store(false)
		return fmt.Errorf("recover stale authority tokens failed: status=%q", status)
	}
	return nil
}

// installRedisIncarnation repeats the same-namespace cleanup while atomically
// replacing the predecessor fence. The repeat closes the interval in which a
// command already queued by the predecessor could arrive after the first
// recovery but before this process publishes its incarnation.
func (a *WriterAuthority) installRedisIncarnation(ctx context.Context, expectedIncarnation string) error {
	result, err := installWriterIncarnationScript.Run(ctx, a.rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		a.ledger.Namespace, expectedIncarnation, a.incarnation).Result()
	if err != nil {
		a.ready.Store(false)
		return fmt.Errorf("install authority incarnation: %w", err)
	}
	status, readback, ok := parseAuthorityPair(result)
	if !ok || status != string(WriterAccepted) || readback != a.incarnation {
		a.ready.Store(false)
		return fmt.Errorf("install authority incarnation failed: status=%q readback=%q", status, readback)
	}
	return nil
}

func (a *WriterAuthority) verifyRedisIncarnation(ctx context.Context) error {
	incarnation, err := a.readRedisIncarnation(ctx)
	if err != nil {
		return err
	}
	if incarnation != a.incarnation {
		a.ready.Store(false)
		return errWriterAuthorityUnavailable
	}
	a.ready.Store(true)
	return nil
}

func (a *WriterAuthority) Ready() bool {
	return a != nil && a.ready.Load() && !a.closed.Load()
}

func (a *WriterAuthority) EnsureReady(ctx context.Context) error {
	if a == nil {
		return errWriterAuthorityUnavailable
	}
	a.readiness.Lock()
	defer a.readiness.Unlock()
	if err := a.ensureRedisEpoch(ctx); err != nil {
		return err
	}
	return a.verifyRedisIncarnation(ctx)
}

func (a *WriterAuthority) Namespace() string {
	if a == nil {
		return ""
	}
	a.transition.RLock()
	defer a.transition.RUnlock()
	return a.ledger.Namespace
}

// AllocateBatch consumes counters and fsyncs the entire allocation before any
// caller can send its corresponding LS registration. Skipped counters are safe;
// reuse after an ambiguous fsync/activation result is forbidden.
func (a *WriterAuthority) AllocateBatch(sinks []WriterSink) ([]WriterReceipt, error) {
	if a == nil || len(sinks) == 0 {
		return nil, errWriterAuthorityUnavailable
	}
	a.transition.Lock()
	defer a.transition.Unlock()
	if !a.Ready() {
		return nil, errWriterAuthorityUnavailable
	}
	if len(sinks) > writerAuthorityMaxBatch {
		return nil, errors.New("authority allocation batch cap reached")
	}
	previous := a.ledger
	receipts := make([]WriterReceipt, 0, len(sinks))
	for _, sink := range sinks {
		if !sink.valid() {
			a.ledger = previous
			return nil, fmt.Errorf("invalid authority sink: %+v", sink)
		}
		a.ledger.Counter++
		token := a.ledger.Namespace + ":" + strconv.FormatUint(a.ledger.Counter, 10)
		ownerID, err := newAuthorityUUID()
		if err != nil {
			a.ledger = previous
			return nil, fmt.Errorf("create authority owner id: %w", err)
		}
		receipt := WriterReceipt{
			Namespace: a.ledger.Namespace, Counter: a.ledger.Counter, Token: token, Sink: sink, OwnerID: ownerID,
		}
		receipts = append(receipts, receipt)
		a.ledger.Records = append(a.ledger.Records, writerLedgerRecord{
			Counter: a.ledger.Counter, Token: token, Sink: sink, OwnerID: ownerID,
			AuthorityEpochID: a.ledger.AuthorityEpochID, AllocatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		})
	}
	allocated := append([]writerLedgerRecord(nil), a.ledger.Records[len(a.ledger.Records)-len(receipts):]...)
	cutoff := time.Now().UTC().Add(-writerReceiptOwnerRetention)
	kept := make([]writerLedgerRecord, 0, len(a.ledger.Records))
	var expired []string
	for _, record := range a.ledger.Records {
		if record.RetiredAt != "" {
			retiredAt, parseErr := time.Parse(time.RFC3339Nano, record.RetiredAt)
			if parseErr == nil && retiredAt.Before(cutoff) {
				expired = append(expired, record.Token)
				continue
			}
		}
		kept = append(kept, record)
	}
	a.ledger.Records = kept
	if len(a.ledger.Records) > writerAuthorityMaxRecords {
		a.ledger = previous
		return nil, errors.New("authority ledger 26h owner retention cap reached")
	}
	if err := a.persistJournal(writerJournalEntry{Op: "allocate", Counter: a.ledger.Counter, Records: allocated, Drop: expired}); err != nil {
		a.ledger = previous
		a.ready.Store(false)
		return nil, fmt.Errorf("persist authority allocation: %w", err)
	}
	for _, receipt := range receipts {
		a.recordOwnerAllocation(receipt)
	}
	return receipts, nil
}

type writerGeneration struct {
	authority *WriterAuthority
	mu        sync.RWMutex
	receipts  map[Sub]WriterReceipt
	active    map[string]bool
}

type writerOwnerBinding struct {
	ProcessBootID        string
	ShardID              int
	SocketGeneration     uint64
	RegistrationRevision uint64
}

func writerSinkFor(symbol Symbol, sub Sub, mode string) WriterSink {
	market := "kr"
	axis := registrationAxis(sub.TrCd, symbol.Market)
	if isOverseasMarket(symbol.Market) {
		market = "us"
		axis = symbol.Market
	}
	provider := providerLS
	if isKISTR(sub.TrCd) {
		provider = providerKIS
	}
	channel := "trade"
	if quoteTRs[sub.TrCd] {
		channel = "orderbook"
	}
	return WriterSink{
		Provider: provider, Market: market, ListingExchange: symbol.Market,
		Symbol: symbol.Shcode, FeedAxis: axis, TR: sub.TrCd, Channel: channel,
	}
}

func newWriterGeneration(ctx context.Context, authority *WriterAuthority, shard *Shard) (*writerGeneration, error) {
	if authority == nil {
		return nil, nil
	}
	if err := authority.EnsureReady(ctx); err != nil {
		return nil, err
	}
	generation := &writerGeneration{
		authority: authority, receipts: make(map[Sub]WriterReceipt), active: make(map[string]bool),
	}
	type pending struct {
		sub  Sub
		sink WriterSink
	}
	items := make([]pending, 0)
	if shard.handoffs != nil {
		shard.symbolsMu.RLock()
		for _, reg := range shard.planned {
			if writerTR(reg.Sub.TrCd) {
				items = append(items, pending{sub: reg.Sub, sink: writerSinkFor(reg.Symbol, reg.Sub, shard.mode)})
			}
		}
		shard.symbolsMu.RUnlock()
	} else {
		for _, sub := range shard.registrations() {
			if !writerTR(sub.TrCd) {
				continue
			}
			symbols := shard.symbolsForRegistration(sub)
			if len(symbols) != 1 {
				return nil, fmt.Errorf("registration identity is ambiguous: tr=%s key=%q candidates=%d", sub.TrCd, sub.TrKey, len(symbols))
			}
			items = append(items, pending{sub: sub, sink: writerSinkFor(symbols[0], sub, shard.mode)})
		}
	}
	sinks := make([]WriterSink, len(items))
	for i := range items {
		sinks[i] = items[i].sink
	}
	if len(sinks) == 0 {
		return generation, nil
	}
	receipts, err := authority.AllocateBatch(sinks)
	if err != nil {
		return nil, err
	}
	for i := range items {
		generation.receipts[items[i].sub] = receipts[i]
	}
	return generation, nil
}

func (g *writerGeneration) ensureRegistration(shard *Shard, sub Sub, symbols ...Symbol) (WriterReceipt, error) {
	if g == nil || !writerTR(sub.TrCd) {
		return WriterReceipt{}, nil
	}
	g.mu.RLock()
	receipt, ok := g.receipts[sub]
	g.mu.RUnlock()
	if ok {
		return receipt, nil
	}
	if len(symbols) == 0 {
		symbols = shard.symbolsForRegistration(sub)
	}
	if len(symbols) != 1 {
		return WriterReceipt{}, fmt.Errorf("trade registration identity is ambiguous: tr=%s key=%q candidates=%d", sub.TrCd, sub.TrKey, len(symbols))
	}
	receipts, err := g.authority.AllocateBatch([]WriterSink{writerSinkFor(symbols[0], sub, shard.mode)})
	if err != nil {
		return WriterReceipt{}, err
	}
	g.mu.Lock()
	if existing, exists := g.receipts[sub]; exists {
		receipt = existing
	} else {
		receipt = receipts[0]
		g.receipts[sub] = receipt
	}
	g.mu.Unlock()
	if !receipt.same(receipts[0]) {
		g.authority.InvalidateOwner(receipts[0])
	}
	return receipt, nil
}

func (g *writerGeneration) bindRegistration(sub Sub, binding writerOwnerBinding) error {
	if g == nil || !writerTR(sub.TrCd) {
		return nil
	}
	g.mu.RLock()
	receipt, ok := g.receipts[sub]
	g.mu.RUnlock()
	if !ok {
		return errors.New("authority receipt not found for registration binding")
	}
	return g.authority.BindOwner(receipt, binding)
}

func (g *writerGeneration) find(trCd, trKey, symbol string, activeOnly bool) (WriterReceipt, bool) {
	if g == nil {
		return WriterReceipt{}, false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.findLocked(trCd, trKey, symbol, activeOnly)
}

func (g *writerGeneration) findLocked(trCd, trKey, symbol string, activeOnly bool) (WriterReceipt, bool) {
	var found WriterReceipt
	for sub, receipt := range g.receipts {
		if sub.TrCd != trCd {
			continue
		}
		keyMatches := trKey != "" && strings.TrimSpace(sub.TrKey) == strings.TrimSpace(trKey)
		symbolMatches := symbol != "" && receipt.Sink.Symbol == symbol
		if (trKey != "" && !keyMatches) || (symbol != "" && !symbolMatches) || (trKey == "" && symbol == "") {
			continue
		}
		if activeOnly && !g.active[receipt.Token] {
			continue
		}
		if found.valid() && !found.same(receipt) {
			return WriterReceipt{}, false
		}
		found = receipt
	}
	return found, found.valid()
}

func (g *writerGeneration) activate(ctx context.Context, trCd, trKey, symbol string) (WriterReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	receipt, ok := g.findLocked(trCd, trKey, symbol, false)
	if !ok {
		return WriterReceipt{}, errors.New("authority receipt not found for ACK")
	}
	if err := g.authority.Activate(ctx, receipt); err != nil {
		return WriterReceipt{}, err
	}
	g.active[receipt.Token] = true
	return receipt, nil
}

// retireRegistration closes the receipt of one released trade registration
// while the socket keeps running: an active receipt is retired in Redis (and its
// symbol's capture marked as a gap), a never-activated one is invalidated. The
// receipt leaves this generation, so a late frame cannot find or re-activate it.
func (g *writerGeneration) retireRegistration(ctx context.Context, bus *RedisBus, sub Sub, gapAt time.Time) bool {
	if g == nil || !writerTR(sub.TrCd) {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	receipt, ok := g.receipts[sub]
	if !ok {
		return true
	}
	if g.active[receipt.Token] {
		if !g.retireOwner(ctx, bus, receipt) {
			return false
		}
	} else {
		g.authority.InvalidateOwner(receipt)
	}
	delete(g.receipts, sub)
	delete(g.active, receipt.Token)
	return true
}

func (g *writerGeneration) retireAll(ctx context.Context, bus *RedisBus, gapAt time.Time) bool {
	g.mu.RLock()
	subs := make([]Sub, 0, len(g.receipts))
	for sub := range g.receipts {
		subs = append(subs, sub)
	}
	g.mu.RUnlock()
	ok := true
	for _, sub := range subs {
		if !g.retireRegistration(ctx, bus, sub, gapAt) {
			ok = false
		}
	}
	return ok
}

func (g *writerGeneration) retireOwner(ctx context.Context, bus *RedisBus, receipt WriterReceipt) bool {
	var roller *MinuteRoller
	if bus != nil && receipt.Sink.Channel == "trade" {
		roller = bus.roller
	}
	return g.authority.retire(ctx, receipt, roller)
}

func (a *WriterAuthority) InvalidateOwner(receipt WriterReceipt) {
	if a == nil || !receipt.valid() {
		return
	}
	a.transition.Lock()
	defer a.transition.Unlock()
	for index := range a.ledger.Records {
		record := &a.ledger.Records[index]
		if record.Token != receipt.Token || record.OwnerID != receipt.OwnerID || record.RetiredAt != "" {
			continue
		}
		if record.ActivatedAt == "" {
			// Never activated, so no bar, flush or failure can name this owner
			// (publishing needs an active token). Keeping it for the 26h retention
			// is what let a reconnect storm fill the ledger and the 4 MiB receipt
			// owner snapshot (9/23); it is dropped now (F1 §3.8).
			records := append([]writerLedgerRecord(nil), a.ledger.Records[:index]...)
			a.ledger.Records = append(records, a.ledger.Records[index+1:]...)
			if err := a.persistJournal(writerJournalEntry{Op: "drop", Drop: []string{receipt.Token}}); err != nil {
				log.Printf("writer authority owner invalidation persistence failed: %v", err)
				return
			}
			a.recordInvalidation(receipt)
			a.dropPublishedOwner(receipt.OwnerID)
			return
		}
		record.RetiredAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := a.persistJournal(writerJournalEntry{Op: "retire", Token: record.Token, OwnerID: record.OwnerID, At: record.RetiredAt}); err != nil {
			log.Printf("writer authority owner invalidation persistence failed: %v", err)
			return
		}
		a.recordInvalidation(receipt)
		return
	}
}

func (a *WriterAuthority) BindOwner(receipt WriterReceipt, binding writerOwnerBinding) error {
	if a == nil || !receipt.valid() || binding.ProcessBootID == "" || binding.SocketGeneration == 0 || binding.RegistrationRevision == 0 {
		return errWriterAuthorityUnavailable
	}
	a.transition.Lock()
	defer a.transition.Unlock()
	if receipt.Namespace != a.ledger.Namespace {
		return errWriterAuthorityUnavailable
	}
	for index := range a.ledger.Records {
		record := &a.ledger.Records[index]
		if record.Token != receipt.Token || record.OwnerID != receipt.OwnerID {
			continue
		}
		if record.Bound {
			if record.ProcessBootID == binding.ProcessBootID && record.ShardID == binding.ShardID &&
				record.SocketGeneration == binding.SocketGeneration && record.RegistrationRevision == binding.RegistrationRevision {
				return nil
			}
			return errors.New("authority owner binding is immutable")
		}
		record.Bound = true
		record.ProcessBootID = binding.ProcessBootID
		record.ShardID = binding.ShardID
		record.SocketGeneration = binding.SocketGeneration
		record.RegistrationRevision = binding.RegistrationRevision
		if err := a.persistJournal(writerJournalEntry{
			Op: "bind", Token: record.Token, OwnerID: record.OwnerID, ProcessBootID: binding.ProcessBootID,
			ShardID: binding.ShardID, SocketGeneration: binding.SocketGeneration, RegistrationRevision: binding.RegistrationRevision,
		}); err != nil {
			return fmt.Errorf("persist authority owner binding: %w", err)
		}
		a.recordOwnerBinding(receipt, binding)
		return nil
	}
	return errors.New("authority owner ledger record not found")
}

var activateWriterTokenScript = redis.NewScript(`
local rootType = redis.call('TYPE', KEYS[1]).ok
local activeType = redis.call('TYPE', KEYS[2]).ok
local incarnationType = redis.call('TYPE', KEYS[3]).ok
if rootType ~= 'string' then return {'authority_unavailable', rootType} end
if activeType ~= 'none' and activeType ~= 'hash' then return {'authority_unavailable', activeType} end
if incarnationType ~= 'string' then return {'authority_unavailable', incarnationType} end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return {'authority_unavailable', 'epoch'} end
if redis.call('GET', KEYS[3]) ~= ARGV[4] then return {'rejected_retired', 'incarnation'} end
local current = redis.call('HGET', KEYS[2], ARGV[2])
if current and current ~= ARGV[3] then return {'conflict', current} end
if not current then redis.call('HSET', KEYS[2], ARGV[2], ARGV[3]) end
return {'accepted', ARGV[3]}
`)

func (a *WriterAuthority) Activate(ctx context.Context, receipt WriterReceipt) error {
	if a == nil || !receipt.valid() {
		return errWriterAuthorityUnavailable
	}
	activateCtx, cancel := context.WithTimeout(ctx, writerAuthorityActivateTimeout)
	defer cancel()
	a.transition.Lock()
	defer a.transition.Unlock()
	if !a.Ready() || receipt.Namespace != a.ledger.Namespace {
		a.recordActivation(receipt, WriterAuthorityUnavailable)
		return errWriterAuthorityUnavailable
	}
	for _, record := range a.ledger.Records {
		if record.Token == receipt.Token && record.RetiredAt != "" {
			return errWriterRetired
		}
	}
	result, err := activateWriterTokenScript.Run(activateCtx, a.rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		receipt.Namespace, receipt.Sink.key(), receipt.Token, a.incarnation).Result()
	if err != nil {
		a.ready.Store(false)
		a.recordActivation(receipt, WriterCommitUnknown)
		return fmt.Errorf("activate authority token: %w", err)
	}
	status, readback, ok := parseAuthorityPair(result)
	if !ok || status != string(WriterAccepted) || readback != receipt.Token {
		a.ready.Store(false)
		outcome := WriterCommitOutcome(status)
		if !ok || (outcome != WriterRejectedRetired && outcome != WriterAuthorityUnavailable && outcome != WriterCommitUnknown) {
			outcome = WriterCommitUnknown
		}
		a.recordActivation(receipt, outcome)
		if status == string(WriterRejectedRetired) {
			return fmt.Errorf("%w: %s", errWriterRetired, readback)
		}
		return fmt.Errorf("activate authority token failed: status=%q readback=%q", status, readback)
	}
	for index := range a.ledger.Records {
		if a.ledger.Records[index].Token == receipt.Token && a.ledger.Records[index].OwnerID == receipt.OwnerID {
			a.ledger.Records[index].ActivatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			if err := a.persistJournal(writerJournalEntry{Op: "activate", Token: receipt.Token, OwnerID: receipt.OwnerID, At: a.ledger.Records[index].ActivatedAt}); err != nil {
				a.ready.Store(false)
				a.recordActivation(receipt, WriterAccepted)
				return fmt.Errorf("persist authority activation: %w", err)
			}
			break
		}
	}
	a.recordActivation(receipt, WriterAccepted)
	return nil
}

var retireWriterTokenScript = redis.NewScript(`
local rootType = redis.call('TYPE', KEYS[1]).ok
local activeType = redis.call('TYPE', KEYS[2]).ok
local incarnationType = redis.call('TYPE', KEYS[3]).ok
if rootType ~= 'string' then return {'authority_unavailable', rootType} end
if activeType ~= 'none' and activeType ~= 'hash' then return {'authority_unavailable', activeType} end
if incarnationType ~= 'string' then return {'authority_unavailable', incarnationType} end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return {'rejected_retired', 'epoch'} end
if redis.call('GET', KEYS[3]) ~= ARGV[4] then return {'rejected_retired', 'incarnation'} end
local current = redis.call('HGET', KEYS[2], ARGV[2])
if current and current ~= ARGV[3] then return {'rejected_retired', 'token'} end
if current then redis.call('HDEL', KEYS[2], ARGV[2]) end
return {'accepted', ARGV[3]}
`)

func (a *WriterAuthority) Retire(ctx context.Context, receipt WriterReceipt) bool {
	return a.retire(ctx, receipt, nil)
}

// ownerGenerationLocked requires transition to be held by the authorized
// flush caller. Format: public owner@process/shard/socket/registration. Foreign
// or swept owners stay unknown; private tokens are lookup keys only.
func (a *WriterAuthority) ownerGenerationLocked(token string) string {
	for _, record := range a.ledger.Records {
		if record.Token == token {
			if !record.Bound {
				return record.OwnerID + "@unbound"
			}
			return fmt.Sprintf("%s@%s/%d/%d/%d", record.OwnerID, record.ProcessBootID,
				record.ShardID, record.SocketGeneration, record.RegistrationRevision)
		}
	}
	return "unknown"
}

func (a *WriterAuthority) retire(ctx context.Context, receipt WriterReceipt, roller *MinuteRoller) bool {
	if a == nil || !receipt.valid() {
		return false
	}
	a.transition.Lock()
	defer a.transition.Unlock()
	// publishTickAuthorized holds the read lock through its candle flush. Drain
	// those writes, save/detach the last observed prefix, then revoke the token.
	roller.closeOwner(ctx, receipt)
	result, err := retireWriterTokenScript.Run(ctx, a.rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		receipt.Namespace, receipt.Sink.key(), receipt.Token, a.incarnation).Result()
	if err != nil {
		a.ready.Store(false)
		a.recordRetirement(receipt, WriterCommitUnknown)
		return false
	}
	status, detail, ok := parseAuthorityPair(result)
	if !ok || status != string(WriterAccepted) || detail != receipt.Token {
		if status == string(WriterAuthorityUnavailable) || detail == "incarnation" {
			a.ready.Store(false)
		}
		outcome := WriterCommitOutcome(status)
		if !ok || (outcome != WriterRejectedRetired && outcome != WriterAuthorityUnavailable && outcome != WriterCommitUnknown) {
			outcome = WriterCommitUnknown
		}
		a.recordRetirement(receipt, outcome)
		return false
	}
	for index := range a.ledger.Records {
		if a.ledger.Records[index].Token == receipt.Token && a.ledger.Records[index].OwnerID == receipt.OwnerID {
			a.ledger.Records[index].RetiredAt = time.Now().UTC().Format(time.RFC3339Nano)
			if persistErr := a.persistJournal(writerJournalEntry{Op: "retire", Token: receipt.Token, OwnerID: receipt.OwnerID, At: a.ledger.Records[index].RetiredAt}); persistErr != nil {
				a.ready.Store(false)
				a.recordRetirement(receipt, WriterAccepted)
				return false
			}
			break
		}
	}
	a.recordRetirement(receipt, WriterAccepted)
	return true
}

func writerCommitError(outcome WriterCommitOutcome, detail string) error {
	switch outcome {
	case WriterRejectedRetired:
		return fmt.Errorf("%w: %s", errWriterRetired, detail)
	case WriterCommitUnknown:
		return fmt.Errorf("%w: %s", errWriterCommitUnknown, detail)
	default:
		return fmt.Errorf("%w: %s", errWriterAuthorityUnavailable, detail)
	}
}

// Close first drains every transition that can mutate Redis. It then makes the
// authority unavailable, closes the Redis transport, and only then releases the
// stable lock inode. A following process can therefore recover this namespace
// without a late mutation from the closing incarnation reinstalling a token.
func (a *WriterAuthority) Close() {
	if a == nil {
		return
	}
	a.transition.Lock()
	defer a.transition.Unlock()
	if !a.closed.CompareAndSwap(false, true) {
		return
	}
	a.ready.Store(false)
	if a.publisher != nil {
		a.publisher.Close()
	}
	if a.journal != nil {
		_ = a.journal.Close()
		a.journal = nil
	}
	if a.rdb != nil {
		_ = a.rdb.Close()
	}
	if a.lockFile != nil {
		_ = syscall.Flock(int(a.lockFile.Fd()), syscall.LOCK_UN)
		_ = a.lockFile.Close()
	}
}

var quiesceWriterEpochScript = redis.NewScript(`
local rootType = redis.call('TYPE', KEYS[1]).ok
local activeType = redis.call('TYPE', KEYS[2]).ok
local incarnationType = redis.call('TYPE', KEYS[3]).ok
if rootType ~= 'string' or (activeType ~= 'none' and activeType ~= 'hash') or incarnationType ~= 'string' then return 0 end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if redis.call('GET', KEYS[3]) ~= ARGV[2] then return 0 end
redis.call('DEL', KEYS[2])
redis.call('DEL', KEYS[3])
redis.call('DEL', KEYS[1])
return 1
`)

func (a *WriterAuthority) Quiesce(ctx context.Context) error {
	if a == nil {
		return errWriterAuthorityUnavailable
	}
	a.transition.Lock()
	defer a.transition.Unlock()
	result, err := quiesceWriterEpochScript.Run(ctx, a.rdb,
		[]string{writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation},
		a.ledger.Namespace, a.incarnation).Int()
	if err != nil {
		return err
	}
	if result != 1 {
		return errors.New("authority quiesce namespace mismatch")
	}
	a.ready.Store(false)
	return nil
}
