package handlers

// F2-1 — 내부 전용 체결통보 SSE: GET /internal/fills/stream?provider=ls|kis
//
// 피드가 주문 키 #1 세션에서 받은 체결통보(LS SC1/AS1, 한투 H0STCNI0/H0GSCNI0)를
// Redis(md:fill:*)로 넘기면 게이트웨이가 이 스트림으로 코어에 중계한다. /api
// 그룹 **밖**에 RegisterN18Internal 과 같은 방식으로 붙고 web-gateway nginx 에는
// /internal location 이 없어 브라우저에서 닿지 않는다(아키텍처 검사
// tests/architecture/fill_stream_contracts.py). 인증은 코어와 공유하는 비밀
// 파일(FILL_STREAM_SECRET_FILE)의 HMAC-SHA256 이다.
//
// 동작 순서(계약 §3.1): SUBSCRIBE 먼저 → recent LIST 마지막 K 건 재생(event:
// notice, 오래된→최신) → 실시간. (session_id, seq) 로 중복 제거. 5초 event: hb,
// status HASH 가 바뀌면 event: status. 이 채널은 유실 가능 채널이며 공백은 코어의
// REST 대사가 메운다 — 여기서 커서·내구 스트림을 만들지 않는다.
//
// 본문(body)에는 계좌번호·HTS ID 가 있다. 통보 원문과 필드값은 로그에 쓰지 않는다.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/hmacauth"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const (
	fillStreamPath          = "/internal/fills/stream"
	fillSignatureHeader     = "X-Fill-Signature"
	fillTimestampHeader     = "X-Fill-Timestamp"
	fillSignatureSkew       = 60 * time.Second
	fillSecretMinBytes      = 32
	fillSecretFileEnv       = "FILL_STREAM_SECRET_FILE"
	fillSecretFileDefault   = "/run/secrets/ls_coordinator_api_gateway"
	fillDedupeCapacity      = 4096
	fillStreamLogPrefix     = "fill-stream:"
	fillStreamNoticeEvent   = "notice"
	fillStreamStatusEvent   = "status"
	fillStreamProviderLS    = "ls"
	fillStreamProviderKIS   = "kis"
	fillStreamUnavailableMs = "fill stream auth unavailable (FILL_STREAM_SECRET_FILE missing or shorter than 32 bytes)"
)

// FillBus 는 핸들러가 Redis 에 요구하는 세 동작이다. 제품은 *marketdata.Client,
// 테스트는 인프로세스 가짜를 넣는다.
type FillBus interface {
	FillSubscribe(ctx context.Context, provider string) (<-chan string, func(), error)
	FillRecent(ctx context.Context, provider string, n int) ([]string, error)
	FillStatus(ctx context.Context, provider string) (map[string]string, error)
}

// FillStreamControl 은 시작 때 한 번 읽은 공유 비밀과 테스트 주입점을 든다.
type FillStreamControl struct {
	key     []byte
	failure string
	// Now 는 서명 시각 검사의 기준 시계(nil 이면 time.Now).
	Now func() time.Time
	// Heartbeat 는 hb 주기(0 이면 sseHeartbeatInterval). 테스트 전용.
	Heartbeat time.Duration
	// Replay 는 재생 건수(0 이면 marketdata.FillReplayCount).
	Replay int
}

// ConfigureFillStream 은 FILL_STREAM_SECRET_FILE(기본 N18 과 같은
// /run/secrets/ls_coordinator_api_gateway) 을 읽는다. 파일이 없거나 32바이트
// 미만이면 스트림은 503 으로 닫힌다 — 게이트웨이 기동 자체는 막지 않는다.
func ConfigureFillStream(d *Deps) {
	path := os.Getenv(fillSecretFileEnv)
	if path == "" {
		path = fillSecretFileDefault
	}
	d.FillStream = NewFillStreamControl(path)
}

// NewFillStreamControl 은 비밀 파일 경로에서 컨트롤을 만든다(테스트 공용).
func NewFillStreamControl(path string) *FillStreamControl {
	c := &FillStreamControl{}
	key, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(key)) < fillSecretMinBytes {
		c.failure = "internal_auth_unavailable"
		return c
	}
	c.key = bytes.TrimSpace(key)
	return c
}

func (c *FillStreamControl) available() bool {
	return c != nil && c.failure == "" && len(c.key) >= fillSecretMinBytes
}

// Readiness 는 /health 류가 붙일 수 있는 상태 요약이다(비밀값 없음).
func (c *FillStreamControl) Readiness() map[string]any {
	if c == nil {
		return map[string]any{"available": false, "reason": "not_configured"}
	}
	return map[string]any{"available": c.available(), "reason": c.failure}
}

func (c *FillStreamControl) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// FillStreamCanonical 은 서명 대상 문자열이다: method, path, 원문 query,
// 타임스탬프(epoch 초, 십진)를 "\n" 으로 잇는다. 코어(Rust)도 같은 규칙으로
// 만든다 — 문서 fill-notice-transport-contract.md §HMAC.
func FillStreamCanonical(method, path, rawQuery, timestamp string) string {
	return strings.Join([]string{method, path, rawQuery, timestamp}, "\n")
}

