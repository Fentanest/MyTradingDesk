package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

const (
	socketJournalSchema = "socket-journal-v1"
	socketJournalPrefix = "socket-events-"
	socketJournalSuffix = ".jsonl"
	socketJournalDay    = "20060102"
)

type socketJournalEvent struct {
	Schema           string  `json:"schema"`
	Event            string  `json:"event"`
	AtUnixMS         int64   `json:"at_unix_ms"`
	AtKST            string  `json:"at_kst"`
	ProcessBootID    string  `json:"process_boot_id"`
	Revision         string  `json:"image_revision,omitempty"`
	ShardID          *int    `json:"shard_id,omitempty"`
	Provider         string  `json:"provider,omitempty"`
	Market           string  `json:"market,omitempty"`
	KeyID            string  `json:"key_id,omitempty"`
	SocketGeneration *uint64 `json:"socket_generation,omitempty"`
	Intentional      bool    `json:"intentional"`
	ConnectMS        *int64  `json:"connect_ms,omitempty"`
	DelayMS          *int64  `json:"delay_ms,omitempty"`
	WaitingShards    int64   `json:"waiting_shards,omitempty"`
	ErrorClass       string  `json:"error_class,omitempty"`
	Error            string  `json:"error,omitempty"`
	TRID             string  `json:"tr_id,omitempty"`
	MsgCD            string  `json:"msg_cd,omitempty"`
	Msg1             string  `json:"msg1,omitempty"`
	*socketJournalDisconnect
	*socketJournalVIProbe
	*socketJournalRegistration
}

// socketJournalVIProbe carries the D543 read-only VI probe fields.
type socketJournalVIProbe struct {
	VIProbe    bool   `json:"vi_probe"`
	TRKey      string `json:"tr_key,omitempty"`
	RtCd       string `json:"rt_cd,omitempty"`
	FieldCount *int   `json:"field_count,omitempty"`
	BsopDate   string `json:"bsop_date,omitempty"`
	MksIscd    string `json:"mksc_shrn_iscd,omitempty"`
	VICls      string `json:"vi_cls_code,omitempty"`
	CntgVIHour string `json:"cntg_vi_hour,omitempty"`
	VICnclHour string `json:"vi_cncl_hour,omitempty"`
	VIKind     string `json:"vi_kind_code,omitempty"`
	ExchCls    string `json:"exch_cls_code,omitempty"`
	EtpYN      string `json:"etp_yn,omitempty"`
	// Reactive probe lifecycle fields (event vi_probe_reactive).
	ReactiveAction string `json:"action,omitempty"`
	Reason         string `json:"reason,omitempty"`
	HeldMS         *int64 `json:"held_ms,omitempty"`
}

type socketJournalDisconnect struct {
	CloseCode        *int                  `json:"close_code"`
	CloseText        string                `json:"close_text"`
	ConnectedMS      int64                 `json:"connected_ms"`
	LastReadUnixMS   *int64                `json:"last_read_unix_ms"`
	LastReadTR       string                `json:"last_read_tr_cd"`
	FrameHandleMaxUS int64                 `json:"frame_handle_max_us"`
	FrameHandleMaxAt *int64                `json:"frame_handle_max_at_unix_ms"`
	FrameHandleMaxTR string                `json:"frame_handle_max_tr_cd"`
	ReadGapMaxUS     int64                 `json:"read_gap_max_us"`
	Registered       int64                 `json:"registered"`
	Probe            subscriptionProbeWire `json:"probe"`
	KISPongUnixMS    *int64                `json:"last_kis_pingpong_unix_ms"`
}

type socketJournalRegistration struct {
	Complete     bool           `json:"writes_complete"`
	Sent         int            `json:"sent"`
	Total        int            `json:"total"`
	SentByTR     map[string]int `json:"sent_by_tr"`
	Acknowledged int64          `json:"acknowledged_at_summary"`
	Failed       int            `json:"failed"`
	Refused      int64          `json:"refused"`
}

type socketJournal struct {
	dir       string
	bootID    string
	days      int
	maxBytes  int64
	queue     chan socketJournalEvent
	done      chan struct{}
	dropped   atomic.Uint64
	written   atomic.Uint64
	lastError atomic.Pointer[string]
}

