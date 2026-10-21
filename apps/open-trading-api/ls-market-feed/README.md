# ls-market-feed

LS증권(이베스트) OpenAPI WebSocket으로 **봇·관심종목이 쓰는 국장·미장 종목의 실시간 시세**를 구독해
**Redis**에 실시간으로 publish하는 producer 컨테이너. watch-bot / markets / api-gateway
등 모든 소비자가 한국투자증권(KIS) 직접 호출 대신 이 Redis 버스에서 시세를 꺼내 쓰도록
하기 위한 단일 실시간 시세 소스.

## 실측 기반 설계 (2026-06-10 라이브 검증)

- 등록 rate 한도 **200건/5초·소켓별**(토큰 공유 아님) → 소켓당 ≥25ms 페이싱.
- 소켓당 구독 개수 **상한 없음**(1소켓이 전종목 4,288 수락), 토큰당 동시소켓 **≥40**.
- 따라서 샤딩은 용량이 아니라 **throughput 분산·장애 격리·콜드스타트 속도**를 위함.
- 미장 체결/호가는 LS 해외 실시간 TR `GSC`/`GSH`와 `81/82 + ticker` 18자리 `tr_key`를 사용한다.
- 상세: [docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md](../../../docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md) §11.

### 세션·구독 예산 (F1, 2026-10-01 LS 제한)

2026-10-01부터 LS 실시간은 **앱키당 세션 3개, 세션당 구독 200건**(TR×종목)으로 줄었다.
그래서 종전의 "전종목을 샤드 수·소켓당 종목 수로 쪼개는" 방식(`LS_FEED_SYMBOLS_PER_SOCKET`·
`LS_FEED_OVERSEAS_SYMBOLS_PER_SOCKET`·`LS_FEED_MAX_SOCKETS`)은 없앴다. 지금은 **수요만** 구독한다.

- 수요 우선순위: 실전 봇 종목 > 관심종목(국장·미장) > 모의 봇 종목. 운영자가 env 에 종목을 고정하지 않는다(2026-10-21). 미장 종목의 거래소는 미장 종목 마스터(core-engine 이 KIS 정적 마스터로 만든 `symbols.json`)가 정하며, 로드된 마스터에 없는 티커는 구독하지 않고 미확인(`demand_unknown_overseas`)으로 센다. 마스터를 못 읽었거나 `LS_FEED_OVERSEAS_UNIVERSE=off` 이면(`us_manifest_loaded=false`) 사용자가 저장한 거래소가 있는 항목만 저장값으로 구독하고 거래소가 빈 항목은 미확인이다.
  실전 봇 종목은 체결+호가로 2칸, 나머지는 체결 1칸이다 — LS·한투 같음(LS 호가 방식 B, 9/24, `orderbook_slots.go`).