// FillStreamSign 은 canonical 의 HMAC-SHA256 을 소문자 hex 로 돌려준다.
func FillStreamSign(key []byte, method, path, rawQuery, timestamp string) string {
	return hex.EncodeToString(hmacauth.ComputeMAC(key, []byte(FillStreamCanonical(method, path, rawQuery, timestamp))))
}

// verify 는 X-Fill-Timestamp(±60s)·X-Fill-Signature 를 검사한다. 어느 쪽이
// 빠지거나 틀리면 false — 사유는 호출자에게도 분리해 주지 않는다(403 하나).
func (c *FillStreamControl) verify(ctx *fiber.Ctx) bool {
	if !c.available() {
		return false
	}
	tsRaw := strings.TrimSpace(ctx.Get(fillTimestampHeader))
	sig := strings.TrimSpace(ctx.Get(fillSignatureHeader))
	if tsRaw == "" || sig == "" {
		return false
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return false
	}
	skew := c.now().Sub(time.Unix(ts, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > fillSignatureSkew {
		return false
	}
	want := FillStreamSign(c.key, ctx.Method(), ctx.Path(), string(ctx.Request().URI().QueryString()), tsRaw)
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	wantBytes, _ := hex.DecodeString(want)
	return hmac.Equal(got, wantBytes)
}

// fillStreamFillTRs 는 코어 체결 원장으로 가는 TR 만이다(F2-18). 피드는 LS
// 계좌 TR 16종(SC0~SC4·AS0~AS4·O01/C01/H01·TC1~TC3)을 등록하지만 SC1/AS1 외는
// md:fill:ls 에 게시하지 않는다. 그래도 들어오면 여기서 버린다 — 접수·정정·
// 취소·거부·선물 응답·선물 체결은 주식 체결이 아니다.
var fillStreamFillTRs = map[string]map[string]bool{
	fillStreamProviderLS:  {"SC1": true, "AS1": true},
	fillStreamProviderKIS: {"H0STCNI0": true, "H0GSCNI0": true},
}

func fillStreamProviderOK(p string) bool {
	return p == fillStreamProviderLS || p == fillStreamProviderKIS
}

func (d *Deps) fillBus() FillBus {
	if d.FillBus != nil {
		return d.FillBus
	}
	if d.MarketData != nil {
		return d.MarketData
	}
	return nil
}

// RegisterFillStreamInternal 은 루트 app 에 붙는다 — /api 그룹이 아니다.
func RegisterFillStreamInternal(app *fiber.App, d *Deps) {
	app.Get(fillStreamPath, fillStreamHandler(d))
}

// fillEnvelope 는 통보 JSON 에서 필수 필드와 중복 제거 키만 읽는다.
type fillEnvelope struct {
	Provider  string          `json:"provider"`
	TrCd      string          `json:"tr_cd"`
	RecvTS    json.RawMessage `json:"recv_ts"`
	SessionID string          `json:"session_id"`
	Seq       json.RawMessage `json:"seq"`
	Body      json.RawMessage `json:"body"`
}

func (e fillEnvelope) seq() string {
	return strings.Trim(strings.TrimSpace(string(e.Seq)), `"`)
}

// fillDedupe 는 (session_id, seq) 를 상한 있는 FIFO 로 기억한다. 둘 중 하나라도
// 비면 중복 판정을 하지 않고 흘린다(원장 dedupe 가 최종 방어, F1c).
type fillDedupe struct {
	seen  map[string]struct{}
	order []string
	cap   int
}

func newFillDedupe(capacity int) *fillDedupe {
	return &fillDedupe{seen: map[string]struct{}{}, cap: capacity}
}

// Admit 은 처음 보는 키면 true 를 돌려주고 기억한다.
func (f *fillDedupe) Admit(sessionID, seq string) bool {
	if sessionID == "" || seq == "" {
		return true
	}
	key := sessionID + "\x1f" + seq
	if _, dup := f.seen[key]; dup {
		return false
	}
	f.seen[key] = struct{}{}
	f.order = append(f.order, key)
	if len(f.order) > f.cap {
		oldest := f.order[0]
		f.order = f.order[1:]
		delete(f.seen, oldest)
	}
	return true
}

// fillStatusPayload 는 HASH 전체 + present 다. 키가 없으면(피드 정지·TTL 만료)
// present:false 만 — session_state 가 없으니 코어는 registered 아님 = Closed 로 본다.
func fillStatusPayload(provider string, fields map[string]string, err error) map[string]any {
	out := map[string]any{"provider": provider, "present": len(fields) > 0 && err == nil}
	for k, v := range fields {
		if k == "provider" || k == "present" || k == "error" {
			continue
		}
		out[k] = v
	}
	if err != nil {
		out["error"] = "status_read_failed"
	}
	return out
}

type fillStatusTracker struct {
	last string
}

// changed 는 직렬화 결과(맵 키 정렬)로 변화를 판정한다. 첫 호출은 항상 true.
func (t *fillStatusTracker) changed(payload map[string]any) bool {
	raw, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	if string(raw) == t.last {
		return false
	}
	t.last = string(raw)
	return true
}

// fillStreamHandler — 인증(503/403) → provider(400) → 버스(503) → SSE.
func fillStreamHandler(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		ctl := d.FillStream
		if !ctl.available() {
			return errJSON(c, fiber.StatusServiceUnavailable, fillStreamUnavailableMs)
		}
		if !ctl.verify(c) {
			return errJSON(c, fiber.StatusForbidden, "fill stream signature rejected")
		}
		provider := strings.Clone(strings.TrimSpace(c.Query("provider")))
		if !fillStreamProviderOK(provider) {
			return errJSON(c, fiber.StatusBadRequest, "provider must be ls | kis")
		}
		bus := d.fillBus()
		if bus == nil {
			return redisUnavailable(c)
		}
		replay := ctl.Replay
		if replay <= 0 {
			replay = marketdata.FillReplayCount
		}
		return serveSSEWithHeartbeat(c, ctl.Heartbeat, func(ctx context.Context, s *sseStream) {
			runFillStream(ctx, s, bus, provider, replay)
		})
	}
}

// runFillStream 은 한 접속의 수명이다. 순서가 계약이다: SUBSCRIBE 확인 →
// 재생 → 현재 status → 실시간(+hb 마다 status 재확인).
func runFillStream(ctx context.Context, s *sseStream, bus FillBus, provider string, replay int) {
	live, cleanup, err := bus.FillSubscribe(ctx, provider) // 1) 서버 ACK 까지 확인한다
	if err != nil {
		log.Printf("%s subscribe failed provider=%s", fillStreamLogPrefix, provider)
		return
	}
	defer cleanup()
	log.Printf("%s open provider=%s", fillStreamLogPrefix, provider)
	defer log.Printf("%s close provider=%s", fillStreamLogPrefix, provider)

	dedupe := newFillDedupe(fillDedupeCapacity)
	status := &fillStatusTracker{}
	emitStatus := func() bool {
		fields, err := bus.FillStatus(ctx, provider)
		payload := fillStatusPayload(provider, fields, err)
		if !status.changed(payload) {
			return true
		}
		return s.Emit(fillStreamStatusEvent, payload)
	}
	// 2) recent 재생(오래된→최신). 구독 뒤에 읽으므로 그 사이 통보는 live 버퍼에 남는다.
	recent, err := bus.FillRecent(ctx, provider, replay)
	if err != nil {
		log.Printf("%s replay read failed provider=%s", fillStreamLogPrefix, provider)
		return // 공백을 숨기지 않는다. 코어가 재접속·REST 대사를 수행한다.
	}
	for _, raw := range recent {
		switch forwardFillNotice(s, dedupe, provider, raw, "replay") {
		case fillDisconnected:
			return
		}
	}
	// 3) 현재 세션 상태를 알린다. HASH 가 없으면 present:false.
	if !emitStatus() {
		return
	}

	// 4) 실시간 + 하트비트(hb 틱마다 status 재확인).
	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-live:
			if !ok {
				return
			}
			if forwardFillNotice(s, dedupe, provider, raw, "live") == fillDisconnected {
				return
			}
		case <-s.Heartbeat:
			if !s.Ping() || !emitStatus() {
				return
			}
		}
	}
}

