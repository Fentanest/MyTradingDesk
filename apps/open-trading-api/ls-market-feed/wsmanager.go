package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/fentanest/mytradingdesk/pkg/svckit/envx"
)

type registrationWriteError struct {
	Kind string
	// Stage separates an authority allocation/binding failure from a plain
	// websocket write failure; both keep the N17 Kind (§3.8 label split).
	Stage string
	Err   error
}

// authorityFailure marks reader-side writer-authority failures (activation,
// authorized publish) so the generation end is not labelled a read error.
type authorityFailure struct{ err error }

func (e *authorityFailure) Error() string { return e.err.Error() }
func (e *authorityFailure) Unwrap() error { return e.err }

// generationEndReason labels why a socket generation ended. "read_error" is
// kept only for failures of the socket itself (F1 §3.8).
func generationEndReason(ctx context.Context, err error) string {
	var registration *registrationWriteError
	var authority *authorityFailure
	var probe *socketProbeError
	var network net.Error
	switch {
	case ctx.Err() != nil:
		return "context_canceled"
	case err == nil:
		return "receive_ended"
	case errors.As(err, &registration) && registration.Stage == "authority":
		return "authority_error"
	case errors.As(err, &registration):
		return "write_error"
	case errors.As(err, &authority):
		return "authority_error"
	case errors.Is(err, errKISVIRecoveryRequired):
		return "kis_vi_recovery_required"
	case errors.As(err, &probe):
		return probe.reason
	case errors.As(err, &network) && network.Timeout():
		return "read_timeout"
	default:
		return "read_error"
	}
}

func (e *registrationWriteError) Error() string {
	return fmt.Sprintf("registration writer %s: %v", e.Kind, e.Err)
}
func (e *registrationWriteError) Unwrap() error { return e.Err }

// 재접속 진단 결론(2026-09-03): 단일 샤드의 일시 단절은 기존 백오프로 복구하되,
// 모든 핵심 샤드가 2분 안에 3회 이상 다시 끊기면 개별 오류의 합이 아니라 피드 전체
// 장애다. 단순 누적 reconnect 수나 투자자 보조 샤드까지 섞는 판정은 세대 교체와
// 부분 장애를 전역 장애로 오인하므로 기각하고, 샤드 세대별 공유 창으로 감지한다.
// N16-A0의 연결 세대는 이 재접속 진단의 관측 신원일 뿐 writer authority가 아니다.

const (
	registerOK              = "00000"
	rateLimitRsp            = "10003"
	reconnectStormWindow    = 2 * time.Minute
	reconnectStormThreshold = 3
)

var errLSInvalidToken = errors.New("LS websocket token rejected (IGW00121)")

type reconnectStormDetector struct {
	mu     sync.Mutex
	shards []*Shard
	events map[int][]time.Time
	warned bool
}

func newReconnectStormDetector(shards []*Shard) *reconnectStormDetector {
	return &reconnectStormDetector{shards: shards, events: make(map[int][]time.Time, len(shards))}
}

