# 브로커 API 재대조 (2026-12-01)

공개 포털의 정적 명세·공지·FAQ·공식 GitHub 저장소를 2026-12-01 KST에 전수 재수집하여 2026-11-11(및 11-12) 기준본과 대조했다. 수집 URL·시각·바이트·SHA-256과 미확보 사유는 [첨부 목록](./attachments/MANIFEST.md)에 기록했다. 로그인·실API 호출·실행 중인 서비스 접속은 수행하지 않았다.

---

## 🚨 즉시 조치 필요 사항

| 우선순위 | 증권사 | 구분 | 항목 / 변경 내용 | 시행일 / 게시일 | 우리 영향 후보 (grep, 코드 미수정) | 근거 링크 / 원문 |
|---|---|---|---|---|---|---|
| **긴급 (P0)** | **KIS** | **API 사용 중단 요청 (`Hashkey`)** | **`[긴급] Hashkey API 사용 중단 요청`**<br>KIS 공지 원문: "현재 Hashkey는 1년 전부터 API 명세 등이 모두 내려가 있으며, 검증 절차를 수행하고 있지 않습니다. 그 뿐만 아니라 주문을 내시는데 있어 Hashkey는 전혀 필수값이 아니며 오히려 주문 장애 유발 요소가 될 수 있으니 해당 API는 호출 하시지 말아주시길 부탁 드립니다." | 게시: **2026-11-24** | `apps/open-trading-api/core-engine-rust/src/kis_rest.rs:121,215,216,220,232,233,293,294,350~381`<br>`apps/open-trading-api/core-engine-rust/src/watch_bot/gateway.rs:2563,2875,2913`<br>`apps/open-trading-api/core-engine-rust/src/n18_order_guard.rs:3`<br>`apps/open-trading-api/core-engine-rust/src/observability.rs:234`<br>관련 테스트: `n18_kis_transport_tests.rs`, `order_api_tests.rs`, `order_input_roundtrip_tests.rs`, `order_reservation_tests.rs`, `restore_r6_kis_session_end_tests.rs` | [KIS 11/24 공지 전문](./attachments/kis/notice-8e37b6d6-b3ef-4e32-acf7-d198e5a039f5-20261201.json) |
| **중요 (P1)** | **KIS** | **GitHub 웹소켓 교정 및 응답 컬럼 수정** | 1) 웹소켓 구독 해제 `tr_type` 주석/문서 교정(`"0"` → **`"2"`**, 커밋 `b0a0d33b`)<br>2) `ccnl_nxt.py`/`chk_ccnl_nxt.py` 및 `overseas_stock/asking_price.py`(`HDFSASP0` 대문자 `RSYM..DASK10` 10호가)·`delayed_asking_price_asia`·`delayed_ccnl` 응답 컬럼 수정 | 2026-11-13 ~ 11-24 | 우리 코드 `core-engine-rust/src/kis_ws.rs:165`, `ls-market-feed/kis_ws.go:406-412`는 **이미 `"2"` 사용 중**(무영향).<br>`HDFSASP0` 참조 후보: `core-engine-rust/src/ws.rs:1344`, `api-gateway-go/handlers/generated_overseas_stock_quote.go:28,184` | [KIS main-20261201.zip](./attachments/kis/main-20261201.zip) |
| **중요 (P1)** | **KIS** | **엑셀 명세 변경 12시트** | 1) 해외선물옵션 6종(`주문가능조회`, `기간계좌손익 일별`, `예수금현황`, `일별 주문내역`, `기간계좌거래내역`, `증거금상세`) Output `cano`·`acnt_prdt_cd` 삭제 반영(11/13 시행분)<br>2) `해외주식 시가총액순위`(`HHDFS76350100`) Query Input `CURR_GB`(1:외화, 2:원화) 필수 추가<br>3) `당사 해외주식담보대출 가능 종목`(`CTLN4050R`) `stff_name`, `장내채권 발행정보`(`CTPF1101R`) `oprt_stfno`/`oprt_stff_name`/`frst_erlm_stfno` 삭제 | 2026-11-13 시행분 및 12-01 확인분 | `api-gateway-go/handlers/generated_overseas_futureoption_account.go:11~136`<br>`api-gateway-go/handlers/generated_overseas_stock_quote.go:28,184`<br>`api-gateway-go/handlers/generated_domestic_bond_quote.go:76` | [KIS 전체문서 엑셀](./attachments/kis/kis_api_collection-20261201.xlsx) |
| **안내 (P2)** | **Kiwoom** | **신규 TR 19종 및 에러코드 2종** | 공지 69호: **소수점 10종**(`ka14640`, `kt14401`~`kt14407`, `kt14430`, `kt14641`) 및 **예약주문 9종**(`kt03311`~`kt03313`, `kt03315`~`kt03318`, `kt03320`~`kt03321`) 신설(주문성 5/s, 조회성 1/s). 에러코드 **`1518`**, **`1904`** 추가. 단, `getApiInfoListAjax`가 EverSafe `CD-14000`으로 차단되어 상세 필드 JSON 미확보 | 게시: **2026-11-27** | 현 시점 우리 코드 직접 참조 없음(신규 기능 도입 시 참고). 에러코드 `1904`(NXT 주문 불가 종목)는 국내 주문 게이트 매핑 시 참고 | [키움 공지 69호](./attachments/kiwoom/notice-69-20261201.json)<br>[추가 TR 이미지](./attachments/kiwoom/notice_69_added_tr_261127105446819BT6K.png)<br>[에러코드 JSON](./attachments/kiwoom/getErrorCodeListAjax-20261201.json) |
| **안내 (P2)** | **LS증권** | **이용약관 통합 및 개정** | 「API 서비스 이용약관」 통합 개정: **트래픽 급증 시 별도 공지 없이 호출 횟수 제한 근거 신설**, 서비스 변경 사전 공지 **15일→7일 단축**, 해외선물옵션 계좌 등록 수 "최대 3개"→"회사가 정하는 수" 탄력화, AI 서비스 이용 기준 신설 | 시행: **2026-12-28** | `apps/open-trading-api/ls-coordinator/`<br>`apps/open-trading-api/ls-market-feed/` (무통보 제한 가능성 대비 백오프·모니터링 유의) | [LS 11/27 공지](./attachments/ls/notice-20261127_terms-e78aafa7-7a87-45c2-851f-9c6ed995bff5-20261201.html) |
| **안내 (P2)** | **DB증권** | **시스템 점검 (부분 중단)** | **`임의기간수익률집계 API` 일시 중단** | **2026-12-05 (토) 09:00~18:00** | DB증권은 현재 어댑터 미배선(`apps/` 내 참조 0건) | [DB증권 11/27 공지](./attachments/dbsec/notice-ef69c03a-d7fa-4d8a-ba8a-0192c1498721-20261201.json) |
| **안내 (P2)** | **Toss** | **OpenAPI v1.2.31 및 FAQ** | `OrderCreateRequest.timeInForce` `DAY` 만료 기준 상세화(US 애프터마켓 종료까지, KR 늦어도 애프터마켓 종료 후 취소·정규장 체결 시장에 따라 정규장 종료 후 취소 가능), 조건주문 409 `already-processing`·주문정정 409 `opposite-pending-order-exists` 예시 추가, FAQ `422 investor-exchange-not-integrated` 신설 | 2026-12-01 확인 | `apps/open-trading-api/api-gateway-go/toss/` (클라이언트 에러/세션 만료 처리 시 참고) | [Toss OpenAPI](./attachments/toss/openapi-20261201.json)<br>[Toss FAQ](./attachments/toss/faq-20261201.md) |
| **안내 (P2)** | **KIS** | **해외선물 VIX선물 시세 유료화** | CBOE Futures Exchange(CFE) 정책 변경으로 VIX선물 API 시세 유료 전환 예정 | **2027-01-01** | 해외선물 VIX 연동 계획이 있을 경우 사전 비용 신청 필요 | [KIS 11/23 공지](./attachments/kis/notice-01bdffcc-73cf-4885-a55f-e7ce3b05906b-20261201.json) |

