package main

// N16-C1A records LS IJ_ frames for measurement only. It deliberately does not
// publish a freshness/availability verdict and is not connected to strategy,
// candle, or order paths.
//
// Data limitation (official IJ_ schema, checked 2026-09-21): the public fields
// cannot distinguish a value calculated now from an old value retransmitted
// with a current `time`. The 25 response fields have neither a calculation date
// nor an event sequence, and the official description of `time` is blank.
// Therefore this code never infers that current `time` means current content.
// `cvolume == 0` is likewise not assigned a meaning that the schema does not
// provide.
//
// Job boundary: process boot. It is the earliest boundary and therefore keeps
// subscription delay/failure inside the measurement instead of silently moving
// the start to the first success. The first frame after registration ACK and the
// first measurement-eligible frame after job activation are separate facts.
//
// Failure propagation: this sidecar may become degraded and stop persisting its
// own records, but errors are returned only to its health/log surface. Existing
// trade/quote publication, candle ingestion, and order paths continue.
// Raw tick/gap journals are capped, but loss facts are not: a separately
// replaced durable summary is committed before raw retention removes evidence.
// Queue-loss accounting runs outside the shared socket goroutine. One worker
// exclusively owns dirty-to-durable transitions and retries them on its own
// timer. Queries read an immutable atomic publication rather than worker state.
// If the accounting queue is also full, three fixed summaries publish count,
// time range, and start/end provenance together. Their in-process values are
// not promised durable across arbitrary termination: an unclean restart marks
// the prior process interval as unconfirmed_process_memory. See the wire
// contract's numeric memory bounds. This does not excuse retry after storage
// recovers. The fixed-counter update itself allocates zero times in the current
// test, while the complete saturated enqueue path allocates once.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	indexObservationTR                = "IJ_"
	indexObservationWireSchema        = 2
	indexObservationRecentRecordLimit = 512
	indexObservationRecentGapLimit    = 512
	indexObservationTickRecordLimit   = 1_000_000
	indexObservationTickByteLimit     = int64(1 << 30)
	indexObservationGapRecordLimit    = 16_384
	indexObservationGapByteLimit      = int64(8 << 20)
	indexObservationJournalQueue      = 4096
	indexObservationLossQueue         = 256
	indexObservationLossRetryInterval = 25 * time.Millisecond
)

type indexObservationSupport struct {
	Upcode                           string   `json:"upcode"`
	Name                             string   `json:"name"`
	Period                           string   `json:"period"`
	SessionSegments                  []string `json:"session_segments"`
	CalibrationTradingDays           int      `json:"calibration_trading_days"`
	IndependentConfirmationTradeDays int      `json:"independent_confirmation_trading_days"`
}

// This is the complete supported table. Any coordinate absent here is rejected.
var indexObservationSupportTable = []indexObservationSupport{
	{Upcode: "001", Name: "KOSPI", Period: "tick_arrival", SessionSegments: []string{KrxOpeningAuction, KrxRegular, KrxClosingAuction}, CalibrationTradingDays: 5, IndependentConfirmationTradeDays: 5},
	{Upcode: "101", Name: "KOSPI200", Period: "tick_arrival", SessionSegments: []string{KrxOpeningAuction, KrxRegular, KrxClosingAuction}, CalibrationTradingDays: 5, IndependentConfirmationTradeDays: 5},
	{Upcode: "301", Name: "KOSDAQ", Period: "tick_arrival", SessionSegments: []string{KrxOpeningAuction, KrxRegular, KrxClosingAuction}, CalibrationTradingDays: 5, IndependentConfirmationTradeDays: 5},
}

func indexObservationSubscriptions() []Sub {
	out := make([]Sub, 0, len(indexObservationSupportTable))
	for _, item := range indexObservationSupportTable {
		out = append(out, Sub{TrCd: indexObservationTR, TrKey: item.Upcode})
	}
	return out
}

func supportedIndexUpcode(value string) bool {
	for _, item := range indexObservationSupportTable {
		if item.Upcode == value {
			return true
		}
	}
	return false
}

func indexObservationCodes(raw string) ([]string, bool) {
	seen := make(map[string]bool)
	codes := make([]string, 0, len(indexObservationSupportTable))
	for _, part := range strings.Split(raw, ",") {
		code := strings.TrimSpace(part)
		if code == "" || seen[code] {
			continue
		}
		if !supportedIndexUpcode(code) {
			return nil, false
		}
		seen[code] = true
		codes = append(codes, code)
	}
	return codes, len(codes) > 0
}

func supportedIndexSession(value string) bool {
	for _, segment := range indexObservationSupportTable[0].SessionSegments {
		if segment == value {
			return true
		}
	}
	return false
}

type indexObservationBinding struct {
	ProcessBootID        string `json:"process_boot_id"`
	ShardID              int    `json:"shard_id"`
	SocketGeneration     uint64 `json:"socket_generation"`
	RegistrationRevision uint64 `json:"registration_revision"`
}

type indexObservationTick struct {
	Classification                  string                  `json:"classification"`
	RegistrationID                  uint64                  `json:"registration_id"`
	Upcode                          string                  `json:"upcode"`
	TradingDate                     *string                 `json:"trading_date"`
	ReceivedAtMS                    int64                   `json:"received_at_ms"`
	ProviderTime                    string                  `json:"provider_time"`
	ProviderAtKSTMS                 *int64                  `json:"provider_at_kst_ms"`
	ProviderTimeDistanceMS          *int64                  `json:"provider_time_distance_ms"`
	ArrivalIntervalMS               *int64                  `json:"arrival_interval_ms"`
	SharedSocketRegistrationDelayMS *int64                  `json:"shared_socket_registration_delay_ms"`
	SessionSegment                  *string                 `json:"session_segment"`
	Binding                         indexObservationBinding `json:"binding"`
	RegistrationConfirmedBefore     bool                    `json:"registration_confirmed_before_frame"`
	FirstFrameAfterRegistration     bool                    `json:"first_frame_after_registration"`
	FirstEligibleAfterJobActivation bool                    `json:"first_eligible_after_job_activation"`
	Jisu                            string                  `json:"jisu"`
	CVolume                         string                  `json:"cvolume"`
	Volume                          string                  `json:"volume"`
	Value                           string                  `json:"value"`
	Contaminated                    bool                    `json:"contaminated"`
	ContaminationReasons            []string                `json:"contamination_reasons"`
	FreshnessVerdict                string                  `json:"freshness_verdict"`
}

type indexObservationGap struct {
	Classification string                   `json:"classification"`
	Upcode         string                   `json:"upcode"`
	StartedAtMS    int64                    `json:"started_at_ms"`
	EndedAtMS      *int64                   `json:"ended_at_ms"`
	Reason         string                   `json:"reason"`
	Binding        indexObservationBinding  `json:"binding"`
	EndBinding     *indexObservationBinding `json:"end_binding,omitempty"`
	LostRecords    uint64                   `json:"lost_records,omitempty"`
}

type indexObservationTargetState struct {
	binding               indexObservationBinding
	registrationConfirmed bool
	// registrationAnswered marks that an ACK (success or reject) was already
	// attributed to this generation's registration. LS ACK headers carry no
	// tr_key (broker spec §12.1), so keyless IJ_ ACKs are matched to
	// registrations in send order within the generation.
	registrationAnswered           bool
	registeredAtMS                 int64
	generationStartedAtMS          int64
	registrationPreparedAtMS       int64
	firstFrameAfterRegistrationMS  int64
	firstEligibleAfterActivationMS int64
	lastReceivedMS                 int64
	lastProviderAtMS               int64
	lastVolume                     int64
	hasLastVolume                  bool
	lastTradingDate                string
	openGap                        *indexObservationGap
	lastError                      string
}

type indexObservationJournalEvent struct {
	kind string
	data any
}

