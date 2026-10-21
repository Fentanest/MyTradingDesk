# SW-P25 — 보조 일봉의 형성 중 값과 미리보기 재생 수정

- 기준 `4ae3a296fb73fe500c5ab173ba1645243eef0461`, 작업 브랜치 `w-sw-p25`.
- 승인: plan-and-implement, PLAN-FINAL-20261021 §5 G6 및 2026-10-21 총괄의 미리보기 수리 지시.
- 배정: Astra 고난도 구현. 정식 검수 담당 Opus 5.5. 자기 구현의 정식 검수·Claude 감사·push·배포는 수행하지 않았다.
- 기존 조사 보고서는 `evidence/fix/prior-investigation-report.md`에 원문 그대로 보존했다. 그 보고서의 “미리보기는 후속” 및 “제품 변경 없음”은 이번 총괄 지시와 수정으로 대체한다.

## 판정과 계획

실시간의 신고 의심은 기존 공급 필터가 차단한다. history_cache에는 당일 Forming 봉이 있지만 `history::context`는 last_closed·기본 참조에 Closed만 전달한다. 명시 forming은 허용되며, quote 갱신은 기본 시계열에만 적용한다. 실시간 필터를 다시 만들지 않는다.

확인된 결함은 미리보기의 과거 시점 가시성이다. 현재 닫힌 일봉을 담은 context를 과거 15:00 기본 봉에 전달하면, 그날 날짜의 UTC 자정 라벨이 이미 과거여서 당일 종가가 보였다. 수정 계획은 기존 달력 확정 시각으로 미리보기의 보조 일봉 정렬 축만 만들고, 원래 날짜 라벨의 지표 계산과 실시간 공급은 유지하는 것이다.

## 요구사항별 구현·원문

아래 위치는 `apps/open-trading-api/core-engine-rust/src/` 기준이며, 원문 발췌·입력 해시는 `evidence/fix/`에 보존한다.

| 요구 | 위치와 주변 동작 | 판정 |
|---|---|---|
| Forming이 history_cache에 들어오는가 | `history_cache/mod.rs:734` — Forming 공급 봉을 state·settlement_at과 함께 반환 | 들어온다. 단 공급과 거래 입력은 다름 |
| 실시간 last_closed 보호 | `watch_bot/history.rs:721-727` — `forming || b.state == PeriodState::Closed` 이후 Candle로 변환 | 기존 필터 유지 |
| quote가 보조 일봉을 오염시키는가 | `watch_bot/evaluation.rs:1456-1467` — `apply_quote_to_forming_bar(&mut candles, signal_timeframe, tick)` | 기본 시계열만 갱신, 원문 무수정 |
| 원래 지적한 <= 정렬 | `graph_runtime/interpreter.rs`의 `aligned_source_index`, `align_series_to_base` | 전자는 receipt 슬롯 수집. 실시간 전체에 새 마감 규칙을 넣지 않음 |
| 기존 마감 기준 재사용 | `watch_bot/history.rs:108`의 `preview_daily_visibility` → `ExpectationEngine::expected_periods`; 정본 `candle_expectations/periods.rs:184-193,236-287` | 달력·시장·세션별 settlement_at 사용 |
| 일봉 지표 가시성 | `graph_runtime/interpreter.rs:426,700` — 원래 날짜 라벨로 지표·benchmark 교집합을 계산하고, 확정 시각 축에 정렬 | 재생 시점 전에 확정된 일봉만 사용 |
| 직접 가격 조건 가시성 | `graph_runtime/replay.rs:79-141` — 가격/조건 평가에는 확정 시각을 가진 복사본 전달 | 지표와 동일 경계 |
| 실제 미리보기 배선 | `main.rs:911` — 달력 복사본 생성 후 `replay_execute_preview_with_daily_visibility` 호출 | 운영 호출 경로 연결. 과거 테스트 전용 진입점은 cfg(test) |
| 최소 반례·정상 대조 | `graph_runtime/replay_daily_tests.rs:61,64` | 국장 self/kospi 및 미장 spx; 지표와 직접 가격 조건 |

