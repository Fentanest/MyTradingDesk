# 거래 스택 배포·운영 확인 런북

이 문서는 배포 절차를 아는 관리자가 쓰는 운영 참고서다. 일반 설치·업데이트·백업은 루트 [README](../README.md)를 먼저 따른다. 문서·스킬만 변경한 커밋을 배포하거나 운영을 재기동할 이유로 사용하지 않는다.

## 배포 담당과 통합 직전 감사

배포는 총괄이 지정한 운영 전용 Neon(`neon-ops`)이 맡는다. Neon이 한도에 걸려도 Opus로 대리하지 않으며(2026-12-16 사용자 지시), 한도 동안은 총괄이 직접 챙기고 Neon 복귀 즉시 `neon-ops`가 이어받는다. 총괄은 고정 후보의 검수와 최종 필수 검사 결과를 확인하고 통합 직전에 감사한다. 검수 배정은 `PROJECT_RULES.md` 「에이전트 배정·검수」를 따른다.
인계에는 사용자 승인 범위, 고정 소스·이미지, 대상 서비스, 실행 명령, 현재 승인된 달력 watermark 및 수행 결과를 넣는다.
환경 승인이 필요한 명령은 해당 승인 경로로 실행한다. 대체 담당도 실행하지 못하면 배포는 미완료다. 보고에는 미실행 명령·인계 담당·관련 오프라인 단위 검사와 그 한계를 적는다. 단위 검사 통과를 운영 게이트 통과로 바꾸지 않는다.

## 배포 대상과 소스

1. 지시서의 배포 대상 소스를 확정한다. 작업트리에 다른 작업의 staged·unstaged·untracked 제품 입력이 있으면 그 루트에서 빌드하지 않는다. 승인된 제품 후보만 포함하는 고정 사본과 명시한 Compose 프로젝트·데이터 경로로 실행 환경을 준비한다. 사본의 상대 volume 경로가 다른 데이터 디렉터리를 가리키지 않는지 확인한다.
2. `git show --name-only --format='' <대상 SHA>`의 변경 경로를 `docker-compose.yml` 및 `scripts/source-build-images.tsv`와 대조한다. `strategy_builder/frontend` 변경은 workspace-ui와 watch-bot-live-ui의 공유 소스이며 backtester-ui는 별도 소스다. 공용 frontend-shared 변경도 동기화 소비자를 확인한다.
3. 현재 운영 revision에서 목표 revision까지 추가 제품 변경이 포함되는지 확인한다. 문서 전용 HEAD 상승은 운영이 뒤처졌다는 판정 근거가 아니다. 배포 기록의 **제품 소스 revision**을 기준으로 한다.
4. 스크립트 헤더·옵션·Compose의 현재 이미지 해석을 읽는다. 과거 `:latest`나 경로를 추정하지 않는다. 이 런북에 적힌 명령을 지시서에서는 실제 실행 경로·입력으로 확정한다.

## 정본 실행 경로

승인된 전체 배포의 진입점은 아래다. 각 명령의 종료 코드와 로그를 남긴다.

```bash
bash scripts/deploy-compose.sh --check
bash scripts/deploy-compose.sh --build-only
bash scripts/deploy-compose.sh
bash scripts/deploy-compose.sh --verify
```

`--build-only`는 **배포 승인 뒤 기본 실행 전에 반드시 먼저 실행해 exit 0 을 확인하는 빌드 게이트**다(2026-09-26 C-6 결정). 최종 소스 검사(`validate-all --full`)는 이미지를 빌드하지 않으므로 그 통과가 이미지 빌드를 보증하지 않는다. 검수한 이미지와 최종 실행 이미지의 일치는 확인한다.
기본 실행은 coordinator를 먼저 교체하고 원장·자격·인증 readiness가 healthy인 뒤 나머지를 교체한다. 이 순서를 손으로 나열한 `up -d --no-deps`로 대체하지 않는다. 앞 단계가 실패하면 로그를 보존하고 복구·재개할 단계와 이미 바뀐 상태를 확인한다. 전체 절차를 무조건 반복하지 않는다.
WTS default bridge 이름은 `mtd-wts-ls`다. 배포 전 실제 default 네트워크의 bridge 옵션을 대조한다. 2026-10-16 K4 조회에서는 이미 일치했으므로 네트워크 재생성을 요구하지 않는다.

현재 `--verify`는 전체 source 이미지·실행 컨테이너의 revision이 실행 디렉터리 HEAD와 같은지 확인한다. NXT 게이트·전체 readiness·운영 설정 무오염까지 증명하지 않는다. 부분 배포에는 그대로 적합하지 않을 수 있다. 승인된 부분 배포를 전량 배포로 조용히 넓히지 말고, 고정 지시서에 서비스별 이미지 식별·실행 revision·설정·readiness·NXT 검사로 된 대체 기준을 적는다. 전체 `--verify` 실패는 실패 그대로 기록한다.

## 이미지 게시 절차 (관리자용, 2026-11-10)

- 공개 이미지 네임스페이스는 `fentanest/`(사용자 결정 2026-11-10), 이름은 `docker-compose.yml` 의 `x-source-images`(9개)가 정본이다. 태그는 `${IMAGE_TAG:-latest}`: 설치하는 쪽은 `.env` 의 `IMAGE_TAG`(주석 예시)로 버전을 고정하고 `docker compose pull` 한다. 비우면 `latest`.
- 게시 전 `git tag vX.Y.Z` 로 릴리스 커밋을 정한다(스크립트는 HEAD 의 revision 라벨과 이미지를 대조한다). 단일 아키텍처(현재 호스트)·push: `scripts/build-images.sh --tag vX.Y.Z --with-latest` — 빌드→revision 라벨 대조→`vX.Y.Z` 와 `latest` 둘 다 push. `--with-latest` 는 버전 태그(latest·dev 제외)에서만 허용.
- 다중 아키텍처: `scripts/build-images.sh --multi-arch --tag vX.Y.Z --with-latest` — `docker buildx bake` 2단계로 게시한다 — ① 게시 없이 빌드(빌더 캐시에만) → ② 빌드 입력 검사 통과 후 같은 인자로 `--push`(검사 전에는 공개 태그를 게시하지 않음). 플랫폼은 `linux/amd64,linux/arm64`(buildx 다중 플랫폼은 로컬 적재 불가라 로컬 revision 라벨 대조·`push-images.sh` 는 건너뛴다). 기본은 단일 빌드이고 `--multi-arch` 는 명시할 때만. 사전에 `docker login`·buildx 빌더(QEMU 또는 arm64 노드)가 필요하다.
- 게시 뒤 확인: `docker buildx imagetools inspect fentanest/mytradingdesk-<이름>:vX.Y.Z` 에서 두 플랫폼과 같은 digest 를 `latest` 와 대조한다.
- 이 절은 절차만 정한다. 실제 push·게시는 별도 승인 창에서 수행한다.

## AUTH 출고 — 첫 로그인 인수

AUTH는 AUTH-01~06의 고정 통합 후보·유효한 정식 검수·Claude 감사·최종 필수 검사를 갖춘 뒤 지정 통합 담당이 출고한다. AUTH-03만으로는 로그인 자산·세션 소비자·열린 연결 수명이 완성되지 않는다. **운영 `data/web-access/access.conf` 작성·변경(`ACCESS_MODE`·`PUBLIC_ORIGIN`), 운영 `.env`의 옛 `WTS_PUBLIC_ORIGIN`·`WEB_GATEWAY_PORT` 제거, 운영자 비밀 파일 준비/회전, web-gateway 입구 전환(`lan` 선택 IP:포트 또는 `domain` 프록시 전용 망 `mtd-wts-web-proxy`; 기존 `127.0.0.1:8080` 로컬 바인드는 없어짐), 외부 프록시 연결과 재기동은 구체적인 변경안을 제시해 사용자 승인을 받은 뒤** 수행한다. 절차는 [WTS 웹 접속 안내](wts-web-access.md)가 정본이다. 이 절 추가는 운영 실행 승인이 아니다.