---

## 변경 사항 요약 (2026-11-11 → 2026-12-01)

| 증권사 | 항목 | 2026-11-11 | 2026-12-01 | 변경 요지 |
|---|---|---|---|---|
| **Toss** | OpenAPI JSON | v1.2.28 (534,361B, 40경로, 109스키마) | **v1.2.31 (537,138B, 40경로, 109스키마)** | `OrderCreateRequest.timeInForce` `DAY` 설명 상세화, 409 에러 예시 3종 보강 |
| **Toss** | AsyncAPI JSON | v1.2.3 (65,344B, 5채널) | **무변경 (SHA-256 동일)** | `realtime-conditional-order` 포함 5채널 유지 |
| **Toss** | Overview / FAQ | `overview-20261111.md` / `faq-20261111.md` | **일부 갱신** | `overview.md` 409 `already-processing` 보강, `faq.md` `422 investor-exchange-not-integrated` 신설 및 `409 opposite-pending-order-exists` 국내 한정 문구 제거 |
| **Kiwoom** | 포털 API 명세 | 356 API JSON 확보 | **미확보 (EverSafe `CD-14000` 차단)** | `POST /guide/getApiInfoListAjax` HTTP 400 EverSafe 차단, `GET` HTTP 500 |
| **Kiwoom** | 에러코드 JSON | 37건 (`9,644B`) | **39건 (`10,136B`, +2건)** | `1518` (next-key 형식 오류), `1904` (NXT 주문 불가 종목) 추가 |
| **Kiwoom** | 공지사항 | 최신 seqid 68 | **최신 seqid 69 (+1건, 총 60건)** | 공지 69호(11/27): 소수점 10종 + 예약주문 9종 TR 신설. 공지 59호(09/09 KRX 애프터마켓) 전문 추가 확보 |
| **Kiwoom** | GitHub 샘플 | `main-20261111.zip` (1,824,824B) | **`main-20261201.zip` (1,835,843B, 7커밋)** | Apache-2.0 전환, `NOTICE`, `llms.txt`, `glama.json`, `.github/ISSUE_TEMPLATE/`, `README.md` 개편(`kwcli`·MCP) |
| **LS증권** | API 그룹·TR·가이드 | 42그룹, 369 TR (`tr-guides` v20261109) | **무변경 (SHA-256 동일)** | `apis-public.json`·`tr-guides.json`·`guide/menu` 모두 바이트 동일 |
| **LS증권** | 공지사항 | 57건 (최신 67번) | **58건 (최신 68번, +1건)** | 공지 68호(11/27): API 서비스 이용약관 통합·개정(12/28 시행, 사전 공지 15일→7일) |
| **KIS** | 전체 문서 엑셀 | 354시트 (1,306,180B) | **354시트 (1,305,803B, 12시트 변경)** | 해선옵 6종 `cano`/`acnt_prdt_cd` 삭제, `해외주식 시가총액순위` `CURR_GB` 추가, `CTLN4050R`/`CTPF1101R` 직원 필드 삭제, 3시트 설명 보강 |
| **KIS** | 공지사항 | 100건 (최신 10/29) | **100건 (11/11 이후 신규 3건)** | 11/24 **Hashkey 사용 중단 요청(P0)**, 11/23 VIX선물 유료화(2027-01-01), 11/27 해선옵 시세서버 증설(11/28) |
| **KIS** | GitHub 샘플 | `main-20261111.zip` (7,030,003B) | **`main-20261201.zip` (7,030,781B, 5커밋)** | 47개 파일 수정: 웹소켓 해제 `tr_type` `"0"`→`"2"`, `ccnl_nxt`·`HDFSASP0` 등 응답 컬럼 수정, 종목마스터 `info_type` 주석 |
| **DB증권** | 공개 API·자료실 | 183 API / 자료실 4건 | **무변경 (SHA-256 동일)** | 공개 API·자료실 변동 없음 |
| **DB증권** | 공지사항 | 66건 | **67건 (+1건)** | 11/27 공지: 2026-12-05(토) 09:00~18:00 `임의기간수익률집계 API` 점검 중단 |

