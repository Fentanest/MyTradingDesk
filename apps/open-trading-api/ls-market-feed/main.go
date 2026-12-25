package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

var buildRevision = "unversioned"

// Feed is the ls-market-feed orchestrator.
//
// N9-2 conclusion: a watchlist signature change is not a shard-generation
// boundary. Already-subscribed symbols are a metadata-only change and genuinely
// new symbols are registered on a spare overseas socket. Rebuilding all sockets
// was rejected because one UI watchlist edit dropped ticks for the entire
// universe and made otherwise complete minute bars partial.
// N16-A0 adds bounded, query-selected in-process diagnostics to existing health
// routes. Changing readiness based on missing receive/persist facts was rejected:
// these facts are diagnostic only and quiet markets legitimately remain null.
// N17 shutdown owns every shard goroutine: cancellation is followed by a bounded
// wait before main can close writer authority and release its process lock.
type Feed struct {
	wsSessions        *socketSessions
	cfg               Config
	bus               *RedisBus
	kst               *time.Location
	shards            atomic.Pointer[[]*Shard]
	label             atomic.Value // string
	session           atomic.Value // SessionState; calendar/trading-date authority from gateway
	indexObservations *indexObservationCollector
	// kisApprovals caches one approval_key per KIS key across reconnects (F1 B).
	kisApprovals      *kisApprovals
	kisOrderKeyWanted atomic.Bool
	// kisNXT is the verified NXT representative store shared by every KIS shard
	// across rebuilds, so a reconnect keeps the same-day representative and budget.
	kisNXT *kisNXTRepresentatives
	mu     sync.Mutex
	// rebuildMu is the single owner of token issuance + shard replacement. Daily,
	// watchlist and operator reconnects may race, but two builds must never mint
	// tokens or replace/cancel shard generations concurrently.
	rebuildMu sync.Mutex
	// stopping is guarded by rebuildMu. Once set, no shard can be added while
	// shardWG is being waited, including through an in-flight /reconnect call.
	stopping      bool
	shardWG       sync.WaitGroup
	cancel        context.CancelFunc
	initState     atomic.Value // string: starting|retrying|ready|config_error|stopped
	lastErrClass  atomic.Value // string; never contains response bodies or credentials
	nextRetryAt   atomic.Value // UTC RFC3339 or empty
	lastSuccessAt atomic.Value // UTC RFC3339 or empty
	initRetries   atomic.Int64
	// 유니버스 규모 게이지. `subscribed`(등록 ack 수)만으로는 미장 전종목이
	// 들어왔는지 알 수 없다 — 등록이 덜 끝난 것인지 명단이 비어 있는 것인지
	// 구분이 안 되기 때문이다. 부하 실측은 이 둘과 함께 읽어야 한다.
	domesticCount atomic.Int64
	overseasCount atomic.Int64
	// F1 A0-min demand state (demand_feed.go).
	demand demandState
	// discoveryTicks, when set by a test, replaces the watchlist ticker's 1s
	// channel so which cycle sees an expired lease is decided by the supplied
	// tick times, not by how late a loaded host scheduled the goroutine. nil
	// keeps the product's real ticker and cadence unchanged.
	discoveryTicks <-chan time.Time
	// rootCtx is the long-lived feed context (set in run). startShards parents new
	// shard contexts to it, so the manual /reconnect handler must use it — never a
	// request-scoped context, or the rebuilt shards would die with the request.
	rootCtx       context.Context
	socketJournal *socketJournal
}

func newFeed(cfg Config, bus *RedisBus, kst *time.Location) *Feed {
	f := &Feed{cfg: cfg, bus: bus, kst: kst, wsSessions: newSocketSessions()}
	f.kisNXT = newKISNXTRepresentatives(cfg.GatewayInternalURL)
	bus.configureDefaultRealtimeCoordinate(cfg.FeedMode)
	f.label.Store("장마감")
	f.session.Store(SessionState{CalendarState: "Unknown", KrxPhase: KrxClosed, NxtPhase: NxtClosed, Label: "세션 확인 불가"})
	f.initState.Store("initializing")
	f.lastErrClass.Store("")
	f.nextRetryAt.Store("")
	f.lastSuccessAt.Store("")
	empty := []*Shard{}
	f.shards.Store(&empty)
	return f
}

func (f *Feed) sessionLabel() string {
	if v, ok := f.label.Load().(string); ok {
		return v
	}
	return "장마감"
}

func (f *Feed) sessionState() SessionState {
	if value, ok := f.session.Load().(SessionState); ok {
		return value
	}
	return SessionState{CalendarState: "Unknown", KrxPhase: KrxClosed, NxtPhase: NxtClosed, Label: "세션 확인 불가"}
}

func (f *Feed) getShards() []*Shard {
	if p := f.shards.Load(); p != nil {
		return *p
	}
	return nil
}