type indexObservationLossRequest struct {
	kind string
	gap  indexObservationGap
	lost uint64
	plan *indexObservationCompactionPlan
	ack  chan error
}

type indexObservationFallbackSummary struct {
	Count       uint64
	StartedAtMS int64
	EndedAtMS   int64
	Binding     indexObservationBinding
	EndBinding  indexObservationBinding
}

type indexObservationFallbackCounter struct {
	mu      sync.Mutex
	summary indexObservationFallbackSummary
}

type indexObservationLossSnapshot struct {
	Summaries      []indexObservationGap
	DroppedRecords uint64
	DurableRecords uint64
	FallbackStaged [3]uint64
	Pending        *indexObservationPendingCompaction
	Dirty          bool
}

type indexObservationJournalFile struct {
	path        string
	file        *os.File
	records     int
	bytes       int64
	recordLimit int
	byteLimit   int64
}

type indexObservationJournal struct {
	events     chan indexObservationJournalEvent
	done       chan struct{}
	lossEvents chan indexObservationLossRequest
	lossDone   chan struct{}
	ticks      indexObservationJournalFile
	gaps       indexObservationJournalFile
	errorValue atomic.Value // string
	dropped    atomic.Uint64
	lossPath   string
	// losses, lossDirty, lossDurable, pendingCompaction, and
	// fallbackLossStaged are owned exclusively by runLossAccounting.
	losses                 map[string]indexObservationGap
	lossDirty              bool
	lossDurable            uint64
	pendingCompaction      *indexObservationPendingCompaction
	fallbackLoss           [3]indexObservationFallbackCounter
	fallbackLossStaged     [3]uint64
	publishedLoss          atomic.Pointer[indexObservationLossSnapshot]
	beforeLossPersistence  func()
	beforeCompactionCommit func()
}

type indexObservationLossLedger struct {
	Schema            int                                `json:"schema"`
	DroppedRecords    uint64                             `json:"dropped_records"`
	Summaries         []indexObservationGap              `json:"summaries"`
	PendingCompaction *indexObservationPendingCompaction `json:"pending_compaction,omitempty"`
}

type indexObservationProcessBoundary struct {
	Schema               int    `json:"schema"`
	UncertaintyBootID    string `json:"uncertainty_boot_id"`
	UncertaintyStartedMS int64  `json:"uncertainty_started_at_ms"`
}

type indexObservationPendingCompaction struct {
	Kind string `json:"kind"`
}

type indexObservationCompactionPlan struct {
	kind           string
	tempPath       string
	removedRecords int
	lossGaps       []indexObservationGap
}

func loadIndexObservationProcessBoundary(path string) (*indexObservationProcessBoundary, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var boundary indexObservationProcessBoundary
	if err := json.Unmarshal(raw, &boundary); err != nil {
		return nil, fmt.Errorf("decode observation process boundary: %w", err)
	}
	if boundary.Schema != 1 || boundary.UncertaintyBootID == "" || boundary.UncertaintyStartedMS <= 0 {
		return nil, errors.New("invalid observation process boundary")
	}
	return &boundary, nil
}

func storeIndexObservationProcessBoundary(path string, boundary indexObservationProcessBoundary) error {
	raw, err := json.Marshal(boundary)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	temp, err := os.CreateTemp(filepath.Dir(path), ".index-observation-process-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() { _ = os.Remove(tempPath) }
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		cleanup()
		return err
	}
	if _, err := temp.Write(raw); err != nil {
		_ = temp.Close()
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func countJSONLLines(path string) (int, int64, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, 0, err
	}
	reader := bufio.NewReader(file)
	count := 0
	for {
		_, readErr := reader.ReadBytes('\n')
		if readErr == nil {
			count++
			continue
		}
		if readErr == io.EOF {
			break
		}
		return 0, 0, readErr
	}
	return count, info.Size(), nil
}

// loadLastIndexObservationTicks restores only the durable anchor needed to
// describe a process-restart gap. It does not replay ticks into the live recent
// window, so a restart cannot make historical data look newly received.
func loadLastIndexObservationTicks(path string) (map[string]indexObservationTick, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]indexObservationTick{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	latest := make(map[string]indexObservationTick)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var tick indexObservationTick
		if err := json.Unmarshal(scanner.Bytes(), &tick); err != nil {
			return nil, fmt.Errorf("decode durable tick anchor: %w", err)
		}
		if supportedIndexUpcode(tick.Upcode) {
			latest[tick.Upcode] = tick
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return latest, nil
}

func mergeIndexObservationGapSummary(summaries map[string]indexObservationGap, key string, gap indexObservationGap, lost uint64) {
	if lost == 0 {
		lost = 1
	}
	gap = cloneIndexObservationGap(gap)
	current, exists := summaries[key]
	if !exists {
		gap.LostRecords = lost
		summaries[key] = gap
		return
	}
	current = cloneIndexObservationGap(current)
	currentEndBinding := current.Binding
	if current.EndBinding != nil {
		currentEndBinding = *current.EndBinding
	}
	gapEndBinding := gap.Binding
	if gap.EndBinding != nil {
		gapEndBinding = *gap.EndBinding
	}
	if gap.StartedAtMS < current.StartedAtMS ||
		(gap.StartedAtMS == current.StartedAtMS && indexObservationBindingLess(gap.Binding, current.Binding)) {
		current.StartedAtMS = gap.StartedAtMS
		current.Binding = gap.Binding
	}
	if current.EndedAtMS != nil && gap.EndedAtMS != nil {
		if *gap.EndedAtMS > *current.EndedAtMS ||
			(*gap.EndedAtMS == *current.EndedAtMS && indexObservationBindingLess(currentEndBinding, gapEndBinding)) {
			ended := *gap.EndedAtMS
			current.EndedAtMS = &ended
			currentEndBinding = gapEndBinding
		}
		if currentEndBinding != current.Binding {
			endBinding := currentEndBinding
			current.EndBinding = &endBinding
		} else {
			current.EndBinding = nil
		}
	} else {
		current.EndedAtMS = nil
		current.EndBinding = nil
	}
	current.LostRecords += lost
	summaries[key] = current
}

// Millisecond rounding can put two distinct bindings on the same boundary.
// There is no provider sequence to order those frames, so a stable total order
// keeps both endpoints without making the merge depend on worker drain order.
func indexObservationBindingLess(left, right indexObservationBinding) bool {
	if left.ProcessBootID != right.ProcessBootID {
		return left.ProcessBootID < right.ProcessBootID
	}
	if left.ShardID != right.ShardID {
		return left.ShardID < right.ShardID
	}
	if left.SocketGeneration != right.SocketGeneration {
		return left.SocketGeneration < right.SocketGeneration
	}
	return left.RegistrationRevision < right.RegistrationRevision
}

func cloneIndexObservationGap(value indexObservationGap) indexObservationGap {
	if value.EndedAtMS != nil {
		ended := *value.EndedAtMS
		value.EndedAtMS = &ended
	}
	if value.EndBinding != nil {
		binding := *value.EndBinding
		value.EndBinding = &binding
	}
	return value
}

// loadRecentIndexObservationGaps restores closed gaps for wire consumers. The
// response remains bounded, but omitted individual rows are represented by a
// summary so bounding the response cannot make prior loss look as if it never
// happened.
func loadRecentIndexObservationGaps(path string) ([]indexObservationGap, []indexObservationGap, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	recent := make([]indexObservationGap, 0, indexObservationRecentGapLimit)
	omitted := make(map[string]indexObservationGap)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var gap indexObservationGap
		if err := json.Unmarshal(scanner.Bytes(), &gap); err != nil {
			return nil, nil, fmt.Errorf("decode durable observation gap: %w", err)
		}
		if !supportedIndexUpcode(gap.Upcode) {
			continue
		}
		if len(recent) == indexObservationRecentGapLimit {
			removed := recent[0]
			copy(recent, recent[1:])
			recent = recent[:len(recent)-1]
			summary := removed
			summary.Reason = "gap_history_omitted"
			summary.LostRecords = 0
			mergeIndexObservationGapSummary(omitted, removed.Upcode, summary, 1)
		}
		recent = append(recent, gap)
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	summaries := make([]indexObservationGap, 0, len(omitted))
	for _, summary := range omitted {
		summaries = append(summaries, summary)
	}
	sort.Slice(summaries, func(i, k int) bool { return summaries[i].Upcode < summaries[k].Upcode })
	return recent, summaries, nil
}

func loadIndexObservationLossLedgerState(path string) (map[string]indexObservationGap, uint64, *indexObservationPendingCompaction, error) {
	losses := make(map[string]indexObservationGap)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return losses, 0, nil, nil
	}
	if err != nil {
		return nil, 0, nil, err
	}
	var ledger indexObservationLossLedger
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return nil, 0, nil, fmt.Errorf("decode durable loss ledger: %w", err)
	}
	if ledger.Schema != 1 {
		return nil, 0, nil, fmt.Errorf("unsupported durable loss ledger schema %d", ledger.Schema)
	}
	var total uint64
	for _, summary := range ledger.Summaries {
		if !supportedIndexUpcode(summary.Upcode) || summary.Reason == "" || summary.LostRecords == 0 ||
			summary.Binding.ProcessBootID == "" || (summary.EndBinding != nil && summary.EndBinding.ProcessBootID == "") {
			return nil, 0, nil, errors.New("invalid durable loss summary")
		}
		key := summary.Upcode + "\x00" + summary.Reason
		mergeIndexObservationGapSummary(losses, key, summary, summary.LostRecords)
		total += summary.LostRecords
	}
	if total != ledger.DroppedRecords {
		return nil, 0, nil, errors.New("durable loss ledger count mismatch")
	}
	if ledger.PendingCompaction != nil && ledger.PendingCompaction.Kind != "tick" && ledger.PendingCompaction.Kind != "gap" {
		return nil, 0, nil, errors.New("invalid pending observation compaction")
	}
	return losses, total, ledger.PendingCompaction, nil
}