- LS 세션당 **195건**을 계획하고 5칸은 데스크에서 연 종목의 호가용으로 남긴다. 한투는 #1 종목 38건(+통보 2·데스크 1), 추가 키 종목 40건(+데스크 1)이다. 넘치는 종목은 보내지 않고 `md:feed:status` 에 넘침으로 보고한다.
- 등록·해제는 모든 LS 세션이 합쳐 초당 80회 이하(LS 공인 IP 단위 초당 100회 제한, 2025-03-17 공지).
- 주문 키(`ls:0`)는 피드 3세션을 쓴다. 시스템 세션에 LS 계좌 TR 16종(SC1·AS1 먼저, 이어 SC0·SC2~SC4·AS0·AS2~AS4·O01·C01·H01·TC1~TC3; `tr_type "1"`·`tr_key ""`)과 투자자 TR을 먼저 등록한다(F2-18). `md:fill:ls`에는 주식 체결 SC1/AS1만 게시하고, 코어는 게이트웨이 SSE로 체결통보를 소비한다. 나머지 계좌 TR(접수·정정·취소·거부·선물 응답·코어 원장이 없는 선물 체결 C01/TC3)은 등록 확인·헤더 진단에만 쓰고 피드에서 버린다.
- LS 계좌등록 ACK 는 `tr_type "1"`·`tr_cd null`(2026-09-26 운영 실측)이라 TR 을 지명하지 않는다. 그래서 계좌등록은 한 번에 하나만 미결로 보내고, `tr_type "1"` ACK 를 그 미결 TR 에 귀속한다. 시세 등록(`tr_type "3"`, ACK 가 tr_cd 를 지명)은 기다리는 동안에도 같은 페이서로 계속 나간다. 미결이 없을 때 온 ACK 는 기록만 하고 귀속하지 않는다. 한 연결에서 계좌 ACK 기한(5초)이 한 번이라도 지나면 늦은 무명 ACK 와 다음 TR 의 ACK 를 구분할 수 없으므로, 재연결 전까지 `tr_type "1"` ACK(성공·거절 모두)를 귀속하지 않고 남은 계좌 TR 은 기다리지 않고 보내 `unconfirmed`(`ack_ambiguous`)로 두며 각자의 첫 데이터 프레임으로만 확인한다. 같은 연결에서 재송신·재시도는 없다. 선물 계좌 TR(O01·C01·H01·TC1~TC3)을 보낸 뒤 10초 안에 확인 전 시스템 소켓이 끊기면 그 TR 은 프로세스 수명 동안 등록에서 뺀다(`unavailable`·`socket_closed`, `breaker_excluded`); 주식 TR 은 제외되지 않는다.
- 한투 주문 키(`kis:0`)는 `KIS_HTS_ID`가 있으면 H0STCNI0/H0GSCNI0을 먼저 등록하며 종목 0개여도 연다. 두 통보가 40칸 계획 예산에 포함되어 이 세션의 종목 배치는 최대 38칸이다.
  WTS는 증권사당 PROD 키 1개를 쓴다. LS 키의 세션 3개는 코디네이터가 발급한 토큰을 공유한다.
- 사용자가 종목을 다른 키로 옮기면 `subscription-assignments.json` 에 고정된다. 빼기·옮기기는 재접속 없이
  한 건씩 해제·등록한다(`releaseRegistrations`, 체결 해제는 영수증 은퇴). 옮길 키의 세션이 아직 없으면 다음 재접속 때.
- **한투 키(`kis_ws.go`)**: PROD 키(`KIS_ORDER_APP/SEC` 별칭)가 `한투 #1`(`kis:0`)이다.
  세션 1개·41칸(9/24 실측)에서 통보 2·호가 1을 예약해 종목 시세 38칸을 쓴다. 코어 수요 파일의 옛 양보 필드는 무시한다.
  LS도 PROD 키 `LS #1` 하나다. LS 키가 다 찬 종목과
  사용자가 한투 키로 옮긴 종목만 받는다. 프레임(`0|TR|건수|f^f`)을 LS 본문 이름으로 옮겨 적어 같은
  정규화·쓰기 권한·관측 경로를 타고, `md:last` 에 `source=kis`, 분봉에 `source=kis_realtime_capture`,
  영수증 싱크에 `provider=kis` 를 남긴다. 국장은 통합(`H0UNCNT0`/`H0UNASP0`), 미장은 모든 키가
  `HDFSCNT0`/`HDFSASP0`(무료 10호가) — 주간거래(ET 20:00–04:00)는 R+BAQ/BAY/BAA, 그 밖에는 D+NAS/NYS/AMS, 경계에서 그 세션만 재접속. 거래대금은 단위를 실측하기 전이라 싣지 않는다.
- 세션 최초 연결 사이에는 `LS_FEED_CONNECT_STAGGER_MS`(기본 300ms) 간격을 둔다
  — 2026-08-18 실측: LS 는 공인 IP 단위로 신규 연결을 제한해, 몰아 열면 수 분간 막힌다.

## 구성 (Go)

처리 속도(틱 정규화·Redis fan-out)와 스택 일관성(`api-gateway`가 Go)을
위해 **Go로 작성**(gorilla/websocket + go-redis). 단일 패키지:

