# WTS 웹 접속 안내 — 설치·전환·복구

WTS 웹 화면에 접속하는 방법은 `data/web-access/access.conf` 한 파일로 정합니다. 이 문서는 설명서만 보고 **첫 설치, 모드 전환, 주소 변경, 비밀 분실 복구**를 할 수 있게 하는 정본 안내서입니다. 예시의 주소(`192.168.10.20`, `wts.example`)는 문서용 값이므로 본인 환경 값으로 바꿉니다. 비밀값은 어떤 문서·명령 인자·로그에도 적지 않습니다.

## 1. 두 접속 모드

| | `lan` | `domain` |
| --- | --- | --- |
| 전송 | **평문 HTTP** (자체 서명·로컬 CA·HTTP/HTTPS 병행은 지원하지 않음) | 같은 호스트의 외부 리버스 프록시(NPM 등)가 **HTTPS 종단** |
| `PUBLIC_ORIGIN` | `http://<이 PC의 사설 IP>:<포트>` (IP 리터럴만, DNS 이름 불가) | `https://<도메인>` |
| 호스트 포트 | `web-gateway` 가 선택한 IP:포트 1개만 publish | **publish 0개**. Docker 망 `mtd-wts-web-proxy` 에서 별칭 `wts-web-gateway` 로만 도달 |
| 세션 쿠키 | `wts-lan-session` (Secure 아님) | `__Host-wts-session` (Secure) |
| 허용 주소 | 사설 IPv4(`10/8`, `172.16/12`, `192.168/16`), Tailscale(`100.64.0.0/10`), IPv6 ULA(`fc00::/7`)·GUA(`2000::/3`) | 도메인 이름(HTTPS) |

### 1.1 `lan` 모드의 위험 — 설치 전에 읽으세요

`lan` 은 암호화가 없습니다. 같은 망에서 다음이 가능하다고 보고 쓰세요.

- **평문 도청**: 비밀번호·세션·화면 데이터가 그대로 전송됩니다.
- **운영자 비밀의 지속 탈취**: 로그인 비밀번호가 곧 운영자 비밀입니다. 한 번 엿보이면 재설정(§5) 전까지 전체 권한이 넘어갑니다.
- **평문 JS 변조**: 전송 중 화면 코드가 바뀌면 운영자 확인과 **실주문 확인을 통과하는 코드가 주입될 수 있습니다.**
- **같은 IP 다른 포트로 쿠키 전달**: 쿠키는 포트를 구분하지 않습니다(§6).
- **HTTP 브라우저 기능 제한**: 보안 컨텍스트가 필요한 기능(데스크톱 알림 등)은 쓸 수 없습니다.

신뢰할 수 있는 집·사무실 사설망에서만 `lan` 을 쓰고, 그 밖에는 `domain` 을 쓰세요.

### 1.2 인증 끄기(`WTS_AUTH_DISABLED=true`) — 사설 LAN 전용

인증 끄기는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM(1:1 NAT 포함)에서는 금지입니다. `domain` 모드, Tailscale(`100.64.0.0/10`), IPv6 GUA 주소에서도 쓰지 않습니다. 인증을 꺼도 **Host 검사는 계속 켜져 있어** 허용된 `PUBLIC_ORIGIN` 의 Host 가 아닌 요청(DNS 재바인딩 등)은 거부됩니다. 이 설정은 `.env` 에서만 하며 값은 어디에도 출력하지 않습니다.

## 2. 첫 Linux 설치

### 2.1 이 PC 의 주소 찾기

`hostname -I` 의 첫 주소를 쓰지 마세요(Docker 브리지가 먼저 나올 수 있습니다).

```bash
# 외부로 나가는 NIC 와 그 IPv4 확인
ip -4 route get 1.1.1.1            # "dev <NIC>" 와 "src <주소>" 확인
ip -4 addr show dev <NIC>          # 실제 사설 주소 확인
```

- `docker0`, `br-*`, `veth*`, 사용자 Docker 브리지(`mtd-wts-ls` 포함)의 주소는 쓸 수 없습니다.
- 경로가 `tailscale0` 이고 주소가 `100.64.0.0/10` 이면 Tailscale 주소입니다(허용되지만 §1.2 의 인증 끄기는 금지).
- IPv6 를 쓰려면 안정된 ULA/GUA 만 고릅니다.

```bash
ip -6 addr show dev <NIC> scope global
```

  tentative/deprecated 주소, 링크 로컬 `fe80::`, zone(`%eth0`), 문서용 `2001:db8::` 는 거부됩니다. IPv6 publish 는 **rootful Docker 이고 `userland-proxy` 가 명시적으로 꺼져 있지 않아야** 합니다(rootless 이거나 `--userland-proxy=false` 이면 거부).