새 설정·의존성·시장 시간표를 만들지 않았다. 원래 Candle/context의 날짜 라벨을 변경하거나 저장하지 않는다. 일봉 보조 계열을 소비하는 분봉 미리보기의 수정이며, 기존 해외지수 연봉(U35) 처리와 비분봉 기본축의 의미는 유지한다. P17의 history.rs:294, decision.rs:249, main.rs:712·802 부근은 손대지 않았다. history.rs는 원래 :104 앞에 미리보기 전용 함수를 추가했을 뿐 기존 공급 본문은 바이트 동일하다.

## 국장·미장 기준 및 재생 경로의 차이

- 국장: 기존 달력의 세션별 마감과 `venue_settle_hhmm` 확정 지연. 합성 KRX 정상일에서는 16:10 KST. 15:00 및 16:09:59에는 당일 일봉을 숨기고 16:10부터 노출한다.
- 미장: 기존 `periods.rs`의 일봉 finality는 정규장 종가 확정값이라도 전체 세션 종료까지 기다린다. 합성 정상일은 20:00 ET이며, 16:10 ET에도 숨긴다. America/New_York 변환을 기존 엔진이 수행하며 새 고정 UTC 오프셋을 넣지 않았다.
- 분리 백테스트: 기존 조사에서 읽은 별도 저장소 `3cafdb69`의 `backtester/series_loader.rs:210-219`는 국장 UTC 날짜+16시간, 미장은 ET 16:00 변환이었다. 이번에는 WTS 달력을 재사용할 수 있어 그 대체 기준을 채택하지 않았다. 별도 저장소는 수정·재검사하지 않았다.
- 필요한 날짜의 달력/확정 정보가 없으면 미리보기 오류로 반환한다. 달력 검증 구간 밖의 오래된 예열 일봉도 포함되므로, 해당 날짜의 권위가 없을 때 미리보기를 수행하지 못할 수 있다. 임의 시각이나 형성 중 값으로 보충하지 않는다.
- forming의 실시간 허용은 기존 동작 그대로다. 저장된 최종 OHLCV로 과거 형성 중 값을 복원하지 않는다. 이번 재생 일봉은 명시 forming이어도 확정 이전의 최종값을 노출하지 않는다.

## 검사 증거

| 검사 | 실행·선택 | 결과 |
|---|---:|---|
| `cargo test --offline --manifest-path apps/open-trading-api/core-engine-rust/Cargo.toml graph_runtime::replay -- --nocapture` | 4개(신규 반례 1·정상 1 + 기존 2), 978 제외 | **4 통과**, exit 0 |
| 정렬 호출 제거 변이, `graph_runtime::replay::daily_tests::daily_hidden_before_settlement -- --exact --nocapture` | 1개, 981 제외 | **검출**, exit 101. 15:00 KST self 지표 조건의 orders=1, 기대=0 |
| `python3 -m pytest tests/architecture -q` | 318개 | **317 통과, 1 실패**, 274.80초 |
| `python3 -m pytest tests/architecture/agents_execution_wiring.py -q` | 3개 | **2 통과, 1 실패**, 0.99초 |

아키텍처 실패는 두 실행 모두 `test_agents_board_uses_live_meta_and_all_execution_mutations`의 TypeScript AST 출력 JSON 절단(`char 16290`)이다. 사용자 지정 **P9 미통합 결함**으로 분리한다. 관련 제품·검사·기대값은 변경하지 않았다. TypeScript는 lock과 동일한 기존 패키지를 작업 공간 안에 독립 복사하여 검사했고 종료 후 제거했다. 기존 기준의 같은 실패 증거도 보존한다.

최초 새 target 컴파일 실행도 재생 4개 통과했으며 `cargo.log`에 보존한다. 영수증 확보 실행은 같은 모듈을 증분 재실행한 `replay.log`다. 나머지 Rust 모듈·전체 cargo test를 실행하지 않았다. 검사 입력·종료·선택 건수는 각 `evidence/fix/*-receipt.json` 참조. 변이 이후 통과 실행의 모든 기록 입력과 바이트 동일함을 `restoration.json`으로 확인했으므로 정상 검사를 다시 반복하지 않았다.

