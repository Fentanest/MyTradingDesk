# WTS-DEGATE — 달력·완전성 차단 제거 계획 초안

- 작업 ID: WTS-DEGATE-PLAN / 작성: Sol 배정, 서명 Codx / 2026-11-09.
- 요청: `!계획!`. **현재 수행 모드 `plan-only`, 상태 `초안·Astra 기술 검토 대기`, 제품 구현 허가 없음.** 전체 절차의 구현 의향과 이 작업자의 계획 작성 권한을 구분한다. Astra 검토·총괄 정본화·명시적 구현 배정 전에는 아래 구현을 시작하지 않는다.
- 기준: 브랜치 `wts-degate-plan`, HEAD `6edd31ed4d987aa94c5b8e3206a9079347c9a9d3`, worktree `/home/better0101/projects/mytradingdesk/mytradingdesk/.worktrees/wts-degate-plan`. 착수 시 staged/unstaged/untracked 변경 없음.
- 소유: 이 PLAN 및 `.sol-logs/WTS-DEGATE-PLAN/REPORT.md`만 작성. 제품·시험·설정·`.team`·`.env` 수정, 운영 데이터 접근, 주문 호출, push 없음. 계획만 `git add -f`로 보존 커밋한다.
- 구현·검수·통합 담당은 총괄이 별도 배정한다. 아래 W 단위는 미래 발주안이며 실행 중인 잡이 아니다. 계획 검토 Astra, Sol 구현분 정식 검수 Sonnet, 같은 오류 3회 수정 실패 시 Astra. 통합 담당 Sol 한 명은 아직 미지정.

## 1. 입력과 결정 우선순위

1. `PROJECT_RULES.md` 2026-11-09 및 배정 작업서 `.team/briefs/WTS-DEGATE-PLAN-sol.md` 전체.
2. `.team/decisions.md` 마지막 절 「2026-11-09 22:2x KST — 달력의 용도는 주문 안전뿐」. 이것이 과거 달력 admission·증명·확정 대기와 충돌하는 부분에 우선한다. 사용자 재질문 대상이 아니다.
3. `.team/reviews/RULES-AUDIT-WTS/REPORT.md` 전체: A 35건, B 13건, C 18건, E 21개 제거/완화 조건군+5개 유지 조건군, F 629케이스. A/B/C와 E는 중첩이므로 합산해 구현 작업 수로 쓰지 않는다.
4. `docs/project-contracts.md`, `apps/open-trading-api/contracts/wts-official-calendar-v2.md`, `contracts/strategy/semantics.md`, `docs/uc3-reconcile-journal-contract.md`, `docs/generated-code-policy.md`, README·`docs/public-deploy.md` 및 직접 소스 표본.
5. 백테스트 계획 경로: `/home/better0101/projects/mytradingdesk/mytradingdesk-backtest-wt/bt-degate-plan/docs/jobs/todo/bt-degate-20261109/PLAN.md`. 착수 시 없었고 초안 작성 후 생성되어 §1 유지 목록·§3.2 대체 동작·§4/§7 표시·계약·§10 미확인을 읽고 대조했다. 제출 시 입력 해시는 REPORT에 고정한다. 상대 worktree는 수정하지 않는다.

두 저장소 공통 의미는 (a) 달력은 실주문 휴장·거래 시간 안전 및 일정 표시만, (b) 정상 공급자 응답 봉 전량 보존·사용, 거래량 0도 정상, (c) 손상 행만 격리하고 정상 행 계속 처리, (d) 표시 추정값을 공식 입력으로 승격하지 않음, (e) KRX 가격·거래량 정의 보존, (f) 정적 자기동등성 시험을 값·행동 검증으로 정리하는 것이다. 두 저장소의 네트워크·볼륨·실행 의존을 새로 만들지 않는다. 공동 `contracts/strategy` 문서와 manifest는 통합 시 대상별 정책을 함께 갱신하고 동일 사본·해시로 보존한다. 백테스트의 0거래량 OHLC 범위 면제도 같은 사용자 값 계약으로 WTS 전 소비자에 적용한다. 백테스트는 봉 차트 UI가 미확인이고 빈 표시 슬롯에 가격을 채우지 않는다고 적었다. WTS는 API/공식 배열의 빈 슬롯을 값 없는 자리로 유지하고, 기존 차트 렌더러에서만 직전 종가의 수평 모양과 `-`를 그린다. 이를 백테스트 입력이나 공급자 원문으로 보내지 않는다. 원문 봉 보존·계산과 표시 자리를 분리한다는 뜻은 동일하며, 이 렌더 표현 차이는 Astra가 두 초안을 연결해 확인할 항목이다. C 대규모 공통화의 별도 계획 여부는 작업서가 판단을 맡긴 범위로, BT는 별도 계획·WTS는 §6 후속 순차 단계로 제안한다. 양쪽 C가 완료되었다고 보고하지 않는다.

**조사 수치의 한계:** F 보고서는 유형별 집계·대표 사례이며 629개 node ID 전수 목록은 없다. 이 계획은 629개를 독립 검증했다고 주장하지 않는다. 작업서의 architecture 44파일/14,007줄과 기준 worktree의 실제 일반 파일 43개/14,107줄(그중 Python 41개, `__pycache__` 제외)은 다르다. 삭제 목표 수치를 맞추지 말고 W0에서 파일·케이스와 유지 이유를 고정한다. 조사표의 행 번호는 기준 소스 위치이며 구현 뒤에는 후보 위치로 갱신한다.

## 2. 최종 동작과 유지 목록

### 2.1 가장 단순한 제거

기존 공급자 어댑터 → 코어 정규화·캐시 → 게이트웨이 → 차트/지표/전략·워치봇 흐름에서 달력·완전성·proof 때문에 거부/배열 삭제/영속 금지/기간 절단하는 분기와 그 전용 보조 코드·메타데이터를 없앤다. `verified=true`, 가짜 proof, 빈 달력 생성으로 통과시키지 않는다. 대체 게이트·새 설정·새 상태 기계·우회 경로·새 프레임워크를 만들지 않는다. 이미 있는 공통 함수로 호출자를 모으고 중복을 삭제한다.

공급자가 반환한 정상 행은 원문 OHLCV·시각·출처를 유지해 저장·응답·계산에 사용한다. 조회 범위·선택 종목/세션·입력 파싱 같은 요청 의미는 유지하되 달력 기대 슬롯과 불일치한다는 이유로 공급자 행을 삭제하지 않는다. API가 일부 페이지만 반환하거나 범위에 실제 자료가 적어도 확보한 정상 행을 전부 지우지 않는다. 실패·수신량·진행 상태는 사실대로 기록하고 받은 행과 함께 전달한다. 봉 수가 필요한 계산은 실제 확보한 봉 수로 준비 여부를 판단한다. 달력 미확인·과거의 결손 하나·내부 영수증 때문에 다른 정상 자료의 사용을 막지 않는다.

### 2.2 유지하는 값 정의·사용자 안전

