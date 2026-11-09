# WTS 미장 첫 분봉 근본 단축 — 계획 정본

## 정본화 보정 (총괄 Claude, 2026-11-10 11:2x)

- 요청 모드 **plan-and-implement**(사용자 11/10 결정 ⑤ `!계획!`, 편집기 후속 뒤 착수). 계획 상태 **정본** — Astra 1차 조건부(C1·C2·N1~N5, `.team/reviews/RV-PLAN-WTS-US-FIRST-MINUTE/REPORT.md`) → r2 반영(`7fd44095`) → Astra r2 **승인**(`REPORT-r2.md`: C1·C2 해소, N1~N5 반영 적정, 새 차단·사용자 결정 없음). 본문은 r2 그대로이며 이 절이 우선한다.
- **구현 허가**: W1(공통 부분 획득·정확한 커서 재개, core) 즉시(Sol, worktree wts-us-first-minute-plan 이어서 사용). W1 은 세션/제어·저장 경계이므로 800줄 미만이어도 국소 검사 안정화 시 Sonnet 정식 검수 → 통과 뒤 W2(게이트웨이)·W3(공통 데스크) 순차 발주. W2/W3 연결 검수(FE control 유지→GW 재진입/소비자 detach→core 공유 수명/send barrier)는 별도. W4 묶음 검수·개인 환경 전/후 인수는 총괄. 통합·push·개인 환경 반영은 별도 판정(11/05 상시 승인 범위).
- 고정 사용자 원칙(재질문 금지): 국장·미장 공용(입력·세션 경계만), HTS·MTS 차트 규칙(무거래 자리 유지·`-`·가림 금지), 공급자 호출 총수 불증가, 지연 상한 미달성은 비차단 기록, 검사는 바뀐 패키지 범위만.
- 미래 필수 게이트(r2 §8·N5): 실제 공급자 cursor 가 짧은 중단 뒤 유효한지 W1 의 정확한 cursor mock + 허가된 조회 표본으로 확인. 커서 무효를 head 재조회로 숨기지 않는다. complete=false 인 finished 의 지표를 영구 제거하거나 호출 증가·범위 축소·새 마감을 도입하려 하면 요구 변경이므로 총괄을 통해 사용자 결정으로 반환.

---


- 작성: Codx(Sol), 작업 ID `WTS-US-FIRST-MINUTE-PLAN`. 사용자 결정의 날짜 표기는 작업서·팀 정본의 2026-11-10을 따른다.
- 상위 요청 모드: `plan-and-implement`(`!계획!`). **이번 발주는 Astra 지적을 반영한 계획 r2 수정·새 보존 커밋까지만 허가**했다. 상태: Astra 재검토·총괄 정본화 대기. 제품 구현 허가: 없음, 별도 구현 발주 필요.
- 기준: 브랜치 `wts-us-first-minute-plan`, worktree `/home/better0101/projects/mytradingdesk/mytradingdesk/.worktrees/wts-us-first-minute-plan`, 초안 기반 `7f16b5da5a91f6014a31f511fe889df6d17c0797`, r2 시작 HEAD `654c1de2d1d6d4b03b7f4068568914bc8901b0f9`. r2 시작 시 staged·unstaged·일반 untracked 출력은 비어 있었다.
- 이번 소유 파일: 이 문서 하나. 제품·시험·설정·`.team` 수정, 공급자 조회, 서비스 변경, push·통합·배포는 수행하지 않는다. 총괄이 r2를 회수한 뒤 Astra 재검토를 발주한다. 기존 커밋은 amend하지 않는다.
- 별칭: `CORE=apps/open-trading-api/core-engine-rust/src`, `GW=apps/open-trading-api/api-gateway-go`, `FE=apps/open-trading-api/strategy_builder/frontend/src`, `LIVE=FE/components/markets/shared/desk/live`.

## r2 변경 요약

입력: `.team/briefs/WTS-US-FIRST-MINUTE-PLAN-r2-sol.md` 및 Astra `.team/reviews/RV-PLAN-WTS-US-FIRST-MINUTE/REPORT.md` 전체(판정 보완 필요). 초안 SHA-256 `5484a734a5474ee22656c3eee6be135778a638b22986a164a292256566c0b862`를 기준으로 아래를 보정한다. 추가 사용자 결정은 없으며 기존 G1~G6의 범위·호출 불증가·원마감은 유지한다.

| 지적 | 반영 위치·내용 |
|---|---|
| C1 | §2 사실표, §3.2~3.3 전이표·서버 획득 소유자/소비자 control·응답 사이 생존/취소, §6 W2/W3 파일·연결 검수·수명 반례 |
| C2 | G4/G6, §3.1 상태, §4.2 finished 행별 지표 자격, §5 계약 추가문, §6 floor·세션 일부 미완주 동등성 반례 |
| N1 | §3.2 준비/획득/최종화 재개·Saved/anchor/effective query 보존, §4.1, §6 W1 및 Saved 국장 표본 |
| N2 | §3.2 partial 수락 뒤 행 수와 무관한 continue 1회, §6 빈 첫 쪽/N분 검사, §8 |
| N3 | §2 분봉 FE 캐시 우회 사실, §4.1 우회 유지·일봉 캐시 불변, §6 W3 |
| N4 | §3.2 저장 봉 한도와 원문 누적 용량 분리, §4.2 가격/거래량 없는 시간축 슬롯·렌더 소비자, §6 W1/W3 |
| N5 | §3.2/§6 W1 cursor mock·허가 조회 미래 게이트 유지, G2/G3·§7 시도/실제 송신 분리 |

## 1. 추천과 목표

**기존 거래일 범위와 워밍업을 유지하면서, 같은 공급자 조회의 첫 1쪽을 화면 전용 부분 응답으로 반환하고 남은 커서를 이어받는다.** 첫 표시와 완주를 별도로 기록한다. 부분 상태에서 보여주는 것은 받은 실제 1분봉뿐이며, 무거래 추정·공식 입력·워밍업 지표를 앞당기지 않는다. 기존 종료 규칙에 도달한 finished에서는 기존 공통 최종 투영을 실행하고, UC-5 추정은 별도로 세션별 완주 증거를 확인한다. 시장별 별도 처리기·화면·시간표를 만들지 않는다.

| ID | 완료 기준 | 판정 방법 |
|---|---|---|
| G1 | 미장 새 종목 1m 최초 요청 시작→첫 실제 봉 렌더 목표 **2,000ms 이내**, 현행 보고 6~8초 대비 단축 | 같은 개인 환경·범위·종목의 전/후 GET·렌더 시각. 첫 페이지에 적격 실제 봉이 있는 표본만 속도 대상으로 삼고 무자료/실패는 별도 표시. 공급자 자체가 2초 이상이면 실측 초과로 기록하고 성공으로 바꾸지 않음 |
| G2 | 첫 부분 응답은 공급자 **1쪽 수신·검증 뒤** 반환. 나머지 페이지나 지표 seed를 기다리지 않음 | 제어 가능한 mock 2쪽째를 미완료로 유지해 첫 응답·렌더 확인. 서버 첫 구간의 실제 공급자 송신 1회, 백그라운드 선행 송신 0회. lease/page 시도는 실제 송신과 별도 계수 |
| G3 | 같은 논리적 요청의 최초+이어받기 **물리 호출 합계가 기존 동일 범위 완주보다 늘지 않음** | LS coordinator·KIS 기존 계측을 실제 transport 송신 증거·커서 순서와 대조. 대기/lease/page 시도와 실제 송신 수를 구분. 브라우저 HTTP 1→2회와 공급자 호출을 구분. 중복 UI 소비자도 페이지 중복 송신 0 |
| G4 | 기존 종료 규칙에 도달한 finished 후 동일 입력의 실제 봉·표시 추정 봉·OHLCV·지표 결과와 차이 0 | 동일 고정 페이지 응답을 구 경로와 신 경로에 주고 최종 배열·증거·지표 비교. MA/RSI 계산식·24h 워밍업·무거래 제외 불변. floor 종료·세션 일부 complete=false도 비교 대상. 기존 행별 증거·연속성·seed 자격을 그대로 적용하며, 세션 complete를 전체 지표 허용 스위치로 추가하지 않음 |
| G5 | 국장 동일 공통 경로의 세션·깊이·완주·호출·취소 회귀 0 | KIS adapter로 같은 상태 전이 검사, J/NX/UN 중 선택 문맥 유지 표본. 기존 2개 개장일·60m 첫 창 예외 등 범위 planner는 유지 |
| G6 | 부분 응답은 저장·원장·공식 지표·전략·워치봇 입력을 만들지 않음. UC-2/UC-5 가드 불변 | 부분 상태의 저장 호출 0·적격 공식 배열 0·추정 0·지표 null. finished의 공식/지표 자격은 기존 행별 규칙으로 복원. UC-5 추정만 세션별 공급자 정상 종료 증거와 4조건을 요구하며 failed/expired의 중단 상태와 구분 |