실시간 판별 재사용: `evidence/probe.log`, `probe-receipt.json`, `mutation.log` 및 기존 보고서. 당시 1개 합성 시험에서 self/kospi의 15:00·16:09:59 last_closed=100/Hold, 16:10=200/Buy, 15:00 forming=200/Buy를 확인했다. 공급 필터 제거 변이는 last_closed에 200이 들어와 실패했다. 운영 조회나 실주문 증거가 아니다. 재사용 대상 공급 본문·quote·history_cache·달력 원문이 기준과 동일함을 `evidence/fix/live-source-reuse.json`으로 확인했다.

이번 두 시험의 입력: 2026-10-01 종가 100, 10-02 종가 200, 기본 15m, SMA(1)>150 또는 보조 일봉 close>150. 마감 전 simulated_orders=0, 확정 뒤=1. 국장 self/kospi와 미장 spx의 합성 달력을 사용한다. 원본 날짜 라벨 유지도 확인한다.

`agent_ops.py run-test`와 route-record의 기본 저장소는 작업 공간 밖 공용 경로이므로, 사용자 작업 공간 한정을 우선하여 기존 JevClient와 로컬 실행 영수증을 사용했다. `run_check.py`는 실제 명령·환경·종료 코드·검사 요약·전후 입력 해시·로그 해시를 보존한다. 배정 보충은 `evidence/fix/routing.json`: Claude Astra 유지, Jev opus 0.66/astra 0.32/sol 0.01/unclear 0.01. 공용 배정 표는 수정하지 않았고 통합 담당이 취합한다. 원래 착수 전 기록은 `routing.json`이다.

## 1차 대조·정식 검수 인계

`evidence/fix/jev-check.json`의 첫 묶음 질문은 설명 없는 contradicted(0.58)를 반환했다. 실제 정렬 함수와 정상/변이 로그를 직접 다시 확인한 후, 빠져 있던 정렬 함수 본문을 보충하고 변이의 실패가 의도된 검출임을 분리한 질문 한 번만 수행했다. 제품 코드는 자동 재작성하지 않았다.

`jev-check-followup.json`: 달력 재사용 supported 0.89, 지표 정렬 supported 0.91. 직접 가격 0.71·검사 해석 0.41은 저장소 0.80 기준에 못 미쳐 **Jev상 미확인**으로 인계한다. 직접 실행한 가격 조건과 정상·변이 시험 로그는 위와 같다. 이를 Jev 전체 통과나 정식 검수 통과로 표시하지 않는다. Opus 5.5는 고정 후보의 미리보기 배선·원문·로그와 이 잔여 항목을 검수한다.

상태: **국소 구현·지정 검사 종료, P9 잔여 실패 및 Jev 일부 미확인 명시, 정식 Opus 5.5 검수 대기**. 분리 백테스트 자체, 과거 forming OHLCV 복원, 주·월봉의 별도 가시성 확대는 이번 구현에 포함하지 않는다.

## 정리·보존

- 실제 검사 프로세스는 모두 종료했다. 대화 밖 실행·감시를 남기지 않았다.
- 작업 공간 내 target, TMPDIR 시험 자료, 이번에 독립 복사한 TypeScript를 삭제했다. `/tmp`·실주문·운영 데이터 변경 없음.
- 제품 변경은 interpreter.rs, replay.rs, replay_daily_tests.rs, main.rs의 :911 호출, history.rs의 미리보기 전용 함수다. 공통 CHANGELOG·review-notes·배정 표는 병렬 소유 규칙에 따라 수정하지 않았다. 통합 담당이 이 보고를 취합한다.
- 제품·시험·원문·검사 증거 보존 커밋: `fb1ffd0c` (`fix: align preview auxiliary daily bars at calendar settlement`). 지정 Co-Authored-By를 포함했다. 이 문단을 확정하는 후속 보고 커밋에는 제품 변경이 없으며 위 테스트 입력 해시는 유지된다. push·정식 통합·배포는 수행하지 않았다.
- 한 번의 혼합 셸 호출에서 보고서 재-staging이 index.lock read-only 오류로 실패했으나, 이후 허가된 Git 전용 호출의 실제 보존 커밋은 성공했다. 권한 우회·승인 요청은 없었다. 원시 로그·원문 발췌의 공백은 증거 해시 보존을 위해 바꾸지 않았다. 제품 diff의 공백 검사는 통과했다.

서명 — Codx
