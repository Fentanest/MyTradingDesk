# 공개 저장소 설치·배포 안내

이 문서는 공개 저장소를 클론한 사람이 스택을 설치·갱신할 때 필요한 절차만 모은 것입니다. 전체 설치 순서는 루트 [README](../README.md)를 따르세요.

## 배포 명령

저장소 루트에서 실행합니다. 각 명령의 종료 코드를 확인하세요.

```bash
bash scripts/deploy-compose.sh --check       # 계약·Compose 해석 확인
bash scripts/deploy-compose.sh --build-only  # 이미지 빌드만(기동 없음). exit 0 을 확인한 뒤 다음으로
bash scripts/deploy-compose.sh               # 빌드 + coordinator 준비 확인 후 순서대로 기동
bash scripts/deploy-compose.sh --verify      # 이미지·실행 컨테이너 revision 이 저장소 HEAD 와 같은지 확인
```

- 기본 실행은 `ls-coordinator`를 먼저 교체하고 준비 상태가 healthy 인 뒤 나머지를 교체합니다. 이 순서를 `docker compose up -d --no-deps`로 손수 대체하지 마세요.
- 스크립트는 클론한 저장소의 Git HEAD 로 이미지를 빌드하고 이미지·컨테이너의 OCI revision 라벨이 HEAD 와 같은지 검사합니다. 그래서 **압축 파일 풀기가 아니라 Git 클론**이어야 하며, 빌드 입력을 커밋하지 않고 고치면 거부됩니다.
- `core-engine`은 기동 때 원장 복구에 수 분(데이터가 많으면 약 10분)이 걸립니다. 첫 실행이 시간 초과로 실패해도 `core-engine`이 healthy 가 될 때까지 기다린 뒤 같은 명령을 다시 실행하면 나머지 서비스가 올라옵니다(설정이 같은 서비스는 재생성되지 않습니다).

## 시세 피드(UID 65532) 최초 준비

`ls-market-feed`는 UID/GID 65532 로 실행됩니다. 일반 기동 전에 1회 아래를 모두 준비해야 합니다. 하나라도 빠지면 피드가 기동 실패하거나 연결이 0 으로 남습니다(증상: 피드 health 의 `last_error_class=configuration`, `connected_shards=0`).

- `data/ls-feed-authority`(0700), `data/shared/writer-authority`(0755), `data/shared/index-observations`(0700)을 65532:65532 소유로 만들고 `data/shared/last-known-quotes`는 `chown -R 65532:65532`.
- 피드는 기존 index-observations 볼륨 아래 `socket-journal/`을 0700으로 만들고 LS·KIS 소켓 사건을 KST 날짜별 JSONL로 보존합니다. 기본 한도는 오늘을 포함한 60일과 합계 64 MiB입니다.
- 새 피드 이미지로 `docker compose run --rm --no-deps ls-market-feed authority-init`을 1회 실행(일반 기동은 authority 가 없으면 실패).
- coordinator 키 `ls-coordinator-market-feed.key`는 **그룹만** 65532 로 바꾸고 모드 0640.

정확한 명령(경로를 `.env`로 바꾼 경우 포함)은 README 4단계에 있습니다. 키 값은 출력하지 마세요.

## 웹 입구와 첫 로그인

- 접속 방식은 `data/web-access/access.conf`(`ACCESS_MODE=lan|domain`, `PUBLIC_ORIGIN`; 예시 `config/web-access.example.conf`)로 정하고 `python3 scripts/configure-web-access.py --check` 후 `--apply`로 반영합니다. `domain`은 외부 HTTPS 프록시(NPM 등)가 Docker 망 `mtd-wts-web-proxy`의 `http://wts-web-gateway:8080`으로 전달하며 호스트 포트를 열지 않고, `lan`은 선택한 사설 IP의 평문 HTTP입니다. 상세·위험 고지·전환·복구는 [WTS 웹 접속 안내](wts-web-access.md)를 따릅니다.
- 프록시는 WebSocket 업그레이드를 허용하고, SSE 에 버퍼링·짧은 타임아웃을 두지 말며, `proxy_set_header Host $http_host;`(NPM 기본 `$host`는 비기본 포트를 제거해 403)와 Origin·Cookie 전달을 설정해야 합니다.
- 옛 `.env`의 `WTS_PUBLIC_ORIGIN`·`WEB_GATEWAY_PORT`는 더 쓰지 않습니다(루트 env 129키). 미설정이거나 형식이 틀리면 웹 접근이 닫힙니다.
- 운영자 비밀 준비(`python3 scripts/setup-web-operator.py`)·첫 로그인·분실 복구는 [시스템 현황 운영자 안내](open-trading-api/system-status-operator-runbook.md)를 따릅니다. 이 스크립트는 기본 파일이 없을 때만 만들고, 비밀을 바꾸는 `--reset`은 의도했을 때만 쓰세요. 비밀을 바꿨다면 `python3 scripts/configure-web-access.py --apply`로 재생성해 옛 비밀·세션을 끊으세요(`access.conf` 변경도 같은 명령으로 반영합니다).
- 실패해도 인증을 끄는 방식으로 우회하지 마세요.

## 키 변경과 재기동

`.env`를 고친 뒤 `./scripts/deploy-compose.sh`를 다시 실행하면 바뀐 키 파일의 값 없는 지문으로 해당 서비스를 재생성합니다. 직접 `docker compose up`을 하면 키 이관이 생략됩니다. 서비스가 재생성되므로 장중 사용 중에는 영향이 있습니다.

## 예전 호스트 방화벽 정리(과거 버전 사용자만)

이전 버전이 LS 전용 nftables 정책·systemd unit 을 설치했던 호스트는 장외에 한 번에 아래를 수행하고, 새 호스트에는 설치하지 않습니다. 정리 전에 새 소스를 반영(`git pull`)하면 옛 갱신 unit 이 실패하므로 먼저 중지합니다. 구 coordinator 는 마지막 검증 상태가 180초 지나면 LS 토큰 발급을 닫으므로 중단 가능 창을 감안하세요.

```bash
sudo systemctl disable --now mytradingdesk-ls-egress-refresh.timer
sudo systemctl disable --now mytradingdesk-ls-egress-refresh.service mytradingdesk-ls-egress-bootstrap.service
sudo systemctl stop 'mytradingdesk-ls-egress-alert@*.service'
sudo systemctl disable mytradingdesk-ls-egress-alert@.service
sudo rm -f /etc/systemd/system/mytradingdesk-ls-egress-refresh.timer \
  /etc/systemd/system/mytradingdesk-ls-egress-refresh.service \
  /etc/systemd/system/mytradingdesk-ls-egress-bootstrap.service \
  /etc/systemd/system/mytradingdesk-ls-egress-alert@.service
sudo systemctl daemon-reload
sudo nft delete table inet mtd_ls_egress   # 이미 없으면 생략. 전역 ruleset flush 금지
```

그다음 `git pull` → `./scripts/deploy-compose.sh` 순서로 갱신합니다. Compose 기본 네트워크와 bridge `mtd-wts-ls`는 유지하세요(network prune·네트워크 재생성 금지).
