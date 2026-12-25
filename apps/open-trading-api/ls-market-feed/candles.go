package main

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/kst"
	"github.com/redis/go-redis/v9"
)

// Realtime 1-minute bar rollup. The feed sees every trade tick, so it can build
// accurate 1m OHLCV bars that consumers (core-engine eval/preview) merge with the
// persistent candle store for a fully up-to-date intraday series — no per-symbol KIS
// chart REST. Higher timeframes (3/5/10/15m) are aggregated from these 1m bars on the
// read side. N9-1 publishes the forming bar at most 5Hz into the same ordered Redis
// list; waiting for the minute boundary was rejected because it made every chart one
// minute late. N9-2 keeps capture completeness separate from finality so a reconnect
// can be repaired from provider t8452/g3203 without claiming that a partial receiver
// capture was complete. Completed/forming bars are pushed to a Redis list:
//
//	md:candle:{shcode}:1m   LIST of JSON {ts,o,h,l,c,v,s}, newest last
//
// `ts` is a **true UTC epoch** (absolute instant), matching the candle_store minute
// basis (kst_naive_to_epoch) so live and stored bars share one timeline.
// N17 attaches the public owner/flush identity and W-N15 adds the actual receive
// observation time to the Redis JSON. Allocator tokens remain private. Readers
// must still reject mixed owner generations. Only observed bars are published.
//
// 2026-07-30 정규화 이전에는 "KST 벽시계를 UTC epoch 로 인코딩" 했다. 국장 단일
// 시장에서는 상대적으로 맞았지만 `now()` 와 비교하면 9시간 어긋났고, 미장
// (ET + DST)을 같은 저장소에 넣으면 규약 자체가 성립하지 않았다.
//
// `s` 는 그 봉이 속한 세션 코드다(국장 regular/nxt_after…, 미장 premarket/regular/…).
// **ts 로부터 도출할 수 없는 유일한 정보**라 저장한다 — 현지 시각은 ts(절대 epoch)에서
// 정확히 계산되므로 저장하면 순수 중복이지만, 조기폐장처럼 시각만으로는 알 수 없는
// 구간이 있어 세션은 쓰기 시점의 피드만 안다. 읽기 측은 `bar.s === want` 한 줄로
// "다른 세션 봉이 섞이면 안 된다"(CLAUDE.md 12)를 강제할 수 있다.
// 1분봉이 세션 경계를 가로지르지 않는 근거: ET 경계 04:00/09:30/16:00/20:00 과 국장
// 경계가 전부 분 단위라 한 봉은 항상 한 세션에 온전히 속한다.
//
// Missing minutes remain absent in Redis. The shared chart projection may draw
// display-only horizontal candles; generated prices never enter official inputs.

const (
	// 봉을 **개수가 아니라 나이**로 자른다.
	//
	// 480개 고정은 LS 제약이 아니라 우리 저장 정책이었고, 국장 720분·미장 약
	// 1,380분(주간거래 포함) 어느 쪽도 못 덮어 아침이 통째로 잘렸다. 2026-08-08 실측:
	//
	//	005930  08-07 11:41~19:58 KST → 08:00~11:40 유실(세션 720분 중 480분만)
	//	AAPL    ET 09:46~17:58       → 프리마켓 04:00~09:45 전부 유실
	//
	// 25h 인 이유: 미장 하루가 ET 04:00 프리 → 20:00 애프터 → 익일 04:00 주간거래
	// 종료로 **약 23시간 연속**이라 24h 는 여유가 0이다. 26h 로 잡으면 국장 키에
	// 전일 18:00~20:00 이 2시간 더 얹혀 "오늘 봉"이라는 계약이 흐려진다.
	// 25h = 미장 23h + 2h 여유이면서 국장 전일 잔재는 1시간으로 줄인다.
	//
	// 개수 상향(예: 국장 780 / 미장 1440)을 고르지 않은 이유: 그 숫자는 **현재
	// 세션 시간표에서 계산한 추정치**라 NXT 연장·미장 주간거래 확대가 생기면 조용히
	// 다시 잘린다(480 이 정확히 그렇게 낡았다). 그리고 "시간표는 한 곳에만 정의한다"
	// 는 규칙에 5번째 하드코딩을 추가하는 셈이 된다. 시간 컷오프는 세션 시간표를
	// 아예 참조하지 않는다.
	candleRetention = 25 * time.Hour

	// 시간 컷오프의 **안전망**. ts 가 오염되면(시계 점프/프레임 파손) 컷오프가 뒤로
	// 튀어 키 하나가 무한 증식할 수 있으므로 절대 상한을 둔다. 25h = 1,500분이라
	// 정상 동작에서는 절대 걸리지 않는다.
	candleMaxBars = 1560

	// 키 자체의 수명. 컷오프보다 **길어야** 한다 — 짧으면 마지막 봉이 나이를 먹기
	// 전에 키가 통째로 죽는다. candleRetention < candleKeyTTL 불변식은 테스트로 고정.
	candleKeyTTL = 26 * time.Hour

	// **미래 ts 허용 여유.** 프레임 시각과 우리 호스트 시계의 정상 오차는 초 단위라
	// 5분이면 정상 봉을 한 개도 버리지 않으면서 "시각이 튄 프레임"만 걸러낸다.
	//
	// 왜 상한이 필요한가(위 candleMaxBars 주석이 말한 위협 모델의 나머지 절반):
	// candleMaxBars 는 컷오프가 **뒤로** 튀어 키가 무한 증식하는 방향만 막는다.
	// 앞으로 튀는 방향은 훨씬 조용하고 훨씬 파괴적이다 — ts 가 미래인 봉 하나가
	// 들어오면 (1) 그 봉 기준 컷오프가 함께 앞으로 튀어 25h 창 밖이 된 정상 봉이
	// 통째로 LTRIM 되고(실측: 400봉 중 340봉 삭제), (2) 꼬리 ts 가 미래로 굳어
	// 이후 진짜 봉이 전부 `stale` 로 거부된다. `stale` 은 Lua 의 정상 반환값이라
	// 에러 로그도 남지 않아, 키가 TTL(26h)로 사라질 때까지 **그 종목만 무음으로
	// 멈춘다**. 그래서 쓰기 전에 막고, 그래도 stale 이 나오면 로그를 남긴다.
	candleFutureSlack = 5 * time.Minute

	// Forming bars update quickly enough for the desk while staying within its 5Hz
	// canvas update budget. This is a persistence throttle, not a tick throttle:
	// every tick still updates the in-memory authoritative OHLCV first.
	formingBarPublishInterval = 200 * time.Millisecond
)

