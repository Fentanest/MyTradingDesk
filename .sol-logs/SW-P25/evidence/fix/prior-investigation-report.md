# SW-P25 — 보조 일봉 형성 중 값 판별

- 기준: `4ae3a296fb73fe500c5ab173ba1645243eef0461`, `w-sw-p25`.
- 요청: plan-and-implement, PLAN-FINAL-20261021 §5 G6, 결함이 없으면 제품 코드 무수정.
- 배정 원자료: `routing.json` — Claude Astra(고난도), Jev `astra` 0.67 / `opus` 0.32 / `sol` 0.01. 기존 착수 전 기록을 재사용했다.
- 상태: 실시간 공급 의심 판별·반례/정상 대조·변이 검사 종료. 제품 수정 없음. 미리보기 재생은 별도 결함으로 보고. 정식 Opus 5.5 검수·Claude 감사·push·배포는 수행하지 않음.

## 판정

**신고된 실시간 경로에서는 형성 중인 보조 일봉이 `last_closed`로 들어오는 결함을 재현하지 못했다. 기존 공급 필터가 실제로 차단한다.** 단순히 `aligned_source_index`에 마감 시각 검사를 추가하는 수정은 하지 않는다.

**별도 발견: WTS 미리보기 재생은 과거 시점의 보조 일봉 가시성을 보장하지 않는다.** 현재 시점에 닫힌 당일 봉을 포함한 context로 과거 15:00을 재생하면, 실제 15:00 실시간의 Hold가 Buy로 바뀐다. 이 발견을 제품 전체 무결함으로 덮지 않는다. 분리된 백테스트와 WTS 미리보기는 다른 실행 경로다.

## 원문·도달 경로

| 요구 | 확인한 원문 | 결과 |
|---|---|---|
| history_cache에 당일 형성 봉이 들어오는가 | `history_cache/mod.rs:734` — `if e.state == PeriodState::Forming`에서 공급 응답 봉을 `state`, `settlement_at`과 함께 반환 | 들어온다. 다만 저장 병합에는 닫힌 봉만 반영(`:699`) |
| 실시간 보조 시계열에 전달되는가 | `watch_bot/history.rs:650,670-676` — `collect_series_visibility`, `forming || b.state == PeriodState::Closed` | `last_closed`·기본값은 Closed만; 명시 forming은 부분값 허용 |
| 같은 계열의 forming/closed 혼용 | `graph_runtime/model.rs:452-483` | 상충하는 명시 조건은 오류, 조용히 forming으로 승격하지 않음 |
| quote 실행이 우회하는가 | `watch_bot/evaluation.rs:1456-1467,1748-1765,1807-1829`; `quote_runtime.rs:704` | quote는 기본 signal timeframe의 봉만 갱신. event 평가도 이후 같은 history context를 전달 |
| <= 정렬이 직접 원인인가 | `interpreter.rs:207-236,844-847,881,896` | `aligned_source_index`는 receipt 관찰 슬롯 수집용. 실제 지표/가격의 `align_series_to_base`도 <=이지만 공급 단계가 보조 봉 finality를 먼저 제한 |
| 일봉 확정 기준 | `candle_expectations/periods.rs:184-193,236-287` | 시장 달력·선택 세션의 확정 시각과 as_of로 Forming/Closed 판정. 단순 UTC 날짜 비교가 아님 |
| WTS 미리보기 | `main.rs:856-870,911`; `interpreter.rs:2084-2119` | 현재 now로 생성한 context를 과거 prefix에 재사용. replay 보정은 소비 해외지수 연봉만 대상으로 하며 일봉은 원래 UTC 날짜 라벨로 정렬 |

위 경로는 모두 `apps/open-trading-api/core-engine-rust/src/` 기준이다. 행 번호와 주변 원문·입력 해시는 `evidence/source-excerpts.md`, `evidence/input-hashes.json`에 보존했다. 운영 데이터나 실계좌를 조회한 결과가 아니라 원문 추적과 합성 게이트웨이 loopback 재현이다.

## 지정 반례·정상 대조

2026-10-02 KRX 정상일 합성 달력, 기본 15m, `self/1d` 및 `kospi/1d`. 전일 일봉 값 100, 당일 값 200, 조건 SMA(1)>150. 실제 `history::fetch → history::context → evaluate_graph_plan_with_context`를 실행했다. 400일 예열 자료는 fixture일 뿐 실데이터가 아니다.

| 시점(KST) | history 응답 당일 봉 | last_closed의 마지막 값 | last_closed 신호 | 명시 forming |
|---|---|---:|---|---|
| 15:00:00 | Forming | 100 | Hold | 200 / Buy |
| 16:09:59 | Forming | 100 | Hold | 별도 추가 실행 없음 |
| 16:10:00 | Closed | 200 | Buy | 별도 추가 실행 없음 |

각 대상에서 확정 시각은 `1790925000` (2026-10-02 16:10 KST)였다. 실제 운영일·다른 선택 세션의 확정 시각까지 이 fixture 결과로 일반화하지 않는다.

WTS 미리보기 재생의 구체적 반례: 16:10의 context와 15:00 기본 봉 prefix를 `build_replay_indicator_cache → evaluate_graph_plan_with_prepared_cache`에 전달하면 self·kospi 모두 **Buy**, 15:00 당시 context의 실시간 평가는 **Hold**. 진단 테스트의 replay=Buy assertion은 현 결함을 기록하는 관측값이며 올바른 기대값 또는 정식 통과 판정이 아니다.

## 분리된 백테스트와 비교

`/home/better0101/projects/mytradingdesk-backtest`의 `3cafdb694979df69bdd9d148c2a385edf928c89f`를 읽기 전용으로 확인했다. 확인한 두 파일의 미커밋 변경 없음. 해당 저장소 수정·검사 실행은 하지 않았다.