type fillForwardResult int

const (
	fillForwarded fillForwardResult = iota
	fillSkipped
	fillDisconnected
)

// forwardFillNotice 는 통보 1건을 검사·중복 제거·전송한다. JSON 값은
// 그대로 흘리고(RawMessage 직렬화에서 공백만 달라질 수 있음) 로그에는 원문·필드값을 쓰지 않는다.
func forwardFillNotice(s *sseStream, dedupe *fillDedupe, provider, raw, source string) fillForwardResult {
	var env fillEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		log.Printf("%s drop provider=%s source=%s reason=invalid_json", fillStreamLogPrefix, provider, source)
		return fillSkipped
	}
	seq := env.seq()
	if env.Provider != provider || env.TrCd == "" || env.SessionID == "" || seq == "" || len(env.RecvTS) == 0 || len(env.Body) == 0 || string(env.Body) == "null" {
		log.Printf("%s drop provider=%s source=%s reason=invalid_envelope", fillStreamLogPrefix, provider, source)
		return fillSkipped
	}
	if _, err := strconv.ParseUint(seq, 10, 64); err != nil || env.Seq[0] == '"' {
		log.Printf("%s drop provider=%s source=%s reason=invalid_seq", fillStreamLogPrefix, provider, source)
		return fillSkipped
	}
	if !fillStreamFillTRs[provider][env.TrCd] {
		// tr_cd 는 비밀이 아니다(TR 코드). 본문은 로그에 쓰지 않는다.
		log.Printf("%s drop provider=%s source=%s reason=non_fill_tr tr_cd=%q", fillStreamLogPrefix, provider, source, env.TrCd)
		return fillSkipped
	}
	if !dedupe.Admit(env.SessionID, seq) {
		return fillSkipped
	}
	if !s.Emit(fillStreamNoticeEvent, json.RawMessage(raw)) {
		return fillDisconnected
	}
	return fillForwarded
}
