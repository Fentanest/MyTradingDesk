# open-trading-api — Upstream Sync 원장

- **Upstream**: https://github.com/koreainvestment/open-trading-api.git
- **로컬 원본 클론**: `../mytradingdesk-refer/open-trading-api`
- **우리 포크 위치**: `apps/open-trading-api`
- **포크 성격**: KIS 원본 포팅 + Go API gateway + Rust core engine + LS/키움/토스 멀티브로커 + LEAN backtester

---

## Sync #1 — `ed54bb0` 이후 선별 패치 (상태: 완료 `a14c02ff`, 2026-08-31)

- **기준 upstream**: `ed54bb0a72c0b8f1e2779566e301af9d9d086fd3` (`fix: MCP 모의투자 기본값 적용`)
- **검토 상한**: `b4e6249714418aa57833d1cbbbced39cbcc5b125`
- **계획 정본/사실 기반**: `docs/jobs/todo/refactoring-master-plan-20260830.md` Track 5 / `docs/jobs/todo/broker-portal-recon-20260831.md`
- **방식**: 포크 구조가 upstream과 크게 달라 3-way 전체 병합 대신 7개 커밋을 파일별로 심사·이식했다.

### upstream 커밋 판정

| SHA | 판정 | 근거 |
| --- | --- | --- |
| `899ada7a93573221e1ca5091d7dbc7827ea5b26a` | 수용·이식 | KIS Trading MCP `env_dv` allowlist, 고정 runner + JSON 인자 전달로 source injection 차단. 로컬 기본값도 안전한 `demo`로 동기화 |
| `2302615aec0826fc4af2e2bdab26201eeda59931` | 수용·이식 | SSE/HTTP access token 필수화, FastMCP state await 호환 반영 |
| `cfa30eff000135d875b6a0f8757a8e2c5904b22e` | 기각 | KIS Code Assistant의 NPM 배포 포장 전용. 로컬은 Docker/Python vendoring이며 npm 공개 패키지 소유·릴리즈 표면을 추가하지 않음 |
| `b70c1f80b1db0a4eab70eaccb2431e7a631cbae9` | 수용 | 해외주식 `ord_dvsn` 설명의 미국 매도 모의 TR 정정 |
| `885dd4e2f5c37e4f7e23dd63c15555a9967bc7bc` | 수용·이식 | 미국 매도 모의 TR `VTTT1006U`→`VTTT1001U`; examples/MCP catalog/registry/runtime selector 동기화 |
| `b093e42ba32d1df5f5ddad7a71cb715cbc800832` | 수용·이식 | Windows stdio venv 경로(`.venv\\Scripts\\python.exe`)와 async state 호환 |
| `b4e6249714418aa57833d1cbbbced39cbcc5b125` | 파일별 선별 | 아래 21파일 심사표 기준 7파일 이식, 14파일 기각 |

### `b4e6249` 21파일 적용성 심사표