func loadIndexObservationLossLedger(path string) (map[string]indexObservationGap, uint64, error) {
	losses, dropped, _, err := loadIndexObservationLossLedgerState(path)
	return losses, dropped, err
}

func openIndexObservationJournalFile(path string, recordLimit int, byteLimit int64) (indexObservationJournalFile, error) {
	records, bytes, err := countJSONLLines(path)
	if err != nil {
		return indexObservationJournalFile{}, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return indexObservationJournalFile{}, err
	}
	return indexObservationJournalFile{path: path, file: file, records: records, bytes: bytes, recordLimit: recordLimit, byteLimit: byteLimit}, nil
}

func newIndexObservationJournal(dir string, tickRecordLimit int, tickByteLimit int64, gapRecordLimit int, gapByteLimit int64) (*indexObservationJournal, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("index observation directory is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lossPath := filepath.Join(dir, "loss-summary-v1.json")
	losses, dropped, pending, err := loadIndexObservationLossLedgerState(lossPath)
	if err != nil {
		return nil, err
	}
	ticks, err := openIndexObservationJournalFile(filepath.Join(dir, "ticks-v1.jsonl"), tickRecordLimit, tickByteLimit)
	if err != nil {
		return nil, err
	}
	gaps, err := openIndexObservationJournalFile(filepath.Join(dir, "gaps-v1.jsonl"), gapRecordLimit, gapByteLimit)
	if err != nil {
		ticks.file.Close()
		return nil, err
	}
	journal := &indexObservationJournal{
		events: make(chan indexObservationJournalEvent, indexObservationJournalQueue), done: make(chan struct{}),
		lossEvents: make(chan indexObservationLossRequest, indexObservationLossQueue), lossDone: make(chan struct{}),
		ticks: ticks, gaps: gaps, lossPath: lossPath, losses: losses, lossDurable: dropped, pendingCompaction: pending,
	}
	journal.errorValue.Store("")
	journal.dropped.Store(dropped)
	journal.publishLossSnapshotOwned()
	go journal.runLossAccounting()
	if err := journal.resolvePendingCompaction(); err != nil {
		close(journal.lossEvents)
		<-journal.lossDone
		_ = journal.ticks.file.Close()
		_ = journal.gaps.file.Close()
		return nil, err
	}
	go journal.run()
	return journal, nil
}

func cloneIndexObservationLosses(source map[string]indexObservationGap) map[string]indexObservationGap {
	cloned := make(map[string]indexObservationGap, len(source))
	for key, value := range source {
		cloned[key] = cloneIndexObservationGap(value)
	}
	return cloned
}

func (j *indexObservationJournal) persistLossState(losses map[string]indexObservationGap, pending *indexObservationPendingCompaction) error {
	if j.beforeLossPersistence != nil {
		j.beforeLossPersistence()
	}
	if j.lossPath == "" {
		base := j.gaps.path
		if base == "" {
			base = j.ticks.path
		}
		if base == "" {
			return errors.New("durable loss ledger path unavailable")
		}
		j.lossPath = filepath.Join(filepath.Dir(base), "loss-summary-v1.json")
	}
	summaries := make([]indexObservationGap, 0, len(losses))
	var total uint64
	for _, summary := range losses {
		summaries = append(summaries, summary)
		total += summary.LostRecords
	}
	sort.Slice(summaries, func(i, k int) bool {
		if summaries[i].Upcode == summaries[k].Upcode {
			return summaries[i].Reason < summaries[k].Reason
		}
		return summaries[i].Upcode < summaries[k].Upcode
	})
	raw, err := json.Marshal(indexObservationLossLedger{Schema: 1, DroppedRecords: total, Summaries: summaries, PendingCompaction: pending})
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	temp, err := os.CreateTemp(filepath.Dir(j.lossPath), ".index-observation-loss-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() { _ = os.Remove(tempPath) }
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		cleanup()
		return err
	}
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tempPath, j.lossPath); err != nil {
		cleanup()
		return err
	}
	return nil
}

func (j *indexObservationJournal) persistLossesOwned() error {
	return j.persistLossState(j.losses, j.pendingCompaction)
}

func lossTotal(losses map[string]indexObservationGap) uint64 {
	var total uint64
	for _, summary := range losses {
		total += summary.LostRecords
	}
	return total
}

func (j *indexObservationJournal) publishLossSnapshotOwned() {
	summaries := make([]indexObservationGap, 0, len(j.losses))
	for _, summary := range j.losses {
		summaries = append(summaries, cloneIndexObservationGap(summary))
	}
	sort.Slice(summaries, func(i, k int) bool {
		if summaries[i].Upcode == summaries[k].Upcode {
			return summaries[i].Reason < summaries[k].Reason
		}
		return summaries[i].Upcode < summaries[k].Upcode
	})
	var pending *indexObservationPendingCompaction
	if j.pendingCompaction != nil {
		value := *j.pendingCompaction
		pending = &value
	}
	j.publishedLoss.Store(&indexObservationLossSnapshot{
		Summaries: summaries, DroppedRecords: lossTotal(j.losses), DurableRecords: j.lossDurable,
		FallbackStaged: j.fallbackLossStaged, Pending: pending, Dirty: j.lossDirty,
	})
}

func (j *indexObservationJournal) markLossPersistenceResultOwned(err error, context string) {
	if err == nil {
		j.lossDirty = false
		j.lossDurable = lossTotal(j.losses)
		if j.errorClass() == "loss_summary_write_failed" || j.errorClass() == "journal_queue_full" {
			j.errorValue.Store("")
		}
		j.publishLossSnapshotOwned()
		return
	}
	alreadyReported := j.errorClass() == "loss_summary_write_failed"
	j.lossDirty = true
	j.errorValue.Store("loss_summary_write_failed")
	j.publishLossSnapshotOwned()
	if !alreadyReported {
		log.Printf("TERMINAL WARNING: index observation durable loss summary %s failed: %v", context, err)
	}
}