type socketJournalHealth struct {
	Dir       string `json:"dir"`
	LastError string `json:"last_error"`
	Dropped   uint64 `json:"dropped"`
	Written   uint64 `json:"written"`
}

func startSocketJournal(ctx context.Context, cfg Config, bootID string, startedAt time.Time) *socketJournal {
	j := &socketJournal{
		dir: cfg.SocketJournalDir, bootID: bootID, days: cfg.SocketJournalDays, maxBytes: cfg.SocketJournalMaxBytes,
		queue: make(chan socketJournalEvent, 256), done: make(chan struct{}),
	}
	j.emit(startedAt, socketJournalEvent{Event: "process_start", Revision: buildRevision})
	go j.run(ctx)
	return j
}

func (j *socketJournal) health() socketJournalHealth {
	if j == nil {
		return socketJournalHealth{}
	}
	status := socketJournalHealth{Dir: j.dir, Dropped: j.dropped.Load(), Written: j.written.Load()}
	if err := j.lastError.Load(); err != nil {
		status.LastError = *err
	}
	return status
}

// Producers never wait for filesystem I/O, queue space, or shutdown.
func (j *socketJournal) emit(at time.Time, event socketJournalEvent) {
	if j == nil {
		return
	}
	event.Schema, event.ProcessBootID = socketJournalSchema, j.bootID
	event.AtUnixMS = at.UnixMilli()
	select {
	case j.queue <- event:
	default:
		j.dropped.Add(1)
	}
}

func (j *socketJournal) run(ctx context.Context) {
	defer close(j.done)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case event := <-j.queue:
			j.write(event)
		case now := <-ticker.C:
			j.recordError(j.prune(now, 0))
		case <-ctx.Done():
			// Drain queued events even when the queue was too full for a stop
			// marker. Never close the channel while a shard can still emit.
			for n := len(j.queue); n > 0; n-- {
				j.write(<-j.queue)
			}
			return
		}
	}
}

func (j *socketJournal) recordError(err error) {
	if err == nil {
		return
	}
	// Filesystem paths/filenames embedded in an error need not reach health.
	message := "journal_write_failed"
	switch {
	case errors.Is(err, os.ErrPermission):
		message = "permission_denied"
	case errors.Is(err, syscall.ENOSPC):
		message = "no_space"
	case errors.Is(err, os.ErrNotExist):
		message = "path_missing"
	case errors.Is(err, syscall.ENOTDIR):
		message = "not_a_directory"
	}
	j.lastError.Store(&message)
}

func (j *socketJournal) write(event socketJournalEvent) {
	if err := j.append(event); err != nil {
		j.recordError(err)
		j.dropped.Add(1)
		return
	}
	j.written.Add(1)
}

