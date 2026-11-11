# 브로커 API 재대조 (2026-11-11)

공개 포털의 정적 명세·공지·샘플 압축본을 2026-11-11 전경 실행으로 재수집해 2026-10-03 첨부와 전수 비교했다. 수집 URL·시각·바이트·SHA-256은 [첨부 목록](./attachments/MANIFEST.md)에 기록했다. (출처: `attachments/MANIFEST.md`; `broker-api-changes-20261003-ko.md`)

---

## 🚨 즉시 조치 필요 사항

시행일이 이미 지났거나 30일 이내에 도래하는 변경 사항 중 당사 코드베이스(`apps/`, `core-engine-rust/`, `api-gateway-go/` 등)가 직접 참조·호출하는 항목입니다.

| 우선순위 | 증권사 | 구분 | 항목 / 변경 내용 | 시행일 | 우리 영향 (코드 경로) | 근거 링크 / 원문 |
|---|---|---|---|---|---|---|
| **긴급 (P0)** | **KIS** | **서비스 종료 (호출 전면 차단)** | **국내주식 재무분석 API 7종 서비스 종료 및 호출 차단**<br>원천 제공처 데이터 라이선스 만료로 외부 송출 종료. 시행 이후 기존/신규 앱 모두 호출 시 에러 반환.<br>대상 TR: `FHKST66430100`(대차대조표), `FHKST66430200`(손익계산서), `FHKST66430300`(재무비율), `FHKST66430400`(수익성비율), `FHKST66430500`(기타주요비율), `FHKST66430600`(안정성비율), `FHKST66430800`(성장성비율) | **2026-11-11 16:00**<br>(당일 장종료 후 이미 차단됨) | `core-engine-rust/src/ls_api.rs:199,216,223,226` (`FHKST66430300` 직접 호출 중)<br>`api-gateway-go/handlers/wts_stock_info.go:26`<br>`api-gateway-go/handlers/generated_domestic_stock_quote.go:292~379`<br>`apps/open-trading-api/tr_registry.json:6301~6674`<br>`tests/architecture/kis_minimization_contracts.py:27` | [KIS 공지 전문](./attachments/kis/notice-2c9545a7-70c7-4de8-94ab-f1119266ae92-20261111.json)<br>엑셀 7개 시트 영구 삭제 확인 |
| **긴급 (P0)** | **Kiwoom** | **유량제어 축소 (초당 5회 → 1회)** | **국내주식 계좌 TR 유량제어 정책 강화**<br>시스템 부하 증가로 국내주식 계좌 TR 초당 요청 한도를 **초당 5회에서 초당 1회로 대폭 축소**.<br>대상: `kt00001`(예수금), `kt00018`(계좌평가잔고), `kt00005`(주문체결내역상세), `kt00013`, `kt00015`, `kt00016`, `kt50021`, `kt50030` 등 계좌 TR 전반 | **2026-11-12 18:00**<br>(내일 오후 6시 적용) | `api-gateway-go/handlers/kiwoom_domestic.go:26,30,46,67`<br>`api-gateway-go/handlers/portfolio_source.go:37,38`<br>`api-gateway-go/kiwoom/client.go:88,89`<br>동일 계좌/세션에서 `kt00001`과 `kt00018` 연속 호출 시 429/유량제어 에러 발생 가능. 클라이언트 간격 최소 1초 스로틀 필요. | [키움 공지 68호](./attachments/kiwoom/notices-detail-20261111.json)<br>[대상 TR 이미지](./attachments/kiwoom/notice_68_target_tr_261109115800727LSKE.png) |
| **중요 (P1)** | **LS증권** | **세션 유량제어 (계좌당 3개 제한)** | **OPEN API 웹소켓 세션 유량제어 시행**<br>기존 "계좌(앱키) 무제한 및 IP당 20개"에서 **계좌(앱키)당 3개**로 축소.<br>강제 세션 초기화용 신규 API `POST /websocket/session/clear` (`session/clear`) 신설. | **2026-10-31 08:00**<br>(기시행) | `apps/open-trading-api/ls-coordinator/`<br>동시 세션 수 3개 초과 연결 차단 방지 및 세션 누수 시 `session/clear` 호출 복구 로직 필요. | [LS 10/16 공지](./attachments/ls/notice-20261016_rate_limit-03f7e4d4-cdb3-4276-a7b6-0f27ca5ebfb5-20261111.html)<br>[신규 세션초기화 명세](./attachments/ls/ls_session_clear_detail_20261111.json) |
| **중요 (P1)** | **LS증권** | **필수 입력 필드 추가** | **차트 TR 정규장구분 필수 필드(`krx_mmk_gubun`) 추가**<br>`t8412`(주식챠트(N분)), `t8452`((통합)주식챠트(N분)) InBlock에 `krx_mmk_gubun` (char 1, 'Y':정규장, 공백/기타:전체) 필수(`required: True`) 추가.<br>`t1410`(초저유동성조회) InBlock에 `jong_gbn` (char 1, '0':초저유동성, '1':저PBR) 필수 추가. | **2026-10-22 16:00**<br>(기시행) | `apps/open-trading-api/ls-coordinator/`<br>`tests/architecture/ls_coordinator_contracts.py` (`repair-w2`, `repair-f4`가 `t8412`, `t8452` 호출)<br>InBlock에 `krx_mmk_gubun` 누락 시 검증 오류 가능. | [LS 10/07 공지](./attachments/ls/notice-20261007_tr_fields-90fd71b7-edf5-42bd-92db-700be878b78f-20261111.html)<br>[t8412 상세](./attachments/ls/ls_t8412_detail_20261111.json)<br>[t8452 상세](./attachments/ls/ls_t8452_detail_20261111.json) |
| **중요 (P1)** | **KIS** | **응답 민감정보 필드 삭제** | **보안 강화에 따른 Output 계좌번호 등 민감 필드 삭제**<br>기간별계좌권리현황조회 `acno10` 삭제(11/10).<br>국내/해외 선물옵션 잔고·주문체결 등 `cano`, `acnt_prdt_cd`, `csac_name` 삭제(11/10, 11/13).<br>`주식일별분봉조회` `FID_FAKE_TICK_INCU_YN`의 엑셀 **필수 여부 열(E35)이 N→Y**로 변경됨. **입력값 Y 지정이 아니며**, 비고(G35)는 기존과 동일한 **공백 필수 입력**. | **2026-11-10 / 11-13**<br>(응답 필드 삭제 일정; 분봉 필수여부 변경의 별도 시행일은 원문에 미명시) | `api-gateway-go/handlers/broker_kis.go`<br>응답에서 `cano` 직접 역직렬화 시 null/공백 처리 필요. | [KIS 10/29 공지](./attachments/kis/notice-a075a300-09ed-4a79-8801-915d2bb468f6-20261111.json)<br>엑셀 12개 시트 대조 확인 |
| **안내 (P2)** | **Kiwoom** | **거래시간 변경** | **해외주식 서머타임 종료에 따른 미국/유럽 거래시간 변경**<br>미국 정규장: 22:30~05:00 → **23:30~06:00 (한국시간)** | **2026-11-01**<br>(미국 종료 완료) | 미국장 세션 캘린더 및 스케줄러 시간대 확인 | [키움 공지 67호](./attachments/kiwoom/notices-detail-20261111.json) |
| **안내 (P2)** | **DB증권** | **시스템 점검 (서비스 전면 중단)** | **시스템 안정성 개선 패치로 인한 OpenAPI 전면 중단**<br>중단시간: **2026년 11월 14일(토) 09:30 ~ 17:30 (8시간)**<br>범위: Rest API 및 WebSocket 서비스 전체 | **2026-11-14 09:30~17:30** | DB증권 연동 서비스 헬스체크 및 배치 예외 처리 | [DB증권 11/09 공지](./attachments/dbsec/notice-70bb4b7c-a9ef-4994-86dc-0958941b9b97-20261111.json) |

