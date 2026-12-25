package main

// F1 B — 한국투자증권(KIS) 실시간 시세를 피드의 두 번째 공급자로 붙인다(사용자 D5).
//
// md:* 의 작성자는 계속 이 피드 하나다. KIS 세션도 LS 세션과 같은 Shard 로 돌고,
// 프레임만 LS 본문 모양(필드 이름)으로 옮겨 적은 뒤 기존 정규화·쓰기 권한·관측 경로를
// 그대로 탄다. 그래서 봉·신선도·영수증 계약이 공급자마다 갈리지 않는다. 출처는
// 영수증 싱크(provider)와 스냅샷 source 필드에 "kis" 로 남는다.
//
// 한도(2026-09-24 확인): 공식 GitHub 예제 클라이언트가 세션당 구독 40건을 넘으면
// 거절한다(examples_llm/kis_auth.py "Subscription's max is 40"). "41건(시세 40 +
// 체결통보 1)"은 비공식 자료뿐이다. 앱키당 세션 수는 공식 원문을 찾지 못해 1로 둔다.
// 세션당 1건은 데스크 호가용으로 비워 둔다(D3) — 그래서 39.
//
// 범위: 국장은 KRX·NXT·통합 네이티브 TR을 사용한다. 미장은 모든 KIS 키가 받는다 — 공식
// 문서상 미국은 주간·정규·프리·애프터 모두 무료 실시간이고 호가는 10호가다(2026-09-24).
// 미장 tr_key 는 주간거래(ET 20:00–04:00)면 R+BAQ/BAY/BAA+종목, 그 밖에는
// D+NAS/NYS/AMS+종목이다. 두 구간은 겹치지 않으므로 한 종목은 칸 1개만 쓰고, 경계에서
// 그 KIS 세션을 다시 연결해 접두를 바꾼다(kisDaytimeFor, Feed.applyKISDaytime).
// 재연결은 기존 세대 교체 경로(영수증 은퇴·재할당)를 그대로 탄다.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/fentanest/mytradingdesk/pkg/svckit/envx"
	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
	"github.com/gorilla/websocket"
)

const (
	providerLS  = "ls"
	providerKIS = "kis"

	// 세션당 41건: 2026-09-24 실측(41번째 SUBSCRIBE SUCCESS, 42번째부터 OPSP0008
	// MAX SUBSCRIBE OVER). 공식 예제 클라이언트의 40 은 클라이언트 쪽 제한이었다.
	// 1칸은 데스크 호가 예약(orderbook_slots.go).
	kisSessionSubscriptionCap    = 41
	kisSessionSubscriptionBudget = kisSessionSubscriptionCap - kisDeskOrderbookSlots
	// Only kis:0 registers two account notices. Its symbol capacity is
	// 41 − 1 desk orderbook − 2 notices = 38.
	kisOrderNoticeSlots  = 2
	kisOrderSymbolBudget = kisSessionSubscriptionBudget - kisOrderNoticeSlots
	kisSessionsPerKey    = 1
	// approval_key 는 24시간 유효하다(공식 예제 reAuth_ws 가 86400초마다 다시 받는다).
	kisApprovalReuse = 23 * time.Hour

	kisKRXTradeTR      = "H0STCNT0"
	kisNXTTradeTR      = "H0NXCNT0"
	kisKRXQuoteTR      = "H0STASP0"
	kisNXTQuoteTR      = "H0NXASP0"
	kisDomesticTradeTR = "H0UNCNT0"
	kisDomesticQuoteTR = "H0UNASP0"
	kisOverseasTradeTR = "HDFSCNT0"
	kisOverseasQuoteTR = "HDFSASP0"

	kisDefaultRESTURL = "https://openapi.koreainvestment.com:9443"
	kisDefaultWSURL   = "ws://ops.koreainvestment.com:21000"
)

// Legacy reports the 40 registration slots before F2's explicit #1 symbol
// display. Both modes reserve two notice registrations when kis:0 is available,
// so the physical #1 symbol capacity stays at 38 in that case.
func kisOrderStatusBudget(mode string) int {
	if mode == "f2" {
		return kisOrderSymbolBudget
	}
	return kisSessionSubscriptionBudget
}