func (j *socketJournal) append(event socketJournalEvent) error {
	now := time.Now()
	at := time.UnixMilli(event.AtUnixMS).In(kstZone)
	event.AtKST = at.Format("2006-01-02T15:04:05.000Z07:00")
	line, err := json.Marshal(event)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if int64(len(line)) > j.maxBytes || at.Format(socketJournalDay) < j.cutoff(now) {
		return errors.New("event outside journal retention limits")
	}
	if err := os.MkdirAll(j.dir, 0o700); err != nil {
		return err
	}
	if err := j.prune(now, int64(len(line))); err != nil {
		return err
	}
	path := filepath.Join(j.dir, socketJournalPrefix+at.Format(socketJournalDay)+socketJournalSuffix)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if n, err := file.Write(line); err != nil {
		// Avoid splicing the next event onto a partial write.
		if n != 0 {
			if end, seekErr := file.Seek(0, io.SeekEnd); seekErr == nil {
				_ = file.Truncate(end - int64(n))
			}
		}
		_ = file.Close()
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func (j *socketJournal) cutoff(now time.Time) string {
	return now.In(kstZone).AddDate(0, 0, 1-j.days).Format(socketJournalDay)
}

// ReadDir returns name order, which is chronological for these KST filenames.
func (j *socketJournal) prune(now time.Time, incoming int64) error {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return err
	}
	type dayFile struct {
		name string
		day  string
		size int64
	}
	cutoff := j.cutoff(now)
	var files []dayFile
	total := incoming
	for _, entry := range entries {
		day, ok := strings.CutPrefix(entry.Name(), socketJournalPrefix)
		day, suffix := strings.CutSuffix(day, socketJournalSuffix)
		if !ok || !suffix || !entry.Type().IsRegular() {
			continue
		}
		if _, err := time.Parse(socketJournalDay, day); err != nil || len(day) != 8 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files = append(files, dayFile{entry.Name(), day, info.Size()})
		total += info.Size()
	}
	for _, file := range files {
		if file.day >= cutoff && total <= j.maxBytes {
			break
		}
		if err := os.Remove(filepath.Join(j.dir, file.name)); err != nil {
			return err
		}
		total -= file.size
	}
	return nil
}

func (s *Shard) journalEvent(kind string) socketJournalEvent {
	provider := providerLS
	if s.isKIS() {
		provider = providerKIS
	}
	// Only internally numbered key labels are allowed in the journal.
	keyID := ""
	if index, ok := strings.CutPrefix(s.keyID, provider+":"); ok {
		if n, err := strconv.Atoi(index); err == nil && n >= 0 {
			keyID = provider + ":" + strconv.Itoa(n)
		}
	}
	market, _ := s.journalMarket.Load().(string)
	if market == "" {
		market = "kr"
	}
	return socketJournalEvent{Event: kind, ShardID: &s.id, Provider: provider, Market: market, KeyID: keyID}
}

func (s *Shard) journalConnectFailed(ctx context.Context, start time.Time, err error) {
	if s.socketJournal == nil || err == nil {
		return
	}
	event := s.journalEvent("connect_failed")
	event.Intentional = ctx.Err() != nil
	event.ErrorClass = generationEndReason(ctx, err)
	switch {
	case errors.Is(err, errLSInvalidToken):
		event.ErrorClass = "ls_token_rejected"
	case errors.Is(err, errKISApproval):
		event.ErrorClass = "kis_approval_failed"
	}
	event.Error = socketJournalError(err, event.ErrorClass)
	at := time.Now()
	ms := at.Sub(start).Milliseconds()
	event.ConnectMS = &ms
	s.socketJournal.emit(at, event)
}

type socketJournalConnection struct {
	journal     *socketJournal
	base        socketJournalEvent
	connectedAt time.Time
	// Reader-owned. The supervisor snapshots after the reader exits.
	lastRead    time.Time
	lastTR      string
	readGapMax  time.Duration
	kisPingPong time.Time
	handleMax   time.Duration
	handleMaxAt time.Time
	handleMaxTR string
	// Read responses belong to this connection even if its writer exits late.
	registered   atomic.Int64
	acknowledged atomic.Int64
	refused      atomic.Int64
}

func (s *Shard) journalConnected(generation uint64, connectedAt, dialAt time.Time) *socketJournalConnection {
	if s.socketJournal == nil {
		return nil
	}
	base := s.journalEvent("connect_ok")
	base.SocketGeneration = &generation
	ms := connectedAt.Sub(dialAt).Milliseconds()
	event := base
	event.ConnectMS = &ms
	s.socketJournal.emit(connectedAt, event)
	return &socketJournalConnection{journal: s.socketJournal, base: base, connectedAt: connectedAt}
}

func (c *socketJournalConnection) read(at time.Time, tr string) {
	if c == nil {
		return
	}
	c.lastRead, c.lastTR = at, tr
}

func (c *socketJournalConnection) handled(start, end time.Time) {
	if elapsed := end.Sub(start); elapsed > c.handleMax {
		c.handleMax, c.handleMaxAt, c.handleMaxTR = elapsed, c.lastRead, c.lastTR
	}
}

// Accept only provider TR names already known to the feed, even on a broken
// frame. Never copy arbitrary broker data into the TR field.
func socketJournalTR(tr string) string {
	if isKISTR(tr) || tradeTRs[tr] || quoteTRs[tr] || accountTRs[tr] ||
		auctionIndicationTRs[tr] || tr == indexObservationTR || tr == usIndexTR {
		return tr
	}
	return ""
}

func socketJournalUnixMS(at time.Time) *int64 {
	if at.IsZero() {
		return nil
	}
	ms := at.UnixMilli()
	return &ms
}

func (c *socketJournalConnection) disconnected(at time.Time, err error, registered int64, probe subscriptionProbeWire, intentional bool, class string) {
	event := c.base
	event.Event = "disconnect"
	event.Intentional, event.ErrorClass = intentional, class
	event.socketJournalDisconnect = &socketJournalDisconnect{
		ConnectedMS: at.Sub(c.connectedAt).Milliseconds(), LastReadUnixMS: socketJournalUnixMS(c.lastRead),
		LastReadTR: c.lastTR, ReadGapMaxUS: c.readGapMax.Microseconds(), Registered: registered,
		FrameHandleMaxUS: c.handleMax.Microseconds(), FrameHandleMaxAt: socketJournalUnixMS(c.handleMaxAt),
		FrameHandleMaxTR: c.handleMaxTR, Probe: probe, KISPongUnixMS: socketJournalUnixMS(c.kisPingPong),
	}
	event.Error = socketJournalError(err, class)
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		event.CloseCode = &closeErr.Code
		if closeErr.Text != "" {
			event.CloseText = classifyHandshakeReject([]byte(closeErr.Text))
			if event.CloseText == "unknown" {
				event.CloseText = "broker close reason withheld"
			}
		}
	}
	if errors.Is(err, errLSInvalidToken) {
		event.ErrorClass = "ls_token_rejected"
		failed := event
		failed.Event = "connect_failed"
		failed.socketJournalDisconnect = nil
		c.journal.emit(at, failed)
	}
	c.journal.emit(at, event)
}