2초는 공급자 1쪽 약 1.6초라는 기존 보고에 근거한 **목표**이며 보장된 실측값이 아니다. 개인 환경의 지연 상한 초과는 사용자 11/04 결정대로 비차단 기록이고, 잘못된 값·공용 원칙 위반·호출 증가·의도적 추가 페이지 대기는 차단이다. 단축 관측 없이 성능 목표 달성으로 표기하지 않는다. 상위 N분봉도 같은 획득 경로를 쓰지만 첫 1쪽에 집계 증거가 없으면 기다린다. 모든 주기에 2초를 약속하지 않는다.

## 2. 확인한 사실과 이전안의 한계

아래 줄 번호는 기준 HEAD의 탐색 위치다. 구현 시작 때 바뀐 주변 원문만 재확인한다.

| 근거 | 주변 원문·확인 내용 | 계획에 미치는 영향 |
|---|---|---|
| `.team/briefs/WTS-US-FIRST-MINUTE-PLAN-sol.md`, `decisions.md` 2026-11-10 결정 ⑤, `ledger.md` WTS-CARRY4·첫 창 기록 | 편집기 후속 종료 뒤 계획 착수. 11/09 총괄 기록은 첫 창 선표시·seed 필요 지표 미표시·호출 총수 불변을 명시 | 이미 결정한 공용·HTS 규칙·한도를 재질문하지 않음 |
| `.worktrees/wts-carry4/.sol-logs/WTS-CARRY4/REPORT.md` 건1 | AMD provider 8,175ms/5회/processing 0ms, NFLX 6,666ms/4회/0ms. ORCL 1,799ms/1회는 502 실패 | 기존 측정 보고의 재사용이며 이번 독립 재측정 아님. 빠른 실패를 첫 표시 성공에 넣지 않음 |
| `.team/reviews/RV-WTS-CARRY4/REPORT.md` B1·B2·독립 판정 | `4cb50203` 시간 하한 중단은 end signal 전 종료로 UC-5 권한 상실, 신규 US 분기도 차단. 측정 원시 로그·사진은 검수자가 독립 확인하지 못함 | 후보를 기반에 합치지 않음. 날짜/시간 하한을 종료 신호로 승격하지 않음 |
| `LIVE/chart-request.ts:8` `planFirstChartWindow` | visible=ceil(max(1440,width)/6), warmup=max(lookback−1,ceil(1440/minutes)); 1m 기본 limit=240+1440=1680 | limit/깊이/RSI seed를 줄이지 않고 전달 시점만 분리 |
| `LIVE/us.ts:319`, `CORE/ls_overseas_chart.rs:1148,1175`, `CORE/history_cache/provider.rs:640` | 최초 days=1·includeToday=true. 날짜 범위 설정 뒤 조회는 qrycnt=500, 데스크 limit은 나중 render 절삭 | FE limit 240 변경만으로 공급자 호출 단축 불가. 최신 실제 1쪽에 240봉이 항상 있다는 보장도 없음 |
| `CORE/history_cache/provider.rs:52,74,87,587,833,877` | MinuteCursor는 LS date/time/key/from/to, KIS 시각/경계 행을 가진 임시 진행. TTL 60초. timeout 뒤 복구는 head 재조회·anchor 확인. LS page_limit은 초기 MAX_CALLS=128, tail 별도 상한 | 타입·페이지 파서 재사용. timeout 복구를 정상 continuation으로 호출하면 head 1회 추가되므로 그대로 연결 금지. page cap 직전 next cursor 저장도 현재 없음 |
| `CORE/us_chart_observation.rs:55`, `CORE/chart_observation.rs:21` | `pagination_complete = end_signal.is_some() && !truncated`; complete는 세션 개시 도달·공급 공백 정책·파싱까지 필요. reached_floor는 끝 증거 아님 | 부분 응답에서 false를 유지. 서로 다른 조회의 end signal과 행을 결합 금지 |
| `CORE/history_cache/mod.rs:675,1070` | all-sessions는 observation만 renderer로 보내며 공식 normalize/save를 우회. HTTP는 `all_sessions == desk.is_some()` 요구 | 데스크 표시 최적화와 공식 저장을 분리. 새 공통 옵션은 US desk 유무에 묶지 않음 |
| `CORE/history_cache/minute_display.rs:22`, `provider.rs:552,914` | KIS UC-5 입력은 completed_minute_days·pending_before 없음과 normalize 뒤에서 만들어짐 | 부분 날짜를 기존 공식 경로에 넣는 변경 금지. 부분 표시 영수증만 별도 투영, 완주 때 기존 KIS 정규화·검사 재사용 |
| `GW/handlers/market_chart_series.go:133,185,223`, `market_overseas_chart.go:1192` | 공통 20초 캐시·동시 요청 gate. Verified/health로 허용, US desk decoder 추가 검사. 미검증 Bars는 비움, serveDeskHistory는 미검증 응답 거절 | 부분 응답 전용 명시 상태 없이는 화면 도달 불가. 기존 verified 가드 완화 금지 |
| `FE/lib/api/minute-control.ts:14,30,36,38`, `GW/handlers/minute_control.go:99–105,172–179`, `market_chart_series.go:95–98,153–178` | FE는 호출별 UUID·첫 반환 때 취소 listener 해제, GW는 동일 ID 재등록 거부·응답 뒤 stop. flight.users는 현재 HTTP 호출자 수이며 반환 때 감소; 작업 context도 발주 호출자 소유 | 기존 논리 소비자 수명이 있다는 가정 폐기. §3.3에서 새 화면 옵션에 필요한 획득/소비자 수명을 명시하고 W2/W3 직접 제어 파일을 소유 |
| `FE/lib/api/overseas-market.ts:1539–1541`, `LIVE/us.ts:318–321` | 분봉 desk는 promise 캐시를 우회하고 공통 minute read를 사용 | 새 제어도 우회를 유지. 정상 일봉 promise 캐시를 변경하지 않음 |
| `CORE/history_cache/mod.rs:728–886` | Saved/anchor가 effective query를 줄이며 이후 overlap/rights·보정 재조회·pending backfill을 판단 | 준비/획득/최종화를 같은 실행으로 재개. finished에서 기존 read를 새로 호출해 공급자를 다시 걷지 않음 |
| `LIVE/minute-display-candles.ts:45–46,116–121`, `LIVE/indicators.ts:115–129` | 세션 미완주면 추정만 생략. 실제/공식 행의 지표는 별도 행 증거·연속성으로 계산 | finished complete=false의 실제 행/지표 일괄 삭제 금지 |
| `LIVE/forming-render.ts:77–89`, `DeskChartPanel.tsx:775–779` | 현재 캔들 렌더 타입은 OHLC 필수 DeskCandle. 없는 분을 미완주 투영이 만들지 않음 | 가격 없는 whitespace는 렌더 DTO에서만 표현, 공식/지표 배열과 분리 |
| `FE/lib/api/chart-series-state.ts:40`, `LIVE/chart-projection.ts:141` | incomplete는 실패로 throw. 일반 patch의 indicators 기본 계산, `officialCandles ?? rows` fallback 존재 | 정상 부분 응답과 실패한 refresh를 구분하는 공통 계약이 필요. 일부 플래그 제거만으로 우회 금지 |
| `LIVE/minute-display-candles.ts:45`, `DeskChartPanel.tsx:368,374,889` | UC-5는 complete 세션만 추정. panel은 과거 공식행 병합 후 지표를 재계산하고 공식행을 live 입력에도 사용. 과거 요청은 팬/휠 뒤 실행 | 초기 continuation과 과거 끌기를 분리. panel 재계산·틱 소비자에도 부분 상태 가드 필요 |
| `CORE/history_cache/revalidation.rs` `acquire`·`splice` | PRIORS는 15분 메모리 관측, periodic tail과 prior 연결·보정. 현재 저장 조건이 새 부분 상태를 알지 못함 | 진행 중 획득을 재검증 prior로 발행하지 않음. periodic/tail과 오래된 페이지 continuation을 혼용하지 않음 |

이전 문서(주 작업본 읽기만): `docs/jobs/todo/wts-kr-entry-20261101/PLAN-W7-lease-r2.md` §2~§3·§6은 owner 대기/공급자 임대/응답 대기 구분과 원마감 유지, 임대 병행화 조건을 명시한다. `PLAN-W8.md` §3은 주식 선표시·RS 후속의 세대 가드와 진단 시각 보존을 설명한다. 이번에는 임대 수·송신 간격·우선순위·HTTP/2를 바꾸지 않는다.