// 컬럼 순서는 공식 예제(examples_llm 의 ccnl_total·asking_price_total·delayed_ccnl)에서
// 옮겼고, 공식 API 전체문서 엑셀(2026-09-24)과 대조했다. 공식 문서의 미장 응답은 맨 앞에
// 실시간종목코드(RSYM)가 한 칸 더 있다 — kisRecord 가 받는다.
var kisDomesticTradeColumns = []string{"MKSC_SHRN_ISCD", "STCK_CNTG_HOUR", "STCK_PRPR", "PRDY_VRSS_SIGN", "PRDY_VRSS", "PRDY_CTRT", "WGHN_AVRG_STCK_PRC", "STCK_OPRC", "STCK_HGPR", "STCK_LWPR", "ASKP1", "BIDP1", "CNTG_VOL", "ACML_VOL", "ACML_TR_PBMN", "SELN_CNTG_CSNU", "SHNU_CNTG_CSNU", "NTBY_CNTG_CSNU", "CTTR", "SELN_CNTG_SMTN", "SHNU_CNTG_SMTN", "CNTG_CLS_CODE", "SHNU_RATE", "PRDY_VOL_VRSS_ACML_VOL_RATE", "OPRC_HOUR", "OPRC_VRSS_PRPR_SIGN", "OPRC_VRSS_PRPR", "HGPR_HOUR", "HGPR_VRSS_PRPR_SIGN", "HGPR_VRSS_PRPR", "LWPR_HOUR", "LWPR_VRSS_PRPR_SIGN", "LWPR_VRSS_PRPR", "BSOP_DATE", "NEW_MKOP_CLS_CODE", "TRHT_YN", "ASKP_RSQN1", "BIDP_RSQN1", "TOTAL_ASKP_RSQN", "TOTAL_BIDP_RSQN", "VOL_TNRT", "PRDY_SMNS_HOUR_ACML_VOL", "PRDY_SMNS_HOUR_ACML_VOL_RATE", "HOUR_CLS_CODE", "MRKT_TRTM_CLS_CODE", "VI_STND_PRC", "MARKET_CLS_CODE"}
var kisDomesticQuoteColumns = []string{"MKSC_SHRN_ISCD", "BSOP_HOUR", "HOUR_CLS_CODE", "ASKP1", "ASKP2", "ASKP3", "ASKP4", "ASKP5", "ASKP6", "ASKP7", "ASKP8", "ASKP9", "ASKP10", "BIDP1", "BIDP2", "BIDP3", "BIDP4", "BIDP5", "BIDP6", "BIDP7", "BIDP8", "BIDP9", "BIDP10", "ASKP_RSQN1", "ASKP_RSQN2", "ASKP_RSQN3", "ASKP_RSQN4", "ASKP_RSQN5", "ASKP_RSQN6", "ASKP_RSQN7", "ASKP_RSQN8", "ASKP_RSQN9", "ASKP_RSQN10", "BIDP_RSQN1", "BIDP_RSQN2", "BIDP_RSQN3", "BIDP_RSQN4", "BIDP_RSQN5", "BIDP_RSQN6", "BIDP_RSQN7", "BIDP_RSQN8", "BIDP_RSQN9", "BIDP_RSQN10", "TOTAL_ASKP_RSQN", "TOTAL_BIDP_RSQN", "OVTM_TOTAL_ASKP_RSQN", "OVTM_TOTAL_BIDP_RSQN", "ANTC_CNPR", "ANTC_CNQN", "ANTC_VOL", "ANTC_CNTG_VRSS", "ANTC_CNTG_VRSS_SIGN", "ANTC_CNTG_PRDY_CTRT", "ACML_VOL", "TOTAL_ASKP_RSQN_ICDC", "TOTAL_BIDP_RSQN_ICDC", "OVTM_TOTAL_ASKP_ICDC", "OVTM_TOTAL_BIDP_ICDC", "STCK_DEAL_CLS_CODE", "KMID_PRC", "KMID_TOTAL_RSQN", "KMID_CLS_CODE", "NMID_PRC", "NMID_TOTAL_RSQN", "NMID_CLS_CODE", "ANTC_EXCH_CLS_CODE"}

// The three quote TRs share fields through STCK_DEAL_CLS_CODE.
func kisNativeQuoteColumns(tail ...string) []string {
	return append(append([]string(nil), kisDomesticQuoteColumns[:59]...), tail...)
}

var kisKRXQuoteColumns = kisNativeQuoteColumns("MID_PRC", "MIDP_TOTAL_RSQN", "MIDP_CLS_CODE", "MARKET_CLS_CODE")
var kisNXTQuoteColumns = kisNativeQuoteColumns("NMID_PRC", "NMID_TOTAL_RSQN", "NMID_CLS_CODE")

var kisOverseasTradeColumns = []string{"SYMB", "ZDIV", "TYMD", "XYMD", "XHMS", "KYMD", "KHMS", "OPEN", "HIGH", "LOW", "LAST", "SIGN", "DIFF", "RATE", "PBID", "PASK", "VBID", "VASK", "EVOL", "TVOL", "TAMT", "BIVL", "ASVL", "STRN", "MTYP"}

// 미장 실시간호가는 공식 문서(API 전체문서 엑셀 「해외주식 실시간호가」, 2026-09-24 받음)의
// 10호가 레이아웃이다. examples_llm 의 16칼럼(1호가)은 아시아 지연호가 모양이다.
var kisOverseasQuoteColumns = []string{"SYMB", "ZDIV", "XYMD", "XHMS", "KYMD", "KHMS", "BVOL", "AVOL", "BDVL", "ADVL", "PBID1", "PASK1", "VBID1", "VASK1", "DBID1", "DASK1", "PBID2", "PASK2", "VBID2", "VASK2", "DBID2", "DASK2", "PBID3", "PASK3", "VBID3", "VASK3", "DBID3", "DASK3", "PBID4", "PASK4", "VBID4", "VASK4", "DBID4", "DASK4", "PBID5", "PASK5", "VBID5", "VASK5", "DBID5", "DASK5", "PBID6", "PASK6", "VBID6", "VASK6", "DBID6", "DASK6", "PBID7", "PASK7", "VBID7", "VASK7", "DBID7", "DASK7", "PBID8", "PASK8", "VBID8", "VASK8", "DBID8", "DASK8", "PBID9", "PASK9", "VBID9", "VASK9", "DBID9", "DASK9", "PBID10", "PASK10", "VBID10", "VASK10", "DBID10", "DASK10"}

func isKISTR(trCd string) bool {
	switch trCd {
	case kisKRXTradeTR, kisNXTTradeTR, kisDomesticTradeTR, kisKRXQuoteTR, kisNXTQuoteTR, kisDomesticQuoteTR, kisOverseasTradeTR, kisOverseasQuoteTR,
		"H0STCNI0", "H0GSCNI0":
		return true
	}
	_, _, safety := kisSafetyTR(trCd)
	return safety
}

