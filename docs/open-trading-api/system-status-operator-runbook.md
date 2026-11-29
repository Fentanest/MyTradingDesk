# 시스템 현황 운영자 runbook

이 문서는 WTS 웹 로그인 준비·분실 복구와 `/trading/system/status`·`/api/system/ops/*` 운영 계약을 설명한다. 웹 입구는 시스템 현황 읽기를 포함해 운영자 세션을 요구한다. 자격증명 수동 검증과 공식 장 달력 수동 수집의 challenge·실행 확인은 로그인 뒤에도 유지한다. 캔들 백필 제어(옛 E-CTL)는 캔들 저장소 분리 뒤 WTS 화면·Gateway에 없다(허용 operation class: `operator_security.go` `validOperatorOperationClass`). cookie 없는 내부 Bearer/HMAC 호출은 기존 경계를 유지하며 웹 인증 우회 접속 용도가 아니다.

수동 `ls-socket-probe`·`ls-investor-trkey-verify`는 예약 계약 연결(N28) 전까지 소켓 토큰을 받을 수 없으며(「예약 계약 미지원 호출자」), 대체 확인은 시스템 현황의 기존 수신·예약 사실과 이미 보존된 `md:feed:status.subscription_facts`·수신기 기록의 읽기만 사용한다(예약은 수신 연속·coverage 증거가 아님).

## Docker 첫 기동 전 — 운영자 비밀·공개 주소·프록시