`docs/jobs/todo/wts-service-inventory-20261103/release-k6-r2-evidence/review-FIRSTWIN.md`는 1680행·재귀 seed 설계와 과거 prepend 보존을 통과시켰으나 지연 단축 자체는 미입증으로 구분한다. 같은 폴더 `review-TTFB.md`는 공통 캐시로 반복 요청을 줄였고 최초 공급자 획득은 잔존한다고 명시한다. 기존 검수 통과를 이번 점진 표시 승인으로 확대하지 않는다.

주의: 이 worktree에는 기존 gitignored `docs/jobs/todo`가 없었다. 위 과거 문서는 주 작업본 절대 경로 `/home/better0101/projects/mytradingdesk/mytradingdesk/docs/jobs/todo/`에서 읽었다. `.qa-walk`는 이 작업본 및 주 작업본에서 확인하지 못했고, 이름을 추정해 명령을 만들지 않는다. 대량 출력 일부는 잘렸으므로 필요한 계약·차단 표·직접 소비자는 좁은 범위로 다시 읽었다. 보관물 전체 조사나 원시 측정 증거의 전수 확인을 주장하지 않는다.

## 3. 공통 API와 획득 수명

### 3.1 최소 연결

새 범용 job 서비스·상시 worker·추가 브로커 API는 만들지 않는다. 기존 차트 GET과 내부 `/api/history-cache`에 **선택적 화면 획득 옵션**을 붙인다. 구 클라이언트·공식 소비자는 옵션 없이 기존 완주 응답을 받는다. 미장만 켜는 feature flag를 만들지 않고, 국장·미장 분봉 데스크의 최초 획득 adapter 모두 동일 옵션을 사용한다. 시장별 차이는 기존 provider 파서·커서와 달력/세션 입력뿐이다.

외부 GET 입력 제안: `acquisition=first_page_v1`, 이어받기는 같은 경로·같은 원요청 식별에 `continuation=<opaque token>` 추가. 무제한 page_limit은 외부에 노출하지 않는다. 내부 `chartSeriesRequest`·Rust `HttpRequest`에 `display_acquisition` 선택 필드를 추가한다. start/continue 및 토큰을 전달하며 기존 `desk`는 US wire 범위 adapter로 남긴다. KR도 새 옵션으로 같은 획득 분기에 진입한다. 일봉·주문·워치봇 API의 옵션 사용은 입구에서 거부한다.

화면 응답에 공통 `chart_acquisition` envelope를 추가한다. 제안 형태는 다음과 같다(새 계약 예시, 현재 구현 아님).

```json
{
  "contract": "minute_first_page_v1",
  "state": "partial",
  "acquisition_id": "opaque",
  "revision": 1,
  "continuation": "opaque-next",
  "api_authority_before": 1790000040,
  "request_generation": 123,
  "deadline_ms": 1790000060000,
  "provider_calls_total": 1,
  "display_rows": [],
  "observation": null
}
```

- `state`: `partial / finished / failed / expired`. `finished`는 이번 조회의 기존 중단 규칙까지 도달했다는 전송 상태다. **UC-2 complete와 동의어가 아니다.** 날짜 하한으로 끝난 조회는 finished여도 세션 pagination_complete/complete=false일 수 있다. 해당 세션의 UC-5 추정은 허용하지 않지만 기존 실제 행의 공식·지표 자격은 그대로 평가한다.
- partial의 `display_rows`: 공급자 실거래 1분 응답을 기존 라벨·좌표·수치·세션 검증으로 정규화한 표시 전용 행. 원래 `Bars`·`officialCandles`·확정 영수증 배열은 비워 둔다. observation이 있으면 complete/pagination_complete=false를 보존한다. `verified=true`, healthy, 저장 완전성을 부분 허용 수단으로 쓰지 않는다.
- finished는 누적 원문으로 기존 최종 renderer/UC-5 입력을 재생성하고 정상 응답과 함께 보낸다. continuation=null. US는 기존 실제 행 입력, KR은 기존 코어가 허용한 별도 공식 배열 입력을 보존하고 행별 증거·연속성·seed 규칙으로 지표를 복원한다. 세션별 UC-2 complete/pagination_complete는 UC-5 추정 허용을 판정하며 전체 공식 배열·지표의 추가 스위치로 쓰지 않는다. `provider_calls_total`은 같은 획득의 누적값이며 회차별 추가량과 구별한다.
- failed/expired는 보존된 부분 행을 성공 행으로 덮지 않는다. 부분 화면 유지 가능 여부와 오류를 전달하고 공식 입력은 계속 비운다. 정상 empty는 provider 끝 증거가 있을 때만 기존 “거래 없음 또는 미제공” 의미로 끝내며, 빈 1쪽만으로 세션 전체 무거래를 선언하지 않는다.

옵션을 요청한 신 클라이언트에만 정상 partial을 HTTP 200과 위 envelope로 보낸다. 이는 전송 성공이며 시계열 완전성 승인이 아니다. 기존 legacy 응답의 candles/verified 필드에 부분 객체를 끼워 넣지 않는다. 잘못된 토큰/범위는 400, 사라진 상태/마감은 410과 짧은 기계 상태로 구별하고 공급자 실패는 기존 실패 의미를 유지한다. 내부 코드·HTTP 번호·토큰은 화면 문구에 노출하지 않는다. continue의 내부 as_of/control은 서버 보관 원본에서 검증·복원하며 새 현재 시각으로 바꾸지 않는다.

### 3.2 서버 상태와 커서 재사용

한 좌표의 기존 owner 아래, 유한 메모리 획득 상태 하나를 둔다. `MinuteCursor`의 provider별 표현과 Batch·파서·단일 송신 함수는 재사용하되 **정상 쪽 분할**과 **timeout 복구**의 재개 목적을 타입/호출부에서 구별한다. 기존 MINUTE_PROGRESS의 느슨한 좌표 키에 데스크 token을 얹지 않는다. 표시 획득 ID·준비 상태·누적 관측·소비자 연결·다음 응답 스냅샷을 기존 진행 보관과 함께 유한 저장하며 디스크·Redis·원장에 직렬화하지 않는다.

획득의 불변 결속값: 서버 data root/endpoint, 시장·종목·축·세션·주기·조정, from/to·days/includeToday·limit, 원 as_of·B0, 달력/세션/종목 identity 세대, 서버 획득 owner/request·원마감, 누적 호출 수, 다음 커서와 중복 경계 행, 마지막 응답 revision. 외부에는 임의 경로·raw LS continuation key를 주지 않고 불투명 토큰만 보낸다. 소비자별 token은 검증된 웹 세션 owner·원 control·request_generation에 추가 결속하며 다른 scope/사용자의 토큰 재사용은 거절한다. 서버 내부 데이터 공유와 외부 token 권한은 구분한다(§3.3). 토큰을 URL/본문 로그에 기록하지 않는다.

