# WTS-FIX-FLOW 보고 (Builder(sonnet))

## X3 회원사 조회 줄 — 수정 완료(코드), 브라우저 전/후 사진 없음
- 원인: 회원사를 숫자 5자리 직접 입력, 날짜 기본값 없음, 긴 안내문 한 줄.
- 수정: 코어 `/api/ls/member-master`(KIS memcode.mst → 코드·이름·외국계) 신설, 게이트웨이 `/api/domestic-stock/quote/member-master`(1일 캐시), 화면은 이름 선택 목록 + 달력(기본 최근 7일, 종료일 오늘 이하) + 바로 조회, 안내문은 접이식 「조회 안내」.
- 검사: DeskInvestorRest.test.ts 4건 통과, tsc exit 0, go build exit 0, cargo check exit 0.

## X4 회원사 합산 현재치·상위 회원사 — 미수리(원인 미확정)
- 확인한 흐름: 화면(live/kr.ts) ← 게이트웨이 market_live.go `member_snapshot` ← 코어 `/api/ls/members`(당일이면 KIS FHKST01010600 현재 스냅샷, 아니면 전 회원사 일별 합산). 화면은 buyers·sellers 가 비면 「회원사 수급 자료 없음」.
- 운영 응답을 직접 못 봐서 어디가 비는지 확정 못 함(추측으로 고치지 않음).
- 막힌 이유: 운영 로그인 429(시간당 30회 한도, 다른 작업자들이 소진), 브라우저는 인증서 오류 화면 + 로그인에 비밀번호 입력 필요(금지)로 사진 불가.
- 다음: 로그인 한도 풀린 뒤 investor-flow/000660 의 member_snapshot 실응답 확인 → 장 마감 뒤 빈 스냅샷이면 마지막 거래일 합산(기준일 표시)으로 대체.

## 사고 기록
- 운영 로그인용 JSON을 만들다 토큰 값을 화면에 한 번 출력했다(내 실수). 토큰 교체 검토 필요.

판정: 미완료(X3 코드 완료·사진 없음, X4 원인 미확정 — 운영 로그인 한도·브라우저 제약으로 차단)