Docker Engine·Compose 플러그인과 Python 3를 준비한 뒤 **컨테이너를 시작하기 전에** 아래를 수행한다. 운영 `.env` 변경·비밀 파일 준비·프록시 연결·기동은 [공개 배포 안내](../public-deploy.md#웹-입구와-첫-로그인)의 절차에 따라 운영자가 직접 판단해 한다. 이 문서는 운영 설정 완료 증거가 아니다.

1. **비밀 파일 준비.** 프로젝트 루트에서 아래 helper를 실행한다. CSPRNG 32바이트를 64자리 소문자 hex로 생성하며 stdout·stderr·argv에 비밀을 넣지 않는다. 별도 비밀번호 인자나 원격 초기 설정 API는 없다.

   ```bash
   python3 scripts/setup-web-operator.py
   ```

   기본 호스트 파일은 `data/secrets/api-gateway/operator-token`, 컨테이너에서는 `OPERATOR_TOKEN_FILE=/run/secrets/api-gateway/operator-token`이다. 다른 합성/로컬 경로를 준비할 때만 `--file <파일 경로>`를 쓴다. 파일은 `0600`, 그 부모 디렉터리는 `0700`이며 새 파일 소유자는 실행자다. 기존 파일은 내용을 읽거나 덮어쓰지 않고 거부한다. 기존 비밀을 유지한다면 재생성 대신 소유자가 해당 파일만 `chmod 0600`, 부모만 `chmod 0700`으로 보정한다. 디렉터리 전체에 재귀 권한 변경을 하지 않는다.

   `scripts/init-dev-env.sh`와 `scripts/provision-runtime-secrets.sh`는 종전 operator 파일을 `0640`으로 보정하므로, 다른 런타임 비밀 준비가 필요하면 **먼저** 실행한다. 그 도구가 이미 만든 비밀을 유지할 때도 위 두 권한을 마지막에 보정한다. 기존 파일의 회전이 필요한 경우에만 아래 `--reset`을 선택한다. AUTH helper는 broker 키·portfolio HMAC 키·원장을 생성하거나 바꾸지 않는다.

2. **컨테이너 읽기·mount 확인.** Compose는 `./data/secrets/api-gateway:/run/secrets/api-gateway:ro`로 **디렉터리를 읽기 전용 마운트**한다. 비밀을 이미지에 넣지 않는다. 현재 `api-gateway` Dockerfile·entrypoint와 Compose에는 비루트 USER 전환이 없어 기본 UID 0이 이 파일을 읽을 수 있다. 사용자 namespace/rootless Docker 또는 별도 `user:` override를 쓰면 실제 매핑된 컨테이너 UID가 파일을 읽고 부모를 통과할 수 있도록 **이 파일과 부모의 소유권만** 맞춘다. `0600`/`0700`을 유지하며 다른 사용자에게 읽기 권한을 열지 않는다. 출고 시 실제 이미지·mount·UID의 값 없는 읽기 확인을 남긴다.

3. **브라우저 Origin 설정.** 운영자가 승인된 운영 `.env`에 비밀이 아닌 `WTS_PUBLIC_ORIGIN`을 추가한다. 예: `WTS_PUBLIC_ORIGIN=https://wts.example`. 브라우저가 직렬화하는 HTTPS Origin과 바이트 단위로 같아야 한다. scheme·호스트는 소문자, 기본 포트 `:443` 생략, 경로·끝 `/`·query·fragment·사용자 정보 없음이다. 비기본 포트는 `https://wts.example:9443`처럼 표시한다. 국제 도메인은 브라우저의 ASCII punycode 표기를 쓴다. `https://WTS.example`, `https://wts.example:443`, `https://wts.example/`는 설정 오류다. 값이 비었거나 형식이 틀리거나 비밀을 읽지 못하면 `/auth/status`는 `configured:false`, 웹 데이터는 닫히고 로그인 화면은 **「설정 필요」**를 안내한다. `/health/live` 성공은 로그인 준비 완료 증거가 아니다. 설정은 시작 시 읽으므로 변경 뒤 승인된 재생성이 필요하다.

4. **외부 HTTPS 프록시 연결.** TLS 인증서는 Nginx Proxy Manager(NPM) 등의 **외부 리버스 프록시**에만 준비한다. WTS nginx 자체 TLS·인증서 마운트·8443 리스너는 없다. 프록시는 브라우저 HTTPS를 종료하고 WTS `web-gateway:8080`에 **HTTP**로 전달한다. 데스크톱과 모바일 모두 이름이 일치하고 유효한 체인으로 신뢰되는 인증서를 사용한다. 사설 CA라면 각 기기에 그 CA의 신뢰를 설치한 뒤 확인하며 인증서 경고 무시로 인수하지 않는다. DNS·인증서 발급/갱신·CA 설치는 외부 프록시 운영자의 준비 사항이고 helper는 이를 자동 설정하거나 검증하지 않는다. 프록시 인증서가 없거나 신뢰되지 않으면 WTS 로그인 안내까지 접속할 수 없으므로 기동 전 로컬에서 준비한다.

   - 호스트에서 실행하는 프록시는 기본 `127.0.0.1:${WEB_GATEWAY_PORT:-8080}`에 연결한다. 이 loopback 바인드를 LAN에 공개하지 않는다.
   - **같은 호스트 Docker의 NPM에서 `127.0.0.1:8080`은 NPM 자신의 loopback**이다. NPM을 WTS Compose의 실제 default 네트워크에 추가로 연결하고 대상 scheme `http`, host `web-gateway`, port `8080`으로 지정하거나, NPM을 host 네트워크로 실행해 호스트 loopback을 사용한다. Docker 네트워크 이름은 현재 Compose 프로젝트의 실제 이름을 확인해 쓰며 bridge 이름 `mtd-wts-ls`를 Docker 네트워크 이름으로 가정하지 않는다. 다른 호스트의 프록시는 이 loopback에 직접 닿지 않는다. 현재 네트워크 경계에 맞는 연결 방식을 출고 전에 승인받는다.
   - NPM의 **Websockets Support**를 켠다. 다른 nginx 프록시에서는 `proxy_http_version 1.1`, `Upgrade`·`Connection` 업그레이드 전달을 설정하고, SSE는 응답 buffering을 끄고 WS/SSE 연결을 수용하는 timeout을 둔다. 원래 `Host`·`Origin`·Cookie를 유지하며 `/auth/*`를 포함한 요청을 WTS로 전달한다. WTS는 `X-Forwarded-*`를 인증·Origin 판단에 신뢰하지 않고 설정된 공개 Origin만 비교한다. 프록시에 비밀 제출·쿠키/헤더/body 로깅이나 인증 POST 자동 재시도를 붙이지 않는다.

5. **첫 로그인.** 외부 HTTPS 주소의 `/login`에서 운영자가 자신의 보호된 파일/비밀 관리 도구로 확인한 값을 한 번 입력한다. 터미널 `cat`, 명령 인자, URL, 스크린샷, 로그, HTTP 헤더로 비밀을 옮기지 않는다. `__Host-wts-session` 쿠키는 `Secure; HttpOnly; SameSite=Strict; Path=/`이고 같은 브라우저의 새로고침·탭에서 사용한다. 다른 기기/브라우저는 각각 최초 로그인한다. 세션은 **마지막 인증 사용부터 24시간, 발급(로그인) 후 최대 30일** 유지되며(두 시각 중 이른 시각에 만료), 인증 요청과 열린 WS/SSE가 사용으로 간주된다. 쿠키는 5분 이상 간격으로 갱신한다. 상태 확인만으로 미사용 세션이 연장되지는 않는다. 동시 최대 16개이며 새 로그인 때 가장 오래 쓰지 않은 세션을 종료한다(그 세션의 열린 WS/SSE도 종료). HTTP 직접 접속은 출고 경로가 아니며 Secure 쿠키를 끄는 우회 설정은 없다.

## 로그아웃·분실 복구·비밀 회전

| 동작 | 종료 대상 | 비밀 파일 | 후속 |
| --- | --- | --- | --- |
| 로그아웃 (`POST /auth/logout`) | 현재 브라우저 세션 | 유지 | 다음 접근에 로그인 |
| 전체 로그아웃 (`POST /auth/logout-all`) | 현재 세션을 포함한 모든 브라우저 세션 | 유지 | 같은 비밀로 다시 로그인 가능 |
| 비밀 재설정 + api-gateway 재기동 | 재기동 시 메모리 세션 전체 | 새 비밀로 원자 교체 | 새 비밀로 각 기기 재로그인 |

로그아웃·전체 로그아웃은 유효 세션과 CSRF 검증이 필요하다. 두 동작은 비밀 회전이 아니므로 유출된 비밀의 로그인까지 막지 못한다. 재기동 자체도 모든 세션을 종료한다. AUTH-02와 함께 출고하면 종료/만료 시 열린 WS/SSE도 닫는다.

분실 시 호스트 접근 권한을 가진 운영자가 사용자 승인을 받은 뒤 프로젝트 루트에서 실행한다.

```bash
python3 scripts/setup-web-operator.py --reset
```

`--reset`은 기존 **일반 파일**이 있어야 하며 symlink를 거부한다. 새 비밀을 `0600` 임시 파일에 기록·동기화한 뒤 원자 교체하고 기존 파일 소유권을 유지한다. 생성은 배타 발행하며 같은 helper의 생성/재설정은 디렉터리 잠금으로 직렬화한다. 쓰기·발행 전 실패는 기존 비밀을 유지하고 임시 파일을 정리한다. 발행 후 동기화 실패라면 교체가 이미 됐을 수 있으므로 오류 뒤 `--reset`을 자동 반복하지 말고 로컬 파일 상태와 실패 단계를 확인한다.

다음으로 [공개 배포 안내](../public-deploy.md#웹-입구와-첫-로그인)의 절차로 `api-gateway`를 재기동한다. **파일만 교체한 동안에는 실행 중 Gateway가 옛 비밀과 옛 세션을 보유한다.** 비밀만 바꾼 복구라면 승인된 같은 이미지/Compose 입력의 `docker compose restart api-gateway`를 사용한다. `WTS_PUBLIC_ORIGIN`도 바꿨다면 restart는 환경변수를 갱신하지 않으므로 출고 절차로 재생성한다. 새 프로세스에서 모든 옛 세션이 무효인지와 새 비밀의 HTTPS 로그인을 확인한다. 이 복구는 broker 키·계좌 설정·원장을 건드리지 않는다. 실패 시 웹 입구를 닫고 인증을 끄지 않는다.

## 운영 보조 스크립트의 로그인 세션

`scripts/desk-realtime-measure.mjs`의 기본 `http://127.0.0.1:8080/trading/markets` 무인증 접속은 인증 출고 뒤 유효한 측정 절차가 아니다. 이 스크립트는 새 일회용 브라우저 page를 만들며 로그인 쿠키를 불러오는 옵션이 없다. 일반 브라우저에서 먼저 로그인해도 이 page에는 세션이 공유되지 않는다. `--url`만 공개 HTTPS 주소로 바꿔도 로그인되지 않는다.

실측에는 공개 HTTPS Origin에 맞는 **유효한 로그인 쿠키를 해당 Playwright context와 별도 fallback 확인 page 양쪽에 공급**해야 한다. 현재 버전으로 인증 후 측정 합격을 보고하지 않는다. 해당 세션 지원을 갖춘 승인된 도구가 준비될 때까지 이 스크립트의 실측은 보류한다. 쿠키/비밀을 argv·환경변수·출력·HTTP 사용자 식별 헤더로 넘기거나, 2997 직결·인증 해제로 측정을 우회하지 않는다. 장외 `not-measurable`도 인증 인수 증거가 아니다.

— Codx

## 2026-09-28 봉 batch 요청 캡처 (총괄 검토 대상)

N14-R1b 캡처는 기본 OFF다. 승인된 거래일 관측 창에서만 `.env`의
`MARKET_CANDLE_CAPTURE_ENABLED=true`를 적용해 Gateway를 재시작한다. 별도의
`MARKET_CANDLE_BATCH_POLICY_JSON` 활성화나 실주문은 이 절차에 포함되지 않는다.
운영 변경 실행은 총괄의 배포 절차와 승인 범위에 따른다.

**선행 확인:** 현재 Rust `series_fetch.rs`는 batch 정책이 미설정이면 HTTP 요청 전에
종료한다. 따라서 캡처 스위치만으로 워치봇 batch 기록이 생긴다고 가정할 수 없다.
총괄은 관측 창에서 실제 batch 요청이 발생하는 승인된 경로를 먼저 확인한다.
그 경로가 없거나 유효한 batch 기록이 20건 미만이면 아래 게이트는
`unavailable`로 남기고 활성화 합격으로 판정하지 않는다. GET 기록을 batch
운영 재생본으로 바꿔 합격 처리하지 않는다.

- 대상은 `GET /api/markets/realtime/candles`와 `POST /api/markets/realtime/candles/batch`다. 요청 시각, 코드, 세션·venue·범위, 프로세스별 임의 salt로 해시한 `X-User-Id`(없으면 peer IP·User-Agent 조합), 상태, 응답 바이트, 지연만 남긴다. header·토큰·계좌·원문 body는 남기지 않는다. 해시는 Gateway 재시작을 건너 연결할 수 없다.
- 파일은 별도 진단 마운트 `DIAGNOSTICS_DATA_DIR/candle-request-capture/requests.jsonl`이다. Gateway 내부 경로는 `/app/data/diagnostics/candle-request-capture`이고 모드는 디렉터리 `0700`, 파일 `0600`이다. 파일당 5 MiB, 회전본 3개를 포함해 약 20 MiB로 제한한다. 기록 실패는 응답을 바꾸지 않는다.
- 9/28 캡처 창 종료 뒤 `MARKET_CANDLE_CAPTURE_ENABLED=false`로 되돌리고 Gateway를 승인된 절차로 재시작한다. 파일의 행 수·batch 20건 이상·시작/끝 시각·파일 SHA-256을 비식별 보고에 남긴다. 원본 JSONL은 별도 진단 디렉터리에서 제한된 담당자만 취급하며 저장소에 넣지 않는다. 회전됐다면 아래 명령의 입력은 파일 대신 해당 디렉터리로 주며 `.3 → .2 → .1 → 현재 파일` 순서로 읽는다.
- 격리 게이트에서만 `REDIS_TEST_URL=redis://127.0.0.1:6416/14`를 사용한다. `scripts/n14-r13-batch-measure.py --workload-replay <requests.jsonl> ...`로 계측 JSON을 만든 뒤 `scripts/n14-r13-batch-gate.py --workload-replay <requests.jsonl> --measurements <계측.json> --redis-url redis://127.0.0.1:6416/14 --output <판정.json>`을 실행한다. 두 명령은 같은 원본 파일 SHA-256을 확인한다. 운영 Redis 6379는 사용하지 않는다.
- 게이트는 50/100/200 × cold/warm × 1/2잡 12셀, 각 20표본과 기존 하한을 유지한다. 코드 수는 실제 요청의 순서와 범위를 바탕으로 각 셀 크기에 맞춰 확장하거나 자르므로 `scaled_symbols`를 결과에서 확인한다. 격리 Redis 응답 봉은 fixture다. 요청 모양의 재생이며 운영 응답 데이터·실제 피드 reserve·Rust 평가기 비용까지 관측했다고 판정하지 않는다. 0건·20건 미만·형식 오류·계측 해시 불일치는 `unavailable`이다. Astra가 최종 판정한다.

## 내부 운영자 토큰 경계

로그인 비밀은 기존 startup-loaded `OPERATOR_TOKEN_FILE`을 재사용한다. 파일 부재에도 API Gateway의 기동·내부 readiness와 웹 로그인 준비 여부는 별개다. 비밀/Origin 미설정이면 웹 데이터 전체가 닫힌다. 브라우저의 보호 실행은 로그인 쿠키를 사용하고 화면별 bearer 재입력을 요구하지 않는다(AUTH-04와 함께 출고). cookie 없는 내부 Bearer/HMAC 계약과 아래 challenge·rate·감사 원장은 유지한다.

## 보호 실행 순서

보호 실행(자격증명 수동 검증·공식 장 달력 수집 등)은 아래 challenge·mutation 계약을 따른다.
화면 카피는 이 계약의 목적을 풀어 쓴 것이며 기능과 operation class는 바꾸지 않는다.

1. 작업 종류, 정확히 하나의 scope(`all`, `asset`, `symbol`, `request_id`), 멱등키를 정한다.
2. `POST /api/system/ops/challenges`로 challenge를 발급한다. challenge는 고정 principal `operator`와 operation class, scope, 멱등키에 결합되며 TTL은 60초이고 한 번만 쓸 수 있다.
3. 같은 결합값과 challenge ID로 mutation을 호출한다.
4. Gateway는 principal×operation class rate bucket을 검사하고, 실행 전에 intent를 `fsync`한다. intent 저장 실패 시 upstream을 호출하지 않고 `503`을 반환한다.
5. Gateway는 해당 작업의 내부 어댑터만 호출하고 결과도 `fsync`한다. 멱등 replay는 upstream을 다시 호출하지 않는다.

mutation 한도는 operation class별 분당 6회, 자격증명 수동 검증은 분당 10회다. 초과 응답은 HTTP `429`, `Retry-After` 헤더와 `retry_after` 본문 필드를 함께 준다.

감사 원장은 `data/api-gateway/audit/operator-ledger-YYYYMM.jsonl`이다. 파일은 `0640`, 디렉터리는 `0750`이며 symlink를 거부한다. 원장에는 정해진 10개 sanitized 필드만 있고 원문 scope 중 요청 ID는 digest 처리된다. URL, query, request body, raw error, bearer, `X-User-Id`는 기록하지 않는다.

## 자격증명 수동 검증

수동 검증은 각 transport 소유자가 정한 고정 읽기 전용 요청만 쓴다. 임의 URL·파라미터를 받을 수 없고 자동 주기 ping도 없다.

- 지원: KIS, LS, Toss, Finnhub, context OpenDART, TradingAgents OpenDART, Alpha Vantage, SEC client identity
- 제외: Kiwoom. `실계좌 안전 경계 — 수동 검증 제외`로 표시하며 툴팁도 같은 사유를
  설명한다. 버튼과 서버가 모두 거부한다.
- SEC는 API key가 아니라 `SEC_API_USER_AGENT` client identity 설정/관측으로 표시한다.

관측 원장은 소유자별로 `timestamp`, `owner`, `logical_credential`, `operation_class`, `success_failure_class` 다섯 필드만 저장한다. 상태 API는 여기서 마지막 성공/실패 시각을 파생하며 값 자체는 `••••` 이외에 반환하지 않는다.

## 읽기 상태

`GET /api/system/status`는 명시적 service API를 동시에 probe하고 5초 캐시한다. Docker socket은 사용하지 않으며 내부 URL과 원문 오류를 반환하지 않는다. `/health/ready`의 기존 하드 의존 5개 계약은 바뀌지 않는다.

시스템 현황은 현재 서비스 probe·데이터 원천 목록·관측 API 사용량을 표시한다. Alpha Vantage 잔여량은 공급자가 보장한 quota가 아닌 앱 관측값이고, 나머지 공급자는 `unsupported`로 남긴다. 분리된 NXT archiver·캔들 수집 원장·E6 inventory를 WTS 운영 인수 근거로 쓰지 않는다.

## 국장 일봉 확정 — WTS history_cache

국장 과거 봉은 게이트웨이→코어 `POST /api/history-cache`의 공급자 API 캐시다. 캔들 저장소의 일일 수집기·CSV 원장·백필/재시도 스위치를 WTS에서 실행하지 않는다. 이전 KR-1~KR-6 복구 절차의 `CANDLE_INDEX_CALENDAR_EVIDENCE_AT`, `CANDLE_UPDATE_CALENDAR_RETRY_*`, `CANDLE_UPDATE_CALENDAR_WAIT_CRITICAL_DAYS`, `CANDLE_UPDATE_WINDOW_DAYS_D`는 현재 WTS 런타임 설정이 아니다.

KRX 종목 D/W/M/Y는 가격 정규장·거래량 하루 전체이며 20:10(KST) 뒤 확정한다. `CANDLE_UPDATE_AT`·`CANDLE_UPDATE_AT_KRX`가 그보다 이르면 20:10으로 올려 쓰고 기동 때 경고한다. 국장 지수는 자체 정규장 종료+40분(평상일 16:10)으로 확정한다. 국장 공식 달력·선택 축을 확인할 수 없으면 캐시를 정상으로 승격하지 않는다. 옛 16:10 규칙으로 저장된 캐시와 출고 시 설정 확인은 [공개 배포 안내](../public-deploy.md)을 따른다.

## 해외 지수 관측 순번(.observation-epoch) 운영·복구

코어가 관측 순번을 예약하지 못하면 해당 데이터 루트에 대해 오류를 한 번 기록한다. 예약에 실패하는 동안 게이트웨이는 해당 응답을 새 관측 스냅숏으로 보존하지 않는다.

1. 코어를 중지한다.
2. `data_root/.observation-epoch`를 확인한다. 정상 파일은 양의 정수 한 줄이다.
3. 손상된 파일을 기존에 확인된 최대 epoch보다 큰 양의 정수 한 줄로 교체하고 권한을 `chmod 600`으로 설정한다. 코어는 재기동 시 파일의 값에 1을 더해 예약하므로 증가 가능한 값을 사용한다.
4. 코어를 재기동한다.

코어 `data_root` 교체 등으로 유효한 새 응답의 epoch가 작아지면 게이트웨이가 해당 키의 보존분을 버리고 새 응답으로 다시 시작하며 진단 로그를 남긴다. 같은 epoch 안에서 작아진 순번의 봉 값은 계속 기각한다.

서명: Codx