```
config.go      # 환경변수(LS_*, REDIS_URL, LS_FEED_*) → Config
sessions.go    # KR 세션 감지(프리/본장/애프터/시간외/동시호가, KRX+NXT) — 순수, 테스트됨
universe.go    # t8430 로드 + 구독대상 필터(ETF/ETN/스팩 제외, 우선주 포함) + 해외 심볼 파싱 + realtimeKey(N/U/81/82 접두) — 순수, 테스트됨
universe_us.go # 미장 종목 마스터: symbols.json(KIS 마스터) 로드 — 수요 종목의 구독 자격·거래소(exchcd) 판정, 충돌 시 마스터 우선 — 순수, 테스트됨
demand.go      # 수요(봇·관심종목·데스크) → 키·세션별 구독 계획(LS 세션당 195) — 순수, 테스트됨
orderbook_slots.go # 호가 칸(실전 봇·데스크 예약)과 LS IP 등록 속도 제한
demand_feed.go # 계획 기록·키별 현황 보고·종목 키 이동 반영
writer_journal.go # 쓰기 권한 원장 저널(변경 한 줄 추가+fsync, 8 MiB 에서 스냅숏으로 접기, 기동 때 재생) — 테스트됨
kis_ws.go      # 한투 실시간 공급자: 키·approval_key·프레임 해독과 LS 본문 이름 변환(F1 B) — 테스트됨
auth.go        # LS OAuth 토큰 발급
redisbus.go    # Redis 발행 계약 + 틱 정규화(normalizeTrade) — 테스트됨
marketstatus.go# JIF(장운영정보) 시장 단위 TR 정규화 — 사이드카/서킷 코드셋은 env 오버라이드
investor.go    # 투자자 매매추이(BMT/UBT) 시장 단위 TR 카탈로그·정규화·라우팅 — 테스트됨
index_observation.go # IJ_ 001/101/301 측정 전용 틱·결손 기록(전략 입력 아님)
wsmanager.go   # 샤드별 WebSocket(페이싱 등록 + 재연결, goroutine) + 프레임 라우팅
main.go        # 오케스트레이터 + /health + 세션/상태 ticker
*_test.go      # go test (sessions/universe/normalize/investor)
```
> 급등 스크리너(`market-screener`)는 2026-09-23 삭제했다(F1 D1).

## Redis 계약 (소비자가 읽는 것)

`md:` 네임스페이스. **이 계약을 바꾸면 모든 소비자가 영향받음.**