// 메모리 상한 검산 (maxmemory 512MB, allkeys-lru — docker-compose.yml).
//
// 실측 2026-08-08 (mytradingdesk-redis-1):
//
//	md:candle:*:1m   603키 / 총 20,469,590 B (19.52 MiB) — 전부 480봉 캡 도달
//	                 국장 575키 평균 33,824 B(70.5 B/봉), 미장 28키 평균 36,455 B(76.0 B/봉)
//	used_memory      27,525,816 B (26.25 MiB) — 즉 캔들이 전체의 74%
//
// 같은 Redis 에서 동일 페이로드로 측정한 LIST 크기: 480봉 36,128 B, 780봉 65,944 B,
// 1,440봉 115,336 B, 1,560봉 123,568 B (전 구간 quicklist 인코딩 유지).
//
//	25h 창의 실제 적재  국장 575키 × ~780봉  ≈ 32~38 MB
//	                    미장  28키 × ~1,440봉 ≈  3.2 MB
//	                    합계 ≈ 35~41 MB  → 512 MB 의 7~8%
//	하드캡 최악(전 키 1,560봉)  603 × 123,568 B ≈ 74.5 MB → 512 MB 의 14.6%
//	캔들 외 데이터(~7 MB) 포함 최악 ≈ 82 MB → 16%
//
// 참고로 ZSET 전환안은 같은 보관량에 69.8 MiB(1.89배)를 쓰고 skiplist 로 승격된다.
// LIST 를 유지하는 편이 메모리도 적고 소비자 변경도 0이다.
// used_memory_peak 가 116.30 MiB 를 찍은 이력이 있어 여유(headroom)는 정리 문제가
// 아니라 안전 속성이다 — 상한에 닿으면 allkeys-lru 가 md:last/md:session 까지 축출한다.

var kstZone = kst.Location()

// kstTradeDate 는 수신 시각의 KST 달력일("YYYYMMDD")이다. 국장 체결·예상체결
// 페이로드의 date 축으로 쓴다.
func kstTradeDate(t time.Time) string {
	return kst.DateYYYYMMDD(t)
}

func candleKey(shcode string) string { return "md:candle:" + shcode + ":1m" }

// captureSource labels a bar with the provider whose receipt wrote it, so a
// consumer can bind the bar to the matching receipt sink (F1 B).
func captureSource(receipt WriterReceipt) string {
	if receipt.Sink.Provider == providerKIS {
		return "kis_realtime_capture"
	}
	return "ls_realtime_capture"
}

type minuteBar struct {
	Ts   int64   `json:"ts"`
	Open float64 `json:"o"`
	High float64 `json:"h"`
	Low  float64 `json:"l"`
	Cls  float64 `json:"c"`
	Vol  float64 `json:"v"`
	// 세션 코드. 알 수 없으면 **지어내지 않고 생략**한다(omitempty) — 소비자가
	// "세션 미상"과 "마감"을 구분할 수 있어야 한다.
	Sess string `json:"s,omitempty"`
	// CaptureCoverage answers whether this feed continuously listened from the
	// start of this one-minute bucket. It is deliberately not `finality`: a bar can
	// be forming+complete or final+partial.
	CaptureCoverage string `json:"capture_coverage,omitempty"`
	Finality        string `json:"finality,omitempty"`
	Source          string `json:"source,omitempty"`
	// ObservedAt is the writer's actual frame-receipt time. It is deliberately
	// distinct from the provider trade time (`ts`) and from any reader request
	// time. Consumers use it only as the proof horizon for this exact atom.
	ObservedAt    string `json:"observed_at,omitempty"`
	OwnerID       string `json:"owner_id,omitempty"`
	FlushSeq      uint64 `json:"flush_seq,omitempty"`
	Origin        string `json:"origin,omitempty"`
	observation   observationRef
	observedTrade bool
	authority     WriterReceipt
	clockClosed   bool // local publication state; never a source/coverage assertion
}

// 봉 쓰기 판정 결과. Lua 스크립트의 첫 분기와 1:1 대응한다.
const (
	candleWriteAppend = "append"
	candleWriteUpdate = "update"
	candleWriteStale  = "stale"
)