---

## 2026-09-14 KRX 애프터마켓·NXT 제도 변경 반영 확인 (재점검)

2026-09-14 시행된 KRX 애프터마켓(16:00~20:00, 시간외단일가 폐지) 및 NXT 제도 변경에 대해 KIS·Kiwoom 공식 공지 원문을 재확인했다.

1. **KIS ([09/09 공지 `26dfe350`](./attachments/kis/notice-26dfe350-eb72-48e5-8175-34eb27970f3e-20261201.json), [엑셀](./attachments/kis/kis_api_collection-20261201.xlsx))**:
   - `ORD_DVSN`: `41~47` KRX 애프터마켓 호가 7종, `27~29` NXT 프리마켓 전용 GTP 호가 3종(08:50 미체결 일괄 취소). 애프터마켓에서 ETP 거래 불가.
   - `AFHR_FLPR_YN` (`TTTC8434R` 등 잔고조회): `N` KRX정규장종가 / `X` NXT / `Y` KRX+NXT 통합시세.
   - 실시간 `H0STCNT0`·`H0UNCNT0`·`H0NXCNT0`·`H0STASP0`에 `MARKET_CLS_CODE` (`1`:프리, `2`:정규, `3`:애프터, `5`:종가) 추가, `H0UNASP0`에 `ANTC_EXCH_CLS_CODE` (`1`:KRX, `2`:NXT) 추가.
   - **특이사항(문서 내부 불일치 확인):** 12-01 기준 최신 `kis_api_collection-20261201.xlsx`의 `주식주문(현금)` 시트 `ORD_DVSN` 설명란에는 여전히 `00~04, 05, 06, 11~14` 일부 코드만 요약 기재되어 있고 `41~47`/`27~29`는 공지 `26dfe350`에만 상세 등재되어 있음(기존 `kis-open-trading-api-original-structure-and-functional-spec-ko.md` §10 반영분 유효).
2. **Kiwoom ([09/09 공지 59호 전문](./attachments/kiwoom/notice-59-20261201.json))**:
   - 지난 09/19 대조 당시 목록만 확보되고 본문이 미확보였던 공지 59호 전문을 이번에 확보했다.
   - KRX 시간외단일가 폐지 및 애프터마켓(16:00~20:00, ±30%, VI 적용·CB/사이드카 미적용, ETF·ETN 불가, 정규장 미체결 자동 미이전), NXT 정적 VI 신규 도입 및 VI 발동 시 2분 단일가매매 전환, 거래정지 후 재개 시 30초 단일가매매, 대주거래 애프터마켓 확대, SOR 20시까지 적용 및 동시 VI 시 선발생 거래소 집행(08:00~08:50 VI 시 NXT 접수)이 명시되었다.
3. **우리 코드 기존 반영·계약 테스트 위치 (후보)**:
   - `tests/architecture/n18_aftermarket_code_contracts.py` (KIS `ORD_DVSN=07` 금지 검사)
   - `apps/open-trading-api/core-engine-rust/src/session.rs` / `order_api.rs` / `kis_rest.rs`

---

## 증권사별 상세 분석

### 1. Toss (토스증권)

1. **OpenAPI 스펙 갱신 (`v1.2.28` → `v1.2.31`)**:
   - 경로(40개)와 컴포넌트 스키마(109개), `asyncapi.json`(`v1.2.3`, 5채널) 구조는 유지.
   - **`OrderCreateRequest.timeInForce` (`DAY` 유효기간 설명 상세화)**:
     - 미국 주식: 데이마켓 접수 주문도 같은 거래일의 애프터마켓 종료까지 유효.
     - 국내 주식: 늦어도 애프터마켓 종료 후 취소되며, 정규장에 접수한 주문은 체결되는 시장에 따라 정규장 종료 후 취소될 수 있음.
   - **409 충돌 응답 예시 추가**:
     - `GET /api/v1/conditional-orders/{conditionalOrderId}` 및 `POST /api/v1/conditional-orders/{conditionalOrderId}/modify`: `409 already-processing` (`retryAfterSeconds: 1`, 조건주문 상태 변경과 충돌) 예시 추가.
     - `POST /api/v1/orders/{orderId}/modify`: `409 opposite-pending-order-exists` 예시 추가.
2. **`overview.md` 및 `faq.md` 갱신**:
   - `overview.md` 에러표의 `409 already-processing` 설명에 조건주문 상태 동시 변경(조건 실행 등) 케이스 추가.
   - `faq.md`: `409 opposite-pending-order-exists` 안내에서 "국내 주식에만 적용되며 미국 주식에는 적용되지 않습니다" 제한 문구 제거(일반 주문 공통 적용으로 정비). **`422 investor-exchange-not-integrated`** FAQ 항목 신설(국내주식 주문·정정은 계좌 투자자지시 거래소가 통합(SOR)일 때만 접수).

---

### 2. Kiwoom (키움증권)