| 키/채널 | 타입 | 내용 |
| --- | --- | --- |
| `md:last:{shcode}` | HASH | 종목 최신 스냅샷. 국내는 `005930`, 미장은 `TSLA`처럼 조회 |
| `md:tick:{shcode}` | Pub/Sub | 종목별 틱 스트림(JSON). 소비자: `SUBSCRIBE md:tick:005930` 또는 `md:tick:TSLA` |
| `md:orderbook:{shcode}` | HASH | 10단계 통합 호가 스냅샷. 필드: `ask_prices/ask_volumes/bid_prices/bid_volumes`(JSON 배열), `total_ask_volume/total_bid_volume`, `hotime`. 해외 호가 가격은 달러 소수점을 보존한다. |
| `md:obtick:{shcode}` | Pub/Sub | 종목별 호가 갱신 스트림(JSON) |
| `md:session` | STRING(JSON) + Pub/Sub | 현재 세션 상태(`detect_session` 결과: krx_phase/nxt_phase/label/flags) |
| `md:investor:{venue}:{market}` | HASH + Pub/Sub | 시장 단위 투자자 매매추이 최신 스냅샷(당일 누적, TTL 26h). 프레임마다 `DEL`→`HSET`으로 **통째 교체**한다(미등장 주체의 잔류 필드 방지). 키와 채널 이름이 같다(`md:market-status` 선례). `venue`=`krx`\|`unified`, `market`=`kospi`\|`kosdaq` |
| `md:investor:{venue}:{market}:series:{YYYYMMDD}` | LIST | 같은 스냅샷의 **거래일별** 분당 1건 시계열(오래된→최신, LTRIM 720, TTL 26h). 엔트리 JSON은 Pub/Sub 페이로드와 동일. `label`("HH:MM")을 만들 수 없는 프레임(빈/비정상 `tjjtime`)은 이 LIST에 넣지 않는다 — 스냅샷 HASH와 Pub/Sub만 갱신 |
| `md:investor:raw` | STRING | 최신 원본 BMT/UBT 프레임 JSON(필드·단위 실측 대조용, TTL 24h) |
| `md:feed:status` | HASH | 피드 헬스(shards, connected_shards, subscribed, ticks, obticks, vicks, invticks, session, unclassified_frames) + 키별 현황 `keys`(JSON)·`demand_*` |
| `md:fill:ls` | Pub/Sub | LS SC1/AS1 통보 JSON(다른 계좌 TR 은 게시하지 않음): `provider,tr_cd,recv_ts,seq,session_id,body`. `body`는 원본 LS 맵이며 계좌 정보가 있으므로 로그에 쓰지 않는다. |
| `md:fill:ls:recent` | LIST | 같은 JSON을 오래된 순서로 최대 1,000건 보관한다. Redis LRU로 유실될 수 있다. |
| `md:fill:status:{provider}` | HASH | `session_state,registered_at,last_notice_at,gap_since,session_id,registrations,last_rsp_cd,last_rsp_msg,last_ack_at,tr_states,account_ack_mode,outstanding_tr,unattributed_acks,non_fill_frames,frame_diag_summary` 및 TR별 `{tr}_state,{tr}_rsp_cd,{tr}_rsp_msg,{tr}_ack_at,{tr}_sent_at,{tr}_frame_confirmed,{tr}_last_frame_at,{tr}_last_ack_header`(헤더 안전 필드만); 20초 TTL, 5초 갱신. 시각은 Unix 밀리초 문자열, `registrations`는 ACK 또는 첫 데이터 프레임으로 확인된 TR의 JSON 배열. 모든 계좌 TR 이 확인되면 `registered`, 일부면 `registered_partial`, 하나도 없이 무응답 TR 이 있으면 `unconfirmed`. 명시 거절된 TR은 `unavailable`(해당 TR 만 백오프 재등록), LS 계좌 ACK 가 5초 동안 없으면 해당 TR은 `unconfirmed`(`ack_timeout`)이고 이후 그 연결의 ACK 귀속은 중단된다(`ack_attribution=ambiguous_after_timeout`, 재시도 예약 취소), 같은 연결에서 재송신하지 않는다(재연결 때만 재등록, 첫 데이터 프레임이 오면 `registered`·`frame_confirmed=1`). TR별 ACK의 응답 코드·비밀값을 가린 메시지·시각과 호환용 최근 ACK 필드를 보존하며 새 소켓에서 초기화한다. |
| `md:fill:kis` / `md:fill:kis:recent` | Pub/Sub / LIST | KIS H0STCNI0/H0GSCNI0 통보. 같은 JSON 외피이며 `body`는 복호화한 원본 컬럼 맵과 `raw_body`이다. LIST는 최대 1,000건. |
| `md:fill:status:kis` | HASH | 위 공통 상태 필드 및 20초 TTL. 둘 다 ACK되고 key/iv가 확보된 뒤에만 `registered`. |

`IJ_` 지수 관측은 위 Redis 시세 계약과 분리된다. 기존 국내 system shard에 `001`(KOSPI),
`101`(KOSPI200), `301`(KOSDAQ) 등록 세 건만 추가하고 새 소켓은 만들지 않는다. 틱과 결손은
`LS_FEED_INDEX_OBSERVATION_DIR`의 `ticks-v1.jsonl`·`gaps-v1.jsonl`에 기록한다. 원시 파일 상한이나
저널 큐 포화로 잃은 범위·원인·건수는 `loss-summary-v1.json`에 별도로 원자 교체해 재시작 뒤에도
보존한다. 상한 압축은 요약을 먼저 확정한 뒤 원시 기록을 줄이며, 중간 종료는 pending 압축을
재시작 때 한 번만 마무리한다. 유실 상태의 `dirty → 확정`은 worker 하나만 소유하고 25ms 재시도
주기로 저장 회복을 스스로 확인한다. 수신과 조회는 저장 락을 획득하지 않으며 조회는 worker가
원자 포인터로 교체한 불변 snapshot만 읽는다. 회계 큐까지 포화되면 지수별 고정 크기 요약이
건수·시간 범위·시작/끝 출처를 한 단위로 공개한다. 카운터 갱신 자체는 현재 `AllocsPerRun=0`이지만
끝 시각 포인터 생성을 포함한 포화 enqueue 전체 경로는 `1 allocation/run`이므로 무할당 경로라고
표현하지 않는다. `classification`은 `index`이며
종목 코드나 `trade`로 변환하지 않는다. `/health/live?observations=1&market=index&codes=…`
는 schema 2 측정 레코드만 반환한다. 이 경로는 임계값과 `verified` 판정을 만들지 않으며 전략·봉·주문 입력이 아니다.