// Observe reports the number of affected core shards once per storm, when
// every core shard crosses the reconnect threshold within the window.
func (d *reconnectStormDetector) Observe(shard *Shard, at time.Time) int {
	if d == nil || shard.isIdleStandby() {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	cutoff := at.Add(-reconnectStormWindow)
	for id, times := range d.events {
		kept := times[:0]
		for _, observed := range times {
			if !observed.Before(cutoff) {
				kept = append(kept, observed)
			}
		}
		if len(kept) == 0 {
			delete(d.events, id)
		} else {
			d.events[id] = kept
		}
	}
	d.events[shard.id] = append(d.events[shard.id], at)

	coreShards := 0
	for _, core := range d.shards {
		if core.isIdleStandby() {
			continue
		}
		if len(d.events[core.id]) < reconnectStormThreshold {
			d.warned = false
			return 0
		}
		coreShards++
	}
	if d.warned {
		return 0
	}
	d.warned = true
	return coreShards
}

// Shard owns one WebSocket connection, registers its symbols' realtime TRs with
// paced registration (≤200/5s per socket), and streams tick frames onto the bus.
// It reconnects with backoff so a dropped socket only affects its own symbols.
type Shard struct {
	socketJournal *socketJournal
	wsSessions    *socketSessions
	wsSessionSlot string
	id            int
	// closing is set by stopShards on process shutdown only; the socket then
	// releases its registrations and sends a close frame before closing.
	closing atomic.Bool
	// keyID is the LS app key this session belongs to: "ls:0" order key,
	// "ls:<n>" realtime subscription key (F1 A1).
	keyID string
	// provider is providerLS (default) or providerKIS; kis holds the KIS-only
	// session state (F1 B, kis_ws.go).
	provider string
	kis      *kisSession
	// quotes decides which symbols also carry the orderbook (orderbook_slots.go).
	auction auctionLifecycle
	quotes  quoteSlots
	wsURL   string
	token   string
	// Owned by serve, after the previous registration writer has stopped.
	tokenRejected bool
	symbolsMu     sync.RWMutex
	symbols       []Symbol
	journalMarket atomic.Value          // string, refreshed with the symbol set
	planned       []plannedRegistration // nil for the symbol-based registration path
	plannedKeys   map[Sub]Symbol
	plannedCodes  map[Sub]Symbol
	handoffs      *registrationHandoffs
	kinds         []string
	mode          string
	bus           *RedisBus
	regInterval   time.Duration
	sessionLabel  func() string
	marketByCode  map[string]string
	// system shards additionally register market-wide TRs (IJ_, US index, LS
	// account notices). Only one shard carries them to avoid duplicate processing.
	system         bool
	reconnectStorm *reconnectStormDetector
	// warned 는 1회성 경고 로그 중복을 막는다. receive() 는 샤드당 단일
	// goroutine 이라 잠금이 필요 없다.
	warned map[string]bool

	subscribed        atomic.Int64
	ticks             atomic.Int64
	obticks           atomic.Int64
	vicks             atomic.Int64
	connected         atomic.Bool
	lastTickAt        atomic.Int64
	registerWake      chan struct{}
	auctionGeneration atomic.Uint64
	noticeClock       func() time.Time // test clock for ACK retry deadlines
	// afterRegistrationWrite is a test barrier (nil in production) between a
	// successful registration write and noticeSent.
	afterRegistrationWrite func(Sub)
	// beforeRegistrationWrite is a test hook (nil in production) after the
	// pacer wait and immediately before the write.
	beforeRegistrationWrite func(Sub)
	// afterRegistrationRelease is a test barrier (nil in production) before
	// the writer selects additions from its registration snapshot.
	afterRegistrationRelease func()
	// afterAuctionCleanup is a test hook (nil in production) run right after
	// endAuctions on the serveConn exit path.
	afterAuctionCleanup func()
	// IJ_ shares this existing system socket: three registrations, no new socket.
	// The sidecar never returns persistence errors into the trade/quote loop.
	indexObservations *indexObservationCollector
	domesticSession   func() SessionState
	indexticks        atomic.Int64

	// 유실 관측. 종전 계측은 **발행에 성공한** 틱만 셌다(ticks). 그래서 부하가
	// 걸려 틱이 새도 "몇 개가 들어왔어야 했는가"를 알 길이 없었고, 봉의 볼륨이
	// 과소 계상돼도 조용했다. 전종목 구독처럼 유량을 크게 올리는 변경은 이
	// 숫자들이 0 인지로만 안전을 말할 수 있다.
	//
	// publishErrs  Redis 발행 실패(파이프라인 오류) — 그 틱은 봉에도 안 들어간다
	// reconnects   소켓 재연결 횟수 — 재연결 사이 구간의 틱은 통째로 없다
	// readGapMaxUs 프레임 사이 최대 간격(µs). 읽기 루프가 publish 를 동기로
	//              기다리므로, 이 값이 커지면 TCP 수신버퍼가 차서 LS 쪽에서
	//              틱이 밀리기 시작한다는 뜻이다(백프레셔 조기경보).
	publishErrs atomic.Int64
	reconnects  atomic.Int64
	// releasedFrames counts frames dropped for symbols this session released.
	releasedFrames atomic.Int64
	readGapMaxUs   atomic.Int64
	unknownFrames  atomic.Int64
	bookFrames     orderbookFrameCounters
	notice         *noticeSession
	// connectedFor belongs to Run/serveConn and excludes dial and cleanup time.
	connectedFor time.Duration
}

// observeReadGap keeps the largest inter-frame gap seen since the last status
// flush. Monotonically max-ed by the single reader goroutine + status reader.
func (s *Shard) observeReadGap(d time.Duration) {
	us := d.Microseconds()
	for {
		cur := s.readGapMaxUs.Load()
		if us <= cur || s.readGapMaxUs.CompareAndSwap(cur, us) {
			return
		}
	}
}

// 재접속 백오프 상한. 여기까지 커진 뒤에도 지터로 흩어진다(상한 구간 2분30초~5분).
//
// 1s→…→16s 초기 5회와 안정 연결 리셋(reconnectStableAfter)은 그대로고, 그 뒤만
// 32s→64s→128s→256s→5m 으로 늘린다. 근거:
//   - LS 계좌(앱키)당 동시 웹소켓 3세션 유량제어(명세 §8.1)와 트래픽 급증 시 호출 횟수
//     제한 약관(§8.4, 2026-12-28 시행) — 장기 무응답에 짧은 주기로 두드리지 않는다.
//   - 2026-08-18 실측: LS 는 IP 단위 신규 연결을 막고 4분 30초간 단일 연결도 거절했다.
//     30초 상한의 15~30초 재시도는 그 차단을 연장하고, 5분 상한은 창을 덮는다.
//   - 2026-09-19 W-N9I: LS 무응답 2시간 동안 약 5,000회 재시도. 4시간 점검 때 30초
//     상한이면 샤드당 ~640회 dial(+coordinator 예약/반납·저널·로그)이 쌓인다.
const maxReconnectBackoff = 5 * time.Minute

// A stable socket starts a fresh retry sequence after its next disconnect.
const reconnectStableAfter = 30 * time.Second

// 샤드 **연결** 개시 간격. 등록(registerInterval, 25ms+)과 달리 종전에는 연결에
// 아무 간격이 없어 샤드 전부가 같은 순간에 SYN 을 냈다. 샤드 14개일 땐 통과했지만
// LS 의 IP 단위 신규연결 제한(위 jitteredBackoff 주석) 때문에, 미장 전종목처럼
// 샤드를 늘리면 기동 자체가 그 제한을 때린다.
// 기본 300ms. `LS_FEED_CONNECT_STAGGER_MS` 로 덮는다 — 소켓당 종목 수를 바꾸면
// 샤드 수가 같이 변하고(미장 350/소켓이면 총 57샤드), 그때 안전한 간격이 달라진다.
// 상수로 두면 값 하나 바꿀 때마다 재빌드해야 해서 실측 자체가 비싸진다.
// 실측 근거(문서 §11.3): 150ms → 24소켓 무결점, 350ms → 35소켓 무결점.
var connectStagger = envDurationMS("LS_FEED_CONNECT_STAGGER_MS", 300*time.Millisecond)

// 재접속 분산 간격. **기동 간격과 일부러 분리한다.**
//
// 종전에는 `connectStagger` 하나를 기동과 재접속이 공유했다. 그러면 기동을
// 안전하게 늘리는 순간 재접속 복구도 같이 느려진다 — 57샤드가 동시에 끊긴 상황에서
// 0.5초를 쓰면 최악 28.5초를 장중에 잃는다. 기동은 한 번뿐이라 여유를 둬도 되지만
// 재접속은 장중에 일어나므로 빠른 쪽이 옳다.
var reconnectStagger = envDurationMS("LS_FEED_RECONNECT_STAGGER_MS", 300*time.Millisecond)

// 분산 간격의 안전 상한. 샤드 하나당 간격이라 57샤드에 곱해진다 —
// 10초면 기동에만 9분 30초가 들어 08:00 개장 전 구독 완료가 깨진다.
// 정책값(현행 1초)은 compose 가 정하고, 이 상한은 **오타 한 번이 기동을
// 마비시키는 것만** 막는다. 상한을 넘기면 기본값으로 되돌리고 로그를 남긴다.
const maxStaggerMS = 10_000

// envDurationMS reads a millisecond env override, falling back on empty/invalid.
func envDurationMS(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	duration, ok := envx.ParseDurationMS(raw)
	if !ok {
		log.Printf("%s=%q 를 읽을 수 없어 기본 %v 를 쓴다", key, raw, fallback)
		return fallback
	}
	ms := int(duration / time.Millisecond)
	if ms > maxStaggerMS {
		log.Printf("%s=%d ms 가 상한 %d ms 를 넘어 기본 %v 를 쓴다", key, ms, maxStaggerMS, fallback)
		return fallback
	}
	return duration
}

// 지금 재접속을 기다리는 샤드 수. 재접속 창을 **동시에 끊긴 만큼만** 넓히기 위한
// 것이다(reconnectWait 주석).
var shardsDown atomic.Int64

// reconnectWait spreads a mass reconnect without slowing a lone one down.
//
// LS 는 공인 IP 단위로 신규 연결을 제한한다. 그런데 재접속 백오프의 첫 대기는
// 0.5~1.0초라(backoff 1s 의 half~full 지터), 샤드가 **동시에** 끊기면 전부 그 0.5초
// 창에 몰려 재시도한다. 실측(2026-08-19 06:10 KST): LS 가 소켓 24개 전부에
// `close 1000 (normal): Bye` 를 보내자 우리 쪽이 0.5초 창에 24연결 ≈ 48/s 로
// 재시도해 3소켓이 `i/o timeout` 을 맞았다. 안전 실측치는 150ms 간격(6.7/s)이다.
//
// 그렇다고 혼자 끊긴 경우까지 넓게 흩으면 그 샤드의 종목 1,500개가 장중에 몇 초를
// 통째로 잃는다. 그래서 **동시에 끊긴 샤드 수에 비례해서만** 창을 넓힌다 — 혼자면
// 종전 그대로 0.5~1.0초, 24개면 기동과 같은 페이싱(reconnectStagger×24 = 7.2초)에
// 균등 분포한다.
func reconnectWait(backoff time.Duration, peersDown int64) time.Duration {
	wait := jitteredBackoff(backoff)
	if peersDown < 1 {
		return wait
	}
	spread := reconnectStagger * time.Duration(peersDown)
	if spread <= wait {
		return wait
	}
	// 이미 넓어진 백오프(연속 실패)의 하한 backoff/2 를 분산 창이 깨지 않는다.
	half := backoff / 2
	if half < 0 {
		half = 0
	}
	return half + time.Duration(rand.Int63n(int64(spread-half)+1))
}

// registerInterval clamps the configured pacing to the socket-safe minimum.
func registerInterval(cfg Config) time.Duration {
	interval := time.Duration(cfg.RegisterIntervalM) * time.Millisecond
	if interval < 25*time.Millisecond {
		interval = 25 * time.Millisecond
	}
	return interval
}

// NewShard builds a shard for a symbol group. The shard flagged system also
// registers market-wide TRs so they are processed exactly once.
func NewShard(id int, cfg Config, token string, symbols []Symbol, bus *RedisBus, sessionLabel func() string, system bool) *Shard {
	mbc := make(map[string]string, len(symbols))
	for _, s := range symbols {
		mbc[s.Shcode] = s.Market
	}
	shard := &Shard{
		auction: auctionLifecycle{enabled: cfg.AuctionIndication},
		id:      id, wsURL: cfg.WSURL, token: token, symbols: symbols,
		kinds: cfg.Subscribe, mode: cfg.FeedMode, bus: bus,
		regInterval: registerInterval(cfg), sessionLabel: sessionLabel, marketByCode: mbc,
		system:       system,
		registerWake: make(chan struct{}, 1),
	}
	shard.journalMarket.Store(symbolSetMarket(symbols))
	if system {
		shard.notice = newNoticeSession(providerLS)
	}
	return shard
}

func (s *Shard) registrations() []Sub { return s.withVIProbe(s.registrationSet(true)) }

// An unused LS worker waits without opening a socket or reserving an LS slot.
func (s *Shard) isIdleStandby() bool {
	if s.isKIS() || s.system || s.connected.Load() {
		return false
	}
	s.symbolsMu.RLock()
	defer s.symbolsMu.RUnlock()
	return len(s.symbols) == 0 && len(s.registrationSetLocked(true)) == 0
}

// Planning excludes slots already reserved for desk books and indications.
// Off and KIS retain their existing accounting.
func (s *Shard) planningRegistrationCount() int {
	return len(s.registrationSet(!s.auction.enabled || s.isKIS()))
}

func (s *Shard) registrationSet(includeReserved bool) []Sub {
	s.symbolsMu.RLock()
	defer s.symbolsMu.RUnlock()
	return s.registrationSetLocked(includeReserved)
}

// Caller holds symbolsMu for reading.
func (s *Shard) registrationSetLocked(includeReserved bool) []Sub {
	// Read all live/desk books under one lock: a replacement must not appear
	// as the old book on one symbol and the new book on a later symbol.
	s.quotes.mu.RLock()
	defer s.quotes.mu.RUnlock()
	var subs []Sub
	if s.system && !s.isKIS() {
		// Account notices use the order key and must be registered before every
		// market-data TR, including after reconnect and the 07:55 rebuild. The
		// writer sends them one at a time (registerWithAuthority).
		for _, trCd := range lsAccountTROrder {
			if lsAccountBreaker.isExcluded(trCd) {
				continue // futures TR that closed the socket (per-process breaker)
			}
			subs = append(subs, Sub{trCd, ""})
		}
	}
	if s.isKIS() && s.keyID == kisOrderKeyID && s.kis.htsID != "" {
		subs = append(subs, Sub{"H0STCNI0", s.kis.htsID}, Sub{"H0GSCNI0", s.kis.htsID})
	}
	if s.isKIS() {
		subs = append(subs, s.kisSafetySubscriptions()...)
	}
	if s.planned != nil {
		for _, reg := range s.planned {
			subs = append(subs, reg.Sub)
		}
	} else {
		for _, sym := range s.symbols {
			id := symbolIdentityKey(sym)
			quote := s.quotes.live[id]
			if includeReserved {
				quote = quote || s.quotes.desk[id]
			}
			subs = append(subs, s.subscriptionsForQuote(sym, quote)...)
		}
		if includeReserved && !s.isKIS() {
			for id, symbol := range s.quotes.overflow {
				carried := false
				for _, own := range s.symbols {
					if symbolIdentityKey(own) == id {
						carried = true
						break
					}
				}
				if !carried {
					for _, sub := range s.subscriptionsForQuote(symbol, true) {
						if quoteTRs[sub.TrCd] {
							subs = append(subs, sub)
						}
					}
				}
			}
		}
	}
	if s.system && s.indexObservations != nil {
		subs = append(subs, indexObservationSubscriptions()...)
	}
	if s.system && !s.isKIS() && !lsAccountBreaker.isExcluded(usIndexTR) {
		subs = append(subs, usIndexSubscriptions()...)
	}
	if includeReserved {
		subs = append(subs, s.auctionSubscriptions()...)
	}
	return subs
}

// symbolsForRegistration recovers registration identity from the same Symbol
// and SubscriptionsFor inputs that produced the outbound message. tr_key text is
// never sliced to guess a symbol. Multiple distinct candidates remain
// ambiguous and are intentionally excluded from successful receive attribution.
func (s *Shard) symbolsForRegistration(sub Sub) []Symbol {
	s.symbolsMu.RLock()
	if s.planned != nil {
		defer s.symbolsMu.RUnlock()
		if symbol, ok := s.plannedKeys[Sub{sub.TrCd, strings.TrimSpace(sub.TrKey)}]; ok {
			return []Symbol{symbol}
		}
		return nil
	}
	s.symbolsMu.RUnlock()
	symbols := s.symbolSnapshot()
	if quoteTRs[sub.TrCd] {
		s.quotes.mu.RLock()
		for _, symbol := range s.quotes.overflow {
			symbols = append(symbols, symbol)
		}
		s.quotes.mu.RUnlock()
	}
	matched := make([]Symbol, 0, 1)
	seen := make(map[string]struct{})
	for _, symbol := range symbols {
		for _, candidate := range s.subscriptionsFor(symbol) {
			if candidate != sub {
				continue
			}
			identity := symbolSubscriptionIdentity(symbol)
			if _, duplicate := seen[identity]; !duplicate {
				seen[identity] = struct{}{}
				matched = append(matched, symbol)
			}
			break
		}
	}
	return matched
}

func symbolSubscriptionIdentity(symbol Symbol) string {
	return symbol.Market + "|" + symbol.RealtimeKey + "|" + symbol.Shcode
}

func (s *Shard) symbolSnapshot() []Symbol {
	s.symbolsMu.RLock()
	defer s.symbolsMu.RUnlock()
	return append([]Symbol(nil), s.symbols...)
}

func (s *Shard) symbolCount() int {
	s.symbolsMu.RLock()
	defer s.symbolsMu.RUnlock()
	return len(s.symbols)
}

func (s *Shard) hasSymbol(symbol Symbol) bool {
	want := symbolSubscriptionIdentity(symbol)
	s.symbolsMu.RLock()
	defer s.symbolsMu.RUnlock()
	for _, current := range s.symbols {
		if symbolSubscriptionIdentity(current) == want {
			return true
		}
	}
	return false
}

// AddSymbols mutates the next reconnect's registration set and wakes the live
// connection writer. It never closes the socket, so a watchlist-only addition
// cannot create a feed-wide capture gap.
// RemoveSymbols drops symbols from this session. The registration writer
// releases their registrations one by one (releaseRegistrations) and retires
// the trade receipts, so the session keeps running (user decision 9/24).
func (s *Shard) RemoveSymbols(symbols []Symbol) int {
	if s == nil || len(symbols) == 0 {
		return 0
	}
	drop := make(map[string]bool, len(symbols))
	for _, symbol := range symbols {
		drop[symbolSubscriptionIdentity(symbol)] = true
	}
	s.symbolsMu.Lock()
	kept := s.symbols[:0:0]
	removed := 0
	for _, symbol := range s.symbols {
		if drop[symbolSubscriptionIdentity(symbol)] {
			removed++
			continue
		}
		kept = append(kept, symbol)
	}
	s.symbols = kept
	if removed > 0 {
		s.journalMarket.Store(symbolSetMarket(kept))
	}
	s.symbolsMu.Unlock()
	for _, symbol := range symbols {
		s.quotes.setLive(symbolIdentityKey(symbol), false)
	}
	if removed > 0 {
		s.wakeRegistrations()
	}
	return removed
}

func (s *Shard) wakeRegistrations() {
	select {
	case s.registerWake <- struct{}{}:
	default:
	}
}

func (s *Shard) noticeNow() time.Time {
	if s.noticeClock != nil {
		return s.noticeClock()
	}
	return time.Now()
}

// carriesRegistration resolves both the physical TR/key and the symbol in
// the payload. LS can omit the key on data frames; the TR and the resolved
// symbol still have to identify exactly one registration.
func (s *Shard) carriesRegistration(tr, key, code string) (Symbol, bool) {
	key = strings.TrimSpace(key)
	s.symbolsMu.RLock()
	if s.planned != nil {
		defer s.symbolsMu.RUnlock()
		if key == "" {
			symbol, ok := s.plannedCodes[Sub{tr, code}]
			return symbol, ok
		}
		symbol, ok := s.plannedKeys[Sub{tr, key}]
		return symbol, ok && symbol.Shcode == code
	}
	s.symbolsMu.RUnlock()
	symbols := s.symbolSnapshot()
	if quoteTRs[tr] {
		s.quotes.mu.RLock()
		for _, symbol := range s.quotes.overflow {
			symbols = append(symbols, symbol)
		}
		s.quotes.mu.RUnlock()
	}
	for _, symbol := range symbols {
		if symbol.Shcode != code {
			continue
		}
		for _, sub := range s.subscriptionsFor(symbol) {
			if sub.TrCd == tr && (key == "" || strings.TrimSpace(sub.TrKey) == key) {
				return symbol, true
			}
		}
	}
	return Symbol{}, false
}

// waitRegistrationTurn keeps LS registrations and releases under the per-IP
// limit shared by every LS session of this process.
func (s *Shard) waitRegistrationTurn(ctx context.Context) error {
	if s.isKIS() {
		return nil
	}
	wait := time.Until(lsRegistrationPacer.reserve(time.Now()))
	if wait <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// releaseRegistrations unsubscribes what left the registration set: a desk
// orderbook the desk no longer shows, a live-bot orderbook whose bot stopped,
// or every registration of a removed or moved symbol. Trade releases retire
// their writer receipt. LS release ACKs carry no tr_key (§12.1); nothing waits
// on them — frames that still arrive for a released symbol are dropped by
// carriesRegistration.
func (s *Shard) releaseRegistrations(ctx context.Context, conn *websocket.Conn, sent map[Sub]struct{}, writers *writerGeneration) error {
	return s.releaseRegistrationSet(ctx, conn, sent, writers, s.registrations())
}

func (s *Shard) releaseRegistrationSet(ctx context.Context, conn *websocket.Conn, sent map[Sub]struct{}, writers *writerGeneration, desired []Sub) error {
	current := map[Sub]bool{}
	for _, sub := range desired {
		current[sub] = true
	}
	var gone []Sub
	for sub := range sent {
		if !current[sub] {
			gone = append(gone, sub)
		}
	}
	sort.Slice(gone, func(i, j int) bool {
		if gone[i].TrCd != gone[j].TrCd {
			return gone[i].TrCd < gone[j].TrCd
		}
		return gone[i].TrKey < gone[j].TrKey
	})
	for _, sub := range gone {
		if err := s.waitRegistrationTurn(ctx); err != nil {
			return nil
		}
		if writers != nil && writerTR(sub.TrCd) && !writers.retireRegistration(ctx, s.bus, sub, time.Now()) {
			return fmt.Errorf("writer retirement unconfirmed for %s", sub.TrCd)
		}
		var msg map[string]any
		if s.isKIS() {
			msg = s.kisMessage(sub, "2")
		} else {
			msg = map[string]any{
				"header": map[string]string{"token": s.token, "tr_type": lsRegistrationType(sub.TrCd, false)},
				"body":   map[string]string{"tr_cd": sub.TrCd, "tr_key": sub.TrKey},
			}
		}
		raw, _ := json.Marshal(msg)
		if err := s.writeText(conn, raw); err != nil {
			return err
		}
		if s.isKIS() {
			s.retireKISSafetyRegistration(sub)
		}
		kisAuctionRelease := s.auction.enabled && isKISDomesticQuoteTR(sub.TrCd)
		if auctionIndicationTRs[sub.TrCd] {
			s.retireAuction(ctx, sub, "demand_released")
		} else if kisAuctionRelease {
			s.retireAuction(ctx, sub, "unsubscribed")
		}
		if s.bus != nil && s.bus.observations != nil {
			s.bus.observations.EndSubscription(s.id, 0, sub, time.Now())
		}
		delete(sent, sub)
		if !s.isKIS() {
			s.subscribed.Add(-1) // KIS counts its UNSUBSCRIBE reply instead
		}
		if s.handoffs != nil {
			s.handoffs.release(s, sub)
		}
		if auctionIndicationTRs[sub.TrCd] {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(s.regInterval):
			}
		}
	}
	return nil
}

// releaseVIProbeHandoffs applies probe-sent registrations that real demand took
// over. The remaining probe-era ACK count becomes zero-revision pending
// placeholders and e.vi closes to unconfirmed before an UNSUB leaves. A
// registration already in sent is UNSUB'd and removed so the add loop sends a
// fresh real SUB (new revision and ACK); a handoff absent from sent (already
// released) still records the placeholders before the new real SUB. A real
// registration revision already on the wire is filtered out in withVIProbe so
// its confirmation is never churned.
func (s *Shard) releaseVIProbeHandoffs(ctx context.Context, conn *websocket.Conn, sent map[Sub]struct{}) error {
	if !s.isKIS() || s.kis.viProbe == nil {
		return nil
	}
	p := s.kis.viProbe
	p.mu.Lock()
	if len(p.handoffs) == 0 {
		p.mu.Unlock()
		return nil
	}
	subs := make([]Sub, 0, len(p.handoffs))
	for sub := range p.handoffs {
		subs = append(subs, sub)
	}
	p.handoffs = map[Sub]bool{}
	p.mu.Unlock()
	sort.Slice(subs, func(i, j int) bool {
		if subs[i].TrCd != subs[j].TrCd {
			return subs[i].TrCd < subs[j].TrCd
		}
		return subs[i].TrKey < subs[j].TrKey
	})
	e := s.kis.entry
	for _, sub := range subs {
		_, inSent := sent[sub]
		if e != nil {
			e.mu.Lock()
			p.mu.Lock()
			probeAcks := p.handoffAcks[sub]
			delete(p.handoffAcks, sub)
			p.mu.Unlock()
			// The probe registration never carried a real revision. Close the
			// VI confirmation across the handoff gap and convert remaining
			// probe-era ACK replies into zero-revision placeholders.
			delete(e.registrations, sub)
			delete(e.ackPending, sub)
			if axis, vi, ok := kisSafetyTR(sub.TrCd); ok && vi && validKRCode(sub.TrKey) {
				key := axis + ":" + sub.TrKey
				c := unconfirmed("waiting_for_registration_ack")
				c.RegistrationRevision = e.vi[key].RegistrationRevision
				e.vi[key] = c
			}
			for i := 0; i < probeAcks; i++ {
				e.pending[sub] = append(e.pending[sub], 0)
			}
			e.mu.Unlock()
		}
		if !inSent {
			continue
		}
		if err := s.waitRegistrationTurn(ctx); err != nil {
			return nil
		}
		raw, _ := json.Marshal(s.kisMessage(sub, "2"))
		if err := s.writeText(conn, raw); err != nil {
			return err
		}
		delete(sent, sub)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(s.regInterval):
		}
	}
	return nil
}