1. **공지 69호 (2026-11-27) — 국내주식 소수점 10종 및 예약주문 9종 TR 신설**:
   - **소수점 TR 10종** (유량제어: 주문성 5/s, 조회성 1/s):
     - `ka14640`(소수점 가능종목 전체조회), `kt14401`(매수주문), `kt14402`(매도주문), `kt14403`(취소주문), `kt14404`(체결배분내역 조회), `kt14405`(미체결내역 조회), `kt14406`(주문가능금액 조회), `kt14407`(잔고조회), `kt14430`(온주전환 내역 조회), `kt14641`(소수점 가능여부 조회).
     - 사전 신청(`[영웅문S#]` 국내주식>소수점>소수점시작하기 또는 `[영웅문4]` `[1444]`) 필수. 실시간 체결이 아닌 주문 취합 후 지정시간(10시·11시·13시·15시) FOK 주문 방식.
   - **예약주문 TR 9종** (가능시간: **16:00 ~ 익영업일 07:30**):
     - `kt03311`(예약 매수주문), `kt03312`(예약 매도주문), `kt03313`(예약주문 취소), `kt03315`(신용/대출예약 매수주문), `kt03316`(신용/대출예약 매도주문), `kt03317`(일자별 예약 조회), `kt03318`(예약내역 조회), `kt03320`(예약주문 단가 정정), `kt03321`(기간예약주문 종료일자 정정).
   - **미확보 사유:** 포털 `/guide/getApiInfoListAjax`가 EverSafe(`CD-14000`)로 차단되어 19개 신규 TR의 세부 요청/응답 필드 JSON은 확보하지 못했다.
2. **에러코드 추가 (37건 → 39건)**:
   - `1518`: `next-key 값 형식이 올바르지 않습니다. API ID={?} 실패사유={?}`
   - `1904`: `NXT 주문 불가 종목입니다. 종목코드={?}`
3. **공식 GitHub (`Kiwoom-REST-API`) 갱신 (11/27~11/29 커밋 8건)**:
   - 라이선스 Apache-2.0 전환(`LICENSE.md`, `NOTICE`), `llms.txt`, `glama.json`, `.github/ISSUE_TEMPLATE/*` 추가 및 `README.md` 전면 개편(`kwcli`, `kiwoom-spec-mcp`, `kiwoom-exec-mcp` 안내; 저장소 기준 337개 API 표기).

---

### 3. LS증권

1. **공개 API 카탈로그·TR 명세**:
   - `/api/apis/public?size=100` (42그룹·369 TR) 및 `/api/apis/public/tr-guides.json` (version `20261109012812600`)은 11-11/11-12 기준과 SHA-256 완전 동일.
2. **공지 68호 (2026-11-27) — API 서비스 이용약관 통합 및 개정 안내**:
   - **시행일:** **2026년 12월 28일(월)** (이의제기·해지 기한: 2026-12-27까지).
   - 기존 3개 약관(Xing API, OpenAPI, Xing 해외선물)을 **「API 서비스 이용약관」**으로 통합.
   - **실운영 유의점:** ① 트래픽 급증 시 전체 고객 보호를 위해 **별도 공지 없이 호출 횟수 제한** 가능 ② 서비스 변경 사전 공지 기간 **15일 → 7일** 단축 ③ 해외선물옵션 계좌 등록 가능 수를 "최대 3개"에서 "회사가 정하는 수"로 변경 ④ AI 기반 서비스 이용 기준 및 고객 책임 조항 신설.

---

### 4. KIS (한국투자증권)

1. **🚨 [P0 긴급] Hashkey API 사용 중단 요청 (공지 `8e37b6d6`, 2026-11-24)**:
   - 1년 전부터 명세가 제거되어 검증 절차를 수행하지 않으며, 주문 시 비필수·장애 유발 가능성이 있으므로 호출 중단을 공식 요청.
   - 우리 코드 후보: `apps/open-trading-api/core-engine-rust/src/kis_rest.rs` 및 `watch_bot/gateway.rs` 등에서 `/uapi/hashkey` 호출 경로 존재.
2. **전체 문서 엑셀(`kis_api_collection-20261201.xlsx`, 354시트) 변경 12시트**:
   - **해외선물옵션 6종 Output `cano`·`acnt_prdt_cd` 삭제 반영(11/13 시행분):** `해외선물옵션 주문가능조회`, `해외선물옵션 기간계좌손익 일별`, `해외선물옵션 예수금현황`, `해외선물옵션 일별 주문내역`, `해외선물옵션 기간계좌거래내역`, `해외선물옵션 증거금상세`.
   - **`해외주식 시가총액순위`(`HHDFS76350100`)**: Query Input `CURR_GB` (`통화구분`, string Y 1, `1:외화기준 2:원화기준`) 신규 추가.
   - **직원 민감정보 추가 삭제:** `당사 해외주식담보대출 가능 종목`(`CTLN4050R`) Output `stff_name` 삭제, `장내채권 발행정보`(`CTPF1101R`) Output `oprt_stfno`, `oprt_stff_name`, `frst_erlm_stfno` 삭제.
   - **설명 보강 3시트:** `종목별 투자자매매동향(일별)` `FID_ORG_ADJ_PRC`(`0: 원주가 , 1: 수정주가`), `프로그램매매 종합현황(일별)`(`시간외 거래 데이터도 포함`), `관심종목(멀티종목) 시세조회`(`hour_cls_code` `0/B/A/C` 코드 및 `acml_vol`/`acml_tr_pbmn` 영업일 05:30~06:00 초기화).