// candleFlushScript 는 append/update/거부 판정 + 시간 트림 + 하드캡 + EXPIRE 를
// **한 왕복**으로 처리한다.
//
// 왜 Go 가 아니라 Lua 인가:
//   - Go 에서 시간 트림을 하려면 리스트를 읽어와야 한다(LRANGE 1,500봉 × 종목수 ×
//     분당). 읽고 쓰는 사이에 다른 flush 가 끼면 잘못 자른다.
//   - 꼬리 ts 로 append/update 를 **서버가 스스로 판정**하므로 Go 쪽에 "직전에 무엇을
//     썼는지" 상태를 둘 필요가 없다(키가 TTL 로 사라져도 LSet 실패 복구 경로가
//     필요 없다).
//
// 이분탐색이 성립하는 근거: 이 리스트는 append-only 이고 ts 가 단조 증가한다
// (Observe 는 분이 넘어갈 때만 직전 봉을 flush 하므로 뒤로 가는 ts 가 없다).
// n=1,560 이면 LINDEX 11회 — 실측 EVALSHA 56µs/회, 종목 600개 × 분당 1회면 10 call/s 로
// Redis CPU 0.1% 미만이다.
//
// **자료구조를 바꾸지 않는다**(LIST 그대로). 그래서 배포 시 기존 키에 WRONGTYPE 이
// 날 수 없고, 마이그레이션도 롤백도 필요 없다. 기존 480봉은 전부 25h 안이라 첫 flush
// 에서 한 봉도 잘리지 않고 그 자리에서 최대 1,440봉까지 자란다. 소비자
// (api-gateway-go BatchCandles 의 LRANGE 0 -1)는 한 줄도 바뀌지 않는다.
var candleFlushScript = redis.NewScript(`
local key     = KEYS[1]
local payload = ARGV[1]
local newTs   = tonumber(ARGV[2])
local cutoff  = tonumber(ARGV[3])
local ttl     = tonumber(ARGV[4])
local maxbars = tonumber(ARGV[5])

-- Optional N17 authority arguments. Legacy/offline fixtures pass only five
-- arguments; production always passes the durable receipt and four keys.
if ARGV[6] then
  local rootType = redis.call('TYPE', KEYS[2]).ok
  local activeType = redis.call('TYPE', KEYS[3]).ok
  local incarnationType = redis.call('TYPE', KEYS[4]).ok
  if rootType ~= 'string' then return {'authority_unavailable', 0, 0, -1, 'root_type', ''} end
  if activeType ~= 'hash' then return {'authority_unavailable', 0, 0, -1, 'active_type', ''} end
  if incarnationType ~= 'string' then return {'authority_unavailable', 0, 0, -1, 'incarnation_type', ''} end
  local current = redis.call('HGET', KEYS[3], ARGV[7]) or ''
  if redis.call('GET', KEYS[2]) ~= ARGV[6] then
    return {'rejected_retired', 0, 0, -1, 'namespace', current}
  end
  if redis.call('GET', KEYS[4]) ~= ARGV[9] then
    return {'rejected_retired', 0, 0, -1, 'incarnation', current}
  end
  if current ~= ARGV[8] then
    return {'rejected_retired', 0, 0, -1, 'token', current}
  end
end

local function tsOf(raw)
  if not raw then return nil end
  return tonumber(string.match(raw, '"ts":(%-?%d+)'))
end

local tailTs = tsOf(redis.call('LINDEX', key, -1))
local mode
if tailTs == newTs then
  -- 같은 분 재기록 → 제자리 갱신. 중복 원소가 생기지 않는다.
  redis.call('LSET', key, -1, payload)
  mode = 'update'
elseif tailTs == nil or newTs > tailTs then
  mode = 'append'
  redis.call('RPUSH', key, payload)
else
  -- 과거 봉. 샤드 재구성 창(main.go startShards)에서 구/신 샤드가 같은 심볼을 잠깐
  -- 동시에 굴릴 때 온다. ZSET 이면 과거에 조용히 끼어들어 히스토리를 다시 쓰지만
  -- LIST 는 거부할 수 있다.
  --
  -- tailTs 를 함께 돌려주는 이유: 이 값이 **미래**면 원인이 "늦게 온 봉"이 아니라
  -- "꼬리가 오염됐다"는 뜻이고, 그 종목은 키 TTL 까지 한 봉도 못 쓴다. Go 쪽이
  -- 그 구분을 로그로 남길 수 있어야 한다.
  return {'stale', redis.call('LLEN', key), 0, tailTs}
end

-- ts < cutoff 인 선두 봉 개수를 이분탐색으로 찾는다(리스트가 ts 오름차순이라 성립).
-- ts 를 못 읽는 파손 엔트리는 "오래된 것"으로 보고 함께 정리한다.
local lo, hi = 0, redis.call('LLEN', key)
while lo < hi do
  local mid = math.floor((lo + hi) / 2)
  local ts = tsOf(redis.call('LINDEX', key, mid))
  if ts == nil or ts < cutoff then lo = mid + 1 else hi = mid end
end
if lo > 0 then redis.call('LTRIM', key, lo, -1) end
redis.call('LTRIM', key, -maxbars, -1)
redis.call('EXPIRE', key, ttl)
return {mode, redis.call('LLEN', key), lo, tailTs or -1}
`)