1. start는 기존 캐시를 먼저 확인한다. 유효한 **완료 응답** 적중이면 기존 응답으로 끝내며 추가 호출하지 않는다. 미적중이면 기존 read의 준비 단계를 한 번 실행해 원 범위·Saved 스냅샷·anchor·pending_before·effective query 및 누적 calls=0을 보관하고 그 query의 최신 1쪽만 요청한다. 저장본 때문에 원요청의 이전 날짜를 생략하던 국장 경로도 그대로 유지한다. LS qrycnt=500은 유지한다. KIS는 기존 한 쪽 크기를 쓰고 500으로 바꾸지 않는다.
2. 첫 쪽 파싱·수치·세션 검증 후 실제 종료 신호/기존 종료 조건을 먼저 판정한다. 첫 쪽만으로 추가 송신 없이 기존 최종화까지 끝나면 finished, 남은 페이지나 기존 보정/백필 단계가 있으면 **다음 cursor/실행 단계를 갱신한 뒤** partial을 돌려준다. 현재 LS page_limit 분기는 cursor 갱신 전이므로 위치/반환 구조를 바꿔야 한다. 최초 빈 cursor를 저장해 첫 쪽을 다시 읽는 구현은 금지한다.
3. 화면이 partial envelope를 현재 세대에 수락한 뒤 **행 수와 관계없이 같은 획득의 continue를 1회 자동 호출**한다. 실제 행이 있으면 먼저 적용해 첫 렌더를 막지 않는다. 빈 첫 쪽이나 N분 집계 보류도 continue를 실행하며 KIS 일자 외부 루프에 남은 이전 날짜를 이어간다. continue는 남은 원 범위 전체를 기존 직렬 속도·총 호출 상한 안에서 걷는다. 성공 경로는 HTTP 2회면 충분하다. 매 공급자 페이지마다 브라우저 왕복·폴링을 추가하지 않는다.
4. 정상 continuation은 보관한 준비 상태·누적 관측·누적 calls와 정확한 next cursor(LS key/date/time 및 KIS at/boundary·일자 외부 루프 위치)에서 이어간다. **head 재조회 0회**. KIS 기존 페이지 경계 중복행 비교·LS 반복 cursor/파싱 검사는 그대로 유지한다. timeout 복구용 head recheck 경로는 기존 기능으로 남기며 정상 분할에 사용하지 않는다.
5. 누적 관측의 first_page_requested_at·B0·requested_start_date는 최초 값을 유지한다. 소비자 request_generation은 각 소비자의 최초 값을 유지해 응답 envelope에 결속하며 공유 획득의 세대로 덮지 않는다. 재개 시 truncated는 그 획득이 아직 중단됐다는 상태이며, 마지막 정상 수신에서 전체 연결·파싱 성공과 원래 end signal을 확인한 경우에만 최종 결과에 미절단 상태를 기록한다. end signal 없이 floor만 도달하면 complete는 false다. 다른 획득의 end signal을 가져오지 않는다.
6. revision별 응답을 짧게 보관해 같은 token 중복·HTTP 응답 유실 시 같은 응답을 재전달한다. 동시에 온 continue는 같은 in-flight future/owner 결과를 기다리며 **같은 page를 다시 송신하지 않는다**. 건너뛴 revision/다른 입력은 거절한다. start 중복도 같은 논리 범위의 공통 flight로 합친다.
7. `MAX_BARS=2048`는 기존 저장 봉 한도이며 누적 원문 페이지 한도가 아니다. 원문을 2048행에서 잘라 완주로 표시하지 않는다. W1에서 기존 허용 요청 범위·provider별 쪽 최대 행/바이트·누적 MAX_CALLS=128·동시 획득 수를 근거로 획득별/전체 메모리의 유한 상한과 검사 위치를 확정한다. 진입에서 용량을 예약하고 다음 페이지/누적 확장 전 검사한다. 정상 허용 범위를 조용히 축소하지 않으며 상한 초과는 명시적 용량 거부(failed), 성공/finished/complete로 변환하지 않는다. MAX_FILES는 저장 파일 상한으로 유지한다. 수명은 원 요청 deadline 이내로 한정하고 active 획득을 용량 때문에 중도 eviction 후 자동 재시작하지 않는다. 여유 없으면 송신 전에 실패한다. finished 응답 재전달도 짧은 원 수명에 한한다. 코어 재기동·상태 유실은 expired이며 자동 처음부터 재조회하지 않는다.
8. 남은 획득 뒤 보관한 동일 실행의 최종화 단계를 끝내야 finished를 반환한다. 기존 normalize/overlap/rights/health/save·pending backfill 판단을 그대로 실행하고, 기존 read/fetch를 처음부터 다시 시작하지 않는다. 원래 overlap/rights 보정 재조회나 pending backfill이 필요한 분기는 구/신 모두 같은 분기·누적 호출 상한으로 비교한다. 중단·재개를 위해 별도 캐시 체계를 만들지 않는다.

커서의 브라우저 왕복 뒤 유효성은 현행 코드만으로 입증되지 않았다. 구현 첫 단위에서 실제 coordinator mock의 next key·KIS 경계행 전달을 확인하고, 허가된 개인 환경 GET 표본으로 짧은 중단 뒤 계속 조회가 유효한지 검증한다. 무효 cursor를 head 재조회로 덮는 보정은 채택하지 않으며, 실패하면 이 설계의 차단 쟁점으로 총괄에 반환한다.

### 3.3 원마감·취소·동시 요청

새 20초/15초 예산을 이어받기마다 부여하지 않는다. KR control의 시작+20초·서버 page 마감과 US all-sessions의 기존 control 또는 최초 core 획득+15초 한도(제어 시 500ms 여유 포함)를 **start 시 절대 deadline으로 고정**한다. FE timeout은 원 시작부터 남은 시간만 쓴다. 시작/이어받기 합계 MAX_CALLS=128, validation lane/기존 TR 합산 한도·송신 간격·한 페이지 1물리시도도 그대로다.

**C1의 기술 결정: 획득 소유자와 소비자 control을 분리한다.** 현행 FE·GW·core는 모두 HTTP 반환을 종료로 보므로 화면 옵션에서 세 계층을 함께 연결한다. 현행 `flight.users`는 HTTP 호출자 수이지 살아 있는 구독 수가 아니며 이를 그대로 수명 기준으로 쓰지 않는다.

- FE `minute-control.ts`는 논리 획득 한 번에 UUID·anchor 기반 원 control·AbortSignal·절대 deadline을 만들고 start/continue에 같은 값을 보낸다. partial 반환은 timeout/취소 listener 정리 사유가 아니다. finished/failed/expired/cancel에서 한 번만 정리하며 대기 중 취소도 서버로 보낸다. 재개 때 새 `readMinuteHistory`로 UUID/startedAt을 다시 만들지 않는다.
- GW `minute_control.go`는 검증된 owner/request의 기존 entry를 **해당 획득 token·예상 revision·원 입력이 일치하는 continue/응답 재전달에만** 재사용한다. 일반 중복 start 등록 거부·범위/웹 세션/control 불일치 거부는 유지한다. partial에서는 `e.stop()`하지 않고 소비자 entry를 남긴다. 단순 HTTP 연결 종료는 소비자 이탈이 아니며 명시 취소/원마감이 이탈이다.
- GW 공통 flight는 데이터 결과 키가 같은 호환 요청을 하나의 **서버 소유 획득**에 연결한다. 내부 획득 owner/request와 실행 context는 첫 HTTP 소비자와 독립적으로 고정하며, 연결된 소비자 control 목록을 별도 관리한다. 원마감은 첫 start에서 정한 위 시장/provider 기존 예산의 절대 시각이고 이후 소비자가 붙어도 연장하지 않는다. 각 소비자는 자기 원마감/AbortSignal도 그대로 지키며 더 먼저 끝나면 이탈한다. 첫 발주 소비자가 취소돼도 서버 소유자를 교체하거나 시작 시각을 바꾸지 않는다.
- 동일 데이터 결과 키·유효한 기존 권위 검사·endpoint/root·범위·세션/identity 세대가 맞는 요청은 control이 달라도 붙여 기존 동시 캐시 공유를 유지한다. 각 소비자는 자신의 웹 세션/control/token/revision/화면 세대로 검증하고 공유 결과의 원 as_of·B0를 그대로 받는다. 다른 세션의 token을 재사용시키거나 request_generation까지 같아야 한다는 이유로 정상 동시 요청을 별도 공급자 걷기로 쪼개지 않는다. 원래 캐시도 재사용할 수 없는 다른 scope/권위는 별개다. 완료 결과 키에서는 신규 획득 옵션/token/revision을 제거하며 제어 상태 키와 섞지 않는다.
- core `control.rs`도 같은 획득의 start/continue 재진입을 허용하되 원마감·revision 검증을 유지한다. 내부 획득 entry와 소비자 연결을 GW와 일치시킨다. KIS `internalMinute`/send barrier는 서버 획득의 살아 있는 entry를 찾으며, 첫 HTTP/소비자가 끝났다고 닫힌 entry를 전달하지 않는다. 페이지 실행은 continue HTTP에서만 하며 partial 사이에는 worker 없이 상태·소비자 연결만 생존한다. 실행 중 그 HTTP를 보낸 소비자가 이탈해도 남은 소비자가 있으면 서버 획득 context로 동일 future/응답을 공유하고 새 공급자 호출을 만들지 않는다.
- cancel은 해당 소비자의 재진입/송신 gate를 닫고 core에서 소비자 연결 해제를 확인한 뒤 기존 cancel ACK를 보낸다. ACK 뒤 **그 control의** 추가 송신 0이다. 다른 소비자가 있으면 공급자 작업은 서버 획득 entry 아래 계속되며 취소자의 control로 송신하지 않는다. 마지막 소비자 이탈은 공유 gate 폐쇄·실행 future 종료·permit 반납 및 core ACK까지 확인한다. 확인 전 ACK를 성공으로 만들지 않는다. 원 획득 deadline은 남은 소비자가 있어도 전체 종료한다. 기존 옵션 없는 제어 경로는 유지한다.