임의 프로세스 종료에서 아직 디스크에 도달하지 않은 메모리 값을 정확히 보존한다고 약속하지
않는다. 최댓값은 journal queue 4,096건 + writer 소유 1건, loss queue 256건 + worker 소유 1건,
그리고 지수별 고정 요약 3개(각 `uint64` 최대 18,446,744,073,709,551,615건)다. 비정상 종료 뒤에는
`process-boundary-v1.json`의 이전 프로세스 시작부터 재시작까지를 `unconfirmed_process_memory` 결손으로
보수적으로 공개한다. 즉 “유실 없음”이 아니라 “그 구간은 정확히 알 수 없음”이다. 이 경계는 정상
운영 중 저장 회복 뒤 worker의 재시도를 면제하지 않는다.

위 큐 상한은 **아직 처리되지 않은 사건 수**의 경계다. 저장이 실패해 유실 상태가 `dirty`로 남아 있는
동안 worker가 메모리에 합산해 두는 유실 요약은 이 큐 상한과 별개다. 그 요약은 지수 코드×사유 조합마다
한 항목으로 병합되므로 **항목 수는 고정**이지만, 항목의 건수는 저장이 회복될 때까지 계속 늘어나며
큐 상한(4,096·256)으로 제한되지 않는다. 그동안의 합산값은 디스크에 확정되지 않은 값이며 그 구간에서
비정상 종료하면 역시 `unconfirmed_process_memory` 결손으로 공개된다. 큐 상한을 “저장 실패 중 잃을 수
있는 최대 건수”로 읽지 않는다. 검증 범위는 동일 cap·단일 writer·정상
원시 JSONL·프로세스 종료이며 호스트 전원 장애, 외부 파일 수정, cap 변경, 복수 프로세스 writer는
범위 밖이다.

스냅샷 필드(정규화): `shcode, market, kind, session, recv_ts, price, sign, change, change_pct,
trade_volume, acc_volume, turnover, open, high, low, trade_time`.
(체결 본문 필드명 = `redisbus.go` `tradeFieldAliases`. 2026-06-11 09:04/09:19 **장중 라이브 검증
완료** — 삼성전자 등 실틱이 이 필드맵으로 정상 정규화됨.)

### 투자자 매매추이(BMT/UBT/NBT) — 시스템 세션에 실림(F1 A1, 종전 전용 샤드)

시장 단위 TR 이라 종목 칸과 별개로 **시스템 세션**(JIF·UVI 와 같은 세션)에 등록 6건만 더한다.
종전에는 전용 소켓 1개를 따로 띄웠지만, LS 앱키당 세션 3 에서 코어 체결통보 1개를 빼면 피드 몫이 2라
그 한 세션을 종목에 돌린다(F1 A1). 프레임 처리(`handleInvestorFrame`)는 그대로다.

- 기본 등록 TR/키(**확정 6종**): `BMT 001`(krx:kospi) · `BMT 301`(krx:kosdaq) ·
  `UBT U001`(unified:kospi) · `UBT U301`(unified:kosdaq) · `NBT N001`(nxt:kospi) ·
  `NBT N301`(nxt:kosdaq). 등록 6건은 전용 소켓 1개의 등록 6회라 LS 등록 예산(200건/5초)과
  무관하다. 카탈로그에는 `BMT 101`(krx:kospi200)도 확정으로 들어있지만 데스크 소비층 밖이라
  기본 타깃에서는 뺀다(확정 == 기본 활성이 아니다).