| 유지 대상 | 근거와 경계 |
|---|---|
| 실주문 휴장·거래시간·변경장 안전 | 11/09 결정, A-EX1/E-KEEP1·3. `order_authority.go`, `kis_entry_gate.go`, `session.rs`의 실제 전송 직전 안전 판정 유지. 달력 없음/오염/미확인이면 실주문은 차단·안내하고 조회·표시는 계속한다. 조회용 제거로 주문 reader까지 무조건 승인하지 않는다. |
| 거래정지·VI, 주문구분/거래소 코드 | 10/22 U21, E-KEEP2·3. 브로커별 입력 전문과 세션별 허용 주문을 유지한다. E-09의 임의 저녁 일괄 차단만 제거한다. |
| 명시적 실주문 동의·킬스위치·잔고/현금·한도·보유 귀속·사용자가 고른 수동 승인 | 실주문 잠금 환경변수 하나라는 사용자 결정 및 E-KEEP5. 버전 숫자 때문에 재승인을 강요하는 조건과 실제 사용자가 고른 승인 의사를 구분한다. 결과 미확정 주문의 중복 재송신 금지·체결/원장 정합성·자금 산식은 유지한다. |
| 손상된 공급자 행 검출과 격리 | 11/02 결정, E-KEEP4. NaN/무한대·비양수 가격·음수 거래량 등 손상 행만 사유·좌표와 함께 격리한다. 양수 거래량의 OHLC 범위 검사는 유지한다. 10/17 결정에 따라 거래량 0은 OHLC 범위 검사만 면제하고 양수·유한 가격/유한·음수 아닌 거래량 검사는 유지한다. 코어·게이트웨이 등 후속 검증에서도 같은 의미로 적용해 정상 0거래량 행을 재차 거부하지 않는다. 한 행 때문에 정상 배치를 폐기하지 않는다. |
| KRX D/W/M/Y 값 | 10/22 결정. 가격은 정규장 한투 J 원문, 거래량은 그날 전체 `acml_vol`. 미장 원천 LS, 국장 원천 KIS. 분봉으로 일·주·월·년 가격/거래량을 재작성하지 않는다. |
| 공급자 거래량 0 봉 수용 | 10/17 및 11/09 재확인. OHLC 범위 검사만 면제한 원문 그대로 저장·공식 입력에 포함한다. 화면 숫자 표기는 `-`여도 원문 OHLCV를 직전 종가로 덮어쓰지 않는다. |
| UC-5 표시 전용 경계 | 11/05 결정의 값 구분은 유지한다. 공급자가 준 행과 우리가 빈 칸에 그리는 `no_trade_display`는 다르다. 추정 표시 봉·자체 오늘 표시 객체는 저장·공식 지표·전략·백테스트·워치봇·원장 증거에 넣지 않는다. 이를 원문 공급자 0거래량 행의 배제 근거로 쓰지 않는다. |
| 시간·scope·실제 부족 | epoch 분봉/시장 존 날짜·DST·선택 세션·늦은 응답 취소는 유지한다. 실제 입력 N봉 부족은 확보 N봉으로 표시한다. 요청 실패를 무거래로 꾸미지 않고 실제 장애만 짧게 알린다. |
| 직접 호출·자격증명·인증의 서비스 경계 | `PROJECT_RULES.md` 허용 서비스·비밀 비노출을 유지한다. 읽기 TR을 막는 불필요 origin/tuple 제한 제거가 새 서비스의 브로커 직접 호출·주문 인증 우회 허가는 아니다. |

KRX의 과거 「다음 공식 거래일 20:10 이후만 확정」「2026-09-14 이전 예외」「달력 미확인이면 잠정 봉 사용 금지」는 최신 결정과 충돌하는 **자료 사용 게이트로서는 제거**한다. 값 정의와 기존 20:10·지수 16:10 등 갱신/정정 수신 시각은 자료 설명·진단으로 보존하고 새 실행 잠금으로 쓰지 않는다. 공급자 원문의 현재 형성 기간과 과거 응답 구분은 유지하지만, 별도 달력 원장·정산 증명으로 정상 행의 저장/사용을 보류하지 않는다. `Closed` 등을 모두 참으로 바꾸지 않고 그 필드를 사용하는 직접 소비자에서 달력 적격 조건을 제거한다. 이 변경은 `history_cache/finality.rs`, `candle_expectations`, 워치봇 및 공동 semantics에 함께 적용한다. 완성 시각/기간 라벨의 정확한 기존 비달력 호출 위치는 W0·Astra 검토에서 고정한다. 모든 주기를 bar timestamp 하나로 완성 처리하거나 리스크 기능을 끄지 않으며, 과거 모의 실행에서 뒤에 받은 가격을 앞선 시점에 보게 하지 않는다.

### 2.3 무거래 표시와 집계의 정확한 의미

- 공급자 0거래량 봉: 저장·사용·응답에서 유지하고 자리·머리글/툴팁의 OHLC는 `-`, 거래량은 0. 내부 원문 값과 원천 식별을 보존한다.
- 공급자가 생략한 칸: 기존 요청/세션 입력과 관측 범위에 있는 칸을 같은 시장 공통 표시 함수로 그린다. 직전 실제 종가가 있으면 O=H=L=C=그 종가, V=0의 **표시용** 수평 봉, 숫자는 `-`. 첫 체결 이전·세션 전체 무거래도 직전 실제 종가가 확보되어 있으면 같은 원칙이다. 달력 확인·proof·완주 플래그를 표시 허가 조건으로 재도입하지 않는다.
- 직전 종가까지 없으면 값을 발명하지 않고 시간축 빈 자리와 `-`를 유지한다. 0원 봉·미래 관측 가격 역채움은 금지한다. 세션 범위 자체도 없는 빈 응답에 임의 거래일·휴장 봉을 만들지 않는다. 기존 세션 선언과 요청 범위는 표시 위치의 입력이며 자료 admission 권위가 아니다.
- 실제 공급자 응답이 아직 오지 않았거나 실패한 구간은 수신 상태를 알리고 확보한 봉을 계속 그린다. 이 구간을 무거래가 입증된 칸이나 완성된 당일 OHLCV로 승격하지 않는다. 요청 진행 표시는 가능하되 무거래 때문에 「일부 구간 자료 없음」으로 차트를 가리지 않는다.
- N분 집계는 기존 지원 주기와 세션 경계로 묶고 **실제 받은 원문 행만** OHLCV에 기여한다(원문 0거래량 행도 포함). 한 버킷의 추정 표시 분만 공식 계산에서 제외한다. 일부 원문이 없다는 이유로 다른 버킷·원문 배열 전체를 비우지 않는다. 공급자 직접 D/W/M/Y를 1분·D 합성으로 대체하지 않는다. 당일 끝나지 않은 버킷은 현재 봉이며 완료봉으로 꾸미지 않는다.
- 120/240분을 `60 % minutes`라는 구현 제약으로 배제하지 않고 기존 지원 주기에서 동일하게 처리한다. 데스크·워치봇 상세 차트·지수에서 동일 표시 함수를 소비한다. 새 주기는 추가하지 않는다.

## 3. 1단계 — A 35건 전수 처분

경로 약칭: R=`apps/open-trading-api/core-engine-rust/src`, G=`apps/open-trading-api/api-gateway-go/handlers`, L=`apps/open-trading-api/ls-market-feed`, F=`apps/open-trading-api/strategy_builder/frontend/src`. 각 번호의 정확한 기준 행·인용은 입력 REPORT 섹션 A와 연결된다.

`삭제`는 해당 거부/가림 분기를 삭제한다는 뜻이며 파일 전체 삭제는 마지막 소비자가 없을 때만 한다. `완화`는 정상 행을 버리는 범위를 걷어내는 것, `표시 전환`은 달력 상태를 일정·시간 표시/주문 안전에만 남기는 것이다.