| 사건 | 소비자/획득 전이 | 공급자 송신·정리 |
|---|---|---|
| start·완료 캐시 없음 | 소비자 등록/연결 → 서버 획득 executing | 호환 동시 start는 같은 첫 쪽 future/응답 공유 |
| 첫 partial 반환 | 소비자는 attached 유지, 획득 partial-idle | HTTP users=0이어도 삭제하지 않음. worker/후속 선행 송신 0 |
| 동일 control continue | 웹 세션·원 control·token/revision 확인 → executing → finished/failed | 중복 continue는 동일 future/응답, 재등록 거부로 막거나 페이지 재송신하지 않음 |
| partial 사이 소비자 취소/개별 마감 | 그 소비자 detached, 다른 소비자는 attached | 남아 있으면 상태 보존. 첫 발주자 이탈도 같은 규칙 |
| 마지막 이탈/원 획득 deadline | cancelled/expired, 모든 gate 폐쇄 | idle은 즉시 폐기, executing은 종료·permit 반납 확인. 이후 continue 거부/송신 0 |
| finished/failed | 소비자 종료·FE listener/타이머 해제, 획득 종료 | 새 송신 0. 응답 유실용 재전달만 원마감 이내 유한 보관 |

최초 획득 중 해당 chart scope의 periodic·reconnect 재조회·과거 끌기는 기존 요청과 겹쳐 시작하지 않는다. active 획득에 붙거나 완료 뒤 사용자 의도 한 건만 처리한다. 자동 catch-up 전체 조회를 추가하지 않는다. 다른 scope 요청은 독립적이다. 세션 인스턴스/거래일/달력 권위가 바뀌면 현재 사용 권한과 토큰을 철회하고 늦은 응답을 버린다. 같은 거래일의 이미 완주한 전 세션 분봉은 보존한다. 새 scope의 다음 정상 요청은 별개 획득으로 계수한다.

## 4. 캐시·완주·화면 소비

### 4.1 캐시와 공식 저장 경계

- GW `serveChartSeriesCached`의 **완료 결과 캐시**와 진행 중 응답 전달을 구분한다. partial/failed/expired는 기존 20초 정상 결과 캐시에 넣지 않는다. 단순 flight gate 직렬화만으로는 partial 뒤 다음 대기자가 start를 다시 보낼 수 있으므로, 획득별 현재 응답/continuation을 함께 공유한다.
- 최초 요청의 기존 캐시 적중과 finished 응답의 재사용은 기존 분 경계·valid_until·future as_of 검증을 그대로 쓴다. continuation identity는 현재 분으로 새 키를 만들지 않고 B0/원 scope에 붙는다. 분 경계가 지났다는 이유로 획득을 처음부터 반복하지 않는다. 현재 표시 권위 만료와 획득된 과거 행 보존은 구분한다.
- FE `overseas-market.ts`의 분봉 desk 요청은 이미 promise 캐시를 우회한다(:1539–1541). 새 공통 획득 제어도 이 우회를 유지하고 partial을 완성 series로 캐시하지 않는다. 정상 일봉 promise 캐시는 변경하지 않는다. KR·US adapter는 wire decode만 맡고, 최초 적용→continue→후속 적용은 `useDeskLiveData`의 공통 경로 한 곳에서 수행한다. 두 UI의 공유 mirror는 sync 생성 경로로 반영한다.
- `history_cache` 공식 Saved·health·buy block·continuity·verified_no_trade 규칙은 바꾸지 않는다. 부분 표시 분기는 normalize/save 이전에 분리하여 `Bars:[]`로 반환한다. KIS는 기존 공식 요청이 같은 자료를 필요로 하더라도 partial을 저장하지 않고, 동일 read 실행이 finished에 도달한 뒤 보존한 Saved/anchor/effective query·관측을 기존 normalize/expected/health/save 최종화에 전달한다. finished는 저장 허가가 아니며 기존 가드 통과가 필요하다. 최초 준비·fetch를 재실행하지 않는다. US all-sessions는 완주 후에도 observation-only다.
- `revalidation::PRIORS`·UC-4 splice에는 partial을 등록하지 않는다. 진짜 complete한 관측만 기존 규칙으로 재사용한다. 부분 조회의 end signal·B0를 periodic tail의 권위로 바꾸거나 공급자 최신 시각을 추정하지 않는다. provider_as_of=null 및 provider_asof_unknown 유지.

### 4.2 부분 표시와 지표

| 상태 | 가격/시간축 | UC-5/지표·소비자 |
|---|---|---|
| 첫 요청 전 | 기존 로딩 상태 | 이전 다른 종목의 값 재사용 금지 |
| partial·적격 실제 1m 행 있음 | 실제 받은 봉을 시간순으로 즉시 그림. 빈 분은 시간축 자리만 남기고 공백. 짧은 상태 “불러오는 중”. 전체 차트를 가리는 덮개 없음 | 무거래 추정 0, officialCandles 명시적 빈 배열, MA/RSI/seed 필요 지표와 관련 값 null/“계산 중”. 공식 입력과 live 누적 seed로 사용 금지 |
| partial·N분 | 기존 공식 native 봉이 아니라 1m에서 만들 경우, 증거 없는 N분 OHLCV는 만들지 않음 | 이번 최소안은 완주 전 자체 N분 집계를 보류. 임의 최근 500행의 N분 합산으로 첫 표시를 채우지 않음 |
| finished·기존 종료 규칙 도달(세션 일부/전체 complete=false 포함) | 누적 관측과 동일 Saved/공식 입력으로 기존 최종 투영, 최신 visible 창 유지 | US의 실제 행·KR의 별도 공식 배열 등 기존 행별 자격·연속성·seed로 지표 복원. UC-2 미완주만으로 공식 배열/지표 일괄 비우기 금지. UC-5는 세션별 4조건을 모두 만족한 창의 첫 체결 뒤·완주 구간 안만 수평/0 추정. OHLC “-”, 혼합 N분 “추정 분 포함” |
| failed/expired·전송 중단 | 얻은 부분 실제 행은 현재 종목의 참고로 유지하고 짧은 “일부 구간 자료 없음” 또는 “조회 실패” 상태 | 불명 공백을 무거래로 채우지 않음. 신규 중단 획득은 지표 보류·공식 입력 0. 기존 종료 규칙에 도달한 finished와 구분하며 부분을 정상 empty/0으로 바꾸지 않음 |

N4의 시간축 자리는 UC-5 수평/0 봉과 별개다. partial의 받은 실제 행 사이에서 기존 세션 입력으로 확정 가능한 분 격자에만 `{time}` whitespace를 만들고 가격·OHLC·거래량 값은 넣지 않는다. 아직 받지 못한 과거 전체를 슬롯으로 생성하지 않는다. 현행 `minuteDisplayArrays`와 `DeskRenderCandle`은 이를 지원하지 않으므로 W3에서 `LIVE/types.ts`의 전달 상태·`forming-render.ts`의 렌더 전용 시간 슬롯과 `DeskChartPanel.tsx`의 candles/volumes setData·crosshair·행 수/visible 범위 소비를 연결한다. 슬롯에는 OHLC/거래량을 만들지 않고 hover는 `-`와 진행/미확인 상태를 사용한다. 슬롯은 DeskCandle/officialCandles·지표·live seed에 넣지 않고 첫 봉 양수 count나 UC-5 추정 수로 세지 않는다. finished는 같은 시각을 기존 실제/허용 추정 행 또는 미확인 공백으로 재투영하며 팬·줌을 보존한다.

`chartSeriesFailed`의 일반 incomplete→실패 계약은 유지한다. 검증된 `minute_first_page_v1` partial만 별도 명시 전이로 받아 실제 행을 그리며, 실패한 refresh의 잘린 배열을 받아들이는 예외로 확대하지 않는다. 기존 정상 UC-5 무거래 칸을 “일부 구간 자료 없음”으로 가리는 동작도 추가하지 않는다.

공통 상태에 획득 상태/지표 준비 여부를 전파하고 `buildChartSeriesPatch` 기본 계산, `projectChartIndicators`, panel의 과거 공식행 병합 재계산 및 `officialCandles ?? rows` fallback을 모두 확인한다. 부분 rows를 render 전용으로 두고 partial/중단 상태 동안 명시적 빈 공식 배열·null 지표를 유지한다. partial/중단 상태에서는 과거 행이 있다고 부분 seed 계산을 다시 켜지 않는다. finished 후에는 기존 가드가 허용한 실제/공식 행만 지표 입력이며, UC-2 세션 complete와 새로 동일시하지 않는다. 전략·백테스트·워치봇은 해당 화면 envelope를 소비하지 않는다.

WS는 B0 이전 API 관측과 B0 이후 socket 권위를 혼합하지 않는다. 부분 행은 기존 완전한 API prefix/당일 OHLCV 시드로 등록하지 않고, 이미 정상 권위가 있는 독립 시세·테이프는 기존 경로를 유지한다. 완주된 정상 관측에 한해서 기존 `api-socket-tail` 연결 가드를 다시 통과시킨다. 브라우저 접속 시점 틱으로 부분 OHLCV를 완성하거나 session 전체 집계라고 표기하지 않는다.