// reRegisterKISVI releases and re-subscribes the VI registrations of axes whose
// last VI record could not be routed. It keeps the same socket: the writer sends
// UNSUB and the add loop sends SUB again, so prepareKISSafetyRegistration issues
// a fresh registration revision and ACK. e.vi stays unconfirmed across the gap.
func (s *Shard) reRegisterKISVI(ctx context.Context, conn *websocket.Conn, sent map[Sub]struct{}) (time.Duration, bool, error) {
	if !s.isKIS() || s.kis.entry == nil {
		return 0, false, nil
	}
	due, nextWait, waiting := s.takeKISVIReRegisterAxes(time.Now())
	for _, axis := range due {
		var subs []Sub
		for sub := range sent {
			subAxis, isVI, ok := kisSafetyTR(sub.TrCd)
			if ok && isVI && subAxis == axis {
				subs = append(subs, sub)
			}
		}
		sort.Slice(subs, func(i, j int) bool {
			if subs[i].TrCd != subs[j].TrCd {
				return subs[i].TrCd < subs[j].TrCd
			}
			return subs[i].TrKey < subs[j].TrKey
		})
		for _, sub := range subs {
			if err := s.waitRegistrationTurn(ctx); err != nil {
				return 0, false, nil
			}
			raw, _ := json.Marshal(s.kisMessage(sub, "2"))
			if err := s.writeText(conn, raw); err != nil {
				return 0, false, err
			}
			e := s.kis.entry
			e.mu.Lock()
			// The add loop re-registers this sub and issues the new revision.
			// Keep the VI state (unconfirmed) so the UNSUB/SUB gap stays closed.
			delete(e.registrations, sub)
			delete(e.ackPending, sub)
			e.mu.Unlock()
			delete(sent, sub)
			select {
			case <-ctx.Done():
				return 0, false, nil
			case <-time.After(s.regInterval):
			}
		}
	}
	return nextWait, waiting, nil
}