| ID | 소유 위치 | 처분·대체 동작 | 단위 |
|---|---|---|---|
| A-01 | R/wts_calendar/import.rs | 표시 전환: 7일 상태가 봉 캐시·워치봇으로 전파되지 않게 연결 제거. 주문 reader의 유효성 검사는 별도 유지. | W1 |
| A-02 | R/wts_calendar/frozen.rs | 삭제: 동결 파일/SHA를 신규 설치와 데이터 경로 전제로 요구하지 않음. 주문은 실제 공개 일정 검사를 유지하며 자료 조회를 동결 사본에 묶지 않음. | W1 |
| A-03 | R/wts_calendar.rs | 완화: entry/live 검증은 주문·일정용으로 한정, continuity 시작일을 봉 수용 하한으로 쓰는 호출 제거. | W1 |
| A-04 | R/candle_expectations/calendar.rs | 삭제: 자료 사용의 calendar/import/special-hours 적격 거부. 기존 세션 입력은 시각·표시에만 사용. | W1 |
| A-05 | R/candle_expectations/mod.rs | 삭제: 슬롯 Unavailable로 공급자 조회·행 사용을 거부하는 연결. | W1 |
| A-06 | R/candle_expectations/periods.rs | 삭제: 한 날짜 미확인으로 D/W/M/Y 전체 중단. 공급자 기간봉 그대로 사용. | W1 |
| A-07 | R/history_cache/mod.rs expected(분) | 삭제: 호출 전 calendar_unverified bail, 요청한 범위 그대로 공급자 조회. | W1 |
| A-08 | 같은 파일 expected(기간) | 삭제: 기간 기대치 오류로 거부. 공급자 D/W/M/Y를 직접 저장/반환. | W1 |
| A-09 | 같은 파일 watch_bot_minute_window | 삭제: continuity 하한·달력 미확인 제한. 실제 요청 창·공급자 범위 사용. | W4 |
| A-10 | 같은 파일 query 진입 | 삭제: 달력 오류로 API 미호출/빈 배열 반환. | W1 |
| A-11 | 같은 파일 merge/persist | 삭제: 달력 슬롯 retain·continuity 이전 영속 거부. 정상 응답 전량 병합·저장. | W1 |
| A-12 | 같은 파일 응답 조립 | 삭제: expected 목록 중심 출력. 실제 정규화 행을 순서대로 반환. | W1 |
| A-13 | 같은 파일 authority 변경 | 삭제: 달력 generation 변경 때문에 받은 봉 삭제/미저장. 데이터 identity·실제 동시 쓰기 보호는 유지. | W1 |
| A-14 | R/history_cache/provider.rs | 삭제: normalize의 달력 의존과 valid 슬롯 밖 retain. 원문 행 검증·범위 정규화만 적용. | W1 |
| A-15 | R/history_cache/minute_display.rs | 완화: continuity/expected 성공이 표시 입력 전제가 되지 않음. 받은 행·기존 세션 입력 전달. | W3 |
| A-16 | R/history_cache/display_acquisition.rs | 삭제: 부분 수신 실제 행을 달력 없는 날짜라는 이유로 필터링. | W2 |
| A-17 | R/us_session_authority.rs | 완화: 달력 entry 실패가 차트 봉 사용 실패가 되지 않음. 선택 세션 문맥·기존 입력 시간표 보존. 주문의 미확인 차단은 분리 유지. | W2 |
| A-18 | R/ls_overseas_chart.rs | 삭제: calendar_error로 원문 OHLCV null/투영 unavailable 처리. 실제 응답 봉 표시. | W2 |
| A-19 | R/us_forming_response.rs | 삭제: 달력만으로 오늘 공급자 봉 가림. 관측한 prefix는 표시 객체 그대로, 자체 전체 일봉을 발명하지 않음. | W2 |
| A-20 | R/series_fetch.rs | 삭제: 달력 슬롯 오류로 전략/보조 시계열 적재 거부. 실제 확보 행·필요 개수로 계산. | W4 |
| A-21 | R/watch_bot/history.rs | 삭제: 달력 기반 완성/워밍업 차단. 공급자 행의 기간·시각과 확보 봉 수 사용. | W4 |
| A-22 | R/watch_bot/protect_ledger.rs | 완화: !verified/달력만으로 ProtectGap·신규 매수 제한하지 않음. 실제 조회 실패·필요 가격 부재와 주문 안전은 유지. | W4 |
| A-23 | G/market_calendar_import_convert.go | 표시 전환: 미확인 상태는 일정·주문 reader에만. 자료 소비자의 admission 연계 제거. | W1·W5 |
| A-24 | G/market_history_cache.go | 삭제: chartVerifiedStart 절단·빈 창 조기 반환. 기존 요청 범위 그대로 전달. | W2 |
| A-25 | 같은 파일 분봉 창 | 삭제: 달력 미등재 날짜에서 역산 중단. 이미 있는 요청 날짜/개수·공급자 페이지 입력 사용. | W2 |
| A-26 | G/market_chart_series.go | 삭제: !Verified/Unverified 때문에 Bars=[] 처리. 실제 통신 오류와 정상 행을 함께 전달. | W2 |
| A-27 | G/market_overseas_chart.go | 삭제: !Verified로 502/503+빈 배열. 실제 실패에만 오류, 받은 정상 행 유지. | W2 |
| A-28 | G/market_us_minute_cache.go | 삭제: 달력 스냅샷 필수·미검증 거래소 결과 폐기. 실제 캐시/공급자 행 사용. | W2 |
| A-29 | G/market_index_daily.go, market_index_freshness.go | 삭제: 공식 날짜 admission 때문에 지수 unavailable. 공급자 원문·관측 시각 사용. | W2 |
| A-30 | G/overseas_index_time.go | 삭제: !Verified/Unverified만으로 503. 수신 지수 봉 전달. | W2 |
| A-31 | G/market_minute_candles.go, market_cache_today_window.go | 삭제: 60분/상위 분봉 전량 삭제·달력 없는 오늘 창 실패. 확보한 실제 버킷 전달. | W2·W3 |
| A-32 | G/projection_display.go, portfolio_http.go | 삭제: 축 미확인/!history.Verified 때문에 평가가·기록 차단. 실제 확보 가격 사용, 없는 값은 미확인. | W6 |
| A-33 | L/auction_lifecycle.go, index_observation.go | 완화: 달력 때문에 실제 예상체결/지수 관측 숨김 금지. 피드 시각·원문 상태를 표시; 신규 주문 진입 안전은 유지. | W2 |
| A-34 | F/lib/api/desk-history.ts, DeskChartPanel.tsx | 삭제: 달력 오류 전용 영구 스크롤 잠금·안내. 기존 페이지 조회를 계속 제공. | W3 |
| A-35 | calendar v2 계약, strategy/semantics.md | 삭제/대체: history admission·YEAR_SOURCE_UNVERIFIED의 달력/coverage 거부 의미 제거. §7 원문으로 개정. | W0 및 관련 W |

A-EX1 실주문 예외는 유지한다. A-CHK1 `order_api.rs`의 빈 휴일 집합은 W5에서 preview와 실제 전송 호출자를 직접 구분하고, 실제 전송 도달 경로가 있으면 기존 주문 달력 reader로 결속한다. 새 주문 기능이나 별도 달력 체계는 만들지 않는다. 실송신 없이 휴일·변경장 mock으로 확인한다.

## 4. 2단계 — B 13건과 소비자 경계