- **2026-08-03 정규장 실측 승격**: `UBT U301` · `NBT N001` · `NBT N301` 은 tr_key 가 스펙 열거가
  아니라 접두 규약(`U/N + 업종코드`)과 업종코드 열거(`001` 코스피 / `301` 코스닥)의 **합성값**이라
  미검증 후보였고, 아래 관측으로 확정됐다(도구 `scripts/ls-investor-trkey-verify.py`,
  등록/해제만·주문 없음).
  - **프레임 관측(09:03:25~09:11 KST, 8분)**: `BMT 001` 16프레임 / `UBT U301` 16 / `NBT N001` 16 /
    `NBT N301` 16 / `NBT N003` 16. **대조군 `BMT 001` 이 같은 시각 살아 있어 대조가 성립한다**
    (프리마켓 관측의 한계였던 "대조군 침묵" 해소). 전 키가 `ex_upcode` 로 등록 키를 그대로
    에코했고 제로섬 잔차 0~1(반올림), 주체코드 12종 정상.
    **`NBT N003` 은 프레임이 정상인데도 카탈로그 미등재다** — 업종코드 `003` 이 업종코드 열거표
    (`001` 코스피 / `101` KP200 / `301` 코스닥)에 없어 **대상 업종 자체가 불명**이기 때문이다
    (대조 문서 §12.5 "남은 미확정").
  - **통합 합산 검증**: 코스닥 3축(`U301`/`BMT 301`/`N301`)을 동시 등록해 같은
    `tjjtime=09133001` 프레임을 대조하면 **12개 주체 전부에서 `U301 == BMT 301 + N301`** 이
    정확히 일치하고 `U301 == N301` 은 거짓이다(개인 820+646=1466 / 외인계 -311+-600=-911 /
    기관계 -516+-37=-553). 즉 통합 키는 NXT 값만 싣는 가짜 통합이 아니라 **진짜 합산
    스트림**이다. 프리마켓에서 `U301 == N301` 이었던 것은 그 시간대 KRX 기여분이 0 이었기
    때문으로 해석이 확정됐다(규칙 12 저촉 없음).
- **다음 후보 검증 절차(메커니즘 유지)**: 새 업종코드/새 거래소 접두를 올릴 때는 카탈로그에
  `Unverified: true` 로 등재하고 `defaultInvestorTargets` 는 건드리지 않은 채
  `LS_FEED_INVESTOR_TARGETS` 로만 켠다(빌드 불필요). 선택되면 기동 로그에
  `investor target 미검증 — 장중 프레임 확인 필요 […]` 가 1회 찍힌다.
  **등록 ack 로는 검증할 수 없다** — 2026-08-03 실계정 실측에서 없는 업종코드·접두 오류·빈 키까지
  전부 `rsp_cd=00000` 이었다. 검증은 **장중 프레임 관측**뿐이고, 정규장 10분 안에 프레임이 없으면
  "조용한 빈 스트림"으로 보고 되돌린다. 통과 시 카탈로그 `Unverified` 제거 + 기본값 편입 +
  게이트웨이 허용목록 이동을 함께 한다.
- 프레임은 **당일 누적 스냅샷**(구간 델타 아님)이라 재연결 갭에 데이터 손실이 없다.
- **2026-08-31 U3 원프레임 관측 종결**: 운영 피드의 `md:investor:raw-stream`만 09:05~09:20 KST에
  읽어 BMT/NBT/UBT 코스피·코스닥 여섯 target에서 각 30건, 총 180프레임을 확인했다. 외부 REST와
  추가 LS 구독은 0건이었다. `tjjtime` 뒤 2자리는 전건 `01`이었으나 같은 target·같은 HHMMSS의
  복수 프레임이 없어 단위는 여전히 증명되지 않았다. 따라서 앞 6자리 HHMMSS만 소비하고 뒤 2자리는
  원문에만 보존한다. artifact는 `data/diagnostics/operations/ls-investor-u3-observation.json`이다.
- 거래일 경계: 프레임에는 날짜가 없다(`tjjtime`=HHMMSS+2). 그래서 정규화 페이로드에
  `date`(KST `YYYYMMDD`)를 싣고 시계열 키를 거래일로 끊는다. TTL 26h 는 경계가 아니다 —
  프레임마다 `Expire` 를 다시 걸어서 마지막 쓰기가 15:40 이면 만료는 익일 17:40 이고,
  09:00 개장 시점에 전일 키가 그대로 살아 있다(`LTRIM 720`도 하루치 ~460건을 못 밀어낸다).
  게이트웨이는 당일 키만 읽고 스냅샷 `date` 가 오늘이 아니면 `present:false` 로 내린다.
- 주체 매핑은 슬롯 인덱스가 아니라 `tjjcodeN` **값**으로 한다(props 슬롯 라벨에 오기가 있다).
- 단위: 2026-09-02 장중 3-leg 실측에서 BMT/NBT/UBT 원문 금액이 조회형 t1602의 **백만원**과
  허용오차 1 이내로 일치했다. 따라서 `LS_FEED_INVESTOR_VALUE_SCALE` 기본은 1이고 수량도
  `LS_FEED_INVESTOR_VOLUME_SCALE` 기본 1로 보존한다. 배율·단위는 페이로드에 계속 실어 legacy
  entry 복원과 오적용 진단이 가능하며, `md:investor:raw` 및
  `testdata/investor_value_scale_3leg_20260902.json`으로 대조한다.