`useDeskLiveData`의 requestGeneration·scopeCurrent·responseStillCurrent·AbortSignal을 start와 continue에 공통 적용한다. complete 적용은 같은 acquisition_id·scope·원 세대의 더 큰 revision만 허용한다. 종목/주기/세션 전환 뒤 이전 응답을 버린다. 첫 봉 도착 때 한 번 초기 visible 범위를 잡고 뒤의 prepend/워밍업 적용에서는 사용자 팬·줌을 보존한다. 초기 이어받기를 `getDeskHistorySeries`의 before 기반 새 조회로 대신하지 않는다.

## 5. 계약 영향과 정확한 개정 제안

**의미 무변경:** 규칙13 절대 epoch·명시 존, 규칙14~16 선택 scope·서버 활성 세션·전 세션 이력, UC-2 4조건/실제 공급자 종료, UC-5 추정 자격·OHLC “-”·지표 제외, 규칙17-2 공식 집계 결손 금지, D/W/M/Y·오늘 D 표시 합성 예외, 공식 저장·주문 보호. `project-contracts.md`에는 UC-2라는 독립 제목이 없고 규칙15의 미장 오늘 표시와 4조건, UC-5 단락 및 실행 코드에 나뉘어 있다. 이 사실을 UC-2 부재로 해석하지 않는다.

**문구 추가 필요:** 규칙17-1의 “접속 시점 틱으로 당일 봉 조립 금지/완전 OHLCV”와 부분 날짜 표시 금지의 해석이 충돌하지 않도록, 제품 구현 전에 총괄 정본화할 때 다음 두 문단을 `docs/project-contracts.md`에 추가한다. 이 초안 작업에서는 계약 원본을 편집하지 않는다.

규칙17-1 마지막에 추가할 원문 제안:

> **분봉의 점진적 표시 예외:** 화면의 첫 분봉 표시를 위해 같은 공급자 조회의 일부 페이지에서 받은 실제 1분봉을 표시 전용 부분 객체로 먼저 보일 수 있다. 이 객체는 완주한 시계열·당일 전체 OHLCV·공식 봉이 아니며 짧은 진행 상태를 표시한다. 같은 원요청·세션·시각 권위에 결속된 이어받기가 끝나기 전에는 무거래 분을 추정하지 않고 공식 지표·전략·백테스트·워치봇·저장·원장·라이브 누적의 시드 입력으로 쓰지 않는다. 실패·만료는 미확인으로 남기며 부분 획득으로 새로운 세션이나 현재 사용 권위를 만들지 않는다. 이 허용은 국장·미장 공통이고 분봉 화면에만 적용한다.

규칙17-2 UC-5 단락 바로 뒤에 추가할 원문 제안:

> **부분 획득과 API 완주 증거(UC-2·UC-5):** 부분 페이지는 `pagination_complete=false`·`complete=false`이며, 원래 조회의 종료 조건에 도달한 전송 완료도 공급자 종료 신호를 대신하지 않는다. 원요청의 페이지가 빠짐없이 연결되고 기존 provider별 정상 종료 증거(LS 종료 신호, KIS의 기존 경계 중복 종료·일자 루프 완료 등)·세션 개시 도달·공급 공백 정책·파싱 조건을 해당 세션별로 충족한 경우에만 UC-5 추정 표시를 허용한다. 날짜 floor만으로 종료 증거를 대신하지 않는다. 전송이 기존 종료 규칙에 도달한 finished에서는 동일 누적 관측으로 기존 시장 공통 최종 표시 함수를 적용하며, 세션별 complete/pagination_complete와 별개로 기존 실제/공식 행의 증거·연속성·seed에 따른 지표 자격을 보존한다. partial 및 실패·만료로 중단된 신규 획득은 공식 배열·지표 입력으로 쓰지 않는다. 이어받기는 요청 범위·최초 권위 경계·원마감·누적 호출 상한을 유지하고 페이지 재조회나 새 조회를 숨겨 호출 총수를 늘리지 않는다. 1분봉에서 상위 분봉을 합성하는 기존 결손 금지와 UC-5의 좁은 표시 예외는 그대로다.

이는 UC-2를 “범위에 닿았으면 complete”로 바꾸는 개정이 아니다. 전송·화면 처리의 부분 상태만 명시한다. 규칙15의 오늘 D 합성 예외에는 **무변경**: 부분 분봉을 D prefix 합성에 재사용하지 않으며 기존 D 완주 조회를 이 기능으로 대체하지 않는다. `us-session-contract.json`·`domestic-session-contract.json`·공급 공백 정책의 시각·내용도 바꾸지 않는다.

## 6. 구현 단위·검사·회수 순서

모든 구현은 총괄의 정본화·별도 발주 뒤 같은 작업 묶음의 지정 worktree에서 한다. 아래 소유 범위는 발주 제안이지 지금의 제품 편집 권한이 아니다. 구현 배정은 Claude, 계획 검토는 Astra, Sol 구현 정식 검수는 별도 Sonnet이다. 공용 파일에 걸치므로 **기본 순차 진행**한다. 병렬로 할 수 있는 것은 계약 동결 뒤 파일을 공유하지 않는 읽기/격리 증거 준비뿐이며 별도 담당을 자동 호출하지 않는다.

| 단위 | 소유 파일·변경 범위 | 최소 검사·완료 조건 |
|---|---|---|
| W1 공통 부분 획득·정확한 커서 재개 | `CORE/history_cache/provider.rs`, `mod.rs`, `control.rs`, 필요 시 같은 폴더의 작은 `display_acquisition.rs`; `chart_observation.rs`; 직접 시험. Saved/anchor/effective query·누적 calls를 포함한 read 재개와 유한 메모리 상한. 위 계약 문구·새 화면 DTO 문서. 용량 거부 시 저장0·성공/완주 표시0을 직접 검사한다. provider adapter 안의 KIS/LS cursor 형식만 다름 | 두 provider의 첫1쪽→동일 next cursor→완주, old/new 누적 호출 동일, 원 B0 유지. 실제 end signal 없이 floor 종료 complete=false, 저장0 확인. control original lifetime·cancel ACK 뒤 송신0. 정확한 next cursor mock 및 허가된 조회 표본의 cursor 유효성은 W1 미래 필수 게이트(현재 미실행), 무효를 head 재조회로 숨기지 않음. Saved로 이전 날짜 조회를 생략하는 국장 표본 1개에서 old/new query·calls·최종화 동일 확인. W1 검수는 core 범위이며 FE/GW 수명 연결 통과를 뜻하지 않음 |
| W2 게이트웨이 전달·flight·결과 캐시 | `GW/handlers/minute_control.go`·`minute_control_test.go`의 직접 제어 시험, `market_chart_series.go`, `market_history_cache.go`, `market_overseas_chart.go`, 국장 분봉 ingress의 직접 옵션 연결 파일; `CORE/ls_overseas_chart.rs`, `history_cache/minute_display.rs`, `revalidation.rs`의 필요한 소비 지점 | partial은 실패/healthy로 오분류하지 않고 전달, 정상 결과 캐시 적재0. 같은 revision 재요청·동시 소비자에서 provider 호출 증가0. finished 기존 decoder·UC-5 메타데이터 유지. 부분 PRIORS 등록0. 같은 control start→partial 반환→continue 성공, 내부 KIS send barrier entry·응답 사이 cancel ACK 확인. 소비자 연결과 서버 획득 수명을 HTTP users와 분리하고 W3와 연결 검수 |
| W3 공통 데스크 선표시·후속 적용 | `FE/lib/api/minute-control.ts`·`minute-control.test.ts`의 직접 수명 시험, `FE/lib/api/{market,overseas-market,chart-observation,chart-series-state}.ts`, `LIVE/{types,kr,us,useDeskLiveData,chart-projection,minute-display-candles,forming-render}.ts`, `DeskChartPanel.tsx`의 직접 소비 지점. 필요 시 공통 API DTO/helper 작은 파일1개. chart-request 값은 불변 | 2쪽째 deferred 상태에서 첫 실제 봉 적용. 공식 배열0·지표 null·추정0, finished 뒤 세션 complete=false를 포함한 기존 실제/공식 배열·MA/RSI 동일. 가격/거래량 없는 슬롯을 실제/추정/지표 입력과 구분. FE 분봉 캐시 우회 유지·일봉 캐시 불변. 동일 UUID/AbortSignal/deadline start→continue와 응답 사이 취소를 GW/core 연결로 확인. 구 세대 후속 버림·팬 보존·실패 후 부분 유지. 일반 incomplete refresh는 기존 실패 의미 유지. 공유 frontend mirror는 sync로 생성하고 두 소비자 타입 확인 |
| W4 묶음 검수·개인 환경 전/후 인수 | 지정 격리 worktree의 보고·로그·캡처, 기존 `tests/e2e/specs/wts-krus-chart-view.spec.ts`/`desks.desktop.spec.ts` 및 support를 최소 확장 | G1~G6 대조, 실제 GET+첫 렌더 전/후 사진, 무거래 hover “-” 및 전체 가림 없음. 구현 diff와 입력 고정. 통합·반영·출고는 총괄 별도 판정 |