func isKISOverseasTR(trCd string) bool {
	return trCd == kisOverseasTradeTR || trCd == kisOverseasQuoteTR
}

// kisKey is one KIS realtime subscription key. App/Sec never leave this
// process: status, logs and the UI see only ID and Name.
type kisKey struct {
	ID              string // WTS uses only kis:0 (the PROD/order key)
	Name            string
	App             string
	Sec             string
	Order           bool // the order key (KIS_PROD_APP), subscribing as #1
	Active          bool
	SharedWithOrder bool
	Error           string
}

const kisOrderKeyID = "kis:0"

// realtimeKeyLabel numbers a provider's keys for the page: the order key is #1
// and retains a display name when supplied by the session planner.
func realtimeKeyLabel(provider string, number int, name string) string {
	label := fmt.Sprintf("한투 #%d", number)
	if provider == providerLS {
		label = fmt.Sprintf("LS #%d", number)
	}
	if name = strings.TrimSpace(name); name != "" {
		label += " · " + name
	}
	return label
}

// loadKISWSKeys uses the single KIS_PROD_APP/SEC pair (passed as KIS_ORDER_*).
// The feed registers execution notices and market data together on kis:0;
// core-engine consumes gateway SSE. A missing half disables the key.
func loadKISWSKeys(orderApp, orderSec string) []kisKey {
	app, sec := strings.TrimSpace(orderApp), strings.TrimSpace(orderSec)
	if app == "" || sec == "" {
		return []kisKey{}
	}
	return []kisKey{{ID: kisOrderKeyID, Name: realtimeKeyLabel(providerKIS, 1, ""),
		App: app, Sec: sec, Order: true, Active: true, SharedWithOrder: true}}
}

// sessionLimit is how many sessions the feed may open on a key. A key equal to
// the order key subscribes too (user decision 9/24): core-engine's KIS
// execution-notice socket opens only while live KIS jobs run, and KIS publishes
// no per-key session limit, so the overlap is reported (shared_with_order), not
// refused.
func (k kisKey) sessionLimit() int {
	if !k.Active {
		return 0
	}
	return kisSessionsPerKey
}

// kisExchange maps a feed market to the KIS three-letter exchange code, for the
// night (D) or the daytime (R) session.
func kisExchange(market string, daytime bool) string {
	night, day := "", ""
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "us-nasdaq":
		night, day = "NAS", "BAQ"
	case "us-nyse":
		night, day = "NYS", "BAY"
	case "us-amex":
		night, day = "AMS", "BAA"
	}
	if daytime {
		return day
	}
	return night
}

// kisTrKey is the KIS tr_key of a symbol: the 6-digit code for 국장; for 미장
// "D"+NAS/NYS/AMS+ticker, or "R"+BAQ/BAY/BAA+ticker during the daytime session.
func kisTrKey(symbol Symbol, daytime bool) string {
	if isOverseasSymbol(symbol) {
		exchange := kisExchange(symbol.Market, daytime)
		if exchange == "" {
			return ""
		}
		prefix := "D"
		if daytime {
			prefix = "R"
		}
		return prefix + exchange + strings.ToUpper(strings.TrimSpace(symbol.Shcode))
	}
	return strings.TrimSpace(symbol.Shcode)
}

// kisDaytimeFor reports whether KIS 미장 keys should use the daytime (R) prefix
// at t: the US daytime session, 20:00–04:00 ET (sessions_us.go).
func kisDaytimeFor(t time.Time) bool {
	if nyLoc == nil {
		return false
	}
	window, ok := usWindows.lookupAt(t)
	return ok && window.Phase == UsSessionDaytime
}

// kisSubscriptionsFor returns the KIS registrations of one symbol: trade, plus
// the orderbook when withQuote (live bot symbols, D6).
func kisSubscriptionsFor(symbol Symbol, withQuote, daytime bool) []Sub {
	key := kisTrKey(symbol, daytime)
	if key == "" {
		return nil
	}
	if isOverseasSymbol(symbol) {
		out := []Sub{{kisOverseasTradeTR, key}}
		if withQuote {
			out = append(out, Sub{kisOverseasQuoteTR, key})
		}
		return out
	}
	out := []Sub{{kisDomesticTradeTR, key}}
	if withQuote {
		out = append(out, Sub{kisDomesticQuoteTR, key})
	}
	return out
}

// kisApprovals issues and caches one approval_key per KIS key.
type kisApprovals struct {
	baseURL string
	client  *http.Client
	mu      sync.Mutex
	cache   map[string]kisApprovalEntry
}

type kisApprovalEntry struct {
	key      string
	issuedAt time.Time
}

func newKISApprovals(baseURL string) *kisApprovals {
	return &kisApprovals{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  &http.Client{Timeout: 15 * time.Second, Transport: netdial.IPv4Transport()},
		cache:   map[string]kisApprovalEntry{},
	}
}

var errKISApproval = errors.New("kis approval unavailable")

type kisApprovalHTTPError struct{ statusCode int }

func (e *kisApprovalHTTPError) Error() string {
	return fmt.Sprintf("%s: http %d", errKISApproval, e.statusCode)
}

func (e *kisApprovalHTTPError) Unwrap() error { return errKISApproval }

