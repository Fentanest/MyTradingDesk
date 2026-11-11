# WTS-DEGATE W0 처분 목록 — Codx

기준 `1f816330db4e00fb6348ea553dd2991707fd2173`. PLAN 정본화 머리글 및 2026-11-09 22:2x/23:5x 사용자 결정을 적용한다. 이 목록은 구현 완료·시험 실행 증거가 아니다.

## 조사 항목별 위치·처분·담당

위치는 조사 기준 원문 좌표다. 같은 위치의 중첩 ID를 합산하지 않는다. R/G/L/F 약어는 PLAN §3과 같으며 구현 후 REPORT에서 후보 좌표로 회수한다.

| ID | 실제 위치 | 처분·동작 | 담당 |
|---|---|---|---|
| A-01 | `apps/open-trading-api/core-engine-rust/src/wts_calendar/import.rs:200-205, 253-259` | 표시 전환: 7일 상태가 봉 캐시·워치봇으로 전파되지 않게 연결 제거. 주문 reader의 유효성 검사는 별도 유지. | W1 |
| A-02 | `apps/open-trading-api/core-engine-rust/src/wts_calendar/frozen.rs:38-65` | 삭제: 동결 파일/SHA를 신규 설치와 데이터 경로 전제로 요구하지 않음. 주문은 실제 공개 일정 검사를 유지하며 자료 조회를 동결 사본에 묶지 않음. | W1 |
| A-03 | `apps/open-trading-api/core-engine-rust/src/wts_calendar.rs:104-112, 141-147, 249-258` | 완화: entry/live 검증은 주문·일정용으로 한정, continuity 시작일을 봉 수용 하한으로 쓰는 호출 제거. | W1 |
| A-04 | `apps/open-trading-api/core-engine-rust/src/candle_expectations/calendar.rs:117-141` | 삭제: 자료 사용의 calendar/import/special-hours 적격 거부. 기존 세션 입력은 시각·표시에만 사용. | W1 |
| A-05 | `apps/open-trading-api/core-engine-rust/src/candle_expectations/mod.rs:236-245` | 삭제: 슬롯 Unavailable로 공급자 조회·행 사용을 거부하는 연결. | W1 |
| A-06 | `apps/open-trading-api/core-engine-rust/src/candle_expectations/periods.rs:175-193` | 삭제: 한 날짜 미확인으로 D/W/M/Y 전체 중단. 공급자 기간봉 그대로 사용. | W1 |
| A-07 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:383-403` | 삭제: 호출 전 calendar_unverified bail, 요청한 범위 그대로 공급자 조회. | W1 |
| A-08 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:425-449` | 삭제: 기간 기대치 오류로 거부. 공급자 D/W/M/Y를 직접 저장/반환. | W1 |
| A-09 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:468-481` | 삭제: continuity 하한·달력 미확인 제한. 실제 요청 창·공급자 범위 사용. | W4 |
| A-10 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:713-728` | 삭제: 달력 오류로 API 미호출/빈 배열 반환. | W1 |
| A-11 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:911-943` | 삭제: 달력 슬롯 retain·continuity 이전 영속 거부. 정상 응답 전량 병합·저장. | W1 |
| A-12 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:968-999` | 삭제: expected 목록 중심 출력. 실제 정규화 행을 순서대로 반환. | W1 |
| A-13 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:1040-1046` | 삭제: 달력 generation 변경 때문에 받은 봉 삭제/미저장. 데이터 identity·실제 동시 쓰기 보호는 유지. | W1 |
| A-14 | `apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs:921-946, 1034-1043` | 삭제: normalize의 달력 의존과 valid 슬롯 밖 retain. 원문 행 검증·범위 정규화만 적용. | W1 |
| A-15 | `apps/open-trading-api/core-engine-rust/src/history_cache/minute_display.rs:26-33` | 완화: continuity/expected 성공이 표시 입력 전제가 되지 않음. 받은 행·기존 세션 입력 전달. | W3 |
| A-16 | `apps/open-trading-api/core-engine-rust/src/history_cache/display_acquisition.rs:132-146` | §2.4 전이표: 받은 실제 행 즉시 WAL/캐시 저장·bars 반환, failed/expired에도 보존. display_rows는 1분 미리보기로 분리. | W2 |
| A-17 | `apps/open-trading-api/core-engine-rust/src/us_session_authority.rs:344-350` | 완화: 달력 entry 실패가 차트 봉 사용 실패가 되지 않음. 선택 세션 문맥·기존 입력 시간표 보존. 주문의 미확인 차단은 분리 유지. | W2 |
| A-18 | `apps/open-trading-api/core-engine-rust/src/ls_overseas_chart.rs:3450-3487, 3550-3579, 3624-3637, 3698-3708` | 삭제: calendar_error로 원문 OHLCV null/투영 unavailable 처리. 실제 응답 봉 표시. | W2 |
| A-19 | `apps/open-trading-api/core-engine-rust/src/us_forming_response.rs:103-132` | 삭제: 달력만으로 오늘 공급자 봉 가림. 관측한 prefix는 표시 객체 그대로, 자체 전체 일봉을 발명하지 않음. | W2 |
| A-20 | `apps/open-trading-api/core-engine-rust/src/series_fetch.rs:1688-1709, 1904-1915` | 삭제: 달력 슬롯 오류로 전략/보조 시계열 적재 거부. 실제 확보 행·필요 개수로 계산. | W4 |
| A-21 | `apps/open-trading-api/core-engine-rust/src/watch_bot/history.rs:147-185, 752-760` | §2.5 시각으로 preview_visibility의 달력 오류·i64::MAX 대체. 기본/보조/벤치마크의 종료 전후 가시성·forming 선택 일치. 실제 확보 봉 수 사용. | W4 |
| A-22 | `apps/open-trading-api/core-engine-rust/src/watch_bot/protect_ledger.rs:369-413, 501-534` | §2.5 실제 수신 (라벨, 종료 시각)으로 apply_history·entry_cursor·readiness·소유 변경 초기화 구성. !verified/달력만의 ProtectGap 제거, 실제 조회 실패·필요 가격 부재·주문 안전 유지. | W4 |
| A-23 | `apps/open-trading-api/api-gateway-go/handlers/market_calendar_import_convert.go:208-211, 408-410` | 표시 전환: 미확인 상태는 일정·주문 reader에만. 자료 소비자의 admission 연계 제거. | W1·W5 |
| A-24 | `apps/open-trading-api/api-gateway-go/handlers/market_history_cache.go:133-140, 239-268` | 삭제: chartVerifiedStart 절단·빈 창 조기 반환. 기존 요청 범위 그대로 전달. | W2 |
| A-25 | `apps/open-trading-api/api-gateway-go/handlers/market_history_cache.go:144-192` | 삭제: 달력 미등재 날짜에서 역산 중단. 이미 있는 요청 날짜/개수·공급자 페이지 입력 사용. | W2 |
| A-26 | `apps/open-trading-api/api-gateway-go/handlers/market_chart_series.go:276-282` | §2.4: 238-245 partial bars 거절과 276-282 !Verified/Unverified 배열 삭제 둘 다 제거. 실패 메타+정상 bars 동시 전달. | W2 |
| A-27 | `apps/open-trading-api/api-gateway-go/handlers/market_overseas_chart.go:1213-1218` | 삭제: !Verified로 502/503+빈 배열. 실제 실패에만 오류, 받은 정상 행 유지. | W2 |
| A-28 | `apps/open-trading-api/api-gateway-go/handlers/market_us_minute_cache.go:53-65, 161-165` | 삭제: 달력 스냅샷 필수·미검증 거래소 결과 폐기. 실제 캐시/공급자 행 사용. | W2 |
| A-29 | `apps/open-trading-api/api-gateway-go/handlers/market_index_daily.go:52-57` · `market_index_freshness.go:46-63` | 삭제: 공식 날짜 admission 때문에 지수 unavailable. 공급자 원문·관측 시각 사용. | W2 |
| A-30 | `apps/open-trading-api/api-gateway-go/handlers/overseas_index_time.go:203-209` | 삭제: !Verified/Unverified만으로 503. 수신 지수 봉 전달. | W2 |
| A-31 | `apps/open-trading-api/api-gateway-go/handlers/market_minute_candles.go:167-181` · `market_cache_today_window.go:13-45` | 삭제: 60분/상위 분봉 전량 삭제·달력 없는 오늘 창 실패. 확보한 실제 버킷 전달. | W2·W3 |
| A-32 | `apps/open-trading-api/api-gateway-go/handlers/projection_display.go:380-384, 475-479` · `portfolio_http.go:860-866` | 삭제: 축 미확인/!history.Verified 때문에 평가가·기록 차단. 실제 확보 가격 사용, 없는 값은 미확인. | W6 |
| A-33 | `apps/open-trading-api/ls-market-feed/auction_lifecycle.go:35-38, 537-543` · `index_observation.go:1600-1606` | 완화: 달력 때문에 실제 예상체결/지수 관측 숨김 금지. 피드 시각·원문 상태를 표시; 신규 주문 진입 안전은 유지. | W2 |
| A-34 | `apps/open-trading-api/strategy_builder/frontend/src/lib/api/desk-history.ts:10-15, 58-65` · `DeskChartPanel.tsx:385-388, 1272-1275` | 삭제: 달력 오류 전용 영구 스크롤 잠금·안내. 기존 페이지 조회를 계속 제공. | W3 |
| A-35 | `apps/open-trading-api/contracts/wts-official-calendar-v2.md:95-100` · `contracts/strategy/semantics.md:52-54` | 삭제/대체: history admission·YEAR_SOURCE_UNVERIFIED의 달력/coverage 거부 의미 제거. §7 원문으로 개정. | W0 및 관련 W |
| B-01 | `apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs:234-237, 481-483` | volume==0을 absences로 빼지 않음. 정상 응답 행으로 유지. | W1 |
| B-02 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:960-963, 989-992` | absences 때문에 캐시·응답에서 0거래량 행 remove 및 block_new_buy 제거. | W1·W4 |
| B-03 | `apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs:997-1014` | 0거래량 버킷 누락·단일 빈 슬롯으로 전체 배열 사용 불가 제거. 원문 행 집계와 표시 추정을 분리하고 실제 값·합계 확인. | W3 |
| B-04 | `apps/open-trading-api/core-engine-rust/src/history_cache/minute_display.rs:50-53` | volume>0 수용 필터 삭제. 첫 양수거래 시각은 실제 체결 사실일 뿐 표시 허가 게이트로 사용하지 않음. | W3 |
| B-05 | `apps/open-trading-api/core-engine-rust/src/history_cache/display_acquisition.rs:138-141` | 부분 표시 volume>0 필터 삭제. 부분 수신 원문 0거래량 행도 유지. | W2 |
| B-06 | `apps/open-trading-api/ls-market-feed/candles.go:226-242` | 롤러가 만든 filler를 공식 공급자 봉처럼 배포하지 않음. 기존 공통 차트 표시 함수에서 관측 범위의 첫 체결 전/후 빈 자리도 처리; 피드에 가짜 체결·거래량 추가 금지. | W3 |
| B-07 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/minute-display-candles.ts:23-26, 45-57` | 60%minutes·first_trade·complete/proof 전제에 의한 표시 배제 제거. §2.3 기준의 기존 지원 주기·자리·직전 종가 적용. | W3 |
| B-08 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/chart-projection.ts:119-123` | 분봉·D/W/M/Y 원문 0거래량 자리·`-` 렌더. §2.4에 따라 partial/failed에도 bars 공식 계산·「부분 자료 기준」, partialMinutePatch는 미리보기만. 일봉 생략의 달력 합성 없음. | W3 |
| B-09 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/us.ts:570-571` | no_trade 상태라는 이유로 return null 제거, 공통 표시 함수로 전달. | W3 |
| B-10 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/DeskChartPanel.tsx:1337-1339, 1375-1379, 1420-1425` | 무거래/내부 미검증으로 「일부 구간 자료 없음」 배지·차트 가림·지표 전체 잠금 제거. 실제 불러오는 중/통신 오류만 짧게 표시. | W3 |
| B-11 | `apps/open-trading-api/api-gateway-go/handlers/market_history_cache.go:223-226` · `market_minute_candles.go:464-467` · `frontend/src/lib/boards/indices-data.ts:542-544` | no_trade/gap/내부 증명 때문에 경고/throw로 정상 차트 가림 제거. 실제 제공한 points 유지. | W2·W3 |
| B-12 | `apps/open-trading-api/strategy_builder/frontend/src/components/board/watch-bot/WatchBotStockChart.tsx:125-139` | 데스크와 같은 projectChartSeries 소비. 표시 추정을 워치봇 평가 API 입력으로 역전달하지 않음. | W3 |
| B-13 | `docs/project-contracts.md:130-133` | 분봉 일부 주기·첫 체결 이후라는 제한을 §7 원문으로 대체. | W0·W3 |
| E-01 | `apps/open-trading-api/api-gateway-go/handlers/market_chart_series.go:276-282` · `market_overseas_chart.go:1213-1218` · `market_minute_candles.go:167-181` | A-26·27·31: Verified 전량 삭제 제거. | W2 |
| E-02 | `apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:383-481, 713-728, 911-943, 1040-1046` · `candle_expectations/{calendar,mod,periods}.rs` | A-03~14: 기대치·달력 변경/완전성 때문에 조회·저장 차단 제거. | W1 |
| E-03 | `apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs:227-233` · `mod.rs:792-797, 810-812` | provider insert/파서에서 불량 행만 기존 진단 기록에 좌표·사유로 격리하고 다음 행 계속. HTTP 배치 전체 실패로 정상 행을 버리지 않음. | W1 |
| E-04 | `apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs:234-237, 481-483, 997-1014` · `mod.rs:960-963` | B-01~04: 0거래량 행 보존·계산, 무거래 신규 매수 일괄 잠금 제거. | W1·W4 |
| E-05 | `apps/open-trading-api/core-engine-rust/src/history_cache/query_window.rs:67-91` · `docs/uc3-reconcile-journal-contract.md:30` | query_window.rs·UC3의 주말 전용 조회/재대조 창 거부 제거. 공급자 W/M/Y 직접 조회를 기존 정상 전송 경로로 처리; 별도 예외 lane/재시도 정책 추가 없음. | W1·W2 |
| E-06 | `apps/open-trading-api/core-engine-rust/src/us_chart_lane.rs:64-83` · `frontend/src/components/markets/shared/desk/live/session-forming.ts:218` | us_chart_lane의 차트 전용 0.2건 제한 제거. 이미 있는 브로커 전송 큐·공식 호출 제한 사용, 과부하를 「오늘 자료 없음」으로 위장하지 않음. | W2 |
| E-07 | `apps/open-trading-api/core-engine-rust/src/us_forming_response.rs:235-242, 289-295` · `chart_view.rs:40-48` | 4페이지 초과라는 임의 상한 때문에 당일 공급자 봉 전체 숨김 제거. 실제 받은 prefix는 그대로 표시하고 현재 구간의 완성 일봉으로 합성하지 않음. 기존 이어받기 사용, 새 무한 재조회 없음. | W2 |
| E-08 | `apps/open-trading-api/core-engine-rust/src/provider_minute_cache.rs:7, 48-72` | provider_minute_cache의 NFLX 날짜/종목별 영구 정책 하드코딩 제거. 실제 응답·오류로 처리. | W2 |
| E-09 | `apps/open-trading-api/core-engine-rust/src/n18_order_guard.rs:84-107` · `api-gateway-go/handlers/order_authority.go:136-142, 236-241` · `DeskTradePanel.tsx:202` | n18_order_guard·order_authority·DeskTradePanel의 국내 저녁 일괄 차단 제거. 실제 선택 venue/세션·휴장·브로커 지원 주문 판정 유지; 예약은 기존 예약 접수 의미 보존. | W5 |
| E-10 | `apps/open-trading-api/strategy_builder/frontend/src/lib/api/desk-history.ts:10-15, 58-65` · `DeskChartPanel.tsx:385-388, 1272-1275` | A-34 과거 스크롤 영구 잠금 제거. | W3 |
| E-11 | `apps/open-trading-api/api-gateway-go/handlers/market_history_cache.go:133-140, 239-268` | A-24 조회 시작일 절단 제거. | W2 |
| E-12 | `apps/open-trading-api/core-engine-rust/src/ls_overseas_chart.rs:3450-3708` · `us_session_authority.rs:344-350` | A-17·18 달력 때문에 OHLCV null 제거. | W2 |
| E-13 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/chart-bar.ts:116-163, 223-245` · `useDeskLiveData.ts:660-720` | chart-bar·useDeskLiveData의 HTTP 권위 배열 대기로 연속 실시간 스트림 새 버킷 차단 제거. 실제 새 틱은 표시하고 접속 전 구간 전체 OHLC를 꾸미지 않음. 서버가 준 일봉/누적 원천과 scope 보존. | W3 |
| E-14 | `apps/open-trading-api/strategy_builder/frontend/src/lib/api/intraday-evidence.ts:144-171` | intraday-evidence 브라우저 SHA/proof·calendar_slots 재심사와 표시 강등 삭제. 필요한 응답 타입/시각/실제 수치 파싱만 유지, 사용하지 않는 proof 소비/생성은 함께 삭제. | W3 |
| E-15 | `apps/open-trading-api/strategy_builder/frontend/src/lib/api/web-session.ts:45` · `lib/api/minute-control.ts:9` | web-session/minute-control의 performance anchor가 조회 허가 조건인 연결 제거. 기존 요청 ID·서버 제한시간·abort/문맥 변경 취소를 사용하고 클라이언트 시계 보정 fallback을 새로 만들지 않음. 서버의 anchor 필수 수신 조건도 같은 단위에서 제거해 요청 단절 방지. 로그인 검사는 별개로 유지. | W3 |
| E-16 | `apps/open-trading-api/api-gateway-go/kis/client.go:235-258` · `auth/auth.go:173-183` | kis/client·auth의 읽기 origin/tuple allowlist 때문에 시세·계좌 읽기 거부하는 조건 삭제. 기존 토큰 캐시·rate limit·서비스별 자격증명 경계와 실주문 TR 보호 유지. paper 거부는 조사표 주장과 실제 normalizeMode·브로커 capability를 대조: 근거 없는 읽기 차단만 제거하며 이번에 새 모의 브로커 지원·키 UI·prod 대체 송신은 만들지 않음. | W5 |
| E-17 | `apps/open-trading-api/core-engine-rust/src/watch_bot/history.rs:147-185, 752-760` · `protect_ledger.rs:369-413, 501-534` | A-21·22: 달력/!verified만으로 전략·보호 평가 중단 제거. 실제 확보 가격/봉 수로 평가하고 실제 조회 실패는 사실대로 남김. 원장 잔고·주문 결과 보정 조건을 함께 지우지 않음. | W4 |
| E-18 | `apps/open-trading-api/core-engine-rust/src/watch_bot/evaluation.rs:1546-1571, 2075-2085` · `helpers.rs:67-82` | writer_receipt 파일·미장 전용 10분 flag 차단 제거. 기존 `watch_bot/execution_quality.rs:119-132::stale_quote_block_reason`은 **실전 지정가+비실시간 대체 가격**에만 유지(`evaluation.rs:3173-3178`). 모의·시장가·지표·전체 주문에 범용 age/시세 잠금으로 확대하지 않음. 새 임계값·receipt 대체 인증 없음. | W4 |
| E-19 | `apps/open-trading-api/core-engine-rust/src/watch_bot/approval.rs:8-16` · `WatchBotWorkspacePage.tsx:259, 700-740` | §2.6: 버전 기반 재승인 차단만 삭제. 명시 manual/automatic 유지, 필드 부재/시스템 기본 주입은 선택 이력 없음과 기존 기본 manual 유지 명시. 기존 작업 설정 변경 이후 automatic 적용. 새 질문·버전·잠금·자동 마이그레이션 없음. 보유 귀속 충돌 보호 유지. | W4 |
| E-20 | `apps/open-trading-api/api-gateway-go/handlers/projection_display.go:380-384, 475-479` · `portfolio_http.go:838-890` · `frontend/src/lib/api/portfolio-contract.ts:52, 61` | 달력 축·!verified·내부 schema version만으로 평가가/합계/수동 스냅샷 거부 제거. 기존 인증 아래 사용자가 요청하면 확보 가격·수량·통화로 기록. 없는 값은 0 대입 금지. challenge/달력/정산 대기 제거가 공용 인증 해제를 뜻하지 않음. | W6 |
| E-21 | `apps/open-trading-api/strategy_builder/frontend/src/components/settings/PricingSettingsPanel.tsx:63, 100, 352` · `IndicesWorkbenchPage.tsx:826` | 계좌 요율 미확인으로 조회/참고 비용 적용 비활성화 제거: 기존 사용자 입력>실측>공식 기본 우선순위 사용. 지수 partial/증명만으로 지표 버튼 전체 잠금 제거, 실제 계산에 필요한 N개 확보 여부로 결과 표시. | W6 |
| C-01 | `apps/open-trading-api/core-engine-rust/src/ls_overseas_chart.rs:1-7163` | W7. LS 파서/전문만 유지, 캐시·페이지·응답 처리 중복 삭제. 실제 공급자 가격 기준·UC3 대조 값 보존. | W7 |
| C-02 | `apps/open-trading-api/core-engine-rust/src/provider_minute_cache.rs:1-20` · `us_chart_observation.rs:1-20` · `us_chart_lane.rs:1-25` | W7. 차트 전용 예산/정책은 E-06·08에서 먼저 제거; TTL·취소 직접 소비자 확인. | W7 |
| C-03 | `apps/open-trading-api/core-engine-rust/src/us_forming_response.rs:1-25` · `us_forming_provider.rs:1-25` · `us_forming_session.rs:1-25` | W7. 원문 당일 D와 자체 prefix 표시 객체 혼합 금지. | W7 |
| C-04 | `apps/open-trading-api/core-engine-rust/src/us_session.rs:1-25` · `us_session_authority.rs:1-25` (대응: `session.rs:1-95`) | W8. 기존 세션 경계·TZ 데이터를 공통 계산에 공급, 주문/차트 용도 구분 유지. 주문 검수 전 후속 주문 변경 의존 금지. | W8 |
| C-05 | `apps/open-trading-api/core-engine-rust/src/us_master.rs:1-25` · `us_ticker_identity.rs:1-25` | W9. 시장별 파일 포맷 파서만 분리; venue·symbol 정규화로 종목 충돌 방지. | W9 |
| C-06 | `apps/open-trading-api/core-engine-rust/src/watch_bot/gateway.rs:437-452` · `watch_bot/helpers.rs:67-82` | W4·W9. 미장 전용 stale flag는 먼저 삭제, 체결 이력 수집/정규화는 공통 소비에 합류. 브로커 응답 파서는 남김. | W4·W9 |
| C-07 | `apps/open-trading-api/api-gateway-go/handlers/market_overseas_chart.go:1-25` · `market_overseas_chart_cache.go:1-25` · `market_us_minute_cache.go:1-25` (대응: `market_chart_series.go`, `market_history_cache.go`, `market_daily*.go`, `market_minute_*.go`) | W7. 중복 핸들러 내부를 공통 함수 호출로 변경, 기존 공개 route는 같은 동작으로 유지. 새 우회 route 추가 금지. | W7 |
| C-08 | `apps/open-trading-api/api-gateway-go/handlers/overseas_index_time.go:1-25` (대응: `market_index_daily.go`, `market_index_time.go`) | W7. 지수 코드·기간 TR·TZ만 입력, 같은 값/오류 응답 소비. | W7 |
| C-09 | `apps/open-trading-api/api-gateway-go/handlers/overseas_broker.go:1-25` (대응: `orders.go`, `order_authority.go`) | W9. 계좌/주문 상태 처리 공통화; 브로커 전문·capability만 어댑터. 주문 금액·수량·결과 미확정 보호 직접 회귀. | W9 |
| C-10 | `apps/open-trading-api/api-gateway-go/handlers/symbols_us_store.go:1-25` (대응: `symbols.go`) | W9. 기존 종목 조회 공통 처리, 파일 포맷만 분기. | W9 |
| C-11 | `apps/open-trading-api/api-gateway-go/ussession/ussession.go:1-25` | W8. 공통 세션 projection 사용, 이중 시간표 삭제. | W8 |
| C-12 | `apps/open-trading-api/ls-market-feed/sessions_us.go:1-25` (대응: `sessions.go:1-225`) | W8. 동일 판정/스탬프 흐름에 기존 TZ·세션 입력 전달. 서버 관측 세션 보존. | W8 |
| C-13 | `apps/open-trading-api/ls-market-feed/universe_us.go:1-25` · `watchlist.go:18-25` (대응: `universe.go`, `demand.go:148`) | W9. 구독/관심종목 로딩 순서 공통, 식별자·브로커 채널 형식만 변환. 구독 소실/중복 방지. | W9 |
| C-14 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/kr.ts:481-750, 1215-1580` vs `us.ts:550-900, 1088-1310` | W3·W10. 같은 표시·차트/주문 상태 매핑, 시세 전문 차이만 파서. | W3·W10 |
| C-15 | `apps/open-trading-api/strategy_builder/frontend/src/lib/api/overseas-market.ts:1-25` (2,656줄) vs `lib/api/market.ts` (1,147줄) | W10. 기존 공통 차트 응답 소비/오류 처리에 합류, wire 변환은 어댑터. 서버 W7 결과 뒤 수행. | W10 |
| C-16 | `apps/open-trading-api/strategy_builder/frontend/src/lib/markets/domestic-market-time.ts:76-90` · `DeskPage.tsx:254-265, 433-446` vs `components/markets/shared/us-session.ts:1-25` · `overseas-market-utils.ts:1-25` | W8·W10. 서버 공통 세션 상태를 소비해 표시, 브라우저 자체 장 권위 재계산 제거. | W8·W10 |
| C-17 | `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/DeskTradePanel.tsx:475-595` · `DeskChartPanel.tsx:340-345` | W10. 동일 주문 가능 상태·차트 prop 소비; 시장별 달력 재호출 제거. 브로커 capability·통화는 데이터. | W10 |
| C-18 | `apps/open-trading-api/strategy_builder/frontend/src/lib/boards/indices-data.ts:525-565` | W7·W10. 원문 파서 다음 공통 지수 시계열 처리, 같은 표시/지표 소비. | W7·W10 |