---

## 변경 사항 요약

| 증권사 | 항목 | 10/03 | 11/11 | 우리 영향 (코드 경로) |
|---|---|---|---|---|
| **Toss** | OpenAPI JSON | v1.2.19 (421,342바이트, 33경로·90스키마) | **v1.2.28 (534,361바이트, 40경로·109스키마)** | **신규 7개 엔드포인트 신설**: `/api/v1/sectors`(목록·순위·상세·ETF·종목 5종), `/api/v1/rankings/investor-trading`(투자자 매매순위), `/api/v1/transactions`(거래내역). 신규 스키마 19종 추가. `OAuth2TokenRequest` 클라이언트 ID 예시 변경. (출처: `attachments/toss/openapi-20261111.json`) |
| **Toss** | AsyncAPI JSON | v1.2.2 (41,523바이트, 4채널) | **v1.2.3 (65,344바이트, 5채널)** | **신규 웹소켓 채널 추가**: `realtime-conditional-order` (토픽: `personal:conditional-order:{accountSeq}`) 추가로 실시간 조건주문 이벤트 스트리밍 지원. (출처: `attachments/toss/asyncapi-20261111.json`) |
| **Toss** | Rate Limits | rate group 표 일부 미수록 | **3개 그룹 신설 및 한도 명시** | `TRANSACTION`(5 TPS), `SECTOR`(5 TPS), `SECTOR_RANKING`(5 TPS) 신설, `STOCK_ALL` 초당 1회 명시. (출처: `attachments/toss/overview-20261111.md`) |
| **Kiwoom** | API ID·필드 | 345개 API | **356개 API (+11개 순증)** | **신규 11개 API 추가**: 인포스탁 섹터/테마 3종(`ka06550`, `ka10106`, `ka10107`), **정규장 전용 차트 6종**(`ka11079`~`ka11083`, `ka11094`), 순위 2종(`ka11310` 애프터마켓등락률, `ka11370` KRX/NXT괴리율). 기존 23개 API 설명·필드 정합화(`0s` 사이드카 코드 4종 추가, 미국 차트 봉시작시간 표기 등). (출처: `attachments/kiwoom/getApiInfoListAjax-20261111.json`) |
| **Kiwoom** | 공지·유량제어 | 50건 목록, 최신 seqid 63 | **공지 55건 (+5건), 최신 seqid 68** | **국내주식 계좌 TR 유량제어 초당 5회 → 1회 축소 (11/12 18:00 시행, 조치 필요 P0)**, `kt00018` 10/29 3회 축소, 미국 서머타임 종료(11/01), 블루오션 ATS 주간거래 이슈 공지. (출처: `attachments/kiwoom/notices-detail-20261111.json`) |
| **Kiwoom** | GitHub 샘플 | 9/24 동일 (1,824,824바이트) | **해시 변경 (1,824,824바이트, SHA-256 변경)** | 내부 README/타임스탬프 갱신. (출처: `attachments/kiwoom/main-20261111.zip`) |
| **LS증권** | API 그룹·TR | 41개 그룹, 368 TR | **42개 그룹 (+1), 369 TR (+1)** | **신규 그룹 및 TR 신설**: `[세션] 웹소켓 세션 초기화` (`session/clear`, `POST /websocket/session/clear`, 1 TPS). 실시간 주문 TR 4종(`O01`, `SC2`, `SC3`, `SC4`) TPS 1 명시. (출처: `attachments/ls/apis-public-20261111.json`) |
| **LS증권** | 공지 및 TR 필드 | 9/28 공지 | **공지 3건 신규 (총 67건)** | **세션 유량제어(계좌당 3개 제한, 10/31 시행, 조치 필요 P1)**.<br>**차트 TR 필수 필드 추가**: `t8412`, `t8452`에 `krx_mmk_gubun` ('Y'/전체, `required: True`) 추가, `t1410`에 `jong_gbn` 추가 (10/22 시행, 조치 필요 P1).<br>10/3 지연됐던 `t2301`, `t8460` `jisuconv` 10.2 포털 DB 정상 반영 확인. (출처: `attachments/ls/community-notice-20261111.html`, `ls_*_detail_20261111.json`) |
| **KIS** | 전체 문서 엑셀 | 360시트 (1,329,348바이트) | **354시트 (1,306,180바이트, -6시트 순감)** | **국내주식 재무분석 7개 시트 영구 삭제 (2026-11-11 16:00 서비스 종료 전면 차단, 조치 필요 P0)**.<br>`위험고지유형별거래신청조회` 1시트 신설. 공통 12개 시트 필드 변경: 민감정보(`acno10`, `cano` 등) 삭제, `주식일별분봉조회` `FID_FAKE_TICK_INCU_YN` 필수 여부 열(E35) N→Y 변경(요청값 Y 지정 아님; G35는 기존대로 공백 필수 입력). (출처: `attachments/kis/kis_api_collection-20261111.xlsx`) |
| **KIS** | 공지사항 | 신규 0건 | **신규 공지 4건 등록** | **재무분석 7종 API 서비스 종료 안내(11/11 차단)**, **API 결과값 제공사항 변경 안내(민감정보 필드 삭제 11/10·11/13)**, KIS Developers 신규 AI 도구 오픈(10/23), 미국 주간거래 이슈(10/21). (출처: `attachments/kis/notices-20261111.json`) |
| **KIS** | GitHub 샘플 | 11개 파일 수정 (6,895,956바이트) | **11개 파일 추가, 78개 파일 수정 (7,030,003바이트)** | `MCP/Kis Trading MCP` 패키징(cli.js, package.json), 백테스터 및 전략빌더에 유량제어(`rate_limit.py`) 및 로그 마스킹(`log_sanitize.py`) 추가. (출처: `attachments/kis/main-20261111.zip`) |
| **DB증권** | 공개 API 목록 | 19개 그룹 166개 API | **183개 API (+17개 공개 API 추가)** | **신규 17개 공개 API 추가**: 실시간 환전 5종, 해외주식 3종(소수점 검색, 결제예정, 거래내역), 실시간 업종예상체결가(`/pub/U02`), 실시간 야간미니선물호가(`/pub/FC0`), 제휴/파트너 7종. (출처: `attachments/dbsec/apis-public-20261111.json`) |
| **DB증권** | 공지사항 | 9/24 자료실 4건 | **공지 66건 확보, 11/09 점검 공지 확인** | **2026-11-14(토) 09:30~17:30 시스템 점검으로 전 서비스 중단 안내 (조치 필요 P2)**. (출처: `attachments/dbsec/notices-20261111.json`) |

---

## 증권사별 상세 분석

### 1. Toss (토스증권)