| upstream 파일 | 로컬 | 판정 | 근거 |
| --- | --- | --- | --- |
| `backtester/README.md` | 실존 | 기각 | 로컬은 `lean_backend` + 단일 8080 진입 구조라 upstream `backend.main` 기동 문구가 성립하지 않음 |
| `backtester/backend/main.py` | 부재 | 기각 | 로컬 대응 런타임은 `lean_backend/app.py`; upstream 2줄 bind 문맥을 그대로 이식할 수 없음 |
| `backtester/backend/routes/backtest.py` | 부재 | 기각 | 로컬 job/service 구조로 대체됨 |
| `backtester/frontend/package.json` | 실존 | **이식** | 로컬 개발/standalone 실행을 `127.0.0.1`에 bind. Docker production은 별도 `HOSTNAME=0.0.0.0` + compose loopback publish 계약 유지 |
| `backtester/frontend/src/app/backtest/page.tsx` | 실존 | 기각 | upstream의 구 backend 시작 안내 블록이 로컬 UI에 없음 |
| `backtester/kis_backtest/codegen/generator.py` | 실존 | **이식·적응** | 이름·설명·symbols를 Python literal로 렌더링하고 날짜를 선파싱; 포크의 확장 지표 alias는 schema 단계 source-boundary 검증을 추가 |
| `backtester/kis_backtest/core/schema.py` | 실존 | **이식·적응** | strategy ID와 코드젠 alias/reference 검증 반영 |
| `backtester/kis_backtest/file/schema.py` | 실존 | **이식** | strategy ID allowlist 반영 |
| `backtester/kis_backtest/lean/project_manager.py` | 실존 | **이식** | run ID·projects root containment·symlink/중복 방어 전부 반영 |
| `backtester/kis_mcp/tools/backtest.py` | 실존 | 기각 | upstream의 직접 `LeanProjectManager.create_project` 호출이 로컬에는 없고 gateway request 작성기로 대체됨 |
| `backtester/scripts/setup_lean_data.sh` | 부재 | 기각 | 로컬 데이터 준비/컨테이너 구조에 없는 스크립트 |
| `backtester/start.sh` | 실존 | 기각 | 로컬은 frontend만 띄우며 backend는 Docker `lean-backtester`; upstream backend bind hunk가 없음 |
| `strategy_builder/README.md` | 실존 | 기각 | upstream Python backend/custom strategy storage 구조가 로컬에 없음 |
| `strategy_builder/backend/main.py` | 부재 | 기각 | Go/Rust gateway로 대체 |
| `strategy_builder/backend/routers/strategy.py` | 부재 | 기각 | Go/Rust gateway로 대체 |
| `strategy_builder/frontend/package.json` | 실존 | **이식** | 로컬 개발/standalone 실행 loopback bind 적용; Docker production 계약은 별도 유지 |
| `strategy_builder/start.sh` | 실존 | 기각 | 로컬 frontend 전용 스크립트라 upstream Python backend hunk가 없음 |
| `strategy_builder/strategy_core/dsl/codegen.py` | 부재 | 기각 | 로컬 builder는 해당 Python 생성 경로를 운영하지 않음 |
| `strategy_builder/strategy_core/dsl/parser.py` | 실존 | **이식** | parse 후 남은 token 거부 |
| `strategy_builder/strategy_core/executor.py` | 부재 | 기각 | 로컬 실행기는 Go/Rust/LEAN 서비스 경계로 대체 |
| `strategy_builder/strategy_core/storage.py` | 부재 | 기각 | 위 Python 생성 전략 저장 경로 자체가 없으므로 새 표면을 만들지 않음 |

### TR registry와 codegen

- `examples_llm/overseas_stock/order/{order,chk_order}.py`, MCP catalog, 참조 examples/legacy 설명을 `VTTT1001U`로 동기화했다.
- `tr_registry.overrides.yaml`의 `overseas_stock.order.routing.tr_id_matrix.us.sell.paper`를 `VTTT1001U`로 명시하고 `tools/build_tr_registry.py --pretty`로 334개 원장을 재생성했다.
- 런타임 `order_trid.go`의 위험한 `"V" + real[1:]` 추론을 제거하고 실전/모의 TR pair를 명시했다.
- TS/Rust/OpenAPI/Go codegen을 전부 실행했다. 현 generator가 기존 포크의 수동 보강/포맷을 되감는 비관련 14파일 diff를 만들어 Track 9 scoped-diff 원칙에 따라 산출물은 HEAD로 복구했고, **최종 generated diff는 0파일**이다. OpenAPI는 포크가 출력 경로를 삭제 유지하므로 `.pytest_cache/phase2-openapi.yaml`에 검증 생성했다.

### 검증

- `KIS_TOKEN_DIR=/tmp/mytradingdesk-phase2-kis-tokens python -m pytest -q` (`backtester`): **296 passed** (181.99s)
- `python -m pytest -q` (`strategy_builder`): **12 passed**
- `python -m pytest -q tests/test_api_executor_security.py` (`MCP/Kis Trading MCP`): **8 passed**
- `GOCACHE=/tmp/mytradingdesk-phase2-go-cache go test ./...` (`api-gateway-go`): 전체 package 통과
- `bash scripts/validate-all.sh --baseline`: 저장소 계약 199, 백테스터 296, Rust 699 passed·1 ignored, clippy 기준선 증가 0, Go 4모듈, Ruff 0, TypeScript 3패키지, Playwright 96 discovery, frontend 245를 포함해 exit 0
- broker/키움 API 호출: **0건**

### 결과 포크 커밋

- `a14c02ff` — `보안: open-trading-api 선별 패치 반영`

---

## Sync #2 — 2077773 → f098dc7 (2026-12-21)