| ID | 위치 | 처분·완료 기준 | 단위 |
|---|---|---|---|
| B-01 | R/history_cache/provider.rs | volume==0을 absences로 빼지 않음. 정상 응답 행으로 유지. | W1 |
| B-02 | R/history_cache/mod.rs | absences 때문에 캐시·응답에서 0거래량 행 remove 및 block_new_buy 제거. | W1·W4 |
| B-03 | R/history_cache/provider.rs 상위 집계 | 0거래량 버킷 누락·단일 빈 슬롯으로 전체 배열 사용 불가 제거. 원문 행 집계와 표시 추정을 분리하고 실제 값·합계 확인. | W3 |
| B-04 | R/history_cache/minute_display.rs | volume>0 수용 필터 삭제. 첫 양수거래 시각은 실제 체결 사실일 뿐 표시 허가 게이트로 사용하지 않음. | W3 |
| B-05 | R/history_cache/display_acquisition.rs | 부분 표시 volume>0 필터 삭제. 부분 수신 원문 0거래량 행도 유지. | W2 |
| B-06 | L/candles.go gapFillers | 롤러가 만든 filler를 공식 공급자 봉처럼 배포하지 않음. 기존 공통 차트 표시 함수에서 관측 범위의 첫 체결 전/후 빈 자리도 처리; 피드에 가짜 체결·거래량 추가 금지. | W3 |
| B-07 | F/live/minute-display-candles.ts | 60%minutes·first_trade·complete/proof 전제에 의한 표시 배제 제거. §2.3 기준의 기존 지원 주기·자리·직전 종가 적용. | W3 |
| B-08 | F/live/chart-projection.ts | 분봉·D/W/M/Y 모두 원문 0거래량 자리·`-` 렌더. 일봉 생략을 달력 합성 일봉으로 채우지 않음. | W3 |
| B-09 | F/live/us.ts | no_trade 상태라는 이유로 return null 제거, 공통 표시 함수로 전달. | W3 |
| B-10 | F/DeskChartPanel.tsx | 무거래/내부 미검증으로 「일부 구간 자료 없음」 배지·차트 가림·지표 전체 잠금 제거. 실제 불러오는 중/통신 오류만 짧게 표시. | W3 |
| B-11 | G/market_history_cache.go, market_minute_candles.go; F/lib/boards/indices-data.ts | no_trade/gap/내부 증명 때문에 경고/throw로 정상 차트 가림 제거. 실제 제공한 points 유지. | W2·W3 |
| B-12 | F/board/watch-bot/WatchBotStockChart.tsx | 데스크와 같은 projectChartSeries 소비. 표시 추정을 워치봇 평가 API 입력으로 역전달하지 않음. | W3 |
| B-13 | docs/project-contracts.md | 분봉 일부 주기·첫 체결 이후라는 제한을 §7 원문으로 대체. | W0·W3 |

B-EX1 `selectIndicatorBars`의 표시 추정 제외와 B-EX2 실제 행만 기여하는 표시 집계는 보존한다. 원문 거래량 0 봉에 `no_trade_display`를 덧씌워 공식 배열에서 빼지 않는다. 회귀 입력은 원문 0거래량 행 1개와 빈 칸 추정 1개를 동시에 포함해 저장·집계·지표·툴팁의 차이를 검증한다.

## 5. 사용성 제한 E 전수 처분

E-KEEP1~5는 §2.2 유지 목록과 동일하다. 아래 E-01~21은 모두 처리하며 「조건 유지, 새 문구만 표시」로 종결하지 않는다.

| ID | 처분과 실제 대체 동작 | 단위 |
|---|---|---|
| E-01 | A-26·27·31: Verified 전량 삭제 제거. | W2 |
| E-02 | A-03~14: 기대치·달력 변경/완전성 때문에 조회·저장 차단 제거. | W1 |
| E-03 | provider insert/파서에서 불량 행만 기존 진단 기록에 좌표·사유로 격리하고 다음 행 계속. HTTP 배치 전체 실패로 정상 행을 버리지 않음. | W1 |
| E-04 | B-01~04: 0거래량 행 보존·계산, 무거래 신규 매수 일괄 잠금 제거. | W1·W4 |
| E-05 | query_window.rs·UC3의 주말 전용 조회/재대조 창 거부 제거. 공급자 W/M/Y 직접 조회를 기존 정상 전송 경로로 처리; 별도 예외 lane/재시도 정책 추가 없음. | W1·W2 |
| E-06 | us_chart_lane의 차트 전용 0.2건 제한 제거. 이미 있는 브로커 전송 큐·공식 호출 제한 사용, 과부하를 「오늘 자료 없음」으로 위장하지 않음. | W2 |
| E-07 | 4페이지 초과라는 임의 상한 때문에 당일 공급자 봉 전체 숨김 제거. 실제 받은 prefix는 그대로 표시하고 현재 구간의 완성 일봉으로 합성하지 않음. 기존 이어받기 사용, 새 무한 재조회 없음. | W2 |
| E-08 | provider_minute_cache의 NFLX 날짜/종목별 영구 정책 하드코딩 제거. 실제 응답·오류로 처리. | W2 |
| E-09 | n18_order_guard·order_authority·DeskTradePanel의 국내 저녁 일괄 차단 제거. 실제 선택 venue/세션·휴장·브로커 지원 주문 판정 유지; 예약은 기존 예약 접수 의미 보존. | W5 |
| E-10 | A-34 과거 스크롤 영구 잠금 제거. | W3 |
| E-11 | A-24 조회 시작일 절단 제거. | W2 |
| E-12 | A-17·18 달력 때문에 OHLCV null 제거. | W2 |
| E-13 | chart-bar·useDeskLiveData의 HTTP 권위 배열 대기로 연속 실시간 스트림 새 버킷 차단 제거. 실제 새 틱은 표시하고 접속 전 구간 전체 OHLC를 꾸미지 않음. 서버가 준 일봉/누적 원천과 scope 보존. | W3 |
| E-14 | intraday-evidence 브라우저 SHA/proof·calendar_slots 재심사와 표시 강등 삭제. 필요한 응답 타입/시각/실제 수치 파싱만 유지, 사용하지 않는 proof 소비/생성은 함께 삭제. | W3 |
| E-15 | web-session/minute-control의 performance anchor가 조회 허가 조건인 연결 제거. 기존 요청 ID·서버 제한시간·abort/문맥 변경 취소를 사용하고 클라이언트 시계 보정 fallback을 새로 만들지 않음. 서버의 anchor 필수 수신 조건도 같은 단위에서 제거해 요청 단절 방지. 로그인 검사는 별개로 유지. | W3 |
| E-16 | kis/client·auth의 읽기 origin/tuple allowlist 때문에 시세·계좌 읽기 거부하는 조건 삭제. 기존 토큰 캐시·rate limit·서비스별 자격증명 경계와 실주문 TR 보호 유지. paper 거부는 조사표 주장과 실제 normalizeMode·브로커 capability를 대조: 근거 없는 읽기 차단만 제거하며 이번에 새 모의 브로커 지원·키 UI·prod 대체 송신은 만들지 않음. | W5 |
| E-17 | A-21·22: 달력/!verified만으로 전략·보호 평가 중단 제거. 실제 확보 가격/봉 수로 평가하고 실제 조회 실패는 사실대로 남김. 원장 잔고·주문 결과 보정 조건을 함께 지우지 않음. | W4 |
| E-18 | writer_receipt 파일·미장 전용 10분 flag 차단 제거. 실제 사용 중인 공통 시세 관측/수신 시각 판정으로 국장·미장 같은 조건을 소비; 새 임계값·receipt 대체 인증은 만들지 않음. | W4 |
| E-19 | approval_policy_version 숫자 비교만으로 기존 작업 정지/재승인 요구 삭제. 기존 명시적 manual/automatic 선택과 실제 보유 귀속 충돌 보호 유지. 모호한 기존 의사를 automatic으로 바꾸는 자동 마이그레이션은 하지 않음. | W4 |
| E-20 | 달력 축·!verified·내부 schema version만으로 평가가/합계/수동 스냅샷 거부 제거. 기존 인증 아래 사용자가 요청하면 확보 가격·수량·통화로 기록. 없는 값은 0 대입 금지. challenge/달력/정산 대기 제거가 공용 인증 해제를 뜻하지 않음. | W6 |
| E-21 | 계좌 요율 미확인으로 조회/참고 비용 적용 비활성화 제거: 기존 사용자 입력>실측>공식 기본 우선순위 사용. 지수 partial/증명만으로 지표 버튼 전체 잠금 제거, 실제 계산에 필요한 N개 확보 여부로 결과 표시. | W6 |

