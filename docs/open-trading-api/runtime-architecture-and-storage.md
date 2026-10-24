# Runtime Architecture And Storage

## 현행 WTS 저장 경계 (2026-10-25)

현재 기준은 `25972166`의 Compose·런타임 코드다. WTS와 캔들/백테스트는 별도 프로젝트이며 공유 네트워크·볼륨·API를 두지 않는다. 완성 YAML을 사용자가 수동 import하는 경계만 유지한다.

- 서비스별 host root를 컨테이너 `/app/data`로 받으며 필요한 shared 하위만 별도 rw/ro 마운트한다. `.env`·data·비밀 파일은 Git에 넣지 않는다. `/run/secrets/*`는 데이터 루트와 분리된 읽기 전용 마운트다.
- API Gateway는 `data/api-gateway`와 shared catalog·전략·시장 추이를 조합하고, 코어는 `data/core-engine`에 워치봇·workspace·런타임 토큰과 `history-cache`를 둔다. 과거 봉은 게이트웨이→코어 `POST /api/history-cache`로 읽는 폐기 가능한 공급자 API 캐시이며 candle ledger/WAL·durable backfill queue가 아니다. 확정된 공급자 봉만 저장하고 읽을 때 마지막 두 확정 봉을 재확인한다.
- 현행 기본 host root는 `data/api-gateway`, `data/core-engine`, `data/shared`, `data/operations`, `data/diagnostics`, `data/strategy-builder`, `data/context-service`, `data/tradingagents`, `data/postgres`, `data/ls-feed-authority`다. API의 shared `last-known-quotes`는 ro, 피드의 shared root는 ro이고 `last-known-quotes`·`writer-authority`·`index-observations`만 별도 rw다. 코어의 `writer-authority`·`operations`는 ro다.
- LS coordinator가 operations 전송·중복 방지 원장을 소유한다. 호스트 LS 방화벽 강제는 제거됐으며 직접 호출 경계는 허용 서비스·키 마운트·계약 시험으로 지킨다. 기존 호스트 unit/table 해제는 [출고 런북](../deployment-runbook.md#ls-호스트-방화벽-제거-이행-fw-remove)을 따른다.
- KIS 런타임 토큰은 앱별 파일로 복구하며 Python 호스트 helper와 공유하지 않는다. `KIS_TOKEN_DIR`는 WTS Compose 설정 예제에서 제거됐다. 별도 호스트 helper는 자신의 설정/기본 `~/.kis`를 쓰며 WTS에 `data/backtester/kis-tokens` 마운트를 요구하지 않는다.
- 전략 템플릿은 shared 사용자 전략을 먼저 찾고, 없으면 이미지 내장 템플릿을 사용한다. 검색 순서는 `shared/strategies/{id}.kis.yaml` → `shared/strategies/{id}.yaml` → `/opt/mytradingdesk/default-templates/{id}.kis.yaml`이다. 사용자 전략·관심종목·공식 달력의 WTS shared 데이터는 유지한다. TradingAgents entrypoint는 앱 root와 `reports/cache/memory/state`만 소유권을 맞추며 `/app/data` 전체 재귀 chown을 하지 않는다. Redis는 비영속 캐시이며 PostgreSQL은 `data/postgres`를 쓴다.
- NPS 백엔드·NXT archiver·Lean backtester·candle-store와 그 수집/재시도 설정은 현재 WTS 서비스가 아니다. 기존 데이터 폴더의 존재만으로 실행 서비스라고 판정하지 않는다.

서명: Codx

## 분리 이전 Track D 기록 — 아래는 현행 운영 계약이 아님

아래 표·env·수집 수치·도식은 당시 cutover 근거로 보존한다. 위 현행 절과 다른 backtester·candle-store·NXT archiver 경로와 수집 절차를 현재 WTS에 적용하지 않는다.

## 기준 원칙

- 각 서비스는 자기 host data root를 컨테이너 `/app/data`로 받는다.
- 앱 사이에 공유해야 하는 데이터만 역할별 exact sub-mount로 노출한다.
- 단일 `data/open-trading-api` bind, legacy compatibility bind, 구·신 경로 fallback은 없다.
- 공용 프리셋 YAML의 소스 정본은 `apps/open-trading-api/backtester/templates/`이고,
  런타임 overlay는 `data/backtester/templates/`다.
- 과거 시계열 소비자는 `candle-store`만 읽고, 범위가 부족하면 E1 typed store-miss를
  durable queue에 등록한 뒤 실패한다. 소비 요청 안에서 broker를 동기 호출하지 않는다.
- N1 시장 달력의 단일 정본은 Core가 Gateway의 immutable provider cache와 승인된 LS
  지수 교집합을 투영한 `shared/market-calendar/market-ledger.json`이다. 제품 read가
  provider cache를 독자 재해석하거나 달력 조회를 동기 발신하지 않는다.
- `.env`와 `data/`는 Git에 커밋하지 않는다.

## Host bind와 컨테이너 view

| host 기본값 | 주 writer/consumer | container view | 모드 |
| --- | --- | --- | --- |
| `data/api-gateway` | API Gateway | `/app/data` | rw |
| `data/core-engine` | Core Engine | `/app/data` | rw |
| `data/backtester` | Lean backtester | `/app/data` | rw |
| `data/candle-store/equity` | Core writer, API/Lean/TA/context/NXT reader | `/app/data/candle-store` | writer rw, reader ro |
| `data/candle-store/index` | Core writer, Lean/TA/context reader | `/app/data/candle-store/index` | writer rw, reader ro |
| `data/candle-store/investor-flow` | Core writer, API reader | `/app/data/investor-flow-store` | writer rw, reader ro |
| `data/shared` | API/Core/LS feed/Lean | `/app/data/shared` | 역할별 rw/ro |
| `data/operations` | LS coordinator | `/app/data` 또는 `/app/data/operations` | coordinator rw, core ro |
| `data/diagnostics` | API/context/host observer | exact child | 역할별 rw |
| `data/strategy-builder` | API Gateway | `/app/data/strategy-builder` | rw |
| `data/nxt-archiver` | NXT archiver | `/app/data` | rw |
| `data/context-service` | context-service | `/app/data` | rw |
| `data/tradingagents` | TradingAgents web/CLI | `/app/data` | rw |
| `data/tradingagents/toss-exports` | TradingAgents/context Toss adapters | `/app/data/toss-exports` | ro |
| `data/postgres` | PostgreSQL | `/app/data` (`PGDATA=/app/data`) | rw |

Lean의 `/var/run/docker.sock`과 `/run/secrets/*`는 데이터 루트가 아니다. Redis는 RDB/AOF가
꺼진 비영속 cache라 image의 anonymous `/data` mount를 예외로 존치한다.

루트 `.env`의 host 선택 키는 `*_DATA_DIR` 이름을 쓴다. 대표 기본값은 다음과 같다.

```dotenv
API_GATEWAY_DATA_DIR=./data/api-gateway
CORE_ENGINE_DATA_DIR=./data/core-engine
BACKTESTER_DATA_DIR=./data/backtester
CANDLE_STORE_DATA_DIR=./data/candle-store/equity
CANDLE_INDEX_DATA_DIR=./data/candle-store/index
INVESTOR_FLOW_DATA_DIR=./data/candle-store/investor-flow
SHARED_DATA_DIR=./data/shared
OPERATIONS_DATA_DIR=./data/operations
DIAGNOSTICS_DATA_DIR=./data/diagnostics
KIS_MCP_DATA_DIR=./data/backtester/mcp
```

## 역할별 저장 구조

```text
data/
├── api-gateway/                   # Gateway 전용 상태·write audit
├── core-engine/                   # watch-bot/workspace, catalog와 runtime token
├── backtester/
│   ├── templates/
│   ├── workspace/lean/
│   ├── lean-cache/
│   ├── backtest-cache/
│   ├── kis-tokens/
│   └── mcp/
├── candle-store/
│   ├── equity/{krx,nxt,us}/
│   ├── index/{krx,us}/
│   ├── derivatives/{krx,cme}/
│   ├── bonds/{krx}/
│   └── investor-flow/{krx,nxt,unified}/
├── shared/
│   ├── catalog/{kr,us}/
│   ├── market-calendar/{provider-cache,provider-raw,provider-status,market-ledger.json}
│   ├── market-trends/
│   └── strategies/
├── operations/repair-ledger/
├── diagnostics/{api-gateway,context-service,operations}/
├── strategy-builder/
├── nxt-archiver/archive/
├── context-service/
├── tradingagents/{reports,cache,memory,state,toss-exports}/
├── secrets/
├── archive/
└── postgres/
```

주요 파일 계약은 다음과 같다.

| 경로 | 소유자·용도 |
| --- | --- |
| `shared/catalog/kr/symbols.json` | Core의 LS `t8436` 국내 마스터 |
| `shared/catalog/us/symbols.json` | Core/LS feed의 미장 구독 매니페스트 |
| `core-engine/catalog/nasdaq/` | Nasdaq 공식 후보와 parity 보고서 |
| `candle-store/equity/{venue}/{period}/{code}.csv` | Core의 닫힌 캔들 정본 |
| `candle-store/equity/_us_progress-completions.*` | 미장 백필 snapshot/backup/journal |
| `candle-store/equity/_us_update.json` | 미장 hot/cold 증분 durable cursor |
| `candle-store/index/{krx,us}/{timeframe}/{target}.csv` | Core가 쓰고 Lean/TA/context가 읽는 benchmark 정본 |
| `shared/market-calendar/provider-cache/` | Gateway가 날짜별 claim으로 남기는 KIS/LS와 Finnhub 명시 휴장 proof cache. Finnhub 실패 snapshot은 공개하지 않음 미장 `<provider>/<date>.json` 은 현재 증거 포인터이고, CAL-0e 재조회는 최근 14개 달력 날짜 중 최초 시도가 있고 원장이 아직 확정되지 않았으며 공급자 기록이 전송·5xx 실패이거나 짝 없는 유효 0행인 날짜만(요일 필터 없음) 두 공급자를 같은 `requery_round` 로 다시 보내며 이력을 `<provider>/attempts/<date>/NN.claim.json`·`NN.json`(01 = 최초 ET 20:10)에 append-only 로 보존한다. 휴장 확정은 같은 회차의 유효 0행 두 건일 때만 |
| `shared/market-calendar/provider-raw/` | content-addressed 달력 원문. Finnhub token은 request identity와 raw에 기록하지 않음 |
| `shared/market-calendar/provider-status/` | 공급자별 최신 refresh 성공/실패 상태. 검증된 last-good과 분리 |
| `shared/market-calendar/market-ledger.json` | Core만 쓰는 `(market,venue,date)` 달력 정본. v2 `holiday_observation`은 writer revision gate 대상 |
| `core-engine/candle-ingestion/series-date-ledger.json` | 최근 31일 `(asset,market,venue,symbol,timeframe,trading_date)` 수집 상태 원장 |
| `shared/data-integrity/reconcile-failures/` | reconcile 상한·schema 실패와 마지막 정상본 보존 여부 |
| `operations/repair-ledger/ls-request-ledger.jsonl` | LS coordinator append-only 전송 원장 |
| `operations/repair-ledger/ls-order-dedupe-journal.jsonl` | LS 주문 비소멸 dedupe 원장 |
| `api-gateway/kis-runtime-tokens/api-gateway-prod.json` | Gateway KIS 재기동 cache |
| `core-engine/kis-runtime-tokens/core-engine-prod.json` | Core KIS 재기동 cache |
| `backtester/workspace/lean/` | Lean job 상태·프로젝트·결과 |

KIS runtime token 파일은 앱별 0700 디렉터리 안의 0600 원자 파일이다. 앱 키 지문과 만료
여유가 맞는 토큰만 복구하고 비밀 원문은 기록하지 않는다. Python helper와 공유하지 않는다.

## 서비스 책임

- API Gateway는 브라우저 REST 진입점, 명시적 broker 실행 경계, 공유 catalog/strategy와
  Gateway 전용 상태를 조합한다.
- Core Engine은 candle/investor-flow 단일 writer이며 auto-trading 상태를 자기 root에 둔다.
- Core Engine은 benchmark index도 `candle-store/index` exact RW overlay에만 쓴다.
- API Gateway는 달력 공급자 캐시만 쓰고 Core Engine은 시장 달력 원장과 시리즈 날짜
  원장을 쓴다. 최근 31일 기동 reconcile은 read-only store scan이며 파일·바이트·항목·
  시간 상한을 넘으면 부분본 대신 마지막 정상 원장을 보존한다.
- N1 증분 수집은 확정되는 주기만 예약한다. 국장은 D와 실제 W/M/Y 마감 경계만,
  NXT는 최신 로스터와 현행 KR master의 교집합만 대상으로 삼아 과거 NXT 로스터에는
  있으나 현행 master에도 남은 편출 394종의 분봉 394+D 394 호출을 제거한다. 미장은 같은
  확정 거래일의 성공 런을 주말에 반복하지 않고 hot 25종 g3203을 넓은 요청 하한은
  유지한 채 대상 거래일 경계에서 멈춘다(실측 190→66콜, 주간 1,000콜). 지수 증분은
  국장 120→4, 미장 42→2 호출을 목표로 항상 최신 페이지에서 시작해 canonical
  `store_to`와 정확히 만났을 때만 끝낸다. g3204의 완결된 단일 D행이 거래량 0을
  증명한 경우만 뒤 g3203을 `no_trade_proved_by_daily`로 생략한다.
- E 절감치는 거래일 E-1 21,366콜과 E-2 분봉 394+D 394, 주말 하루 E-3
  27,166콜로 분리한다. 평일 약 22,154와 주말 약 27,166은 동시에 발생하지 않으므로
  “하루 5만 콜” 합산은 기각한다. LS coordinator의 TR별 rate bucket 때문에 t8452
  절감량을 g3203 처리 예산으로 전용하지 않는다. E 완료 뒤 background lane은
  KST 04:00 포함~09:00 제외의 5시간이며 F cohort 90% 게이트가 그 예산을 별도 검증한다.
- Lean backtester는 공유 candle/catalog/index를 RO로 읽고 생성물은 전부 backtester root에 쓴다.
- TradingAgents는 가격·기술지표·outcome resolver에서 equity/index store를 RO로 읽는다.
  fundamentals/news의 yfinance는 OHLCV가 아닌 E3 명시 예외다.
- context-service는 KR 기술지표·KOSPI/KOSDAQ linkage·SOX를 같은 RO store에서 읽는다.
  P4a ingestion 대상이 아닌 ZQ curve만 exact yfinance 예외로 유지한다.
- LS coordinator는 `data/operations/repair-ledger`의 유일한 live writer다.
- LS 호스트 방화벽·refresh·상태 파일 reader는 FW-REMOVE로 제거했다. coordinator의
  readiness는 원장·자격·인증 준비를 확인하며 컨테이너 IP 입장을 기다리지 않는다.
  직접 호출 경계는 서비스별 허용 목록·키 파일 소유·저장소 계약 시험으로 지킨다.
  기존 호스트의 설치 unit/table은 `docs/deployment-runbook.md`의 장외 이행 절차로 해제한다.
- LS market feed는 공유 catalog/watchlist를 읽고 Redis에 실시간 데이터를 발행한다.
- NXT archiver는 자기 archive를 쓰고 equity store는 읽기 전용으로 본다.

```text
승인된 ingestion/backfill ──> Core Engine(writer) ──> candle-store
                                                   ├─> core/desk + watch-bot
                                                   ├─> API + LEAN
                                                   ├─> TradingAgents/outcome
                                                   └─> context-service
consumer range miss ──> E1 typed store-miss ──> durable new (자동 broker dispatch 없음)
```

이 분해의 결론은 writer 소유권을 host 디렉터리와 container view 모두에서 보이게 하는 것이다.
앱마다 별도 root를 두면서 필요 sub-mount만 겹치므로 임의의 전면 `DataRoot` 추상화는 하지 않았다.

시작 스크립트도 mount mode를 넘지 않는다. TradingAgents는 RO `toss-exports`를 제외한
`reports/cache/memory/state` 네 child만 재귀 ownership 조정하고, API/core 공용 entrypoint는
각 서비스의 RW `backtester/shared` exact mount만 초기화한다. `/app/data` 전체 재귀 chown과
legacy 내부 경로 fallback은 허용하지 않는다.