1. **OpenAPI 스펙 대폭 판올림 (v1.2.19 → v1.2.28)**:
   - 전체 엔드포인트가 33개에서 40개로 7개 증가했으며, 스키마 컴포넌트가 90개에서 109개로 19개 증가했다.
   - **신설 엔드포인트 (7개)**:
     - `GET /api/v1/rankings/investor-trading`: 투자자별 순매매 상위 종목 랭킹 조회 (tag: `Ranking`, rate group: `RANKING` 5 TPS). 개인/외국인/기관 순매수·순매도 상위.
     - `GET /api/v1/sectors`: 전체 섹터(업종) 목록 조회 (tag: `Sector`, rate group: `SECTOR` 5 TPS).
     - `GET /api/v1/sectors/rankings`: 섹터별 등락률 순위 조회 (tag: `Sector`, rate group: `SECTOR_RANKING` 5 TPS).
     - `GET /api/v1/sectors/{sectorId}`: 특정 섹터 상세 정보 조회 (tag: `Sector`, rate group: `SECTOR` 5 TPS).
     - `GET /api/v1/sectors/{sectorId}/etfs`: 특정 섹터에 속한 ETF 종목 목록 조회 (tag: `Sector`, rate group: `SECTOR` 5 TPS).
     - `GET /api/v1/sectors/{sectorId}/stocks`: 특정 섹터에 속한 구성 종목 목록 조회 (tag: `Sector`, rate group: `SECTOR` 5 TPS).
     - `GET /api/v1/transactions`: 계좌 거래내역(입출금, 매수/매도 결제 등) 페이징 조회 (tag: `Account and Asset`, rate group: `TRANSACTION` 5 TPS).
   - **기존 엔드포인트 변경**:
     - `POST /oauth2/token`: requestBody의 예시 `client_id`가 `c_01HXYZ...`에서 `tsck_live_example-client-id`로 라이브 키 포맷 표준화.
     - `GET /api/v1/conditional-orders`, `GET /api/v1/conditional-orders/{conditionalOrderId}`, `POST /api/v1/conditional-orders/{conditionalOrderId}/modify`: 조건주문 응답 스키마의 description 및 필드 설명 보강.
2. **AsyncAPI 실시간 웹소켓 스펙 판올림 (v1.2.2 → v1.2.3)**:
   - 실시간 채널이 기존 4개(`connection`, `realtime-orderbook`, `realtime-trade`, `realtime-order`)에서 **5개로 확장**되었다.
   - **신규 채널 `realtime-conditional-order`**:
     - 구독 토픽: `personal:conditional-order:{accountSeq}`
     - 이벤트: 조건주문 감시 시작(`WATCHING`), 조건 충족 주문 실행(`TRIGGERED`), 감시 취소(`CANCELED`), 기한 만료(`EXPIRED`) 등 조건주문 생애주기 실시간 스트리밍 전달.
3. **Rate Limits 정책 정합화**:
   - 신규 그룹 3종 공식 추가: `TRANSACTION` (5 TPS), `SECTOR` (5 TPS), `SECTOR_RANKING` (5 TPS).
   - 기존 미수록 상태였던 `STOCK_ALL` (마켓별 전체 종목 조회)의 한도가 **초당 최대 1회**로 공식 명시됨.

---

### 2. Kiwoom (키움증권)

1. **API 목록 345개 → 356개 (+11개 순증)**:
   - **인포스탁 섹터/테마 3종 신설**:
     - `ka06550`: 인포스탁 섹터 구성종목 조회 (`/api/dostk/thme`)
     - `ka10106`: 인포스탁 테마코드 리스트 조회 (`/api/dostk/thme`)
     - `ka10107`: 인포스탁 테마상세 종목리스트 조회 (`/api/dostk/thme`)
   - **정규장 전용 차트 API 6종 신설**:
     - 시간외/애프터마켓 데이터가 제외된 정규장 전용 차트 엔드포인트 신설.
     - `ka11079` (주식틱차트정규장조회요청), `ka11080` (주식분봉차트정규장조회요청), `ka11081` (주식일봉차트정규장조회요청), `ka11082` (주식주봉차트정규장조회요청), `ka11083` (주식월봉차트정규장조회요청), `ka11094` (주식년봉차트정규장조회요청). 모두 `/api/dostk/chart`.
   - **NXT/애프터마켓 순위정보 2종 신설**:
     - `ka11310`: 애프터마켓등락률상위 (`/api/dostk/rkinfo`)
     - `ka11370`: KRX/NXT괴리율순위 (`/api/dostk/rkinfo`)
2. **공지사항 및 유량제어 정책 변경 (핵심 조치 필요 P0)**:
   - **Notice 68 (2026.11.09) [국내주식 계좌 TR 유량제어 정책 변경 안내]**:
     - **시행일시: 2026년 11월 12일(목) 18:00 적용 (내일 오후 6시!)**
     - 내용: 국내주식 계좌 TR 유량제어 기준 **초당 5회 → 초당 1회**로 대폭 축소.
     - 대상 TR: `kt00001`(예수금상세현황), `kt00018`(계좌평가잔고내역요청), `kt00005`(계좌별주문체결내역상세), `kt00013`(증거금세부내역조회), `kt00015`(수익률상세현황), `kt00016`(일별계좌수익률요청), `kt00007`, `kt50021`, `kt50030`, `kt50031`, `kt50032`, `kt50075` 등 국내 계좌 관련 TR 전반.
     - 초과 호출 시 유량제어 오류 발생 및 조회 차단.
   - **Notice 66 (2026.10.27) [계좌평가잔고내역요청(kt00018) 유량제어 변경 안내]**:
     - 10월 29일(목) 18:00부로 `kt00018` 5회→3회 축소 시행 후, 11월 12일부로 전체 계좌 TR과 함께 1회로 추가 축소 예정.
   - **Notice 67 (2026.10.27) [해외주식 서머타임 종료에 따른 거래시간 변경 안내]**:
     - 미국: 2026.11.01(일) 종료. 정규장 23:30 ~ 06:00 (한국시간).
     - 유럽: 2026.10.25(일) 종료.
   - **Notice 64 & 65 (2026.10.21) [미국주식 주간거래 시세 중단 및 정상화 안내]**:
     - 미국 현지 대체거래소(Blue Ocean ATS) 전산 이슈로 10/21 주간거래 시세 일시 중단 후 15:30 정상화.
3. **주요 TR 필드 및 실시간 패킷 변경 (23개 API)**:
   - `0s` (장시작시간 실시간): 사이드카 발동 알림 코드 4종 추가 (`G`: 코스피 매도 사이드카, `H`: 코스피 매수 사이드카, `I`: 코스닥 매도 사이드카, `J`: 코스닥 매수 사이드카).
   - `ka10081` 등 국내 차트: `base_dt` 설정 시 권리발생일 이전/이후에 따른 수정주가 산출 규칙 설명 보강.
   - `usa06010`~`usa06016` (미국 차트): `upd_stkpc_tp` 코드값 상세화 (`21:액면분할, 22:액면병합`), `cntr_tm` 필드 설명에 "봉의 시작시간" 명시.
   - `ka20005`, `ka50080`: `cntr_tm` 설명에 "봉의 시작시간" 명시.
   - `ka10001` (주식기본정보): `flo_stk` 단위 수정 (`천원` → `천주` 단위 오기 정정).
   - `ka10095` (지정종목 정보): `stkcnt` 단위 수정 (`1주` → `1000주`).
   - `ka10172` (조건검색): 등락률 예시 오기 정정 (`00001500` → `00000150` = +1.50%).

---

### 3. LS증권