// get returns a cached approval_key or issues a new one. Errors never carry
// the response body or credentials.
func (a *kisApprovals) get(ctx context.Context, key kisKey) (string, error) {
	a.mu.Lock()
	if entry, ok := a.cache[key.ID]; ok && time.Since(entry.issuedAt) < kisApprovalReuse {
		a.mu.Unlock()
		return entry.key, nil
	}
	a.mu.Unlock()
	body, _ := json.Marshal(map[string]string{"grant_type": "client_credentials", "appkey": key.App, "secretkey": key.Sec})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/oauth2/Approval", bytes.NewReader(body))
	if err != nil {
		return "", errKISApproval
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: transport", errKISApproval)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return "", &kisApprovalHTTPError{statusCode: resp.StatusCode}
	}
	var out struct {
		ApprovalKey string `json:"approval_key"`
	}
	if json.Unmarshal(raw, &out) != nil || strings.TrimSpace(out.ApprovalKey) == "" {
		return "", fmt.Errorf("%w: malformed response", errKISApproval)
	}
	a.mu.Lock()
	a.cache[key.ID] = kisApprovalEntry{key: out.ApprovalKey, issuedAt: time.Now()}
	a.mu.Unlock()
	return out.ApprovalKey, nil
}

// invalidate drops a cached approval_key after the server refused it.
func (a *kisApprovals) invalidate(keyID string) {
	a.mu.Lock()
	delete(a.cache, keyID)
	a.mu.Unlock()
}

// kisSession is the KIS-only state of a Shard.
type kisSession struct {
	entry          *kisEntryState
	lastReceivedAt atomic.Int64
	key            kisKey
	approvals      *kisApprovals
	approval       string
	mu             sync.RWMutex
	// daytime is the 미장 prefix of the current connection (R when true). It is
	// fixed per connection; the session reconnects when the phase changes.
	daytime bool
	// dropConn closes the current connection so Run reconnects (phase change).
	dropConn  context.CancelFunc
	writeMu   sync.Mutex
	parseErrs int64
	htsID     string
	ciphers   map[string]kisCipherMaterial // reset at each socket generation
	viProbe   *kisVIProbe                  // D543 diagnostic only; nil when unset
}

type kisCipherMaterial struct{ key, iv string }

func (k *kisSession) isDaytime() bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.daytime
}

// NewKISShard builds a KIS realtime session for symbols. quote names the
// symbols that also need the orderbook.
func NewKISShard(id int, cfg Config, key kisKey, approvals *kisApprovals, symbols []Symbol, quote map[string]bool, bus *RedisBus, sessionLabel func() string) *Shard {
	shard := NewShard(id, cfg, "", symbols, bus, sessionLabel, false)
	shard.wsURL = cfg.KISWSURL
	shard.keyID = key.ID
	shard.provider = providerKIS
	shard.kis = &kisSession{key: key, approvals: approvals}
	if key.ID == kisOrderKeyID && key.SharedWithOrder && cfg.KISHTSID != "" {
		shard.kis.htsID = cfg.KISHTSID
		shard.notice = newNoticeSession(providerKIS)
	}
	if key.ID == kisOrderKeyID {
		shard.kis.viProbe = newKISVIProbe(shard, cfg.VIProbeSymbols, cfg.VIProbeReactive, cfg.VIProbeDateKey)
	}
	for id, live := range quote {
		shard.quotes.setLive(id, live)
	}
	return shard
}

func (s *Shard) isKIS() bool { return s.provider == providerKIS && s.kis != nil }

// subscriptionsFor is the one place a session turns a symbol into
// registrations, so registration, authority and reports agree per provider.
func (s *Shard) subscriptionsFor(symbol Symbol) []Sub {
	return s.subscriptionsForQuote(symbol, s.quotes.wants(symbolIdentityKey(symbol)))
}

func (s *Shard) subscriptionsForQuote(symbol Symbol, quote bool) []Sub {
	if s.isKIS() {
		return kisSubscriptionsFor(symbol, quote, s.kis.isDaytime())
	}
	return SubscriptionsFor(symbol, lsKinds(s.kinds, quote), s.mode)
}

// lsKinds drops the orderbook from an LS subscription unless the symbol needs
// it (live bot or open desk) — LS 호가 방식 B, 9/24.
func lsKinds(kinds []string, quote bool) []string {
	if quote {
		return kinds
	}
	out := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		if kind != "quote" {
			out = append(out, kind)
		}
	}
	return out
}

// costFor is the registrations symbol would take on this session, or -1 when
// the session cannot carry it.
func (s *Shard) costFor(symbol Symbol, live bool) int {
	if !s.accepts(symbol) {
		return -1
	}
	if s.isKIS() {
		return len(kisSubscriptionsFor(symbol, live, false))
	}
	return len(SubscriptionsFor(symbol, lsKinds(s.kinds, live), s.mode))
}

// subscriptionBudget is the registrations one session may carry.
func (s *Shard) subscriptionBudget() int {
	if s.isKIS() {
		return kisSessionSubscriptionBudget
	}
	return auctionPlanningBudget(s.auction.enabled)
}

// accepts reports whether this session may carry the symbol at all.
func (s *Shard) accepts(symbol Symbol) bool {
	if !s.isKIS() {
		return true
	}
	if isOverseasSymbol(symbol) {
		return false // UC-1: live demand changes may only put US market data on LS
	}
	return true
}

func (s *Shard) kisRegistrationMessage(sub Sub) map[string]any {
	return s.kisMessage(sub, "1")
}