`A-CHK1`, E-16 paper 실제 지원 범위, E-19 기존 명시적 승인 정보의 저장 위치는 기술 검토의 필수 확인 항목이다. 사용자 결정을 다시 요구할 빈칸이 아니라 호출자·소스·기존 계약 대조 항목이다. 근거가 없는 구현 확장을 초안에서 승인한 것으로 해석하지 않는다.

## 6. 3단계 — C 18건 공통화 순서·소유

**판단:** 이번 원문 흐름·표시·소비 경계와 결합된 공통화는 아래 W7~W10의 순차 작업으로 포함한다. 공통화 전체를 새 계획으로 넘겨 무기한 이월하지 않는다. 먼저 게이트를 제거해 단순해진 기존 함수로 다른 호출자를 옮기고 미사용 중복을 삭제한다. 단일 만능 시장 엔진·새 추상 계층·설정 프레임워크는 만들지 않는다. 브로커 전문/시장 고유 값만 어댑터·기존 계약 데이터에 남긴다.

| C ID | 소유 파일/기존 공통 도착점 | 순서·위험 |
|---|---|---|
| C-01 | R/ls_overseas_chart.rs → history_cache·chart_observation | W7. LS 파서/전문만 유지, 캐시·페이지·응답 처리 중복 삭제. 실제 공급자 가격 기준·UC3 대조 값 보존. |
| C-02 | R/provider_minute_cache·us_chart_observation·us_chart_lane → 기존 캐시/관측·브로커 전송 제어 | W7. 차트 전용 예산/정책은 E-06·08에서 먼저 제거; TTL·취소 직접 소비자 확인. |
| C-03 | R/us_forming_{response,provider,session} → session_display_candle의 기존 흐름 | W7. 원문 당일 D와 자체 prefix 표시 객체 혼합 금지. |
| C-04 | R/session.rs·us_session.rs·us_session_authority.rs | W8. 기존 세션 경계·TZ 데이터를 공통 계산에 공급, 주문/차트 용도 구분 유지. 주문 검수 전 후속 주문 변경 의존 금지. |
| C-05 | R/us_master·us_ticker_identity 및 기존 종목 조회 | W9. 시장별 파일 포맷 파서만 분리; venue·symbol 정규화로 종목 충돌 방지. |
| C-06 | R/watch_bot/gateway.rs·helpers.rs | W4·W9. 미장 전용 stale flag는 먼저 삭제, 체결 이력 수집/정규화는 공통 소비에 합류. 브로커 응답 파서는 남김. |
| C-07 | G/market_overseas_chart*·market_us_minute_cache → market_chart_series·market_history_cache | W7. 중복 핸들러 내부를 공통 함수 호출로 변경, 기존 공개 route는 같은 동작으로 유지. 새 우회 route 추가 금지. |
| C-08 | G/overseas_index_time → market_index_*의 공통 처리 | W7. 지수 코드·기간 TR·TZ만 입력, 같은 값/오류 응답 소비. |
| C-09 | G/overseas_broker·orders·order_authority | W9. 계좌/주문 상태 처리 공통화; 브로커 전문·capability만 어댑터. 주문 금액·수량·결과 미확정 보호 직접 회귀. |
| C-10 | G/symbols_us_store·symbols | W9. 기존 종목 조회 공통 처리, 파일 포맷만 분기. |
| C-11 | api-gateway-go/ussession·G/ProjectMarketSession | W8. 공통 세션 projection 사용, 이중 시간표 삭제. |
| C-12 | L/sessions_us·sessions | W8. 동일 판정/스탬프 흐름에 기존 TZ·세션 입력 전달. 서버 관측 세션 보존. |
| C-13 | L/universe_us·universe·watchlist·demand | W9. 구독/관심종목 로딩 순서 공통, 식별자·브로커 채널 형식만 변환. 구독 소실/중복 방지. |
| C-14 | F/live/kr.ts·us.ts → 기존 chart-projection·상태/스트림 공통 소비 | W3·W10. 같은 표시·차트/주문 상태 매핑, 시세 전문 차이만 파서. |
| C-15 | F/lib/api/overseas-market.ts·market.ts | W10. 기존 공통 차트 응답 소비/오류 처리에 합류, wire 변환은 어댑터. 서버 W7 결과 뒤 수행. |
| C-16 | F/lib/markets/domestic-market-time·shared/us-session·overseas-market-utils·DeskPage | W8·W10. 서버 공통 세션 상태를 소비해 표시, 브라우저 자체 장 권위 재계산 제거. |
| C-17 | F/DeskTradePanel·DeskChartPanel | W10. 동일 주문 가능 상태·차트 prop 소비; 시장별 달력 재호출 제거. 브로커 capability·통화는 데이터. |
| C-18 | F/lib/boards/indices-data.ts | W7·W10. 원문 파서 다음 공통 지수 시계열 처리, 같은 표시/지표 소비. |

C-EX1~8의 공급자 요청/파서, 국장 수급 기능, TZ·세션·요율·통화·VI 고유 입력 및 이미 공용인 뉴스/기업정보 로더는 유지한다. 파일 이름이 `us`라는 이유만으로 통째 삭제하지 않는다. 실제 중복 동작을 기존 공통 함수에 옮겨야 완료다. W7~W10에서 안전한 기존 도착 함수가 확인되지 않는 소단위만 총괄에 실제 원문·필요 범위를 돌리고, 새 추상화를 임의 구현하지 않는다. 그 항목을 완료로 처리하지 않는다.

## 7. 계약·문서 개정 원문안

아래 문구는 **미래 구현의 동시 개정안**이다. 이 계획 작성 커밋에서 계약 파일은 수정하지 않는다. 개별 W가 코드와 해당 계약을 함께 소유하고 통합 담당이 중복 편집을 취합한다.

### 7.1 docs/project-contracts.md 현행 결정 정정·17-2 UC-5

> **달력 목적(2026-11-09 사용자 결정):** 달력은 실주문 경로의 휴장일·거래 시간 변경 안전 검사와 일정/시간 표시에 사용한다. 달력의 부재·미확인·만료·변경·기대 슬롯 불일치·완전성/증명 부족을 이유로 증권사가 반환한 정상 봉의 조회·저장·캐시·집계·표시·지표·전략·워치봇 사용을 거부하거나 범위를 잘라내지 않는다. 공급자 응답 봉은 거래량 0을 포함해 원문 값과 출처를 보존한다. 거래량 0의 OHLC 범위 검사만 면제하고 양수·유한 가격/유한·음수 아닌 거래량 검사는 유지한다. 손상된 행만 격리하고 정상 행은 계속 사용한다. 실주문 휴장·시간 안전 검사는 자료 조회와 독립적으로 유지한다.

> **KRX 값·자료 수용:** D/W/M/Y의 가격은 정규장 기준 공급자 값, 거래량은 공급자가 보고한 그날 전체 값이다. 이를 분봉 합성으로 바꾸지 않는다. 기존 다음 공식 거래일 20:10·달력 coverage·2026-09-14 경계를 자료 저장/사용의 허가 조건으로 삼는 규칙은 위 결정으로 대체한다. 공급자 현재 형성 봉과 과거 응답은 구분하되 달력 증명 대기로 정상 행 사용을 잠그지 않는다.

