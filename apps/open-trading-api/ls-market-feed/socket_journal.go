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
	*socketJournalRegistration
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
	htsID     string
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
		dir: cfg.SocketJournalDir, bootID: bootID, htsID: cfg.KISHTSID, days: cfg.SocketJournalDays, maxBytes: cfg.SocketJournalMaxBytes,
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
	return socketJournalEvent{Event: kind, ShardID: &s.id, Provider: provider, Market: s.statusMarket(), KeyID: keyID}
}

func (s *Shard) journalConnectFailed(ctx context.Context, start time.Time, err error) {
	if s.socketJournal == nil || err == nil {
		return
	}
	event := s.journalEvent("connect_failed")
	event.Intentional = ctx.Err() != nil
	event.ErrorClass = generationEndReason(ctx, err)
	if errors.Is(err, errLSInvalidToken) {
		event.ErrorClass = "ls_token_rejected"
	}
	event.Error = s.journalText(err.Error(), "")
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
	refused     atomic.Int64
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

func (c *socketJournalConnection) disconnected(s *Shard, at time.Time, err error, registered int64, probe subscriptionProbeWire, intentional bool, class string) {
	event := c.base
	event.Event = "disconnect"
	event.Intentional, event.ErrorClass = intentional, class
	event.socketJournalDisconnect = &socketJournalDisconnect{
		ConnectedMS: at.Sub(c.connectedAt).Milliseconds(), LastReadUnixMS: socketJournalUnixMS(c.lastRead),
		LastReadTR: c.lastTR, ReadGapMaxUS: c.readGapMax.Microseconds(), Registered: registered,
		FrameHandleMaxUS: c.handleMax.Microseconds(), FrameHandleMaxAt: socketJournalUnixMS(c.handleMaxAt),
		FrameHandleMaxTR: c.handleMaxTR, Probe: probe, KISPongUnixMS: socketJournalUnixMS(c.kisPingPong),
	}
	if err != nil {
		event.Error = s.journalText(err.Error(), "")
	}
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		event.CloseCode = &closeErr.Code
		event.CloseText = s.journalText(closeErr.Text, "")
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

func (c *socketJournalConnection) registration(s *Shard, sent map[Sub]struct{}, total, failed int, complete bool) {
	counts := make(map[string]int)
	for sub := range sent {
		counts[sub.TrCd]++
	}
	event := c.base
	event.Event = "registration_summary"
	event.socketJournalRegistration = &socketJournalRegistration{
		Complete: complete, Sent: len(sent), Total: total, SentByTR: counts,
		Acknowledged: s.subscribed.Load(), Failed: failed, Refused: c.refused.Load(),
	}
	c.journal.emit(time.Now(), event)
}

func (c *socketJournalConnection) refusal(s *Shard, at time.Time, trID, msgCD, msg1, trKey string) {
	event := c.base
	event.Event = "registration_refused"
	event.TRID = socketJournalTR(trID)
	if !kisNoticeTRs[trID] {
		trKey = ""
	}
	event.MsgCD = s.journalText(msgCD, trKey)
	event.Msg1 = s.journalText(msg1, trKey)
	c.refused.Add(1)
	c.journal.emit(at, event)
}

func (s *Shard) journalText(text, responseHTSID string) string {
	// Never clip a possibly partial secret before masking it.
	if len(text) > 4096 {
		return "[response exceeded journal text limit]"
	}
	values := []string{s.token, s.socketJournal.htsID, responseHTSID}
	if s.kis != nil {
		values = append(values, s.kis.approval, s.kis.htsID, s.kis.key.App, s.kis.key.Sec)
	}
	for _, value := range values {
		if value != "" {
			text = strings.ReplaceAll(text, value, "[redacted]")
		}
	}
	return s.safeNoticeResponse(text)
}