func (s *Shard) AddSymbols(symbols []Symbol) int {
	if s == nil || len(symbols) == 0 {
		return 0
	}
	s.symbolsMu.Lock()
	existing := make(map[string]struct{}, len(s.symbols))
	for _, symbol := range s.symbols {
		existing[symbolSubscriptionIdentity(symbol)] = struct{}{}
	}
	added := 0
	for _, symbol := range symbols {
		identity := symbolSubscriptionIdentity(symbol)
		if _, ok := existing[identity]; ok {
			continue
		}
		existing[identity] = struct{}{}
		s.symbols = append(s.symbols, symbol)
		s.marketByCode[symbol.Shcode] = symbol.Market
		added++
	}
	if added > 0 {
		s.journalMarket.Store(symbolSetMarket(s.symbols))
	}
	s.symbolsMu.Unlock()
	if added > 0 {
		s.wakeRegistrations()
	}
	return added
}

func (s *Shard) marketForCode(code string) string {
	s.symbolsMu.RLock()
	defer s.symbolsMu.RUnlock()
	return s.marketByCode[code]
}

func (s *Shard) statusMarket() string {
	return symbolSetMarket(s.symbolSnapshot())
}

func symbolSetMarket(symbols []Symbol) string {
	domestic, overseas := false, false
	for _, symbol := range symbols {
		if isOverseasSymbol(symbol) {
			overseas = true
		} else {
			domestic = true
		}
	}
	switch {
	case domestic && overseas:
		return "mixed"
	case overseas:
		return "us"
	default:
		return "kr"
	}
}

func isOverseasTR(trCd string) bool {
	return trCd == overseasTradeTR || trCd == overseasQuoteTR || isKISOverseasTR(trCd)
}

// tickSession 은 이 프레임에 찍을 세션 스탬프를 고른다.
//
// **샤드 단위로 갈 수 없다.** buildShards 가 국내·해외 심볼을 combined 로 합쳐
// 200개씩 자르므로 한 소켓에 두 시장이 섞인다(그래서 AAPL 스냅샷에 국장용
// feed_mode="unified" 가 찍혀 있다). 분기는 반드시 **프레임 단위**여야 한다.
//
// 미장은 전역 시계를 보지 않는다 — 프레임이 현지 시각을 들고 오므로 세션이 틱의
// 순수 함수다(sessions_us.go). 국장은 종전 그대로 sessionTicker 가 만든 전역 라벨을
// 쓴다: sessions.go / DetectSession / md:session 은 한 줄도 바뀌지 않는다.
func (s *Shard) tickSession(trCd string, body map[string]any) sessionStamp {
	if isOverseasTR(trCd) {
		return usSessionFromFrame(body)
	}
	return krSessionStamp(s.sessionLabel())
}

func codeFromFrame(trCd string, header map[string]any, body map[string]any) string {
	code := strings.TrimSpace(toStr(body["shcode"]))
	if code == "" && isOverseasTR(trCd) {
		code = strings.TrimSpace(toStr(body["symbol"]))
	}
	if code != "" {
		return code
	}
	k := strings.TrimSpace(toStr(header["tr_key"]))
	if isKISTR(trCd) {
		// KIS tr_key: 6-digit code for 국장, "D"+exchange+ticker for 미장.
		if isKISOverseasTR(trCd) && kisLooksLikeRealtimeSymbol(k) {
			return k[4:]
		}
		return k
	}
	if len(k) > 0 && (k[0] == 'N' || k[0] == 'U') {
		return strings.TrimSpace(k[1:])
	}
	if isOverseasTR(trCd) && len(k) > 2 {
		return strings.TrimSpace(k[2:])
	}
	return k
}

// subscriptionStatusEvent turns an overseas trade registration response into
// the checked-in ls-market-event contract. ACK is diagnostic only: live capture
// or an explicit reject remains the observer's terminal evidence. Publishing
// every GSC result was chosen over a second hard-coded five-symbol list, which
// would silently diverge from the shared JSON contract.
func subscriptionStatusEvent(header map[string]any, observedAt time.Time) (map[string]string, bool) {
	trCd := strings.TrimSpace(toStr(header["tr_cd"]))
	rspCd := strings.TrimSpace(toStr(header["rsp_cd"]))
	if trCd != overseasTradeTR || rspCd == "" {
		return nil, false
	}
	symbol := strings.ToUpper(codeFromFrame(trCd, header, nil))
	if symbol == "" {
		return nil, false
	}
	kind := "subscription_reject"
	if rspCd == registerOK {
		kind = "subscription_ack"
	}
	return map[string]string{
		"kind":             kind,
		"symbol":           symbol,
		"tr_cd":            trCd,
		"response_code":    rspCd,
		"response_message": strings.TrimSpace(toStr(header["rsp_msg"])),
		"observed_at":      observedAt.UTC().Format(time.RFC3339Nano),
	}, true
}

func fallbackMarket(trCd string) string {
	switch trCd {
	case overseasTradeTR, overseasQuoteTR, kisOverseasTradeTR, kisOverseasQuoteTR:
		return "us"
	case "K3_", "HA_":
		return "kosdaq"
	case "S3_", "H1_":
		return "kospi"
	default:
		// NXT/통합/한투 TR 은 TR 만으로 시장을 알 수 없다 — 코스피로 짐작하지 않는다.
		return ""
	}
}

// Run connects and serves until ctx is cancelled, reconnecting with backoff.
func (s *Shard) Run(ctx context.Context) {
	var backoff time.Duration
	for ctx.Err() == nil {
		s.connectedFor = 0 // A failed dial must not reuse the prior socket's uptime.
		if s.hasNotices() {
			s.noticeState(context.Background(), "reconnecting", time.Now())
		}
		var err error
		if s.isKIS() {
			err = s.serveKIS(ctx)
		} else {
			err = s.serve(ctx)
		}
		if ctx.Err() == nil && (s.bus == nil || s.bus.authority == nil) {
			gapAt := time.Now()
			for _, symbol := range s.symbolSnapshot() {
				if s.bus != nil {
					s.bus.MarkCandleCaptureGap(context.Background(), symbol.Shcode, gapAt)
				}
			}
		}
		s.connected.Store(false)
		if s.hasNotices() {
			state := "reconnecting"
			if ctx.Err() != nil {
				state = "closed"
			}
			s.noticeState(context.Background(), state, time.Now())
		}
		s.reconnects.Add(1)
		if ctx.Err() != nil {
			return
		}
		if coreShards := s.reconnectStorm.Observe(s, time.Now()); coreShards > 0 {
			log.Printf("TERMINAL WARNING: reconnect storm: all %d core shards reconnected at least %d times within %s",
				coreShards, reconnectStormThreshold, reconnectStormWindow)
		}
		// 대기에 들어가기 전에 센다 — 이 값이 "지금 같이 끊겨 있는 샤드 수"이고,
		// 재접속 창을 그만큼만 넓힌다(reconnectWait).
		backoff = nextReconnectBackoff(backoff, s.connectedFor)
		down := shardsDown.Add(1)
		wait := reconnectWait(backoff, down)
		if s.socketJournal != nil {
			event := s.journalEvent("reconnect_scheduled")
			ms := wait.Milliseconds()
			event.DelayMS, event.WaitingShards = &ms, down
			s.socketJournal.emit(time.Now(), event)
		}
		if err != nil {
			log.Printf("shard %d socket error: %v; reconnecting in %.1fs (동시 대기 %d)",
				s.id, err, wait.Seconds(), down)
		}
		select {
		case <-ctx.Done():
			shardsDown.Add(-1)
			return
		case <-time.After(wait):
		}
		shardsDown.Add(-1)
	}
}