1. [시스템 현황 운영자 runbook](open-trading-api/system-status-operator-runbook.md#docker-첫-기동-전--운영자-비밀공개-주소프록시)에 따라 Docker·Compose 설치, 로컬 비밀·소유권·권한, 외부 프록시의 인증서 신뢰(모바일 포함)를 준비한다. `python3 scripts/setup-web-operator.py`는 기본 파일이 없을 때만 생성한다. 기존 파일은 유지하고 `0600`/부모 `0700`을 보정하거나, **회전 승인을 받은 때만** `--reset`한다. 다른 secret 초기화 도구는 이 권한 보정 전에 실행한다. `.env`·비밀 원문을 출력/복사하거나 이미지에 넣지 않는다.
2. 운영자가 `data/web-access/access.conf`에 `ACCESS_MODE=lan|domain`과 `PUBLIC_ORIGIN`(`lan`은 `http://192.168.10.20:8080` 같은 사설 IP 리터럴, `domain`은 `https://wts.example`)을 쓴다. 소문자·기본 포트 생략·경로/끝 `/` 없음이라는 브라우저 직렬화 형식을 지킨다. 루트 env는 옛 두 키를 뺀 129키이며 `.env.example`·Compose와 맞춘다. 운영 설정 원문을 덤프하지 말고 값 없는 일치 판정만 남긴다. 미설정/잘못된 형식은 「설정 필요」이며 데이터 접근을 열지 않는다. `python3 scripts/configure-web-access.py --check` 통과 뒤 `--apply`로 반영한다.
3. `domain`의 TLS는 NPM 등 외부 프록시에서 종료하고 WTS에는 HTTP로 전달한다. WTS nginx의 TLS 설정·인증서 mount·8443은 추가하지 않는다. NPM은 전용 Docker 망 `mtd-wts-web-proxy`에만 연결해 `http://wts-web-gateway:8080`을 업스트림으로 쓰고(내부 서비스 망 연결 금지, host publish 0개), `proxy_set_header Host $http_host;`·Origin·Cookie 전달·WS 업그레이드·SSE buffering off/timeout을 확인한다. `lan`은 평문 HTTP이며 평문 도청·비밀 탈취·변조 위험을 고지한다. `WTS_AUTH_DISABLED=true`는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM에서는 금지다.
4. 위 「정본 실행 경로」의 `--check` → `--build-only`(exit 0) → 기본 출고 → `--verify`를 수행한다. AUTH backend/nginx와 AUTH-04의 workspace-ui·watch-bot-live-ui 공유 소스를 같은 후보로 맞춘다. 실제 컨테이너 UID·read-only 디렉터리 mount와 파일 `0600`/부모 `0700`을 확인한다. 현재 기본 UID 0은 파일 소유자와 무관하게 읽을 수 있지만 rootless/user override는 실제 UID 매핑을 별도로 확인해야 한다. 비밀을 읽어 출력하지 않고 다음처럼 판정만 수집한다.

   ```bash
   stat -c '%a %u %g' data/secrets/api-gateway data/secrets/api-gateway/operator-token
   docker compose exec -T api-gateway sh -c 'id -u; test -r /run/secrets/api-gateway/operator-token && test -x /run/secrets/api-gateway'
   ```

   `test -r` exit 0, 권한, 실행 이미지·revision·실제 mount의 read-only 판정을 함께 기록한다. `docker inspect` 전체 출력이나 쿠키/HTTP 헤더 원문은 증거로 남기지 않는다.
5. `/health/live`는 고정 liveness일 뿐이다. 외부 HTTPS `/auth/status`의 `configured:true`, 데스크톱·모바일 첫 로그인과 새 탭/새로고침, 마지막 인증 사용 기준 24시간·사용 중 연장(발급 후 30일 상한, 사용 중이어도 만료·재로그인)·16개 한도에서 최장 미사용 세션 종료 계약, 로그아웃·전체 로그아웃 및 열린 WS/SSE 종료를 승인된 인수 흐름에서 확인한다. Origin 불일치·무인증 데이터 차단·HTTP 비밀 제출 거부는 AUTH-03/06의 유효한 격리 증거와 대조한다. **운영 비밀을 직접 HTTP로 보내 검사하지 않는다.** 실주문/주문 API는 호출하지 않으며 계좌·비밀·쿠키가 담긴 응답/캡처를 증거에 넣지 않는다.

분실 복구는 helper의 명시적 `--reset` → 승인된 `api-gateway` 재기동 → 기존 전 세션 무효·새 비밀 HTTPS 로그인 확인 순서다. 비밀만 교체했고 같은 이미지·Compose 설정을 유지하는 승인 창에서는 `docker compose restart api-gateway`를 쓴다. Origin/env도 바뀌면 restart로 반영되지 않으므로 승인된 출고 절차의 재생성을 따른다. helper는 서비스를 재시작하지 않고, 파일만 교체한 동안에는 옛 프로세스가 옛 비밀을 계속 사용한다. 로그아웃/전체 로그아웃은 파일을 바꾸지 않으며 비밀 유출 복구를 대신하지 않는다.

실패/롤백 시 웹 입구를 닫은 상태로 보존한다. 인증 없는 구 버전을 노출하거나 Secure 쿠키·인증을 끄는 우회 복구를 하지 않는다. COREEXP 차단을 유지하는 보안 호환 후보로 복원한 뒤 재출고하고, 메모리 로그인 세션은 복구하지 않는다. 현재 `desk-realtime-measure.mjs`는 새 브라우저에 로그인 쿠키를 공급하지 않으므로 무인증 8080 결과를 인증 출고 합격으로 재사용하지 않는다(위 운영자 runbook의 사용 제한 참조).

— Codx

## 운영 설정·이미지 확인

실행 컨테이너의 이미지 ID/digest·revision·상태를 배포 대상과 비교한다. `docker inspect`는 필요한 필드만 조회하고 전체 환경변수나 인증값을 출력하지 않는다.
`com.docker.compose.project.config_files`와 명시한 실행 설정을 대조한다. 기본 배포는 정본 Compose를 사용한다. 스크립트의 승인된 `--namespace`/`--tag`/`--dev`가 만든 이미지 선택용 override는 의도와 해석 결과를 기록한다. 이 예외를 테스트 프록시·자격증명 공란·자동 갱신/재연결 중단 설정의 운영 잔류 허용으로 확대하지 않는다.
검증용 overlay는 별도 verify 프로젝트에서 사용한다. 운영에 남았으면 원인·현재 영향·승인된 복구 절차를 정한 뒤 정본 경로로 복구한다. 낡은 태그를 손으로 덮어써 revision 검사만 맞추지 않는다.

## WTS 공식 달력 전환 — 3 reader와 public archive

WTS 최종 소스 작업의 원 full exit1·승인 재사용/대체 검사·N17 이후 잔여 원문 실행은 `.sol-logs/P8-WTS-FINAL-GATE/`의 고정 입력·실제 종료 영수증으로 구분한다. 이 정리는 build/운영 실행 승인이 아니다. 기존 전체 source-build 9 images/10 services의 build-only 게이트는 다음 Root 지시로 실행한다.

공식 국장 일정은 거래소·법령 등 공개 자료의 전용 transport이며 broker/LLM 키를 달력 권위로 사용하지 않는다. 정상 일정·신선도·coverage·raw/generation/계약·native replay 검증을 통과한 경우만 schedule로 인수한다. US/명시 세션·주문/fill·가격/봉 결손·J5/U21·실계좌 보호는 유지한다. 실제 주문/정정/취소/preview로 시험하지 않는다.

정상 전체 출고의 api-gateway/core-engine/ls-market-feed는 **동일 최종 revision**을 사용한다. B7부터 달력 호환성은 앱 revision 동등성이 아니라 기존 schema·계약 hash·catalog/manifest·raw hash·annual 재추출·entry/coverage 재생성·단일 generation 대조로 판정한다. `producer_revision`은 해시에 포함된 출처로 보존하며 reader의 IMAGE_REVISION이나 배포 label을 덮어쓰지 않는다. label·IMAGE_REVISION·내장 buildRevision·schema/catalog/source-manifest SHA 및 실제 packaged raw/generation 판독을 확인한다. F3의 고정 probe image/harness 통과를 최종 3이미지와 운영 entrypoint 통과로 승계하지 않는다. API/core 두 개만 전환하면 old feed의 schema1 소비와 새 schema2 publisher가 충돌하므로 허용하지 않는다.

public root는 WTS `/app/data/shared/wts-official`, `calendar-raw`, `generations`다. producer는 해당 세 public dir만 0755, public raw/generation/pointer 파일은 0644로 발행하고 feed UID65532는 기존 shared readonly mount로 읽는다. shared 부모는 이미 traverse 가능한 mount 계약이어야 하며 private/secrets/shared 전체 chmod나 candle raw 교차 mount를 추가하지 않는다. 실제 main project root(주 저장소 checkout 루트), project `mytradingdesk`, 운영 env(주 checkout의 `.env`)를 사용하고 시험 worktree의 상대 data/env로 대체하지 않는다. 이 단계에서 운영 env 내용은 열람하지 않는다.

다음 승인 창에서 기존 세 이미지 ID와 matching `wts-calendar.json`·기존 official generation/raw/pointer를 함께 보존한다. feed 정지 전 마지막 관측 시각/구독 및 fill 상태를 보존하고 3서비스 전환의 관찰 공백을 기록한다. 기동 뒤 서비스별 실제 revision·같은 generation/계약·readonly archive 판독, 첫/다음30분 last_attempt/last_success/as_of, US 동일 날짜/venue, 구독/heartbeat·fill/SSE 복구와 기존 보호 상태를 확인한다. J5/U21과 미확정 관측은 승격하지 않는다. 문제가 생기면 publisher를 멈춘 창에서 **이전 세 이미지+matching projection/generation/raw**를 함께 되돌린다. 신규 raw는 삭제하지 않고 보존한다. 정본 coordinator 준비 순서를 유지하며 부분 적용은 Root가 범위/순서·대체 게이트를 고정한 뒤에만 실행한다. 실제 명령·옛 이미지 식별·미실행 항목은 해당 artifact 출고 준비안에 둔다.

### B7 첫 이행·원복의 격리 출고 검사 (실행은 별도 승인 창)

1. 구 G/R/F 이미지·바이너리 식별과 matching projection·official pointer/generation/raw를 보존한다. 읽기 전용 입력 사본·별도 데이터 경로에서 KR ordinary/special과 US 날짜/세션 기준값을 기록한다.
2. 기존 producer 자료를 새 core/feed reader로 직접 읽은 뒤 API producer를 전환한다. 실제 schema/catalog/의미 변경은 별도 호환 출고이며 이 순서만으로 허용하지 않는다. 구 reader에 새 producer 자료를 남기는 창은 허용하지 않는다.
3. 원복 실패 표본은 신 producer 자료를 구 G/R/F reader가 거부하는지 격리 환경에서 확인한다. 성공 표본은 보존한 구 이미지와 matching projection·pointer/generation/raw를 함께 복원하고 **실제 구 G/R/F reader 세 종류**로 읽는다. 각 reader의 IMAGE_REVISION=producer_revision, hash/native replay 통과, KR ordinary/special과 US 날짜/세션 기준값 일치를 기록한다.
4. 이미지·파일 복원만으로 성공을 판정하지 않는다. 신규 raw/generation은 삭제하지 않는다. 운영 원복은 publisher를 멈춘 승인 창에서 기존 절차로 수행한다. 정상 전체 출고/부분 출고의 권한과 대체 게이트는 위 규칙 및 K4절을 유지한다.

B7 구현 국소 시험은 이 구 reader 격리 원복 검사를 대신하지 않는다. 출고 담당이 실제 바이너리 식별·명령·선택 건수·exit·로그를 회수하기 전까지 이 항목은 미실행이다. — Codx

서명: Codx.

### 2026-10-15 c4 운영 인수·보존

- Root 최종 인수 제품 revision은 `c4dccdf83ed34c523305ccc3e706ba5e7ea06d30`(API/core/feed)이며 main merge `dd41ea9669359d865ea99dc1c4467bd8cb621fd8`는 문서 보존을 포함한 별도 통합 기록이다. 전량 HEAD-revision verify와 혼동하지 않는다.
- **활성 image-only override**: `.worktrees/p8-u25-integ/.sol-logs/P8-WTS-NXT-RELEASE-C4/retry2/images/operating-three-image-override.json`. 실제 Compose가 참조하므로 해당 worktree/산출 디렉터리를 임의 삭제·정리하지 않는다.
- **현재2dd matching 원복**: 같은 `retry2/backup-current2dd/`의 image tar·public tar·`matching-public-backup.json`·`rollback-images.json`, 실행안 `retry2/commands/rollback-exact-three.sh`를 함께 보존한다. 첫 실패 창/base backup도 증거로 남기며 옛 pre2dd backup을 현재 원복으로 대체하지 않는다. 신규 raw/gen/history를 삭제하지 않는다.
- 정본 보고/보존 목록은 `.sol-logs/P8-WTS-NXT-RELEASE-C4/report.md`와 `preservation-paths.json`, Root 최종 인수는 `.git/agent-ops/recovery-20261015/wts-c4-final-operating-audit.json`이다. 원 full exit1·승인 교정/재사용과 실제 운영 인수를 분리한 기록을 유지하며 문서-only HEAD 상승을 서비스 재기동 사유로 삼지 않는다.

### 2026-10-16 K4 — override 없는 정상 출고로 전환할 때

읽기 전용 대조 결과, 위 override는 API/core/feed의 `image` 세 항목만 바꾼다. 운영 11개 컨테이너의 환경변수·마운트·포트·명령·healthcheck·restart 설정은 main Compose와 일치했다. 이 override에서 정본으로 옮길 추가 환경 설정은 없다. 근거는 작업 worktree의 `.sol-logs/P8-K4W-COMPOSE/report.md`와 `comparison.json`이다.

다음 **승인된 전체 출고**는 실제 main 프로젝트 루트와 기존 운영 입력에서 위 정본 실행 경로를 사용한다. `--namespace`·`--tag`·`--dev` 없이 실행하면 출고 스크립트는 `docker-compose.yml`만 사용하고, source 이미지 9개를 해당 HEAD로 빌드한 뒤 coordinator 준비→전체 서비스 교체→revision 검증을 수행한다. 운영 c4와 기준 main `9da8e2ee`의 제품 소스는 같지만, 재빌드 이미지 ID·revision·컨테이너 ID/시작 시각까지 같다는 뜻은 아니다. 다른 source 서비스 6개도 기존 b70 revision에서 출고 HEAD로 바뀌므로 세 서비스만의 교체로 취급하지 않는다.

2026-10-16 대조 시 API/core/feed의 기본 `latest`는 모두 **b70** 이미지를 가리켰다. 빌드를 생략한 `docker compose up`으로 override만 제거하면 c4에서 구버전으로 돌아간다. `--check` 통과는 구성 해석만 증명하며, 빌드·운영 인수를 대신하지 않는다. 정상 출고 후 해당 컨테이너의 `config_files`가 정본 한 파일인지와 새 이미지·기존 실행 설정을 확인하기 전까지 활성 override/worktree와 matching 원복 자료를 보존한다. 이 조사에서는 빌드·재배포·정리를 수행하지 않았다.

서명: Codx.

### CALIMP P2 reader 수용과 P3 전환·원복

P2는 reader 구현만이며 운영 publish·수집 스케줄·기존 역사 cutoff를 바꾸지 않는다.
새 `market-calendar-import-v1` proof와 원본 묶음 형식은
`apps/open-trading-api/contracts/wts-official-calendar-v2.md`의 CALIMP 절을 따른다.
G와 feed는 같은 Go 판독기, R은 독립 재계산 판독기다. schema 2에서 공식·역사·import
행이 공존하며, import 근거 실패는 의존 행만 미확인으로 격리한다.

P3 출고 전 준비·실행 순서:

1. 현재 G/R/F 이미지 ID·revision과 `wts-calendar.json`, 그 파일이 참조하는
   official generation/raw 및 import 묶음(있으면), freshness를 한 원복 세트로 보존한다.
2. **기존 producer 자료를 유지한 채** 새 G/R/F reader를 먼저 배포한다. 세 서비스의
   실제 판독·readiness·동일 generation·공식/역사 값 불변을 확인한 뒤에만 producer
   전환을 진행한다. 사용자 출고 승인·갱신 창·사전 알림 요건은 그대로다.
3. import archive는 WTS 전용 경로에 보존한다. P1 그림자 출력의 0750/0640과
   현재·직전 두 묶음 정리 정책을 그대로 출고하지 않는다. 참조 중인 모든 묶음의
   보존·원자적 발행·공개 파일 0644/디렉터리 0755와 feed UID65532 readonly 판독을
   **실제 이미지**로 검증한다. private/shared 전체 권한 변경은 하지 않는다.
4. 전환 전 B7 방식으로 새 reader + 기존 자료, 새 reader + import 혼합 자료,
   구 reader + 혼합 자료의 실패 범위, 구 reader + 보존 자료의 복원 성공을 확인한다.
   구현 단계 소스 바이너리 probe와 실제 배포 이미지 gate를 구분해 기록한다.
5. 장애 원복은 publisher를 멈춘 승인 창에서 **구 G/R/F 이미지와 matching 기존
   projection/generation/raw를 함께** 복원한다. import KR 행이 섞인 schema 2를
   구 reader에 남겨 두면 파일 전체가 거부되어 US도 unknown이 된다. 복원 후 실제
   구 G/R/F로 읽어 KR 일반/특수일과 US 세션 기준값을 대조한다. 신규 원본은 지우지 않는다.

48시간 초과는 stale 경고, 7일 초과·held·해시/변환 불일치는 해당 import 범위 미확인이다.
파일이 그대로여도 시간 경과를 판독기가 평가하므로, stale 경고만 보고 주문 허용을
추정하지 않는다. `.sol-logs/CALIMP-P2-WTS/report.md`는 구현·격리 소스 시험 근거이며
운영 출고·재기동·이미지 UID 검증 완료를 뜻하지 않는다. — Codx

### CALIMP P3 producer 구현·출고 전 이행 조건 (2026-10-19)

P3의 `WTSCalendar.Start`와 기존 수동 갱신 API는 외부 import만 수행한다.
기동 시 및 매일 **06:30·07:30·12:00·18:00 KST**에 공개 manifest/연도 묶음을 받고,
매 성공 받기마다 `wts-calendar.json`을 원자 발행한다. manifest만 바뀐 경우도 포함한다.
기동 후 첫 받기·발행 성공 전에는 **5분 간격, 최대 12회** 재시도한다(더 이른 정시 우선).
수동 받기·발행 성공도 재시도를 종료한다. 상한 뒤에는 기존 정시 받기를 유지한다.
**출고 직후 받기 성공과 새 발행·calendar_reader ready를 확인한다. 실패 시 「외부 달력 지금 받기」
수동 버튼으로 재시도하고 성공 확인 전에는 전환 완료로 판정하지 않는다.**
Finnhub·공식 국장 수집 코드는 P4까지 남지만 자동·수동 경로에서 기동하지 않는다.
수동 버튼은 「외부 달력 지금 받기」이며 기존 운영자 인증·중복 실행 방지를 유지한다.

실패·sha 불일치는 이전 projection과 검증 묶음을 유지한다. 새 manifest의 held/stale는
연도 파일을 기다리기 전에 freshness에 반영하므로 기존 행이 있어도 즉시 철회된다.
공개 import 디렉터리 0755·파일 0644만 적용하며 shared 전체나 private 입력은 바꾸지 않는다.
검증된 받기·발행 시도 후 현재 `wts-calendar.json` 행과 그 문서의
`previous_import_bundles`(직전 발행의 모든 참조 SHA)의 **모든 참조 묶음**, `current.json` 묶음, 받은 시각 기준
**최근 3개 묶음**의 합집합만 보존한다. 현재 행과 직전 참조 목록은 같은 문서로 원자 교체한다.
참조 파일이 손상되면 정리를 중단한다.
같은 SHA 묶음 재사용은 원 `received.json` 시각을 유지하며 참조 중 묶음을 덮거나 삭제하지 않는다.
직전보다 오래된 출고 원복 세트는 자동 보존 대상이 아니다. **원복 기간 동안 필요한 projection과
그 안의 모든 참조 묶음·received.json·freshness·역사 파일을 자동 정리 경로 밖에 별도 보관**한다.
기존 P1 묶음 재사용 시에도 해당 공개 경로의 권한을 맞춘다. shared 상위 traverse 권한은 출고 전 확인한다.

동결 역사 정본은 저장소 `apps/open-trading-api/contracts/wts-calendar-history-frozen-20261019.json`
(SHA256 `1114e5a1e590fc97493699e1fa995c6dbf44b44d6da4e520678fbe4bc16f3419`)이다.
운영 산출 11,219행 중 **20251231 이하 9,029행 전부**를 상태·창·proof 원문 그대로 이관했다.
원 산출 SHA·공식 세대 ID·이관 시각은 파일의 `migration`에 기록되어 있다.
G/R/F 이미지의 `/app/contracts/`에 같은 파일을 포함하며, 새 발행 envelope의
`frozen_history_sha256`과 파일 SHA·현재 slot contract·행 전체 값을 Go/Rust에서 대조한다.
과거는 공식 수집 코드·generation/raw·기존 역사 파일 없이 판독된다. 2026 이후는 import다.
동결 파일 누락·해시 또는 계약 불일치 시 발행을 중단해 이전 발행본을 보존한다.
계약을 바꿀 때는 이관 판정 영향과 동결 파일 재승인 여부를 확인한다. 해시만 임의 교체하지 않는다.
이번 reader와 동결 파일을 갖춘 matching G/R/F가 필요하며, P2 구 reader가 새 동결 envelope를
판독한다고 가정하지 않는다. P3 reader는 기존 산출의 2026 역사 proof를 거부하므로
**기동 직후 새 받기·발행 성공**을 출고 필수 확인으로 둔다.

원복에는 런타임 스위치를 새로 두지 않는다. 이전 producer를 다시 쓰려면 승인 창에서
publisher를 정지하고, 전환 직전 보존한 **이전 gateway/core/feed 이미지 ID와 matching 자료**
(`wts-calendar.json`, 참조 official generation/raw, 동결 역사 파일·보고, 필요한 import archive/freshness)
를 함께 복원한다. 이전 이미지의 `Start→collectOnce→publish`가 기존 수집 producer다.
같은 P3 소스에서 수동으로 legacy 함수를 호출하거나 새 projection에 구 이미지만 씌우지 않는다.
새 import 원본은 별도 보존하며 삭제하지 않는다. 복원 후 세 서비스의 실제 판독·readiness·KR
일반/특수일·US 세션·주문 unknown 차단을 읽기 전용으로 대조한다. 실주문/주문 API는 사용하지 않는다.

이번 구현의 격리 소스 검사는 `.sol-logs/CALIMP-P3-WTS/report.md`, F1 이관 전수 비교·수리는
`.sol-logs/CALIMP-P3-WTS/report-f1.md`에 기록한다.
**실제 최종 이미지의 이행·원복, feed UID 65532 판독, history_cache 전체,
최종 validate-all --full 및 P2 출고**는 총괄의 출고 전 필수 게이트다. 운영 같은 generation의
실제 G/R/F 판독도 출고 단계에서 확인한다. 구현 검사로 운영 인수를 대체하지 않는다.

외부 연결은 gateway의 현재 네트워크에서 `raw.githubusercontent.com:443` 공개 manifest GET을
읽기 전용으로 확인했다. compose는 `mtd-wts-ls` 기본 bridge, 저장소 LS nft 정책은 8080/9443만
제한한다. 호스트 nft 전체 규칙 열람은 권한 부족으로 미확인이다. 방화벽·compose 변경은 없으며
현재 확인 결과 별도 허용 규칙 추가는 필요하지 않다. — Codx

## NXT 달력 게이트

NXT 달력은 외부 달력 가져오기로 `shared/wts-calendar.json`에 발행된다.
위 CALIMP P3 절차와 같은 데이터 루트·현재 reader 리비전의 응답으로 확인한다.

- Go `GET /api/system/status`의 `official_calendar`에서 `last_success`·`last_error`와
  `sources["nxt/<대상 연도>"]`의 `state: "verified"`·`last_success`를 확인한다.
  `held`·`stale`·실패 상태를 성공으로 판정하지 않는다.
- Go `GET /api/health`와 Rust `GET /health/ready`의 `calendar_reader`에서
  현재 reader의 건강·계약 정보와 `official_calendar.status: "ready"`를 확인한다.
  외부 가져오기 응답의 `stale`도 확인한다.
- 대상 거래일은 `GET /api/market-calendar?market=kr&venue=nxt&date=YYYYMMDD`로
  실제 판독 상태와 `official_schedule.schedule_admissible`을 확인한다.

폐기된 `nxt-cutover.json`·cutover 스크립트·watermark 재결속은 사용하지 않는다.
실제 응답·확인 시각·reader 리비전·대상 연도/거래일을 기록한다.

## W-A1 ④ writer receipt 공유 디렉터리 준비 (2026-09-21, 브랜치 w-a1-4 967d15a4 배포 전 필수)

- 계약(`w-a1-receipt-contract-draft-20260920.md` v0.6 §디렉터리): 호스트 `${SHARED_DATA_DIR:-./data/shared}/writer-authority/`를 **ls-market-feed에 rw, core-engine에 그 하위 디렉터리만 `:ro` overlay**로 마운트한다(compose 571행 core ro, 793행 feed rw). 공개 envelope/body 두 파일만 이 디렉터리에 발행되며 비공개 authority receipt·ledger는 feed 전용 경로에 남는다.
- 배포 전 준비: (1) 디렉터리 생성 `install -d -o 65532 -g 65532 -m 0755 "${SHARED_DATA_DIR:-./data/shared}/writer-authority"` — 계약대로 디렉터리 0755·파일 0644·소유 65532:65532(`LS_FEED_AUTHORITY_UID/GID`, compose 779-780행과 동일)이어야 feed가 쓰고 core가 읽는다. 이미 있으면 소유권·모드만 맞춘다. (2) `docker compose config`로 두 마운트 줄이 정확히 그 하위 경로인지와 core 쪽이 `:ro`인지 확인. (3) 기동 뒤 feed 로그에서 첫 receipt 발행(envelope·body 파일 생성·heartbeat 30초)과 core 로그의 계약 digest 게이트 통과(`EXPECTED_N17_CONTRACT_SHA256` 일치)를 확인한다. 불일치면 core는 `authority_unverified`로 fail-closed되며 기존 지표 계산은 계속된다(N16:278).
- 롤백: 마운트 두 줄을 제거해도 디렉터리는 남겨 두고(다음 배포에서 재사용), 파일 삭제는 feed 정지 뒤에만.

## LS 피드 UID 65532 전환 (2026-09-23 첫 배포 실측)

`ls-market-feed` 이미지는 `USER 65532:65532` 로 돈다(이전 운영본은 root). 전환 배포 전에 아래를 모두 준비한다. 하나라도 빠지면 피드가 기동 실패하거나 LS 연결 0 으로 남는다.
- `install -d -o 65532 -g 65532` 로 `data/ls-feed-authority`(0700)·`data/shared/writer-authority`(0755)·`data/shared/index-observations`(0700) 생성, `data/shared/last-known-quotes` 는 `chown -R 65532:65532`.
- 소켓 사건은 `data/shared/index-observations/socket-journal/socket-events-YYYYMMDD.jsonl`에 KST 날짜별로 남습니다. 피드 환경의 `LS_FEED_SOCKET_JOURNAL_DIR`, `LS_FEED_SOCKET_JOURNAL_DAYS`(기본 60일), `LS_FEED_SOCKET_JOURNAL_MAX_BYTES`(기본 67108864)를 조정할 수 있습니다. 한도 초과 시 오래된 날짜 파일부터 삭제합니다. `/health`의 `socket_journal`에서 경로, 마지막 오류와 이번 프로세스의 누락·기록 건수를 확인합니다. `registration_summary`는 쓰기 완료 시점의 전송 건수와 그때까지 도착한 응답을 담습니다. 후행 KIS 거절은 `registration_refused`에 개별 기록합니다.
  - `registration_summary.acknowledged_at_summary`는 해당 세대에서 요약 시점까지 수신한 성공 구독 ACK의 누계입니다. `disconnect.registered`는 끊김을 처음 관측한 시점의 구독 성공 ACK 수에서 해제 성공 ACK 수를 뺀 값입니다. LS 해제 전송이나 응답이 없는 해제는 이 값에 반영되지 않습니다. 중복·미수신·키 없는 ACK가 있을 수 있으므로 종목별 등록 상태는 이 값으로 확정하지 않습니다.
  - `close_code`와 KIS WebSocket의 `OPSP` 응답 코드를 보존합니다. `close_text`에는 인식한 종료 사유를 `session_in_use`, `subscribe_limit`, `full`로 기록하고, 다른 종료 문구는 `broker close reason withheld`로 표시합니다. `error`와 거절 `msg1`은 정해진 진단 문구로 기록합니다. KIS 접속키 발급 실패는 `error_class=kis_approval_failed`로 구분하며, HTTP 실패에는 숫자 상태를 함께 기록합니다.
  - `process_start`는 Redis URL과 writer authority 초기화가 끝난 뒤 기록됩니다. `read_gap_max_us`는 연속한 성공 읽기 기준이며, 마지막 수신 뒤 단절까지의 무수신 시간은 `at_unix_ms`와 `last_read_unix_ms`의 차이로 확인합니다.
- 새 피드 이미지로 `docker compose run --rm --no-deps ls-market-feed authority-init` 1회(일반 기동은 authority 가 없으면 fail-closed).
- coordinator 키 `data/secrets/ls-coordinator/ls-coordinator-market-feed.key` 를 피드가 읽게 **그룹만** 65532 로(`1000:65532 0640`). 증상: 피드 health `last_error_class=configuration`, `connected_shards=0`. 값은 출력하지 않는다.
- core 는 기동 복구에 약 3분 반이 걸린다(9/23 배포 실측). 예전 healthcheck 유예(`start_period` 10초)에서는 unhealthy 로 판정돼 의존 서비스가 `created` 로 남았다 — 그때는 core readiness 200 을 확인한 뒤 정본 배포를 다시 실행해 나머지를 올린다(설정이 같은 core 는 재생성되지 않는다).
- 코어 healthcheck `start_period` 는 300s(`x-healthcheck-core`, 2026-09-24) — 기동 복구 약 3분 30초 실측에 여유를 더한 값이다. api-gateway 는 코어 healthy 뒤에 뜨므로 `x-healthcheck-engine`(10s)을 그대로 쓴다.
- `validate-all --full` 은 이미지를 빌드하지 않는다. 배포 전 `--build-only` 로 빌드 실패를 먼저 드러낸다.

## LS 실시간 세션 예산 (2026-10-01 LS 유량제어, F1 A0-min)

- LS 는 10/1 부터 **앱키당 실시간 세션 3·세션당 구독 200(TR×종목)**. F2 ①~③의 `FEED_FILL_BUDGET_MODE=legacy`에서는 주문 키 피드 2세션·코어 체결 소켓 1세션, ④의 `f2`에서는 피드 3세션이다. 시스템 세션은 두 모드 모두 SC1/AS1을 먼저 등록한다. 추가 LS 키(#2~)의 피드 3세션 예산은 그대로다.
- 배포 뒤 확인: 피드 health 의 주문 키 세션 ≤ 3(`investor_shards` 는 0), `session_registrations` ≤ `session_subscription_budget`(195), `demand_overflow_symbols`(초과로 미구독된 종목 수), `demand_unknown_codes`, `demand_pending_removals`(다음 07:55 재접속 때 해제될 종목 수). #1의 `fill_notice` 등록 TR·상태·마지막 수신 시각과 코어 대사 로그도 함께 본다.
- 피드를 띄울 때 `LS_FEED_MARKETS`·`LS_FEED_OVERSEAS_UNIVERSE` 를 셸 env 로 덮지 않는다 — 새 피드에서 둘은 조회표 범위일 뿐이고, `LS_FEED_MARKETS=none` 이면 국장 관심종목을 찾지 못한다(9/23 응급처치 때 쓴 설정).
- `scripts/ls-socket-probe.py`는 피드를 멈춘 수동 점검 창에서만 쓴다. 호출자별 `flock`을 잡고 중앙 조정기 `/v2/ws-sessions`에 기동을 등록한 뒤, 상시 소유자와 공유하는 3세션 한도에서 슬롯을 예약한다. 소켓 close 완료 뒤 슬롯을 명시적으로 반환한다. 상한이 차면 사유와 점유 수를 출력하고 즉시 종료한다. 비정상 종료 뒤 재실행하면 이전 `boot_id`를 확인하고 새 `boot_id`로 교체해 해당 도구의 이전 점유를 정리한다.

### F2 체결통보 단일 전환·되돌리기

전환 전 격리 fixture로 피드 → Redis → 게이트웨이 SSE → 코어 왕복 3회와 재접속·07:55 재구성·하트비트 중단 시 `Closed` 뒤 REST 대사 복구를 확인한다. 실주문으로 검증하지 않는다. **순서 고정:**

1. **피드**를 `FEED_FILL_BUDGET_MODE=legacy`로 배포한다. 피드 health의 `fill_budget_mode=legacy`, LS 주문 키 한도 2, 한투 총 구독 예산 40과 `kis_order_key_wanted` 양보를 확인한다. F2-2/3의 LS SC1/AS1·한투 H0STCNI0/H0GSCNI0 등록 코드는 이 모드에도 있다. 코어 소켓이 한투 키를 점유하면 피드 한투 #1은 양보하므로 등록 공백은 REST 대사로 확인한다.
2. **게이트웨이**를 배포한다. `/internal/fills/stream`의 HMAC 인증, LS·한투 각각의 status 및 5초 hb, Redis `md:fill:status:*` 전달을 내부에서 확인한다.
3. **코어**를 `FILL_NOTICE_SOURCE=gateway`로 배포한다. 두 공급자의 SSE 등록·hb, 소켓 미개방과 `Closed` 시 supervisor 재접속·15초 REST 대사를 확인한다. 코어 한투 소켓 해제 뒤 피드는 다음 재접속에서 `kis:0`을 되찾아 통보를 등록한다.
4. **피드 설정**을 `FEED_FILL_BUDGET_MODE=f2`로 바꾸고 재기동한다. health의 모드, LS 주문 키 3세션, 한투 #1 종목 예산 38·통보 2·호가 예약 1, 양보 해제, 두 공급자의 등록·마지막 수신 시각을 확인한다. 추가 한투 키(#2~)는 총 40칸이다. 첫 실전 잡 날 키 현황과 코어 REST 대사 로그를 관찰한다.

**되돌리기는 ④→③ 역순:** 먼저 피드를 `legacy`로 재기동해 LS 피드 세션 ≤2, 한투 양보 복원, 코어 gateway SSE의 상태·REST 대사를 확인한다. 그 다음 코어를 `FILL_NOTICE_SOURCE=socket`으로 재기동해 소켓 등록과 대사를 확인한다. 게이트웨이·피드의 선행 배포분을 되돌릴 필요가 있으면 코어 소켓 확인 뒤 ②→① 순으로 진행한다. 피드가 `f2`인 동안 코어 소켓 모드를 켜지 않는다.

## F1 A1 배포 (2026-09-24~)

- **스크리너 컨테이너 정리**: A1 부터 compose 에 `market-screener` 가 없다. `deploy-compose.sh` 는 `--remove-orphans` 를 쓰지 않으므로 배포 뒤 옛 컨테이너가 남는다. 배포·확인 뒤 `docker stop mytradingdesk-market-screener-1 && docker rm mytradingdesk-market-screener-1` 로 지운다(이미지는 남겨도 된다). Redis 의 `md:screener:*` 키는 소비자가 없어 TTL 없이 남아도 무해하지만 정리하려면 `DEL md:screener:candidates md:screener:metadata`.
- **체결통보는 주문 키 전용(9/24 사용자 결정)**: 체결통보는 주문을 낸 키로만 온다 — 한투는 HTS ID 짝 앱키에서만 등록된다(다른 키로 등록하면 `OPSP0017` 후 연결 종료, 9/24 실측), LS 는 계좌에 묶인 앱키라 구독 키의 SC1/AS1 은 다른 계좌 체결이다. F2 전환 뒤 피드의 LS #1 시스템 세션에 SC1/AS1, 한투 #1 세션에 H0STCNI0/H0GSCNI0를 등록한다. 코어는 게이트웨이 내부 SSE를 소비한다. 분리 P2-①부터 추가 구독 키 입력은 받지 않는다.
- LS 는 SC1 만으로 국내 통보 정상, AS1 은 해외 권한 필요. AS1 등록이 거절되면 키 현황의 AS1 `unavailable`·`rsp_cd`를 확인하고 미장 잡은 `Closed`와 15초 REST 대사를 유지한다.
- **LS 단일 키 입력(P2-①)**: `LS_PROD_APP`·`LS_PROD_SEC` 한 쌍만 코디네이터에 전달한다(WTS-KEY-FILES부터 환경변수가 아니라 `data/secrets/ls-coordinator/credentials/ls-prod-{app,sec}` 파일, `deploy-compose.sh`가 `.env`에서 옮기고 값 없는 파일 지문 라벨이 바뀐 서비스만 compose가 재생성). `deploy-compose.sh`는 materializer를 모든 `compose up`보다 먼저 실행하므로 새 secrets 디렉터리는 실행자 소유로 생긴다. 맨 `docker compose up`을 먼저 돌려 docker가 root 소유로 만들어 둔 디렉터리면 materializer가 권한 오류로 compose 전에 멈추니 `sudo chown`으로 실행자 소유로 돌린 뒤 다시 배포한다. 폐기된 `LS_WS_APP/SEC/NAME_1~3` 입력은 env 계약 검사가 거절하며 core는 LS 앱키를 받지 않고(`env_file` 제거, LS REST는 중앙 egress 전용) 계좌 식별만 `ls-prod-account` 소유자 파일로 읽는다. 키의 전체 세션 한도 3과 legacy 피드2·코어1 / f2 피드3 배분은 유지한다.
- 확인: 시스템 현황 '실시간 키 현황'에서 단일 PROD의 세션 ≤ 3, 세션별 등록 ≤ 195(+ 데스크 호가 예약 5), 주문 키의 SC1/AS1 등록·마지막 수신 시각.

## F1 B 한투 실시간 키 (2026-09-24~)

- **입력(P2-①)**: `KIS_PROD_APP`·`KIS_PROD_SEC` 한 쌍만 사용한다. 피드는 Compose의 `KIS_ORDER_APP`·`KIS_ORDER_SEC` 별칭으로 approval_key를 발급하고 `KIS_HTS_ID`로 단일 `kis:0` 세션의 체결통보를 등록한다. 폐기된 `KIS_WS_APP/SEC/NAME_1~3` 입력은 env 계약 검사가 거절하며 core는 `env_file` 없이 `data/secrets/core-engine/` 의 소유자 파일 9개(`kis-prod-app`·`kis-prod-sec`·`kis-hts-id`·`kis-prod-account`·`kis-user-agent`·`ls-prod-account`·`kiwoom-prod-account`·`kiwoom-prod-app-key`·`kiwoom-prod-secret-key`)로 읽는다(피드는 UID 65532라 env 별칭 유지). 계좌번호·HTS ID는 상태 화면·로그에 노출하지 않는다.
- **한도(2026-09-24 실측)**: 세션당 **41건**(42번째부터 `OPSP0008 MAX SUBSCRIBE OVER`), 앱키당 세션 **1개**. 단일 PROD는 통보 2건·데스크 호가 1칸을 빼고 종목 구독 38건을 쓴다. 기존 legacy 양보·f2 전환 조건은 유지한다.
- **전환 인계**: 기존 폐기 번호 키 env 항목과 owner 파일 정리는 분리 P7/P8에서 수행한다. REST 풀 코드 자체는 P4에서 캔들 핸들러와 함께 제거한다.
- **데스크 호가**: 게이트웨이가 `data/shared/market-feed/desk-orderbook-demand.json`(90초 만료)에 데스크가 연 호가 종목을 적고, 세션마다 예약칸(LS 5·한투 1)을 가장 최근에 연 종목의 호가에 쓴다(화면 '데스크 호가(예약칸)'). 데스크가 닫히면 그 호가만 해제한다.

## LS 호가 방식 B·등록 단위 해제·IP 등록 속도 (2026-09-24 사용자 결정)

- **호가**: LS 도 한투처럼 실전 봇 종목만 호가를 늘 받고, 나머지는 체결 1칸이다. 데스크에서 연 종목은 세션 예약칸(5)으로 호가를 붙인다. 세션당 계획 예산 195.
- **등록 단위 해제**: 수요에서 빠지거나 다른 키로 옮긴 종목, 끝난 데스크 호가, 실전 봇이 멈춘 종목의 호가는 재접속 없이 한 건씩 해제한다(LS `tr_type 4`, 한투 `tr_type 2`). 체결 해제는 그 영수증을 은퇴시키고, 해제 뒤 늦게 온 프레임은 버린다(`releasedFrames`). 옮길 키의 세션이 아직 없으면 다음 재접속 때 옮긴다.
- **IP 등록 속도**: LS 공지(2025-03-17) — 실시간 등록은 **공인 IP 단위 초당 100회**, 넘으면 1초 거부. 피드의 모든 LS 세션이 등록·해제를 초당 80회로 나눠 쓴다(`registrationPacer`).
- **배정**: LS 키가 먼저 찬다. 한투 키는 LS 가 다 찬 뒤의 종목과 사용자가 옮긴 종목만 받는다. 한투 미장은 주간거래(ET 20:00–04:00)면 R+BAQ/BAY/BAA, 그 밖에는 D+NAS/NYS/AMS 로 구독하고, 경계에서 그 한투 세션만 재접속해 바꾼다(피드 로그 `US session phase changed`). 미국은 모든 구간 무료(9/24 공식 문서). 미장 호가는 공식 문서상 무료 10호가(나스닥 마켓센터 호가, 2026-09-24 API 전체문서 엑셀 확인).
- **접속 경계**: 피드의 한투 실시간·접속키 발급은 직접 호출 허용 목록에 포함된다. 키 소유 범위와 세션 예산을 유지한다.
- 확인: '실시간 키 현황'에서 한투 #1이 `활성`·세션 ≤ 1·통보 H0STCNI0/H0GSCNI0 등록·종목 예산 38(+통보 2·데스크 1), 다른 키는 예산 40(+데스크 1)인지 확인한다. 한투로 받는 종목의 `md:last:*` 에 `source=kis`, 분봉에 `source=kis_realtime_capture`. approval 실패는 피드 로그 `kis approval unavailable: http <code>`(본문·키 없음).

## SWEEP 통합 후보 출고 조건 (2026-10-21, SW-P19)

근거 원장: `docs/jobs/todo/sweep-20261020/orders/cross-requests.md`, 재판정 `int/cross-status-v2.md`. 이 절은 출고 승인과 별개의 조건 목록이며 실행 권한을 주지 않는다.

**포트폴리오 NAV 기준 v3는 앞으로만 가는 변경이다.** 첫 v3 저장 뒤 옛 바이너리로 되돌리면 옛 바이너리가 v3 파일을 읽지 못한다. 코드 SW-P15-F4(`9f80c15e`)와 P2 포트폴리오 소스 변경(`ed3461e7`·`1122784d`·`f2cf5ba5`·`30466519`·`eca254e7`)은 같은 후보·같은 출고로만 나간다. 출고 기록부에 **실제 적용 시각**과 **계좌별 첫 v3 저장 날짜**를 남긴다. 키움 포트폴리오 현금은 원래 `d2_entra` 라 키움 항목은 NAV 계단을 만들지 않는다(총괄 전제 정정, Opus C1). 출고일 전 계좌 경계가 1회 생기므로 1M·YTD 는 새 구간이 찰 때까지 null 일 수 있다(N8, 화면 표기는 통합 브라우저 점검 대상). v3 안에서 이후 현금 정의를 바꾸는 일은 자동 검출되지 않으므로, 바꿀 때마다 NAV 기준 버전을 올린다(N7).

같은 후보로만 출고하는 묶음 — 하나라도 빠지면 출고하지 않는다.

| 묶음 | 구성 | 빠지면 |
|---|---|---|
| 계좌 현금 | P2 F5~F8(`dd288744`·`30466519`·`eca254e7`·`5903f95d`) + 포트폴리오 소스(위 5개 중 `ed3461e7`·`1122784d`·`f2cf5ba5`) + P4 F4·F5(`81c92a17`·`9957c76c`) + P15-F4(`9f80c15e`) | P2-F8 없이 P4 만 나가면 한투·키움 국내 매입 기준 매수가 전부 「계좌 미확인」으로 막히고(안전 방향), 옛 게이트웨이와 붙어도 같다. 미결제 매수 대금 이중 계산(sizing.rs 분모)은 P4-F4 가 빠지면 보유 한도 초과 추가 매수 위험으로 차단 사유 |
| 비용 설정 | P6(`3b38b317`) + P22 F2·F3·F4(`93d319e9`·`15c35a7c`·`ce5667ce`) | 서버만 F3 이전이면 직접 입력 표시·복원이 사라진다 |
| AI 분석 | P21 화면 + P23-F2·F3 서버(`46d12a84`·`5a23feb5`) | 화면(client_request_id 송신)만 먼저 나가면 운영 tradingagents 의 `extra="forbid"` 때문에 생성 요청이 전부 422. 서버를 먼저 또는 같은 후보로 |
| 일봉 종가 표시 | P5 + P12 + P27 | daily_close_full 「일봉 종가 · 날짜」 표시를 통합 브라우저로 확인 |

**출고 전 읽기 전용 게이트**: 운영 저장 전략 중 「candle_reference last_closed·forming + candle_offset_bars `$` 참조」 조건 보유 여부를 읽기 전용으로 검색한다(SW-P16-F10 이 지문 1부류를 바꿨다. 해당 YAML 은 재저장하면 지문이 일치한다). 운영 파일 경로·자격을 추측해 읽지 않는다.

**출고 뒤 관측 항목** — 코드만으로 확정할 수 없어 출고 기록부에 결과를 남긴다.

- LS 국내 종목 구성 `t9945`: 출고 전 운영 원장 14,382건 중 500 이 14,341건(원인 경로 오기, 수리됨). 출고 뒤 성공과 NXT 종목 구성 갱신을 확인한다.
- LS `g3104` 종목 없음 응답: 없는 티커(예 `q=ZZZQ`)를 1회 검색해 실제 응답 형태를 관측한다. 그때까지 없는 티커는 매번 partial 이다. 관측 결과로 「종목 없음」 확정 여부를 정한다.
- LS 주문 거절 코드와 성공 코드: 공식 응답코드표에 없는 거절 코드(`03181` 외 전부)와 LS coordinator 4xx 는 현재 결과 미확정(잠금)으로 보인다. 주식 정정 성공 코드 `00131`·`00132` 가 성공 목록에 없어 성공 정정이 미확정으로 보일 수 있으므로 실응답으로 확인한다.
- LS 국내 주문일: `t0425` 에 주문일 필드가 없어 조회 장부일을 쓴다. 자정 직후~장부 전환 전 조회에서 전날 주문에 오늘 날짜가 붙을 수 있다(대사는 날짜에 결속하지 않아 안전). 운영 자정 경계를 1회 관측한다.
- 피드 writer 이상 시 readiness 503: 출고 뒤 unhealthy 와 시스템 현황 표시를 운영 인수에서 확인한다. 한투 데스크 종목 전환이 잦을 때의 유량 한도는 미확인이다.
- 뉴욕 16:10 저장과 브로커 조회 가능 시각의 관계: 간헐 미조회는 운영 조회 로그로 판별한다(코드만으로 원인 확정 불가).

- (SW-INT2 A N-F2-2) 워치봇 작업 저장 파일에 금액 null 이 생길 수 있음 — 이 후보 적용 뒤 옛 바이너리로 되돌리면 그 파일을 읽지 못함(앞으로만 가는 변경). NAV v3 와 함께 출고 기록부에 「되돌림 불가」로 적을 것.

**시세 구독 종목 env 고정 목록 제거(SW-FEEDSYM, 2026-10-22 통합 `4ed2d348`)** — 출고 승인 때 함께 처리한다.

- 운영 `.env` 에서 `LS_FEED_OVERSEAS_SYMBOLS` 줄을 지운다(사용자 승인 필요, 값은 열람·출력하지 않는다). 남겨 두면 피드는 읽지 않지만 env 계약 검사(루트 128키)가 실패한다. 지운 뒤 `scripts/verify-env-contracts.py --check` 를 운영 `.env` 로 다시 실행한다.
- 미장 구독은 data 하위 관심종목·봇·데스크 수요만으로 정해진다. 거래소는 미장 마스터(`/app/data/shared/catalog/us/symbols.json`)가 정하고, 마스터를 못 읽으면 사용자가 저장한 거래소만 쓴다. 거래소가 없거나 모르는 종목은 구독하지 않고 미확인으로 센다(NAS 추측 없음).
- 출고 전 확인: 운영 미장 마스터 파일 존재와 갱신 시각(읽기만). 파일이 없으면 core 기동 때 한 번 자동으로 받고(정기 주기 없음), 화면에서는 데스크 설정 「마스터파일 수집/갱신」이 국내와 함께 갱신한다(`POST /api/symbols/us/collect`). 외부 다운로드가 막힌 설치에서는 기존 목록 없이 미확인으로 남는다.
- 출고 뒤 관측: 시스템 현황 실시간 키 패널의 「미장 종목 마스터 없음」·「미확인 미장 N종목」(첫 계획 전에는 표시 없음이 정상), 피드 상태 `us_manifest_loaded`·`demand_unknown_overseas`. LS 계좌 뉴욕(81) 보유·키움 미장 보유/미체결/이력 거래소는 명세상 구분 근거가 없어 「거래소 미확인」으로 보이는 것이 정상이다.

## 장후 표시 프로토콜 — 게이트웨이·화면 같은 revision (G4UI, 2026-11-13)

국장 일봉 장후 보기는 게이트웨이의 장후 표시 프로토콜 2(daily-candles 최상위 `after_display_protocol`·`boot_id`, 날짜별 `answer_version`·`after_obs`, 확인 창구 `GET /api/markets/realtime/after-display/protocol`)를 쓴다.

- 지원 조합은 게이트웨이와 화면(프런트 이미지)이 **같은 revision** 인 출고뿐이다. 한쪽만 롤백하거나 섞이면 장후 보기는 정규장 값만 그리고 「서버 버전이 달라 장후 값을 표시하지 않음」을 띄운다 — 결함이 아니라 미지원 조합의 표시다.
- 활성 기동은 화면의 확인 창구 조회가 정한다. 기동 세대 파일은 없다(복원·보존 조건 없음). 게이트웨이를 다시 띄우면 새 `boot_id` 가 생기고, 열린 화면은 다음 확인에서 새 기동으로 넘어간다.
- 확인 창구는 `Cache-Control: no-store` 다. 앞단 프록시·CDN 에 캐시 규칙을 추가하지 않는다.
- 게이트웨이는 다중 프로세스 교대 응답을 지원하지 않는다(단일 서비스 가정).
- 코어의 장후 창 보관분 재사용 경로는 원천 자료가 이미 채택된 답보다 새롭다는 보장이 없다(N22 전, 열린 시각 포함). 게이트웨이 번호는 게이트웨이가 채택한 순서만 나타낸다.

## 장애·완료

컨테이너의 `.State.ExitCode`만으로 종료 원인을 확정하지 않는다. 현재 상태·restart count·OOMKilled·관련 로그를 대조한다. 광범위한 재시작/롤백 전에 승인된 복구 범위와 이미지·데이터 호환성을 확인한다. 운영 상태 변경이나 원장 수리를 검수 실험에 끼워 넣지 않는다.
완료 보고에는 대상 제품 revision·서비스, 이미지/컨테이너 일치, 설정 확인, readiness, NXT 실제 명령 결과, 초기 실패와 재개 결과, 미완료 운영 관측을 구분한다. “아무도 실행하지 않는 경로는 아무도 검증하지 않는다.”

## 이번 WTS 묶음 출고 시 확인 (2026-10-25)

`25972166`까지의 코드에 대한 출고 확인 목록이다. 이번 문서 작업은 아래 운영 변경을 실행하지 않았다. 승인된 출고 담당이 실제 시각·결과를 기록한다.

- **AUTH 준비:** `access.conf`(`ACCESS_MODE`·`PUBLIC_ORIGIN`)·운영자 비밀 파일·(`domain`이면) 외부 리버스 프록시·입구 전환은 위 「AUTH 출고 — 첫 로그인 인수」를 따른다. 이미 있는 절차를 재실행 완료로 읽지 않는다.
- **환경 이름 정합:** 승인된 운영 설정 정리 때 `LS_FEED_OVERSEAS_SYMBOLS`와 `KIS_TOKEN_DIR`의 남은 줄을 삭제하고 AUTH의 옛 `WTS_PUBLIC_ORIGIN`·`WEB_GATEWAY_PORT` 제거(`access.conf`로 이전)를 포함한 현행 env 계약(루트 129키)과 대조한다. 값은 출력하지 않는다. core의 env_file 입력 변경에 따른 재생성은 같은 출고 창에서 계획한다.
- **KRX 확정 시각:** `CANDLE_UPDATE_AT`·`CANDLE_UPDATE_AT_KRX`의 설정 여부·실효 시각을 값 없는 판정으로 확인한다. 코드 기본값과 하한은 20:10이며 옛 16:10 설정은 20:10으로 올려 쓰고 기동 때 경고한다. 불필요한 옛 override의 삭제·변경은 승인 범위에서만 한다. 국장 지수는 자체 정규장 종료+40분이다.
- **옛 history-cache:** 과거 16:10 규칙으로 저장된 KRX D/W/M/Y에는 부분 거래량이 남을 수 있다. 코어 `history_cache`는 읽을 때 마지막 두 확정 봉만 재확인한다. 필요 시 국장 일봉 이상 캐시의 1회 비우기 범위·백업·재조회 영향을 제시해 승인받고 실행 결과를 남긴다. 다른 저장소의 candle-store 재수집 명령을 쓰지 않는다.
- **워치봇 초기화:** 사용자 10/22 지시에 따라 출고 때 core를 정지한 상태에서 워치봇 작업·상태 데이터의 정확한 경로를 확인하고 백업한 뒤 비운다. core 데이터 전체나 다른 원장을 지우지 않는다. 기동 뒤 작업·상태가 빈 상태인지 확인한다. 옛 화면이 미리 채운 비용 값의 자동 이행은 만들지 않는다.
- **매수 관문·관측:** NX/UN 실전 신규 매수는 장중 실측 전까지 차단을 유지한다. 주문 없이 `review-AU-W-GATE-opus.md`의 VI 키·MKO 프레임 실측 계획을 인수한다. MKO 수신 빈도·재기동 걸쇠 복원·kis:0 종목 용량 29와 초과 구독은 backlog의 살아 있는 후속이다. 오래된 LS 행은 현재 판독기가 출처·오늘 날짜로 거르며 이 문서 작업에서 Redis를 정리하지 않았다.
- **비용 호환:** 비용 미입력을 null로 저장한 작업은 옛 바이너리에서 0으로 굳을 수 있으므로 되돌림 후보의 읽기·쓰기 호환을 먼저 확인한다. 위 초기화와 함께 실제 남길 작업·백업 범위를 확정한다.

예전 「국장 일봉 복구 배포(KR-1~KR-6)」의 candle-store CSV·`CANDLE_UPDATE_WINDOW_DAYS_D=60` 수동 실행은 분리 이전 절차다. 현재 WTS 출고 명령으로 사용하지 않는다. 현행 캐시 계약은 [시스템 현황 운영자 runbook](open-trading-api/system-status-operator-runbook.md#국장-일봉-확정--wts-history_cache)에 있다.

## WF-2 원장 pending 인수

`deploy-compose.sh --verify`는 실행 상태·revision 확인이며 readiness 검사가 아니다.
core `/health/ready` 및 gateway `/health/ready`·`/api/health` 응답을 별도로 보존한다.
core의 `series_ledger.pending_count`와 `pending_reasons`(사유별 좌표 수)를 함께 기록한다.
검증된 좌표 한정 pending은 다른 readiness 조건이 정상이면 HTTP 200·최상위
`status:"ready"`를 유지한다. 이는 pending 0건이나 전체 원장 정상의 증거가 아니다.
게이트웨이는 해당 상세를 `upstream`의 `name:"rust"` 항목 `payload.series_ledger`에 전달한다.

인수자는 pending 좌표·사유 로그와 보존된 WAL·descriptor·canonical·proof·receipt를
대조하여 건별 후속·담당을 기록한다. pending 좌표는 성공 coverage·완료 증명·다음
PREPARE가 거절되며, 정상 좌표 진행 여부를 별도로 확인한다. 제한 접근 redo가
APPLIED까지 완료되면 개수·사유가 갱신된다. descriptor/page 범위 불명은
`failure_scope:"scope_unresolved"`, owner·ACTIVE/root·공개 내구성·열거 실패는
`failure_scope:"global_trust"`로 전역 not_ready·쓰기 보류한다. 해당 보류는 명시
inspect/복구·재기동으로 경계를 재확인하기 전 임의로 해제하지 않는다.

최종 통합 게이트에서 승인된 운영 복제본을 `--network none`으로 기동해 readiness·pending
인수와 compose 의존 서비스 기동을 확인한다. 합성 fixture/HTTP 테스트 결과로 이 실기동을
대체하지 않는다. 운영 데이터·Docker 접근이 금지된 구현 잡은 이를 필수 이월로 보고한다.
— Codx

## LS 호스트 방화벽 제거 이행 (FW-REMOVE)

2026-10-19 결정으로 LS 전용 nft 정책·설치 unit·상태 파일 관문을 제거했다. 새 호스트에는 설치하지 않는다. 증권사 직접 호출은 `project-contracts.md`의 허용 서비스, 키 파일 마운트 범위, `tests/architecture/broker_direct_call_contracts.py`와 기존 LS 단일 창구 계약으로 검사한다.

기존 호스트는 **장외 유지보수 창 한 번에 아래 순서를 연속 수행**한다. 이 절은 출고 담당을 위한 절차이며 실제 이행 완료 기록이 아니다. 검수·감사·출고 승인을 먼저 회수한다.

설치된 refresh unit은 주 저장소 checkout의 `scripts/enforce-ls-egress-firewall.sh --apply`를 직접 실행한다. 따라서 **main checkout에 제거 커밋을 반영하는 순간 스크립트가 없어져 갱신이 실패**한다. 아래에서는 그 전에 갱신을 명시적으로 멈춘다. 구 coordinator는 마지막 검증 상태의 신선도 **180초가 지나면 OAuth·REST·WS token 발급을 닫는다**. 상태/identity 불일치가 있으면 더 일찍 닫힐 수 있다. 타이머 정지부터 새 coordinator 출고 및 실제 LS 조회 성공까지를 LS 중단 가능 창으로 잡고, main 반영·이미지 빌드 시간도 포함한다. 무중단 이행이나 180초의 가용성을 보장하지 않는다.

1. **타이머·서비스 정지·비활성화.** WTS unit의 설치 위치·drop-in·활성 alert 인스턴스를 확인해 기록한 뒤 다음 명령을 실행한다. 다른 저장소의 unit은 건드리지 않는다.

   ```bash
   sudo systemctl disable --now mytradingdesk-ls-egress-refresh.timer
   sudo systemctl disable --now mytradingdesk-ls-egress-refresh.service mytradingdesk-ls-egress-bootstrap.service
   sudo systemctl stop 'mytradingdesk-ls-egress-alert@*.service'
   sudo systemctl disable mytradingdesk-ls-egress-alert@.service
   ```

   refresh/bootstrap의 `ActiveState=inactive`, `MainPID=0`과 예약된 restart/job 부재, timer 비활성화를 확인한다. alert template은 static일 수 있으며 실행 중인 인스턴스를 먼저 정지한다. unit이 이미 없는 경우만 기록하고 생략하며, 다른 명령 실패는 해소한 뒤 진행한다. 설치본을 삭제하고 systemd를 다시 읽힌다(저장소 파일 삭제만으로 설치본은 없어지지 않는다).

   ```bash
   sudo rm -f /etc/systemd/system/mytradingdesk-ls-egress-refresh.timer \
     /etc/systemd/system/mytradingdesk-ls-egress-refresh.service \
     /etc/systemd/system/mytradingdesk-ls-egress-bootstrap.service \
     /etc/systemd/system/mytradingdesk-ls-egress-alert@.service
   sudo systemctl daemon-reload
   ```

   별도 위치의 설치본·이 네 unit 전용 drop-in·enable symlink가 있으면 기록한 **정확한 경로만** 정리하고 `daemon-reload`를 다시 한다. `systemctl list-unit-files 'mytradingdesk-ls-egress-*'` 및 `list-units --all`로 활성/enable된 설치본이 남지 않았는지 확인한다. 과거 failed 상태는 실행 증거가 아니므로 현재 PID/job과 구분한다.

2. **WTS nft table 삭제.** refresh 실행이 완전히 끝난 다음 `sudo nft delete table inet mtd_ls_egress`를 실행한다. 이미 부재한 경우는 조회 결과로 확인하고 생략한다. `sudo nft list tables`에서 해당 table 부재를 확인하고 종전 refresh 주기(60초)가 지난 뒤에도 재생성되지 않아야 한다. table을 남겨 두면 재생성 컨테이너의 IP가 옛 허용 IP와 달라져 **새 coordinator가 healthy여도 커널에서 LS가 차단**될 수 있다. 전역 ruleset flush 및 캔들 저장소 table/unit 변경은 금지한다.
3. **main 반영.** 승인된 고정 후보를 주 저장소 main checkout에 반영한다. 1·2단계가 끝나기 전에 checkout을 바꾸지 않는다. 이 시점부터 삭제된 갱신 스크립트를 재실행하려 하지 않는다.
4. **출고.** 위 「정본 실행 경로」의 `--check` → `--build-only`(exit 0) → 기본 출고 → `--verify`를 따른다. coordinator/core/feed의 새 revision·readiness 및 `bash scripts/verify-ls-egress-runtime.sh` 자격 소유 게이트를 확인한다. 실패하면 이미 중단된 LS 상태와 실패 단계를 기록하고 승인된 복구 절차로 재개한다.
5. **LS 실제 조회 1건 확인.** table 부재와 새 revision을 확인한 뒤 [시스템 현황 운영 런북](open-trading-api/system-status-operator-runbook.md#자격증명-수동-검증)의 **LS 수동 검증을 한 번** 실행한다. 기존 gateway `validateOperatorCredential("ls")`는 coordinator를 통해 `t1102`/`005930` 읽기 조회를 실제 발신한다. 이번 실행의 시각·성공 판정과 coordinator의 해당 TR terminal/실제 발신 증거를 함께 기록한다. 이전 성공 시각, 캐시 화면, HTTP health/healthy만으로 인수하지 않는다. 실패하거나 실제 발신을 확인하지 못하면 이행 미완료다. 주문 호출·토큰/키/응답 비밀값 출력은 하지 않는다.

잔여 `ls-egress-firewall.state.json`·동명 `.lock`·`ls-egress-unknown-endpoints.jsonl`은 새 coordinator의 입력이 아니다. 구 unit의 경로 override와 실제 mount를 대조해 WTS 파일을 식별하고, 롤백 보존 기간에는 폐기 상태/관측 이력으로 남긴다. 이후 별도 정리 시 이 파일만 대상으로 하며 **같은 repair-ledger의 전송·주문 원장과 volume은 유지**한다. 구 `LS_EGRESS_FIREWALL_STATE_*` 설정이 외부 override에 남아 있어도 새 코드는 읽지 않는다. override 정리는 소유 경로를 확인해 처리한다.

Compose default 네트워크와 bridge `mtd-wts-ls`는 유지한다. table 제거를 이유로 network prune·네트워크 재생성·Docker 재시작을 하지 않는다. 구 버전으로 롤백할 때는 보존한 구 스크립트·unit·정책·refresh를 먼저 복원하고, **현재 컨테이너 identity로 새 검증 상태를 만든 뒤** 구 coordinator를 기동한다. 남은 오래된 상태 파일을 ready 증거로 재사용하지 않는다. 일반 healthy 대기는 배포 스크립트에 계속 남아 있다.

— Codx

## 실전 주문 설정

`WTS_LIVE_ORDERS_ENABLED=false`가 기본입니다. 키를 등록해도 실전 계좌의 신규·예약 주문, 정정·취소와 워치봇 실전 시작은 차단됩니다. 조회·주문 점검·워치봇 모의실행은 사용할 수 있습니다. 실제 계좌로 주문하려면 실행 환경의 `.env`에서 `WTS_LIVE_ORDERS_ENABLED=true`로 명시하고 api-gateway와 core-engine에 같은 값을 전달해 다시 기동하세요. **켜면 실제 주문이 가능합니다.** 주문 패널의 건별 실전 주문 동의도 필요합니다. 끄면 취소도 차단되므로 미체결 주문을 먼저 확인하세요.