- 환경변수: `LS_FEED_INVESTOR`(기본 true) / `LS_FEED_INVESTOR_TARGETS` /
  `LS_FEED_INVESTOR_VALUE_SCALE` / `LS_FEED_INVESTOR_VOLUME_SCALE`.
  심볼 단위 kinds 축(`LS_FEED_SUBSCRIBE`)과는 **별개 축**이다 — 섞으면 `.env` 명시가
  compose 기본값을 무력화하는 기존 함정이 재발한다.

### KIS → Redis 전환 가이드 (소비자 측)

기존 `api-gateway-go`가 KIS batch quote(`FHKST11300006`)로 받던 현재가/호가를:
1. `md:last:{code}` HGETALL로 최신 스냅샷 조회로 대체(폴링 → push 캐시).
2. 실시간 스트림이 필요하면 `md:tick:{code}` 구독.
3. 세션 상태는 `md:session`으로 통일(정규장/NXT/통합 감지를 한 곳에서).

**구현됨(소비자 측):** api-gateway-go에 `marketdata` 패키지(go-redis) + `/api/markets/realtime/{prices,stream,orderbook,session,status,keys,assignments,reconnect}`
라우트가 추가됐다. 국내 3002 보드는 세션별 LS Redis tick/cache를 사용하고, 미장 3002 가격·추세·호가도 LS Redis를 사용한다. KIS 해외 WebSocket은 주문 체결 통지에만 남긴다.

## 체결 writer authority 초기화와 교대

N17 이후 체결 ingress는 전용 RW 볼륨의 durable ledger와 프로세스 수명 동안 유지되는
`flock`을 함께 요구한다. 서비스 기동은 디렉터리·lock inode·ledger를 만들지 않으며,
누락·파손·소유자 불일치·fsync 실패 시 ready가 되지 않는다. 기본 컨테이너 UID:GID는
`65532:65532`다.

최초 1회 초기화:

```bash
sudo install -d -m 0700 -o 65532 -g 65532 "${LS_FEED_AUTHORITY_DATA_DIR:-./data/ls-feed-authority}"
docker compose run --rm --no-deps ls-market-feed authority-init
```

이미 활성인 writer를 계획 정지한 뒤 Redis epoch까지 제거할 때는 서비스가 완전히
내려간 상태에서 같은 lock을 얻는 아래 명령을 실행한다. 실행 중 writer가 있으면
고정 lock inode 때문에 명령이 실패한다.

```bash
docker compose stop ls-market-feed
docker compose run --rm --no-deps ls-market-feed authority-quiesce
```

Redis root/active 키가 사라지거나 타입이 바뀌면 기존 token을 다시 설치하지 않는다.
다음 연결 세대는 durable counter를 새로 소비하며, Redis 전체 손실이면 먼저 새 durable
namespace를 fsync한 뒤 활성화한다. 새/구 이미지가 이 계약을 공유하지 않는 혼합 배포는
허용되지 않는다.

## 로컬 검증

```bash
cd apps/open-trading-api/ls-market-feed
go test ./...     # 세션/유니버스/정규화
go build ./...    # 빌드
```

**라이브 검증(2026-06-11 09:19, 정규장, Go 바이너리):** `LS_FEED_MARKET_MODE=unified`로
토큰→유니버스(4288)→KOSPI 보통주 842→5샤드 구동, **28초에 24,722틱**을 정규화해 Redis에 publish
(`md:feed:status` shards=5/connected=5/subscribed=842, `md:last:005930` 정상). NXT/통합은
tr_key 접두(N/U)가 필요하며 `realtimeKey`가 처리(§11.4).

## 운영

- 토큰은 익일 07시 만료 → 컨테이너가 기동 시 재발급(장전 재기동/리프레시 권장).
- 매 영업일 장전 t8430 재로딩으로 기준가/상하한가/신규상장 반영.
- 세션 타이밍은 시간 기반 모델 + (향후) LS `JIF`(장운영정보) 실시간 TR로 권위 보강.