func (f *Feed) sessionTicker(ctx context.Context) {
	t := time.NewTicker(sessionPublishInterval)
	defer t.Stop()
	for {
		state := readOrderSession(ctx, &http.Client{Timeout: 3 * time.Second}, "http://api-gateway:2997/api/markets/realtime/order-session?market=kr", time.Now(), f.kst)
		f.label.Store(state.Label)
		f.session.Store(state)
		_ = f.bus.SetSession(ctx, state)
		var boundary <-chan time.Time
		var timer *time.Timer
		if f.cfg.AuctionIndication {
			timer = time.NewTimer(sessionBoundaryDelay(state, time.Now()))
			boundary = timer.C
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-t.C:
		case <-boundary:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// feedCounters 는 시세 소켓 연결·등록·수신 건수를 센다.
type feedCounters struct {
	shards, connected                 int
	subscribed                        int64
	ticks, obticks, vicks, indexticks int64
	publishErrs, reconnects           int64
	unknownFrames                     int64
}

type feedSocketStatus struct {
	ID               int    `json:"id"`
	LSSessionSlot    string `json:"ls_session_slot,omitempty"`
	Market           string `json:"market"`
	Status           string `json:"status"`
	Connected        bool   `json:"connected"`
	Subscribed       int64  `json:"subscribed"`
	Total            int    `json:"total"`
	LastTickAt       string `json:"last_tick_at,omitempty"`
	LastTickAtUnixMS int64  `json:"last_tick_at_unix_ms,omitempty"`
	Reconnects       int64  `json:"reconnects"`
	PublishErrors    int64  `json:"publish_errors"`
}

func socketStatuses(shards []*Shard) []feedSocketStatus {
	out := make([]feedSocketStatus, 0, len(shards))
	for _, shard := range shards {
		if shard == nil || shard.isIdleStandby() {
			continue
		}
		total := len(shard.registrations())
		subscribed := shard.subscribed.Load()
		if subscribed > int64(total) {
			subscribed = int64(total)
		}
		connected := shard.connected.Load()
		status := "error"
		if connected && subscribed == int64(total) {
			status = "ok"
		}
		lastTickAtMS := shard.lastTickAt.Load()
		lastTickAt := ""
		if lastTickAtMS > 0 {
			lastTickAt = time.UnixMilli(lastTickAtMS).UTC().Format(time.RFC3339Nano)
		}
		out = append(out, feedSocketStatus{
			ID: shard.id, LSSessionSlot: shard.wsSessionSlot, Market: shard.statusMarket(), Status: status, Connected: connected,
			Subscribed: subscribed, Total: total, LastTickAt: lastTickAt,
			LastTickAtUnixMS: lastTickAtMS, Reconnects: shard.reconnects.Load(),
			PublishErrors: shard.publishErrs.Load(),
		})
	}
	return out
}

func countShards(shards []*Shard) feedCounters {
	var c feedCounters
	for _, s := range shards {
		if !s.isIdleStandby() {
			c.shards++
			if s.connected.Load() {
				c.connected++
			}
		}
		// 등록 건수/틱 카운터는 총량 지표라 합산한다(알람 신호가 아니다).
		c.subscribed += s.subscribed.Load()
		c.ticks += s.ticks.Load()
		c.obticks += s.obticks.Load()
		c.vicks += s.vicks.Load()
		c.indexticks += s.indexticks.Load()
		// 유실 관측(전부 0 이어야 정상).
		c.publishErrs += s.publishErrs.Load()
		c.reconnects += s.reconnects.Load()
		c.unknownFrames += s.unknownFrames.Load()
	}
	return c
}

// drainReadGapMax returns the largest inter-frame gap seen since the previous
// call and resets the gauge. **창(window) 최댓값이어야 의미가 있다** — 누적
// 최댓값으로 두면 기동 직후 값(첫 틱까지의 공백)에 영원히 고정돼 장중 백프레셔를
// 못 잡는다. health 핸들러가 이걸 소비하면 안 되므로 상태 틱 전용이다.
func drainReadGapMax(shards []*Shard) int64 {
	var max int64
	for _, s := range shards {
		if g := s.readGapMaxUs.Swap(0); g > max {
			max = g
		}
	}
	return max
}

func (f *Feed) statusTicker(ctx context.Context) {
	t := time.NewTicker(statusPublishInterval)
	defer t.Stop()
	previous := feedCounters{}
	previousAt := time.Now()
	factsPublishFailed := false
	for {
		f.refreshKISEntryDate()
		shards := f.getShards()
		c := countShards(shards)
		readGapMaxUs := drainReadGapMax(shards)
		sockets, _ := json.Marshal(socketStatuses(shards))
		startupState, lastErrClass, nextRetryAt, lastSuccessAt := f.currentInitState()
		now := time.Now()
		windowSeconds := now.Sub(previousAt).Seconds()
		rate := func(current, before int64) string {
			if windowSeconds <= 0 || current < before {
				return "0"
			}
			return strconv.FormatFloat(float64(current-before)/windowSeconds, 'f', 3, 64)
		}
		recentErrors := int64(0)
		if c.publishErrs >= previous.publishErrs {
			recentErrors += c.publishErrs - previous.publishErrs
		}
		if c.reconnects >= previous.reconnects {
			recentErrors += c.reconnects - previous.reconnects
		}
		status := map[string]string{
			"entry_safety":               f.entrySafetyStatus(now),
			"shards":                     strconv.Itoa(c.shards),
			"connected_shards":           strconv.Itoa(c.connected),
			"subscribed":                 strconv.FormatInt(c.subscribed, 10),
			"domestic_symbols":           strconv.FormatInt(f.domesticCount.Load(), 10),
			"overseas_symbols":           strconv.FormatInt(f.overseasCount.Load(), 10),
			"ticks":                      strconv.FormatInt(c.ticks, 10),
			"obticks":                    strconv.FormatInt(c.obticks, 10),
			"vicks":                      strconv.FormatInt(c.vicks, 10),
			"indexticks":                 strconv.FormatInt(c.indexticks, 10),
			"unclassified_frames":        strconv.FormatInt(c.unknownFrames, 10),
			"orderbook_frames":           orderbookFrameStatsJSON(f.getShards()),
			"measurement_window_seconds": strconv.FormatFloat(windowSeconds, 'f', 3, 64),
			"tick_rate_per_second":       rate(c.ticks, previous.ticks),
			"orderbook_rate_per_second":  rate(c.obticks, previous.obticks),
			"index_rate_per_second":      rate(c.indexticks, previous.indexticks),
			"observed_at_unix_ms":        strconv.FormatInt(now.UnixMilli(), 10),
			// 유실 관측 — 부하 시험은 이 넷이 0 인지로 판정한다.
			"publish_errs":           strconv.FormatInt(c.publishErrs, 10),
			"reconnects":             strconv.FormatInt(c.reconnects, 10),
			"read_gap_max_us":        strconv.FormatInt(readGapMaxUs, 10),
			"candle_drops":           strconv.FormatInt(f.bus.CandleDrops(), 10),
			"recent_errors":          strconv.FormatInt(recentErrors, 10),
			"socket_journal_dropped": strconv.FormatUint(f.socketJournal.health().Dropped, 10),
			"sockets":                string(sockets),
			"session":                f.sessionLabel(),
			"feed_mode":              f.cfg.FeedMode,
			"startup_state":          startupState,
			"last_error_class":       lastErrClass,
			"retry_attempt":          strconv.FormatInt(f.initRetries.Load(), 10),
			"next_retry_at":          nextRetryAt,
			"last_success_at":        lastSuccessAt,
		}
		if f.bus.observations != nil {
			status["dropped_records"] = strconv.FormatUint(f.bus.observations.DroppedRecords(), 10)
		}
		if f.wsSessions != nil {
			encoded, err := json.Marshal(f.wsSessions.View())
			if err != nil {
				status["ws_sessions"] = `{"state":"unavailable","message":"encoding_error"}`
				log.Printf("LS socket reservation status encoding failed: %v", err)
			} else {
				status["ws_sessions"] = string(encoded)
			}
		}
		for key, value := range f.demandStatus() {
			status[key] = value
		}
		_ = f.bus.SetStatus(ctx, status)
		if err := f.bus.PublishSubscriptionFacts(ctx); err != nil {
			if !factsPublishFailed {
				log.Printf("subscription facts publish failed; no new fact snapshot was confirmed")
			}
			factsPublishFailed = true
		} else if factsPublishFailed {
			log.Printf("subscription facts publishing resumed")
			factsPublishFailed = false
		}
		for _, shard := range shards {
			if shard.hasNotices() {
				shard.sweepNoticeDeadlines(ctx, time.Now())
				shard.writeNoticeStatus(ctx)
			}
		}
		previous, previousAt = c, now
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func isOverseasSymbol(symbol Symbol) bool {
	return isOverseasMarket(symbol.Market)
}

// lsKeyStatuses lists the LS realtime keys (user decision 9/24): the order key
// subscribes as LS #1 and extra keys follow from #2. A subscription key equal to
// the order key is the same key — its three sessions are the order key's — and
// is not listed twice. The order key limit follows the fill cutover mode;
// extra keys always keep their own three-session limit.
func lsKeyStatuses(infos []WSKeyInfo) []feedKeyStatus {
	return lsKeyStatusesForMode(infos, "f2")
}

func lsKeyStatusesForMode(infos []WSKeyInfo, mode string) []feedKeyStatus {
	keys := []feedKeyStatus{{ID: orderKeyID, Provider: providerLS, Name: realtimeKeyLabel(providerLS, 1, ""), Order: true,
		Active: true, SharedWithOrder: true, SessionLimit: fillSessionBudget(mode), SessionSubscriptionBudget: lsSessionSubscriptionBudget}}
	for _, info := range infos {
		if info.SharedWithOrder {
			continue
		}
		keys = append(keys, feedKeyStatus{ID: fmt.Sprintf("ls:%d", info.Key), Provider: providerLS,
			Name: realtimeKeyLabel(providerLS, len(keys)+1, info.Name), Active: info.Active,
			SessionSubscriptionBudget: lsSessionSubscriptionBudget})
	}
	return keys
}

func (f *Feed) buildShards(ctx context.Context) ([]*Shard, map[string]time.Time, error) {
	token, err := IssueToken(ctx)
	if err != nil {
		f.socketJournal.emit(time.Now(), socketJournalEvent{
			Event: "connect_failed", Provider: providerLS, KeyID: "ls:0",
			ErrorClass: coordinatorErrorClass(err), Intentional: ctx.Err() != nil,
		})
		return nil, nil, err
	}
	log.Printf("LS token issued (expires_in=%ds)", token.ExpiresIn)
	symbols, err := FetchUniverse(ctx)
	if err != nil {
		return nil, nil, &universeCatalogError{err: err}
	}
	// The KRX master stays a lookup table: market routing for market-wide VI
	// frames and code -> market for watchlist codes. It is no longer the
	// subscription list (F1 A0-min, demand.go).
	selected := SelectUniverse(symbols, f.cfg.Markets, f.cfg.IncludeNoncommon)
	var manifest []Symbol
	if f.cfg.OverseasUniverse == "manifest" {
		path := USManifestPath(f.cfg.DataRoot)
		loaded, err := LoadUSManifestSymbols(path, usSecurityTypeSet(f.cfg.OverseasSecurityTypes))
		if err != nil {
			log.Printf("us manifest %s 읽기 실패: %v — 거래소가 저장된 미장 종목만 저장값으로 구독하고 나머지는 미확인으로 둔다", path, err)
		} else if loaded == nil {
			manifest = []Symbol{} // loaded but empty is still "loaded"
		} else {
			manifest = loaded
		}
	}
	lookup := newDemandLookup(selected, manifest)
	inputs := f.readDemandInputs(true)
	inputs.desk, inputs.leases = (&deskDemandCache{}).update(f.cfg.DeskDemandPath, time.Now())

	// One symbol/system session. Shard 0 keeps the system role (IJ_, US index,
	// LS account notices) even with no symbols, so market-wide rows never depend
	// on a watchlist being non-empty.
	shard := NewShard(0, f.cfg, token.AccessToken, nil, f.bus, f.sessionLabel, true)
	shard.domesticSession = f.sessionState
	if f.indexObservations != nil {
		shard.indexObservations = f.indexObservations
		shard.domesticSession = f.sessionState
	}
	systemRegistrations := len(shard.registrations())
	if systemRegistrations > auctionPlanningBudget(f.cfg.AuctionIndication) {
		// Every system row is sent regardless; the planner then places no symbol
		// on session 0. Surface it instead of silently exceeding the LS cap.
		log.Printf("TERMINAL WARNING: LS system session carries %d registrations (%d account notice TRs) over the %d budget",
			systemRegistrations, len(lsAccountTROrder), auctionPlanningBudget(f.cfg.AuctionIndication))
	}
	shard.keyID = orderKeyID

	// Realtime subscription keys (F1 A1): every active key whose value differs
	// from the order key adds lsSessionsPerKey sessions. Sessions are opened
	// only when the plan puts symbols on them.
	specs := make([]sessionSpec, 0, fillSessionBudget(f.cfg.FillBudgetMode))
	for i := 0; i < fillSessionBudget(f.cfg.FillBudgetMode); i++ {
		specs = append(specs, sessionSpec{Key: orderKeyID, Budget: auctionPlanningBudget(f.cfg.AuctionIndication)})
	}
	tokens := map[string]string{orderKeyID: token.AccessToken}
	keys := lsKeyStatusesForMode(token.WSKeys, f.cfg.FillBudgetMode)
	for i := range keys {
		keys[i].SessionSubscriptionBudget = auctionPlanningBudget(f.cfg.AuctionIndication)
	}
	for i := 1; i < len(keys); i++ {
		status := &keys[i]
		if !status.Active {
			continue
		}
		var index int
		fmt.Sscanf(status.ID, "ls:%d", &index)
		keyToken, err := IssueTokenForKey(ctx, index)
		if err != nil {
			f.socketJournal.emit(time.Now(), socketJournalEvent{
				Event: "connect_failed", Provider: providerLS, KeyID: "ls:" + strconv.Itoa(index),
				ErrorClass: coordinatorErrorClass(err), Intentional: ctx.Err() != nil,
			})
			status.Error = "token_unavailable"
			log.Printf("LS subscription key %s token failed; its sessions stay closed: %v", status.ID, err)
			continue
		}
		status.SessionLimit = lsSessionsPerKey
		tokens[status.ID] = keyToken.AccessToken
		for j := 0; j < lsSessionsPerKey; j++ {
			specs = append(specs, sessionSpec{Key: status.ID, Budget: auctionPlanningBudget(f.cfg.AuctionIndication)})
		}
	}
	// Keep LS system session at index 0 for its market/account registrations.
	// planSessions assigns domestic demand to KIS first (U5/U19), regardless
	// of this physical session order; LS carries overflow and US symbols.
	kisKeys := map[string]kisKey{}
	kisCandidates := kisMarketCandidates(symbols)
	// The representative store lives on the Feed, not the shard generation, so a
	// rebuild/reconnect keeps the verified NXT codes and the same-day lookup budget.
	kisNXT := f.kisNXT
	if kisNXT == nil {
		kisNXT = newKISNXTRepresentatives(f.cfg.GatewayInternalURL)
		f.kisNXT = kisNXT
	}
	orderKeyWanted := f.cfg.FillBudgetMode != "f2" && LoadKISOrderKeyWanted(f.cfg.BotDemandPath)
	f.kisOrderKeyWanted.Store(orderKeyWanted)
	for _, key := range f.cfg.KISKeys {
		noticeKey := key.ID == kisOrderKeyID && key.SharedWithOrder && f.cfg.KISHTSID != ""

		status := feedKeyStatus{ID: key.ID, Provider: providerKIS, Name: key.Name, Order: key.Order, Active: key.Active,
			SharedWithOrder: key.SharedWithOrder, SessionLimit: key.sessionLimit(), Error: key.Error,
			SessionSubscriptionBudget: kisSessionSubscriptionBudget}
		if noticeKey {
			status.SessionSubscriptionBudget = kisOrderStatusBudget(f.cfg.FillBudgetMode)
		}
		if key.Active && key.ID == kisOrderKeyID && f.cfg.KISHTSID == "" {
			status.Error = "hts_id_missing"
		}

		if key.Active && key.SharedWithOrder && orderKeyWanted {
			status.Error, status.SessionLimit = "order_notice_in_use", 0
		}
		for i := 0; i < status.SessionLimit; i++ {
			spec := sessionSpec{Key: key.ID, Budget: kisSessionSubscriptionBudget, Provider: providerKIS,
				Reserved: kisSafetySlots + kisOrderNoticeSlots}
			specs = append(specs, spec)
		}
		kisKeys[key.ID] = key
		status.SessionSubscriptionBudget = kisSessionSubscriptionBudget - kisSafetySlots - kisOrderNoticeSlots
		keys = append(keys, status)
	}
	if len(kisKeys) > 0 && f.kisApprovals == nil {
		f.kisApprovals = newKISApprovals(f.cfg.KISRESTURL)
	}
	pins := LoadAssignments(f.cfg.AssignmentPath)
	inputs.pins = pins
	inputs.activeAxes = activeDemandAxes(f.sessionState())
	plan := planRealtimeRegistrations(lookup, inputs, shard.kinds, shard.mode, systemRegistrations, specs)
	shards := []*Shard{shard}
	shard.setPlannedRegistrations(plan.Sessions[0])
	for _, session := range plan.Sessions[1:] {
		id := len(shards)
		var worker *Shard
		if session.Spec.isKIS() {
			worker = NewKISShard(id, f.cfg, kisKeys[session.Spec.Key], f.kisApprovals, nil, nil, f.bus, f.sessionLabel)
			for _, symbol := range selected {
				worker.marketByCode[symbol.Shcode] = symbol.Market
			}
			worker.kis.entry = newKISEntryState(kisCandidates)
			worker.kis.entry.nxt = kisNXT
		} else {
			worker = NewShard(id, f.cfg, tokens[session.Spec.Key], nil, f.bus, f.sessionLabel, false)
			worker.keyID = session.Spec.Key
		}
		worker.domesticSession = f.sessionState
		if worker.isKIS() {
			worker.resetKISEntry(worker.kisBusinessDate())
		}
		worker.setPlannedRegistrations(session)
		shards = append(shards, worker)
	}
	storm := newReconnectStormDetector(shards)
	handoffs := &registrationHandoffs{claims: map[string]registrationClaim{}, shards: shards}
	for _, symbolShard := range shards {
		symbolShard.socketJournal = f.socketJournal
		symbolShard.reconnectStorm = storm
		symbolShard.handoffs = handoffs
	}
	f.recordDemandPlan(lookup, inputs, plan, systemRegistrations, keys, specs)
	return shards, inputs.desk, nil
}

func (f *Feed) startShards(ctx context.Context) error {
	f.rebuildMu.Lock()
	defer f.rebuildMu.Unlock()
	if f.stopping {
		return context.Canceled
	}
	if f.cfg.Enabled() {
		if err := f.wsSessions.EnsureBoot(ctx); err != nil {
			if ctx.Err() == nil && !hasIndexObservationOwner(f.getShards()) {
				f.indexObservations.MarkOwnerSocketAbsent()
			}
			return err
		}
	}
	shards, desk, err := f.buildShards(ctx)
	if err != nil {
		if ctx.Err() == nil && !hasIndexObservationOwner(f.getShards()) {
			f.indexObservations.MarkOwnerSocketAbsent()
		}
		return err
	}
	if f.indexObservations != nil && !hasIndexObservationOwner(shards) {
		f.indexObservations.MarkOwnerSocketAbsent()
	}
	// LS slots are independent of mixed-provider shard IDs. Bind them before
	// publishing the immutable generation to status readers or starting Run.
	lsSlot := 0
	for _, shard := range shards {
		if !shard.isKIS() {
			shard.wsSessions = f.wsSessions
			shard.wsSessionSlot = strconv.Itoa(lsSlot)
			lsSlot++
		}
	}
	f.mu.Lock()
	if err := ctx.Err(); err != nil {
		f.mu.Unlock()
		return err
	}
	shardCtx, cancel := context.WithCancel(ctx)
	previousCancel := f.cancel
	f.mu.Unlock()
	if previousCancel != nil {
		previousCancel()
	}
	// rebuildMu excludes Add while the old generation drains. Do not hold
	// processContext's short mutex across socket Close or writer/control joins.
	f.shardWG.Wait()
	f.mu.Lock()
	if err := ctx.Err(); err != nil {
		f.mu.Unlock()
		cancel()
		return err
	}
	f.cancel = cancel
	f.shards.Store(&shards)
	f.mu.Unlock()
	f.applyDeskOrderbookDemand(desk)
	// 샤드를 **간격을 두고** 띄운다. 종전에는 전부 같은 순간에 SYN 을 냈는데,
	// LS 는 공인 IP 단위로 신규 연결을 제한한다(wsmanager.go `jitteredBackoff`
	// 주석의 실측). 샤드 14개까지는 통과했지만 미장 전종목처럼 샤드를 늘리면
	// 기동 자체가 그 제한을 때려 피드가 스스로 못 붙는다.
	//
	// 간격은 goroutine 안에서 잔다 — 여기서 자면 이 함수(재기동 경로)가 샤드
	// 수에 비례해 늦어지고, 그동안 워치리스트 변경 감시가 멈춘다.
	for index, shard := range shards {
		f.shardWG.Add(1)
		go func(index int, shard *Shard) {
			defer f.shardWG.Done()
			if delay := time.Duration(index) * connectStagger; delay > 0 {
				select {
				case <-shardCtx.Done():
					return
				case <-time.After(delay):
				}
			}
			// Reserve and open an additional LS socket only when the plan
			// gives this worker a physical subscription.
			for shard.isIdleStandby() {
				select {
				case <-shardCtx.Done():
					return
				case <-shard.registerWake:
				}
			}
			shard.Run(shardCtx)
		}(index, shard)
	}
	return nil
}

const shardShutdownTimeout = 5 * time.Second

// stopShards prevents any rebuild from adding a goroutine, cancels the current
// generation, and waits only up to the caller's shutdown budget. All previous
// generations share shardWG, so a reconnect that is still retiring writers is
// included in the drain.
func (f *Feed) stopShards(timeout time.Duration) bool {
	f.rebuildMu.Lock()
	f.stopping = true
	f.mu.Lock()
	cancel := f.cancel
	f.cancel = nil
	f.rootCtx = nil
	f.mu.Unlock()
	for _, shard := range f.getShards() {
		shard.closing.Store(true)
	}
	if cancel != nil {
		cancel()
	}
	f.rebuildMu.Unlock()

	done := make(chan struct{})
	go func() {
		f.shardWG.Wait()
		close(done)
	}()
	if timeout <= 0 {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

const (
	initialFeedRetryDelay = time.Second
	maximumFeedRetryDelay = 30 * time.Second
)

func (f *Feed) setInitState(state string, err error) {
	f.initState.Store(state)
	f.lastErrClass.Store(coordinatorErrorClass(err))
}

func (f *Feed) currentInitState() (string, string, string, string) {
	state, _ := f.initState.Load().(string)
	lastErrClass, _ := f.lastErrClass.Load().(string)
	nextRetryAt, _ := f.nextRetryAt.Load().(string)
	lastSuccessAt, _ := f.lastSuccessAt.Load().(string)
	return state, lastErrClass, nextRetryAt, lastSuccessAt
}

func jitteredInitialRetryDelay(delay time.Duration) time.Duration {
	if delay <= 0 {
		return delay
	}
	window := delay / 5
	if window <= 0 {
		return delay
	}
	return delay + time.Duration(time.Now().UnixNano()%int64(window+1))
}

// connectInitialShards owns the only cold-start retry loop. 422 from the
// coordinator means the host boundary is intentionally not ready yet, so the
// process and health server stay alive while backoff is bounded. Structural
// configuration errors make readiness fail closed without emitting retries.
func (f *Feed) connectInitialShards(
	ctx context.Context,
	start func(context.Context) error,
	initialDelay time.Duration,
	maximumDelay time.Duration,
) error {
	if initialDelay <= 0 {
		initialDelay = initialFeedRetryDelay
	}
	if maximumDelay < initialDelay {
		maximumDelay = initialDelay
	}
	delay := initialDelay
	for {
		f.nextRetryAt.Store("")
		f.setInitState("initializing", nil)
		err := start(ctx)
		if err == nil {
			f.lastSuccessAt.Store(time.Now().UTC().Format(time.RFC3339Nano))
			f.setInitState("streaming", nil)
			return nil
		}
		if ctx.Err() == nil && !hasIndexObservationOwner(f.getShards()) {
			f.indexObservations.MarkOwnerSocketAbsent()
		}
		if ctx.Err() != nil {
			f.setInitState("stopped", ctx.Err())
			return ctx.Err()
		}
		if !retryableCoordinatorError(err) {
			f.setInitState("config_error", err)
			return err
		}
		retry := f.initRetries.Add(1)
		f.setInitState("waiting_coordinator", err)
		wait := jitteredInitialRetryDelay(delay)
		f.nextRetryAt.Store(time.Now().Add(wait).UTC().Format(time.RFC3339Nano))
		log.Printf("initial shard build blocked; class=%s retry=%d wait=%s", coordinatorErrorClass(err), retry, wait)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			f.setInitState("stopped", ctx.Err())
			return ctx.Err()
		case <-timer.C:
		}
		if delay < maximumDelay {
			delay *= 2
			if delay > maximumDelay {
				delay = maximumDelay
			}
		}
	}
}

// parseHHMM parses a "HH:MM" string into hour/minute, reporting validity.
func parseHHMM(s string) (int, int, bool) {
	parts := strings.SplitN(strings.TrimSpace(s), ":", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	hh, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	mm, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, 0, false
	}
	return hh, mm, true
}

// reconnectScheduler fires a full disconnect+reconnect (startShards re-issues the
// LS token and rebuilds every shard) once a day at cfg.ReconnectAt (KST). The LS
// token expires ~07:00 KST, so a reconnect just before the open keeps the feed
// alive for the trading day. Configurable via LS_FEED_RECONNECT_AT /
// LS_FEED_RECONNECT_ENABLED.
func (f *Feed) reconnectScheduler(ctx context.Context) {
	if !f.cfg.ReconnectEnabled {
		log.Printf("daily reconnect disabled (LS_FEED_RECONNECT_ENABLED=false)")
		return
	}
	hh, mm, ok := parseHHMM(f.cfg.ReconnectAt)
	if !ok {
		log.Printf("invalid LS_FEED_RECONNECT_AT %q; daily reconnect disabled", f.cfg.ReconnectAt)
		return
	}
	for {
		now := time.Now().In(f.kst)
		next := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, f.kst)
		if !next.After(now) {
			next = next.Add(24 * time.Hour)
		}
		wait := time.Until(next)
		log.Printf("daily reconnect scheduled at %02d:%02d KST (in %s)", hh, mm, wait.Truncate(time.Second))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		f.socketJournal.emit(time.Now(), socketJournalEvent{Event: "daily_reconnect", Intentional: true})
		log.Printf("daily reconnect firing: re-issuing LS token + rebuilding shards")
		if err := f.startShards(ctx); err != nil {
			log.Printf("daily reconnect failed: %v", err)
		}
	}
}

// processContext keeps the signal context from cancelling socket readers before
// every current shard has been marked for a graceful process shutdown. Ordinary
// generation cancellation (rebuild/reconnect) still uses its own cancel function.
func (f *Feed) processContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	stop := context.AfterFunc(parent, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, shard := range f.getShards() {
			shard.closing.Store(true)
		}
		cancel()
	})
	return ctx, func() {
		stop()
		cancel()
	}
}

func (f *Feed) run(parent context.Context) error {
	ctx, cancel := f.processContext(parent)
	defer cancel()
	f.mu.Lock()
	f.rootCtx = ctx
	f.mu.Unlock()
	defer func() {
		if !f.stopShards(shardShutdownTimeout) {
			log.Printf("writer authority shutdown continuing after shard drain timeout=%s", shardShutdownTimeout)
		}
	}()
	go f.sessionTicker(ctx)
	go f.statusTicker(ctx)
	if f.bus != nil && f.bus.roller != nil {
		go f.bus.roller.runClock(ctx, f.bus.PublishSubscriptionFacts)
	}
	if err := f.connectInitialShards(ctx, f.startShards, initialFeedRetryDelay, maximumFeedRetryDelay); err != nil {
		if ctx.Err() == nil {
			log.Printf("feed initialization fail-closed until process restart: %v", err)
			<-ctx.Done()
		}
		return ctx.Err()
	}
	go f.watchlistTicker(ctx)
	go f.reconnectScheduler(ctx)
	go f.runKISNXTRepresentatives(ctx)
	<-ctx.Done()
	return nil
}

func (f *Feed) healthPayload() (map[string]any, bool) {
	return f.healthPayloadForQuery(nil)
}

// healthPayloadForQuery adds N16-A0 diagnostics without changing the existing
// readiness decision or status envelope. Detailed records are selected and
// serialized only when a health caller explicitly asks for them.
func (f *Feed) healthPayloadForQuery(query url.Values) (map[string]any, bool) {
	shards := f.getShards()
	c := countShards(shards)
	redisOK := f.bus.Ping(context.Background())
	status := feedHealthStatus(redisOK, c)
	authorityReady := f.bus == nil || f.bus.authority == nil || f.bus.authority.Ready()
	if !authorityReady {
		status = "degraded"
	}
	initState, lastErrClass, nextRetryAt, lastSuccessAt := f.currentInitState()
	ready := initState == "streaming" && status == "ok" && authorityReady
	payload := map[string]any{
		"socket_journal":   f.socketJournal.health(),
		"status":           status,
		"ready":            ready,
		"startup_state":    initState,
		"ws_sessions":      f.wsSessions.View(),
		"last_error_class": lastErrClass,
		"retry_attempt":    f.initRetries.Load(),
		"next_retry_at":    nextRetryAt,
		"last_success_at":  lastSuccessAt,
		"redis":            redisOK,
		"writer_authority": authorityReady,
		"shards":           c.shards,
		"connected_shards": c.connected,
		"subscribed":       c.subscribed,
		"ticks":            c.ticks,
		"obticks":          c.obticks,
		"orderbook_frames": orderbookFrameStats(shards),
		"vicks":            c.vicks,
		"indexticks":       c.indexticks,
		"session":          f.sessionLabel(),
		"feed_mode":        f.cfg.FeedMode,
		"watchlist_root":   f.cfg.WatchlistRoot,
		"watchlist_poll_s": f.cfg.WatchlistPollSec,
		"sockets":          socketStatuses(shards),
		"recent_errors":    0,
	}
	if f.bus != nil && f.bus.lastKnown != nil {
		now := time.Now()
		var lastTrade time.Time
		kr := f.sessionState()
		krOpen := kr.ExecutionOpen || kr.Offhours || kr.InAuction
		usOpen := false
		if nyLoc != nil {
			et := now.In(nyLoc)
			us, _ := usSessionFromLocal(et.Format("20060102"), et.Format("150405"))
			usOpen = us.Code == UsSessionDaytime || us.Code == UsSessionPremarket || us.Code == UsSessionRegular || us.Code == UsSessionAfter
		}
		for _, shard := range shards {
			if shard == nil {
				continue
			}
			market := shard.statusMarket()
			if (krOpen && market != "us") || (usOpen && (market == "us" || market == "mixed")) {
				at := time.UnixMilli(shard.lastTickAt.Load())
				if at.After(lastTrade) {
					lastTrade = at
				}
			}
		}
		payload["last_known_quotes"] = f.bus.lastKnown.statusWithInput(now, lastTrade)
	} else if f.bus != nil && f.bus.lastKnownError != "" {
		payload["last_known_quotes"] = map[string]any{"status": "degraded", "last_error_class": f.bus.lastKnownError}
	} else {
		payload["last_known_quotes"] = map[string]any{"status": "disabled"}
	}
	if payload["last_known_quotes"].(map[string]any)["status"] == "degraded" {
		payload["status"], payload["ready"], ready = "degraded", false, false
	}
	if query != nil && query.Get("observations") == "1" && strings.EqualFold(strings.TrimSpace(query.Get("market")), "index") {
		codes, valid := indexObservationCodes(query.Get("codes"))
		if !valid {
			payload["observation_schema"] = indexObservationWireSchema
			payload["observation_classification"] = "index"
			payload["observation_status"] = "invalid_query"
		} else if f.indexObservations == nil {
			payload["observation_schema"] = indexObservationWireSchema
			payload["observation_classification"] = "index"
			payload["observation_status"] = "unavailable"
		} else {
			for key, value := range f.indexObservations.Health(codes) {
				payload[key] = value
			}
		}
	} else if f.bus != nil && f.bus.observations != nil {
		for key, value := range f.bus.observations.Health(query) {
			payload[key] = value
		}
	}
	return payload, ready
}

func (f *Feed) liveHealthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	payload, _ := f.healthPayloadForQuery(r.URL.Query())
	_ = json.NewEncoder(w).Encode(payload)
}

func (f *Feed) readyHealthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	payload, ready := f.healthPayloadForQuery(r.URL.Query())
	if !ready {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// feedHealthStatus keeps the HTTP status body honest without making the
// endpoint itself unavailable during a staggered reconnect.
func feedHealthStatus(redisOK bool, c feedCounters) string {
	if !redisOK || c.shards == 0 || c.connected < c.shards {
		return "degraded"
	}
	return "ok"
}

// reconnectHandler triggers an on-demand disconnect+reconnect (same path as the
// daily scheduler). Used by ops and verification. POST only.
func (f *Feed) reconnectHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	f.mu.Lock()
	ctx := f.rootCtx
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if ctx == nil {
		// Feed not running (no creds / disabled) — nothing to reconnect.
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "error": "feed not running"})
		return
	}
	log.Printf("manual reconnect requested via /reconnect")
	if err := f.startShards(ctx); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"shards": len(f.getShards()),
	})
}