func (c *socketJournalConnection) registration(sent map[Sub]struct{}, total, failed int, complete bool) {
	counts := make(map[string]int)
	for sub := range sent {
		counts[sub.TrCd]++
	}
	event := c.base
	event.Event = "registration_summary"
	event.socketJournalRegistration = &socketJournalRegistration{
		Complete: complete, Sent: len(sent), Total: total, SentByTR: counts,
		Acknowledged: c.acknowledged.Load(), Failed: failed, Refused: c.refused.Load(),
	}
	c.journal.emit(time.Now(), event)
}

// A registration ACK confirms an addition. A successful release ACK confirms
// a removal. LS release sends and both providers' legacy counters are separate.
func (c *socketJournalConnection) registrationResponse(ok, release bool) {
	switch {
	case ok && release:
		c.registered.Add(-1)
	case ok:
		c.acknowledged.Add(1)
		c.registered.Add(1)
	case !release:
		c.refused.Add(1)
	}
}

func (c *socketJournalConnection) refusal(at time.Time, trID, msgCD, msg1 string) {
	event := c.base
	event.Event = "registration_refused"
	event.TRID = socketJournalTR(trID)
	event.MsgCD = socketJournalKISCode(msgCD)
	event.Msg1 = socketJournalRefusalReason(event.MsgCD, msg1)
	c.registrationResponse(false, false)
	c.journal.emit(at, event)
}

// Only the structured KIS response code and fixed diagnostics are durable.
// Broker-authored text may contain account identifiers unknown to this session.
func socketJournalKISCode(code string) string {
	digits, found := strings.CutPrefix(code, "OPSP")
	if !found || len(digits) != 4 {
		return ""
	}
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return ""
		}
	}
	return code
}

func socketJournalRefusalReason(code, text string) string {
	if len(text) > 4096 {
		text = ""
	}
	switch classifyHandshakeReject([]byte(code + " " + text)) {
	case "session_in_use":
		return "ALREADY IN USE"
	case "subscribe_limit":
		return "MAX SUBSCRIBE OVER (provider capacity)"
	case "full":
		return "FULL"
	}
	if strings.Contains(strings.ToUpper(text), "APPROVAL") {
		return "approval rejected"
	}
	return "registration refused"
}

func socketJournalError(err error, class string) string {
	var closeErr *websocket.CloseError
	var reject *handshakeRejectError
	var approval *kisApprovalHTTPError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &reject) && reject.reason != "unknown":
		// A classified rejection can wrap an incomplete HTTP response or EOF.
		return "websocket handshake rejected: " + reject.reason
	case errors.As(err, &approval):
		return approval.Error()
	case errors.As(err, &closeErr):
		return "websocket close " + strconv.Itoa(closeErr.Code)
	case errors.Is(err, errLSInvalidToken):
		return "LS websocket token rejected (IGW00121)"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset by peer"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.EPIPE):
		return "broken pipe"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "websocket stream ended"
	case reject != nil:
		return "websocket handshake rejected: " + reject.reason
	case errors.Is(err, websocket.ErrBadHandshake):
		return "websocket handshake failed"
	default:
		return class
	}
}