3. **공식 GitHub (`open-trading-api`) 갱신 (11/13~11/30 커밋 5건, 47파일 수정)**:
   - `b0a0d33b` (11/24): 웹소켓 실시간 구독 해제 `tr_type` docstring/주석을 `"0"`에서 `"2"`로 교정(`examples_llm`, `examples_user`, `MCP data.csv`).
   - `4a51f912` (11/13), `605df1cd` (11/16), `74b0a082` (11/16): `ccnl_nxt.py`/`chk_ccnl_nxt.py`, `overseas_stock/asking_price.py`(`HDFSASP0` 대문자 `RSYM..DASK10` 10호가), `delayed_asking_price_asia`, `delayed_ccnl` 응답 컬럼 수정.
   - `f098dc73` (11/30): `stocks_info/종목마스터정보(지수선물옵션).h` (`N/O/P/Q/R/S/H/I`) 및 `(주식선물옵션).h` (`7/8`) `info_type` 주석 추가.
4. **기타 공지**:
   - `01bdffcc` (11/23): 해외선물 VIX선물 API 시세 유료화 안내(**2027-01-01** 시행, CFE 정책 변경).
   - `f6182b23` (11/27): 해외선물/옵션 시세 서버 증설 작업(2026-11-28 09:00~12:00 기종료).

---

### 5. DB증권

1. **공개 API 목록·자료실**: 183개 공개 API 및 자료실 4건 모두 2026-11-11과 SHA-256 동일.
2. **신규 공지 (2026-11-27)**: `[시스템점검] 서비스 이용 일시중단 안내 (26.12.05, 토)` (`ef69c03a-d7fa-4d8a-ba8a-0192c1498721`) — **2026-12-05(토) 09:00~18:00** 동안 `임의기간수익률집계 API` 중단 예정.

---

## ⭐ 실시간 웹소켓 등록·세션 한도 및 VI·장 운영 정보 TR 최신 명세 (2026-12-01 기준)

다른 조사에서 바로 참조할 수 있도록 5개 증권사의 웹소켓 세션/구독 한도와 변동성완화장치(VI)·장 운영 정보 TR 최신 명세를 공식 원문 기준으로 정리한다.

### 1. 증권사별 실시간 웹소켓 세션 · 등록(구독) 한도 비교표

| 증권사 | 세션(연결) 한도 | 등록(구독) 개수 한도 | 등록·구독 속도(Rate) 및 유지 규칙 | 구독 등록/해제 프로토콜 | 출처 (확인일: 2026-12-01) |
|---|---|---|---|---|---|
| **KIS** | **1 계좌(앱키)당 1세션**<br>*(1 PC에서 서로 다른 앱키로 다중 연결 가능)* | **1세션당 합산 41건**<br>*(국내주식·해외주식·국내파생·해외파생 모든 실시간 체결가+호가+예상체결+체결통보 합산)* | - 접속키(`/oauth2/Approval`) 발급: 초당 1건<br>- 체결통보는 HTS ID 단위로 등록(해당 ID의 모든 계좌 수신)<br>- 동시 호출 시 100~150ms 간격 권장 | `tr_type`: **`"1"` 등록 / `"2"` 해제** *(GitHub `b0a0d33b`로 구 오기 `"0"` 정정)* | [KIS 유량 공지 `d0d1a83f`](./attachments/kis/notice-d0d1a83f-6f8d-4437-9700-6d26702fd989-20261201.json)<br>[KIS main-20261201.zip](./attachments/kis/main-20261201.zip) |
| **LS증권** | **계좌(앱키)당 동시 3세션**<br>*(2026-10-31 08:00 시행; 구 "계좌 무제한·IP당 20개" 축소)* | **명문 상한 미정 (향후 제한 예고)**<br>10/16 공지 원문: *"※ 향후 구독갯수 제한 예정입니다."*<br>*(6/10 과거 실측에서는 단일 소켓 4,288종목 0에러 수락, 단 현행은 3세션 한도 내 운용 필수)* | - 등록 rate: **200건 / 5초 (≈40/s, 소켓별)** (`rsp_cd=10003`)<br>- 신규 연결 rate: 공인 IP 단위 제한 있음(공식 수치 미기재)<br>- 강제 세션 초기화: `POST /websocket/session/clear` (1 TPS) | `tr_type`: `1` 계좌등록, `2` 계좌해제, `3` 실시간 시세 등록, `4` 실시간 시세 해제<br>*(NXT: `'N'+6자리+공백3`, 통합: `'U'+6자리+공백3`)* | [LS 10/16 공지](./attachments/ls/notice-20261016_rate_limit-03f7e4d4-cdb3-4276-a7b6-0f27ca5ebfb5-20261111.html)<br>[LS 구조 문서](./ls-sec-openapi-structure-and-functional-spec-ko.md) |
| **Kiwoom** | 공식 문서상 세션 수 상한 미명시 | 공식 JSON(`getApiInfoListAjax`)에 구독 개수 수치 미명시<br>*(조건검색/시세 `grp_no` 그룹 단위 관리; 한도 수치는 미확인)* | - 접속 직후 `{"trnm":"LOGIN","token":...}` 전송<br>- 서버 `PING` 수신 시 동일 payload 반사 송신<br>- `1h`(VI)·`0s`(장시작시간)은 `item: [""]` 전체 수신형 | `trnm`: `"REG"` 등록 / `"REMOVE"` 해제, `refresh`: `"0"`(그룹 전체 해지 후 등록) / `"1"`(추가·삭제) | [getApiInfoListAjax-20261111.json](./attachments/kiwoom/getApiInfoListAjax-20261111.json)<br>[Kiwoom 구조 문서](./kiwoom-rest-api-structure-and-functional-spec-ko.md) |
| **Toss** | `AsyncAPI` / `overview.md`상 연결 수 상한 별도 미명시 | **연결당 100건** (`codes` 합산 — 채널×종목/계좌 조합 기준; 초과 시 `too-many-topics` / `too-many`) | - 선언(구독 요청) 빈도: **5회/초** (`rate-limit-exceeded`)<br>- **180초간 클라이언트 수신 없으면 연결 종료** (60초 간격 `PING` 권장) | JSON 배열 **full-replace** 선언(빈 배열 `[]` = 전체 해제), 별도 VI/장운영 웹소켓 채널 없음 | [Toss overview](./attachments/toss/overview-20261201.md)<br>[Toss AsyncAPI](./toss_asyncapi.json) |
| **DB증권** | **앱(계좌)당 2세션**, **IP당 포트별 40세션** | **세션당 50종목** (2세션 합산 100종목) | - 연결 빈도: **6 TPM** (분당 6회)<br>- Connect 후 **10초 이내 미송신 시 해제** | `tr_type` 기반 등록/해제 (FAQ 기준) | [DB증권 구조 문서 §1.5.2](./dbsec-openapi-structure-and-functional-spec-ko.md) |