### 2.2 설정 파일 만들기

비밀이 없는 2개 키뿐입니다.

```bash
mkdir -p data/web-access
cp config/web-access.example.conf data/web-access/access.conf
```

`data/web-access/access.conf` 를 고칩니다. 각 줄은 `KEY=VALUE` 형식이며 따옴표·변수 확장·중복·미지 키는 거부됩니다.

```
ACCESS_MODE=lan
PUBLIC_ORIGIN=http://192.168.10.20:8080
```

Origin 은 소문자, 기본 포트(`:80`/`:443`) 생략, 경로·끝 `/`·userinfo 없음이어야 합니다. `lan` 은 `http`, `domain` 은 `https` 만 허용합니다. 이 파일은 `data/` 아래라 Git·이미지에 들어가지 않습니다.

### 2.3 운영자 비밀 준비

```bash
python3 scripts/setup-web-operator.py
```

기본 파일 `data/secrets/api-gateway/operator-token`(파일 0600, 부모 0700)에 비밀을 만듭니다. 값은 화면에 출력되지 않습니다. **로컬 사용자만** 편집기로 파일을 한 번 열어 비밀번호 관리자에 저장하세요. `cat`·stdout·클립보드·에이전트·채팅으로 읽거나 옮기지 않습니다. 파일이 이미 있으면 거부되며, 교체는 `--reset`(§5)뿐입니다.

### 2.4 검증·배포

```bash
python3 scripts/configure-web-access.py --check   # 설정·주소 검증만(서비스 무변경)
scripts/deploy-compose.sh --check
scripts/deploy-compose.sh --build-only
scripts/deploy-compose.sh                          # 배포
scripts/deploy-compose.sh --verify
```

`--check` 가 실패하면 원인 문구를 고친 뒤 다시 실행합니다. 설정이 틀리면 웹 입구는 열리지 않습니다(닫힌 채 실패). 접속은 `PUBLIC_ORIGIN` 과 **정확히 같은 주소**로 합니다.

### 2.5 로컬 바인드 종료에 따른 변경