> **시장 공통 무거래 표시:** 분봉·일봉과 기존 지원 기간봉의 무거래 자리는 유지하고 값은 `-`, 거래량은 0으로 표시한다. 공급자 0거래량 봉은 정상 원문 봉으로 저장·계산한다. 공급자가 생략한 칸의 표시용 수평 봉은 기존 요청/세션 범위와 직전 실제 종가를 사용하며, 직전 종가가 없으면 값 없는 자리와 `-`를 표시한다. 첫 체결 이전·세션 전체 무거래·지원 중인 120/240분을 구현 편의상 제외하지 않는다. 표시 추정값은 공식 지표·전략·백테스트·워치봇·저장·원장 증거에 넣지 않는다. 진행 중/실패한 조회를 완성 봉이나 무거래 증거로 꾸미지 않는다. 정상 수신 자료는 계속 보이며 무거래를 「일부 구간 자료 없음」으로 가리지 않는다. 시장별 차이는 공급자 형식·세션/TZ 입력뿐이다.

공용 원칙 표의 「응답 증거→적격→확정→표시」「다음 공식 거래일 20:10」 및 17-1의 partial 신규 원문 전면 배제도 위 문구에 맞춰 대체 표시한다. 자체 오늘 표시 객체·추정 봉을 공식 입력에 넣지 않는 값 경계는 그대로 남긴다. 과거 결정 이력 자체를 소급 삭제하지 않고 현재 적용되지 않는 범위를 표시한다.

### 7.2 apps/open-trading-api/contracts/wts-official-calendar-v2.md

> Calendar freshness, import admission and schedule validation apply to live-order holiday/trading-time safety and calendar presentation. They do not admit, reject, truncate, erase or prevent persistence/use of broker candle responses. Missing, expired, changed or unverified calendar evidence does not block history queries, charts, indicators or strategy/watch-bot data input. Invalid calendar data must not authorize live orders. A frozen-history file and its hash are not a prerequisite for a new installation or broker-data access.

「More than seven days ... blocks orders and history admission」의 history 부분과 legacy frozen 파일을 모든 로더의 필수 전제로 삼는 설명을 위 원문으로 대체한다. 주문 안전에 필요한 공개 일정 검증은 유지한다. 관련 calendar v1/import/schema 문서의 같은 규칙도 참조를 함께 수정하며 proof 형상 설명을 새 자료 게이트로 삼지 않는다.

### 7.3 contracts/strategy/semantics.md (두 프로젝트 공통)

> **원문 봉과 표시 추정값:** 거래량 0을 포함하는 정상 공급자 봉은 원문 값과 출처를 유지하고 확보한 시계열로 사용한다. 달력 미확인, 완전성·proof·내부 receipt 부족만으로 시계열 평가를 중단하지 않는다. 실제 자료 개수가 부족한 계산은 확보 N봉으로 미준비를 표시한다. 표시 전용 `-` 추정값·자체 오늘 표시 객체는 공식 계산이나 저장에 넣지 않는다. 실제 조회 실패, 필요한 가격 부재, 주문 안전·자금/보유 원장 불일치는 별도의 사실로 다룬다.

> **완성봉·보호 커서:** 공급자 기간/시각에 따라 현재 형성 중인 봉과 종료한 봉을 구분한다. 달력 기대 칸 일치나 다음 공식 거래일 확인을 저장/사용의 전제로 삼지 않는다. 수신한 거래량 0 봉을 「처리 봉 없음」으로 삭제하거나 건너뛰지 않는다. 미확보 구간이나 표시 추정값을 가격이 관측된 봉으로 보호 상태에 반영하지 않는다. 기존 중복 처리 방지·재시작 커서·체결과 보호의 사건 순서·실손실 방지는 유지한다.

위 원문안의 의미가 기준이다. `YEAR_SOURCE_UNVERIFIED`·`YEAR_MONTHS_INCOMPLETE` 등은 달력/coverage 전면 거부를 삭제하고, 공급자 Y 원문이 있으면 그대로 사용한다. 기존 허용된 해외 지수 월봉→Y 계산이 남는 경우 실제 중복 키/가격 파싱 같은 계산 의미 검증만 남기며 다른 정상 원문 봉 전체를 폐기하지 않는다. 보호 커서 「달력 기대 칸」「NoTrade는 처리 봉 없음」 문구와 관련 fixture·manifest를 함께 개정한다. 사건 순서·고점/래치·수량/손익 산식은 변경하지 않는다.

### 7.4 나머지 소비 문서

- `docs/uc3-reconcile-journal-contract.md`: 「W/M/Y는 기존 N14-D 주말 창 큐」 및 주말 밖 실행 거부를 제거. 기존 공급자 원문 수신·대조·손상 행 기록과 재시도 사실은 남기고 새 repair lane·큐를 만들지 않는다.
- README·`docs/public-deploy.md`: 달력 원장/동결 사본 이관 없이 빈 설치에서도 국장·미장 자료 조회·차트·모의 워치봇 사용 가능, 달력 미확인은 실주문 안전에서 안내됨을 명시한다. 사용자 직접 자료 수집·개인 키·두 제품 독립 실행 원칙 유지.
- `docs/deployment-runbook.md`의 달력 admission/verified 수치를 자료 기능 인수 필수로 삼는 항목을 제거하고, 실주문 안전 mock·일정 표시·자료 인수로 정정한다. `.env` 신규 옵션을 추가하지 않는다.
- 관련 계약 JSON·생성 코드에 제거 필드가 연결되면 codegen **입력/생성기**를 먼저 수정하고 기존 스크립트로 필요한 산출물만 재생성한다. 생성물 직접 편집 금지. `CHANGELOG.md`·`docs/review-notes.md`는 통합 담당 단독 취합, 미완료만 backlog에 남긴다.

## 8. 시험 정리 — F 629케이스 처분 규칙

629개를 일대일 새 시험으로 바꾸지 않는다. 승인 동작·신고 반례·직접 소비자의 실제 값 변화가 실패로 드러나는 최소 검사를 남긴다. W0에서 기존 파일/함수별 `삭제/유지/교체`, 동작/이유, 담당 W, 실제 node ID를 표로 고정하고 구현에서 처분을 회수한다. 보고서에 없는 node ID는 조사 미확인으로 남기고 실제 소스에서 채운다. 필요 없는 새 시험·lint 도구는 만들지 않는다.

| 유형 | 조사 건수 | 처분 |
|---|---:|---|
| F-1 정적 문자열·AST·allowlist·문서 앵커 | 560 | 경로/이름/주석·분할 파일 목록·소스 조각 transpile 시험 삭제. 살아 있는 값 계약만 기존 실제 함수/컴포넌트/핸들러 행동 시험에 통합. 문서 단어를 제품 시험으로 교체할 의무 없음. |
| F-2 상수/설정/해시 자기 동등성 | 8 | 사본 동등성·비활성 후보 JSON 시험 삭제. 실제 catalog/라우터 해석·값 소비가 중요하면 기존 행동 시험에 통합. 배포 무결성 도구의 실제 해시 검증은 시험 자기동등성과 구분. |
| F-3 0건/skip/빈 every | 42 | 실제 결과 길이·처리 행/요청 수를 단언. 환경변수 헬퍼는 일반 PASS로 세지 않고 필요한 기존 격리 하네스로만 실행. 미실행을 성공으로 바꾸지 않음. 헬퍼를 없앨 땐 기존 러너 소비도 정리. |
| F-4 mock 반향 | 11 | 테스트 대상 자체의 고정 반환 mock 제거. 실제 MemoryLog/계산/핸들러를 임시 입력으로 실행하고 손익·가격·부호·기록값 단언. 외부 전송 mock은 유지. |
| F-5 약한 단언 | 8 | `not None`/예외 타입/부분 단어만 검사하는 것을 실제 수치·사유/상태·대상 종목·경계 결과 단언으로 교체. 불필요 변형 조합 추가 없음. |