1. **공개 API 그룹 41개 → 42개, TR 368개 → 369개 (+1 TR 순증)**:
   - **신규 그룹 및 TR 신설**:
     - 그룹명: `[세션] 웹소켓 세션 초기화`
     - TR 코드: `session/clear` (TR명: `웹소켓 세션 초기화`, ID: `67c4aa4c-19e2-45d0-9f76-b83a70bd4ad9`)
     - 엔드포인트: `POST https://openapi.ls-sec.co.kr:8080/websocket/session/clear` (TPS: 1)
     - 용도: 웹소켓 강제 세션 초기화 필요 시 호출. 응답: `{"rsp_cd": "00000", "rsp_msg": "정상처리되었습니다"}`.
   - **실시간 주문체결 관련 TR 4종 TPS 명시**:
     - `O01` (선물접수), `SC2` (주식주문정정), `SC3` (주식주문취소), `SC4` (주식주문거부)의 TPS가 기존 `-`에서 `1`로 명시됨.
2. **공지사항 3건 신규 등록 및 핵심 정책 시행 (조치 필요 P1)**:
   - **2026-10-16 공지 [OPEN API 시스템작업 및 1차 유량제어 시행 안내]**:
     - **시행일시: 2026년 10월 31일(토) 08:00부터 기시행**.
     - 내용: 웹소켓 세션 유량제어 시행. 기존 "계좌(앱키) 무제한 및 IP당 20개"에서 **계좌(앱키)당 3개**로 축소. (향후 실시간 구독 개수 제한 예고).
   - **2026-10-07 공지 [일부 TR 입력 필드 추가 안내]**:
     - **시행일시: 2026년 10월 22일(목) 16:00부터 기시행**.
     - **`t8412` (주식챠트(N분)) & `t8452` ((통합)주식챠트(N분))**: InBlock에 `krx_mmk_gubun` (KRX정규장구분, String 1, `'Y'`: 정규장, 공백/기타: 전체) 필드가 **`required: True`**로 추가됨.
     - **`t1410` (초저유동성조회)**: InBlock에 `jong_gbn` (초저유동성/저PBR 구분, String 1, `'0'`: 초저유동성, `'1'`: 저PBR) 필드가 **`required: True`**로 추가됨.
   - **2026-10-14 공지 [국내선물옵션 API거래 수수료 할인 이벤트 오픈 안내]**:
     - 2026.10.06 ~ 2026.12.31 다이렉트 선물옵션 계좌 수수료 대폭 인하 이벤트.
3. **옵션전광판 TR 필드 크기 포털 DB 반영 완료 확인**:
   - 10/03 재대조 당시 포털 가이드 DB 반영 지연으로 `6.2`로 조회되었던 `t2301OutBlock1.jisuconv` 및 `t8460OutBlock1/2.jisuconv` 필드 크기가 **`10.2`로 정상 갱신 완료**되었음을 실측 JSON으로 확인.
4. **포털 기술 아키텍처 개편**:
   - 포털 가이드가 Spring Thymeleaf + Alpine.js + htmx 기반으로 개편되었으며, 기존 `/api/apis/guide/tr/property/{trId}` 경로가 `/guide/api/{trId}?type=rest&api={apiId}`로 변경됨.

---

### 4. KIS (한국투자증권)

1. **국내주식 재무분석 API 7종 서비스 종료 및 호출 전면 차단 (핵심 조치 필요 P0)**:
   - **시행일시: 2026년 11월 11일(수) 16:00 장종료 후 전면 차단 완료**.
   - 사유: 원천 정보제공처와의 데이터 라이선스 계약 조항 이행에 따른 외부 송출 서비스 종료.
   - 대상 7개 API (공식 전체 문서 엑셀에서 7개 시트 영구 삭제됨):
     1. 국내주식 대차대조표 (`FHKST66430100`, `/uapi/domestic-stock/v1/finance/balance-sheet`)
     2. 국내주식 손익계산서 (`FHKST66430200`, `/uapi/domestic-stock/v1/finance/income-statement`)
     3. 국내주식 재무비율 (`FHKST66430300`, `/uapi/domestic-stock/v1/finance/financial-ratio`)
     4. 국내주식 수익성비율 (`FHKST66430400`, `/uapi/domestic-stock/v1/finance/profit-ratio`)
     5. 국내주식 기타주요비율 (`FHKST66430500`, `/uapi/domestic-stock/v1/finance/other-major-ratios`)
     6. 국내주식 안정성비율 (`FHKST66430600`, `/uapi/domestic-stock/v1/finance/stability-ratio`)
     7. 국내주식 성장성비율 (`FHKST66430800`, `/uapi/domestic-stock/v1/finance/growth-ratio`)
   - 중요 유의사항: 11월 11일 16:00 이후 기존 등록 앱키와 신규 앱키 모두 호출 시 에러 코드/메시지 반환. 우리 코드베이스에서 `FHKST66430300` 등을 호출하는 로직 즉시 격리/제거 필요.
2. **API 결과값 제공사항 변경 (민감정보 필드 삭제, 조치 필요 P1)**:
   - 보안 강화 목적으로 11/10(화) 및 11/13(금) 2차례에 걸쳐 Output 민감 필드 삭제.
   - **11/10 시행분**:
     - `기간별계좌권리현황조회`: Output `acno10` (계좌번호) 삭제.
     - `선물옵션 잔고현황`, `(야간)선물옵션 잔고현황`: Output `cano` (종합계좌번호), `acnt_prdt_cd` (계좌상품코드) 삭제.
     - `선물옵션 주문체결내역조회`, `(야간)선물옵션 주문체결 내역조회`: Output `cano`, `csac_name` (종합계좌명), `acnt_prdt_cd` 삭제.
     - `선물옵션 잔고평가손익내역`: Output `cano`, `acnt_prdt_cd` 삭제.
     - `해외선물옵션 당일주문내역조회`: Output `cano`, `acnt_prdt_cd` 삭제.
     - `해외선물옵션 미결제내역조회(잔고)`: Output `cano`, `acnt_prdt_cd` 삭제.
   - **11/13 시행 예정분**:
     - 해외선물옵션 주문가능조회, 기간계좌손익, 예수금현황, 일별주문내역, 기간계좌거래내역, 증거금상세에서 `cano`, `acnt_prdt_cd` 삭제.
3. **전체 문서 엑셀 시트 분석 (360시트 → 354시트, -6시트 순감)**:
   - 삭제 7개 시트: 재무분석 7종 시트 영구 삭제.
   - 추가 1개 시트: `위험고지유형별거래신청조회` (`/uapi/general/v1/member/reserve-rqst`, 제휴사 서비스).
   - 필드 변경 12개 시트:
     - `주식일별분봉조회`: `FID_INPUT_DATE_1` 길이 2→8 자리 정정, `FID_FAKE_TICK_INCU_YN` (허봉 포함 여부)의 **필수 여부 열 E35가 `N`→`Y`**로 변경. **요청 파라미터 값 `"Y"`가 필수라는 뜻이 아니다.** 비고 G35의 **「공백 필수 입력」은 10/03·11/11 엑셀 모두 동일**하다. 이 입력 필수여부 변경의 별도 시행일이나 N/Y 값별 응답 의미는 해당 엑셀 행 및 민감정보 삭제 공지에 명시되어 있지 않다.
     - `국내주식 실시간호가 (NXT)`: `HOUR_CLS_CODE` 예상체결 코드(`0`, `B`, `A`) 명시.
     - `프로그램매매 종합현황(시간)`: 차익/비차익 거래대금 필드 타입 정합화.
4. **공식 GitHub 샘플 저장소 갱신**:
   - `open-trading-api` main 브랜치에서 11개 파일 추가, 78개 파일 수정 (7,030,003바이트).
   - 공식 `Kis Trading MCP` 패키징(npm cli.js 및 uv.lock) 추가.
   - 백테스터 및 전략빌더에 유량제어 미들웨어(`rate_limit.py`) 및 로그 마스킹(`log_sanitize.py`) 추가.