func nextReconnectBackoff(previous, connectedFor time.Duration) time.Duration {
	if previous == 0 || connectedFor >= reconnectStableAfter {
		return time.Second
	}
	if next := previous * 2; next < maxReconnectBackoff {
		return next
	}
	return maxReconnectBackoff
}

// jitteredBackoff spreads retries over [backoff/2, backoff].
//
// **왜 지터가 필요한가 (2026-08-18 실측).** 샤드는 각자 도는데 백오프가 전부 같은
// 값에서 같은 배로 늘어나 **박자가 맞는다**. 한꺼번에 끊기면 1초 뒤 14개가 동시에,
// 2초 뒤 또 동시에 재시도한다. 그런데 LS 는 **공인 IP 단위로 신규 연결을 제한**한다
// (LS 문서 미기재. 실측: 40개를 동시에 열자 전부 handshake timeout 이 났고 그 뒤
// 4분 30초간 단일 연결조차 거절됐다 — 기존 연결은 무사). 그래서 일제 재시도가
// 차단을 **연장**시킨다. 이날 재접속 카운터가 0 → 36 까지 불어난 것이 그 결과다.
// 지터를 섞으면 재시도가 시간에 흩어져 차단이 스스로 풀린다.
func jitteredBackoff(backoff time.Duration) time.Duration {
	if backoff <= 0 {
		return 0
	}
	half := backoff / 2
	return half + time.Duration(rand.Int63n(int64(backoff-half)+1))
}

func (s *Shard) serve(ctx context.Context) (serveErr error) {
	start := time.Now()
	var conn *websocket.Conn
	defer func() {
		if conn == nil {
			s.journalConnectFailed(ctx, start, serveErr)
			if ctx.Err() == nil && s.system && s.indexObservations != nil {
				s.indexObservations.MarkOwnerSocketAbsent()
			}
		}
	}()
	var transport *handshakeCapture
	if s.wsSessions != nil {
		slot := s.wsSessionSlot
		if slot == "" {
			return &coordinatorConfigError{message: "LS physical socket slot is unbound"}
		}
		revision, err := s.wsSessions.Reserve(ctx, slot)
		if err != nil {
			return err
		}
		defer func() {
			closed := conn == nil && transport == nil // No socket was created.
			if conn != nil {
				_ = conn.Close()
			}
			if transport != nil {
				closed = transport.closeDone.Load()
			}
			if err := s.wsSessions.Closed(closedSocketContext(ctx), slot, revision, closed); err != nil {
				log.Printf("shard %d LS socket reservation return unconfirmed: %v", s.id, err)
			}
		}()
	}
	if s.tokenRejected {
		key := 0
		if s.keyID != "" {
			var err error
			key, err = strconv.Atoi(strings.TrimPrefix(s.keyID, "ls:"))
			if err != nil {
				return errors.New("invalid LS websocket key identity")
			}
		}
		// Report only the token actually rejected. The central owner matches
		// its current lease before invalidating and retains OAuth singleflight,
		// credential recovery and issuance limits.
		token, err := refreshCoordinatorWSToken(ctx, key, s.token)
		if err != nil {
			return err // Run applies the existing reconnect backoff.
		}
		if token.AccessToken == s.token {
			return errLSInvalidToken // Do not register again with a known reject.
		}
		s.token = token.AccessToken
		s.tokenRejected = false
	}
	var err error
	dialAt := time.Now()
	conn, transport, err = s.dialWSWithCloseProof(ctx)
	if err != nil {
		return err
	}
	err = s.serveConn(ctx, conn, dialAt)
	if errors.Is(err, errLSInvalidToken) {
		s.tokenRejected = true
	}
	return err
}

// serveKIS issues (or reuses) the key's approval_key, then serves the socket
// exactly like an LS session.
func (s *Shard) serveKIS(ctx context.Context) (serveErr error) {
	start := time.Now()
	var conn *websocket.Conn
	defer func() {
		if conn == nil {
			s.journalConnectFailed(ctx, start, serveErr)
		}
	}()
	approval, err := s.kis.approvals.get(ctx, s.kis.key)
	if err != nil {
		return fmt.Errorf("%s: %w", s.keyID, err)
	}
	s.kis.approval = approval
	// The 미장 prefix (D night / R daytime) is fixed for this connection; the
	// feed drops the connection when the US session phase changes.
	connCtx, drop := context.WithCancel(ctx)
	defer drop()
	s.kis.mu.Lock()
	s.kis.daytime = kisDaytimeFor(time.Now())
	s.kis.dropConn = drop
	s.kis.mu.Unlock()
	dialAt := time.Now()
	conn, err = s.dialWS(connCtx)
	if err != nil {
		return err
	}
	return s.serveConn(connCtx, conn, dialAt)
}

// serveConn owns one connected socket: writer authority, observation
// generation, the registration writer and the frame reader.
func (s *Shard) serveConn(ctx context.Context, conn *websocket.Conn, dialStarted ...time.Time) (receiveErr error) {
	defer conn.Close()
	connectedAt := time.Now()
	s.subscribed.Store(0)
	if s.isKIS() && s.kis.entry != nil {
		s.resetKISEntry(s.kisBusinessDate())
	}
	s.connected.Store(true)
	defer s.connected.Store(false)
	if s.hasNotices() {
		s.beginNotices(context.Background(), time.Now())
	}
	if s.isKIS() {
		s.kis.ciphers = map[string]kisCipherMaterial{}
	}
	var observations *observationStore
	if s.bus != nil {
		observations = s.bus.observations
	}
	generation := uint64(0)
	if observations != nil {
		generation = observations.BeginGeneration(s.id)
	} else if s.auction.enabled {
		generation = s.auctionGeneration.Add(1)
	}
	dialAt := connectedAt
	if len(dialStarted) > 0 {
		dialAt = dialStarted[0]
	}
	journal := s.journalConnected(generation, connectedAt, dialAt)
	if s.isKIS() && s.kis.entry != nil {
		s.beginKISSafetyGeneration(kisSafetySocketGeneration.Add(1))
	}
	if s.indexObservations != nil {
		s.indexObservations.BeginGeneration(s.id, generation)
	}
	writers, err := newWriterGeneration(ctx, s.bus.authority, s)
	if err != nil {
		if observations != nil {
			observations.EndGeneration(s.id, generation, "authority_error")
		}
		if s.indexObservations != nil {
			s.indexObservations.EndGeneration(s.id, generation, "authority_error", time.Now())
		}
		if journal != nil {
			journal.disconnected(time.Now(), err, 0, subscriptionProbeWire{}, ctx.Err() != nil, "authority_error")
		}
		return fmt.Errorf("writer authority generation: %w", err)
	}

	probe := s.newSocketProbe(conn, generation)
	probeFailed := make(chan error, 1)
	if probe != nil {
		probe.onUnhealthy = func(err error) { probeFailed <- err }
	}
	probeCtx, cancelProbe := context.WithCancel(ctx)
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		if probe != nil {
			probe.run(probeCtx)
		}
	}()
	defer func() {
		cancelProbe()
		// Later defers finish the graceful goodbye first. Close before joining
		// so an in-flight control write wakes without waiting for its deadline.
		_ = conn.Close()
		<-probeDone
	}()

	// closedAt is the instant the exit path first observed the socket end. It
	// is captured before the auction writer join and the auction cleanup
	// (endAuctions, Redis I/O) so the futures breaker's 10 s window is never
	// eaten by cleanup time (INTEG5-R1). Zero only if no branch set it.
	var closedAt time.Time
	var journalAt time.Time
	var journalRegistered int64
	var journalProbe subscriptionProbeWire
	var journalIntentional bool
	var journalClass string
	markClosed := func(err error) {
		if closedAt.IsZero() {
			s.connectedFor = time.Since(connectedAt)
			closedAt = s.noticeNow()
			if journal != nil {
				journalAt, journalRegistered = closedAt, journal.registered.Load()
				journalIntentional = ctx.Err() != nil
				journalClass = generationEndReason(ctx, err)
				if probe != nil {
					journalProbe = probeWire(probe.stats)
				}
			}
			cancelProbe()
			// End receiver continuity at the observed close, before joining a
			// writer or doing any deferred notice/auction Redis cleanup.
			if observations != nil {
				observations.EndGenerationAt(s.id, generation, generationEndReason(ctx, err), closedAt)
			}
		}
	}
	defer func() {
		if s.hasNotices() {
			state := "reconnecting"
			if ctx.Err() != nil {
				state = "closed"
			} else {
				// LS ended the socket (not our cancel/rebuild): futures breaker,
				// judged at the captured close instant.
				at := closedAt
				if at.IsZero() {
					at = s.noticeNow()
				}
				s.noticeSocketClosed(context.Background(), at)
			}
			s.noticeState(context.Background(), state, time.Now())
		}
		reason := generationEndReason(ctx, receiveErr)
		if observations != nil {
			at := closedAt
			if at.IsZero() {
				at = time.Now()
			}
			observations.EndGenerationAt(s.id, generation, reason, at)
		}
		if s.indexObservations != nil {
			s.indexObservations.EndGeneration(s.id, generation, reason, time.Now())
		}
		if writers != nil {
			if writers.retireAll(context.Background(), s.bus, time.Now()) && s.handoffs != nil {
				s.handoffs.release(s, Sub{})
			}
		} else if s.handoffs != nil {
			s.handoffs.release(s, Sub{})
		}
	}()

	// **취소된 세대의 소켓을 즉시 닫는다.** 없으면 receive 가 `ReadMessage()` 에
	// 묶여 있어, 조용한 소켓은 ctx 가 취소된 뒤에도 TCP 타임아웃까지 살아 있다
	// (실측 2026-08-19 07:55 KST 일일 재접속: 옛 세대가 ~3분간 안 죽어 같은 공인
	// IP 에 소켓이 최대 47개로 겹쳤고, 그 겹침 구간에서 새 세대 5샤드가
	// `dial i/o timeout` — LS 의 연결 rate 거절 신호 — 을 맞았다).
	// gorilla 는 Close 를 다른 goroutine 에서 부르는 것을 허용한다.
	served := make(chan struct{})
	closerDone := make(chan struct{})
	// Runs after close(served): on shutdown the final goodbye must finish
	// before the deferred conn.Close above tears the socket down.
	defer func() { <-closerDone }()
	defer close(served)
	writerExited := make(chan struct{})
	go func() {
		defer close(closerDone)
		select {
		case <-ctx.Done():
			if s.closing.Load() {
				s.closeGracefully(conn, writerExited)
				return
			}
			_ = conn.Close()
		case <-served:
			if ctx.Err() != nil && s.closing.Load() {
				s.closeGracefully(conn, writerExited)
			}
		}
	}()

	// register in a goroutine (writer); receive in this goroutine (reader). gorilla
	// permits one concurrent reader + one concurrent writer.
	regCtx, cancelReg := context.WithCancel(ctx)
	defer cancelReg()
	if s.auction.enabled {
		go s.runAuctionClock(regCtx, generation)
		defer func() {
			s.endAuctions(context.Background(), generation)
			if s.afterAuctionCleanup != nil {
				s.afterAuctionCleanup() // test hook: cleanup duration on a virtual clock
			}
		}()
	}
	writerDone := make(chan error, 1)
	readerDone := make(chan error, 1)
	go func(done chan<- error) {
		done <- s.registerWithAuthority(regCtx, conn, generation, writers, journal)
		close(writerExited)
	}(writerDone)
	go func() {
		reads := s.trackSocketReads(conn, generation, probe)
		reads.journal = journal
		var err error
		if s.isKIS() {
			err = s.readKIS(ctx, conn, generation, writers, reads)
		} else {
			err = s.readLS(ctx, conn, generation, writers, reads)
		}
		reads.restore()
		readerDone <- err
	}()
	if journal != nil {
		defer func() {
			journal.disconnected(journalAt, receiveErr, journalRegistered, journalProbe, journalIntentional, journalClass)
		}()
	}
	for {
		select {
		case err := <-probeFailed:
			markClosed(err)
			cancelReg()
			_ = conn.Close()
			<-readerDone
			s.joinAuctionWriter(conn.Close, writerDone)
			return err
		case err := <-writerDone:
			writerDone = nil
			if err == nil {
				continue
			}
			markClosed(err)
			_ = conn.Close()
			<-readerDone
			return err
		case err := <-readerDone:
			markClosed(err) // before the auction writer join and any cleanup
			cancelReg()
			if errors.Is(err, errLSInvalidToken) {
				// A refreshed token may only replace s.token after all writes
				// using this rejected token have stopped.
				_ = conn.Close()
				if writerDone != nil {
					<-writerDone
				}
			} else {
				s.joinAuctionWriter(conn.Close, writerDone)
			}
			return err
		}
	}
}