`127.0.0.1:8080` 로컬 바인드는 더 이상 없습니다. `lan` 은 선택한 IP:포트로, `domain` 은 프록시 망으로만 열립니다. `scripts/desk-realtime-measure.mjs` 같은 도구는 명시 URL(`--url http://192.168.10.20:8080/trading/markets` 등)을 주어야 하며, 이 스크립트는 로그인 쿠키를 불러오지 못하므로 인증이 켜진 설치에서의 실측 합격 보고에는 쓰지 않습니다([시스템 현황 운영자 안내](open-trading-api/system-status-operator-runbook.md#운영-보조-스크립트의-로그인-세션)).

## 3. 도메인 모드의 프록시 계약

1. 전용 망을 한 번 만듭니다.

   ```bash
   docker network create mtd-wts-web-proxy
   ```

2. NPM 등 프록시 컨테이너를 **이 망에만** 연결합니다. WTS 내부 망(`api-gateway`·`core-engine` 등)에는 연결하지 않습니다.
3. 업스트림은 `http://wts-web-gateway:8080` 입니다(`web-gateway` 의 망 별칭).
4. **필수 프록시 설정**:
   - **`proxy_set_header Host $http_host;`** — NPM 기본값 `$host` 는 비기본 포트를 제거해, 포트가 있는 `PUBLIC_ORIGIN` 에서 **403** 이 납니다.
   - `Origin`·`Cookie` 를 그대로 전달합니다.
   - WebSocket upgrade(`Upgrade`·`Connection`, `proxy_http_version 1.1`; NPM 은 Websockets Support)를 허용합니다.
   - SSE 는 `proxy_buffering off` 와 충분히 긴 `proxy_read_timeout` 을 둡니다.
   - 인증 요청·쿠키·본문 로깅과 인증 POST 자동 재시도를 붙이지 않습니다. WTS 는 `X-Forwarded-*` 를 신뢰하지 않습니다.
5. `PUBLIC_ORIGIN=https://wts.example` 로 쓰고 §2.4 를 진행합니다. 인증서·DNS·모바일 신뢰는 프록시 운영자의 몫입니다.

## 4. 모드 전환 (`lan` ↔ `domain`, 양방향)

1. `data/web-access/access.conf` 의 `ACCESS_MODE` 와 `PUBLIC_ORIGIN` 을 **함께** 고칩니다.
2. `python3 scripts/configure-web-access.py --check` — 실패하면 아무것도 바뀌지 않고 **기존 모드가 계속 열려 있습니다.**
3. `python3 scripts/configure-web-access.py --apply` — 내부에서 `scripts/deploy-compose.sh --apply-access` 를 거칩니다(이미지 확인 → `web-gateway` 정지 → `api-gateway` 재생성 → `web-gateway` 재생성 → 검증).
4. 새 주소로 다시 로그인합니다.

전환 중에는 기존 세션과 WS/SSE 가 끊기고 진행 중인 HTTP 요청이 실패할 수 있습니다. 중간에 실패하면 **입구는 닫힌 채 유지**되며 HTTP 로 자동 폴백하지 않습니다. 원인을 고친 뒤 `--apply` 를 다시 실행하세요. 옛 모드의 쿠키는 인증으로 인정되지 않으므로 다시 로그인합니다.

## 5. IP 변경·재부팅·비밀 분실

- **IP 변경**: 공유기에서 DHCP 예약(또는 고정 IP)을 권장합니다. 바뀌었다면 `PUBLIC_ORIGIN` 을 새 주소로 고친 뒤 `--check` → `--apply` → 새 주소로 다시 로그인합니다.
- **재부팅**: 부팅 직후 네트워크 인터페이스가 준비되기 전에 입구가 올라오지 못할 수 있습니다. 이때 `0.0.0.0` 으로 열지 말고 주소를 확인한 뒤 `python3 scripts/configure-web-access.py --apply` 로 복구합니다.
- **비밀 분실·유출**: 호스트 접근 권한이 있는 운영자가 실행합니다.

  ```bash
  python3 scripts/setup-web-operator.py --reset
  python3 scripts/configure-web-access.py --apply
  ```

  파일만 교체하면 실행 중 `api-gateway` 가 옛 비밀과 옛 세션을 계속 가집니다. 로그아웃·전체 로그아웃은 비밀을 바꾸지 않으므로 탈취된 비밀을 무효화하지 못합니다. 재생성 뒤 옛 세션이 모두 무효인지, 새 비밀로 로그인되는지 확인합니다. broker 키·계좌·원장은 바뀌지 않습니다. 비밀번호 분실 시에도 같은 절차입니다.

## 6. 방화벽(ufw)과 포트 쿠키의 한계

- Docker 의 포트 publish 는 호스트 ufw 규칙을 우회할 수 있습니다. ufw 를 켰다고 `lan` 입구가 막힌다고 가정하지 말고, 노출 범위는 `PUBLIC_ORIGIN` 의 IP 선택과 공유기·망 구성으로 관리하세요.
- 쿠키는 포트를 구분하지 않으므로(RFC 6265) 같은 IP 의 다른 포트 서비스에도 `wts-lan-session` 쿠키가 전달됩니다. 같은 IP 에서 다른 서비스를 운영한다면 별도 IP 를 쓰거나 `domain`(HTTPS) 모드를 쓰세요.

## 7. 개발 호스트 이행과 원복

개발 호스트(`mtd-devhost-tls-tls-proxy-1` 임시 TLS 프록시가 `mytradingdesk_default` 망에 붙어 있던 환경)를 새 방식으로 옮길 때의 순서와 되돌리는 방법입니다. 운영 조작은 운영 담당이 승인 범위 안에서 합니다.

1. `.env` 를 백업한 뒤 옛 키 `WTS_PUBLIC_ORIGIN`·`WEB_GATEWAY_PORT` 2개를 제거합니다(루트 env 131 → 129키). 옛 키가 남아 있으면 `verify-env-contracts.py` 가 이 문서를 가리키며 실패합니다.
2. 선택한 사설 IPv4 로 `data/web-access/access.conf` 를 쓰고(`ACCESS_MODE=lan`) §2.4 의 `--check` → `--apply` → `scripts/deploy-compose.sh --verify` 를 합니다.
3. 임시 프록시 `mtd-devhost-tls-tls-proxy-1` 을 `mytradingdesk_default` 망에서 분리(`docker network disconnect`)하고 8443 병행 경로를 정지합니다.
4. **원복**: 백업한 `.env` 를 되돌리고 `data/web-access/access.conf` 를 치운 뒤 이전 이미지·Compose 로 재배포하고, 분리했던 프록시를 다시 연결·기동합니다.

개발 호스트가 `WTS_AUTH_DISABLED=true` 이면 로그인·평문 고지 화면은 나타나지 않습니다. 이 설정은 §1.2 의 사설 LAN 전용 조건 안에서만 쓰세요.

## 관련 문서

- [시스템 현황 운영자 안내](open-trading-api/system-status-operator-runbook.md) — 로그인·세션·분실 복구 상세
- [공개 배포 안내](public-deploy.md#웹-입구와-첫-로그인) · [배포 runbook](deployment-runbook.md)
- `config/web-access.example.conf` — 설정 예시