---

### 2. 변동성완화장치(VI) · 장 운영 정보 TR 최신 명세

#### A. KIS (한국투자증권) — [`kis_api_collection-20261201.xlsx`](./attachments/kis/kis_api_collection-20261201.xlsx) 및 [FAQ `e0e17f8c`](./attachments/kis/faq-e0e17f8c-a2c8-4937-9a1a-ffbae328991c-20261201.json)

> 참고: KIS FAQ(`e0e17f8c`, 2026-06-15)에 따르면 **시장 전체 서킷브레이커(CB) 발동 여부를 직접 확인하는 전용 API는 미제공**이며, 대안으로 REST `FHPST01390000` 또는 현재가 `iscd_stat_cls_code`를 안내한다.

| 구분 | TR ID | 통신/URL | 입력 키 (`tr_key`/Query) | 핵심 출력 필드 및 코드값 |
|---|---|---|---|---|
| **REST VI 현황** (`변동성완화장치(VI) 현황`) | `FHPST01390000` (모의 미지원) | `GET /uapi/domestic-stock/v1/quotations/inquire-vi-status` | `FID_DIV_CLS_CODE`(0전체/1상승/2하락), `FID_COND_SCR_DIV_CODE`(`20139`), `FID_MRKT_CLS_CODE`(0전체/K거래소/Q코스닥), `FID_INPUT_ISCD`, `FID_RANK_SORT_CLS_CODE`(0전체/1정적/2동적/3정적&동적), `FID_INPUT_DATE_1`(YYYYMMDD) | 최근 30건 조회. `vi_cls_code`(`Y`:발동/`N`:해제), `cntg_vi_hour`, `vi_cncl_hour`, `vi_kind_code`(`1`:정적/`2`:동적/`3`:정적&동적), `vi_prc`, `vi_stnd_prc`, `vi_dprt`, `vi_dmc_stnd_prc`, `vi_dmc_dprt`, `vi_count` |
| **WS VI (KRX)** (`국내주식 VI변동성완화장치`) | `H0STVIC0` | `WS /tryitout/H0STVIC0` | `tr_type`(`"1"`/`"2"`), `tr_key`: 시트 표상 설명란 `"영업일자 (20240419)"`·예시 `"005930"` 혼재(종목별 구독 시 종목코드; `ls-market-feed/kis_entry_gate.go` 참조) | 15필드(`^` 구분): `BSOP_DATE`, `MKSC_SHRN_ISCD`, `HTS_KOR_ISNM`, `MRKT_DIV_CLS_CODE`, `VI_CLS_CODE`, `VI_CNCL_HOUR`, `CNTG_VI_HOUR`, `VI_KIND_CODE`, `VI_PRC`, `VI_STND_PRC`, `VI_DPRT`, `VI_DMC_STND_PRC`, `VI_DMC_DPRT`, `VI_COUNT`, `ETP_YN` |
| **WS VI (NXT)** (`VI변동성완화 (NXT)`) | `H0NXVIC0` | `WS /tryitout/H0NXVIC0` | `tr_key`: 종목코드 | `H0STVIC0`와 동일 구조 15필드 |
| **WS VI (통합)** (`VI변동성완화 (통합)`) | `H0UNVIC0` | `WS /tryitout/H0UNVIC0` | `tr_key`: 종목코드 | 16필드(`H0STVIC0` 15필드 + `EXCH_CLS_CODE`(`1`:KRX, `2`:NXT) 포함, `ETP_YN` 전 위치) |
| **WS 장운영정보 (KRX/NXT/통합)** | `H0STMKO0` / `H0NXMKO0` / `H0UNMKO0` (모의 미지원) | `WS /tryitout/H0STMKO0` 등 | `tr_key`: 종목코드 (`H0STMKO0` 개요: 연결 종목의 VI 발동·해제 시 데이터 수신) | `MKSC_SHRN_ISCD`(KRX/NXT에만 명시, 통합 시트 생략 주의), `TRHT_YN`, `TR_SUSP_REAS_CNTT`, `MKOP_CLS_CODE`(`110`/`112`/`121`/`129`/`130` 등), `ANTC_MKOP_CLS_CODE`, `MRKT_TRTM_CLS_CODE`(1~6), `DIVI_APP_CLS_CODE`, `ISCD_STAT_CLS_CODE`(`51`관리/`52`투자위험/`53`투자경고/`54`투자주의/`58`거래정지/`59`단기과열), `VI_CLS_CODE`, `OVTM_VI_CLS_CODE`, `EXCH_CLS_CODE` |
| **WS 실시간체결가 내 장/VI 필드** | `H0STCNT0` / `H0NXCNT0` / `H0UNCNT0` | `WS /tryitout/H0*CNT0` | `tr_key`: 종목코드 | `NEW_MKOP_CLS_CODE`(2자리), `TRHT_YN`(`Y`/`N`), `HOUR_CLS_CODE`(`0`장중/`A`장후예상/`B`장전예상/`C`9시이후예상·VI발동/`D`시간외단일가예상), `MRKT_TRTM_CLS_CODE`, `VI_STND_PRC`, `MARKET_CLS_CODE`(`1`:프리/`2`:정규/`3`:애프터/`5`:종가) |
| **REST 국내휴장일조회** | `CTCA0903R` | `GET /uapi/domestic-stock/v1/quotations/chk-holiday` | `BASS_DT`(YYYYMMDD) | `opnd_yn`(개장일 여부). 원장 연동 부하로 가급적 1일 1회 호출 권고 |