- `apps/open-trading-api/core-engine-rust/src/backtest_api.rs:875-890`: auxiliary forming을 명시 거부.
- `.../src/backtester/series_loader.rs:36-46,196-221`: 분봉 기본축의 국내 일봉 가시 시각은 날짜 UTC 자정+16시간. 15:00뿐 아니라 16:10 KST에도 그날 일봉은 숨겨진다. 국내 일봉의 실제 16:10 확정과 같다는 뜻이 아니다.
- 따라서 실시간의 달력 확정 필터, 분리 백테스트의 보수적 지연, WTS 미리보기의 과거 날짜 라벨 정렬을 동일한 의미로 보고하면 안 된다.

## 검사와 변경

| 검사 | 선택·실행 | 결과 |
|---|---:|---|
| `cargo test --offline --manifest-path apps/open-trading-api/core-engine-rust/Cargo.toml graph_runtime::interpreter::sw_p25_probe -- --nocapture` | 1개 진단 시험, 980개 제외 | 통과. 장중 반례·확정 후 정상 대조·명시 forming·재생 차이를 하나의 fixture로 확인 |
| `python3 -m pytest tests/architecture -q` | 318개 | **317 통과, 1 실패**, 245.20초 |
| `python3 -m pytest tests/architecture/agents_execution_wiring.py -q` | 3개 | **2 통과, 1 실패**, 1.23초. 전체 검사와 동일한 `test_agents_board_uses_live_meta_and_all_execution_mutations` |
| 마감 필터 제거 변이 | 1개 | **변이 검출**: cargo exit 101, `last_closed self 15:00:00` 기대 100/실제 200. 실패 1건, 980 제외 |

아키텍처 잔여 실패는 TS AST helper 출력 JSON 절단이다(전체 실행 char 16290, 단독 char 8073). 사용자 지시의 **P9 미통합 결함**으로 분리했다. 관련 소스·검사 기대값을 수정하지 않았다. 첫 전체 실행은 TypeScript 미설치로 294 통과/24 실패였고, lock과 같은 기존 5.9.3을 작업 공간에 독립 복사해 위 결과로 재실행했다. 기존 venv 실행기의 pytest 검색 및 `tradingagents` 모듈 검색 실패도 경로 지정으로 해결했다. pytest 자체 또는 기대값을 약화하지 않았다.

`evidence/*-receipt.json`과 원본 로그에 명령·환경·실제 종료·선택 건수·해시를 남겼다. `agent_ops.py run-test`는 기본 저장 위치가 작업 공간 밖 공용 `.git/agent-ops`라 사용하지 않고, 이번 지시의 작업 공간 한정을 지키기 위해 로컬 영수증을 작성했다. 로그 준비 실패를 통과로 계산하지 않았다. Rust는 이 진단 모듈만 실행했으며 실주문·운영 변경은 없다.

제품 런타임 변경은 없고 재현 중에만 `interpreter.rs` 끝에 cfg(test) probe 모듈을 연결했다. 아키텍처 전체 검사도 이 시험 연결이 있는 소스에서 실행했다. 시험 연결 제거는 제품 동작을 바꾸지 않으며 원복 해시를 따로 확인한다. 정식 검수 통과로 표시하지 않는다.

임시 probe 연결과 `history.rs:674` 변이는 모두 원본 바이트로 복원했다. 두 파일이 기준 커밋과 같은 SHA-256임을 `evidence/restoration.json`에 기록했다. P17 소유 줄·decision.rs 및 다른 제품 파일의 최종 변경은 없다. 작업 공간 안의 `target`·시험 임시 데이터·독립 복사한 TypeScript 의존성을 삭제했다. `/tmp`를 쓰지 않았다.

보존 대상은 이 보고서, `probe.rs`, `reproduce.sh`, 배정 사본, 근거·검사 로그/영수증뿐이다. `bash .sol-logs/SW-P25/reproduce.sh baseline`으로 정상·진단 시험, `... mutation`으로 기대 실패 변이를 재현할 수 있다. 재현 스크립트는 제품 입력이 HEAD와 다르면 시작하지 않고, 종료 시 원복 및 target 삭제를 수행한다. 모든 실제 Rust 실행은 종료했으며 대화 밖 실행·감시는 남기지 않았다.

## 후속

WTS 미리보기의 과거 일봉 선견은 실제 재현된 별도 결함이다. 정확한 세션 확정 시각을 재생까지 보존할지, 분리 백테스트의 보수적 가시 시각을 적용할지 범위를 정해 후속 수리해야 한다. 무조건 1봉을 빼거나 interpreter 전역에 시작시각+24h를 적용하면 실제 마감 후 정상 대조를 깨뜨리므로 채택하지 않았다. P17의 history.rs:294·decision.rs:249는 수정하지 않는다.

## 보존용 커밋

요청한 보존용 커밋을 위해 보고서·증거만 `git add -f`로 준비했으나 다음 오류로 index 갱신부터 실패했다.

```
fatal: Unable to create '/home/better0101/projects/mytradingdesk/.git/worktrees/w-sw-p25/index.lock': Read-only file system
```

사용자의 「막히면 변경만 남긴다」 지시에 따라 권한 우회·다른 작업 공간 사용 없이 파일을 남겼다. **커밋 없음**, HEAD는 `4ae3a296` 그대로다. 예정 메시지는 `docs: record SW-P25 auxiliary candle finality investigation`이며, 실행 가능 시 마지막에 `Co-Authored-By: Claude Opus 5.5 (1M context) <noreply@anthropic.com>`를 붙인다. `.sol-logs`는 gitignored이므로 일반 `git status`에는 이 보고서·산출물이 표시되지 않는다.

서명 — Codx