---

### 5. DB증권 (DB금융투자)

1. **공개 API 목록 166개 → 183개 (+17개 신규 공개 API)**:
   - 2026-09-24 정본 대비 17개 API가 추가로 공개됨.
   - **실시간 환전 (5종)**: `실시간환전 거래환율조회` (`/api/v1/trading/overseas-stock/inquiry/exchange-rate`), `실시간환전 환전실행` (`/exchange-currency`), `환전신청내역조회` (`/inquiry/exchange-history`), `HTS 실시간환전 거래환율조회 (수신)`, `HTS 실시간환전 처리결과 조회`.
   - **해외주식 (3종)**: `해외주식 종목검색(소수점)` (`/inquiry/stock-ticker`), `해외주식 결제예정조회` (`/inquiry/expected-pyamt`), `신계좌 거래내역화면` (`/inquiry/dwhistoty`).
   - **실시간 시세 (2종)**: `[실시간]업종지수예상체결가` (`/pub/U02`), `[실시간]야간미니선물 호가` (`/pub/FC0`).
   - **제휴/파트너 서비스 (7종)**: 온라인 주문대리인 승인업무 신청 및 취소, 주문대리인 고객여부 및 계좌목록 조회, 주식담보대출 정보조회, 고객등급확인, 당사고객여부확인.
2. **시스템 점검 공지 (2026-11-09 공지, 조치 필요 P2)**:
   - **중단일시: 2026년 11월 14일(토) 09:30 ~ 17:30 (8시간)**.
   - 작업내용: 시스템 안정성 개선 패치.
   - 중단범위: **Rest API 및 WebSocket 서비스 전체**, 홈페이지 OpenAPI 신청/해지 서비스.
   - 당사 배치/스케줄러가 해당 시간대에 DB증권 API를 호출하지 않도록 주의 필요.


---

## 팝업·배너·화면 안내 (11/12 수집)

2026-11-12 실제 브라우저(Playwright Chromium `chromium-1243`, 뷰포트 데스크톱 1440×900 및 모바일 390×844)로 5개 증권사의 4개 지정 화면(개발자 포털 첫 화면, API 서비스/가이드 첫 화면, 공지 목록 화면, 증권사 본 홈페이지 첫 화면) 총 20개 화면을 렌더링하고 네트워크 유휴 후 6초 추가 대기하여 팝업·모달·배너·레이어 요소를 전수 수집했습니다. 모든 캡처 PNG는 직접 열어 시각 검토를 완료했습니다.

### 1. 화면별 팝업·배너·레이어 전수 수집 현황표 (20개 화면)

| 증권사 | 대상 화면 | 대상 URL | 팝업·배너 여부 | 데스크톱 / 모바일 캡처 파일 | 수집 결과 및 시각 검토 요지 |
|---|---|---|---|---|---|
| **KIS** | 개발자 포털 첫 화면 | `https://apiportal.koreainvestment.com` | **있음** (모달 2건, 슬라이더 1건) | `kis/popup-portal-desktop-20261112.png`<br/>`kis/popup-portal-mobile-20261112.png` | **중앙 팝업 모달 2건 확인**: (1) `Open API 일부 서비스(국내주식 재무분석 API 7종) 종료 안내`(11/11 16:00 종료 완료), (2) `[중요] API 결과값 제공사항 변경에 따른 안내`(11/10 1차 시행 및 11/13 2차 민감정보 삭제 예정). 메인 비주얼 배너(ChatGPT·Claude AI 연동 샘플코드, 신규 서비스 AI 도구 안내) 확인. |
| **KIS** | API 서비스 요약 | `https://apiportal.koreainvestment.com/apiservice-summary` | 없음 | `kis/popup-apiservice-desktop-20261112.png`<br/>`kis/popup-apiservice-mobile-20261112.png` | 화면 내 별도 팝업·모달·배너 없음 (API 분류별 테이블 정상 노출). |
| **KIS** | 공지사항 목록 | `https://apiportal.koreainvestment.com/community/notice` | 없음 | `kis/popup-notice-desktop-20261112.png`<br/>`kis/popup-notice-mobile-20261112.png` | 공지사항 테이블 정상 노출 (별도 팝업 레이어 없음). |
| **KIS** | 증권사 본 홈페이지 | `https://securities.koreainvestment.com/main/Main.jsp` | **있음** (배너·슬라이더 다수) | `kis/popup-home-desktop-20261112.png`<br/>`kis/popup-home-mobile-20261112.png` | 상단 롤링 배너(퇴직연금 캠페인, 채권/ELS 이벤트), 글로벌 리서치(모간스탠리 등), 하단 공지에 **11/09 코스콤 클라우드 공동인증 일시중단 안내(11/14 중단)** 노출 확인. |
| **LS증권** | 개발자 포털 첫 화면 | `https://openapi.ls-sec.co.kr` | **있음** (이벤트 전면 배너) | `ls/popup-portal-desktop-20261112.png`<br/>`ls/popup-portal-mobile-20261112.png` | 포털 루트 접속 시 `/event/2026-openapi-fee`로 직접 연결. **국내선물옵션/주식 비대면 계좌 수수료 할인 이벤트(~2026.12.31)** 카운트다운 히어로 배너 확인. |
| **LS증권** | API 서비스 안내 | `https://openapi.ls-sec.co.kr/apiservice` | 없음 | `ls/popup-apiservice-desktop-20261112.png`<br/>`ls/popup-apiservice-mobile-20261112.png` | 42개 그룹 및 369개 TR 카탈로그 정상 노출 (팝업 없음). |
| **LS증권** | 공지사항 목록 | `https://openapi.ls-sec.co.kr/community-notice` | **있음** (상단 띠 배너) | `ls/popup-notice-desktop-20261112.png`<br/>`ls/popup-notice-mobile-20261112.png` | 상단 안내 띠 배너 (`공지사항 - API 업데이트, 점검 안내 등 운영 소식을 가장 먼저 확인하세요`) 및 공지 목록 노출. |
| **LS증권** | 증권사 본 홈페이지 | `https://www.ls-sec.co.kr` | 없음 | `ls/popup-home-desktop-20261112.png`<br/>`ls/popup-home-mobile-20261112.png` | 모바일 접속 시 `https://m.ls-sec.co.kr/` 정상 노출 (별도 팝업 없음). 데스크톱은 접속 환경에 따라 모바일 웹 리다이렉트 확인. |
| **Kiwoom** | 개발자 포털 첫 화면 | `https://openapi.kiwoom.com` | **미확보** (보안 차단) | `kiwoom/popup-portal-desktop-20261112.png`<br/>`kiwoom/popup-portal-mobile-20261112.png` | **EverSafe(안랩) 자동화 감지 차단**: headless 브라우저 구동 시 보안 스크립트에 의해 `eversafeThreatMessage=CD-14005` 발생 후 `/common/error` 에러 화면으로 강제 리다이렉트됨 (에러 화면 캡처 확보). |
| **Kiwoom** | API 가이드 | `https://openapi.kiwoom.com/guide/apiguide?dummyVal=0` | **미확보** (보안 차단) | `kiwoom/popup-apiservice-desktop-20261112.png`<br/>`kiwoom/popup-apiservice-mobile-20261112.png` | 포털과 동일하게 `CD-14005` 감지 및 에러 화면 리다이렉트 (정적 HTML은 1차 첨부 `apiguide-20261111.html`로 확보 완료). |
| **Kiwoom** | 공지사항 목록 | `https://openapi.kiwoom.com/guide/apiguide?dummyVal=0` | **미확보** (보안 차단) | `kiwoom/popup-notice-desktop-20261112.png`<br/>`kiwoom/popup-notice-mobile-20261112.png` | 포털 에러 화면 리다이렉트 (공지 원문은 REST API `SBbsNoticeNOPAZDetailAjax`로 전수 확보 완료). |
| **Kiwoom** | 증권사 본 홈페이지 | `https://www.kiwoom.com` | **있음** (배너 다수) | `kiwoom/popup-home-desktop-20261112.png`<br/>`kiwoom/popup-home-mobile-20261112.png` | 모바일 메인(`www1.kiwoom.com/m/main`) 정상 로드. **"API 자동매매 ON / AI 활용방법 ON / 모의투자부터 실전, 자동매매까지" 기능 배너** 및 하단 공지사항에 **11/11 해외선물옵션 증거금 변경, 11/09 해외주식 권리(병합/분할/폐지), 11/06 담보부족 반대매매 유예** 확인. |
| **Toss** | 개발자 문서 홈 | `https://developers.tossinvest.com` | 없음 | `toss/popup-portal-desktop-20261112.png`<br/>`toss/popup-portal-mobile-20261112.png` | 개발자 문서 첫 화면으로 정상 로드 (팝업 없음). |
| **Toss** | 가이드/참조 첫 화면 | `https://developers.tossinvest.com/docs` | 없음 | `toss/popup-apiservice-desktop-20261112.png`<br/>`toss/popup-apiservice-mobile-20261112.png` | 공식 OpenAPI 가이드 정상 로드 (팝업 없음). |
| **Toss** | 공지/업데이트 화면 | `https://developers.tossinvest.com/docs` | 없음 | `toss/popup-notice-desktop-20261112.png`<br/>`toss/popup-notice-mobile-20261112.png` | 토스증권 개발자 포털 내 별도 게시판 없음 확인 (변경 내역은 OpenAPI 스펙 판올림으로 제공). |
| **Toss** | 증권사 본 홈페이지 | `https://tossinvest.com` | **있음** (툴팁 모달 1건, 띠배너 1건) | `toss/popup-home-desktop-20261112.png`<br/>`toss/popup-home-mobile-20261112.png` | 상단 띠 배너: `토스증권 사칭 유의 안내 (피해 예방법 보기)`.<br/>중앙 '지금 뜨는 산업' 탭 툴팁 모달: **`요즘 어디로 돈이 몰리는지 보여요 - 새로워진 '지금 뜨는 산업'에서 거래대금 순으로도 볼 수 있어요`** (OpenAPI v1.2.28 신설 `/api/v1/sectors` 기능 안내). |
| **DB증권** | 개발자 포털 첫 화면 | `https://openapi.dbsec.co.kr` | **있음** (중앙 시스템점검 팝업 모달) | `dbsec/popup-portal-desktop-20261112.png`<br/>`dbsec/popup-portal-mobile-20261112.png` | **중앙 모달 팝업 노출 확인**: `[시스템점검] 서비스 이용 일시중단 안내 (26.11.14)`. 2026년 11월 14일(토) 09:30~17:30 시스템 안정성 개선 패치로 **Rest API 및 WebSocket 서비스 전체 중단** 안내. |
| **DB증권** | API 서비스 안내 | `https://openapi.dbsec.co.kr/apiservice` | 없음 | `dbsec/popup-apiservice-desktop-20261112.png`<br/>`dbsec/popup-apiservice-mobile-20261112.png` | 183개 공개 API 목록 정상 노출 (팝업 없음). |
| **DB증권** | 공지사항 목록 | `https://openapi.dbsec.co.kr/community-notice` | 없음 | `dbsec/popup-notice-desktop-20261112.png`<br/>`dbsec/popup-notice-mobile-20261112.png` | 66건 공지 목록 테이블 정상 노출 (팝업 없음). |
| **DB증권** | 증권사 본 홈페이지 | `https://www.dbsec.co.kr/main/main.do` | 없음 (일반 배너만) | `dbsec/popup-home-desktop-20261112.png`<br/>`dbsec/popup-home-mobile-20261112.png` | 디지털고객용 특판 DLB 배너 및 신용/담보대출 반대매매 유예 안내 롤링 확인 (팝업 없음). |