architecture 경로·문자열 allowlist 시험은 W1의 게이트 제거와 함께 삭제한다: `wts_calendar_consumers.py`, `historical_source_boundary.py`, `n13_f1_raw_consumer_contracts.py`, `split_core_removal.py`, `split_gateway_removal.py`의 제거 구조 고정 검사부터 처리한다. `tradingagents_{runtime_delegation,korea_sources,regressions}.py`, `ui_components_contracts.py`, `global_navigation_contracts.py`, `agents_execution_wiring.py`의 구현 모양 고정, `test_intraday_document_*.py`의 문서 문자열 검사는 W11에서 삭제한다. `validation_suite_contracts.py`, `doc_sync_registry_integrity.py`를 지워도 실제 검증 명령·필수 CI는 무력화하지 않는다. 필요한 링크/정적 검사는 이미 있는 도구로 유지한다.

**정적 검사 유지 최소 목록:** `gateway_secret_response_contracts.py`, `broker_direct_call_contracts.py`, `dockerfile_include_contracts.py`, `fill_stream_contracts.py` 중 실제 비밀 노출·직접 호출 서비스·이미지 누락·내부 라우트 비노출 경계만 유지한다. 경로/주석 배치를 강제하는 내부 단언은 제거하고 실제 경계를 검사하도록 축소한다. 이것을 전부 행동 시험이라고 부르지 않고 보안/빌드 lint로 기록한다. `mock_account_boundary`·인증/자격증명 관련 파일도 이름만으로 유지하지 않고 W0에서 실제 안전 불변식과 중복 여부를 판별한다. 사용자 안전을 지키는 검사는 수량 목표 때문에 삭제하지 않는다.

프런트 `entry-load`, `chart-projection`, `desk-forming-panel`, `investor-rest-visibility`, `p8-f1-status`, `workspace-regressions`, `desk-session-forming-bar` 등의 **원문 읽기/슬라이스 검사 부분**은 삭제한다. 순수 함수 실제 입력/출력 시험은 유지하며, 변경한 흐름은 실제 훅/컴포넌트 또는 기존 Playwright로 검증한다. 새 테스팅 프레임워크를 설치하지 않는다. 기존 환경에서 훅 마운트가 불가하면 현재 Playwright의 실제 화면/API fixture로 해당 한 동작을 증명한다.

## 9. 작업 단위·검수·의존 순서

과도한 테스트·선제적 복잡도 금지. 소유 파일은 앞 절 표의 경로로 고정하며 공용 파일 동시 수정은 금지한다. 지금은 새 에이전트를 발주하지 않는다. 구현자는 각 논리 단위의 국소 검사 후 고정 커밋을 제출한다. **미검수 5개 또는 실질 추가+삭제 800줄 중 먼저 도달하면 묶음 검수**하며 시간대/저장/주문/계약 위험은 상한 전에도 안정화 직후 검수한다. 큰 삭제도 줄 수에 포함하고, 중복 파일 대량 삭제를 생성물로 제외하지 않는다. 한 논리 작업이 800줄을 넘으면 그 작업을 중간 고정 후보로 검수해 후속 의존을 쌓지 않는다. 상한 회피용 쪼개기는 하지 않는다.

| 단위 | 범위·소유 | 선행·완료 및 검수 |
|---|---|---|
| W0 | 조사 ID/실제 파일·시험 처분 목록, §7 계약 개정 준비 | Astra 검토·총괄 정본화 후. 수치 차이·F node ID·paper/직접 주문 경로를 실제 소스로 고정. 계약 원문은 해당 구현 W와 동시 반영. |
| W1 | R history_cache·expectations·calendar 연결·finality·query_window, A-01~14·E-03·0거래량 보존 | 원문 저장/응답과 손상 행 격리. architecture 차단 allowlist 삭제 포함. 저장/시간 계약 고위험, 안정화 직후 Sonnet. |
| W2 | R 미장 조회/관측·부분 응답, G 차트·지수·창, L 실제 관측 | W1 인터페이스 고정 뒤. A-16~19·23~31·33 및 E-05~08. 임의 예산·하드코딩 삭제. 국장·미장 같은 입력 대조 후 검수. |
| W3 | 원문/추정 공통 표시·N분 집계·0거래량·API proof/anchor·서버 수신 조건·live 갱신 | W2 뒤. B 전수·A-15·34·E-13~15. 데스크/워치봇/지수 실제 렌더·원문 값·취소 동작 검수. |
| W4 | R series_fetch·watch_bot/history·protect_ledger·evaluation·approval 및 작업 화면 | W1~3의 확정 인터페이스 뒤. A-09·20~22·E-17~19. 저장/원장/주문 소비 경계이므로 완료 직후 검수. |
| W5 | 실주문 휴장 안전 결속 확인·저녁 일괄 차단/읽기 제한 제거, order_api·G order/auth/kis | W1의 달력 분리 뒤. A-CHK1·E-09·16 및 KEEP1~5. 실제 주문 네트워크 없이 mock 승인/거부·전송 횟수 검수. |
| W6 | G/F 포트폴리오·pricing·지수 지표 활성 | W2~3 뒤. A-32·E-20~21. 실제 가격/통화 합계·수동 기록·기본 요율 행동 검수. |
| W7 | R/G 차트·캐시·형성봉·지수의 기존 공통 흐름으로 합류 | W2~4 검수 뒤 C-01~03·07·08·18 서버. 대형 삭제 예상, 800줄 후보마다 회수. |
| W8 | R/G/L 공통 세션 계산·F 세션 상태 소비 | W5 주문 안전 검수 및 W7 뒤. C-04·11·12·16. 선언 시간표는 보존, 현재 소비 경계/DST 대표 입력으로 검수. |
| W9 | R/G/L 종목·계좌/체결·주문·구독 공통화 | W5·8 뒤. C-05·06·09·10·13. 금액/수량/identity 위험별 고정 후보 검수. |
| W10 | F API/차트·주문 상태의 공통 소비로 정리 | W7~9 뒤. C-14~18 잔여. 공급자 파서 밖 시장 전용 처리 중복 제거, 실제 양시장 화면 검수. |
| W11 | F 유형별 잔여 시험 정리·기존 러너 선택 수정 | 변경 W에서는 관련 시험을 즉시 정리하고, 여기서는 남은 context/tradingagents/문서 시험 등을 회수. 행동·정적 lint·헬퍼·skip 집계를 구분해 처리 목록 종결. |
| W12 | 계약 동일 사본·문서 최종 취합, 격리 인수·통합 | 전체 유효 묶음 검수 뒤 지정 Sol이 임시 통합 후보 고정. 변경 패키지 검사·브라우저 인수·Claude 감사 뒤 개인 환경 반영. push/출고는 총괄이 별도 권한 확인. |

순서상 독립 단위의 병렬 여부는 총괄이 실제 소유 파일 겹침을 확인해 판정한다. W1과 W2의 calendar, W3와 W10의 kr/us, W4와 W9의 gateway/helpers, 공동 semantics는 각각 앞 단위 회수 후 다음 단위가 소유한다. 동시에 다른 worktree를 수정하지 않는다. 유효한 고정 후보·검사 입력이 같으면 증거를 재사용하고 영향받은 판정만 무효화한다.