// kisMessage builds a subscribe ("1") or unsubscribe ("2") request.
func (s *Shard) kisMessage(sub Sub, trType string) map[string]any {
	return map[string]any{
		"header": map[string]string{
			"approval_key": s.kis.approval,
			"custtype":     "P",
			"tr_type":      trType,
			"content-type": "utf-8",
		},
		"body": map[string]any{"input": map[string]string{"tr_id": sub.TrCd, "tr_key": sub.TrKey}},
	}
}

// writeText serializes websocket writes: KIS PINGPONG replies come from the
// reader goroutine while registrations come from the writer goroutine.
func (s *Shard) writeText(conn *websocket.Conn, raw []byte) error {
	if s.kis != nil {
		s.kis.writeMu.Lock()
		defer s.kis.writeMu.Unlock()
	}
	return conn.WriteMessage(websocket.TextMessage, raw)
}

// kisFrame is one decoded KIS message, already in LS header/body form.
type kisFrame struct {
	refused bool
	msgCD   string
	trCd    string
	header  map[string]any
	body    map[string]any
}

// receiveKIS reads KIS messages and hands them to the shared frame handler.
func (s *Shard) receiveKIS(ctx context.Context, conn *websocket.Conn, generation uint64, writers *writerGeneration, probes ...*socketProbe) error {
	reads := s.trackSocketReads(conn, generation, probes...)
	defer reads.restore()
	return s.readKIS(ctx, conn, generation, writers, reads)
}

func (s *Shard) readKIS(ctx context.Context, conn *websocket.Conn, generation uint64, writers *writerGeneration, reads *socketReadFacts) error {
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
		s.kis.lastReceivedAt.Store(now.UnixMilli())
		decoded, err := s.decodeKISMessage(raw)
		if reads.journal != nil {
			tr := socketJournalTR(decoded.tr)
			if decoded.pong {
				tr = decoded.tr
				reads.journal.kisPingPong = readAt
			}
			reads.journal.read(readAt, tr)
			if decoded.released {
				reads.journal.registrationResponse(true, true)
			}
		}
		if err != nil {
			s.kis.parseErrs++
			var recoveryErr error
			parts := strings.SplitN(string(raw), "|", 3)
			if len(parts) >= 2 && (parts[0] == "0" || parts[0] == "1") {
				if s.viProbeOwnsTR(parts[1]) {
					log.Printf("vi-probe undecodable frame tr=%s: %v", parts[1], err)
				} else {
					recoveryErr = s.invalidateKISVI(parts[1], "", "damaged_vi_frame")
				}
			}
			if s.bus != nil && s.bus.observations != nil {
				s.bus.observations.MarkShardDiscard(s.id, generation, now, "kis_decode_failed")
			}
			s.warnOnce("kis-parse", "kis shard %d (%s): dropping undecodable frame: %v", s.id, s.keyID, err)
			reads.handled(readAt)
			if recoveryErr != nil {
				return recoveryErr
			}
			continue
		}
		if decoded.pong {
			if err := s.replyKISPing(conn, raw); err != nil {
				reads.recordFrameHandling()
				return err
			}
			reads.handled(readAt)
			continue
		}
		for _, frame := range decoded.frames {
			if reads.journal != nil {
				if frame.refused {
					reads.journal.refusal(readAt, frame.trCd, frame.msgCD, toStr(frame.header["rsp_msg"]))
				} else if len(frame.body) == 0 && toStr(frame.header["rsp_cd"]) == registerOK {
					reads.journal.registrationResponse(true, false)
				}
			}
			if err := s.handleFrame(ctx, generation, writers, frame.trCd, frame.header, frame.body, now); err != nil {
				reads.recordFrameHandling()
				return err
			}
		}
		reads.handled(readAt)
	}
}

// replyKISPing answers PINGPONG as the official client does (a pong carrying
// the same payload). Larger payloads, which a control frame cannot carry, are
// echoed as text.
func (s *Shard) replyKISPing(conn *websocket.Conn, raw []byte) error {
	if len(raw) <= 125 {
		return conn.WriteControl(websocket.PongMessage, raw, time.Now().Add(socketControlWriteWait))
	}
	return s.writeText(conn, raw)
}

type kisDecodedMessage struct {
	tr       string
	frames   []kisFrame
	pong     bool
	released bool
}

func (s *Shard) decodeKIS(raw []byte) ([]kisFrame, bool, error) {
	message, err := s.decodeKISMessage(raw)
	return message.frames, message.pong, err
}