W1→W2→W3→W4. 총 미검수 5개 또는 실질 추가·삭제 800줄 중 먼저 도달하면 묶음을 닫는다. W1은 세션/제어·저장 경계이므로 800줄 미만이어도 국소 검사 안정화 시 정식 검수를 받고 의존 구현을 쌓는다. W2~W3는 검수 받은 계약에 의존해 진행하되 800줄을 넘기기 전에 후보를 고정한다. W2/W3 연결 검수는 FE 원 control 유지→GW 재진입/소비자 detach→core 공유 수명/send barrier까지 직접 대조한다. W1 core 검수로 이 통합 수명이 검증됐다고 확대하지 않는다. 커밋을 잘게 쪼개 상한을 회피하지 않는다. 제품 원본을 검수자가 수정하지 않는다.

최소 반례는 기능별 조합 나열 없이 다음 묶음으로 제한한다.

1. **정상 2쪽 연결 1개씩(LS/KIS) + Saved 국장 표본 1개:** 두 번째 쪽을 지연시켜 선표시 관찰, 정상 경계 중복 1행과 원 끝 증거를 포함. old/full과 new/chunk의 최종 행·호출·증거가 같고 첫 부분 저장0. 같은 fixture를 FE/GW/core 제어에 연결해 start 응답 뒤 동일 ID/control로 continue 성공과 재전달·동시 continue의 추가 송신0을 확인한다. 국장 Saved/anchor가 있어 이전 날짜 조회를 생략하는 기존 표본 1개를 선정/재사용해 effective query·누적 calls·최종 결과를 구/신 비교하고 finished 재-fetch0을 확인한다. 기존 보정 분기의 유효 증거는 재사용한다.
2. **UC-2/C2 floor 반례 1개:** 계속 응답이면서 floor에 닿아 finished이나 complete=false. 기존 `us_chart_observation::tests::uc2_four_conditions_and_first_page_boundary`를 재사용해 실제 행/추정/지표 배열까지 연결한다. 같은 세션·B0 이전 6000,6060,6120,6180,6240의 confirmed/final 실제 5행, close=100,101,102,103,104를 넣어 구/신 모두 실제/official 5행·UC-5 추정0·마지막 MA5=102를 확인한다. 이는 현재 소스 논리 반례이며 실행 통과 주장이 아니다. 기존 floor 종료와 세션 일부 미완주 결과를 G4 비교에서 제외하지 않고 실제/공식·추정·지표 배열을 대조한다. 기존 긴 seed fixture의 RSI 동등성도 재사용한다. 끝 증거 위조·truncated 무조건 해제 및 finished 지표 일괄 null 회귀를 탐지한다.
3. **동일 2쪽 fixture의 수명 반례:** partial 응답 사이 cancel→동일 control continue 거부/송신0, 원마감은 가상 시계로 같은 거부 확인. 서로 다른 control 소비자 A/B가 공유한 상태에서 첫 발주자 A가 이탈해도 B는 동일 획득·원마감·누적 calls로 끝나고 중복 송신0, 마지막 이탈은 ACK 전 future/permit 정리·이후 송신0. scope를 바꾼 늦은 finished 적용0도 기존 세대 가드를 재사용한다. FE/GW/core 직접 제어 시험을 연결하며 전체 제어 시험 복제·20초 실제 sleep은 추가하지 않는다.
4. **화면 지표·무거래 1개:** 실제 분 사이 빈 분을 포함해 partial에는 공백·지표 null, complete 뒤 수평/0 및 OHLC “-”, seed 포함 RSI가 구 경로와 동일. panel의 과거행 재계산도 partial을 우회하지 못함을 확인한다. N분은 같은 fixture의 3m 한 표본으로 미완주 자체 합성0과 최종 혼합표식 확인. N분 집계 보류 및 기존 빈 첫 쪽 fixture에서도 partial 수락 뒤 continue 정확히 1회·남은 일자 진행을 확인한다. 시간 슬롯은 OHLC/거래량 없음·공식/지표 입력0을 이 렌더 검사에 함께 넣고 별도 광범위 조합을 추가하지 않는다.

선정 검사 진입점(현재 존재 확인; 아래는 미래 실행 계획이며 이번 통과 증거가 아님): Rust `cargo test --offline --locked --bin core-engine-rust <실제 새 필터>` 및 기존 정확한 UC-2 필터, Go 바뀐 `./handlers`의 해당 `-run` 필터/필요 패키지 검사, FE의 실제 `.test.ts`를 `node --conditions=import --import tsx --test <선정 파일>`로 실행. `entry-load.test.ts`, `request-timeout.test.ts`, `chart-projection.test.ts`, `minute-display-candles.test.ts`, `api-socket-tail.test.ts`, `desk-history.test.ts`에서 영향을 받은 증거만 선정/재사용한다. 생성된 mirror는 직접 고치지 않고 `apps/open-trading-api/scripts/sync-frontend-shared.mjs`를 따른다.

제품 변경분에는 `docs/verification-guide.md`의 `tests/architecture` 검사와 변경된 시간/제어 코드의 해당 TZ suite를 적용하되 이전 유효 증거는 입력이 같은 범위에서 재사용한다. 개인 환경 반영은 최신 사용자 결정대로 바뀐 패키지 범위 검사·정식 검수 후, 실제 Docker 이미지 출고 후보의 `bash scripts/validate-all.sh --full`·브라우저/운영 필수 gate는 최종 출고에 이월한다. 문서만 바꾸는 이번 초안에 제품 빌드·전체 회귀·브라우저를 붙이지 않는다.

검사 기록은 `docs/agent-ops-guide.md` 방식으로 요구사항→소스 주변 원문→테스트 입력을 연결한다. 가능한 `python3 scripts/agent_ops.py run-test --task <승인 작업 JSON> --id <실제 검사 ID> --kind unit|browser -- <명령>`을 사용해 실행 명령·환경·입력 SHA·종료 코드·양수 선택 수·로그를 보존한다. 새 테스트 필터 이름·정확한 node ID는 실제 구현 뒤 확정하며 0건을 통과시키지 않는다. 기존 보고의 검사 통과를 변경된 소스에 자동 전용하지 않는다.

## 7. 측정·사진 계획

구현 전과 후 동일한 기존 Playwright 환경·viewport 1440·theme·개인 환경 조회 API를 사용한다. 실제 브라우저 동작은 `mtd-browser-verification` 절차와 `tests/e2e`의 기존 도구를 적용하고 새 프레임워크를 설치하지 않는다. `.qa-walk`가 구현 담당 공간에 있으면 먼저 원본과 용도를 확인해 재사용한다. 현재 미발견이면 기존 E2E support와 `data-desk-candles-applied` 진단을 사용한다.