## 10. 최소 검사·격리 인수

아래는 **미실행인 미래 검사 계획**이다. 계획서 보존에 제품 테스트·전체 회귀를 붙이지 않는다. 구현 때 기존 검사 이름/필터를 실제 선택 목록으로 고정한다. 존재하지 않는 새 테스트 이름을 실행했다고 기록하지 않는다.

| 입력·경로 | 검증할 실제 값/행동 | 연결 단위 |
|---|---|---|
| 빈 임시 data root, 달력·동결 원장 없음 + KIS 국장/LS 미장 fixture | 분·D 및 공급자가 지원하는 W/M/Y 조회가 어댑터에 도달, 응답 OHLCV/개수=저장 후 재조회 값. 달력 추가/갱신으로 원문 행이 바뀌거나 삭제되지 않음. | W1·2 |
| 정상 양수량·정상 0거래량·손상 행을 한 응답에 혼합 | 정상 두 행 저장·응답·지표/전략 입력 유지, 손상 행만 좌표/사유 기록. 0거래량을 표시 추정으로 오분류하지 않음. | W1·3·4 |
| 첫 체결 전/중간 빈 칸·세션 무거래, 직전 실제 종가 있음/없음 | 같은 공통 표시 함수에서 자리·`-`; 종가 있을 때만 수평 값. 추정값은 저장/공식 입력에 0개. N분 합계와 당일 열린 버킷 값 정확, 120/240분 기존 지원도 함수 단위 확인. | W3 |
| 일부 페이지+통신 실패, 과거 한 구간 부재, 달력 변경 | 받은 정상 봉 계속 보임·사용, 사실 상태만 표시. 잘못된 전체 OHLCV·미수신 거래를 발명하지 않음. | W2·3 |
| 달력 없는 모의 워치봇·충분한 실제 공급자 봉 | 전략 평가·모의 실행 성공, 원문 0거래량 행 사용, 추정 표시 제외, 실제 부족 N봉만 미준비. cursor/고점/래치·손익 직접 소비 값 유지. | W4 |
| 휴장·변경장·열린 NXT 저녁·달력 미확인 + mock 브로커 | 조회는 성공. 실제 주문 의도에 따른 휴장/미확인은 거부·전송 0회, 열린 지원 조합은 mock 전송 1회. 킬스위치·현금/한도·거래정지·결과 미확정 재송신 금지 유지. | W5·8·9 |
| 구버전 합성 캐시/작업·명시적 수동 승인·기존 스냅샷 | 기존 정상 행·선택 승인/통화/가격 유지, 내부 schema/proof·버전만으로 UI/실행 전체 잠금 없음. 운영 자료 이관·캐시 일괄 삭제 없이 reader 결과 대조. | W4·6 |
| 기존 설치 형식 fixture와 빈 설치를 같은 응답으로 실행 | API 값·계산값 동일. `-`는 실제 DOM/차트 데이터·툴팁으로 확인, 과거 스크롤·탭/종목 전환·늦은 응답 취소가 작동. | W10·12 |

기존 실행 진입점: Rust는 `apps/open-trading-api/core-engine-rust`의 `cargo test --locked <실제 기존 필터> -- --nocapture`; Go는 해당 모듈에서 `go test -json ./handlers -run <실제 필터>` 및 변경 시 `./kis`, `./auth`, 피드 패키지; 프런트는 `node --conditions=import --import tsx --test <실제 변경 *.test.ts(x)>`(현재 package.json의 Node TAP 진입점). tsc/build는 변경 패키지에서만 수행한다. Python 검증은 제품 Python 이미지의 기존 pytest 진입점으로 실행한다. 시험 대상 없는 문서/삭제는 관련 정적 정합성만 확인한다.

브라우저는 `tests/e2e`의 기존 Playwright·fixture를 사용한다. 실제 desktop-chromium 한 흐름에서 국장·미장 분/일 차트·무거래 `-`·과거 스크롤·모의 워치봇을 확인하고 전/후 캡처를 보존한다. 모바일은 변경으로 직접 영향받는 레이아웃/동작만 추가한다. 새 브라우저 체계·다중 TZ 전체 반복을 만들지 않는다. 격리 로컬 서버·임시 디렉터리만 쓰고 브로커 outbound는 fixture/mock으로 대체한다. 운영 볼륨·키·Docker 소켓을 마운트하지 않는다. 포트·Compose 프로젝트·Redis가 필요하면 발주 때 충돌 없는 값을 실제 고정하고 공용 서비스를 재시작하지 않는다.

기존 설치 인수는 기존 **파일 형식의 합성 fixture**로 수행하며 이번 계획 작업에서 개인/운영 데이터를 읽지 않는다. 이후 실제 개인 환경 인수는 총괄이 명시한 허용 범위에서만 수행한다. 과거 삭제된 0거래량 봉을 복원했다고 주장하지 않는다. 기존 정상 캐시는 계속 읽고 필요한 좌표만 기존 조회 동작으로 공급자에서 받는다. 자료 이관·전량 재수집은 이번 작업에 포함하지 않는다.

증거는 `docs/agent-ops-guide.md`의 요구사항→실제 구현 위치/주변 원문→테스트 입력→명령/로그 형식으로 남긴다. 가능한 `scripts/agent_ops.py run-test`로 종료 코드·선택 양수 건수·입력 해시를 기록한다. 삭제 수·발견 수·실행 수·skip 수를 분리하고, 0건/skip만 있는 실행을 통과로 쓰지 않는다. 시험 값 단언을 약화해 통과시키지 않는다.

개인 환경 반영은 11/04·11/05 사용자 결정에 따라 바뀐 패키지 범위 검사와 유효한 교차 검수·Claude 판정 후 진행한다. `bash scripts/validate-all.sh --full`은 실제 배포용 Docker 이미지 출고 전 필수로 이월하며 보존 커밋/각 묶음마다 반복하지 않는다. 실행하지 않은 최종 검사는 미실행으로 명시한다. 출고·push·실제 반영은 각각 구분한다.

## 11. Astra 검토 요청·미확인·종료 기준

검토 요청은 최신 결정의 자료 수용과 유지 목록의 주문 안전/값 구분이 충돌 없이 실제 호출자 전체에 적용되는지, §2.3의 원문 0거래량/생략 칸/진행 중 응답 구분과 §7의 과거 확정 게이트 대체가 요구사항을 축소하지 않는지다. C 공통화는 새 추상화 없이 기존 도착 함수로 제거할 수 있는 범위를 검토한다. 이 초안은 자기 검수 통과가 아니다.

미확인: F 629개 전수 node ID와 실제 파일 집계 차이, A-CHK1 실제 전송 호출자·기존 주문 reader 배선, E-16 paper 기능의 실제 허용 범위, E-19 이전 승인 의사 저장 상태, C 일부 항목의 기존 공통 도착 함수·정확한 삭제 규모, 양쪽 초안의 표시 렌더 표현 정합성·완성 시각의 기존 비달력 소비 위치. 모두 구현 전 W0/계획 검토와 직접 소스 대조로 회수한다. 실제 데이터·브로커 응답·브라우저 동작·제품 테스트는 이번 계획에서 실행하지 않았다.

이 계획 작업 종료는 PLAN 보존 커밋·REPORT·HEAD SHA 제출까지다. 제품 전체 완료는 A35/B13/C18/E21+KEEP5 및 F 처분표의 누락 없음, 빈/기존 설치 격리 인수와 실주문 안전 mock, 유효한 Sonnet 교차 검수·Claude 감사까지 충족할 때만 판단한다. 미확인·이월을 완료로 세지 않는다.

— Codx