// decodeKISMessage turns one KIS message into LS-shaped frames. Data frames are
// "flag|tr_id|count|f^f^…"; everything else is JSON (ACK or PINGPONG).
func (s *Shard) decodeKISMessage(raw []byte) (kisDecodedMessage, error) {
	text := string(raw)
	if text == "" {
		return kisDecodedMessage{}, errors.New("empty message")
	}
	if text[0] == '0' || text[0] == '1' {
		parts := strings.SplitN(text, "|", 4)
		if len(parts) != 4 {
			return kisDecodedMessage{}, errors.New("data frame without four parts")
		}
		if parts[0] == "1" {
			if !kisNoticeTRs[parts[1]] {
				return kisDecodedMessage{}, fmt.Errorf("encrypted market-data frame for %s", parts[1])
			}
			material, ok := s.kis.ciphers[parts[1]]
			if !ok {
				return kisDecodedMessage{}, fmt.Errorf("missing cipher material for %s", parts[1])
			}
			plain, err := decryptKISNotice(material, parts[3])
			if err != nil {
				return kisDecodedMessage{}, fmt.Errorf("notice decrypt for %s: %w", parts[1], err)
			}
			parts[3] = plain
		}
		if kisNoticeTRs[parts[1]] {
			frames, err := decodeKISNotice(parts[1], parts[2], parts[3])
			return kisDecodedMessage{tr: parts[1], frames: frames}, err
		}
		frames, err := s.decodeKISData(parts[1], parts[2], parts[3])
		return kisDecodedMessage{tr: parts[1], frames: frames}, err
	}
	var msg struct {
		Header map[string]any `json:"header"`
		Body   map[string]any `json:"body"`
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&msg); err != nil {
		return kisDecodedMessage{}, fmt.Errorf("system message: %w", err)
	}
	trID := strings.TrimSpace(toStr(msg.Header["tr_id"]))
	if trID == "PINGPONG" {
		return kisDecodedMessage{tr: trID, pong: true}, nil
	}
	if !isKISTR(trID) {
		return kisDecodedMessage{}, nil
	}
	trKey := strings.TrimSpace(toStr(msg.Header["tr_key"]))
	rtCd := strings.TrimSpace(toStr(msg.Body["rt_cd"]))
	msgCd := strings.TrimSpace(toStr(msg.Body["msg_cd"]))
	msg1 := strings.TrimSpace(toStr(msg.Body["msg1"]))
	if rtCd == "0" && strings.HasPrefix(strings.ToUpper(msg1), "UNSUB") {
		// Reply to a desk orderbook release (official client: msg1 "UNSUBSCRIBE ...").
		s.subscribed.Add(-1)
		return kisDecodedMessage{tr: trID, released: true}, nil
	}
	rsp := msgCd
	if rtCd == "0" && (trID != kisVITR || msgCd == "OPSP0000") {
		rsp = registerOK
	} else if rsp == "" || (trID == kisVITR && rsp == registerOK) {
		rsp = "kis:" + rtCd
	}
	if rtCd != "0" {
		if kisNoticeTRs[trID] {
			// tr_key is the HTS ID, and broker text may repeat it.
			log.Printf("kis shard %d (%s): notice %s refused: %s", s.id, s.keyID, trID, msgCd)
		} else {
			log.Printf("kis shard %d (%s): %s %q refused: %s %s", s.id, s.keyID, trID, trKey, msgCd, msg1)
		}
		if strings.Contains(strings.ToUpper(msg1), "APPROVAL") {
			s.kis.approvals.invalidate(s.kis.key.ID)
		}
	} else if kisNoticeTRs[trID] {
		output, _ := msg.Body["output"].(map[string]any)
		key, iv := toStr(output["key"]), toStr(output["iv"])
		if len(key) == 32 && len(iv) == aes.BlockSize {
			if s.kis.ciphers == nil {
				s.kis.ciphers = map[string]kisCipherMaterial{}
			}
			s.kis.ciphers[trID] = kisCipherMaterial{key: key, iv: iv}
		} else {
			rsp = "cipher_missing"
		}
	}
	frame := kisFrame{trCd: trID, refused: rtCd != "0", msgCD: msgCd, header: map[string]any{
		"tr_cd": trID, "tr_key": trKey, "rsp_cd": rsp, "rsp_msg": msg1, "rt_cd": rtCd, "msg_cd": msgCd,
	}}
	return kisDecodedMessage{tr: trID, frames: []kisFrame{frame}}, nil
}

// KIS uses the literal 32-byte key and 16-byte IV returned by the notice
// subscription response (core-engine-rust/src/ws.rs decrypt_aes256_cbc_base64).
func decryptKISNotice(material kisCipherMaterial, payload string) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", errors.New("base64 decode failed")
	}
	block, err := aes.NewCipher([]byte(material.key))
	if err != nil || len(material.iv) != aes.BlockSize {
		return "", errors.New("cipher init failed")
	}
	if len(decoded) == 0 || len(decoded)%aes.BlockSize != 0 {
		return "", errors.New("invalid ciphertext length")
	}
	cipher.NewCBCDecrypter(block, []byte(material.iv)).CryptBlocks(decoded, decoded)
	padding := int(decoded[len(decoded)-1])
	if padding < 1 || padding > aes.BlockSize || padding > len(decoded) {
		return "", errors.New("pkcs7 decrypt failed")
	}
	for _, value := range decoded[len(decoded)-padding:] {
		if int(value) != padding {
			return "", errors.New("pkcs7 decrypt failed")
		}
	}
	plain := decoded[:len(decoded)-padding]
	if !utf8.Valid(plain) {
		return "", errors.New("plaintext is not valid utf-8")
	}
	return string(plain), nil
}

var kisDomesticNoticeColumns = []string{
	"CUST_ID", "ACNT_NO", "ODER_NO", "OODER_NO", "SELN_BYOV_CLS", "RCTF_CLS",
	"ODER_KIND", "ODER_COND", "STCK_SHRN_ISCD", "CNTG_QTY", "CNTG_UNPR",
	"STCK_CNTG_HOUR", "RFUS_YN", "CNTG_YN", "ACPT_YN", "BRNC_NO", "ODER_QTY",
	"ACNT_NAME", "ORD_COND_PRC", "ORD_EXG_GB", "POPUP_YN", "FILLER", "CRDT_CLS",
	"CRDT_LOAN_DATE", "CNTG_ISNM40", "ODER_PRC",
}

var kisOverseasNoticeColumns = []string{
	"CUST_ID", "ACNT_NO", "ODER_NO", "OODER_NO", "SELN_BYOV_CLS", "RCTF_CLS",
	"ODER_KIND2", "STCK_SHRN_ISCD", "CNTG_QTY", "CNTG_UNPR", "STCK_CNTG_HOUR",
	"RFUS_YN", "CNTG_YN", "ACPT_YN", "BRNC_NO", "ODER_QTY", "ACNT_NAME",
	"CNTG_ISNM", "ODER_COND", "DEBT_GB", "DEBT_DATE", "START_TM", "END_TM",
	"TM_DIV_TP", "CNTG_UNPR12",
}