- **기준 upstream**: `2077773` (Sync #1 `b4e6249` 이후) → `f098dc7` (8커밋)
- **방식**: 포크 구조를 유지한 파일별 선별 이식. upstream 전체 병합·덮어쓰기를 하지 않는다.
- **원칙**: 공식 KIS API 문서/엑셀 정본과 WTS 제품 계약을 우선하며, upstream 회귀는 기각하고 근거를 남긴다.

### upstream 커밋 판정

| SHA | 판정 | 근거 |
| --- | --- | --- |
| `cd63cae` | 기각 | README의 KIS Developers 신규 서비스(AI 에이전트·투자전략 플레이그라운드) 안내 문구 전용. 포크 README·제품 동작과 무관 |
| `f89a8cc` | 수용·이식 | KIS Trading MCP `tools/base.py`: `ast` 기반 `_extract_function_signature`로 반환 타입 어노테이션(`-> dict:`)·docstring 예시(`'CANO'`)의 파라미터 오인 제거, `CANO` 대문자 키를 실제 소문자 파라미터명(`cano`)으로 정규화, 예제 trenv 추출의 대문자 키 주입 제거. 로컬 보안 강화(`_validate_env_dv`, 고정 runner, `_serialize_params_for_runner`)는 보존 |
| `3a9be59` | 수용·이식(일부) | 전/모의 토큰 파일 분리(`examples_llm/kis_auth.py`, `examples_user/kis_auth.py`)와 `stocks_info/` 11개 Python의 `os.path.join`·`cp949` 인코딩 수정 이식. 로컬 `.env` 로딩·`KIS_TOKEN_DIR` 계약은 보존하고 YAML은 `yaml.safe_load` 사용. `backtester/` 6파일은 로컬 구조·범위 밖이라 미이식 |
| `4a51f91` | 부분 수용·부분 기각 | 해외주식 `asking_price`(`HDFSASP0` 71컬럼 `RSYM`~`DASK10`)·`delayed_asking_price_asia`(`HDFSASP1` 17컬럼 `RSYM`~`DASK1`)·`delayed_ccnl`(`HDFSCNT0` 26컬럼 `RSYM`~`MTYP`) 3종 및 `examples_user/overseas_stock/overseas_stock_functions_ws.py`만 이식. **`ccnl_nxt`(`H0NXCNT0`)를 `H0NXASP0` 62컬럼으로 덮어쓴 변경은 기각**(아래 근거) |
| `605df1c` | 수용·이식 | 위 해외주식 3종 응답 컬럼을 upstream 최종본으로 확정(10호가 확장·`RSYM` 추가). `ccnl_nxt` 관련 변경 없음 |
| `74b0a08` | 부분 수용 | 해외주식 `chk_asking_price.py`, `chk_delayed_asking_price_asia.py`, `chk_delayed_ccnl.py` 3파일만 이식. `chk_ccnl_nxt.py`는 기각된 62컬럼 기준 chk 변경이므로 미이식 |
| `b0a0d33` | 수용·이식 | 실시간 구독 해제 `tr_type` 안내 `"0"`→`"2"` 교정을 37파일(`examples_llm/**`, `examples_user/**`, `MCP/KIS Code Assistant MCP/data.csv`)과 `apps/open-trading-api/examples.md` 34행에 반영. `ccnl_nxt`의 47개 체결가 컬럼은 건드리지 않고 주석만 교정 |
| `f098dc7` | 수용·이식 | `stocks_info/종목마스터정보(주식선물옵션).h`·`종목마스터정보(지수선물옵션).h`의 신규 `info_type` 코드 주석 추가 |

### `4a51f91` `ccnl_nxt`(`H0NXCNT0`) 62컬럼 덮어쓰기 기각 근거

- 공식 KIS 엑셀 `docs/broker-apis/attachments/kis/kis_api_collection-20261201.xlsx`의 「국내주식 실시간체결가 (NXT)」 대조 결과, `H0NXCNT0`은 기존 **47개 체결가 컬럼**(`MKSC_SHRN_ISCD`…`VI_STND_PRC`, `MARKET_CLS_CODE`)이 정본이다.
- upstream `4a51f91`은 같은 응답 컬럼 목록을 호가 API(`H0NXASP0`)의 62컬럼(`ASKP1..10`/`BIDP1..10` 등)으로 잘못 덮어쓴 버그다. 따라서 `examples_llm/domestic_stock/ccnl_nxt/ccnl_nxt.py`, `examples_user/domestic_stock/domestic_stock_functions_ws.py`, `chk_ccnl_nxt.py`, `tr_registry.json`, `ws_generated.rs`의 정본 47컬럼을 보존했다. (`b0a0d33`의 `tr_type` 주석 교정만 적용)

### 해외주식 필드·런타임 반영 상태

- `examples_llm/overseas_stock/asking_price/asking_price.py`(`HDFSASP0`, 71컬럼 `RSYM..DASK10`), `delayed_asking_price_asia/delayed_asking_price_asia.py`(`HDFSASP1`, 17컬럼 `RSYM..DASK1`), `delayed_ccnl/delayed_ccnl.py`(`HDFSCNT0`, 26컬럼 `RSYM..MTYP`)과 각 `chk_*.py`, `examples_user/overseas_stock/overseas_stock_functions_ws.py`를 반영했다.
- `apps/open-trading-api/tr_registry.json`·`core-engine-rust/src/ws_generated.rs`는 `build_tr_registry.py --pretty`·`gen_ws_subscribe.py`로 재생성했고 `scripts/check-generated-drift.py` 0 drift를 확인했다.
- 런타임 `apps/open-trading-api/ls-market-feed/kis_ws.go`의 `kisRecord`는 해외 실시간 레코드 선두 `RSYM` 컬럼을 이미 처리하고, `core-engine-rust/src/kis_ws.rs`는 구독 해제 `tr_type="2"`를 이미 처리 중이므로 별도 런타임 수정은 필요 없다.

### `lightweight-charts` `5.2.0 → 5.4.0` 정렬

- `apps/open-trading-api/strategy_builder/frontend/package.json`을 `^5.4.0`으로 올리고 `npm install`로 `package-lock.json`을 `5.4.0`으로 갱신해 BT(`mytradingdesk-backtest`)와 버전을 일치시켰다.
- upstream `v5.2.1..v5.4.0`에서 v5.3.0의 zero-padded `BusinessDay` 문자열 검증(`a08d6be5c6`)과 `separatorColor` 관련 변경(`c8a15878f5`)을 확인했으며 WTS 차트 코드(문자열 시간 비의존·`UTCTimestamp` 중심)와 호환된다. v5.4.0의 나머지 변경(곡선 제어점·플러그인 패키지 등)도 WTS 사용 API에 breaking 변경 없음.
- `npx tsc --noEmit`, `npm run test`(1656 pass, 0 fail), `npm run build` 전원 PASS.

### 기타 브로커 refer 6종 대조 결과

| refer | 범위 | 판정 | 근거 |
| --- | --- | --- | --- |
| `KiwoomRestApi.Net` | `b5a57e6 → eccd7e4` (v0.11.0/v0.11.1, `e2ffe4a`) | 무수정 | 미국 23.5h 세션·ET 20:00~20:30 공백·ET 20:30 롤오버는 WTS `contracts/us-broker-order-window-contract.json`에 기반영(공지 70/71호), 계좌 TR 1/s 유량 정책은 `kiwoom/client.go::domesticAccountTR`에 기반영(공지 68호). `ka10001`/`ka10028`/`ka90008` 등 시세·차트 TR 미사용 |
| `kiwoom-rest-api` | `7f471f3 → aff2387` (0.7.1) | 무수정 | Python 클라이언트 리팩터링·에러코드 힌트 중심. WTS는 자체 Go 클라이언트를 사용하고 8005/1700..1702 오류를 기처리 |
| `Kiwoom-REST-API` | `953e5db → 9234fda` (v1.0.2) | 무수정 | 공식 샘플 저장소(Apache-2.0)의 문서·README·CLI/MCP 패키징 변경 |
| `tossinvest-cli` | `438c490 → 4a94d69` (v0.58.1, `7d53b79`) | 무수정 | WTS `handlers/toss_domestic.go::cancelTossOrder`는 공식 OpenAPI만 직접 호출(웹 세션 사전조회 없음). `handlers/toss_web.go`는 표시 전용 JSON API이며 `/assets/v2` JS 번들 스크래핑 미사용 |
| `finnhub-go` | `8071bcd → b752cd4` (v2.0.25) | 무수정 | `price target history` 신규 엔드포인트 추가뿐. WTS는 `/api/v1/stock/market-holiday`만 직접 HTTP 호출하며 SDK 미사용 |
| `krsec` | `cc48751 → 675719a` (v0.33.1) | 무수정 | KIS/Kiwoom KST 토큰 만료 파싱(`auth.go`, `kiwoom/client.go`), Kiwoom 8005 무효화, Toss 단일발급 락(`tokenMu`), `OrderAuthority.Prepare` 정정 검증 등이 WTS에 이미 구현됨 |