---

### 2. 팝업·배너에서 새로 확인된 세부 내용 및 본문 확보

1. **DB증권 포털 메인 시스템점검 팝업 모달**:
   - 위치: `https://openapi.dbsec.co.kr/intro` 첫 진입 시 `div.modal.notice_dialog.show`로 렌더링.
   - 원문 요지: "금주 토요일 시스템 안정성 개선 패치가 예정되어 있어 시스템 점검 실시. **중단일시: 2026년 11월 14일(토) 09:30 ~ 17:30 (8시간)**. 서비스 중단범위: **RestAPI 및 Websocket 서비스 전체**, OpenAPI 신청/해지 서비스(홈페이지)".
   - 첨부: `attachments/dbsec/popup-portal-desktop-20261112.png`, `popup-portal-20261112.json`, 공지 전문 `notice-70bb4b7c-a9ef-4994-86dc-0958941b9b97-20261111.json`.

2. **KIS 포털 메인 모달 2건 (재무분석 종료 및 민감정보 삭제)**:
   - 위치: `https://apiportal.koreainvestment.com/intro` 진입 시 `div.modal.notice_dialog.show`로 2개 모달이 겹쳐 렌더링.
   - 모달 1: `Open API 일부 서비스(국내주식 재무분석 API 7종) 종료 안내` — 2026-11-11 16:00 장종료 후 호출 전면 차단 완료 및 라이선스 종료 사유 명시.
   - 모달 2: `[중요] API 결과값 제공사항 변경에 따른 안내` — 11/10 1차 시행(계좌권리 `acno10`, 국내선물옵션 `cano`, `acnt_prdt_cd` 삭제)에 이어 **11/13(금) 해외선물옵션 6개 TR에서 `cano`, `acnt_prdt_cd` 추가 삭제 시행** 사전 안내.
   - 첨부: `attachments/kis/popup-portal-desktop-20261112.png`, `popup-portal-20261112.json`, 공지 전문 `notice-2c9545a7-70c7-4de8-94ab-f1119266ae92-20261111.json`, `notice-a075a300-09ed-4a79-8801-915d2bb468f6-20261111.json`.

3. **토스증권 메인 홈페이지 '지금 뜨는 산업' 툴팁 팝업**:
   - 위치: `https://www.tossinvest.com/` 실시간 차트 영역 내 '지금 뜨는 산업' 탭 상단 블루 풍선 모달.
   - 원문 요지: "요즘 어디로 돈이 몰리는지 보여요 - 새로워진 '지금 뜨는 산업'에서 거래대금 순으로도 볼 수 있어요."
   - 연결 기능: OpenAPI v1.2.28에서 신규 개설된 `/api/v1/sectors` 엔드포인트(산업 분류 목록, 섹터별 구성 종목, 거래대금/등락률 랭킹)와 100% 일치.
   - 첨부: `attachments/toss/popup-home-desktop-20261112.png`, `popup-home-20261112.json`.