// Keep the broker's fields verbatim in body. The raw caret record is retained
// so a later consumer can reparse columns without losing an unknown suffix.
func decodeKISNotice(trID, countText, payload string) ([]kisFrame, error) {
	count, err := strconv.Atoi(strings.TrimSpace(countText))
	if err != nil || count != 1 {
		return nil, errors.New("notice record count must be one")
	}
	columns := kisDomesticNoticeColumns
	if trID == "H0GSCNI0" {
		columns = kisOverseasNoticeColumns
	}
	values := strings.Split(payload, "^")
	body := map[string]any{"raw_body": payload}
	for index, column := range columns {
		if index < len(values) {
			body[column] = values[index]
		} else {
			body[column] = ""
		}
	}
	return []kisFrame{{trCd: trID, header: map[string]any{"tr_cd": trID}, body: body}}, nil
}

func (s *Shard) decodeKISData(trID, countText, payload string) ([]kisFrame, error) {
	if _, _, safety := kisSafetyTR(trID); safety {
		return decodeKISEntryData(trID, countText, payload)
	}
	var columns []string
	switch trID {
	case kisKRXTradeTR, kisNXTTradeTR, kisDomesticTradeTR:
		columns = kisDomesticTradeColumns
	case kisKRXQuoteTR:
		columns = kisKRXQuoteColumns
	case kisNXTQuoteTR:
		columns = kisNXTQuoteColumns
	case kisDomesticQuoteTR:
		columns = kisDomesticQuoteColumns
	case kisOverseasTradeTR:
		columns = kisOverseasTradeColumns
	case kisOverseasQuoteTR:
		columns = kisOverseasQuoteColumns
	default:
		return nil, fmt.Errorf("unexpected tr_id %q", trID)
	}
	count, err := strconv.Atoi(strings.TrimSpace(countText))
	if err != nil || count < 1 {
		return nil, fmt.Errorf("%s: bad record count %q", trID, countText)
	}
	fields := strings.Split(payload, "^")
	if len(fields)%count != 0 {
		return nil, fmt.Errorf("%s: %d fields do not split into %d records", trID, len(fields), count)
	}
	per := len(fields) / count
	frames := make([]kisFrame, 0, count)
	for i := 0; i < count; i++ {
		record, err := kisRecord(trID, fields[i*per:(i+1)*per], columns)
		if err != nil {
			return nil, err
		}
		frame, err := s.kisFrameFromRecord(trID, record)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame)
	}
	return frames, nil
}

// kisRecord names one record's fields. The official examples and the portal
// field list differ by a leading realtime-symbol column (RSYM) for 미장, so one
// extra leading column is accepted only when it looks like that key.
func kisRecord(trID string, values, columns []string) (map[string]string, error) {
	switch extra := len(values) - len(columns); {
	case extra == 0:
	case extra == 1 && isKISOverseasTR(trID) && kisLooksLikeRealtimeSymbol(values[0]):
		values = values[1:]
	default:
		return nil, fmt.Errorf("%s: %d fields, expected %d", trID, len(values), len(columns))
	}
	out := make(map[string]string, len(columns))
	for i, name := range columns {
		out[name] = strings.TrimSpace(values[i])
	}
	return out, nil
}

func kisLooksLikeRealtimeSymbol(v string) bool {
	v = strings.TrimSpace(v)
	return len(v) > 4 && (v[0] == 'D' || v[0] == 'R') && kisExchangeKnown(v[1:4])
}

func kisExchangeKnown(code string) bool {
	switch code {
	case "NAS", "NYS", "AMS", "BAQ", "BAY", "BAA":
		return true
	}
	return false
}