func (j *indexObservationJournal) stageLossOwned(gap indexObservationGap, lost uint64) {
	if lost == 0 {
		lost = 1
	}
	gap.Classification = "index"
	gap.LostRecords = 0
	if j.losses == nil {
		j.losses = make(map[string]indexObservationGap)
	}
	key := gap.Upcode + "\x00" + gap.Reason
	mergeIndexObservationGapSummary(j.losses, key, gap, lost)
	j.lossDirty = true
	j.publishLossSnapshotOwned()
	j.markLossPersistenceResultOwned(j.persistLossesOwned(), "write")
}

func (j *indexObservationJournal) retryLossPersistenceOwned() {
	if !j.lossDirty {
		return
	}
	j.markLossPersistenceResultOwned(j.persistLossesOwned(), "retry")
}

func (j *indexObservationJournal) publicLossSnapshot() ([]indexObservationGap, uint64) {
	if j == nil {
		return nil, 0
	}
	published := j.publishedLoss.Load()
	if published == nil {
		return nil, 0
	}
	out := make([]indexObservationGap, 0, len(published.Summaries))
	for _, summary := range published.Summaries {
		out = append(out, cloneIndexObservationGap(summary))
	}
	return out, published.DroppedRecords
}

func journalQueueLoss(kind string, data any) (indexObservationGap, bool) {
	switch value := data.(type) {
	case indexObservationTick:
		ended := value.ReceivedAtMS
		return indexObservationGap{
			Classification: "index", Upcode: value.Upcode, StartedAtMS: value.ReceivedAtMS,
			EndedAtMS: &ended, Reason: "journal_queue_full", Binding: value.Binding,
		}, true
	case indexObservationGap:
		value.Reason = "journal_queue_full"
		value.LostRecords = 0
		return value, true
	default:
		_ = kind
		return indexObservationGap{}, false
	}
}

func indexObservationFallbackSlot(upcode string) int {
	switch upcode {
	case "001":
		return 0
	case "101":
		return 1
	case "301":
		return 2
	default:
		return -1
	}
}

func (j *indexObservationJournal) addFallbackLoss(gap indexObservationGap) {
	slot := indexObservationFallbackSlot(gap.Upcode)
	if slot < 0 {
		return
	}
	endedAtMS := gap.StartedAtMS
	if gap.EndedAtMS != nil {
		endedAtMS = *gap.EndedAtMS
	}
	endBinding := gap.Binding
	if gap.EndBinding != nil {
		endBinding = *gap.EndBinding
	}
	counter := &j.fallbackLoss[slot]
	counter.mu.Lock()
	defer counter.mu.Unlock()
	if counter.summary.Count == 0 {
		counter.summary = indexObservationFallbackSummary{
			Count: 1, StartedAtMS: gap.StartedAtMS, EndedAtMS: endedAtMS,
			Binding: gap.Binding, EndBinding: endBinding,
		}
		return
	}
	if counter.summary.Count < ^uint64(0) {
		counter.summary.Count++
	}
	if gap.StartedAtMS < counter.summary.StartedAtMS {
		counter.summary.StartedAtMS = gap.StartedAtMS
		counter.summary.Binding = gap.Binding
	}
	if endedAtMS > counter.summary.EndedAtMS || (endedAtMS == counter.summary.EndedAtMS && endBinding != counter.summary.EndBinding) {
		counter.summary.EndedAtMS = endedAtMS
		counter.summary.EndBinding = endBinding
	}
}

func (counter *indexObservationFallbackCounter) load() (indexObservationFallbackSummary, bool) {
	counter.mu.Lock()
	defer counter.mu.Unlock()
	return counter.summary, counter.summary.Count > 0
}

func (summary *indexObservationFallbackSummary) asGap(upcode string) indexObservationGap {
	ended := summary.EndedAtMS
	gap := indexObservationGap{
		Classification: "index", Upcode: upcode, StartedAtMS: summary.StartedAtMS,
		EndedAtMS: &ended, Reason: "journal_queue_full", Binding: summary.Binding,
	}
	if summary.EndBinding != summary.Binding {
		binding := summary.EndBinding
		gap.EndBinding = &binding
	}
	return gap
}

func (j *indexObservationJournal) absorbFallbackLossesOwned() {
	upcodes := [...]string{"001", "101", "301"}
	if j.losses == nil {
		j.losses = make(map[string]indexObservationGap)
	}
	changed := false
	for slot, upcode := range upcodes {
		summary, ok := j.fallbackLoss[slot].load()
		if !ok {
			continue
		}
		total := summary.Count
		staged := j.fallbackLossStaged[slot]
		if total <= staged {
			continue
		}
		lost := total - staged
		gap := summary.asGap(upcode)
		mergeIndexObservationGapSummary(j.losses, upcode+"\x00journal_queue_full", gap, lost)
		j.fallbackLossStaged[slot] = total
		changed = true
	}
	if changed {
		j.lossDirty = true
		j.publishLossSnapshotOwned()
	}
}

func (j *indexObservationJournal) runLossAccounting() {
	defer close(j.lossDone)
	ticker := time.NewTicker(indexObservationLossRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case request, ok := <-j.lossEvents:
			if !ok {
				j.absorbFallbackLossesOwned()
				j.retryLossPersistenceOwned()
				return
			}
			var err error
			switch request.kind {
			case "begin_compaction":
				err = j.beginCompactionOwned(*request.plan)
			case "finish_compaction":
				err = j.finishCompactionOwned()
			default:
				j.stageLossOwned(request.gap, request.lost)
			}
			j.absorbFallbackLossesOwned()
			j.retryLossPersistenceOwned()
			if request.ack != nil {
				request.ack <- err
			}
		case <-ticker.C:
			j.absorbFallbackLossesOwned()
			j.retryLossPersistenceOwned()
		}
	}
}

func (j *indexObservationJournal) enqueue(kind string, data any) bool {
	if j == nil {
		return false
	}
	select {
	case j.events <- indexObservationJournalEvent{kind: kind, data: data}:
		return true
	default:
		if gap, ok := journalQueueLoss(kind, data); ok {
			j.dropped.Add(1)
			select {
			case j.lossEvents <- indexObservationLossRequest{gap: gap, lost: 1}:
			default:
				j.addFallbackLoss(gap)
			}
		} else {
			j.dropped.Add(1)
		}
		j.errorValue.Store("journal_queue_full")
		return false
	}
}

func (j *indexObservationJournal) append(target *indexObservationJournalFile, data any) error {
	if err := j.resolvePendingCompaction(); err != nil {
		return err
	}
	line, err := json.Marshal(data)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	written, err := target.file.Write(line)
	if err != nil {
		return err
	}
	target.records++
	target.bytes += int64(written)
	if target.records <= target.recordLimit && target.bytes <= target.byteLimit {
		return nil
	}
	kind := "tick"
	if target == &j.gaps {
		kind = "gap"
	}
	plan, err := prepareIndexObservationCompaction(target, kind)
	if err != nil {
		return err
	}
	if err := j.beginCompaction(plan); err != nil {
		_ = os.Remove(plan.tempPath)
		return err
	}
	if j.beforeCompactionCommit != nil {
		j.beforeCompactionCommit()
	}
	if err := commitIndexObservationCompaction(target, plan); err != nil {
		return err
	}
	if err := j.finishCompaction(); err != nil {
		return err
	}
	if kind == "tick" {
		for _, gap := range plan.lossGaps {
			gap.LostRecords = 0
			if err := j.append(&j.gaps, gap); err != nil {
				return err
			}
		}
	}
	return nil
}