// Off preserves the reader-return behavior; on must retire only after the
// writer can no longer create a late activation.
func (s *Shard) joinAuctionWriter(closeConn func() error, writerDone <-chan error) {
	if s.auction.enabled {
		_ = closeConn()
		if writerDone != nil {
			<-writerDone
		}
	}
}

func (s *Shard) register(ctx context.Context, conn *websocket.Conn, generation uint64) error {
	return s.registerWithAuthority(ctx, conn, generation, nil, nil)
}

func (s *Shard) registerWithAuthority(ctx context.Context, conn *websocket.Conn, generation uint64, writers *writerGeneration, journal *socketJournalConnection) (registerErr error) {
	if s.isKIS() && s.kis.viProbe != nil {
		s.kis.viProbe.resetWriterState()
	}
	sent := map[Sub]struct{}{}
	var reportPending bool
	var total int
	if journal != nil {
		reportPending = true
		defer func() {
			if reportPending {
				failed := 0
				if registerErr != nil {
					failed = 1
				}
				journal.registration(sent, total, failed, false)
			}
		}()
	}
	reportComplete := func() {
		if reportPending && len(sent) == total {
			journal.registration(sent, total, 0, true)
			reportPending = false
		}
	}
	for {
		var auctionRetryWake time.Time
		// Releases and additions must use the same snapshot. Demand may change
		// while we write; its wake is consumed by the next complete diff.
		desired := s.registrations()
		total = len(desired)
		if err := s.releaseRegistrationSet(ctx, conn, sent, writers, desired); err != nil {
			return &registrationWriteError{Kind: "authority_unavailable", Stage: "websocket_write", Err: err}
		}
		if s.afterRegistrationRelease != nil {
			s.afterRegistrationRelease()
		}
		if err := s.releaseVIProbeHandoffs(ctx, conn, sent); err != nil {
			return &registrationWriteError{Kind: "authority_unavailable", Stage: "websocket_write", Err: err}
		}
		_, _, err := s.reRegisterKISVI(ctx, conn, sent)
		if err != nil {
			return &registrationWriteError{Kind: "authority_unavailable", Stage: "websocket_write", Err: err}
		}
		s.sweepNoticeDeadlines(ctx, s.noticeNow())
		// LS account ACKs carry tr_cd null, so account registrations are
		// serialized: one outstanding at a time, attributed by noticeAccountACK.
		// Market-data registrations (tr_type "3", ACK names its tr_cd) keep
		// flowing on the shared pacer while an account ACK is awaited.
		var accounts, others []Sub
		for _, sub := range desired {
			account := accountTRs[sub.TrCd] && s.hasLSAccountNotices()
			if _, exists := sent[sub]; exists {
				if account && s.noticeRetryDue(sub.TrCd, s.noticeNow()) {
					accounts = append(accounts, sub)
				}
				continue
			}
			if account {
				accounts = append(accounts, sub)
			} else {
				others = append(others, sub)
			}
		}
		for len(accounts) > 0 || len(others) > 0 {
			if ctx.Err() != nil {
				return nil
			}
			var sub Sub
			if len(accounts) > 0 && s.accountSlotFree(ctx, s.noticeNow()) {
				sub, accounts = accounts[0], accounts[1:]
				if _, resend := sent[sub]; resend && !s.claimNoticeRetry(ctx, sub.TrCd, s.noticeNow()) {
					continue
				}
				if !s.claimAccountSlot(ctx, sub.TrCd, s.noticeNow()) {
					accounts = append([]Sub{sub}, accounts...)
					continue
				}
			} else if len(others) > 0 {
				sub, others = others[0], others[1:]
				if auctionIndicationTRs[sub.TrCd] {
					if retryAt := s.auctionRetryAt(sub); retryAt.After(time.Now()) {
						if auctionRetryWake.IsZero() || retryAt.Before(auctionRetryWake) {
							auctionRetryWake = retryAt
						}
						continue // Never hold unrelated registrations behind auction backoff.
					}
				}
			} else {
				break // the next account TR waits for the outstanding ACK or its deadline
			}
			if s.isKIS() {
				if _, alreadySent := sent[sub]; !alreadySent && len(sent) >= kisSessionSubscriptionCap {
					return fmt.Errorf("KIS wire capacity exceeded: %d", len(sent)+1)
				}
			}
			if s.handoffs != nil && writerTR(sub.TrCd) && !s.handoffs.claim(s, sub) {
				continue // the old socket wakes this writer after its UNSUB
			}
			stop, err := s.sendRegistration(ctx, conn, generation, writers, sub)
			if errors.Is(err, errRegistrationSuperseded) {
				continue
			}
			if err != nil {
				return err
			}
			if stop {
				return nil
			}
			sent[sub] = struct{}{}
			if s.afterRegistrationWrite != nil {
				s.afterRegistrationWrite(sub) // test barrier between write and noticeSent
			}
			s.noticeSent(sub.TrCd, s.noticeNow())
			reportComplete()
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(s.regInterval):
			}
		}
		reportComplete()
		var retryWake <-chan time.Time
		// F2-18 notice wake (rejection retry, account ACK deadline, diagnostics
		// window) composed with the N13-R6 auction backoff wake.
		wait, retryPending := s.nextNoticeWake(s.noticeNow())
		if !auctionRetryWake.IsZero() {
			auctionWait := time.Until(auctionRetryWake)
			if !retryPending || auctionWait < wait {
				wait, retryPending = auctionWait, true
			}
		}
		if viWait, viPending := s.nextKISVIWake(time.Now()); viPending && (!retryPending || viWait < wait) {
			wait, retryPending = viWait, true
		}
		if probeWait, probePending := s.nextVIProbeWake(); probePending && (!retryPending || probeWait < wait) {
			wait, retryPending = probeWait, true
		}
		if retryPending {
			retryWake = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.registerWake:
		case <-retryWake:
		}
	}
}

var errRegistrationSuperseded = errors.New("registration superseded by demand")