#### B. LS증권 — [`ls_tr_guides.json`](https://openapi.ls-sec.co.kr/api/apis/public/tr-guides.json) (`version 20261109012812600`)

| 구분 | TR 코드 | 통신/URL | 입력 (`tr_key`/InBlock) | 핵심 출력 필드 및 코드값 |
|---|---|---|---|---|
| **WS VI (KRX)** (`VI발동해제`) | `VI_` | `WS /websocket` | `tr_type="3"`, `tr_key`: 단축코드 6자리 (`required: false`) | `vi_gubun`(`0`:해제, `1`:정적발동, `2`:동적발동, `3`:정적&동적), `svi_recprice`, `dvi_recprice`, `vi_trgprice`, `shcode`, `ref_shcode`, `time`, `exchname` |
| **WS VI (NXT)** (`(NXT)VI 발동 해제`) | `NVI` | `WS /websocket` | `tr_type="3"`, `tr_key`: `'N' + 단축코드 6자리 + 공백 3자리` (10자) | `vi_gubun`(`0`/`1`/`2`/`3`), `svi_recprice`, `dvi_recprice`, `vi_trgprice`, `shcode`(9), `ref_shcode`, `time`, `exchname`, `ex_shcode`(10) |
| **WS VI (통합)** (`(통합)VI발동해제`) | `UVI` | `WS /websocket` | `tr_type="3"`, `tr_key`: `'U' + 단축코드 6자리 + 공백 3자리` (10자) | KRX(`krx_vi_gubun`, `krx_svi_recprice`, `krx_dvi_recprice`, `krx_vi_trgprice`, `krx_time`) + NXT(`nxt_vi_gubun`, `nxt_svi_recprice`, `nxt_dvi_recprice`, `nxt_vi_trgprice`, `nxt_time`) + `shcode`, `ref_shcode`, `exchname`, `ex_shcode` |
| **WS 장운영정보** (`장운영정보`) | `JIF` | `WS /websocket` | `tr_type="3"`, `tr_key`: 6/8자리(`required: false`) | `jangubun` (`1`:코스피, `2`:코스닥, `3`:KRX, `5`:선물/옵션, `6`:NXT전용, `8`:KRX야간파생, `9`:미국 등), `jstatus` (`00`초기화, `11`장전동시, `12`시가단일가, `21`장시작, `31`장후동시, `41`장마감, `51`시간외종가, `55`/`57`프리마켓개시/마감, `56`/`58`애프터마켓개시/마감, 코스피·코스닥 `61`~`71` 서킷브레이커 1~3단계·사이드카 매도/매수 발동·해제 등) |
| **REST 시장조치** (`투자경고/매매정지/정리매매조회`) | `t1405` (1 TPS) | `POST /stock/market-data` | `gubun`(`0`전체/`1`코스피/`2`코스닥), `jongchk`(`1`투자경고/`2`매매정지/`3`정리매매/`4`투자주의/`5`투자위험/`6`위험예고/`7`단기과열/`8`이상급등/`9`상장주식수부족) | `shcode`, `hname`, `price`, `sign`, `change`, `diff`, `vol`, `date`, `edate`, `reason` 등 |
| **REST 서버시간** (`서버시간조회`) | `t0167` (10 TPS) | `POST /etc/time-search` | `t0167InBlock.id` | `dt`(YYYYMMDD), `time`(HHMMSSssssss) |

#### C. Kiwoom (키움증권) — [`getApiInfoListAjax-20261111.json`](./attachments/kiwoom/getApiInfoListAjax-20261111.json)

| 구분 | API ID | 통신/URL | 입력 파라미터 | 핵심 출력 필드 및 코드값 |
|---|---|---|---|---|
| **REST VI** (`변동성완화장치발동종목요청`) | `ka10054` | `POST /api/dostk/stkinfo` | `mrkt_tp`(`000`전체/`001`코스피/`101`코스닥), `bf_mkrt_tp`(`0`전체), `stk_cd`(공백 시 전체), `motn_tp`(`0`전체/`1`정적/`2`동적/`3`동적+정적), `skip_stk`(9자리 필터), `motn_drc`(`0`전체/`1`상승/`2`하락), `stex_tp`(`1`KRX/`2`NXT/`3`통합) | `motn_stk[]`: `stk_cd`, `stk_nm`, `acc_trde_qty`, `motn_pric`, `dynm_dispty_rt`, `trde_cntr_proc_time`, `virelis_time`, `viaplc_tp`(정적/동적), `dynm_stdpc`, `static_stdpc`, `static_dispty_rt`, `vimotn_cnt`, `stex_tp`(KRX/NXT) |
| **WS VI** (`VI발동/해제`) | `1h` | `WS /api/dostk/websocket` | `item: [""]` (전체 종목 수신) | `9001`(종목코드), `302`(종목명), `9068`(`1`:정적/`2`:동적/`3`:동적+정적/`4`:VI연장), `9008`(`001`KOSPI/`101`KOSDAQ), `9075`(`1`장중), `1221`(발동가), `1223`(발동시각), `1224`(해제시각), `1225`(적용구분), `1236`/`1237`(정적/동적 기준가), `1238`/`1239`(정적/동적 괴리율), `1489`(등락율), `1490`(발동횟수), `9069`(`1`상승/`2`하락) |
| **WS 장운영** (`장시작시간`) | `0s` | `WS /api/dostk/websocket` | `item: [""]` | `215`(장운영구분: `0`장전알림/`2`마감전/`3`장시작/`4`장마감/`8`정규장마감/`9`전체장마감/`a`/`b`시간외종가/`g`/`h`KRX애프터마켓 시작·종료/`P`~`V`NXT 프리·메인·애프터/`G`코스피 매도 사이드카/`H`코스피 매수 사이드카/`I`코스닥 매도 사이드카/`J`코스닥 매수 사이드카), `20`(체결시간), `214`(잔여시간) |