// prepareIndexObservationCompaction builds the bounded replacement without
// touching the raw journal. The durable loss summary is committed before the
// returned replacement may be renamed over that raw evidence.
func prepareIndexObservationCompaction(target *indexObservationJournalFile, kind string) (indexObservationCompactionPlan, error) {
	source, err := os.Open(target.path)
	if err != nil {
		return indexObservationCompactionPlan{}, err
	}
	defer source.Close()
	keepRecords := target.recordLimit * 9 / 10
	keepBytes := target.byteLimit * 9 / 10
	removeRecords := target.records - keepRecords
	removeBytesNeed := target.bytes - keepBytes
	reader := bufio.NewReader(source)
	removedRecords := 0
	removedBytes := int64(0)
	lossByUpcode := make(map[string]indexObservationGap)
	for removedRecords < removeRecords || removedBytes < removeBytesNeed {
		line, readErr := reader.ReadBytes('\n')
		removedBytes += int64(len(line))
		if len(line) > 0 {
			removedRecords++
			if kind == "gap" {
				var removed indexObservationGap
				if json.Unmarshal(line, &removed) == nil && supportedIndexUpcode(removed.Upcode) {
					summary := removed
					summary.Reason = "gap_history_truncated"
					summary.LostRecords = 0
					mergeIndexObservationGapSummary(lossByUpcode, removed.Upcode, summary, 1)
				}
			} else {
				var tick indexObservationTick
				if json.Unmarshal(line, &tick) == nil && supportedIndexUpcode(tick.Upcode) {
					ended := tick.ReceivedAtMS
					gap := indexObservationGap{
						Classification: "index", Upcode: tick.Upcode, StartedAtMS: tick.ReceivedAtMS,
						EndedAtMS: &ended, Reason: "retention_limit", Binding: tick.Binding,
					}
					mergeIndexObservationGapSummary(lossByUpcode, tick.Upcode, gap, 1)
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return indexObservationCompactionPlan{}, readErr
		}
	}
	temp, err := os.CreateTemp(filepath.Dir(target.path), ".index-observation-compact-*")
	if err != nil {
		return indexObservationCompactionPlan{}, err
	}
	tempPath := temp.Name()
	cleanup := func() { _ = os.Remove(tempPath) }
	if _, err = io.Copy(temp, reader); err != nil {
		temp.Close()
		cleanup()
		return indexObservationCompactionPlan{}, err
	}
	if err = temp.Sync(); err != nil {
		temp.Close()
		cleanup()
		return indexObservationCompactionPlan{}, err
	}
	if err = temp.Close(); err != nil {
		cleanup()
		return indexObservationCompactionPlan{}, err
	}
	lossGaps := make([]indexObservationGap, 0, len(lossByUpcode))
	for _, gap := range lossByUpcode {
		lossGaps = append(lossGaps, gap)
	}
	return indexObservationCompactionPlan{kind: kind, tempPath: tempPath, removedRecords: removedRecords, lossGaps: lossGaps}, nil
}

func commitIndexObservationCompaction(target *indexObservationJournalFile, plan indexObservationCompactionPlan) error {
	if err := target.file.Close(); err != nil {
		_ = os.Remove(plan.tempPath)
		return err
	}
	reopenOriginal := func() {
		reopened, reopenErr := os.OpenFile(target.path, os.O_APPEND|os.O_WRONLY, 0o600)
		if reopenErr == nil {
			target.file = reopened
		}
	}
	if err := os.Rename(plan.tempPath, target.path); err != nil {
		_ = os.Remove(plan.tempPath)
		reopenOriginal()
		return err
	}
	reopened, err := os.OpenFile(target.path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := reopened.Stat()
	if err != nil {
		_ = reopened.Close()
		return err
	}
	target.file = reopened
	target.records -= plan.removedRecords
	target.bytes = info.Size()
	return nil
}

func (j *indexObservationJournal) beginCompaction(plan indexObservationCompactionPlan) error {
	ack := make(chan error, 1)
	j.lossEvents <- indexObservationLossRequest{kind: "begin_compaction", plan: &plan, ack: ack}
	return <-ack
}

func (j *indexObservationJournal) beginCompactionOwned(plan indexObservationCompactionPlan) error {
	if j.pendingCompaction != nil {
		return errors.New("previous observation compaction is unresolved")
	}
	next := cloneIndexObservationLosses(j.losses)
	var added uint64
	for _, gap := range plan.lossGaps {
		lost := gap.LostRecords
		if lost == 0 {
			lost = 1
		}
		mergeIndexObservationGapSummary(next, gap.Upcode+"\x00"+gap.Reason, gap, lost)
		added += lost
	}
	pending := &indexObservationPendingCompaction{Kind: plan.kind}
	if err := j.persistLossState(next, pending); err != nil {
		j.errorValue.Store("loss_summary_write_failed")
		log.Printf("TERMINAL WARNING: index observation durable loss summary failed before compaction: %v", err)
		return errors.New("persist durable observation loss summary")
	}
	j.losses = next
	j.lossDirty = false
	j.lossDurable = lossTotal(next)
	j.pendingCompaction = pending
	j.dropped.Add(added)
	j.publishLossSnapshotOwned()
	return nil
}

func (j *indexObservationJournal) finishCompaction() error {
	ack := make(chan error, 1)
	j.lossEvents <- indexObservationLossRequest{kind: "finish_compaction", ack: ack}
	return <-ack
}

func (j *indexObservationJournal) finishCompactionOwned() error {
	if j.pendingCompaction == nil {
		return nil
	}
	if err := j.persistLossState(j.losses, nil); err != nil {
		j.errorValue.Store("loss_summary_write_failed")
		return err
	}
	j.pendingCompaction = nil
	j.lossDurable = lossTotal(j.losses)
	j.lossDirty = false
	j.publishLossSnapshotOwned()
	return nil
}

func (j *indexObservationJournal) resolvePendingCompaction() error {
	published := j.publishedLoss.Load()
	var pending *indexObservationPendingCompaction
	if published != nil {
		pending = published.Pending
	}
	if pending == nil {
		return nil
	}
	target := &j.ticks
	if pending.Kind == "gap" {
		target = &j.gaps
	}
	if target.records > target.recordLimit || target.bytes > target.byteLimit {
		plan, err := prepareIndexObservationCompaction(target, pending.Kind)
		if err != nil {
			return err
		}
		if err := commitIndexObservationCompaction(target, plan); err != nil {
			return err
		}
	}
	return j.finishCompaction()
}

func (j *indexObservationJournal) run() {
	defer close(j.done)
	for event := range j.events {
		target := &j.ticks
		if event.kind == "gap" {
			target = &j.gaps
		}
		if err := j.append(target, event.data); err != nil {
			j.errorValue.Store("journal_write_failed")
			log.Printf("TERMINAL WARNING: index observation journal %s failed: %v", event.kind, err)
		}
	}
	_ = j.ticks.file.Sync()
	_ = j.gaps.file.Sync()
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()
}

func (j *indexObservationJournal) close() {
	if j == nil {
		return
	}
	close(j.events)
	<-j.done
	if j.lossEvents != nil {
		close(j.lossEvents)
		<-j.lossDone
	}
}

func (j *indexObservationJournal) errorClass() string {
	if j == nil {
		return "journal_unavailable"
	}
	value, _ := j.errorValue.Load().(string)
	return value
}

func (j *indexObservationJournal) lossFullyDurable() bool {
	if j == nil {
		return false
	}
	published := j.publishedLoss.Load()
	if published == nil || published.Dirty || published.Pending != nil || published.DroppedRecords != published.DurableRecords {
		return false
	}
	for slot := range j.fallbackLoss {
		summary, ok := j.fallbackLoss[slot].load()
		if ok && summary.Count > published.FallbackStaged[slot] {
			return false
		}
	}
	return true
}

type indexObservationCollector struct {
	mu             sync.RWMutex
	bootID         string
	jobStartedAtMS int64
	now            observationClock
	nextRevision   uint64
	targets        map[string]*indexObservationTargetState
	recent         []indexObservationTick
	gaps           []indexObservationGap
	gapHistory     []indexObservationGap
	journal        *indexObservationJournal
	boundaryPath   string
	lastError      string
	failures       uint64
}

func ceilUnixNanoToMillis(ns int64) int64 {
	q := ns / int64(time.Millisecond)
	if ns%int64(time.Millisecond) != 0 {
		q++
	}
	return q
}

func newIndexObservationCollector(dir string, now observationClock, bootID string, limits ...int64) *indexObservationCollector {
	if now == nil {
		now = time.Now
	}
	return newIndexObservationCollectorStartedAt(dir, now, bootID, now(), limits...)
}

func newIndexObservationCollectorStartedAt(dir string, now observationClock, bootID string, jobStartedAt time.Time, limits ...int64) *indexObservationCollector {
	if bootID == "" {
		bootID = newProcessBootID()
	}
	tickRecords := indexObservationTickRecordLimit
	tickBytes := indexObservationTickByteLimit
	gapRecords := indexObservationGapRecordLimit
	gapBytes := indexObservationGapByteLimit
	if len(limits) == 4 {
		tickRecords = int(limits[0])
		tickBytes = limits[1]
		gapRecords = int(limits[2])
		gapBytes = limits[3]
	}
	started := ceilUnixNanoToMillis(jobStartedAt.UnixNano())
	boundaryPath := filepath.Join(dir, "process-boundary-v1.json")
	previousBoundary, boundaryErr := loadIndexObservationProcessBoundary(boundaryPath)
	collector := &indexObservationCollector{
		bootID: bootID, jobStartedAtMS: started, now: now, targets: make(map[string]*indexObservationTargetState),
		boundaryPath: boundaryPath,
	}
	for _, support := range indexObservationSupportTable {
		collector.targets[support.Upcode] = &indexObservationTargetState{openGap: &indexObservationGap{Classification: "index", Upcode: support.Upcode, StartedAtMS: started, Reason: "awaiting_subscription", Binding: indexObservationBinding{ProcessBootID: bootID}}}
	}
	anchors, anchorErr := loadLastIndexObservationTicks(filepath.Join(dir, "ticks-v1.jsonl"))
	recoveredGaps, gapHistory, gapErr := loadRecentIndexObservationGaps(filepath.Join(dir, "gaps-v1.jsonl"))
	journal, err := newIndexObservationJournal(dir, tickRecords, tickBytes, gapRecords, gapBytes)
	if err != nil {
		collector.lastError = "journal_open_failed"
		collector.failures++
		log.Printf("TERMINAL WARNING: index observation collector persistence unavailable: %v", err)
	} else {
		collector.journal = journal
		boundary := indexObservationProcessBoundary{Schema: 1, UncertaintyBootID: bootID, UncertaintyStartedMS: started}
		if previousBoundary != nil {
			boundary = *previousBoundary
			ended := started
			endBinding := indexObservationBinding{ProcessBootID: bootID}
			gap := indexObservationGap{
				Classification: "index", StartedAtMS: previousBoundary.UncertaintyStartedMS, EndedAtMS: &ended,
				Reason: "unconfirmed_process_memory", Binding: indexObservationBinding{ProcessBootID: previousBoundary.UncertaintyBootID},
				EndBinding: &endBinding,
			}
			for _, support := range indexObservationSupportTable {
				gap.Upcode = support.Upcode
				collector.appendGapLocked(gap)
				if !journal.enqueue("gap", gap) {
					collector.lastError = "uncertainty_gap_journal_unavailable"
					collector.failures++
				}
			}
		}
		if boundaryErr != nil {
			collector.lastError = "process_boundary_recovery_failed"
			collector.failures++
			log.Printf("TERMINAL WARNING: index observation process boundary recovery failed: %v", boundaryErr)
		} else if err := storeIndexObservationProcessBoundary(boundaryPath, boundary); err != nil {
			collector.lastError = "process_boundary_write_failed"
			collector.failures++
			log.Printf("TERMINAL WARNING: index observation process boundary write failed: %v", err)
		}
		if gapErr != nil {
			collector.lastError = "gap_recovery_failed"
			collector.failures++
			log.Printf("TERMINAL WARNING: index observation durable gap recovery failed: %v", gapErr)
		} else {
			processUncertainty := collector.gaps
			collector.gaps = recoveredGaps
			collector.gapHistory = gapHistory
			for _, gap := range processUncertainty {
				collector.appendGapLocked(gap)
			}
		}
		if anchorErr != nil {
			collector.lastError = "anchor_recovery_failed"
			collector.failures++
			log.Printf("TERMINAL WARNING: index observation durable anchor recovery failed: %v", anchorErr)
		} else {
			for _, anchor := range anchors {
				endedAtMS := started
				if endedAtMS < anchor.ReceivedAtMS {
					endedAtMS = anchor.ReceivedAtMS
				}
				gap := indexObservationGap{
					Classification: "index", Upcode: anchor.Upcode, StartedAtMS: anchor.ReceivedAtMS,
					EndedAtMS: &endedAtMS, Reason: "process_restart", Binding: anchor.Binding,
				}
				collector.appendGapLocked(gap)
				if !journal.enqueue("gap", gap) {
					collector.lastError = "restart_gap_journal_unavailable"
					collector.failures++
				}
			}
		}
	}
	return collector
}

func (c *indexObservationCollector) close() {
	if c != nil {
		c.journal.close()
		if c.journal != nil && c.boundaryPath != "" && c.journal.lossFullyDurable() && c.journal.errorClass() == "" {
			if err := os.Remove(c.boundaryPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("TERMINAL WARNING: index observation clean-boundary removal failed: %v", err)
			}
		}
	}
}

func (c *indexObservationCollector) BeginGeneration(shardID int, generation uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	startedAtMS := ceilUnixNanoToMillis(c.now().UnixNano())
	for upcode, target := range c.targets {
		target.binding = indexObservationBinding{ProcessBootID: c.bootID, ShardID: shardID, SocketGeneration: generation}
		target.generationStartedAtMS = startedAtMS
		target.registrationPreparedAtMS = 0
		target.registrationConfirmed = false
		target.registrationAnswered = false
		target.registeredAtMS = 0
		target.lastError = ""
		if target.openGap == nil {
			target.openGap = &indexObservationGap{Classification: "index", Upcode: upcode, StartedAtMS: ceilUnixNanoToMillis(c.now().UnixNano()), Reason: "socket_generation_started", Binding: target.binding}
		} else if target.openGap.Binding.SocketGeneration == 0 {
			target.openGap.Binding = target.binding
		}
	}
	if c.lastError == "owner_socket_absent" || c.lastError == "registration_binding_mismatch" {
		c.lastError = ""
	}
}

func (c *indexObservationCollector) PrepareRegistration(shardID int, generation uint64, sub Sub) uint64 {
	if c == nil || sub.TrCd != indexObservationTR || !supportedIndexUpcode(sub.TrKey) {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextRevision++
	target := c.targets[sub.TrKey]
	target.binding = indexObservationBinding{ProcessBootID: c.bootID, ShardID: shardID, SocketGeneration: generation, RegistrationRevision: c.nextRevision}
	target.registrationConfirmed = false
	target.registrationAnswered = false
	target.registeredAtMS = 0
	target.lastError = ""
	target.registrationPreparedAtMS = ceilUnixNanoToMillis(c.now().UnixNano())
	target.firstFrameAfterRegistrationMS = 0
	if target.openGap != nil && target.openGap.Binding.RegistrationRevision == 0 {
		target.openGap.Binding = target.binding
	}
	return c.nextRevision
}

func (c *indexObservationCollector) MarkRegistrationWriteError(upcode, reason string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if target := c.targets[upcode]; target != nil {
		target.lastError = reason
	}
	c.failures++
	log.Printf("TERMINAL WARNING: index observation registration %s failed: %s", upcode, reason)
}

func (c *indexObservationCollector) MarkSubscriptionResult(generation uint64, upcode, responseCode, responseMessage string, observedAt time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.TrimSpace(upcode) == "" {
		// LS never echoes tr_key in an ACK. ACKs on one socket follow the send
		// order, and the header still names IJ_, so attribute this ACK to the
		// earliest registration of this generation that has not been answered.
		upcode = c.nextUnansweredUpcodeLocked(generation)
		if upcode == "" {
			c.lastError = "subscription_ack_unmatched"
			c.failures++
			log.Printf("TERMINAL WARNING: keyless index observation ACK has no pending registration in generation %d", generation)
			return
		}
	}
	if !supportedIndexUpcode(upcode) {
		c.lastError = "subscription_ack_identity_missing"
		c.failures++
		log.Printf("TERMINAL WARNING: index observation subscription ACK has unsupported or missing upcode=%q", upcode)
		return
	}
	target := c.targets[upcode]
	target.registrationAnswered = true
	if target.binding.SocketGeneration != generation || target.binding.RegistrationRevision == 0 {
		c.lastError = "registration_binding_mismatch"
		c.failures++
		log.Printf("TERMINAL WARNING: index observation subscription ACK binding mismatch upcode=%s generation=%d", upcode, generation)
		return
	}
	if responseCode != registerOK {
		target.lastError = "subscription_rejected"
		c.failures++
		log.Printf("TERMINAL WARNING: index observation subscription rejected upcode=%s rsp_cd=%s rsp_msg=%q", upcode, responseCode, responseMessage)
		return
	}
	target.registrationConfirmed = true
	target.registeredAtMS = ceilUnixNanoToMillis(observedAt.UnixNano())
	target.lastError = ""
}

// nextUnansweredUpcodeLocked returns the registration of this generation with
// the lowest revision that has not received an ACK yet. Caller holds c.mu.
func (c *indexObservationCollector) nextUnansweredUpcodeLocked(generation uint64) string {
	best := ""
	var bestRevision uint64
	for upcode, target := range c.targets {
		if target.binding.SocketGeneration != generation || target.binding.RegistrationRevision == 0 || target.registrationAnswered {
			continue
		}
		if best == "" || target.binding.RegistrationRevision < bestRevision {
			best, bestRevision = upcode, target.binding.RegistrationRevision
		}
	}
	return best
}

func appendBoundedTick(items []indexObservationTick, value indexObservationTick) []indexObservationTick {
	items = append(items, value)
	if len(items) > indexObservationRecentRecordLimit {
		copy(items, items[len(items)-indexObservationRecentRecordLimit:])
		items = items[:indexObservationRecentRecordLimit]
	}
	return items
}

func appendBoundedGap(items []indexObservationGap, value indexObservationGap) []indexObservationGap {
	items = append(items, value)
	if len(items) > indexObservationRecentGapLimit {
		copy(items, items[len(items)-indexObservationRecentGapLimit:])
		items = items[:indexObservationRecentGapLimit]
	}
	return items
}

func (c *indexObservationCollector) appendGapLocked(value indexObservationGap) {
	if len(c.gaps) == indexObservationRecentGapLimit {
		removed := c.gaps[0]
		summary := removed
		summary.Reason = "gap_history_omitted"
		summary.LostRecords = 0
		byCode := make(map[string]indexObservationGap, len(c.gapHistory)+1)
		for _, existing := range c.gapHistory {
			byCode[existing.Upcode] = existing
		}
		mergeIndexObservationGapSummary(byCode, removed.Upcode, summary, 1)
		c.gapHistory = c.gapHistory[:0]
		for _, item := range byCode {
			c.gapHistory = append(c.gapHistory, item)
		}
		sort.Slice(c.gapHistory, func(i, k int) bool { return c.gapHistory[i].Upcode < c.gapHistory[k].Upcode })
	}
	c.gaps = appendBoundedGap(c.gaps, value)
}

func parsePositiveDecimal(raw string) bool {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	return err == nil && value > 0
}

func parseNonNegativeInt(raw string) (int64, bool) {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	return value, err == nil && value >= 0
}

func providerAtKST(tradingDate, providerTime string) (int64, bool) {
	if len(tradingDate) != 8 || len(providerTime) != 6 {
		return 0, false
	}
	parsed, err := time.ParseInLocation("20060102 150405", tradingDate+" "+providerTime, kstZone)
	if err != nil {
		return 0, false
	}
	return parsed.UnixMilli(), true
}

func addReason(reasons []string, reason string) []string {
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func (c *indexObservationCollector) closeGapLocked(target *indexObservationTargetState, endedAtMS int64) {
	if target.openGap == nil {
		return
	}
	gap := *target.openGap
	gap.EndedAtMS = &endedAtMS
	c.appendGapLocked(gap)
	if c.journal == nil || !c.journal.enqueue("gap", gap) {
		c.lastError = "gap_journal_unavailable"
		c.failures++
	}
	target.openGap = nil
}

func (c *indexObservationCollector) RecordFrame(generation uint64, header, body map[string]any, session SessionState, receivedAt time.Time) bool {
	if c == nil {
		return false
	}
	upcode := strings.TrimSpace(toStr(body["upcode"]))
	if !supportedIndexUpcode(upcode) || strings.TrimSpace(toStr(header["tr_key"])) != upcode {
		c.mu.Lock()
		c.lastError = "unsupported_or_mismatched_upcode"
		c.failures++
		c.mu.Unlock()
		return false
	}
	receivedAtMS := ceilUnixNanoToMillis(receivedAt.UnixNano())
	providerTime := strings.TrimSpace(toStr(body["time"]))
	c.mu.Lock()
	defer c.mu.Unlock()
	target := c.targets[upcode]
	registrationConfirmed := target.registrationConfirmed && target.binding.SocketGeneration == generation
	reasons := make([]string, 0, 4)
	if !registrationConfirmed {
		reasons = addReason(reasons, "registration_unconfirmed")
	}
	var tradingDate *string
	var providerMS, distanceMS *int64
	if source, err := undatedKSTSourceTime(providerTime, receivedAt); err == nil {
		date := source.In(kstZone).Format("20060102")
		tradingDate = &date
		// A late previous-day frame must not roll the current-day state back.
		if target.lastTradingDate == "" || date > target.lastTradingDate {
			target.lastProviderAtMS = 0
			target.lastVolume = 0
			target.hasLastVolume = false
			target.lastTradingDate = date
		}
		value := source.UnixMilli()
		providerMS = &value
		distance := receivedAtMS - value
		distanceMS = &distance
		if target.lastProviderAtMS > 0 && value < target.lastProviderAtMS {
			reasons = addReason(reasons, "provider_time_regressed")
		}
		if date >= target.lastTradingDate {
			target.lastProviderAtMS = value
		}
	} else {
		reasons = addReason(reasons, "provider_time_invalid")
	}
	var sessionSegment *string
	if supportedIndexSession(session.KrxPhase) {
		segment := session.KrxPhase
		sessionSegment = &segment
	} // Unknown session metadata does not contaminate the received observation.
	volume, volumeOK := parseNonNegativeInt(toStr(body["volume"]))
	if volumeOK {
		if target.hasLastVolume && volume < target.lastVolume {
			reasons = addReason(reasons, "volume_decreased")
		}
		if tradingDate == nil || *tradingDate >= target.lastTradingDate {
			target.lastVolume = volume
			target.hasLastVolume = true
		}
	}
	if !parsePositiveDecimal(toStr(body["jisu"])) {
		reasons = addReason(reasons, "jisu_invalid")
	}
	var arrivalInterval *int64
	if target.lastReceivedMS > 0 {
		interval := receivedAtMS - target.lastReceivedMS
		arrivalInterval = &interval
	}
	target.lastReceivedMS = receivedAtMS
	var sharedSocketRegistrationDelay *int64
	if target.generationStartedAtMS > 0 && target.registrationPreparedAtMS >= target.generationStartedAtMS {
		delay := target.registrationPreparedAtMS - target.generationStartedAtMS
		sharedSocketRegistrationDelay = &delay
	}
	firstFrame := registrationConfirmed && target.firstFrameAfterRegistrationMS == 0
	if firstFrame {
		target.firstFrameAfterRegistrationMS = receivedAtMS
		c.closeGapLocked(target, receivedAtMS)
	}
	eligible := registrationConfirmed && parsePositiveDecimal(toStr(body["jisu"])) && len(reasons) == 0
	firstEligible := eligible && target.firstEligibleAfterActivationMS == 0
	if firstEligible {
		target.firstEligibleAfterActivationMS = receivedAtMS
	}
	record := indexObservationTick{
		Classification: "index", RegistrationID: target.binding.RegistrationRevision, Upcode: upcode,
		TradingDate: tradingDate, ReceivedAtMS: receivedAtMS, ProviderTime: providerTime,
		ProviderAtKSTMS: providerMS, ProviderTimeDistanceMS: distanceMS, ArrivalIntervalMS: arrivalInterval,
		SharedSocketRegistrationDelayMS: sharedSocketRegistrationDelay,
		SessionSegment:                  sessionSegment, Binding: target.binding,
		RegistrationConfirmedBefore: registrationConfirmed, FirstFrameAfterRegistration: firstFrame,
		FirstEligibleAfterJobActivation: firstEligible, Jisu: toStr(body["jisu"]), CVolume: toStr(body["cvolume"]),
		Volume: toStr(body["volume"]), Value: toStr(body["value"]), Contaminated: len(reasons) > 0,
		ContaminationReasons: reasons, FreshnessVerdict: "not_evaluated",
	}
	c.recent = appendBoundedTick(c.recent, record)
	if c.journal == nil || !c.journal.enqueue("tick", record) {
		c.lastError = "tick_journal_unavailable"
		c.failures++
	}
	return true
}

func (c *indexObservationCollector) EndGeneration(shardID int, generation uint64, reason string, endedAt time.Time) {
	if c == nil {
		return
	}
	endedAtMS := ceilUnixNanoToMillis(endedAt.UnixNano())
	c.mu.Lock()
	defer c.mu.Unlock()
	for upcode, target := range c.targets {
		if target.binding.ShardID != shardID || target.binding.SocketGeneration != generation {
			continue
		}
		if target.openGap == nil {
			target.openGap = &indexObservationGap{Classification: "index", Upcode: upcode, StartedAtMS: endedAtMS, Reason: reason, Binding: target.binding}
		}
		target.registrationConfirmed = false
	}
}

func (c *indexObservationCollector) MarkOwnerSocketAbsent() {
	if c == nil {
		return
	}
	c.mu.Lock()
	alreadyAbsent := c.lastError == "owner_socket_absent"
	c.lastError = "owner_socket_absent"
	for _, target := range c.targets {
		target.lastError = "owner_socket_absent"
	}
	if !alreadyAbsent {
		c.failures++
	}
	c.mu.Unlock()
	if !alreadyAbsent {
		log.Printf("TERMINAL WARNING: index observation owner socket absent; existing feed paths continue")
	}
}

// hasIndexObservationOwner reports whether a live LS system shard still owns
// the index observation sidecar. A rebuild failure while such a shard remains
// is not an owner-absent event.
func hasIndexObservationOwner(shards []*Shard) bool {
	for _, shard := range shards {
		if shard != nil && shard.system && !shard.isKIS() && shard.indexObservations != nil {
			return true
		}
	}
	return false
}

func copyTicksForCodes(records []indexObservationTick, codes map[string]bool) []indexObservationTick {
	out := make([]indexObservationTick, 0, len(records))
	for _, record := range records {
		if codes[record.Upcode] {
			out = append(out, record)
		}
	}
	return out
}

func copyGapsForCodes(records []indexObservationGap, states map[string]*indexObservationTargetState, codes map[string]bool) []indexObservationGap {
	out := make([]indexObservationGap, 0, len(records)+len(states))
	for _, record := range records {
		if codes[record.Upcode] {
			out = append(out, record)
		}
	}
	for code, state := range states {
		if codes[code] && state.openGap != nil {
			out = append(out, *state.openGap)
		}
	}
	return out
}

func (c *indexObservationCollector) Health(codes []string) map[string]any {
	if c == nil {
		return map[string]any{"observation_schema": indexObservationWireSchema, "observation_classification": "index", "observation_status": "unavailable"}
	}
	wanted := make(map[string]bool)
	for _, code := range codes {
		if supportedIndexUpcode(code) {
			wanted[code] = true
		}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	status := "ok"
	errorClass := c.lastError
	if c.journal == nil || c.journal.errorClass() != "" || errorClass != "" {
		status = "degraded"
		if errorClass == "" && c.journal != nil {
			errorClass = c.journal.errorClass()
		}
	}
	for code := range wanted {
		target := c.targets[code]
		if target != nil && !target.registrationConfirmed {
			if status == "ok" {
				status = "unavailable"
			}
			if target.lastError != "" {
				errorClass = target.lastError
			} else if errorClass == "" {
				errorClass = "registration_unconfirmed"
			}
		}
	}
	stateRows := make([]map[string]any, 0, len(wanted))
	var droppedRecords uint64
	durableLosses := []indexObservationGap(nil)
	if c.journal != nil {
		// The query reads one immutable publication. It never inspects worker
		// maps or waits for the persistence owner while holding c.mu.
		durableLosses, droppedRecords = c.journal.publicLossSnapshot()
	}
	keys := make([]string, 0, len(wanted))
	for code := range wanted {
		keys = append(keys, code)
	}
	sort.Strings(keys)
	for _, code := range keys {
		target := c.targets[code]
		var sharedSocketRegistrationDelay any
		if target.generationStartedAtMS > 0 && target.registrationPreparedAtMS >= target.generationStartedAtMS {
			sharedSocketRegistrationDelay = target.registrationPreparedAtMS - target.generationStartedAtMS
		}
		stateRows = append(stateRows, map[string]any{
			"upcode": code, "registration_confirmed": target.registrationConfirmed,
			"registration_id":                           target.binding.RegistrationRevision,
			"shared_socket_registration_delay_ms":       sharedSocketRegistrationDelay,
			"first_frame_after_registration_at_ms":      target.firstFrameAfterRegistrationMS,
			"first_eligible_after_job_activation_at_ms": target.firstEligibleAfterActivationMS,
			"last_received_at_ms":                       target.lastReceivedMS, "last_error_class": target.lastError,
		})
	}
	visibleGaps := make([]indexObservationGap, 0, len(c.gapHistory)+len(durableLosses)+len(c.gaps))
	visibleGaps = append(visibleGaps, c.gapHistory...)
	visibleGaps = append(visibleGaps, durableLosses...)
	visibleGaps = append(visibleGaps, c.gaps...)
	return map[string]any{
		"observation_schema":             indexObservationWireSchema,
		"observation_classification":     "index",
		"observation_status":             status,
		"observation_last_error_class":   errorClass,
		"observation_failures":           c.failures,
		"observation_dropped_records":    droppedRecords,
		"job_start_boundary":             "process_boot",
		"job_started_at_ms":              c.jobStartedAtMS,
		"supported_observation_windows":  indexObservationSupportTable,
		"unsupported_observation_policy": "reject",
		"measurement_disclaimer":         "observed behavior is not a provider guarantee; no freshness threshold or verified verdict is emitted",
		"observations":                   copyTicksForCodes(c.recent, wanted),
		"observation_gaps":               copyGapsForCodes(visibleGaps, c.targets, wanted),
		"index_observation_targets":      stateRows,
	}
}

func (c *indexObservationCollector) String() string {
	if c == nil {
		return "index observation collector unavailable"
	}
	return fmt.Sprintf("index observation collector boot=%s started_ms=%d", c.bootID, c.jobStartedAtMS)
}