- `t0`: 해당 scope의 최초 차트 GET을 브라우저가 시작한 performance 시각. 클릭→요청은 별도 보조값이다. `t1`: 같은 scope·generation의 실제 양수 봉 수가 차트에 setData된 뒤 다음 paint를 확인한 시각. 기존 `dataset.deskCandlesApplied`/count와 화면 캡처를 결속하고 추가 지표 갱신을 최초 표시 시각으로 덮지 않는다. 단순 HTTP TTFB·로딩문구·헤더 현재가는 첫 봉으로 세지 않는다.
- `t_complete`: 같은 acquisition의 후속 완료 적용·UC-2/UC-5 상태. `t_indicator`: seed 준비 후 지표 첫 표시. `t1−t0`와 각각 따로 기록한다. 브라우저 perf와 서버 wall clock을 직접 빼지 않고 각 구간에서 측정한다.
- 최소 실제 표본: 기존 보고의 AMD·NFLX 중 **재사용 여부가 입증되는 새 최초 획득 1건**의 전/후, 국장 같은 경로 1건의 전/후. 중복/전환/timeout/무거래 반례는 위 mock·기존 E2E 한 시나리오로 처리하고 실제 브로커를 조합 반복 호출하지 않는다. 데스크톱 공통 UI를 확인하고 모바일은 공유 첫 창 규칙·타입/기존 유효 증거를 재사용한다.
- 냉/온 캐시는 GW·FE·core 획득 상태와 provider_calls로 구분한다. 운영 캐시·데이터를 지워 cold를 만들지 않는다. cold를 입증할 수 없으면 unknown, warm은 참고값으로 남긴다. 전/후 거래 시각·세션·공급 범위 차이를 기록하며 서로 다른 날 수치의 완전 동일 입력 비교라고 주장하지 않는다. 정확한 배열 동등성은 고정 mock에서 증명한다.
- 저장 제안: `docs/jobs/todo/wts-us-first-minute-20261110/evidence/{before,after}/` 아래 timing.json·요약 로그·`us-first-paint.png`, `us-complete.png`, `kr-complete.png`, `no-trade-tooltip.png`. 필요한 화면만 계좌·비밀값 없이 캡처한다. 최초 사진에는 짧은 로딩 상태와 실제 봉, 완료 사진에는 정상 추정/지표를 함께 남긴다. 서버 로그는 lease/page 시도 수와 실제 transport 송신 수를 분리하고 실패 경로의 provider_calls 누락도 송신 증거와 대조한다. 물리 송신의 기간 추가량·획득 누적을 구별하고 token/계좌/키/원문 본문은 보존하지 않는다.

현재 사진·성능 재측정·API 조회는 **미실행**이다. 이 초안의 완료와 성능 목표 달성·실제 화면 인수는 별개다.

## 8. 위험·미결정·반박 종료 조건

| 쟁점 | 기본안·종료 조건 | 결정 주체 |
|---|---|---|
| 정상 커서 재개가 head 재조회 없이 가능한가 | 원 cursor/continuation key와 KIS 경계행을 같은 획득에 보존. mock+개인 환경 짧은 이어받기 표본으로 확인. 추가 물리 호출이 필수면 목표를 완화하지 않고 기술 차단 반환 | Astra 기술 검토→구현 검증, 미확인 사양은 총괄 회수 |
| 2초 목표보다 한 쪽이 느림 | 공급자 구간과 전달/렌더 구간을 분리해 초과 기록. 압축·키 추가·동시 송신·우선순위·깊이 축소를 선제 도입하지 않음 | 지연 상한 실패는 기존 결정대로 비차단. 추가 범위는 필요할 때 별도 사용자 결정 |
| 부분1쪽에 실제 봉이 없거나 240개 미만 | 실제 행만 그림, 수평 가짜 봉·다른 세션으로 채우지 않음. N분 자체 집계는 finished까지 보류. partial 수락 뒤 행 수와 무관하게 continue 1회 | 확정 계약, 재질문 없음 |
| 원 deadline 내 나머지를 못 받음/프로세스 재기동 | partial 유지·미확인/실패, 지표 보류. token expired, 자동 전체 재시작 없음. 다음 명시 재조회는 새 획득으로 별도 계수 | 확정된 보호 원칙의 구현 선택 |
| KR 부분 날짜 표시와 기존 공식 경로 충돌 | 위 표시 전용 예외만 추가. 정규화/저장 가드를 약화하지 않고 완주 후 기존 가드 재사용. 기존 범위/마감 유지 | Astra가 개정 문구와 직접 소비자 검토, 총괄 정본화 |
| control 수명/공유 flight·기존 캐시 권한 혼동 | W1 core 검수와 W2/W3 FE/GW/core 연결 수명·중복·취소 검수를 구분, partial의 verified·PRIORS·캐시 승격 금지 | 고위험 기술 검수 필수 |

**현재 추가 사용자 결정 요청은 없다.** 11/06 첫 창 선표시·11/10 계획 착수와 이미 확정한 공용·HTS·호출 한도를 따르는 기본안을 제시했다. 계약 문구 정본화와 정확한 토큰/상태 구현은 Astra·총괄이 기술적으로 확정한다. 완주 증거 완화, 호출 증가, 워밍업/범위 축소, 새 공급자·주문 경로가 필요하다는 결과가 나오면 그 항목만 사용자 결정으로 반환하고 추정 구현하지 않는다.

반박 종료 조건: 원 종료 증거를 보존하면서 1쪽 선표시·정확한 재개·호출 불증가가 양립하고, 부분 객체가 공식/지표/UC-5 권한을 얻지 않으며 KR·US 공통 구현이 가능한지 판단한다. 새 근거 없는 모든 가상 장애·시장 조합 설계로 확대하지 않는다. Astra 검토 통과 뒤 총괄이 PLAN 정본과 W1 구현 발주를 작성하며, 이번 문서가 그 절차를 대신하지 않는다. r2 재검토는 C1 소유권/전이·C2 finished 자격과 직접 연결된 N1~N5 반영에 한정하고, cursor 실측·사진은 미래 구현 게이트로 남긴다.

## 9. 초안 및 r2 확인 기록

- 규칙: PROJECT_RULES 2026-11-09 적용, 제품 계약 규칙13~17-2·UC-5·규칙15의 4조건 및 실제 UC-2 소비 코드를 확인했다. `mtd-trading-contract-review`를 적용했다. 장시간/상태 보고 메모리도 읽었으며 실제로 띄우지 않은 감시·복구를 주장하지 않는다.
- 초안 수행(기존 기록): 지정 브랜치·기준·변경 상태 조회, 작업서·지정 과거 보고/판정·관련 직접 소비자 읽기, 계획 문서 작성. 과거 측정 수치는 보고 재사용이며 신규 측정 0건. 제품 검사·브라우저·공급자 조회·서비스 변경 0건.
- 초안 제출 전 확인(기존 기록): Python 정합 확인 exit 0(요구사항 G1~G6/W1~W4·계약 개정안·마지막 판정문·코드 블록 짝·참조 소스 경로), 입력 SHA 재대조 exit 0(아래 8개 모두 동일). 초안 작성 뒤 tracked staged/unstaged 변경 0을 확인했다는 기록과 지정 문서만 보존한 커밋 `654c1de2`를 재사용한다. 제품 실행 검사를 수행한 것으로 세지 않으며 정식 검수 통과로 표시하지 않는다.

- r2 수행: 지정 HEAD `654c1de2`·clean 상태·원 계획 SHA 확인, Astra 보고 전체와 r2/원 작업서·관련 팀 기록 읽기, C1/C2 직접 제어·캐시·최종화·렌더/지표 소스 및 계약 재대조, 이 문서만 수정. 초안의 과거 측정/보관물 조사를 재실행한 것으로 주장하지 않는다. 제품 검사·브라우저·공급자 조회·서비스 변경은 r2에서도 0건이다.
- r2 제출 전 확인: Python 문서 정합성 확인 exit 0(지적 C1/C2/N1~N5·G1~G6/W1~W4·전이표·W2/W3 control 파일·최소 반례·판정문·코드 블록), 원 계획 SHA 일치·아래 핵심 입력 SHA 8개 모두 일치·직접 제어 시험/렌더 경로 존재·단일 계획 diff를 확인했다. 문서만 `git add -f` 후 `git diff --cached --check`·단일 파일 범위로 보존용 새 커밋한다. 결과는 Astra 재검토 대기이며 기존 초안의 계획 판단 중 C1/C2 및 연결 항목은 이 r2로 대체한다. 제품 실행 증거나 정식 검수 통과는 추가하지 않는다.

핵심 입력 SHA-256(초안에서 읽은 기준 파일; r2 제품 입력 불변 재확인용):

```text
4ef4bdd083ac3184cbf27df75ea56e0d4423bfe1acabe36b7dbf96c81b379539  docs/project-contracts.md
a7b4323c9f477941283ab2784409193f8ed48997699e7fc190b5dd54c2ca6352  CORE/history_cache/provider.rs
188abbe283b1e42170cbf312b7f3b1314852687def142c23a2966cf67bc0ba9d  CORE/history_cache/control.rs
387234120f47b3d3bf1ffbcb68a21d380af662c82031f24b5eccd7a96ae7fe83  CORE/history_cache/revalidation.rs
60992608e169e18d3bdadd16afbe31610f4313f2f5e7a6a59d86f47e2206388c  CORE/us_chart_observation.rs
789c763bfe62e4287546ab9656f00ee90784944a3d347d8517e03fd5c16dfc7c  GW/handlers/market_chart_series.go
6667bc2a670da1f58206ab3c07e4f1d5b5f5b4e2963a863d155de7994c963452  LIVE/chart-request.ts
f55620a8f5fdcf7ef7fbdcca60e3c5e35045e5e3baf4a366bb1513217d7d7c0a  FE/lib/api/chart-series-state.ts
```

서명: Codx

판정: 계획 r2 완료(Astra 재검토 대기)