// kisFrameFromRecord maps a KIS record onto the LS body names the normalizers
// and observation checks already read. Only fields with a known LS meaning are
// carried; turnover is left out because its KIS unit has not been measured.
func (s *Shard) kisFrameFromRecord(trID string, r map[string]string) (kisFrame, error) {
	body := map[string]any{}
	set := func(lsName, kisName string) {
		if v := r[kisName]; v != "" {
			body[lsName] = v
		}
	}
	var code string
	switch trID {
	case kisKRXTradeTR, kisNXTTradeTR, kisDomesticTradeTR:
		code = r["MKSC_SHRN_ISCD"]
		body["shcode"] = code
		set("chetime", "STCK_CNTG_HOUR")
		set("price", "STCK_PRPR")
		set("sign", "PRDY_VRSS_SIGN")
		set("change", "PRDY_VRSS")
		set("drate", "PRDY_CTRT")
		set("open", "STCK_OPRC")
		set("high", "STCK_HGPR")
		set("low", "STCK_LWPR")
		set("cvolume", "CNTG_VOL")
		set("volume", "ACML_VOL")
		set("opentime", "OPRC_HOUR")
		set("chdegree", "CTTR")
		body["BSOP_DATE"] = r["BSOP_DATE"]
		body["MARKET_CLS_CODE"] = r["MARKET_CLS_CODE"]
	case kisKRXQuoteTR, kisNXTQuoteTR, kisDomesticQuoteTR:
		code = r["MKSC_SHRN_ISCD"]
		body["shcode"] = code
		set("hotime", "BSOP_HOUR")
		prefix := ""
		if trID == kisDomesticQuoteTR {
			prefix = "unt_"
		}
		for i := 1; i <= 10; i++ {
			n := strconv.Itoa(i)
			set("offerho"+n, "ASKP"+n)
			set("bidho"+n, "BIDP"+n)
			set(prefix+"offerrem"+n, "ASKP_RSQN"+n)
			set(prefix+"bidrem"+n, "BIDP_RSQN"+n)
		}
		set(prefix+"totofferrem", "TOTAL_ASKP_RSQN")
		set(prefix+"totbidrem", "TOTAL_BIDP_RSQN")
		// Expected-execution fields ride on the same quote frame; the auction
		// lifecycle publishes them under their own keys (never the orderbook).
		set("hour_cls_code", "HOUR_CLS_CODE")
		set("yeprice", "ANTC_CNPR")
		set("yevolume", "ANTC_CNQN") // 예상 체결량, NOT the cumulative ANTC_VOL.
		set("jnilchange", "ANTC_CNTG_VRSS")
		set("jnilysign", "ANTC_CNTG_VRSS_SIGN")
		set("jnilydrate", "ANTC_CNTG_PRDY_CTRT")
		set("yofferho0", "ASKP1")
		set("ybidho0", "BIDP1")
		set("yofferrem0", "ASKP_RSQN1")
		set("ybidrem0", "BIDP_RSQN1")
		if trID == kisDomesticQuoteTR {
			switch r["ANTC_EXCH_CLS_CODE"] {
			case "1":
				body["exchname"] = "KRX"
			case "2":
				body["exchname"] = "NXT"
			}
		}
	case kisOverseasTradeTR, kisOverseasQuoteTR:
		symbol, ok := s.kisOverseasSymbol(r["SYMB"])
		if !ok {
			return kisFrame{}, fmt.Errorf("%s: symbol %q is not subscribed on this session", trID, r["SYMB"])
		}
		code = symbol
		body["symbol"] = symbol
		if trID == kisOverseasTradeTR {
			set("ovsdate", "XYMD")
			set("trdtm", "XHMS")
			set("kordate", "KYMD")
			set("kortm", "KHMS")
			set("open", "OPEN")
			set("high", "HIGH")
			set("low", "LOW")
			set("price", "LAST")
			set("sign", "SIGN")
			set("diff", "DIFF")
			set("rate", "RATE")
			set("trdq", "EVOL")
			set("totq", "TVOL")
			set("cpower", "STRN")
		} else {
			set("loctime", "XHMS")
			set("kortime", "KHMS")
			for i := 1; i <= 10; i++ {
				n := strconv.Itoa(i)
				set("offerho"+n, "PASK"+n)
				set("bidho"+n, "PBID"+n)
				set("offerrem"+n, "VASK"+n)
				set("bidrem"+n, "VBID"+n)
			}
			set("totofferrem", "AVOL")
			set("totbidrem", "BVOL")
		}
	}
	if strings.TrimSpace(code) == "" {
		return kisFrame{}, fmt.Errorf("%s: record without a symbol", trID)
	}
	if !isKISOverseasTR(trID) && s.marketForCode(code) == "" {
		// A code this session never registered would fail receipt activation and
		// drop the whole socket; it is dropped as a bad frame instead.
		return kisFrame{}, fmt.Errorf("%s: code %q is not subscribed on this session", trID, code)
	}
	trKey := strings.TrimSpace(code)
	if isKISOverseasTR(trID) {
		for _, symbol := range s.symbolSnapshot() {
			if symbol.Shcode == code && isOverseasSymbol(symbol) {
				trKey = kisTrKey(symbol, s.kis.isDaytime())
				break
			}
		}
	}
	return kisFrame{trCd: trID, header: map[string]any{"tr_cd": trID, "tr_key": trKey}, body: body}, nil
}

// kisOverseasSymbol resolves a record's SYMB (plain ticker or the realtime key
// "DNASAAPL") to a ticker this session subscribed. Unknown symbols are refused.
func (s *Shard) kisOverseasSymbol(raw string) (string, bool) {
	raw = strings.ToUpper(strings.TrimSpace(raw))
	if kisLooksLikeRealtimeSymbol(raw) {
		raw = raw[4:]
	}
	for _, symbol := range s.symbolSnapshot() {
		if isOverseasSymbol(symbol) && strings.ToUpper(symbol.Shcode) == raw {
			return symbol.Shcode, true
		}
	}
	return "", false
}

// kisConfigFromEnv reads the KIS endpoints and keys. The order key pair
// (KIS_ORDER_APP/SEC = KIS_PROD_APP/SEC) is used only for realtime approval —
// never for orders, accounts or REST quotes.
func kisConfigFromEnv() (restURL, wsURL string, keys []kisKey) {
	restURL = envx.Default("KIS_PROD_URL", kisDefaultRESTURL)
	wsURL = envx.Default("KIS_PROD_WS_URL", kisDefaultWSURL)
	keys = loadKISWSKeys(os.Getenv("KIS_ORDER_APP"), os.Getenv("KIS_ORDER_SEC"))
	return restURL, wsURL, keys
}

// warnOnce logs a warning at most once per key for this shard. receive() 는 샤드당
// 단일 goroutine 이라 잠금 없이 안전하다.
func (s *Shard) warnOnce(key, format string, args ...any) {
	if s.warned == nil {
		s.warned = map[string]bool{}
	}
	if s.warned[key] {
		return
	}
	s.warned[key] = true
	log.Printf(format, args...)
}
