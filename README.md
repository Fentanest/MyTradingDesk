# MyTradingDesk

`mytradingdesk`는 TradingAgents와 한국투자증권·LS증권 연동 런타임을 하나의 Docker Compose 스택으로 묶은 자산 분석·전략 설계·주문 실행 작업공간입니다.

- TradingAgents: LLM 기반 종목 분석, 보고서 조회와 DOCX 출력
- Go API Gateway와 Rust Core Engine: 시세·계좌·주문·전략 실행
- Context Service: KR/US 뉴스·커뮤니티·공시·재무 데이터 수집
- Workspace: 국내/해외 시세 보드, 전략 빌더, dry-run 워치봇과 별도 실주문 워치봇

> **누구를 위한 저장소인가**: 자기 증권사 API 키로 직접 실행하는 1인 관리자용 오픈소스 스택입니다. 서버 운영팀·다중 사용자를 전제하지 않으며, 시세·재무 등 외부 자료는 설치한 사람이 자기 키로 직접 내려받습니다. 실행 전 아래 [증권사 API 이용 주의](#증권사-api-이용-주의)를 반드시 읽으세요.

## 한눈에 보는 구성

서비스·이미지·볼륨의 정본은 [docker-compose.yml](docker-compose.yml), 소스 빌드 대상은 [scripts/source-build-images.tsv](scripts/source-build-images.tsv)입니다. 아래 내부 포트는 호스트 공개 포트가 아닙니다.

| 서비스 | 역할 | 접속 위치 / 포트 |
| --- | --- | --- |
| `web-gateway` | 브라우저 단일 입구 | 외부 HTTPS 프록시 → 호스트 루프백 `8080` → 내부 `8080` |
| `workspace-ui` | 시세·전략 빌더·dry-run 워치봇 | 게이트웨이 경유, 내부 `3000` |
| `watch-bot-live-ui` | 실주문 워치봇 UI | 게이트웨이 경유, 내부 `3000` |
| `tradingagents-web` | 분석·보고서 API 런타임 | 내부 `2999` |
| `tradingagents-cli` | 대화형 분석 CLI | profile `cli` |
| `context-service` | KR/US context bundle/panel | 내부 `8003` |
| `ls-coordinator` | LS REST·토큰 중앙 발신 | 호스트 루프백 `2996` → 내부 `2996` |
| `api-gateway` | 브로커·분석 API 프록시 | 호스트 루프백 `2997` → 내부 `2997` |
| `core-engine` | 실시간·주문·전략 런타임 | 호스트 루프백 `2998` → 내부 `2998` |
| `ls-market-feed` | 실시간 시세 피드 | 내부 건강 진단 `8010` |
| `redis` | 시세 캐시 | 호스트 루프백 `6379` → 내부 `6379` |
| `postgres` | context 저장소 | 호스트 루프백 `5432` → 내부 `5432` |

호스트 포트는 기본값입니다. `REDIS_PORT`·`POSTGRES_PORT`를 변경하면 접속 포트도 바뀝니다. 웹 입구(`web-gateway`)의 주소·포트는 `.env`가 아니라 `data/web-access/access.conf`(`ACCESS_MODE`·`PUBLIC_ORIGIN`)로 정하며 `python3 scripts/configure-web-access.py --apply`로 반영합니다([접속 안내](docs/wts-web-access.md)). UI에는 게이트웨이만 사용합니다.

## 빠른 시작

먼저 공개 Git 저장소를 클론합니다(`git clone <공개 저장소 주소> mytradingdesk && cd mytradingdesk`). 압축 파일로 풀면 안 됩니다 — 배포 스크립트가 Git HEAD 와 이미지 revision 을 대조합니다. 모든 명령은 **클론한 저장소 루트**에서 실행합니다. 일반 사용자는 초기화 후 `deploy-compose.sh` 하나로 로컬 이미지 빌드와 기동을 수행합니다.

### 1. 사전 요구사항

- Bash 4+와 Git 체크아웃(유효한 HEAD 필요), `git`, `jq`
- Docker Engine과 Compose v2 플러그인(`docker compose`), 실행자의 Docker 접근 권한. 스크립트가 사용하는 `config --format json`, `up --wait` 지원 필요
- Python 3.14와 venv/pip 지원: 초기화·키 파일 이관·검사 준비에 사용
- 기본 셸 도구(`cp`, `install`, `mktemp` 등). `deploy-compose.sh`의 선행 명령 검사는 `git docker jq`, 실제 배포 분기는 `python3`도 검사합니다.
- 이미지·패키지 다운로드 및 브로커 접속이 가능한 네트워크, 사용 가능한 KIS·LS 실전 Open API 키
- **TradingAgents 실행 UID/GID**: 초기화·배포 실행자와 TradingAgents 실행 UID/GID를 맞춥니다. owner 키 파일은 실행자 소유의 0600이므로 UID가 다르면 분석 키를 읽을 수 없습니다. 기본은 `1000:1000`입니다. 다른 계정이면 `id -u`·`id -g`의 결과를 `.env`의 `TRADINGAGENTS_UID`·`TRADINGAGENTS_GID`에 넣으세요. 웹에는 이 override가 전달되지만 CLI에는 전달되지 않으므로 아래 CLI 명령의 `-e`도 필요합니다.

호스트의 Node.js·Go·Rust는 Docker로 스택만 실행할 때 필요하지 않습니다. 로컬 검사에는 아래 검사 환경 절의 도구가 필요하며, KIS Python 샘플을 직접 실행할 때만 `uv`가 추가로 필요합니다.

증권사 직접 호출은 [허용 서비스](docs/project-contracts.md#증권사-api-직접-호출-허용-목록)에만 둡니다. 키 파일 소유 범위와 저장소 계약 시험이 이 경계를 검사하며, coordinator 준비 상태는 호스트 방화벽 상태 파일을 요구하지 않습니다. 예전 버전이 호스트 방화벽을 설치했던 호스트의 정리 순서는 [공개 배포 안내](docs/public-deploy.md)에 있습니다.

### 2. 환경 변수와 키 준비

최초 한 번만 복사하고 `.env`를 로컬 편집기로 채웁니다. 기존 `.env`가 있으면 복사를 건너뛰세요.

```bash
cp .env.example .env
chmod 600 .env
```

기본 스택에서 준비할 브로커 키:

| 입력 | 용도와 누락 영향 |
| --- | --- |
| `LS_PROD_APP`, `LS_PROD_SEC` | coordinator의 LS 실전 키 쌍. 없으면 coordinator가 ready가 되지 않아 배포가 대기하다 실패 |
| `KIS_PROD_APP`, `KIS_PROD_SEC` | gateway·core의 KIS 인증과 feed의 KIS 구독. 기본 KIS 연동에 필요하며, 다른 브로커 설정도 없는 gateway는 기동 오류 |
| `KIS_HTS_ID`, `KIS_PROD_ACCOUNT` | KIS 체결 통보·계좌/주문 기능용. 앱키만으로 계좌 기능까지 준비되지는 않음 |
| `KIS_PRODUCT_CODE` | 계좌 상품 코드. 기본 `01`이므로 해당 계좌가 다른 코드면 수정 |

위 표는 기본 KIS·LS 연동 기준입니다. gateway의 기동 검사는 브로커 설정 유무를 보며, 모든 계좌 입력이나 외부 API 키 유효성을 ready 검사로 검증하지는 않습니다. feed는 Redis·writer authority·실제 스트리밍 상태도 필요합니다. 브로커 모의계좌는 지원하지 않습니다.

선택 입력(빈 값이면 해당 기능을 사용할 수 없거나 데이터가 제한됩니다):

| 입력 | 사용하는 기능 |
| --- | --- |
| `OPENAI_API_KEY` | 복사된 `.env`의 OpenAI 분석용. 공급자 `openai`, quick 모델 `gpt-5.4-mini`, deep 모델 `gpt-5.4`, backend URL 기본값 `https://api.openai.com/v1`(별도 설정 불필요) |
| `DEEPSEEK_API_KEY` | DeepSeek을 선택했을 때 사용. 공급자 `deepseek`, quick 모델 `deepseek-chat`, deep 모델 `deepseek-reasoner`, backend URL `https://api.deepseek.com`을 함께 설정 |
| `ANTHROPIC_API_KEY`, `GOOGLE_API_KEY` 등 | 선택한 다른 LLM 공급자 분석. `.env`의 `TRADINGAGENTS_LLM_PROVIDER`·두 모델·`TRADINGAGENTS_LLM_BACKEND_URL`을 공급자에 맞춤 |
| `OPENDART_API_KEY`, `KRX_OPENAPI_KEY`, `BOK_ECOS_API_KEY` | 각각 국내 공시·KRX 데이터·한국은행 통계 |
| `FINNHUB_API_KEY`, `FRED_API_KEY`, `ALPHA_VANTAGE_API_KEY`, `SEC_API_USER_AGENT` | 각각 Finnhub·FRED·Alpha Vantage·SEC 데이터 경로 |
| `REDDIT_CLIENT_ID`, `REDDIT_CLIENT_SECRET`, `REDDIT_USER_AGENT` | Reddit 인증 수집 |
| `LS_PROD_ACCOUNT`, `LS_PROD_ACCOUNT_PASSWORD` | LS 계좌·주문 기능. coordinator의 시세 키 쌍과 별개 |
| `KIWOOM_PROD_APP_KEY`, `KIWOOM_PROD_SECRET_KEY`, `KIWOOM_PROD_ACCOUNT` | 키움 브로커 기능 |
| `TOSSINVEST_PROD_APP_KEY`, `TOSSINVEST_PROD_SECRET_KEY` | 토스증권 브로커 기능 |

**LLM 기본값**: `.env.example`의 공급자·모델과 Compose의 backend URL 기본값(`https://api.openai.com/v1`)은 모두 OpenAI이므로 `OPENAI_API_KEY`만 채우면 됩니다. DeepSeek 등 다른 공급자를 쓰려면 위 표의 공급자·두 모델·`TRADINGAGENTS_LLM_BACKEND_URL`과 해당 키를 함께 `.env`에 맞추세요. LLM 키는 웹 런타임 ready의 필수 조건은 아니지만 분석 실행에는 필요합니다.

전체 입력 이름과 기본값은 [.env.example](.env.example)을 참고하세요. 내부 서비스 인증용 파일은 다음 초기화 단계의 [scripts/provision-runtime-secrets.sh](scripts/provision-runtime-secrets.sh)가 생성하므로 직접 값을 만들 필요가 없습니다.

웹 운영자 로그인 준비·첫 로그인·로그아웃·분실 복구는 [시스템 현황 운영자 runbook](docs/open-trading-api/system-status-operator-runbook.md#docker-첫-기동-전--운영자-비밀공개-주소프록시)을 따르세요. 아래 런타임 초기화 뒤 운영자 파일 권한을 마지막으로 맞추고, 외부 HTTPS 프록시와 공개 Origin을 준비한 뒤 접속합니다.

WTS 웹 로그인은 마지막 인증 사용부터 24시간 유지되지만, 발급(로그인) 후 30일이 되면 사용 중이어도 만료되어 다시 로그인해야 합니다. 인증 요청과 열린 WS/SSE가 사용으로 간주되며, 쿠키는 5분 이상 간격으로 갱신됩니다. 최대 16개 세션을 유지하고 새 로그인 때 가장 오래 쓰지 않은 세션을 종료합니다. [운영자 로그인 안내](docs/open-trading-api/system-status-operator-runbook.md)를 참고하세요.

### 3. 로컬 디렉터리·런타임 인증 초기화

```bash
./scripts/init-dev-env.sh
```

Compose에 선언된 로컬 bind 디렉터리와 런타임 인증 파일을 준비하고 [scripts/materialize-owner-secret-files.py](scripts/materialize-owner-secret-files.py)가 `.env`의 허용 키를 서비스별 owner 파일로 이관합니다. 기존 `.env`는 보존합니다. 데이터 디렉터리는 Compose 선언에서 계산하므로 별도의 고정 목록을 관리하지 않습니다.

키 파일은 `data/secrets/` 아래에 0600으로 저장되며 값은 출력하지 않습니다. **기존 키 파일을 읽을 수 없으면 오류에 표시된 정확한 파일의 소유자를 배포 실행자로 돌리세요.** 예를 들어 LS 앱키 파일이면 `sudo chown -- "$(id -u):$(id -g)" data/secrets/ls-coordinator/credentials/ls-prod-app` 후 실패한 단계를 재실행합니다. 권한을 넓히거나 값을 로그에 출력하지 마세요.

### 4. 피드 최초 초기화 (일반 기동 전 1회)

3단계로 디렉터리·인증 파일을 만든 뒤, [공개 배포 안내의 UID 65532 준비 절차](docs/public-deploy.md)를 다음 순서로 수행합니다. 먼저 현재 소스의 이미지만 빌드합니다. 이 단계는 컨테이너를 기동하지 않습니다.

```bash
./scripts/deploy-compose.sh --build-only
```

피드 이미지는 `65532:65532`로 실행됩니다. 아래 소유권·그룹·모드 변경에는 관리자 권한이 필요합니다. 경로는 Compose 기본값이며, `.env`에서 경로를 바꿨다면 같은 값을 현재 셸의 `LS_FEED_AUTHORITY_DATA_DIR`·`SHARED_DATA_DIR`·`LS_COORDINATOR_SECRETS_DIR`에도 지정한 뒤 실행하세요. `.env` 복사만으로 현재 셸 변수가 설정되지는 않습니다.

```bash
sudo install -d -o 65532 -g 65532 -m 0700 "${LS_FEED_AUTHORITY_DATA_DIR:-./data/ls-feed-authority}"
sudo install -d -o 65532 -g 65532 -m 0755 "${SHARED_DATA_DIR:-./data/shared}/writer-authority"
sudo install -d -o 65532 -g 65532 -m 0700 "${SHARED_DATA_DIR:-./data/shared}/index-observations"
sudo chown -R 65532:65532 "${SHARED_DATA_DIR:-./data/shared}/last-known-quotes"
docker compose run --rm --no-deps ls-market-feed authority-init
sudo chgrp 65532 "${LS_COORDINATOR_SECRETS_DIR:-./data/secrets/ls-coordinator}/ls-coordinator-market-feed.key"
sudo chmod 0640 "${LS_COORDINATOR_SECRETS_DIR:-./data/secrets/ls-coordinator}/ls-coordinator-market-feed.key"
```

**왜 `sudo`가 필요한가**: 시세 피드 컨테이너는 보안상 일반 계정이 아닌 UID 65532로 돌고, 위 디렉터리·키 파일을 그 UID가 읽고 써야 합니다. 호스트의 일반 사용자는 다른 UID 소유로 바꿀 수 없어 이 1회 단계만 관리자 권한을 씁니다. 명령은 위에 적힌 경로만 건드리며, 값(키 내용)은 읽거나 출력하지 않습니다. (`sudo` 없이 끝내는 방식으로의 개선은 후속 제안이며 이번 문서에서는 절차를 바꾸지 않습니다.)

`authority-init`은 새 피드 이미지로 1회 수행합니다. 일반 피드 기동은 authority가 없거나 소유권이 맞지 않으면 실패합니다. 인증 파일은 배포 실행자 소유를 유지하고 **그룹만** 65532로 바꿉니다(기본 실행자 UID 1000이면 `1000:65532`, 모드 0640). 파일 값은 출력하지 않습니다. 이 준비를 마친 뒤 5단계로 진행합니다.

### 5. 로컬 빌드와 스택 실행

환경 변수와 owner 키 파일을 준비한 뒤 실행합니다.

```bash
./scripts/deploy-compose.sh
```

[scripts/source-build-images.tsv](scripts/source-build-images.tsv)에 정의된 서비스의 이미지를 현재 Git HEAD로 빌드하고, owner 키 파일 이관 후 coordinator 준비 상태와 Compose `--wait`를 거쳐 기동합니다. 이미지와 실행 컨테이너의 OCI revision이 HEAD와 일치하는지도 검사합니다. 외부 `IMAGE_REVISION`이 HEAD와 다르면 거부합니다. 원격 저장소 push 권한은 필요하지 않습니다.

기동 없이 로컬 빌드만 할 경우:

```bash
./scripts/deploy-compose.sh --build-only
```

[scripts/build-images.sh](scripts/build-images.sh)는 빌드 직후 [scripts/push-images.sh](scripts/push-images.sh)를 호출하는 **원격 이미지 저장소 push 권한이 있는 관리자용**입니다. 일반 설치 순서에 포함하지 않습니다. `--dev`도 개발 태그로 push하므로 로컬 빌드 전용 옵션이 아닙니다. 버전 태그·`latest`·다중 아키텍처 게시 절차는 운영 배포 런북(공개 패키지에 포함되지 않음)의 「이미지 게시 절차」를 따르고, 설치하는 쪽은 `.env` 의 `IMAGE_TAG` 로 버전을 고정할 수 있습니다(기본 `latest`).

키 변경 시에는 `.env`를 편집하고 `deploy-compose.sh`를 다시 실행합니다. 변경된 owner 파일의 값 없는 지문으로 해당 서비스를 재생성합니다. 빈 `.env` 값은 기존 키 파일을 보존하므로 키 삭제가 아닙니다. `$`가 들어 있는 키는 작은따옴표로 감싸세요. 직접 `docker compose up`하면 키 이관이 생략됩니다. 서비스 재생성이 수반되므로 실제 사용 중에는 [공개 배포 안내](docs/public-deploy.md)의 절차를 따르세요.

### 6. 브라우저와 CLI

아래 URL은 기본 호스트 포트 기준입니다. 경로 정본은 [apps/web-gateway/nginx.conf](apps/web-gateway/nginx.conf)입니다.

| 화면 | URL |
| --- | --- |
| 입구 | http://localhost:8080/ |
| TradingAgents 분석 실행 보드 | http://localhost:8080/trading/markets/agents |
| 시세 워크스페이스 | http://localhost:8080/trading |
| 국내/해외 시장 보드 | http://localhost:8080/trading/markets |
| 전략 빌더 | http://localhost:8080/trading/builder |
| Dry-run 워치봇 | http://localhost:8080/trading/watch-bot |
| 실주문 워치봇 | http://localhost:8080/watch-live/watch-bot |
| API 준비 상태 | http://localhost:8080/health/ready |

**처음 접속할 때**: 웹 입구는 `data/web-access/access.conf`의 `PUBLIC_ORIGIN`과 **정확히 같은 주소**로 접속해야 로그인이 열립니다(설정이 없거나 틀리면 웹 접근이 닫힙니다). `ACCESS_MODE=lan`은 같은 사설망에서 평문 HTTP(예: `http://192.168.10.20:8080`, 암호화 없음), `domain`은 외부 리버스 프록시의 HTTPS 주소(예: `https://wts.example`)입니다. 설치·모드 전환·주소 변경·비밀 분실 복구는 [WTS 웹 접속 안내](docs/wts-web-access.md)를 따릅니다. 아래 표의 `http://localhost:8080/...`는 게이트웨이 포트 기준 경로 표기이며, 실제 접속은 `PUBLIC_ORIGIN` 주소로 같은 경로를 엽니다. 인증 끄기(`WTS_AUTH_DISABLED=true`)는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM(1:1 NAT 포함)에서는 금지입니다.

분석 보드에서 종목·날짜·공급자·모델을 선택하고 분석을 실행합니다. 시장 보드에서는 시세·호가·커뮤니티와 보고서를 함께 확인합니다. 빌더에서 전략을 설계하고 dry-run 워치봇으로 실행 흐름을 확인할 수 있습니다.

초기화·배포 완료 후 대화형 CLI를 사용할 수도 있습니다. **제약**: 현재 Compose의 CLI 서비스는 `.env`의 UID/GID override를 전달하지 않습니다. 아래 기존 Compose `run -e` 옵션으로 초기화·배포 실행자의 UID/GID를 명시하세요(같은 계정에서 실행).

```bash
docker compose -p mytradingdesk --profile cli run --rm -e TRADINGAGENTS_UID="$(id -u)" -e TRADINGAGENTS_GID="$(id -g)" tradingagents-cli
```

## 업데이트

이 저장소는 소스에서 이미지를 빌드합니다(`redis`·`postgres`만 공개 이미지를 내려받음).

1. **먼저 백업**합니다(아래 [백업·복원](#백업복원)).
2. 새 소스를 받습니다: 클론한 공개 저장소에서 `git pull`. `.env`·`data/`는 추적 대상이 아니므로 그대로 남습니다. 파일을 덮어쓰지 말고 반드시 `git pull`로 HEAD 를 갱신하세요(배포 스크립트가 HEAD 와 이미지 revision 을 대조합니다).
3. `.env.example`에 새로 생긴 항목이 있는지 비교해 `.env`에 반영합니다.
4. `./scripts/deploy-compose.sh`를 다시 실행하면 새 소스로 이미지를 빌드하고 서비스를 재생성합니다. `redis`·`postgres` 기본 이미지만 새로 받으려면 `docker compose pull redis postgres`를 먼저 실행하세요.
5. 접속해 `/health/ready`가 정상인지 확인합니다.

**데이터 호환 주의**: 원장·보관 데이터(`data/core-engine`, `data/shared` 등)는 버전을 넘어 형식이 바뀔 수 있습니다. 내려갈 일(롤백)이 있다면 업데이트 전 백업으로만 되돌릴 수 있고, 새 버전이 이미 데이터를 바꾼 뒤에 옛 소스로 되돌리는 것은 지원하지 않습니다. core-engine은 기동 때 원장 복구에 수 분(데이터가 많으면 약 10분)이 걸릴 수 있으니 `healthy`가 될 때까지 기다리세요. 새 소스가 `.env` 항목이나 키 파일 구성을 바꿨다면 변경 기록을 먼저 확인하세요.

## 백업·복원

모든 영속 데이터는 저장소 루트의 `data/` 아래 bind 디렉터리입니다(경로는 `.env`로 바꿀 수 있고 정본은 [docker-compose.yml](docker-compose.yml)). **스택을 멈춘 상태**(`docker compose stop`)에서 복사하는 것이 가장 안전합니다.

| 항목 | 기본 경로 | 내용 |
| --- | --- | --- |
| 비밀 파일 | `data/secrets/` | 서비스별 키 파일(0600). **외부 반출·공유 금지**. 백업은 암호화 저장소에 |
| 원장·주문 | `data/core-engine`, `data/shared`, `data/operations` | 시세 보관·주문 기록. 가장 중요 |
| 게이트웨이·전략 | `data/api-gateway`, `data/strategy-builder` | 운영자 세션·전략 정의 |
| 분석 | `data/tradingagents`, `data/context-service`, `data/postgres` | 보고서·수집 자료·DB |
| 피드 authority | `data/ls-feed-authority` | 시세 피드 단일 기록자 상태 |
| 설정 | `.env` | 저장소에 포함되지 않음. 반드시 따로 보관 |

`data/` 안에는 UID 65532 소유 0700 디렉터리(`data/ls-feed-authority` 등)가 있어 일반 계정의 `tar`는 읽기 오류로 실패하거나 백업이 불완전해집니다. 관리자 권한으로 만드세요.

```bash
docker compose stop
sudo tar --numeric-owner -czpf "mtd-backup-$(date +%Y%m%d).tar.gz" data .env   # 비밀이 들어 있으니 접근 권한을 제한
echo "tar exit=$?"                                   # 0 이어야 합니다
sudo tar -tzf "mtd-backup-$(date +%Y%m%d).tar.gz" | grep -c 'ls-feed-authority/'   # 1 이상이어야 합니다
docker compose up -d --wait   # 또는 ./scripts/deploy-compose.sh
```

`sudo`를 쓰고 싶지 않다면 Docker 로도 같은 결과를 얻습니다(저장소 루트에서, `docker compose stop` 이후).

```bash
docker run --rm -v "$PWD":/src:ro -v "$PWD":/out alpine \
  tar --numeric-owner -czpf "/out/mtd-backup-$(date +%Y%m%d).tar.gz" -C /src data .env
```

**성공 확인**: 명령의 종료 코드가 0 이고, 목록 검증(`tar -tzf ... | grep -c 'ls-feed-authority/'`)이 1 이상이며 `data/secrets/`와 `.env`가 목록에 보이는지 확인합니다. 읽기 거부 메시지(`Permission denied`)가 한 줄이라도 나오면 백업은 불완전합니다.

**`.env`로 데이터 경로를 바꾼 경우**: 위 `data`는 기본 경로입니다. `SHARED_DATA_DIR`·`LS_FEED_AUTHORITY_DATA_DIR`·`LS_COORDINATOR_SECRETS_DIR` 등 데이터 경로 변수를 바꿨다면 바뀐 디렉터리도 `tar` 대상에 함께 넣으세요(경로 정본은 [docker-compose.yml](docker-compose.yml)과 `.env`).

복원은 스택을 멈추고 `data/`·`.env`를 비운 뒤 같은 경로에 압축을 풀고(`tar -xzpf`, 소유자 정보 유지를 위해 필요하면 `sudo`), 4단계의 `sudo` 권한 준비가 유지되는지 확인한 뒤 `./scripts/deploy-compose.sh`로 기동합니다. `postgres`는 정지 상태 복사가 일관성을 보장합니다. 값을 로그에 출력하지 마세요.

## 증권사 API 이용 주의

- **약관·이용 조건**: 한국투자증권·LS증권·키움증권·토스증권 Open API는 각 증권사의 약관·이용 조건을 따릅니다. 자동화·재배포·시세 재사용 허용 범위는 증권사마다 다르며 사용자가 직접 확인하고 지켜야 합니다.
- **호출 한도·계정 제재**: 증권사는 초당·계정당 호출 한도를 두며 초과·비정상 접속 시 호출 제한이나 계정(키) 이용 정지를 할 수 있습니다. 이 스택은 한도를 지키도록 만들었지만 모든 상황을 보장하지 않습니다. 여러 키를 쓰거나 수집 대상을 늘리면 한도 사용량이 늘어납니다.
- **키 보관**: 앱키·시크릿·계좌번호는 `.env`와 `data/secrets/`에만 두고 저장소·메신저·이슈·로그에 올리지 마세요. 유출이 의심되면 증권사 포털에서 즉시 폐기·재발급합니다.
- **실주문 책임**: 실계좌 키를 넣으면 이 스택의 주문 기능이 **실제 돈으로 체결**될 수 있습니다. 전략·워치봇·주문 설정과 결과의 책임은 전적으로 사용자에게 있습니다. 모의계좌는 지원하지 않습니다. 처음에는 dry-run 워치봇으로만 흐름을 확인하세요.
- **면책**: 투자 자문이 아니며 데이터 지연·오류·장애로 인한 손실에 대해 어떤 보증도 하지 않습니다.

## 검사 환경 준비 (개발자)

스택 실행과 별도입니다. [scripts/verify-repository-contracts.sh](scripts/verify-repository-contracts.sh)와 [scripts/validate-all.sh](scripts/validate-all.sh)는 기본적으로 [scripts/container-python.sh](scripts/container-python.sh)로 Python 검사를 **제품 Dockerfile과 같은 Python 이미지**(현재 `python:3.14-slim`)에서 돌립니다. 이 스크립트가 그 이미지 위에 검사 의존(pytest·PyYAML·httpx·requests·redis·Ruff 0.16.0·git·jq)을 얹은 검사용 이미지를 처음 한 번 만들고, 저장소와 호스트의 node·gofmt·rustfmt·rg·docker CLI를 읽기 전용으로 붙입니다. 호스트 Python 가상환경은 필요 없습니다. 다른 Python을 쓰려면 `MTD_TEST_PYTHON`에 그 경로를 지정하세요.

사전 요구사항의 Bash·Git·jq·Docker Engine/Compose와 기본 셸 도구에 더해 **ripgrep(`rg`)**을 먼저 설치하고 PATH에서 실행 가능하게 준비하세요. `tests/architecture`는 `rg`·`git`·`node`·`bash`·Python을 호출하고 Compose 설정 검사에는 `docker compose`도 호출합니다. 증권사 직접 호출 경계는 `tests/architecture/broker_direct_call_contracts.py`가 검사합니다.

아래는 저장소 루트에서 검사 환경을 준비하는 최소 절차입니다. 검사용 Python 이미지는 첫 실행 때 자동으로 만들어집니다(네트워크 필요).

```bash
npm --prefix apps/open-trading-api/frontend-shared ci
npm --prefix apps/open-trading-api/strategy_builder/frontend ci
npm --prefix tests/e2e ci
./scripts/verify-repository-contracts.sh
```

Node.js 20과 npm도 필요합니다. 구조 검사 중 TypeScript AST 도구가 프런트 패키지를 참조하므로 위 npm 설치를 먼저 수행합니다. 검사용 컨테이너는 구조 검사가 TradingAgents의 문서 레지스트리 소스를 import하도록 PYTHONPATH를 연결합니다. 패키지 근거는 [TradingAgents pyproject](apps/tradingagents/pyproject.toml), [KIS pyproject](apps/open-trading-api/pyproject.toml), [KIS requirements](apps/open-trading-api/requirements.txt)입니다.

전체 검사에는 Rust/Cargo(이미지 빌드 기준 Rust 1.95), Go(모듈별 go.mod 이상), Node/npm, 기존 서비스 이미지와 Docker, 운영과 분리된 실제 Redis의 `REDIS_TEST_URL`도 필요합니다. 전체 Python 스위트는 기존 컨테이너 검사 경로를 사용합니다. [검증 안내](docs/verification-guide.md)와 [scripts/tz-matrix-test.sh](scripts/tz-matrix-test.sh)를 따라 환경을 준비한 뒤 필요한 범위만 실행하세요. 위 준비 절차 자체가 검사 통과를 보장하지는 않습니다.

## 예제·추가 문서

KIS 원본 예제는 [apps/open-trading-api/examples_user](apps/open-trading-api/examples_user)와 [apps/open-trading-api/examples_llm](apps/open-trading-api/examples_llm)에 있습니다. 호스트에서 직접 실행하려면 `uv`와 [KIS Python 프로젝트](apps/open-trading-api/pyproject.toml)의 의존성 및 샘플 전용 인증 설정이 필요합니다. 스택 `.env`만으로 샘플 인증이 자동 구성되지는 않습니다.

- [프로젝트 구조](PROJECT_STRUCTURE_AND_SERVICES.md)
- [아키텍처 불변식](docs/architecture-invariants.md)
- [open-trading-api 문서](docs/open-trading-api/README.md)
- [런타임과 저장소](docs/open-trading-api/runtime-architecture-and-storage.md)
- [워치봇 동작](docs/open-trading-api/auto-trading-watch-bot-behavior.md)
- [TradingAgents 문서](docs/tradingagents/README.md)

## 라이선스

이 저장소는 [MIT License](LICENSE) 로 배포합니다(저작권자 Fentanest, 2026). 예외: `apps/tradingagents/` 의 TradingAgents 파생 부분은 원 저작자의 Apache License 2.0 을 그대로 따릅니다([원문](LICENSES/Apache-2.0.txt), [TradingAgents 라이선스](apps/tradingagents/LICENSE), [고지](apps/tradingagents/NOTICE)). 한국투자증권 open-trading-api 샘플에서 출발한 부분은 증권사가 API 이용자에게 공개 배포한 자료를 바탕으로 하며 출처는 [NOTICE](NOTICE) 에 적었습니다. 의존 패키지·베이스 이미지는 각자의 라이선스를 따릅니다.

## 면책

연구·개발·검증 목적의 프레임워크입니다. 데이터·모델·외부 API와 체결 환경에 따라 결과가 달라지며 투자 자문이 아닙니다.

### 토스 웹 채권·이번 달 실현손익 (TOSSWEB)

공식 API 주식 조회를 유지하면서 채권·판매수익만 표시용으로 보강합니다. NAV/TWR,
주식 시세 구독 및 주문가능수량에는 채권을 넣지 않습니다. 원화 주식과 달러 주식·채권은
통화별로 표시하며 현금은 이 주식+채권 합계에 포함하지 않습니다.

운영자가 **저장소 루트에서**, 기존 비밀 파일 materializer를 실행하는 동일 사용자로 준비합니다.
개인 절대 경로나 전역 Python 설치는 필요하지 않습니다.

```bash
python3 -m venv .venv-toss-web
.venv-toss-web/bin/pip install -r scripts/requirements-toss-web-login.txt
.venv-toss-web/bin/python -m playwright install chromium
.venv-toss-web/bin/python scripts/toss-web-login.py
# 화면 없는 호스트: 같은 명령 뒤에 --headless
```

1. 터미널에 **확인 글자부터 즉시** 출력됩니다. 이어 출력되는 QR 이미지 경로를 열어
   토스 앱으로 스캔하고 해당 글자를 선택합니다. QR은 약 2분마다 회전하므로
   「새 QR 이미지」가 출력될 때 파일을 다시 여세요. 로그인 대기는 기본 10분입니다.
2. 첫 승인만으로 끝내지 말고 휴대폰의 **「이 기기 로그인 유지」를 2차 승인**합니다.
   persistent SESSION 확인 후에만 `data/secrets/api-gateway/toss-web-session`에 저장합니다.
3. 저장 파일은 0600·실행 사용자 소유이며 원자 교체합니다. 기존 파일의 권한·소유자·
   심링크 문제는 거부하며 임의 수정하지 않습니다. 실패하면 기존 세션을 유지합니다.
   브라우저 프로필·QR은 `.toss-web-login/`의 격리 실행 폴더에만 만들고 종료 시 정리합니다.
   쿠키·storage-state를 복사하거나 로그에 출력하지 마세요.
4. 세션은 **startup-only**입니다. 저장만으로 실행 중인 게이트웨이에 반영되지 않습니다.
   기존 운영 배포 절차(공개 패키지에 포함되지 않는 런북)의 owner-secret fingerprint와 Compose 재생성
   절차로 api-gateway를 재생성해야 합니다. 다른 사용자/호스트는 자신의 파일과 로그인을 사용합니다.
5. 인증된 상세 화면의 세션 만료 시각을 확인합니다. 24시간 미만이면 경고합니다. 연장은 사용자가
   브라우저에서 승인하거나 위 스크립트로 다시 로그인·반입하고 게이트웨이를 재생성합니다.
   게이트웨이는 로그인·연장·웹 주문을 수행하지 않습니다.

공개 화면에는 채권 평가·이번 달 전 시장 실현손익 합계와 상태만 표시합니다.
종목별 채권·판매 내역은 웹 운영자 로그인 세션으로 조회합니다.
세션 파일 권한·빈 파일·로그인 쓰기 잔여 임시 파일은 「세션 파일 오류」로 표시하며
게이트웨이 기동은 유지합니다. 다른 필수 비밀 파일의 검증 규칙은 그대로입니다.
로그인 실패는 Playwright/Chromium 미설치, QR 버튼 미발견, 시간 초과, 2차 승인 없음,
저장 권한 오류를 비밀값 없이 구분합니다.

웹 조회는 최대 분당 1회, 요청당 1회 시도이며 공식 잔고를 기다리게 하지 않습니다.
장애 시 같은 세션·공식 계좌에서 마지막으로 검증된 채권/실현손익을 기준시각·출처와
함께 표시합니다. 마지막 값은 프로세스 메모리에만 보존되므로 재생성 후에는 재조회합니다.
월이 바뀌면 이전 달 값을 「이전 달 마지막 값」으로 표시하며 이번 달 합계로 취급하지 않습니다.
계좌 불일치·확인 불가 시 보강을 거부합니다. 비공식 웹 응답이 바뀌면 미조회/오류 상태가 됩니다.

오프라인 로그인 흐름 검사(실제 토스 호출 없음):

```bash
mkdir -p .sol-logs/TOSSWEB/tmp
TMPDIR="$PWD/.sol-logs/TOSSWEB/tmp" python3 -m unittest discover -s tests/toss_web -v
```

### 토스 웹 채권·이번 달 실현손익 (TOSSWEB)

공식 API 주식 조회를 유지하면서 채권·판매수익만 표시용으로 보강합니다. NAV/TWR,
주식 시세 구독 및 주문가능수량에는 채권을 넣지 않습니다. 원화 주식과 달러 주식·채권은
통화별로 표시하며 현금은 이 주식+채권 합계에 포함하지 않습니다.

운영자가 **저장소 루트에서**, 기존 비밀 파일 materializer를 실행하는 동일 사용자로 준비합니다.
개인 절대 경로나 전역 Python 설치는 필요하지 않습니다.

```bash
python3 -m venv .venv-toss-web
.venv-toss-web/bin/pip install -r scripts/requirements-toss-web-login.txt
.venv-toss-web/bin/python -m playwright install chromium
.venv-toss-web/bin/python scripts/toss-web-login.py
# 화면 없는 호스트: 같은 명령 뒤에 --headless
```

1. 터미널에 **확인 글자부터 즉시** 출력됩니다. 이어 출력되는 QR 이미지 경로를 열어
   토스 앱으로 스캔하고 해당 글자를 선택합니다. QR은 약 2분마다 회전하므로
   「새 QR 이미지」가 출력될 때 파일을 다시 여세요. 로그인 대기는 기본 10분입니다.
2. 첫 승인만으로 끝내지 말고 휴대폰의 **「이 기기 로그인 유지」를 2차 승인**합니다.
   persistent SESSION 확인 후에만 `data/secrets/api-gateway/toss-web-session`에 저장합니다.
3. 저장 파일은 0600·실행 사용자 소유이며 원자 교체합니다. 기존 파일의 권한·소유자·
   심링크 문제는 거부하며 임의 수정하지 않습니다. 실패하면 기존 세션을 유지합니다.
   브라우저 프로필·QR은 `.toss-web-login/`의 격리 실행 폴더에만 만들고 종료 시 정리합니다.
   쿠키·storage-state를 복사하거나 로그에 출력하지 마세요.
4. 세션은 **startup-only**입니다. 저장만으로 실행 중인 게이트웨이에 반영되지 않습니다.
   기존 운영 배포 절차(공개 패키지에 포함되지 않는 런북)의 owner-secret fingerprint와 Compose 재생성
   절차로 api-gateway를 재생성해야 합니다. 다른 사용자/호스트는 자신의 파일과 로그인을 사용합니다.
5. 인증된 상세 화면의 세션 만료 시각을 확인합니다. 24시간 미만이면 경고합니다. 연장은 사용자가
   브라우저에서 승인하거나 위 스크립트로 다시 로그인·반입하고 게이트웨이를 재생성합니다.
   게이트웨이는 로그인·연장·웹 주문을 수행하지 않습니다.

공개 화면에는 채권 평가·이번 달 전 시장 실현손익 합계와 상태만 표시합니다.
종목별 채권·판매 내역은 웹 운영자 로그인 세션으로 조회합니다.
세션 파일 권한·빈 파일·로그인 쓰기 잔여 임시 파일은 「세션 파일 오류」로 표시하며
게이트웨이 기동은 유지합니다. 다른 필수 비밀 파일의 검증 규칙은 그대로입니다.
로그인 실패는 Playwright/Chromium 미설치, QR 버튼 미발견, 시간 초과, 2차 승인 없음,
저장 권한 오류를 비밀값 없이 구분합니다.

웹 조회는 최대 분당 1회, 요청당 1회 시도이며 공식 잔고를 기다리게 하지 않습니다.
장애 시 같은 세션·공식 계좌에서 마지막으로 검증된 채권/실현손익을 기준시각·출처와
함께 표시합니다. 마지막 값은 프로세스 메모리에만 보존되므로 재생성 후에는 재조회합니다.
월이 바뀌면 이전 달 값을 「이전 달 마지막 값」으로 표시하며 이번 달 합계로 취급하지 않습니다.
계좌 불일치·확인 불가 시 보강을 거부합니다. 비공식 웹 응답이 바뀌면 미조회/오류 상태가 됩니다.

오프라인 로그인 흐름 검사(실제 토스 호출 없음):

```bash
mkdir -p .sol-logs/TOSSWEB/tmp
TMPDIR="$PWD/.sol-logs/TOSSWEB/tmp" python3 -m unittest discover -s tests/toss_web -v
```

## 실전 주문 설정

`WTS_LIVE_ORDERS_ENABLED=false`가 기본입니다. 키를 등록해도 실전 계좌의 신규·예약 주문, 정정·취소와 워치봇 실전 시작은 차단됩니다. 조회·주문 점검·워치봇 모의실행은 사용할 수 있습니다. 실제 계좌로 주문하려면 실행 환경의 `.env`에서 `WTS_LIVE_ORDERS_ENABLED=true`로 명시하고 api-gateway와 core-engine에 같은 값을 전달해 다시 기동하세요. **켜면 실제 주문이 가능합니다.** 주문 패널의 건별 실전 주문 동의도 필요합니다. 끄면 취소도 차단되므로 미체결 주문을 먼저 확인하세요.