## F 함수별 처분 고정

architecture 기준은 일반 파일 43개/14,107줄(Python 41개). 아래는 AST에서 실제 찾은 함수 node ID다. 조사 629건은 전수 node ID가 없으므로 이 표의 실제 함수 수와 동일하다고 주장하지 않는다. 이 표 밖 F 대표는 다음 절에 고정하고 나머지 629건 대응은 W11 미확인으로 남긴다. 파일 통삭제가 아니라 함수·단언 처분이며 보조 tokenizer/scanner는 실제 남은 소비자를 확인한 뒤 함께 제거한다.

처분 `삭제`는 원문/구조/allowlist 단언이다. `교체`는 같은 함수의 값 행동 또는 안전 불변식만 유지하고 구조 단언을 삭제한다. `유지`는 실제 도구 실행/보안·빌드 lint이며 일반 제품 행동 시험으로 세지 않는다. 일반 실행의 skip/헬퍼는 양수 실행으로 세지 않는다.

| 실제 node ID (기준 줄) | 처분 | 동작·이유 | 담당 |
|---|---|---|---|
| `tests/architecture/agents_execution_wiring.py::test_tradingagents_gateway_exposes_execution_and_artifact_contracts` (17–35) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/agents_execution_wiring.py::test_agents_board_uses_live_meta_and_all_execution_mutations` (38–72) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/agents_execution_wiring.py::test_agents_board_keeps_live_write_safety_boundaries` (75–100) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/alpha_vantage_quota_contract.py::test_alpha_http_send_and_ledger_have_one_owner` (19–66) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/alpha_vantage_quota_contract.py::test_quota_endpoint_gateway_typed_client_and_corner_badge_are_wired` (69–98) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/backtester_contracts.py::test_strategy_preview_rejects_live_only_graphs_before_any_market_data_read` (11–33) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/branding_contracts.py::test_legacy_application_branding_is_absent_repo_wide` (100–113) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/branding_contracts.py::test_canonical_product_branding_covers_titles_headers_and_manifest` (116–132) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/branding_contracts.py::test_source_selection_preserves_existing_files_after_deletion_and_rejects_zero` (135–147) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/broker_direct_call_contracts.py::test_broker_hosts_are_confined_to_approved_services` (124–162) | 유지 | 비밀 비노출/직접 호출 서비스/이미지 include 경계 lint | W11 |
| `tests/architecture/builder_wiring.py::test_wts_keeps_import_and_execution_but_no_authoring_surface` (17–34) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/builder_wiring.py::test_graph_trigger_contract_is_identical_in_rust_and_import_execution_module` (37–71) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/builder_wiring.py::test_imported_fill_event_condition_sources_serialize_and_execute` (74–100) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_every_compose_built_image_carries_the_source_revision_label` (29–53) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_source_build_allowlist_matches_compose_and_has_one_builder_per_image` (56–89) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_deploy_path_rejects_an_external_revision_before_compose_build` (92–117) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/compose_contracts.py::test_deploy_stages_coordinator_until_ready` (120–133) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_manual_image_build_path_always_passes_the_actual_revision` (136–153) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_image_overrides_are_cli_only_and_preserve_10_service_9_image_contract` (156–200) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/compose_contracts.py::test_dev_init_derives_bind_directories_and_delegates_secret_provisioning` (203–239) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_runtime_secret_provisioning_owns_portfolio_hmac_without_printing_values` (242–257) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_compose_keeps_wts_go_rust_boundaries_without_backtest_services` (260–452) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_track_d_volume_cutover_uses_app_roots_and_exact_domain_mounts` (455–538) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_ls_market_feed_uses_explicit_config_and_coordinator_secret_only` (541–548) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_track_d_entrypoints_and_defaults_stay_inside_exact_mounts` (551–568) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_workspace_routes_stay_synchronized_across_registry_gateway_and_entry` (571–613) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_web_gateway_denies_core_direct_access` (616–634) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_web_gateway_compresses_large_payloads_without_gzipping_sse` (637–650) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_wts_ls_pool_has_only_prod_credential_input` (653–658) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_owner_secret_fingerprint_tracks_file_metadata_not_values` (670–680) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_materializer_removes_temp_file_when_replace_fails` (683–696) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_materializer_short_write_keeps_existing_file_and_retry_updates` (700–721) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_materializer_env_inline_comment_and_interpolation` (724–746) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/compose_contracts.py::test_materializer_env_escaped_double_quote_matches_compose` (750–756) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_deploy_passes_value_free_secret_fingerprints_to_plain_compose_up` (864–883) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_deploy_retry_after_failed_recreate_passes_the_new_fingerprints_again` (886–895) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_deploy_stops_before_compose_when_secrets_root_is_not_writable` (899–914) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/compose_contracts.py::test_build_refuses_to_label_uncommitted_build_inputs_with_head` (929–968) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_tokens_keys_and_local_artifacts_are_outside_every_build_context` (971–987) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_push_with_latest_pushes_version_and_latest_only_for_a_version_tag` (990–998) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_build_images_entrypoint_single_arch_builds_verifies_then_pushes_version_and_latest` (1001–1009) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_build_images_multi_arch_bakes_without_push_then_checks_inputs_then_pushes` (1012–1023) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_build_images_multi_arch_publishes_nothing_when_inputs_change_during_bake` (1026–1032) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/compose_contracts.py::test_push_accepts_the_nine_image_contract_and_pushes_nothing_on_bad_input` (1035–1054) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_sec_recovery_control_plane_is_secret_authenticated_and_single_worker` (13–55) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_sec_direct_transport_inventory_is_context_adapter_only` (58–74) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_tradingagents_stays_bundle_only_and_context_service_driven` (77–96) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_tradingagents_runtime_keeps_context_bundle_and_clear_api_after_jinja_retirement` (97–137) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_tradingagents_context_bundle_analyst_regressions_are_split_by_analyst_family` (142–152) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_provider_regressions_are_split_by_market_and_contract_slice` (157–530) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_provider_boundary_regressions_are_split_by_adapter_surface` (535–554) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_storage_regressions_are_split_by_cache_surface` (559–568) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_tests_never_write_the_compose_runtime_data_volume` (571–578) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_data_root_never_falls_back_to_the_source_tree` (581–591) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_app_regressions_are_split_by_endpoint_surface` (596–734) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_statement_history_regressions_are_split_by_table_and_ratio_surface` (739–759) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_scope_profile_regressions_are_split_by_market_and_alias_surface` (764–782) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_provider_common_keeps_split_contract_and_extractor_boundaries` (787–826) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_config_delegates_scope_profiles_to_schema_module` (831–858) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_panel_meta_keeps_report_and_filing_extractors_split` (863–887) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_panel_meta_keeps_financial_extractors_split` (892–917) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_panel_meta_keeps_content_extractors_split` (922–946) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_kr_provider_keeps_support_helpers_outside_bundle_builder` (951–981) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_kr_provider_delegates_bundle_build_to_builder_module` (986–1015) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_us_provider_keeps_support_helpers_outside_bundle_builder` (1020–1051) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/context_service_contracts.py::test_context_service_us_provider_delegates_bundle_build_to_builder_module` (1056–1087) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/doc_sync_registry_integrity.py::test_doc_sync_registry_all_paths_exist` (9–21) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/dockerfile_include_contracts.py::test_production_includes_outside_src_are_copied_into_builder` (64–76) | 유지 | 비밀 비노출/직접 호출 서비스/이미지 include 경계 lint | W11 |
| `tests/architecture/dockerfile_include_contracts.py::test_contract_detects_the_2026_09_23_missing_copy` (79–85) | 유지 | 비밀 비노출/직접 호출 서비스/이미지 include 경계 lint | W11 |
| `tests/architecture/env_contracts.py::test_documented_f2_operator_values_pass` (42–43) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_undocumented_f2_operator_values_fail_without_disclosing_value` (53–60) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_n13_auction_operator_switch` (64–68) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_n13_examples_only_never_reads_operator_env` (71–84) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_n13_switch_rejects_unknown_without_echo` (87–93) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_wts_rejects_numbered_broker_key_without_echoing_value` (96–103) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_web_public_origin_is_one_operator_setting` (106–110) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/env_contracts.py::test_live_order_operator_opt_in` (113–119) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/external_session_gate_contracts.py::test_nqes_observer_preserves_direct_and_gateway_error_shapes` (22–30) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/external_session_gate_contracts.py::test_nqes_observer_bounds_diagnostic_error_text` (33–36) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/external_session_gate_contracts.py::test_retired_nqes_timer_is_network_free_but_manual_diagnostic_is_preserved` (39–55) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/external_session_gate_contracts.py::test_nasdaq_observer_uses_checked_in_trade_event_and_manifest_intersection` (58–77) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/external_session_gate_contracts.py::test_nasdaq_terminal_evidence_requires_capture_or_explicit_reject` (80–94) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/external_session_gate_contracts.py::test_nqes_account_identity_accepts_success_and_standard_error_envelopes` (97–118) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/fill_stream_contracts.py::test_internal_route_is_registered_outside_api_group` (15–25) | 교체 | 내부 라우트 비노출·파일 비밀 경계 유지; 등록 순서/토큰 배치 단언 제거 | W11 |
| `tests/architecture/fill_stream_contracts.py::test_web_gateway_has_no_internal_location` (28–31) | 유지 | 내부 라우트 비노출·파일 비밀 경계 유지; 등록 순서/토큰 배치 단언 제거 | W11 |
| `tests/architecture/fill_stream_contracts.py::test_signature_and_file_only_secret_boundary` (34–44) | 교체 | 내부 라우트 비노출·파일 비밀 경계 유지; 등록 순서/토큰 배치 단언 제거 | W11 |
| `tests/architecture/fill_stream_contracts.py::test_compose_shares_a_file_path_and_no_inline_fill_secret` (47–57) | 유지 | 내부 라우트 비노출·파일 비밀 경계 유지; 등록 순서/토큰 배치 단언 제거 | W11 |
| `tests/architecture/gateway_secret_response_contracts.py::test_gateway_handlers_do_not_emit_token_fields` (15–25) | 유지 | 비밀 비노출/직접 호출 서비스/이미지 include 경계 lint | W11 |
| `tests/architecture/global_navigation_contracts.py::test_global_navigation_registry_lists_every_top_level_page_once` (43–66) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_global_rail_is_static_and_has_no_market_or_session_data_dependency` (69–92) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_global_rail_source_is_synced_to_workspace` (95–102) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_every_formal_shell_mounts_the_shared_global_navigation_frame` (105–120) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_formal_board_shell_has_no_duplicate_local_navigation` (123–127) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_system_status_is_admitted_and_operator_writes_use_the_login_session` (130–155) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_portfolio_is_admitted_and_automatic_page_reads_stay_tokenless` (158–238) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_generated_manifest_tracks_the_new_shared_mirrors_exactly` (241–248) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/global_navigation_contracts.py::test_global_rail_uses_flow_layout_at_both_responsive_modes` (251–258) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/healthcheck_contracts.py::test_compose_healthcheck_inventory_and_policy_are_explicit` (27–61) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/healthcheck_contracts.py::test_every_http_backend_exposes_live_ready_and_legacy_aliases` (64–100) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/healthcheck_contracts.py::test_gateway_readiness_lockstep_and_web_entrypoint` (103–119) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/historical_source_boundary.py::test_e5_historical_sources_have_repo_wide_exact_allowlists` (464–472) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_allowlists_are_static_exact_and_owned` (475–494) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_detectors_cover_direct_bypasses_across_languages` (497–522) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_m2_n17_fixture_exceptions_remain_exact_and_test_owned` (527–541) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_repo_scanner_rejects_empty_and_unallowlisted_synthetic_sources` (544–578) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_e3_consumer_bypasses_and_dead_price_adapters_stay_removed` (581–595) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_cal0a_fixture_exceptions_remain_exact_and_test_owned` (600–603) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_split_p4b_ax_and_rust_backtest_are_removed` (610–627) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_split_p3m1_order_account_paths_do_not_use_candle_storage` (630–668) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/historical_source_boundary.py::test_p3k2_chart_consumers_have_zero_candle_repository_calls` (671–683) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/http_error_contracts.py::test_error_code_mapping_and_service_fixtures_are_complete` (19–50) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/http_error_contracts.py::test_runtime_adapters_and_exclusions_are_narrow_and_explicit` (53–90) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/http_error_contracts.py::test_frontend_shared_error_parser_generated_mirrors_are_lockstep` (93–111) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/kis_minimization_contracts.py::test_execution_provider_missing_is_fail_closed_at_gateway_and_watch_bot` (22–38) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_kis_outbound_metrics_include_origin_and_auth_tokenp` (41–75) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_context_source_maintenance_tracks_all_builds_and_sec_sent_vs_skipped` (78–116) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_automatic_market_data_consumers_do_not_fall_back_to_kis` (119–135) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_broad_default_deny_gate_covers_new_automatic_market_data_files` (138–330) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_custom_live_root_and_cache_chart_route_precedes_generated_kis_route` (333–377) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_backtest_and_strategy_preview_execute_do_not_issue_kis_tokenp` (380–389) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_sec_and_kis_websocket_external_credentials_are_explicit_allowlists` (392–412) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_k2_ls_meaning_preservation_and_cftc_admission_are_wired` (415–468) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_coordinator_is_fail_closed_durable_and_uses_progress_not_daily_quota` (471–571) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_execution_account_and_orders_use_shared_scoped_singleflight` (574–605) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_ui_context_and_watch_bot_use_ls_without_generated_kis_consumers` (608–675) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_retired_u3_investor_observer_is_network_free` (678–688) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_engine_series_fetch_has_no_automatic_kis_data_fallback` (691–695) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_k4_master_legacy_and_runtime_documentation_gates_are_fail_closed` (698–738) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/kis_minimization_contracts.py::test_p3k3_product_history_is_bounded_kis_display_without_store` (741–758) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_all_active_ls_rest_callers_use_v2_and_docker_secret` (28–120) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_only_central_egress_receives_ls_rest_credentials` (123–142) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_runtime_secret_gate_checks_active_containers_without_printing_values` (145–154) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_deployment_tree_has_one_ls_rest_domain_and_credential_owner` (157–213) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_rust_gateway_feed_and_host_tools_submit_only_logical_v2_requests` (216–236) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_t8412_is_repo_wide_allowlisted_to_w2_closeout_only` (239–269) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_repair_caller_tr_matrix_and_executable_entrypoints_are_exact` (272–335) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_central_egress_owns_order_safety_readiness_and_wait_metrics` (339–352) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_ls_numbered_keys_are_masked_or_absent_from_compose` (355–359) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_obsolete_numbered_credentials_are_masked_after_env_file_merge` (362–394) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_coordinator_contracts.py::test_kis_single_realtime_key_reaches_only_feed` (397–425) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/ls_runtime_credential_contracts.py::WTSRuntimeCredentialTests::test_runtime_gate_ignores_candle_ls_url` (56–59) | 유지 | 실제 격리 shell 실행의 자격증명 소유 경계 | W11 |
| `tests/architecture/ls_runtime_credential_contracts.py::WTSRuntimeCredentialTests::test_runtime_gate_rejects_wts_nonowner_ls_url` (61–64) | 유지 | 실제 격리 shell 실행의 자격증명 소유 경계 | W11 |
| `tests/architecture/mk4_kis_pool_contracts.py::test_wts_single_kis_owner_materializer_and_shared_mounts` (14–30) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/mk4_kis_pool_contracts.py::test_mk4_reservation_is_wired_at_both_token_owners` (33–42) | 교체 | 인증·발급/전송 안전만 유지; 읽기 allowlist·배치 고정 제거 | W5·W11 |
| `tests/architecture/mock_account_boundary.py::test_mock_account_runtime_boundary_has_only_exact_explorer_exceptions` (203–212) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/mock_account_boundary.py::test_watch_bot_dry_run_and_registry_paper_metadata_are_preserved` (215–238) | 교체 | 읽기 paper 제한과 실주문 안전을 분리; prod 대체 송신 금지·인증 경계 유지 | W5 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_repo_wide_raw_consumers_have_exact_owners_and_boundaries` (466–471) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_zero_selection_and_new_raw_consumer` (474–484) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_raw_reader_alias_bypass` (487–494) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_astra_nested_module_alias_counterexample` (497–504) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_astra_nested_function_import_counterexample` (507–514) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_astra_function_pointer_counterexample` (517–524) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_astra_glob_import_counterexample` (527–549) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_scanner_rejects_astra_cross_file_reexport_counterexample` (552–574) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n13_f1_raw_consumer_contracts.py::test_n13_f1_non_executable_xlsm_exclusions_are_exact_and_owned` (578–589) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/n18_aftermarket_code_contracts.py::N18AftermarketCodeContracts::test_abolished_order_codes_remain_only_in_wire_rejects_and_reject_tests` (13–47) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/n18_aftermarket_code_contracts.py::N18AftermarketCodeContracts::test_generation_patterns_cover_multiline_representative_literals` (49–53) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/n1_data_ledger_contracts.py::test_market_freshness_reads_the_canonical_ledger_without_toss_or_provider_io` (20–28) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/playwright_smoke.py::test_playwright_suite_uses_only_promoted_ui_specs` (16–32) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/playwright_smoke.py::test_desktop_specs_cover_each_promoted_workspace` (35–73) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/playwright_smoke.py::test_retired_ui_routes_have_explicit_redirect_or_404_contracts` (76–88) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/playwright_smoke.py::test_mutating_e2e_paths_are_opt_in_and_live_writes_are_absent` (91–122) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/playwright_smoke.py::test_playwright_config_keeps_separate_desktop_and_mobile_projects` (125–131) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/playwright_smoke.py::test_mobile_specs_cover_navigation_layout_and_overflow_contracts` (134–190) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/split_core_removal.py::test_p4b_reference_scanner_checks_code_and_ignores_documentation_literals` (37–40) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_core_removal.py::test_p4b_allowance_rejects_new_references_and_empty_selection` (43–49) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_core_removal.py::test_p4b_remaining_core_has_only_explicit_retained_candle_dependencies` (52–61) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_core_removal.py::test_p4b_deleted_entrypoints_cannot_return` (64–76) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_core_removal.py::test_p4b_moved_wts_helpers_do_not_depend_on_removed_owners` (79–87) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_core_removal.py::test_p4b_wts_startup_keeps_state_admission_and_catalog_refresh` (90–94) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_gateway_removal.py::test_p4c_removed_routes_do_not_return_and_wts_history_stays_mounted` (11–28) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/split_gateway_removal.py::test_p4c_broker_transport_has_one_prod_key_and_no_collection_selector` (31–43) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/strategy_manifest_contracts.py::test_strategy_manifest_files_exist_and_match_sha256` (13–28) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/strategy_manifest_contracts.py::test_graph_node_kind_tables_match_canonical_schema` (31–52) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tr_registry_inference.py::test_nested_environment_branches_and_recent_period_override` (15–29) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tr_registry_inference.py::test_simple_environment_branches` (32–41) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_naver_helpers_to_split_module` (13–45) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_policy_helpers_to_split_module` (50–83) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_thinkpool_helpers_to_split_module` (88–130) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_community_helpers_to_split_module` (135–169) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_toss_helpers_to_split_module` (174–203) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_shared_helpers_to_split_module` (208–247) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_korea_sources.py::test_tradingagents_korea_sources_delegates_http_and_endpoint_helpers_to_split_modules` (252–306) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_production_ruff_scope_is_pinned_without_broad_ignores` (13–24) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_korea_sources_regressions_are_split_by_source_family` (27–76) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_runtime_regressions_are_split_by_runtime_surface` (81–366) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_memory_log_regressions_are_split_by_behavior_slice` (371–487) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_structured_agent_regressions_are_split_by_agent_surface` (492–518) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_capability_table_regressions_are_split_by_match_surface` (523–533) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_ollama_base_url_regressions_are_split_by_client_and_cli_surface` (538–577) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_api_key_env_regressions_are_split_by_mapping_and_prompt_surface` (582–606) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_google_client_regressions_are_split_by_api_key_surface` (611–618) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_runtime_state_regressions_are_split_by_path_and_persistence_surface` (623–628) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_crypto_asset_regressions_are_split_by_detection_filter_and_state_surface` (633–645) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_market_profile_regressions_are_split_by_detection_and_krx_surface` (650–658) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_ticker_symbol_regressions_are_split_by_normalization_and_context_surface` (663–668) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_safe_ticker_regressions_are_split_by_acceptance_and_validation_surface` (673–680) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_model_validation_regressions_are_split_by_catalog_and_warning_surface` (685–695) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_prompt_contract_regressions_are_split_by_role_surface` (700–707) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_doc_sync_regressions_are_split_by_registry_surface` (712–727) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_doc_sync_markdown_regressions_are_split_by_view_surface` (732–743) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_signal_processing_regressions_are_split_by_parser_and_adapter_surface` (748–753) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_graph_setup_regressions_are_split_by_spec_and_wiring_surface` (758–767) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_env_override_regressions_are_split_by_override_surface` (772–787) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_dataflows_config_regressions_are_split_by_isolation_and_merge_surface` (792–797) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_minimax_regressions_are_split_by_reasoning_and_tool_surface` (802–812) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_anthropic_effort_regressions_are_split_by_support_surface` (817–831) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_analyst_execution_regressions_are_split_by_plan_and_tracker_surface` (836–845) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_research_debate_regressions_are_split_by_heading_and_join_surface` (850–857) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_web_app_report_regressions_are_split_by_export_and_clear_surface` (862–877) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_sec_source_regressions_are_split_by_statement_surface` (882–895) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_checkpoint_resume_regressions_are_split_by_resume_surface` (900–909) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_deepseek_regressions_are_split_by_behavior_slice` (914–941) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_stocktwits_regressions_are_split_by_format_and_proxy_surface` (946–951) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_report_manifest_regressions_are_split_by_manifest_surface` (956–970) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_docs_keep_prompt_and_source_sync_checklist` (975–985) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_regressions.py::test_tradingagents_doc_sync_registry_delegates_human_matrix_rendering_to_doc_sync_markdown_module` (990–1033) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_report_artifact_helpers_to_runtime_reports_module` (13–78) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_restore_helpers_to_runtime_restore_module` (83–123) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_section_helpers_to_runtime_sections_module` (128–168) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_persisted_run_restore_loop_to_runtime_persisted_runs_module` (173–216) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_report_access_helpers_to_runtime_report_access_module` (221–293) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_model_helpers_to_runtime_model_module` (298–327) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_control_surface_to_runtime_control_service_module` (332–361) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_submit_helpers_to_runtime_submit_module` (366–406) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_query_helpers_to_runtime_query_api_module` (411–457) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_read_surface_to_runtime_read_service_module` (462–503) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_report_update_helpers_to_runtime_report_updates_module` (508–562) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_serialization_helpers_to_runtime_serialization_module` (567–621) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_chunk_update_helpers_to_runtime_chunk_updates_module` (626–675) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_event_helpers_to_runtime_events_module` (680–729) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_config_helpers_to_runtime_config_module` (734–790) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_lifecycle_helpers_to_runtime_lifecycle_module` (795–831) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_worker_helpers_to_runtime_worker_module` (836–876) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_storage_helpers_to_runtime_storage_module` (881–951) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_manager_callback_binding_to_runtime_manager_bindings_module` (956–997) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_private_manager_helpers_to_runtime_manager_bindings_module` (1002–1043) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_runtime_cycle_helpers_to_runtime_manager_bindings_module` (1048–1080) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_thread_glue_to_runtime_manager_threads_module` (1085–1144) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_run_execution_orchestration_to_runtime_run_service_module` (1149–1190) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_setup_helpers_to_runtime_setup_module` (1195–1235) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_execution_helpers_to_runtime_execution_module` (1240–1290) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_manager_api_helpers_to_runtime_manager_api_module` (1295–1353) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_artifact_helpers_to_runtime_artifacts_module` (1358–1397) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/tradingagents_runtime_delegation.py::test_tradingagents_runtime_delegates_graph_run_helpers_to_runtime_graph_run_module` (1402–1441) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_source_normalization_preserves_literal_values_and_token_boundaries` (73–89) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_0441_desk_uses_official_net_ranking_and_types_gross_values_unsupported` (92–122) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_investor_aggregate_desk_supports_kosdaq_scope_without_folding_to_kospi` (125–143) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_investor_trade_by_stock_daily_proxy_keeps_documented_blank_params_optional` (146–158) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_investor_time_trend_is_kis_0403_only_without_ls_paths` (161–259) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_domestic_live_feed_session_resolution_never_switches_the_selected_axis` (262–285) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_domestic_integrated_session_invariants_keep_selected_context_and_split_cache` (288–324) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_market_rules_reset_contract_discriminates_syntax_cases` (443–458) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_market_rules_reset_contract_fails_when_node_is_unavailable` (461–466) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_desk_live_visibility_guard_pauses_polls_and_reconnects_every_stream` (469–522) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_shared_design_tokens_document_the_only_responsive_breakpoints` (525–549) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_frontends_use_the_shared_icon_boundary` (552–572) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_frontend_hex_colors_live_in_shared_design_tokens` (575–589) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_mobile_sheet_history_preserves_next_state_and_consumes_navigation_marker` (592–631) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_mobile_desk_shell_reuses_controller_and_does_not_reimplement_sessions` (634–716) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_mobile_desk_chart_keeps_the_40dvh_floor_without_important` (719–736) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_frontend_test_script_collects_every_tracked_typescript_test` (739–759) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_retired_routes_are_gone_and_desk_settings_keeps_required_operations` (761–785) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_order_surfaces_keep_dry_run_controls` (788–840) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_formal_market_routes_use_live_desk_and_legacy_desk_is_removed_after_tick_gate` (843–952) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_domestic_code_normalization_stays_canonical_across_watchlist_and_orderbook` (955–1001) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_watchlists_and_symbol_search_stay_volume_backed_and_bootstrap_catalog` (1004–1019) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_browser_only_audit_items_now_use_workspace_volume_endpoints` (1022–1062) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_indices_route_uses_the_ds_workbench_and_legacy_surface_is_removed` (1065–1090) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_indices_workbench_keeps_chart_tools_session_colors_and_batched_polling` (1093–1139) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_m2_mobile_builder_and_watchbot_keep_existing_domain_controllers` (1142–1223) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_m3_mobile_satellites_and_indices_share_responsive_contracts` (1226–1330) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/ui_components_contracts.py::test_m4_workspace_pwa_candle_budget_and_measurement_contracts` (1333–1428) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_broker_api_spec_index_accepts_current_evidence_set` (25–33) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_manifest_pins_tools_packages_codes_and_counts` (36–102) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_rejects_a_new_or_increased_code` (105–157) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_deduplicates_same_cargo_diagnostic_across_targets` (160–226) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_rejects_dead_code_outside_exact_allowlist` (318–332) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_rejects_stale_dead_code_allowlist` (335–345) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_accepts_exact_dead_code_allowlist` (348–357) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_matches_same_named_dead_code_by_allowlist_multiplicity` (360–379) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_warning_checker_rejects_same_key_dead_code_multiplicity_increase` (382–394) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_validate_all_keeps_explicit_language_boundaries` (397–449) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_generated_drift_gate_pins_outputs_and_deleted_openapi_policy` (452–473) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_registry_overrides_own_preexisting_generated_handler_corrections` (476–498) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_strict_rejects_uniform_failure_without_changing_default` (501–539) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_same_go_failure_with_different_timings_is_uniform` (569–591) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_partial_not_run_reports_actual_zone_count` (594–603) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_container_source_snapshot_follows_tmpdir` (606–617) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_keeps_full_pytest_parameter_ids` (620–635) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_node_tap_skip_only_is_not_a_pass` (638–657) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_strict_go_suite_without_redis_test_env_is_not_run` (660–674) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_distinguishes_different_rust_failures_by_zone` (677–686) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_control_only_failure_is_unstable_not_pass` (689–699) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_zero_tests_is_not_run_and_real_pass_is_pass` (702–717) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_tz_matrix_go_package_with_only_skipped_tests_is_not_run` (720–742) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_ruff_upi_checker_fails_on_one_new_violation_with_empty_baseline` (831–844) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_ruff_upi_write_baseline_then_check_passes_and_keeps_other_entries` (847–886) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_ruff_upi_checker_reports_stale_entries_without_failing` (889–919) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_ruff_upi_checker_matches_across_line_number_shift` (922–961) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_ruff_upi_checker_rejects_write_baseline_for_other_tools` (964–982) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_validate_all_runs_ruff_upi_baseline_for_three_packages` (985–999) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_ts_ast_extractor_output_larger_than_pipe_buffer_is_not_truncated` (1002–1020) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/validation_suite_contracts.py::test_container_python_keeps_image_python_when_node_is_a_system_binary` (1023–1043) | 교체 | 실제 도구 실행의 종료/출력값 검증 유지; 정적 문구 단언 제거 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_execution_scope_writes_use_the_common_validator` (625–657) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_position_scope_axis_has_one_production_writer` (660–689) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_durable_ownership_erasure_and_orphaning_writes_are_allowlisted` (692–751) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_detects_synthetic_multiline_bypasses` (754–839) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_detects_durable_helper_zeroing_only` (842–859) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_connects_cross_module_zeroing_helpers` (862–879) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_follows_one_local_durable_alias` (882–898) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_excludes_diagnostic_only_alias` (901–915) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_does_not_treat_diagnostic_get_mut_as_erasure` (918–927) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_excludes_only_the_inline_test_module` (930–958) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_ignores_literal_brace_before_cfg_body` (961–978) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_understands_cfg_test_item_variants` (981–1001) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_excludes_external_test_modules_only` (1004–1028) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_architecture_scanner_uses_root_relative_exclusions` (1031–1035) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_config_inferred_is_anchored_but_has_no_producer` (1038–1072) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_runtime_routes_and_docs_are_wired_end_to_end` (1075–1459) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/watch_bot_wiring.py::test_watch_bot_scope_scanner_does_not_classify_equality_as_assignment` (1462–1464) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/web_session_contracts.py::test_session_gate_has_only_exact_public_exceptions` (11–32) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/web_session_contracts.py::test_external_tls_origin_and_local_bind_are_wired_without_new_settings` (35–53) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/web_session_contracts.py::test_nginx_isolated_fixture_covers_current_go_verify_contract` (56–66) | 삭제 | 원문·AST·내부 배치 고정 단언 | W11 |
| `tests/architecture/wts_calendar_consumers.py::test_p3g_wts_calendar_consumers_have_no_legacy_reader` (14–34) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/wts_calendar_consumers.py::test_request_consumers_reuse_process_calendar_reader` (37–47) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |
| `tests/architecture/wts_calendar_consumers.py::test_calimp_p3_start_and_manual_only_import` (48–57) | 삭제 | 자료 게이트 제거를 막는 경로/문자열/allowlist 및 그 검사기 시험 | W1 |

## F 잔여 대표·개별 단언

| 실제 파일·함수/단언 | 처분 | 담당 |
|---|---|---|
| `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/entry-load.test.ts:52` :: `actual flow runner aborts and fences stale REST/SSE after closing or changing context` (외 동일 파일 내 3건) | **행동 시험으로 교체** (`renderHook`으로 실제 `useDeskLiveData`를 마운트해 컨텍스트 전환·abort 검증) | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/chart-projection.test.ts:240` :: `partial projection suppresses 3m synthesis and panel history cannot re-enable indicators; finished restores mixed display` | **행동 시험으로 교체** (`DeskChartPanel` 실제 렌더 후 부분 응답→완결 응답 전환 시 지표 시리즈 데이터 검증) | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/desk-forming-panel.test.ts:214, 227` :: `R35-01 ...` · `W4a-F1 panel status-only changes preserve series effect dependencies and application identity` | **행동 시험으로 교체** (실제 컴포넌트에 상태 변경 props를 주입해 차트 인스턴스 재초기화 0회 및 `update` 인자 값 단언) | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/investor-rest-visibility.test.ts:6` :: `W1-F1 hidden transition stops the actual card poll...` | **행동 시험으로 교체** | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/p8-f1-status.test.tsx:95` :: `P8-T4-F1: 실제 주문 가능 수량과 보유 포지션은 2주 단일 접미사` | **행동 시험으로 교체** (`DeskTradePanel` 렌더 결과 DOM 텍스트 직접 단언) | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/strategy_builder/frontend/src/components/board/watch-bot/workspace-regressions.test.ts:38` :: `종목 차트의 끝나지 않는 요청은 실패 표시로 끝나고 화면 이탈 시 취소된다` | **행동 시험으로 교체** | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/desk-session-forming-bar.test.ts:320` :: `N15-R3-2 hook wiring: replace, connection-lost, expiry refresh; D-only render` (외 `PricingSettingsPanel.test.ts`, `portfolio-first-load.test.ts`, `desk-history.test.ts`, `system-status.test.ts`, `investor-aggregates-text.test.ts` 등 총 24개 파일 188케이스) | 순수 함수 단위시험 부분만 남기고 `readFileSync` 원문 검사 블록은 **삭제 후 컴포넌트 행동 시험으로 교체** | W3(관련 FE)·W11(잔여) |
| `apps/context-service/tests/test_secret_files.py:30` :: `test_owner_secret_files_allowlist_is_exact_static_consumer_set` | **삭제** (동일 파일 내 실제 파일 읽기/권한 행동 시험만 유지) | W3(관련 FE)·W11(잔여) |
| `tests/architecture/strategy_manifest_contracts.py:1` :: `test_strategy_manifest_files_exist_and_match_sha256` · `api-gateway-go/handlers/n18_broker_catalog_test.go:23` :: `TestN18A1FBrokerCatalogMatchesHashedFixture` · `n14_e_candle_batch_test.go:119` :: `TestN14R13CandidatePolicyIsInactiveArtifact` | 비활성 후보 아티팩트 시험(`TestN14R13CandidatePolicyIsInactiveArtifact`)은 **삭제**, 카탈로그는 실제 라우터 행동 시험으로 **유지/통합** | W3(관련 FE)·W11(잔여) |
| `apps/open-trading-api/api-gateway-go/handlers/n14_e_candle_batch_test.go:22, 69` :: `TestWA1GatewayCoreHTTPRoundTripServer` · `TestN15CGatewayActualRedisServer` (외 `n14_r13_gate_server_test.go:18`, `f2_e2e_helper_test.go:15`, `auth/issuance_test.go:120` 등 Go 환경변수 `t.Skip` 31건) | 외부 프로세스 기동용 헬퍼는 `cmd/` 또는 `testdata/` 보조 실행기로 분리(**일반 `go test`에서 삭제**)하고 실제 핸들러 시험은 `httptest`/`miniredis`로 상시 실행되게 **교체** | W3(관련 FE)·W11(잔여) |
| `apps/context-service/tests/test_us_sec_request_policy.py:838` :: `test_sec_audit_rotation_preserves_latest_actual_anchor` | `assert list(diagnostics.glob('sec-outbound-*'))` 비공백 단언 추가(**행동 시험 보강**) | W3(관련 FE)·W11(잔여) |
| `apps/tradingagents/tests/test_memory_log_benchmark_us_default.py:28` :: `test_unconfirmed_benchmark_still_records_watch_bot_fill_result` (외 `MagicMock` 반환값 동어반복 시험 11건) | 실제 `MemoryLog`(임시 디렉터리)에 기록된 수익률·손익 수치까지 단언하는 **행동 시험으로 교체** | W3(관련 FE)·W11(잔여) |
| `apps/tradingagents/tests/test_cli_no_console.py:48` :: `test_unrelated_errors_still_propagate` · `test_news_lookahead.py:209` · `test_social_lookahead.py:168` · `test_undated_tools_as_of.py:66` (외 약한 단언 8건) | 구체적 오류 원문/사유 코드 및 입력 경계값(경계 안팎 대조쌍)을 함께 단언하도록 **행동 시험 보강** | W3(관련 FE)·W11(잔여) |

## 경계·미확인

- A-CHK1: `main.rs:241 /api/orders/execute → order_api.rs:83–164 → kis_rest::submit_order`. 빈 휴일 집합 판정 결속은 W5. 이 작업에서는 전송 직전 안전 판정을 수정하지 않는다.
- B3/구 승인값: 명시 manual/automatic 보존, 필드 부재=manual. 버전 재승인 게이트만 W4에서 제거한다.
- paper: 현재 KIS/Kiwoom legacy paper/vps는 prod로 변환하지 않고 거부한다(`mock_account_boundary.py` 설명, `kis/client.go`, `auth/auth.go`). 기존 읽기 origin/tuple 거부와 공급자 capability 미지원은 W5에서 직접 대조한다. 새 paper 지원·키 UI·prod 대체 송신은 범위 밖이다.
- A-01~03: 주문 reader의 미확인 차단을 보존하고 자료 소비자와 분리한다. import 전역 7일 검증을 무조건 승인으로 바꾸지 않는다. A-23 G 소비처는 W5/W2 소유와 연결한다.
- F 보고의 148파일/629건과 실제 architecture 함수 목록은 분모가 다르다. 그 차이를 삭제 목표로 삼지 않는다. 명칭 없는 F-3/4/5 잔여 node ID, paper 실제 지원 tuple, C 공통 도착 함수는 해당 W의 미확인으로 남아 있다.
- W1 직접 행동 검사: 달력 없는 broker mock 저장·응답, 정상 V0/OHLC 범위 면제, 불량 1행 격리, partial 5행 실패 보존, 월봉 기간 끝 사용 시각. W2/W3 연결 전 부분 자료 사용 완료로 보고하지 않는다.

서명: Codx

## W1 종료 회수 — W1D (기준 50e2e36e 이후, 구현·검수 대기)

아래는 W1의 자료 조회·저장 소비 범위다. A-01~06의 공용 reader를 전역 완화하지 않는다. `candle_expectations::{calendar,mod,periods}` 및 `wts_calendar::{import,frozen}`은 일정 표시·주문·아래 W4 소비자에 남고, history_cache의 정상 행 조회·저장·시각 계산에서는 전제가 아니다. `expected`/`continuity_start`/`watch_bot_minute_window`는 history_cache 시험 입력용(`cfg(test)`); 표시 보조 `minute_display::input` 실패는 진단만 남긴다.

| ID/계약 | W1 처분과 직접 증거(함수명, 후보의 행 좌표는 REPORT-d) |
|---|---|
| A-01·02·03 | import 7일·frozen SHA·첫 달력 날짜는 자료 수용에 연결하지 않음. `degate_calendar_import_failure_does_not_propagate_to_history`, `degate_kis_keeps_zero_volume_and_quarantines_only_bad_rows`, `degate_ls_keeps_normal_rows_when_one_wire_number_is_invalid` |
| A-04·05·06 | 공용 engine은 표시·보호/가시성 소유로 유지, 자료 경로는 `observed_bar`·`provider::normalize`의 실제 행/비달력 시각만 사용. `degate_month_end_visibility_keeps_the_provider_label`, `degate_us_periods_use_period_end_daily_clock` |
| A-07·08·09·10 | 공급자 mock 조회·저장·응답은 달력 없음/손상에도 진행. A-09의 외부 watch_bot 깊이·보호 해석은 W4 소유. |
| A-11·12·13·14 | 실제 수신 행 정규화→병합→저장→bars, 달력 슬롯/세대 변화로 삭제 없음. `review_r2_week_and_day_keep_provider_rows_with_unknown_calendar`, `live4_krx_provider_values_survive_legacy_finality_version` |
| E-03·B-01·E-04(W1) | 불량 행 격리·정상 V0 원문 보존. 소비용 집계는 V>0 OHLC, 전량 V0이면 마지막 원문 종가. `degate_cache_load_quarantines_invalid_row_with_coordinate_diagnostic`, `degate_minute_aggregate_uses_only_positive_volume_prices`, `degate_minute_aggregate_all_zero_uses_last_source_close` |
| §2.4(W1) | display와 일반 조회 모두 기존 부분 저장 함수 재사용. 다음 페이지 송신 전 저장, 일반 실패/만료에도 실제 bars+실패 사유+verified=false. `degate_normal_second_page_failure_keeps_first_page_in_response_and_disk`, `minute_resume_kis_budget_resumes_received_prices_then_refreshes`, `w9_consumer_bound_daily_expiry_saves_progress_and_resumes` |
| §2.5(W1)·§7.3 | `observed_bar`의 epoch 종료/일봉 규약/기간 마지막 날 시각과 current_bar, 20:10 재-forming 제거. `forming_is_saved_and_replaced_once_after_session_close`, 위 KR/US 기간 시각 시험 |
| §2.6 | W1 변경 없음. 저장된 manual/automatic/부재=manual·버전 게이트 제거는 W4의 `approval.rs`·`model.rs`·`evaluation.rs` 및 기존 `approval.rs::tests::legacy_live_policy_requires_operator_admission_and_is_versioned_once` 소유. |
| F(W1) | `historical_source_boundary.py` 10함수, `n13_f1_raw_consumer_contracts.py` 9함수, `split_core_removal.py` 5함수, `split_gateway_removal.py` 2함수 삭제. `split_core_removal.py::test_wts_main_keeps_removed_broker_owner_boundaries` 유지. `wts_calendar_consumers.py` 3함수·빈 파일은 앞선 후보에서 삭제 완료. |

### W2/W3/W4/W5 인계 — 코드/시험을 소유 단위로 고정

- W2: `history_cache/mod.rs::read_owned`의 all-sessions 분기, `display_acquisition.rs::binding/api/drive`·`control.rs::controlled`의 실패/만료 전달·calendar hash, `revalidation.rs::acquire`, `us_session_authority.rs`·`ls_overseas_chart.rs`의 응답 가림, GW `market_chart_series.go`의 partial/!verified 두 거절. 기존 시험 `history_cache::tests::minute_resume::minute_resume_ls_keeps_transport_cursor_and_received_prices`(all-sessions), `history_cache::tests::first_minute::degate_partial_five_rows_survive_followup_failure`, `history_cache::tests::wts_minute_control_midday_cancel_fences_pages_storage_and_owner`. 일반 페이지 수신 행 보존을 이 연결 완료로 확대하지 않음.
- W3: `history_cache/minute_display.rs::input`의 일정 표시 보조, FE `chart-projection.test.ts::partial projection suppresses 3m synthesis and panel history cannot re-enable indicators; finished restores mixed display`. 부분 자료 MA5/N분·추정999 분리는 기존 PLAN §2.4의 양시장 인수로 회수.
- W4: `watch_bot/history.rs::preview_visibility/closed_daily_prefix_len`, `evaluation.rs`의 `history_cache::expectation_engine` 호출, `protect_ledger.rs::expected_slots/calendar_slots`, `history_cache/mod.rs::expectation_engine/WtsCalendar` 공유 어댑터. 시험 `watch_bot::history_tests::split_p3b_f3_minute_signal_tolerance`, `sw_p17_daily_context_actual_count_warmup_and_session_close`, `watch_bot::protect_ledger_tests::harness_b_calendar_gap_and_fill_order`, `f1_no_trade_and_calendar_entry_cursor`, `f1_operator_tracking_starts_at_adjustment_without_replay`. 달력 슬롯→실제 수신 봉 종료/커서, 보호 상태·승인 방식은 W4에서만 변경.
- W5: `session.rs` 전송 직전·Go `order_authority.go`/`kis_entry_gate.go` 및 달력 import의 주문 reader 적격성. 자료 조회 시험 통과를 실주문 안전 검수로 쓰지 않음.

삭제된 F 함수의 공유 토크나이저(`n13_f1_raw_consumer_contracts.py::_rust_tokens`)는 다른 architecture lint 소비자가 있어 유지한다. 더 이상 시험 함수가 없는 역사 allowlist·스캐너의 비활성 도구 정리는 W11에서 남은 소비자를 확인한 뒤 제거한다. 자료 수용을 막는 실행 단언은 남기지 않았다.
