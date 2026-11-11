# API 명세 인덱스

이 디렉터리는 브로커 원본 대조 자료와 그 해설만 보관합니다. 한국어 문서가 유지 정본이고,
2026-06-04에 멈춘 영문 3개는 동결 이력으로만 남깁니다. 내부 서비스 표면은 아래 링크와
context-service 라우트 목록에서 찾으며, `docs/open-trading-api/`와 생성물 `openapi.yaml`은
통합·이동·수기 편집 대상이 아닙니다.

## 브로커 원본 포털

| 브로커 | 원본 포털 | 최종 대조 | 대조 결론 |
| --- | --- | --- | --- |
| Toss | [개발자 문서](https://developers.tossinvest.com/docs) · [OpenAPI JSON](https://openapi.tossinvest.com/openapi-docs/latest/openapi.json) | 2026-11-11 | OpenAPI v1.2.28 판올림(엔드포인트 33→40개, 스키마 90→109개, 섹터/랭킹/거래내역 신설), AsyncAPI v1.2.3(신규 채널 `realtime-conditional-order` 추가) ([대조 근거](./broker-api-changes-20261111-ko.md)) |
| Kiwoom | [REST API 가이드](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) | 2026-11-11 | API ID 345개→356개 (+11개 신규: 정규장 전용 차트 6종, 인포스탁 테마/섹터 3종, NXT/애프터마켓 순위 2종), 공지 68호 국내주식 계좌 TR 초당 1회 유량제어 축소(11/12 18:00 시행), 서머타임 종료(11/01) ([대조 근거](./broker-api-changes-20261111-ko.md)) |
| LS증권 | [OpenAPI 서비스](https://openapi.ls-sec.co.kr/apiservice) | 2026-11-11 | 42개 그룹(+1), 369 TR(+1: `session/clear` 웹소켓 세션 초기화 신설), 계좌당 세션 3개 유량제어(10/31 시행), 차트 TR `t8412`·`t8452` `krx_mmk_gubun` 필수 추가(10/22 시행), `t2301`·`t8460` `jisuconv` 10.2 포털 DB 반영 확인 ([대조 근거](./broker-api-changes-20261111-ko.md)) |
| KIS | [API 서비스](https://apiportal.koreainvestment.com/apiservice-summary) | 2026-11-11 | 엑셀 360시트→354시트(-6시트), **국내주식 재무분석 API 7종 2026-11-11 16:00 서비스 종료 및 호출 전면 차단**, 보안 강화 민감정보 Output 필드(`cano`, `acno10` 등) 삭제, GitHub MCP/유량제어 보강 ([대조 근거](./broker-api-changes-20261111-ko.md)) |
| DB증권 | [OpenAPI 서비스](https://openapi.dbsec.co.kr/apiservice) | 2026-11-11 | 183개 공개 API(+17개 신규 공개: 실시간 환전 5종, 해외주식 3종 등), 2026-11-14(토) 09:30~17:30 시스템 점검 전면 중단 공지 ([대조 근거](./broker-api-changes-20261111-ko.md)) |

### Toss

| 파일 | 상태·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`toss-open-api-structure-and-functional-spec-ko.md`](./toss-open-api-structure-and-functional-spec-ko.md) | 유지 정본; 공식 REST 구조·스키마 해설 | [개발자 문서](https://developers.tossinvest.com/docs) | 2026-11-11 |
| [`toss_openapi.json`](./toss_openapi.json) | 원본 대조 스냅샷; v1.2.28, SHA-256 `c5918961…ceb036a` | [canonical OpenAPI](https://openapi.tossinvest.com/openapi-docs/latest/openapi.json) | 2026-11-11 |
| [`toss_asyncapi.json`](./toss_asyncapi.json) | 원본 대조 스냅샷; 65,344바이트, SHA-256 `46669a36…3b9e7512` | [AsyncAPI](https://openapi.tossinvest.com/openapi-docs/latest/asyncapi.json) | 2026-11-11 |

공식 LLM 인덱스의 유효한 포인터는 [overview](https://openapi.tossinvest.com/openapi-docs/overview.md),
[Markdown API reference](https://openapi.tossinvest.com/openapi-docs/latest/api-reference/README.md),
[OpenAPI](https://openapi.tossinvest.com/openapi-docs/latest/openapi.json),
[AsyncAPI](https://openapi.tossinvest.com/openapi-docs/latest/asyncapi.json)로 흡수했습니다.

### Kiwoom

| 파일 | 상태·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`kiwoom-rest-api-structure-and-functional-spec-ko.md`](./kiwoom-rest-api-structure-and-functional-spec-ko.md) | 유지 정본; 2026-11-11 사본과 비교한 REST·WebSocket 구조와 기능 해설 | [REST API 가이드](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) | 2026-11-11 |
| [`kiwoom-rest-api.xlsx`](./kiwoom-rest-api.xlsx) | 공식 워크북 원본; 브로커 API 코드 근거로 존치 | [REST API 가이드](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) | 2026-09-19 |
| [`kiwoom-rest-api-structure-and-functional-spec.md`](./kiwoom-rest-api-structure-and-functional-spec.md) | 동결 영문판; 현행 판단에 사용하지 않음 | [REST API 가이드](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) | 정본 2026-11-11 · 영문판 동결 2026-06-04 |

### LS증권

| 파일 | 상태·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`ls-sec-openapi-structure-and-functional-spec-ko.md`](./ls-sec-openapi-structure-and-functional-spec-ko.md) | 유지 정본; 인증·TR·세션 구조 해설 | [OpenAPI 서비스](https://openapi.ls-sec.co.kr/apiservice) | 2026-11-11 |
| [`ls-sec-openapi-full-catalog-ko.md`](./ls-sec-openapi-full-catalog-ko.md) | 그룹·TR 전체 카탈로그 (369 TR) | [OpenAPI 서비스](https://openapi.ls-sec.co.kr/apiservice) | 2026-11-11 |
| [`ls-sec-openapi-tr-field-spec-ko.md`](./ls-sec-openapi-tr-field-spec-ko.md) | 사람이 읽는 전체 TR 필드 명세 원본 | [OpenAPI 서비스](https://openapi.ls-sec.co.kr/apiservice) | 2026-11-11 |
| [`ls-sec-openapi-tr-field-spec.json`](./ls-sec-openapi-tr-field-spec.json) | 기계 판독용 raw TR 필드 원본 | [OpenAPI 서비스](https://openapi.ls-sec.co.kr/apiservice) | 2026-11-11 |

마지막 두 LS 파일은 열린 외부 게이트와 주문·시세 구현이 참조하는 「브로커 API 원본」 근거이므로
크기와 무관하게 파일명 그대로 존치합니다.

### KIS

| 파일 | 상태·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`kis-domestic-bond-daily-chart-api-spec-ko.md`](./kis-domestic-bond-daily-chart-api-spec-ko.md) | 장내채권 일봉 `FHKBJ773701C0` query·연속조회 정본 | [API 서비스](https://apiportal.koreainvestment.com/apiservice-summary) · [공식 사용자 예제](https://github.com/koreainvestment/open-trading-api/blob/main/examples_user/domestic_bond/domestic_bond_functions.py) | 2026-09-02 |
| [`kis-open-trading-api-original-structure-and-functional-spec-ko.md`](./kis-open-trading-api-original-structure-and-functional-spec-ko.md) | 유지 정본; KIS 원본 샘플 저장소 구조·기능 해설 | [API 서비스](https://apiportal.koreainvestment.com/apiservice-summary) | 2026-11-11 |
| [`kis-open-trading-api-original-structure-and-functional-spec.md`](./kis-open-trading-api-original-structure-and-functional-spec.md) | 동결 영문판; 현행 판단에 사용하지 않음 | [API 서비스](https://apiportal.koreainvestment.com/apiservice-summary) | 정본 2026-11-11 · 영문판 동결 2026-06-04 |


### DB증권

| 파일 | 상태·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`dbsec-openapi-structure-and-functional-spec-ko.md`](./dbsec-openapi-structure-and-functional-spec-ko.md) | 현행 정본; 공개 API 구조·기능 | [DB증권 OpenAPI 서비스](https://openapi.dbsec.co.kr/apiservice) | 2026-11-11 |
| [`dbsec-openapi-tr-field-spec-ko.md`](./dbsec-openapi-tr-field-spec-ko.md) | API별 필드 전수표 | [DB증권 OpenAPI 서비스](https://openapi.dbsec.co.kr/apiservice) | 2026-09-24 |
| [`dbsec-openapi-tr-field-spec.json`](./dbsec-openapi-tr-field-spec.json) | 공개 API 원본 JSON 스냅샷 | [DB증권 OpenAPI 서비스](https://openapi.dbsec.co.kr/apiservice) | 2026-09-24 |

## 비교 문서

| 파일 | 상태·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`4-broker-detailed-comparison-ko.md`](./4-broker-detailed-comparison-ko.md) | 4사 비교 유지 정본; LS SOR 오기 정정 | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 2026-09-04 |
| [`broker-api-changes-20261111-ko.md`](./broker-api-changes-20261111-ko.md) | 2026-11-11 공개 명세·공지 전수 재대조 | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) · [DB증권](https://openapi.dbsec.co.kr/apiservice) | 2026-11-11 |
| [`broker-api-changes-20261003-ko.md`](./broker-api-changes-20261003-ko.md) | 2026-10-03 공개 명세·공지 전수 재대조 | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 2026-10-03 |
| [`broker-api-changes-20260924-ko.md`](./broker-api-changes-20260924-ko.md) | 2026-09-24 공개 명세·공지 재대조 | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 2026-09-24 |
| [`broker-api-changes-20260919-ko.md`](./broker-api-changes-20260919-ko.md) | 2026-09-19 4개 증권사 API 변경 명세 | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 2026-09-19 |
| [`attachments/MANIFEST.md`](./attachments/MANIFEST.md) | 2026-09-19·24·10/03·11/11 수집 원본(KIS 전체 문서 엑셀, Kiwoom 명세 JSON, Toss OpenAPI/AsyncAPI, GitHub 샘플 zip, LS TR property 원본)의 URL·시각·SHA-256과 미확보 목록 | 각사 포털·GitHub | 2026-11-11 |
| [`sor-routing-delta-briefing-20260904-ko.md`](./sor-routing-delta-briefing-20260904-ko.md) | KIS·키움·LS·Toss SOR field, mock serializer, 사전 차단 델타 | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) + 로컬 SHA-256 | 2026-09-04 |
| [`toss-vs-kiwoom-ls-kis-comparison-ko.md`](./toss-vs-kiwoom-ls-kis-comparison-ko.md) | 통합 이전 비교 이력; 4사 정본으로 superseded | [Toss](https://developers.tossinvest.com/docs) · [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [LS](https://openapi.ls-sec.co.kr/apiservice) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 정본 2026-09-19 |
| [`kiwoom-vs-kis-detailed-capability-comparison-ko.md`](./kiwoom-vs-kis-detailed-capability-comparison-ko.md) | 통합 이전 비교 이력; 4사 정본으로 superseded | [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 정본 2026-09-19 |
| [`kiwoom-vs-kis-detailed-capability-comparison.md`](./kiwoom-vs-kis-detailed-capability-comparison.md) | 동결 영문 비교 이력; 4사 정본으로 superseded | [Kiwoom](https://openapi.kiwoom.com/guide/apiguide?dummyVal=0) · [KIS](https://apiportal.koreainvestment.com/apiservice-summary) | 정본 2026-09-19 · 영문판 동결 2026-06-04 |

## 브로커 외 표면

| 파일 | 표면·용도 | 원본 | 최종 대조 |
| --- | --- | --- | --- |
| [`alpha-vantage-api-spec-ko.md`](./alpha-vantage-api-spec-ko.md) | Alpha Vantage transcript·무료 한도·비권위 로컬 카운터 계약 | [공식 API 문서](https://www.alphavantage.co/documentation/) · [공식 FAQ](https://www.alphavantage.co/support/) | 2026-09-01 |
| [`finnhub-api-spec-ko.md`](./finnhub-api-spec-ko.md) | Finnhub 무료·유료 API와 context-service 배선 | [공식 Swagger](https://finnhub.io/static/swagger.json) | 2026-08-19 |
| [`toss-internal-web-api-reusable-structures-ko.md`](./toss-internal-web-api-reusable-structures-ko.md) | 비공식 Toss WTS read 구조; 공식 API와 분리 | [tossinvest-cli](https://github.com/JungHoonGhae/tossinvest-cli) | 2026-06-04 |

## 내부 서비스 API

| 서비스 | 명세가 사는 곳 | 범위 |
| --- | --- | --- |
| Core-Engine | [`core-engine-rust/src/main.rs`](../../apps/open-trading-api/core-engine-rust/src/main.rs) | Axum 전체 라우트 등록 정본 |
| Context-Service | [`context-service/service/app.py`](../../apps/context-service/service/app.py) · 아래 현행 목록 | FastAPI 전체 라우트 28개 |
| Gateway | [`api-gateway-go/main.go`](../../apps/open-trading-api/api-gateway-go/main.go) · [생성 OpenAPI](../open-trading-api/openapi.yaml) | Fiber 전체 등록 정본 + registry-backed KIS 표면 생성 명세 |

Gateway OpenAPI는 전체 수기 명세가 아니라 `tr_registry.json` 기반 생성 표면입니다. 생성물은 이동하거나
직접 수정하지 않습니다.

### Context-Service 현행 라우트 (28개)

`service/app.py`의 FastAPI decorator를 2026-09-01 HEAD 기준으로 재측정했습니다. 아래 목록은
`scripts/verify-context-api-index.py --check`가 소스와 별도로 대조합니다.

<!-- context-service-routes:start -->
| 분류 | 라우트 | 용도 |
| --- | --- | --- |
| 운영 | `POST /api/ops/source-maintenance/start` | 소스 유지보수 진입 |
| 운영 | `GET /api/ops/source-maintenance/status` | 유지보수·SEC rate gate 상태 |
| 운영 | `POST /api/ops/source-maintenance/end` | 소스 유지보수 종료 |
| 운영 | `POST /api/ops/sec/recovery-probe` | SEC 격리 복구 probe |
| 운영 | `POST /api/ops/cftc/refresh` | CFTC 명시 갱신 |
| 헬스 | `GET /health/live` | 프로세스 liveness |
| 헬스 | `GET /health/ready` | 서비스 readiness |
| 헬스 | `GET /health` | 기존 health alias |
| 헬스 | `GET /health/sources` | 시장·소스 카탈로그 |
| 헬스 | `GET /health/profiles` | 수집 profile 상태 |
| 헬스 | `GET /health/board` | 보드 진단 상태 |
| 진단 | `GET /diagnostics/credential-status` | 호출 없는 owner-sanitized 자격증명 상태 |
| 진단 | `POST /diagnostics/credentials/{credential_id}/validate` | Gateway operator 경유 고정 읽기 검증 |
| 캐시 | `GET /api/cache/instruments/{market}/{symbol}` | 종목 profile 조회 |
| 캐시 | `POST /api/cache/instruments` | 종목 profile upsert |
| 캐시 | `GET /api/cache/breakeven/{account_scope}/{market}/{symbol}` | 계좌 종목 손익분기 조회 |
| 캐시 | `POST /api/cache/breakeven` | 계좌 종목 손익분기 upsert |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/bundle` | 전체·scope bundle 조회 |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/updates` | 저장 revision 경량 poll |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/headlines` | 뉴스 panel |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/community` | 커뮤니티 panel |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/financials` | 재무 panel |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/reports` | 브로커 리포트 panel |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/official` | 공식 공시 panel |
| 컨텍스트 조회 | `GET /api/context/{market}/{ticker}/company-overview` | 기업개요 panel |
| 컨텍스트 조회 | `GET /sources/{market}/{ticker}/{source_scope}` | panel source 호환 alias |
| 컨텍스트 제어 | `POST /api/context/{market}/{ticker}/refresh` | bundle 강제 갱신 |
| 컨텍스트 제어 | `POST /api/context/{market}/{ticker}/prefetch` | 선택 scope 사전 적재 |
<!-- context-service-routes:end -->