// candleCutoff 는 보관 창의 하한을 돌려준다. 기준이 time.Now() 가 **아니라 새 봉의
// ts** 인 이유: 피드가 멈췄다 재개해도 과거를 날리지 않고, 판정이 인자에 대해 순수해져
// Redis 없이 테스트할 수 있다.
//
// 다만 **벽시계보다 앞서지는 못하게** 묶는다. ts 가 미래로 오염되면 컷오프가 함께
// 앞으로 튀어 멀쩡한 봉을 통째로 지우기 때문이다. 정상 경로(barTs <= now)에서는
// min 이 항상 barTs 라 종전 동작이 한 봉도 달라지지 않는다 — 즉 이 클램프는
// candleFutureSlack 가드를 통과한 오차(최대 5분)와 직접 Lua 를 부르는 경로에만
// 걸리는 2차 방어선이다.
func candleCutoff(barTs int64, now time.Time) int64 {
	base := barTs
	if n := now.Unix(); n < base {
		base = n
	}
	return base - int64(candleRetention/time.Second)
}

// candleTsAcceptable 은 봉/틱의 ts 가 "존재할 수 있는 시각"인지 본다.
// candleFutureSlack 주석에 그 이유가 있다.
func candleTsAcceptable(ts int64, now time.Time) bool {
	return ts <= now.Add(candleFutureSlack).Unix()
}

// candleFlushResult 는 Lua 반환 {mode, llen, trimmed, tailTs} 를 읽는다. 형태가
// 어긋나면 ok=false 다 — 스크립트를 고치면서 여기를 안 고치면 결과가 조용히 무시되는
// 대신 테스트가 먼저 깨진다.
func candleFlushResult(res []any) (mode string, llen, trimmed, tailTs int64, ok bool) {
	if len(res) != 4 && len(res) != 6 {
		return "", 0, 0, 0, false
	}
	mode, ok = res[0].(string)
	if !ok {
		return "", 0, 0, 0, false
	}
	if len(res) == 6 {
		_, detailOK := res[4].(string)
		_, currentOK := res[5].(string)
		if !detailOK || !currentOK || (mode != string(WriterRejectedRetired) && mode != string(WriterAuthorityUnavailable)) {
			return "", 0, 0, 0, false
		}
	}
	var nums [3]int64
	for i, v := range res[1:4] {
		n, isInt := v.(int64)
		if !isInt {
			return "", 0, 0, 0, false
		}
		nums[i] = n
	}
	return mode, nums[0], nums[1], nums[2], true
}

