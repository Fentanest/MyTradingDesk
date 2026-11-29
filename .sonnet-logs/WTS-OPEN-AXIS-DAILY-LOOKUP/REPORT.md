# WTS-OPEN-AXIS-DAILY-LOOKUP 보고 (Sonnet)

## 원인 확인 (dc41822c, 직접 대조)
- `handlers/last_known_prices.go` selectLastKnownPriceFromRecords: 열린 축이면 종목마다 `lastKnownDailyCloseDTOContext` → `cache.observation` → `projectionDailyValue` → 코어 `/api/history-cache`(증권사 재조회 가능). 응답 루프(`marketRedisLastKnownPrices`)는 직렬, 8초 기한 1개 공유. 조사 서술과 일치.
- `projection_close_cache.go` daily(): observation 항목 수명 5초 → 화면 주기마다 만료. 일치. (코어 간격 제한·증권사 쪽은 직접 재확인하지 않음 — 조사 보고서·원장 실측 인용.)

## 일봉 값 소비처 추적
일봉 DTO(`selected`)가 응답에 영향을 주는 경로는 세 가지:
1. `after(live, selected)` 경쟁 — 열린 축 신선 실시간 체결은 이 경쟁에서 이겨 응답 값이 된다(실측 샘플 5종목 전부 live_tick, 성공·실패 종목 모두).
2. `regularBars`(일봉 막대)는 `lastKnownRegularBasis`(last_known_traded.go:241)의 전일 종가 계산에 쓰이나, **`d.RetainedHistory` 가 있으면** 같은 정규 일봉을 저장분 읽기(`lastKnownTradedSnapshot`, 증권사 호출 없음)로 먼저 `regularRows` 에 읽어 `selected.regularBars` 를 덮어쓰고(748행), 없으면 같은 저장분에서 다시 읽는다. 즉 일봉 조회의 막대는 이 경우 쓰이지 않는다.
3. 시고저·거래량(`retained` 와 병합)은 저장분 쪽 값이며 일봉 DTO 값은 `retained` 가 같은 날짜·축일 때만 복사 — 실시간 체결이 이기면 live 의 시고저·거래량이 쓰인다.
→ 신선한 요청 축 실시간 체결이 선택되는 종목은 일봉 조회 결과가 응답 필드에 쓰이지 않는다.
※ 한계: `RetainedHistory` 가 없는 구성(저장분 읽기 미구성)에서는 일봉 막대가 전일 종가 원천이 될 수 있어 그 구성에서는 기존대로 조회한다(조건에 포함).
※ 이론상 일봉 관측(`daily_observation`)의 `CacheObservedAt` 이 live 시각보다 늦으면 일봉이 live 를 이길 수 있는 비교식(last_known_freshness.go:162~169)이 있다. 그 경우 수리 전엔 일봉 스냅샷이, 수리 후엔 실시간 체결이 표시된다(= 실시간이 더 정확한 쪽). 실측 샘플·가짜 코어 시험에선 live 가 이긴다.

## 변경 (last_known_prices.go 한 곳)
live 후보를 일봉 조회 앞으로 옮겨 계산하고, 「열린 축 + 요청 축 신선 live_tick + RetainedHistory 있음」이면 일봉 조회를 건너뛴다. 뒤쪽 live 선택 블록은 같은 값을 쓴다. 닫힌 축·실시간 없음/낡음·요청 축 아님은 기존 경로(조회 유지). 국장·미장 공용 한 경로, 시장 분기 없음. 기한·재시도·실패 표시 변경 없음.

## 시험
- 신규 `open_axis_daily_lookup_test.go`: 미장(regular)·국장(krx) 각 7회 조회에서 증권사 호출 가능한 코어 요청 0, `query_failed=false`·live_tick; 실시간 없는 경우는 조회 유지. 수리 전 코드로 실행 → 두 시장 실패(1회 조회 발생), 수리 후 통과.
- `go build ./...`·`go vet ./...` 통과, `git diff --check` 통과.
- handlers 전체(이름 필터 없음): 1차 실행에서 `TestMinuteResponseHandlersPreserveStateAndWire` 1건만 실패 — 환경변수 `REDIS_TEST_URL` 미지정(시험이 요구). 6416 포트는 다른 작업자의 Redis 컨테이너(`wts-realtime-sources-fixture-redis-f2`)가 쓰고 있어 내 컨테이너를 못 띄웠고(건드리지 않음), 그 컨테이너를 지정해 해당 시험 재실행 → 통과. 나머지 전부 통과(293s). 전체를 `REDIS_TEST_URL` 지정 상태로 다시 돌리지는 않음(미실행).
## 재생 대조
- 보존 자료(17:32·07:19·11:18·12:15·14:31·저녁 2137) 46행 수리 전(dc41822c)·후(HEAD) 출력 `diff` 동일. 단 이 재생 하니스는 실시간 체결 없이(`Quote{}`) 호출하므로 이번 변경 경로를 지나지 않음 — 동일은 당연한 결과임을 밝힌다.
- 보완: 실시간 체결 있는 국장·미장 호출을 수리 전·후 같은 가짜 코어로 JSON 전체 덤프 비교 → 동일.

## 남는 문제 (고치지 않음, 사실만)
- 실시간 체결이 없거나 낡은 열린 축 종목(일봉 조회 필요)은 여전히 직렬·요청 하나의 8초 기한 공유라, 종목 수가 많고 증권사 간격 제한(미장 초당 1회)이 있으면 뒤쪽이 `history_search_time_budget_exhausted`로 실패할 수 있다(코드상 확인: 루프 직렬, 기한 1개). 실측 재현은 안 함(실제 증권사 요청 금지).
- 일봉 조회 간격: 신선 체결이 있어도 낡은 체결로 떨어지면 5초마다 다시 조회.
## 제안
- 일봉 조회가 필요한 종목만 따로 묶어 코어에 한 번에 묻거나, 저장분이 오늘 구간을 이미 가졌으면 최신 구간 재조회를 코어에서 생략(코어 `history_cache/mod.rs` 726~742행 확인 필요 — 이번엔 코어 미수정).

판정: 구현 완료(검수 대기)