4. **LS증권 비대면 다이렉트 계좌 수수료 할인 이벤트 전면 페이지**:
   - 위치: `https://openapi.ls-sec.co.kr` 진입 시 리다이렉트되는 `/event/2026-openapi-fee`.
   - 원문 요지: 2026.10.06 ~ 2026.12.31까지 비대면(다이렉트) 계좌 대상 OPEN API 매체 거래 수수료 대폭 인하 (KRX 0.015%, NXT 0.014%).
   - 첨부: `attachments/ls/event-2026-openapi-fee-20261112.html` (전체 HTML 확보), `popup-portal-desktop-20261112.png`, `popup-portal-20261112.json`.

5. **키움증권 본 홈페이지 공지 및 API 배너**:
   - 위치: `https://www1.kiwoom.com/m/main`
   - 배너 요지: "API 자동매매 ON / AI 활용방법 ON / 모의투자부터 실전, 자동매매까지" 영웅전 기능 배너.
   - 본 홈페이지 공지 확인: 11/11 해외선물옵션 증거금 변경, 11/09 해외주식 권리, 11/06 담보부족 반대매매 유예 등 노출 확인.
   - 첨부: `attachments/kiwoom/popup-home-mobile-20261112.png`, `popup-home-20261112.json`.

---

### 3. 조치 필요 (추가)

1. **🚨 키움증권 국내주식 계좌 TR 초당 1회 유량제어 시행 (긴급 P0 — 오늘 11/12 18:00 적용)**:
   - **시행일시: 2026년 11월 12일(목) 18:00 (오늘 오후 6시 정각)**
   - 내용: 국내주식 계좌 TR(`kt00001` 예수금, `kt00018` 계좌평가잔고, `kt00005` 체결내역 등)의 호출 한도가 초당 5회에서 **초당 1회**로 축소.
   - 초과 호출 시 즉시 유량제어 제한(에러 코드 반환).
   - 영향 경로:
     - `api-gateway-go/handlers/kiwoom_domestic.go:26,30,46,67`
     - `api-gateway-go/handlers/portfolio_source.go:37,38`
     - `api-gateway-go/kiwoom/client.go:88,89`
   - 권장 조치: 계좌 관련 TR 호출 간격을 최소 1050ms로 강제 슬립/스로틀링하는 미들웨어 적용 필수.

2. **⚠️ KIS 해외선물옵션 6개 TR 민감정보 필드 2차 삭제 (중요 P1 — 내일 11/13 금요일 시행)**:
   - **시행일시: 2026년 11월 13일(금)**
   - 대상 TR (6종):
     1. 해외선물옵션 주문가능조회 (`v1_해외선물-006`): `cano`, `acnt_prdt_cd` 삭제
     2. 해외선물옵션 기간계좌손익 일별 (`해외선물-010`): `cano`, `acnt_prdt_cd` 삭제
     3. 해외선물옵션 예수금현황 (`해외선물-012`): `cano`, `acnt_prdt_cd` 삭제
     4. 해외선물옵션 일별 주문내역 (`해외선물-013`): `cano`, `acnt_prdt_cd` 삭제
     5. 해외선물옵션 기간계좌거래내역 (`해외선물-014`): `cano`, `acnt_prdt_cd` 삭제
     6. 해외선물옵션 증거금상세 (`해외선물-032`): `cano`, `acnt_prdt_cd` 삭제
   - 영향 경로: `api-gateway-go/handlers/broker_kis.go` 및 해외선물옵션 응답 구조체에서 `cano` 필드 파싱 시 optional/null 허용 처리.

3. **ℹ️ DB증권 정기 점검에 따른 전 서비스 일시 중단 (안내 P2 — 11/14 토요일 09:30~17:30)**:
   - **중단일시: 2026년 11월 14일(토) 09:30 ~ 17:30 (8시간)**
   - 중단범위: Rest API 및 WebSocket 서비스 전체
   - 영향 경로: 당사 주말 데이터 검증 및 배치 작업이 해당 시간에 DB증권 API를 호출하지 않도록 스케줄 예외 등록.

---

## 공지 전수 대조표

2026-10-03 이후 각 증권사 개발자 포털, 본 홈페이지, FAQ, 자료실, 공식 GitHub 저장소에 등록된 공지 및 변경 사항의 전수 대조 결과입니다.

### 1. 증권사별 공지 현황 요약표

| 증권사 | 전체 공지 건수 | 2026-10-03 이후 게시 | 본문 확보 건수 | 미확보 및 사유 | 시행일 10/03 이후 공지 |
|---|---|---|---|---|---|
| **DB증권** | 66건 | 2건 | **2건 (100%)** | 0건 (없음) | 2건 (10/22 시스템 순단, 11/14 시스템 점검) |
| **Kiwoom** | 60건 | 5건 | **5건 (100%)** | 0건 (없음) | 3건 (10/29 kt00018 유량제어, 11/01 서머타임 종료, 11/12 계좌 TR 초당 1회 유량제어) |
| **KIS** | 100건 | 4건 | **4건 (100%)** | 0건 (없음) | 2건 (11/11 재무분석 7종 종료, 11/10·11/13 민감정보 삭제) |
| **LS증권** | 67건 | 3건 | **3건 (100%)** | 0건 (없음) | 3건 (10/07 차트TR 필드추가, 10/14 수수료이벤트, 10/16 세션유량제어) |
| **Toss** | 해당 없음 (별도 게시판 없음) | OpenAPI v1.2.28 판올림 | **100% 확보** | 0건 (없음) | OpenAPI v1.2.28 (10/24 배포, 섹터/랭킹/거래내역 신설) |

---

### 2. 증권사별 10/03 이후 공지 전수 상세 대조 목록

#### 1) DB증권 (전체 66건 중 10/03 이후 2건)
| 번호/ID | 게시일 | 제목 | 시행일 | 본문 확보 여부 | 첨부 파일명 | 핵심 내용 요약 |
|---|---|---|---|---|---|---|
| `70bb4b7c-a9ef-4994-86dc-0958941b9b97` | 2026-11-09 | [시스템점검] 서비스 이용 일시중단 안내 (26.11.14) | 2026-11-14 09:30~17:30 | **확보 완료** | `dbsec/notice-70bb4b7c-a9ef-4994-86dc-0958941b9b97-20261111.json` | 시스템 안정성 패치로 Rest API/WebSocket 전면 중단 (8시간) |
| `6a503d88-616a-437a-aaa5-d18f72d3542d` | 2026-10-22 | [공지][중요] 시스템 작업으로 인한 순단 발생 안내 | 2026-10-22 16:00~17:00 | **확보 완료 (신규)** | `dbsec/notice-6a503d88-616a-437a-aaa5-d18f72d3542d-20261112.json` | 당일 16:00~17:00 시스템 작업으로 인한 OpenAPI 일시 순단 안내 |