#### D. Toss · DB증권

- **Toss:** 전용 실시간 VI/장운영 웹소켓 채널 없음. 장 운영 캘린더는 REST `GET /api/v1/market-calendar/{country}`(`KR` preMarket·regularMarket·afterMarket 및 단일가 경계, `US` dayMarket·preMarket·regularMarket·afterMarket)로 조회하고, 종목 투자주의/경고/거래정지는 `GET /api/v1/stocks/warnings` 또는 `StockWarning` 스키마로 조회한다.
- **DB증권:** 공개 API 183개(`apis-public-20261111.json`, 12-01 무변경) 기준 전용 VI·장운영 웹소켓 TR은 목록에 확인되지 않는다(주식 실시간 체결/호가 등 53개 WS 중심).

---

## 공지 전수 대조표 (2026-11-11 이후)

| 증권사 | 전체 건수 | 11/11 이후 신규 | 본문 확보 | 미확보 | 신규 공지 요지 |
|---|---|---|---|---|---|
| **KIS** | 100건(페이지) | **3건** | **3건 (100%)** | 0건 | 11/27 해선옵 시세서버 증설(`f6182b23`), **11/24 Hashkey 사용 중단 요청(`8e37b6d6`, P0)**, 11/23 VIX선물 유료화(`01bdffcc`) |
| **Kiwoom** | 60건 | **1건** (+과거 59호 전문 보충) | **1건 (100%)** | 0건 (단 `getApiInfoListAjax` EverSafe 차단) | **11/27 공지 69호 소수점 10종·예약주문 9종 TR 신설**, 09/09 공지 59호(KRX 애프터마켓) 전문 추가 확보 |
| **LS증권** | 58건 | **1건** | **1건 (100%)** | 0건 (약관 첨부 PDF 미별도저장) | **11/27 공지 68호 API 서비스 이용약관 통합 및 개정(12/28 시행)** |
| **DB증권** | 67건 | **1건** | **1건 (100%)** | 0건 | **11/27 공지 67호 12/05(토) `임의기간수익률집계 API` 점검 중단** |
| **Toss** | 별도 게시판 없음 | OpenAPI `v1.2.31` / `overview` / `faq` 갱신 | **100%** | 0건 | `DAY` 만료 상세화, 409 예시 보강, `422 investor-exchange-not-integrated` FAQ 신설 |

---

## 우리 코드 영향 후보 경로 (grep 기반, 수정하지 않음)

| 구분 | 후보 파일 경로 (라인) | 점검 포인트 |
|---|---|---|
| **KIS Hashkey 중단 (P0)** | `apps/open-trading-api/core-engine-rust/src/kis_rest.rs:121,215,216,220,232,233,293,294,350~381`<br>`apps/open-trading-api/core-engine-rust/src/watch_bot/gateway.rs:2563,2875,2913`<br>`apps/open-trading-api/core-engine-rust/src/n18_order_guard.rs:3`<br>`apps/open-trading-api/core-engine-rust/src/observability.rs:234`<br>테스트: `n18_kis_transport_tests.rs`, `order_api_tests.rs`, `order_input_roundtrip_tests.rs`, `order_reservation_tests.rs`, `restore_r6_kis_session_end_tests.rs` | 주문/정정취소 전 `/uapi/hashkey` 호출 제거 및 hashkey 실패/타임아웃으로 인한 주문 장애 가능성 해소 검토 |
| **KIS WS `tr_type="2"`** | `apps/open-trading-api/core-engine-rust/src/kis_ws.rs:17,22,165`<br>`apps/open-trading-api/ls-market-feed/kis_ws.go:406-412` | 이미 해제 시 `"2"` 전송 구현 완료(이상 없음 확인) |
| **KIS `HDFSASP0`·해선옵·시가총액·채권** | `apps/open-trading-api/core-engine-rust/src/ws.rs:1344` (`HDFSASP0`)<br>`apps/open-trading-api/api-gateway-go/handlers/generated_overseas_stock_quote.go:28,184`<br>`apps/open-trading-api/api-gateway-go/handlers/generated_overseas_futureoption_account.go:11~136`<br>`apps/open-trading-api/api-gateway-go/handlers/generated_domestic_bond_quote.go:76` | `HDFSASP0` 아시아 10호가 컬럼 정합성, `해외주식 시가총액순위` `CURR_GB` 필수 전달, 해선옵 `cano`/`acnt_prdt_cd` 삭제, 채권 직원필드 삭제 영향 확인 |
| **KIS·LS VI / 장운영** | `apps/open-trading-api/ls-market-feed/kis_entry_gate.go:5~45`<br>`apps/open-trading-api/ls-market-feed/realtime_extras_test.go:13~81`<br>`apps/open-trading-api/core-engine-rust/src/ws_generated.rs:1960~2951` | KIS `H0STVIC0`/`H0NXVIC0`/`H0UNVIC0`, LS `JIF`/`VI_`/`NVI`/`UVI` 소비자 확인 |
| **Toss 클라이언트** | `apps/open-trading-api/api-gateway-go/toss/` (및 `handlers/portfolio_source.go`) | `409 already-processing`, `409 opposite-pending-order-exists`, `422 investor-exchange-not-integrated`, `DAY` 만료 규칙 반영 여부 확인 |