// candleTrimIndex 는 "리스트 앞에서 몇 개를 버릴지"를 돌려주는 순수 함수다.
// Lua 이분탐색과 **같은 규약**(ts < cutoff 버림, ts >= cutoff 유지)을 Go 에도 두는
// 이유는 Redis 없이 회귀를 고정하기 위해서다. 두 구현이 갈리면 테스트가 먼저 깨진다.
func candleTrimIndex(ts []int64, cutoff int64) int {
	lo, hi := 0, len(ts)
	for lo < hi {
		mid := (lo + hi) / 2
		if ts[mid] < cutoff {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// candleWriteMode 는 꼬리 ts(없으면 nil)와 새 ts 로 append/update/stale 을 판정한다.
// Lua 첫 분기의 Go 거울.
func candleWriteMode(tailTs *int64, newTs int64) string {
	if tailTs == nil {
		return candleWriteAppend
	}
	switch {
	case *tailTs == newTs:
		return candleWriteUpdate
	case newTs > *tailTs:
		return candleWriteAppend
	default:
		return candleWriteStale
	}
}

// MinuteRoller accumulates trade ticks into per-symbol 1m bars and flushes each
// completed bar to Redis when the minute rolls over.
type MinuteRoller struct {
	rdb              *redis.Client
	authority        *WriterAuthority
	mu               sync.Mutex
	closedMinutes    map[string]closedMinute
	boundaries       map[string]minuteBoundary
	cur              map[string]*minuteBar
	captureStartedAt map[string]time.Time
	captureAuthority map[string]WriterReceipt
	lastPublishedAt  map[string]time.Time
	lastPublishedTs  map[string]int64
	// 경고 로그 스로틀. 종전에는 `_, _ = pipe.Exec(ctx)` 로 에러를 통째로 버려서
	// 봉이 **무음으로** 유실될 수 있었다. 그렇다고 종목수×분당으로 로그가 터지면 안
	// 되니 키별 분당 1회로 줄인다.
	//
	// 키를 하나가 아니라 범주별로 나누는 이유: 한 종목의 stale 폭주가 다른 종목의
	// flush 에러를 덮으면 안 된다. 종목별로 나뉘는 키(stale/future-ts)는 구독
	// 유니버스 크기(수백)로 상한이 잡힌다.
	warnMu   sync.Mutex
	lastWarn map[string]time.Time
	// 봉이 버려진 횟수. 경고는 키별 분당 1회로 눌러 놓았기 때문에, 로그만으로는
	// "몇 개나 버려졌는가"를 셀 수 없다. 전종목 구독처럼 유량을 크게 올리는
	// 변경에서는 이 수가 0 인지로만 봉의 무결성을 말할 수 있다.
	legacySelector candleLegacySelector
	drops          atomic.Int64
	observations   *observationStore
	flushMu        sync.Mutex
	flushSeq       map[string]uint64
}

func NewMinuteRoller(rdb *redis.Client) *MinuteRoller {
	return newMinuteRollerWithObservations(rdb, nil)
}

func newMinuteRollerWithObservations(rdb *redis.Client, observations *observationStore) *MinuteRoller {
	r := &MinuteRoller{
		rdb: rdb, cur: make(map[string]*minuteBar), boundaries: make(map[string]minuteBoundary), closedMinutes: make(map[string]closedMinute),
		captureStartedAt: make(map[string]time.Time),
		captureAuthority: make(map[string]WriterReceipt),
		lastPublishedAt:  make(map[string]time.Time),
		lastPublishedTs:  make(map[string]int64),
		lastWarn:         make(map[string]time.Time),
		flushSeq:         make(map[string]uint64),
		observations:     observations,
	}
	if observations != nil {
		observations.MarkCandleDiscardTrackingReady()
	}
	return r
}

func (r *MinuteRoller) captureCoverageLocked(shcode string, bucketTs int64) string {
	return r.captureCoverageWithAuthorityLocked(shcode, bucketTs, WriterReceipt{})
}

func (r *MinuteRoller) captureCoverageWithAuthorityLocked(shcode string, bucketTs int64, receipt WriterReceipt) string {
	stateKey, err := r.rollerStateKey(shcode, receipt)
	if err != nil {
		return "partial"
	}
	started, ok := r.captureStartedAt[stateKey]
	startedAuthority := r.captureAuthority[stateKey]
	ownerMatches := (!receipt.valid() && !startedAuthority.valid()) || receipt.same(startedAuthority)
	if ok && ownerMatches && !started.After(time.Unix(bucketTs, 0)) {
		return "complete"
	}
	return "partial"
}

// MarkCaptureStart records the trade-subscription ACK. The first bucket after a
// cold start/reconnect is partial unless the ACK preceded its minute boundary;
// subsequent buckets become complete automatically.
func (r *MinuteRoller) MarkCaptureStart(ctx context.Context, shcode string, startedAt time.Time) {
	r.markCaptureStart(ctx, shcode, startedAt, WriterReceipt{})
}

func (r *MinuteRoller) MarkCaptureStartAuthorized(ctx context.Context, shcode string, startedAt time.Time, receipt WriterReceipt) {
	r.markCaptureStart(ctx, shcode, startedAt, receipt)
}

func (r *MinuteRoller) markCaptureStart(ctx context.Context, shcode string, startedAt time.Time, receipt WriterReceipt) {
	if r == nil || shcode == "" {
		return
	}
	_ = ctx
	stateKey, err := r.rollerStateKey(shcode, receipt)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.captureStartedAt[stateKey] = startedAt
	r.captureAuthority[stateKey] = receipt
	if current := r.cur[stateKey]; current != nil && current.Finality != "final" && startedAt.After(time.Unix(current.Ts, 0)) {
		current.CaptureCoverage = "partial"
		current.Finality = "forming"
		// Force the first post-ACK tick through the persistence throttle.
		r.lastPublishedAt[stateKey] = time.Time{}
	}
	r.mu.Unlock()
}

// MarkCaptureGap is called as soon as a socket read loop ends. A bar that began
// complete cannot remain complete after an unobserved interval in its bucket.
func (r *MinuteRoller) MarkCaptureGap(ctx context.Context, shcode string, gapAt time.Time) {
	r.markCaptureGap(ctx, shcode, gapAt, WriterReceipt{})
}

func (r *MinuteRoller) MarkCaptureGapAuthorized(ctx context.Context, shcode string, gapAt time.Time, receipt WriterReceipt) {
	r.markCaptureGap(ctx, shcode, gapAt, receipt)
}

// closeOwner runs under the authority transition write lock: accepted ticks
// have drained and no new owner can activate before this final flush retires.
// Only this owner's observed prefix is saved; a disconnect proves no complete
// minute, and an already-replaced owner must never detach its successor's bar.
func (r *MinuteRoller) closeOwner(ctx context.Context, receipt WriterReceipt) {
	if r == nil || !receipt.valid() {
		return
	}
	code := receipt.Sink.Symbol
	stateKey, err := r.rollerStateKey(code, receipt)
	if err != nil {
		return
	}
	r.mu.Lock()
	if receipt.same(r.captureAuthority[stateKey]) {
		delete(r.captureStartedAt, stateKey)
		delete(r.captureAuthority, stateKey)
	}
	var closing *minuteBar
	if current := r.cur[stateKey]; current != nil && receipt.same(current.authority) {
		copy := *current
		if current.Finality != "final" {
			copy.CaptureCoverage, copy.Finality = "partial", "forming"
		}
		closing = &copy
		delete(r.cur, stateKey)
		delete(r.lastPublishedAt, stateKey)
		delete(r.lastPublishedTs, stateKey)
	}
	id := boundaryIdentity(code, receipt)
	failed := r.closedMinutes[id]
	delete(r.closedMinutes, id)
	delete(r.boundaries, id)
	r.mu.Unlock()
	if failed.bar.Ts != 0 && !failed.accepted && (closing == nil || failed.bar.Ts != closing.Ts) {
		r.recordCandleDiscard(failed.bar.observation, receipt, time.Now(), "retired_uncommitted_minute")
	}
	if closing != nil {
		if !r.flush(ctx, code, closing) {
			r.recordCandleDiscard(closing.observation, receipt, time.Now(), "owner_closed_before_persist")
		}
	}
}

func (r *MinuteRoller) markCaptureGap(ctx context.Context, shcode string, gapAt time.Time, receipt WriterReceipt) {
	if r == nil || shcode == "" {
		return
	}
	_ = ctx
	_ = gapAt
	stateKey, err := r.rollerStateKey(shcode, receipt)
	if err != nil {
		return
	}
	r.mu.Lock()
	_, exists := r.captureStartedAt[stateKey]
	startedAuthority := r.captureAuthority[stateKey]
	ownerMatches := (!receipt.valid() && !startedAuthority.valid()) || receipt.same(startedAuthority)
	if exists && ownerMatches {
		delete(r.captureStartedAt, stateKey)
		delete(r.captureAuthority, stateKey)
	}
	if current := r.cur[stateKey]; current != nil && ((!receipt.valid() && !current.authority.valid()) || receipt.same(current.authority)) {
		if current.Finality != "final" {
			current.CaptureCoverage = "partial"
			current.Finality = "forming"
		}
		// Avoid one Redis round-trip per symbol during a mass reconnect. The first
		// post-gap tick is forced through and publishes this partial marker.
		r.lastPublishedAt[stateKey] = time.Time{}
	}
	r.mu.Unlock()
}

// minuteTsKST floors `t` to the KST wall-clock minute and returns its **true UTC
// epoch**. 분 경계는 KST 기준으로 끊고(장 시간이 KST 라서), 값 자체는 절대 시각이다.
// 미장 봉도 같은 함수를 쓴다 — ET 는 :30/:45 오프셋 존이 아니라 분 경계가 KST 와 같은
// 순간이고, 반환값은 어차피 절대 epoch 이므로 값이 정확하다.
func minuteTsKST(t time.Time) int64 {
	k := kst.In(t)
	return time.Date(k.Year(), k.Month(), k.Day(), k.Hour(), k.Minute(), 0, 0, kst.Location()).Unix()
}

// Observe folds one trade tick (price + per-tick volume) into the current 1m bar for
// `shcode`, flushing the previous bar to Redis when a new minute begins.
//
// tickTime 은 **프레임 시각**이어야 한다. 종전에는 호출부가 무조건 time.Now() 를 넘겨
// 봉의 분 버킷이 체결시각이 아니라 수신시각으로 결정됐다 — 평상시엔 1초 오차라 안
// 보이지만 재접속·버스트·지연 프레임에서 어긋나고, 세션 경계 분(09:29↔09:30)에서는
// 세션 자체가 틀린다. 국장 프레임에는 날짜가 없어 여전히 수신 시각을 쓴다(불변).
//
// session 은 이 틱의 세션 코드다. 봉이 처음 열릴 때 찍고, 첫 틱이 세션 미상이었으면
// 뒤따르는 틱이 채운다(빈 값으로 굳지 않게).
func (r *MinuteRoller) Observe(ctx context.Context, shcode string, price, vol float64, tickTime time.Time, session string) {
	r.observeWithOwner(ctx, shcode, price, vol, tickTime, session, observationRef{})
}

func (r *MinuteRoller) observeWithOwner(ctx context.Context, shcode string, price, vol float64, tickTime time.Time, session string, owner observationRef) {
	r.observe(ctx, shcode, price, vol, tickTime, time.Now(), session, owner, WriterReceipt{})
}

func (r *MinuteRoller) observeWithAuthority(ctx context.Context, shcode string, price, vol float64, tickTime time.Time, session string, owner observationRef, receipt WriterReceipt) {
	r.observe(ctx, shcode, price, vol, tickTime, time.Now(), session, owner, receipt)
}

func (r *MinuteRoller) observeWithOwnerAt(ctx context.Context, shcode string, price, vol float64, tickTime, observedAt time.Time, session string, owner observationRef) {
	r.observe(ctx, shcode, price, vol, tickTime, observedAt, session, owner, WriterReceipt{})
}

func (r *MinuteRoller) observeWithAuthorityAt(ctx context.Context, shcode string, price, vol float64, tickTime, observedAt time.Time, session string, owner observationRef, receipt WriterReceipt) {
	r.observe(ctx, shcode, price, vol, tickTime, observedAt, session, owner, receipt)
}

func (r *MinuteRoller) observe(ctx context.Context, shcode string, price, vol float64, tickTime, observedAt time.Time, session string, owner observationRef, receipt WriterReceipt) {
	if r == nil {
		return
	}
	if r.rdb == nil || shcode == "" || price <= 0 {
		r.recordCandleDiscard(owner, receipt, time.Now(), "invalid_candle_input")
		return
	}
	ts := minuteTsKST(tickTime)
	// 프레임 시각이 미래로 튄 틱은 **봉이 되기 전에** 버린다. 받아들이면 진행 중이던
	// 봉이 조기 flush 되고, 그 자리에 미래 ts 봉이 들어앉아 다음 분에 Redis 로
	// 흘러간다(그 뒤 결과는 candleFutureSlack 주석). 시각을 못 믿는 프레임이므로
	// 수신 시각으로 바꿔 달지 않는다 — 잘못된 분 버킷은 세션 라벨까지 틀린다.
	if !candleTsAcceptable(ts, time.Now()) {
		r.recordCandleDiscard(owner, receipt, time.Now(), "future_tick_rejected")
		r.warnf("future-ts:"+shcode, "candle tick dropped (%s): 프레임 시각 %s 가 현재보다 미래다", shcode, tickTime.Format(time.RFC3339))
		return
	}
	stateKey, err := r.rollerStateKey(shcode, receipt)
	if err != nil {
		r.recordCandleDiscard(owner, receipt, time.Now(), "invalid_candle_coordinate")
		return
	}
	r.mu.Lock()
	prev := r.cur[stateKey]
	authorityChanged := prev != nil && ((receipt.valid() && !prev.authority.same(receipt)) || (!receipt.valid() && prev.authority.valid()))
	if prev == nil || prev.Ts != ts || authorityChanged {
		if prev != nil && !prev.clockClosed {
			bar := *prev
			// A later minute observation closes the prior atom. A generation
			// rotation inside the same minute does not prove the minute ended.
			if prev.Ts != ts {
				bar.Finality = "final"
			} else {
				bar.Finality = "forming"
			}
			if !observedAt.IsZero() {
				bar.ObservedAt = observedAt.UTC().Format(time.RFC3339Nano)
			}
			r.mu.Unlock()
			accepted := r.flush(ctx, shcode, &bar)
			r.mu.Lock()
			r.rememberClosedLocked(shcode, bar, accepted)
		}
		current := &minuteBar{
			Ts: ts, Open: price, High: price, Low: price, Cls: price, Vol: vol, Sess: session,
			CaptureCoverage: r.captureCoverageWithAuthorityLocked(shcode, ts, receipt),
			Finality:        "forming",
			Source:          captureSource(receipt),
			Origin:          "observed",
			observation:     owner,
			observedTrade:   true,
			authority:       receipt,
		}
		if !observedAt.IsZero() {
			current.ObservedAt = observedAt.UTC().Format(time.RFC3339Nano)
		}
		r.cur[stateKey] = current
		r.lastPublishedAt[stateKey] = time.Now()
		r.lastPublishedTs[stateKey] = ts
		publish := *current
		r.mu.Unlock()
		r.flush(ctx, shcode, &publish)
		return
	}
	if price > prev.High {
		prev.High = price
	}
	if price < prev.Low {
		prev.Low = price
	}
	prev.Cls = price
	prev.clockClosed = false
	prev.Vol += vol
	prev.observation = mergeObservationOwner(prev.observation, owner)
	prev.observedTrade = true
	if !observedAt.IsZero() {
		prev.ObservedAt = observedAt.UTC().Format(time.RFC3339Nano)
	}
	if prev.Sess == "" {
		prev.Sess = session
	}
	var publish *minuteBar
	now := time.Now()
	// Closed-minute corrections must not wait for another trade/timer.
	// Only still-forming snapshots use the existing publication throttle.
	if prev.Finality == "final" || r.lastPublishedTs[stateKey] != prev.Ts || now.Sub(r.lastPublishedAt[stateKey]) >= formingBarPublishInterval {
		// A late frame can update a closed atom, but cannot reopen it.
		copy := *prev
		publish = &copy
		r.lastPublishedAt[stateKey] = now
		r.lastPublishedTs[stateKey] = prev.Ts
	}
	r.mu.Unlock()
	if publish != nil {
		r.flush(ctx, shcode, publish)
	}
}

func (r *MinuteRoller) flush(ctx context.Context, shcode string, bar *minuteBar) bool {
	now := time.Now()
	// 저장소로 들어가는 **단 하나의 관문**이라 여기서도 막는다. Observe 가 이미
	// 걸러내지만, 이 불변식("키에 미래 ts 봉은 없다")은 호출자가 누구든 성립해야
	// 한다 — 깨지는 순간 그 종목의 봉이 키 TTL 까지 무음으로 멈춘다.
	if !candleTsAcceptable(bar.Ts, now) {
		r.recordCandleDiscard(bar.observation, bar.authority, now, "future_bar_rejected")
		r.warnf("future-ts:"+shcode, "candle bar dropped (%s): ts=%d 가 현재(%d)보다 미래다", shcode, bar.Ts, now.Unix())
		return false
	}
	if bar.authority.valid() {
		r.flushMu.Lock()
		r.flushSeq[bar.authority.OwnerID]++
		bar.FlushSeq = r.flushSeq[bar.authority.OwnerID]
		r.flushMu.Unlock()
		bar.OwnerID = bar.authority.OwnerID
		if bar.Origin == "" {
			switch {
			case strings.Contains(strings.ToLower(bar.Source), "seed"):
				bar.Origin = "seed"
			default:
				// Every rolled bar is a received trade; the feed no longer creates filler bars.
				bar.Origin = "observed"
			}
		}
	}
	payload, err := json.Marshal(bar)
	if err != nil {
		r.recordCandleDiscard(bar.observation, bar.authority, now, "candle_encoding_failed")
		return false
	}
	dataKeys, keyErr := r.candleDataKeys(shcode, bar.authority)
	if keyErr != nil {
		r.recordCandleDiscard(bar.observation, bar.authority, now, "invalid_candle_coordinate")
		return false
	}
	keys := []string{dataKeys[0]}
	args := []any{payload, bar.Ts, candleCutoff(bar.Ts, now), int64(candleKeyTTL / time.Second), candleMaxBars}
	if bar.authority.valid() {
		if r.authority == nil {
			if r.observations != nil {
				r.observations.MarkStoreResult(passiveStoreAuthorityUnavailable)
			}
			return false
		}
		keys = append(keys, writerAuthorityRedisRoot, writerAuthorityRedisActive, writerAuthorityRedisIncarnation)
		args = append(args, bar.authority.Namespace, bar.authority.Sink.key(), bar.authority.Token, r.authority.incarnation)
	}
	res, err := candleFlushScript.Run(ctx, r.rdb, keys, args...).Slice()
	if mode, _, _, _, ok := candleFlushResult(res); err == nil && ok && (mode == candleWriteAppend || mode == candleWriteUpdate) {
		for _, mirror := range dataKeys[1:] {
			mirrorKeys := append([]string(nil), keys...)
			mirrorKeys[0] = mirror
			mirrorResult, mirrorErr := candleFlushScript.Run(ctx, r.rdb, mirrorKeys, args...).Slice()
			mirrorMode, _, _, _, mirrorOK := candleFlushResult(mirrorResult)
			if mirrorErr != nil || !mirrorOK || (mirrorMode != candleWriteAppend && mirrorMode != candleWriteUpdate) {
				r.warnf("legacy-mirror:"+shcode, "candle legacy mirror failed (%s): key=%s mode=%s err=%v", shcode, mirror, mirrorMode, mirrorErr)
				res, err = mirrorResult, mirrorErr
				break
			}
		}
	}
	if err != nil {
		if r.observations != nil {
			r.observations.MarkStoreResult(passiveStoreCommitUnknown)
		}
		if err != redis.Nil {
			r.warnf("flush", "candle flush failed (%s): %v", shcode, err)
		}
		if bar.authority.valid() && r.authority != nil {
			r.authority.RecordFlush(bar.authority, *bar, WriterCommitUnknown)
		}
		return false
	}
	// `stale` 은 Lua 의 **정상 반환값**이라 위 err 검사에 걸리지 않는다. 그대로 두면
	// "이 종목만 봉이 멈췄다"가 로그 한 줄 없이 진행된다 — 실제로 그게 이 경로의
	// 가장 관측하기 어려운 실패였다. 꼬리 ts 를 함께 찍어 "늦게 온 봉"(정상, 샤드
	// 재구성)과 "꼬리가 미래로 오염됨"(사고)을 한눈에 가르게 한다.
	accepted := false
	if mode, _, _, tailTs, ok := candleFlushResult(res); ok {
		if mode == candleWriteAppend || mode == candleWriteUpdate {
			accepted = true
			if bar.authority.valid() && r.authority != nil {
				r.authority.RecordFlush(bar.authority, *bar, WriterAccepted)
			}
			if r.observations != nil {
				if bar.observedTrade && bar.observation.single() {
					r.observations.MarkStoreResult(passiveStoreAccepted)
					r.observations.MarkPersistAccepted(bar.observation)
				} else {
					r.observations.MarkStoreResult(passiveStoreAuthorityUnavailable)
				}
			}
		}
		if mode == candleWriteStale {
			if bar.authority.valid() && r.authority != nil {
				r.authority.RecordFlush(bar.authority, *bar, WriterCommitUnknown)
			}
			if r.observations != nil {
				r.observations.MarkStoreResult(passiveStoreRejectedRetired)
			}
			r.warnf("stale:"+shcode, "candle bar rejected as stale (%s): ts=%d <= tail=%d (tail-now=%ds)",
				shcode, bar.Ts, tailTs, tailTs-now.Unix())
		}
		if mode == string(WriterRejectedRetired) || mode == string(WriterAuthorityUnavailable) {
			if bar.authority.valid() && r.authority != nil {
				r.authority.RecordFlush(bar.authority, *bar, WriterCommitOutcome(mode))
			}
			if r.observations != nil {
				if mode == string(WriterRejectedRetired) {
					r.observations.MarkStoreResult(passiveStoreRejectedRetired)
				} else {
					r.observations.MarkStoreResult(passiveStoreAuthorityUnavailable)
				}
			}
			mismatch, currentToken := "unknown", ""
			if len(res) == 6 {
				mismatch, currentToken = res[4].(string), res[5].(string)
			}
			// Authorized flushes run inside publishTickAuthorized's transition
			// read lock or retire's write lock. Resolve only public owner bindings;
			// neither the rejected nor the current private token reaches the log.
			r.warnf("authority:"+shcode, "candle bar rejected by writer authority (%s): mode=%s sink=%s bucket=%d old_owner=%s current_owner=%s mismatch=%s",
				shcode, mode, bar.authority.Sink.key(), bar.Ts,
				r.authority.ownerGenerationLocked(bar.authority.Token), r.authority.ownerGenerationLocked(currentToken), mismatch)
		} else if mode != candleWriteAppend && mode != candleWriteUpdate && mode != candleWriteStale && r.observations != nil {
			r.observations.MarkStoreResult(passiveStoreCommitUnknown)
		}
	} else {
		if r.observations != nil {
			r.observations.MarkStoreResult(passiveStoreCommitUnknown)
		}
		if bar.authority.valid() && r.authority != nil {
			r.authority.RecordFlush(bar.authority, *bar, WriterCommitUnknown)
		}
	}
	return accepted
}

// warnf 는 같은 키의 경고를 분당 1회만 남긴다.
func (r *MinuteRoller) warnf(key, format string, args ...any) {
	r.warnMu.Lock()
	if r.lastWarn == nil {
		r.lastWarn = make(map[string]time.Time)
	}
	if !r.lastWarn[key].IsZero() && time.Since(r.lastWarn[key]) < time.Minute {
		r.warnMu.Unlock()
		return
	}
	r.lastWarn[key] = time.Now()
	r.warnMu.Unlock()
	log.Printf(format, args...)
}

// atofFeed parses a numeric feed field (tolerant of empty/comma/sign strings).
func atofFeed(s string) float64 {
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}