#### 2) 키움증권 (전체 60건 중 10/03 이후 5건)
| seqid | 게시일 | 제목 | 시행일 | 본문 확보 여부 | 첨부 파일명 | 핵심 내용 요약 |
|---|---|---|---|---|---|---|
| `68` | 2026.11.09 | 국내주식 계좌 TR 유량제어 정책 변경 안내 | **2026.11.12 18:00** | **확보 완료** | `kiwoom/notices-detail-20261111.json`<br/>`kiwoom/notice_68_target_tr_261109115800727LSKE.png` | 국내주식 계좌 TR(`kt00001`, `kt00018` 등) 초당 5회 → **초당 1회 축소** |
| `67` | 2026.10.27 | [해외주식] 2026년 서머타임 종료에 따른 거래시간 변경 안내 | 2026.11.01 | **확보 완료** | `kiwoom/notices-detail-20261111.json`<br/>`kiwoom/notice_67_trading_hours_261027203338666549T.png` | 미국 정규장 23:30~06:00 변경 안내 |
| `66` | 2026.10.27 | 계좌평가잔고내역요청(kt00018) 유량제어 변경 안내 | 2026.10.29 18:00 | **확보 완료** | `kiwoom/notices-detail-20261111.json` | `kt00018` 단독 초당 5회 → **초당 3회 축소** (이후 68호로 초당 1회 통합) |
| `65` | 2026.10.21 | [미국주식] 주간거래 시세 정상화 안내 | 2026.10.21 15:30 | **확보 완료** | `kiwoom/notices-detail-20261111.json` | 주간거래 호가/시세 전송 정상화 완료 안내 |
| `64` | 2026.10.21 | [미국주식] 주간거래 시세 중단 안내(주문정상) | 2026.10.21 12:45 | **확보 완료** | `kiwoom/notices-detail-20261111.json` | 블루오션 ATS 통신 장애로 주간거래 시세 일시 중단 안내 |

#### 3) KIS (한국투자증권) (전체 100건 중 10/03 이후 4건)
| ID | 게시일 | 제목 | 시행일 | 본문 확보 여부 | 첨부 파일명 | 핵심 내용 요약 |
|---|---|---|---|---|---|---|
| `2c9545a7-70c7-4de8-94ab-f1119266ae92` | 2026-10-27 | Open API 일부 서비스(국내주식 재무분석 API 7종) 종료 안내 | **2026-11-11 16:00** | **확보 완료** | `kis/notice-2c9545a7-70c7-4de8-94ab-f1119266ae92-20261111.json` | 재무분석 API 7종 서비스 종료 및 전면 호출 차단 |
| `a075a300-09ed-4a79-8801-915d2bb468f6` | 2026-10-29 | [중요] API 결과값 제공사항 변경에 따른 안내 | **2026-11-10 / 11-13** | **확보 완료** | `kis/notice-a075a300-09ed-4a79-8801-915d2bb468f6-20261111.json` | Output 계좌번호(`cano`, `acno10`), 상품코드 등 민감정보 삭제 |
| `0ce6dfbf-08c7-4198-91e6-636e7a898fac` | 2026-10-23 | KIS Developers 신규 서비스 오픈 안내 | 2026-10-23 | **확보 완료** | `kis/notice-0ce6dfbf-08c7-4198-91e6-636e7a898fac-20261111.json` | AI 코딩 어시스턴트(Claude/GPT 연동) 및 전략빌더 신규 서비스 개설 |
| `cfdf8ab9-adfb-4a89-b6e1-bb9d6a3eda22` | 2026-10-21 | 미국주식 금일 주간거래 유의 안내 (15:30 정상화 완료) | 2026-10-21 | **확보 완료** | `kis/notice-cfdf8ab9-adfb-4a89-b6e1-bb9d6a3eda22-20261111.json` | 미국 주간거래 체결/시세 지연 및 15:30 정상화 완료 |

#### 4) LS증권 (전체 67건 중 10/03 이후 3건)
| 번호/ID | 게시일 | 제목 | 시행일 | 본문 확보 여부 | 첨부 파일명 | 핵심 내용 요약 |
|---|---|---|---|---|---|---|
| `67` (`03f7e4d4-cdb3-4276-a7b6-0f27ca5ebfb5`) | 2026-10-16 | [공지] OPEN API 시스템작업 및 1차 유량제어 시행 안내 | **2026-10-31 08:00** | **확보 완료** | `ls/notice-20261016_rate_limit-03f7e4d4-cdb3-4276-a7b6-0f27ca5ebfb5-20261111.html` | 웹소켓 세션 계좌당 3개 유량제어 시행 및 세션초기화 TR 신설 |
| `66` (`9997accd-08fc-4063-8c91-dcade4e0bba0`) | 2026-10-14 | [안내]국내선물옵션 API거래 수수료 할인 이벤트 오픈 안내 | 2026-10-06 ~ 12-31 | **확보 완료** | `ls/notice-20261014_event-9997accd-08fc-4063-8c91-dcade4e0bba0-20261111.html`<br/>`ls/event-2026-openapi-fee-20261112.html` | 비대면 다이렉트 계좌 대상 선물옵션/주식 수수료 대폭 인하 |
| `65` (`90fd71b7-edf5-42bd-92db-700be878b78f`) | 2026-10-07 | [안내] 일부 TR 입력 필드 추가 안내 | **2026-10-22 16:00** | **확보 완료** | `ls/notice-20261007_tr_fields-90fd71b7-edf5-42bd-92db-700be878b78f-20261111.html` | `t8412`, `t8452` InBlock에 `krx_mmk_gubun` 필수 추가, `t1410` `jong_gbn` 추가 |

---

### 3. 부가 채널(FAQ·이용안내·자료실·GitHub) 전수 대조 결과

1. **포털 FAQ 및 이용안내 고정글**:
   - **KIS Developers FAQ**: 2026-10-06 신규 FAQ `Open API 데이터 이용 범위 및 사용 정책 안내` (`1f422ddb-7a9c-4279-9ecb-21eb750a4b7a`) 등록 확인.
     시세 데이터의 개인 투자 목적 외 제3자 제공·배포 엄격 금지 조항 안내 (재무분석 API 종료와 직결).
     전문 확보: `attachments/kis/faq-1f422ddb-7a9c-4279-9ecb-21eb750a4b7a-20261112.json`.
   - **Toss OpenAPI FAQ / Overview**: `attachments/toss/faq-20261111.md` 및 `overview-20261111.md`로 100% 확보 완료.

2. **포털 자료실 및 고정 게시물**:
   - **DB증권 자료실**: 총 4건 등록 확인 (`attachments/dbsec/dataroom-posts-20261111.json`). 2026-10-03 이후 신규 게시물 0건 (최근 글은 2025-01월 등록).
   - **키움증권 고정 자료**: HTS-REST API TR 매칭 워크북 및 PDF (`kiwoom_tr_matching_251106-20261003.xlsx`, `pdf`) 존치 확인.

3. **공식 GitHub 샘플 저장소 10/03 이후 변경 전수 대조**:
   - **KIS (`koreainvestment/open-trading-api`)**:
     - 10/03 이후 커밋 **5건** 등록 확인:
       1. `3a9be59a` (2026-10-27): fix: 토큰 관리 및 OS 간 호환성 오류 수정
       2. `f89a8cc4` (2026-10-27): fix: KIS Trading MCP 주문 API 'CANO' TypeError 수정
       3. `cd63caee` (2026-10-23): KIS Developers 신규 서비스 오픈 안내 추가
       4. `2077773a` (2026-10-14): strategy_builder 및 backtester 보안 강화 (`rate_limit.py`, `log_sanitize.py`)
       5. `20827910` (2026-10-08): KIS Trading MCP npm 패키징 추가 (`cli.js`, `package.json`, `uv.lock`)
     - 최신 zip 원본 확보: `attachments/kis/main-20261111.zip` (7,030,003바이트).
   - **키움증권 (`Kiwoom-Securities/Kiwoom-REST-API`)**:
     - 10/03 이후 신규 커밋 **0건** (코드 변경 없음, 저장소 메타/README 타임스탬프만 갱신).
     - 최신 zip 원본 확보: `attachments/kiwoom/main-20261111.zip` (1,824,824바이트).