// sendRegistration writes one registration. stop reports a cancelled context.
func (s *Shard) sendRegistration(ctx context.Context, conn *websocket.Conn, generation uint64, writers *writerGeneration, sub Sub) (bool, error) {
	symbols := s.symbolsForRegistration(sub)
	if s.handoffs != nil && writerTR(sub.TrCd) && len(symbols) == 0 {
		s.handoffs.release(s, sub)
		return false, errRegistrationSuperseded
	}
	var receipt WriterReceipt
	if writers != nil && writerTR(sub.TrCd) {
		var err error
		receipt, err = writers.ensureRegistration(s, sub, symbols...)
		if err != nil {
			log.Printf("shard %d authority allocation failed for %s/%q: %v", s.id, sub.TrCd, sub.TrKey, err)
			_ = conn.Close()
			if s.bus != nil && s.bus.observations != nil {
				s.bus.observations.MarkWriterTerminalError()
			}
			return false, &registrationWriteError{Kind: "authority_unavailable", Stage: "authority", Err: err}
		}
	}
	msg := s.registrationMessage(sub)
	if s.indexObservations != nil && sub.TrCd == indexObservationTR {
		s.indexObservations.PrepareRegistration(s.id, generation, sub)
	}
	var refs []observationRef
	if s.bus != nil && s.bus.observations != nil {
		refs = s.bus.observations.PrepareRegistration(s.id, generation, sub, s.mode, symbols)
		if writers != nil && writerTR(sub.TrCd) {
			binding, ok := s.bus.observations.WriterOwnerBinding(refs)
			if !ok {
				s.bus.observations.MarkWriteError(refs, "writer_owner_identity_unavailable")
				return false, &registrationWriteError{Kind: "authority_unavailable", Stage: "authority", Err: fmt.Errorf("writer owner registration identity unavailable")}
			}
			if err := writers.bindRegistration(sub, binding); err != nil {
				s.bus.observations.MarkWriteError(refs, "writer_owner_binding_failed")
				return false, &registrationWriteError{Kind: "authority_unavailable", Stage: "authority", Err: err}
			}
			s.bus.observations.BindSubscriptionOwner(refs, receipt)
		}
		s.bus.observations.MarkWriteStarted(refs)
	}
	if err := s.waitRegistrationTurn(ctx); err != nil {
		return true, nil
	}
	if s.beforeRegistrationWrite != nil {
		s.beforeRegistrationWrite(sub) // test hook: e.g. a long pacer wait on a virtual clock
	}
	raw, _ := json.Marshal(msg)
	if sub.TrCd == usIndexTR && s.hasLSAccountNotices() {
		s.notice.mu.Lock()
		s.notice.futuresSends[usIndexTR] = futuresSend{claimedAt: s.noticeNow(), inFlight: true}
		s.notice.mu.Unlock()
	}
	if s.isKIS() {
		s.prepareKISSafetyRegistration(sub)
	}
	send := func() error { return s.writeText(conn, raw) }
	var writeErr error
	if auctionIndicationTRs[sub.TrCd] {
		writeErr = s.sendAuctionRegistration(ctx, sub, generation, send)
	} else {
		writeErr = send()
	}
	if sub.TrCd == usIndexTR && s.hasLSAccountNotices() {
		s.notice.mu.Lock()
		if marker, ok := s.notice.futuresSends[usIndexTR]; ok {
			marker.inFlight, marker.sentAt = false, s.noticeNow()
			s.notice.futuresSends[usIndexTR] = marker
		}
		s.notice.mu.Unlock()
	}
	if err := writeErr; err != nil {
		if s.indexObservations != nil && sub.TrCd == indexObservationTR {
			s.indexObservations.MarkRegistrationWriteError(sub.TrKey, "websocket_write_error")
		}
		if s.bus != nil && s.bus.observations != nil {
			s.bus.observations.MarkWriteError(refs, "websocket_write_error")
			s.bus.observations.MarkWriterTerminalError()
		}
		return false, &registrationWriteError{Kind: "authority_unavailable", Stage: "websocket_write", Err: err}
	}
	if s.bus != nil && s.bus.observations != nil {
		s.bus.observations.MarkWriteCompleted(refs)
	}
	return false, nil
}

func (s *Shard) receive(ctx context.Context, conn *websocket.Conn, generation uint64) error {
	return s.receiveWithAuthority(ctx, conn, generation, nil)
}

func (s *Shard) receiveWithAuthority(ctx context.Context, conn *websocket.Conn, generation uint64, writers *writerGeneration, probes ...*socketProbe) error {
	reads := s.trackSocketReads(conn, generation, probes...)
	defer reads.restore()
	return s.readLS(ctx, conn, generation, writers, reads)
}