func main() {
	processStartedAt := time.Now()
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("ls-market-feed ")
	cfg := LoadConfig()
	logVIProbeStart(cfg.VIProbeSymbols)
	logVIProbeReactiveStart(cfg.VIProbeReactive)
	if cfg.FillBudgetMode != "legacy" && cfg.FillBudgetMode != "f2" {
		log.Fatalf("FEED_FILL_BUDGET_MODE must be legacy or f2")
	}
	authorityCfg := WriterAuthorityConfig{
		Dir: cfg.WriterAuthorityDir, ExpectedUID: cfg.WriterAuthorityUID, ExpectedGID: cfg.WriterAuthorityGID,
		ReceiptDir: cfg.WriterReceiptDir, ProducerRevision: buildRevision, ContractSHA256: n17WriterReceiptContractSHA256,
	}
	if len(os.Args) == 2 && os.Args[1] == "authority-init" {
		if err := InitializeWriterAuthority(authorityCfg); err != nil {
			log.Fatalf("writer authority init: %v", err)
		}
		log.Printf("writer authority initialized at %s", authorityCfg.Dir)
		return
	}

	bus, err := NewRedisBus(cfg.RedisURL)
	if err != nil {
		log.Fatalf("redis url invalid: %v", err)
	}
	if writer, writerErr := OpenLastKnownWriter(cfg.LastKnownQuotesDir); writerErr != nil {
		log.Printf("last-known quote persistence disabled: %v", writerErr)
		bus.lastKnownError = "open_error"
	} else {
		bus.lastKnown = writer
	}
	defer bus.Close()
	if cfg.Enabled() || (len(os.Args) == 2 && os.Args[1] == "authority-quiesce") {
		authority, err := OpenWriterAuthority(context.Background(), authorityCfg, bus.rdb)
		if err != nil {
			log.Fatalf("writer authority unavailable: %v", err)
		}
		defer authority.Close()
		bus.AttachWriterAuthority(authority)
		if len(os.Args) == 2 && os.Args[1] == "authority-quiesce" {
			if err := authority.Quiesce(context.Background()); err != nil {
				log.Fatalf("writer authority quiesce: %v", err)
			}
			log.Printf("writer authority quiesced")
			return
		}
	}
	feed := newFeed(cfg, bus, kstZone)
	indexBootID := ""
	if bus.observations != nil {
		indexBootID = bus.observations.bootID
	}
	if indexBootID == "" {
		indexBootID = newProcessBootID()
	}
	journalCtx, stopJournal := context.WithCancel(context.Background())
	feed.socketJournal = startSocketJournal(journalCtx, cfg, indexBootID, processStartedAt)
	defer func() {
		feed.socketJournal.emit(time.Now(), socketJournalEvent{Event: "process_stop", Intentional: true})
		stopJournal()
		select {
		case <-feed.socketJournal.done:
		case <-time.After(time.Second):
		}
	}()
	feed.indexObservations = newIndexObservationCollectorStartedAt(cfg.IndexObservationDir, time.Now, indexBootID, processStartedAt)
	defer feed.indexObservations.close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mux := http.NewServeMux()
	mux.HandleFunc("/health/live", feed.liveHealthHandler)
	mux.HandleFunc("/health/ready", feed.readyHealthHandler)
	mux.HandleFunc("/health", feed.readyHealthHandler)
	mux.HandleFunc("/reconnect", feed.reconnectHandler)
	srv := &http.Server{Addr: "0.0.0.0:" + strconv.Itoa(cfg.HealthPort), Handler: httperr.StandardizeHTTPErrors(mux)}
	go func() {
		log.Printf("health endpoint on :%d", cfg.HealthPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("health server: %v", err)
		}
	}()

	if cfg.Enabled() {
		if err := feed.run(ctx); err != nil {
			log.Printf("feed stopped: %v", err)
		}
	} else {
		log.Printf("LS_COORDINATOR_URL not set — feed disabled, serving health only")
		<-ctx.Done()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	_ = os.Stdout.Sync()
}