func (s *Shard) readLS(ctx context.Context, conn *websocket.Conn, generation uint64, writers *writerGeneration, reads *socketReadFacts) error {
	lastRead := time.Now()
	for {
		if ctx.Err() != nil {
			return nil
		}
		raw, readAt, err := reads.readMessage(conn)
		if err != nil {
			return err
		}
		now := time.Now()
		gap := now.Sub(lastRead)
		s.observeReadGap(gap)
		if reads.journal != nil {
			reads.journal.readGapMax = max(reads.journal.readGapMax, gap)
		}
		lastRead = now
		if s.noticeClock != nil {
			now = s.noticeClock() // test clock: ACK/retry times share the writer's clock
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var msg struct {
			Header map[string]any `json:"header"`
			Body   map[string]any `json:"body"`
		}
		if dec.Decode(&msg) != nil {
			reads.journal.read(readAt, "")
			s.bookFrames.add("unknown", "unknown", "discard_malformed_json")
			if s.bus != nil && s.bus.observations != nil {
				s.bus.observations.MarkShardDiscard(s.id, generation, now, "malformed_json")
			}
			reads.handled(readAt)
			continue
		}
		tr := toStr(msg.Header["tr_cd"])
		if reads.journal != nil {
			reads.journal.read(readAt, socketJournalTR(tr))
			if rsp := toStr(msg.Header["rsp_cd"]); len(msg.Body) == 0 && strings.TrimSpace(rsp) != "" {
				trType := strings.TrimSpace(toStr(msg.Header["tr_type"]))
				reads.journal.registrationResponse(rsp == registerOK, trType == "2" || trType == "4")
			}
		}
		if err := s.handleFrame(ctx, generation, writers, tr, msg.Header, msg.Body, now); err != nil {
			reads.recordFrameHandling()
			return err
		}
		reads.handled(readAt)
	}
}

// registrationMessage is the provider's subscribe request for one TR × key.
func (s *Shard) registrationMessage(sub Sub) map[string]any {
	if s.isKIS() {
		return s.kisRegistrationMessage(sub)
	}
	return map[string]any{
		"header": map[string]string{"token": s.token, "tr_type": lsRegistrationType(sub.TrCd, true)},
		"body":   map[string]string{"tr_cd": sub.TrCd, "tr_key": sub.TrKey},
	}
}

// handleFrame processes one frame in LS header/body form. KIS frames arrive
// here already translated (kis_ws.go), so ACK activation, writer authority,
// observation and publishing are shared by both providers.
func (s *Shard) handleFrame(ctx context.Context, generation uint64, writers *writerGeneration, trCd string, header, body map[string]any, now time.Time) error {
	if s.handleVIProbe(trCd, header, body, now) {
		return nil // D543 diagnostic probe: journal and log only
	}
	if rsp := strings.TrimSpace(toStr(header["rsp_cd"])); quoteTRs[trCd] && rsp != "" && rsp != registerOK {
		s.bookFrames.add(trCd, s.marketForCode(codeFromFrame(trCd, header, nil)), "registration_rejected")
	}

	if trCd == usIndexTR && s.hasLSAccountNotices() {
		// An explicit rejection is handled below. A named ACK or data frame
		// removes this registration from the existing socket-close breaker.
		if len(body) > 0 || strings.TrimSpace(toStr(header["rsp_cd"])) != "" {
			s.notice.mu.Lock()
			delete(s.notice.futuresSends, usIndexTR)
			s.notice.mu.Unlock()
		}
	}
	if s.hasLSAccountNotices() {
		// Header fields only; the body is never read here (F2-18 diagnostics).
		s.observeNoticeFrame(trCd, header, len(body) > 0, now)
	}
	if !s.isKIS() && strings.TrimSpace(toStr(header["rsp_cd"])) == "IGW00121" {
		if s.hasLSAccountNotices() && strings.TrimSpace(toStr(header["tr_type"])) == "1" {
			// Preserve rejection/ambiguous-ACK diagnostics before ending
			// this socket; an invalid token is not a TR-specific failure.
			s.noticeAccountACK(ctx, header, now)
		}
		return errLSInvalidToken
	}

	if auctionIndicationTRs[trCd] {
		if !s.auction.enabled {
			return nil
		}
		if len(body) == 0 {
			rsp := toStr(header["rsp_cd"])
			s.auctionACK(ctx, generation, trCd, rsp, now)
			if rsp == registerOK {
				s.subscribed.Add(1) // Aggregate socket metric; never symbol confirmation.
			}
		} else {
			s.auctionFrame(ctx, generation, trCd, header, body, now)
		}
		return nil
	}
	// registration ack (no body)
	if len(body) == 0 && s.bus != nil && s.bus.observations != nil {
		for _, ref := range s.bus.observations.MarkSubscriptionResponse(s.id, generation, trCd, strings.TrimSpace(toStr(header["tr_key"])), strings.TrimSpace(toStr(header["rsp_cd"])), now) {
			s.bus.publishSubscriptionTransition(ctx, ref)
		}
	}
	if len(body) == 0 {
		if trCd == usIndexTR && !s.isKIS() {
			rsp := strings.TrimSpace(toStr(header["rsp_cd"]))
			if rsp != "" && rsp != registerOK && lsAccountBreaker.exclude(usIndexTR, now) {
				log.Printf("LS MK2 registration rejected; excluded for this process (rsp_cd=%s)", rsp)
				s.wakeRegistrations()
			}
		}
		if trCd == indexObservationTR && s.indexObservations != nil {
			s.indexObservations.MarkSubscriptionResult(
				generation,
				strings.TrimSpace(toStr(header["tr_key"])),
				strings.TrimSpace(toStr(header["rsp_cd"])),
				strings.TrimSpace(toStr(header["rsp_msg"])),
				now,
			)
		}
		if writerTR(trCd) && toStr(header["rsp_cd"]) == registerOK {
			ackTR := toStr(header["tr_cd"])
			ackKey := toStr(header["tr_key"])
			code := codeFromFrame(ackTR, header, nil)
			if _, carried := s.carriesRegistration(ackTR, ackKey, code); code != "" && carried && s.bus != nil {
				if writers != nil {
					receipt, err := writers.activate(ctx, ackTR, ackKey, code)
					if err != nil {
						return &authorityFailure{fmt.Errorf("writer authority ACK activation %s/%s: %w", ackTR, code, err)}
					}
					if tradeTRs[ackTR] {
						s.bus.MarkCandleCaptureStartAuthorized(ctx, code, now, receipt)
					}
				} else if tradeTRs[ackTR] {
					s.bus.MarkCandleCaptureStart(ctx, code, now)
				}
			}
		}
		if _, _, safety := kisSafetyTR(trCd); safety && s.isKIS() {
			s.handleKISEntryACK(trCd, strings.TrimSpace(toStr(header["tr_key"])), strings.TrimSpace(toStr(header["rsp_cd"])), now)
		}
		if event, ok := subscriptionStatusEvent(header, now); ok {
			_ = s.bus.PublishSubscriptionStatus(ctx, event)
		}
		if s.hasLSAccountNotices() {
			// LS account ACK: tr_type "1", tr_cd null (production 2026-09-26).
			// It is attributed to the one outstanding account registration and
			// never by header tr_cd. Quote ACKs carry tr_type "3".
			switch strings.TrimSpace(toStr(header["tr_type"])) {
			case "1":
				s.noticeAccountACK(ctx, header, now)
			case "2":
				log.Printf("notice account release ACK ignored provider=ls shard=%d rsp_cd=%q", s.id, s.safeNoticeResponse(strings.TrimSpace(toStr(header["rsp_cd"]))))
			}
		} else if kisNoticeTRs[trCd] && s.hasNotices() {
			s.noticeACKResponse(ctx, trCd, strings.TrimSpace(toStr(header["rsp_cd"])), strings.TrimSpace(toStr(header["rsp_msg"])), now)
		}
		switch toStr(header["rsp_cd"]) {
		case registerOK:
			s.subscribed.Add(1)
		case rateLimitRsp:
			log.Printf("shard %d hit rate limit (10003); slow down pacing", s.id)
		}
		return nil
	}

	if _, _, safety := kisSafetyTR(trCd); safety && s.isKIS() {
		return s.handleKISEntryFrame(ctx, trCd, body, now)
	}
	if trCd == indexObservationTR {
		var counted bool
		if s.indexObservations != nil {
			session := SessionState{CalendarState: "Unknown", KrxPhase: KrxClosed, Label: "세션 확인 불가"}
			if s.domesticSession != nil {
				session = s.domesticSession()
			}
			counted = s.indexObservations.RecordFrame(generation, header, body, session, now)
		}
		if s.system && !s.isKIS() && s.bus != nil {
			if snap, ok := normalizeKRIndex(header, body, now); ok {
				if err := s.bus.publishKRIndex(ctx, snap); err != nil {
					s.publishErrs.Add(1)
				} else {
					counted = true
				}
			}
		}
		if counted {
			s.indexticks.Add(1)
		}
		return nil
	}
	if trCd == usIndexTR {
		if s.system && !s.isKIS() {
			if snap, ok := normalizeUSIndex(header, body, now); ok {
				if err := s.bus.publishUSIndex(ctx, snap); err == nil {
					s.indexticks.Add(1)
				} else {
					s.publishErrs.Add(1)
				}
			}
		}
		return nil
	}

	// LS account TRs never reach the market-data branches below. Only stock
	// fill TRs (SC1/AS1) are published; every other account TR — accepted,
	// modified, cancelled, rejected, futures response and futures fills —
	// only confirms its registration and is dropped here (noticeAccountFrame).
	if accountTRs[trCd] && !s.isKIS() {
		if s.hasLSAccountNotices() {
			s.noticeAccountFrame(ctx, trCd, body, now)
		}
		return nil
	}
	if kisNoticeTRs[trCd] {
		if s.hasNotices() {
			s.publishNotice(ctx, trCd, body, now)
		}
		return nil
	}

	// tick frame. The registered tr_key is prefixed/padded for NXT/통합
	// ("U005930   "), but frames carry the plain 6-digit code in body.shcode.
	code := codeFromFrame(trCd, header, body)
	key := toStr(header["tr_key"])
	symbol, carried := s.carriesRegistration(trCd, key, code)
	frameMarket := symbol.Market
	if quoteTRs[trCd] {
		if frameMarket == "" {
			frameMarket = s.marketForCode(codeFromFrame(trCd, header, nil))
			if frameMarket == "" && !isOverseasTR(trCd) {
				frameMarket = fallbackMarket(trCd)
			}
		}
		s.bookFrames.add(trCd, frameMarket, "received")
	}
	if code != "" && writerTR(trCd) && !carried {
		s.releasedFrames.Add(1)
		if s.bus != nil && s.bus.observations != nil {
			s.bus.observations.MarkRegistrationDiscard(s.id, generation, trCd, key, code, now, "released_registration_frame")
		}
		s.bookFrames.add(trCd, frameMarket, "discard_not_carried")
		return nil
	}
	if writerTR(trCd) && code != "" {
		trade := tradeTRs[trCd]
		axis := registrationAxis(trCd, frameMarket)
		mode := axis
		if isOverseasTR(trCd) {
			mode = s.mode // preserve the overseas legacy field
		}
		channel, observationChannel := "orderbook", "quote"
		var snap map[string]string
		if trade {
			channel, observationChannel = "trade", "trade"
			snap = normalizeTrade(code, frameMarket, body, s.tickSession(trCd, body), mode)
		} else {
			if trCd == unifiedQuoteTR {
				// UH1 has one price ladder. Its split quantities are not a
				// native KRX or NXT book.
				book := make(map[string]any, len(body))
				for field, value := range body {
					if !strings.HasPrefix(field, "krx_") && !strings.HasPrefix(field, "nxt_") {
						book[field] = value
					}
				}
				body = book
			}
			snap = normalizeQuoteAt(code, frameMarket, body, mode, now)
		}
		snap["verified_axis"] = axis
		if isKISTR(trCd) {
			snap["source"] = providerKIS
		}
		valid := validObservationPayload(trCd, body, snap)
		if !trade {
			if valid {
				s.bookFrames.add(trCd, frameMarket, "observation_valid")
			} else {
				s.bookFrames.add(trCd, frameMarket, "observation_payload_invalid")
			}
		}
		observe := func() observationRef {
			if s.bus.observations != nil && valid {
				ref := s.bus.observations.MarkValidReceived(s.id, generation, frameMarket, code, trCd, observationChannel, key)
				if s.bus.observations.MarkSubscriptionFrame(ref, body, now) {
					s.bus.publishSubscriptionTransition(ctx, ref)
				}
				return ref
			}
			return observationRef{state: observationOwnerUnknown}
		}
		var publishErr error
		if writers != nil {
			receipt, ok := writers.find(trCd, key, code, true)
			if !ok {
				if _, exists := writers.find(trCd, key, code, false); !exists && s.handoffs != nil {
					s.releasedFrames.Add(1)
					return nil
				}
				// A keyless LS ACK cannot name a receipt. An attributed
				// data frame can activate its exact physical registration.
				var err error
				receipt, err = writers.activate(ctx, trCd, key, code)
				if err != nil {
					return &authorityFailure{fmt.Errorf("writer activation for %s/%s: %w", trCd, code, err)}
				}
				if trade {
					s.bus.MarkCandleCaptureStartAuthorized(ctx, code, now, receipt)
				}
			}
			if trade {
				_, publishErr = s.bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt, observe)
			} else {
				_, publishErr = s.bus.publishOrderbookAuthorized(ctx, snap, receipt, observe)
			}
		} else if trade {
			publishErr = s.bus.publishTickObserved(ctx, snap, observe())
		} else {
			observe()
			publishErr = s.bus.PublishOrderbook(ctx, snap)
		}
		if s.isKIS() && !trade {
			// Publish expected execution only after the writer/release check, so
			// a late frame for a released registration cannot revive its auction.
			// Called independently of publishErr (OS-1: auction never blocks or
			// is blocked by the orderbook write).
			s.handleKISAuctionFrame(ctx, generation, trCd, header, body, now)
		}
		if publishErr != nil {
			s.publishErrs.Add(1)
			if !trade {
				s.bookFrames.add(trCd, frameMarket, "publish_failed")
			}
			if s.bus.observations != nil {
				s.bus.observations.MarkRegistrationDiscard(s.id, generation, trCd, key, code, now, channel+"_publish_failed")
			}
			if writers != nil {
				return &authorityFailure{publishErr}
			}
		} else if trade {
			s.lastTickAt.Store(now.UnixMilli())
			s.ticks.Add(1)
		} else {
			s.obticks.Add(1)
			s.bookFrames.add(trCd, frameMarket, "published")
		}
	} else {
		if quoteTRs[trCd] {
			s.bookFrames.add(trCd, frameMarket, "discard_missing_code")
			if s.bus != nil && s.bus.observations != nil {
				s.bus.observations.MarkShardDiscard(s.id, generation, now, "orderbook_identity_missing")
			}
		} else {
			if s.bus != nil && s.bus.observations != nil {
				s.bus.observations.MarkShardDiscard(s.id, generation, now, "frame_unclassified_or_identity_missing")
			}
			s.bookFrames.add("unknown", "unknown", "discard_unclassified")
		}
		s.unknownFrames.Add(1)
	}
	return nil
}
