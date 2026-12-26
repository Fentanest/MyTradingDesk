#!/usr/bin/env python3
"""WTS 웹 접속 설정(data/web-access/access.conf) 검증·Compose 생성물 렌더·적용.

--check : 검증만(실행 서비스 무변경). 실패해도 기존 접속 모드는 그대로 열려 있다.
--render: --check 와 같은 공통 검증 통과 후 compose.generated.json 을 원자적으로 쓴다.
--apply : 공통 검증·렌더 후 scripts/deploy-compose.sh --apply-access 에 위임한다
          (독자 docker compose up 금지, HTTP 자동 폴백 금지).
표준 라이브러리만 쓴다. --env-file 의 값은 출력하지 않고 WTS_AUTH_DISABLED=true 여부만 본다.
"""
from __future__ import annotations

import argparse
import ipaddress
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

try:
    from _mtd_common.utils import atomic_write_json as _atomic_write_json_common  # noqa: E402
except ModuleNotFoundError:  # copied standalone into a fixture/operator checkout
    _atomic_write_json_common = None

from typing import NamedTuple

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_CONFIG = REPO_ROOT / "data/web-access/access.conf"
DEFAULT_OUTPUT = REPO_ROOT / "data/web-access/compose.generated.json"
DEFAULT_ENV = REPO_ROOT / ".env"
DEPLOY_SCRIPT = REPO_ROOT / "scripts/deploy-compose.sh"
PROXY_NETWORK = "mtd-wts-web-proxy"
ALLOWED_KEYS = ("ACCESS_MODE", "PUBLIC_ORIGIN")
KEEP_MSG = "기존 접속 모드는 변경되지 않았고 계속 열려 있습니다."

LAN_V4_NETS = tuple(ipaddress.ip_network(n) for n in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"))
TAILSCALE_NET = ipaddress.ip_network("100.64.0.0/10")
V6_ULA = ipaddress.ip_network("fc00::/7")
V6_GUA = ipaddress.ip_network("2000::/3")
V6_DOC = ipaddress.ip_network("2001:db8::/32")
DNS_LABEL = re.compile(r"^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
ORIGIN_RE = re.compile(r"^(https?)://(\[[0-9a-f:.]+\]|[a-z0-9.-]+)(?::([0-9]+))?$")


class ConfigError(Exception):
    """검증 실패(fail-closed). 메시지에는 비밀값을 넣지 않는다."""


class Verified(NamedTuple):
    mode: str
    origin: str
    host_ip: str | None
    port: int
    is_ipv6: bool


def parse_access_conf(text: str) -> dict[str, str]:
    values: dict[str, str] = {}
    for number, raw in enumerate(text.splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if raw != line or "=" not in line:
            raise ConfigError(f"access.conf {number}행: KEY=VALUE 한 줄 형식이어야 합니다.")
        key, value = line.split("=", 1)
        if key not in ALLOWED_KEYS:
            raise ConfigError(f"access.conf {number}행: 허용되지 않는 키입니다.")
        if key in values:
            raise ConfigError(f"access.conf {number}행: 중복 키 {key}.")
        if not value or re.search(r"[\s$`'\"\;&|<>(){}*?!]", value):
            raise ConfigError(f"access.conf {number}행: {key} 값이 비었거나 허용되지 않는 문자를 포함합니다.")
        values[key] = value
    missing = [k for k in ALLOWED_KEYS if k not in values]
    if missing:
        raise ConfigError("access.conf 에 필요한 키가 없습니다: " + ", ".join(missing))
    return values


def validate_origin(mode: str, origin: str) -> Verified:
    if mode not in ("lan", "domain"):
        raise ConfigError("ACCESS_MODE 는 lan 또는 domain 이어야 합니다.")
    match = ORIGIN_RE.fullmatch(origin)
    if not match:
        raise ConfigError("PUBLIC_ORIGIN 은 소문자 scheme://host[:port] 정규 Origin 1개여야 합니다(경로·userinfo·공백·대문자·zone 불가).")
    scheme, host, port_text = match.groups()
    if scheme != ("http" if mode == "lan" else "https"):
        raise ConfigError(f"{mode} 모드의 scheme 은 {'http' if mode == 'lan' else 'https'} 여야 합니다.")
    default_port = 80 if scheme == "http" else 443
    port = default_port
    if port_text is not None:
        if not re.fullmatch(r"[1-9][0-9]{0,4}", port_text) or not 1 <= int(port_text) <= 65535:
            raise ConfigError("포트는 앞자리 0 없는 1..65535 여야 합니다.")
        port = int(port_text)
        if port == default_port:
            raise ConfigError("기본 포트(:80/:443)는 생략해야 합니다.")
    is_v6 = host.startswith("[")
    if is_v6:
        inner = host[1:-1]
        try:
            ip6 = ipaddress.IPv6Address(inner)
        except ValueError as exc:
            raise ConfigError("IPv6 리터럴이 올바르지 않습니다.") from exc
        if str(ip6) != inner or ip6.ipv4_mapped is not None:
            raise ConfigError("IPv6 는 압축 소문자 정규형이어야 하며 IPv4-mapped 는 거부됩니다.")
        if mode == "domain":
            return Verified(mode, origin, None, port, False)
        if ip6 in V6_DOC or not (ip6 in V6_ULA or ip6 in V6_GUA):
            raise ConfigError("LAN IPv6 는 ULA(fc00::/7) 또는 GUA(2000::/3, 문서용 제외)만 허용합니다.")
        return Verified(mode, origin, inner, port, True)
    if re.fullmatch(r"[0-9.]+", host):
        try:
            ip4 = ipaddress.IPv4Address(host)
        except ValueError as exc:
            raise ConfigError("IPv4 리터럴이 올바르지 않습니다.") from exc
        if str(ip4) != host:
            raise ConfigError("IPv4 는 앞자리 0 없는 정규형이어야 합니다.")
        if mode == "domain":
            return Verified(mode, origin, None, port, False)
        if not any(ip4 in net for net in LAN_V4_NETS):
            raise ConfigError("LAN IPv4 는 10/8, 172.16/12, 192.168/16, 100.64/10 만 허용합니다.")
        return Verified(mode, origin, host, port, False)
    if mode == "lan":
        raise ConfigError("LAN 모드는 DNS 이름이 아닌 IP 리터럴만 허용합니다.")
    labels = host.split(".")
    if len(host) > 253 or not all(DNS_LABEL.fullmatch(label) for label in labels) or labels[-1].isdigit():
        raise ConfigError("domain 호스트가 올바른 소문자 DNS 이름이 아닙니다.")
    return Verified(mode, origin, None, port, False)


class HostProbes:
    """실제 호스트 조회. 테스트는 같은 메서드를 가진 가짜를 주입한다. 실패는 ConfigError."""

    @staticmethod
    def _run(cmd: list[str]) -> str:
        try:
            done = subprocess.run(cmd, capture_output=True, text=True, timeout=30, check=False)
        except (OSError, subprocess.SubprocessError) as exc:
            raise ConfigError(f"{cmd[0]} 실행 실패: {type(exc).__name__}") from exc
        if done.returncode != 0:
            raise ConfigError(f"{' '.join(cmd[:3])} 조회 실패(종료 코드 {done.returncode}).")
        return done.stdout

    def ip_addr(self) -> list[dict]:
        try:
            return json.loads(self._run(["ip", "-j", "addr", "show"]))
        except ValueError as exc:
            raise ConfigError("ip -j addr show 출력을 해석하지 못했습니다.") from exc

    def docker_info(self) -> dict:
        try:
            return json.loads(self._run(["docker", "info", "--format", "{{json .}}"]))
        except ValueError as exc:
            raise ConfigError("docker info 출력을 해석하지 못했습니다.") from exc

    def daemon_json(self) -> dict:
        path = Path("/etc/docker/daemon.json")
        try:
            return json.loads(path.read_text("utf-8")) if path.exists() else {}
        except (OSError, ValueError) as exc:
            raise ConfigError("/etc/docker/daemon.json 을 읽지 못했습니다.") from exc

    def dockerd_args(self) -> str:
        try:
            return subprocess.run(["ps", "-C", "dockerd", "-o", "args="], capture_output=True, text=True, timeout=30, check=False).stdout
        except (OSError, subprocess.SubprocessError):
            return ""

    def docker_bridges(self) -> tuple[set[str], list[str]]:
        """Docker 네트워크의 브리지 인터페이스 이름과 서브넷."""
        names = self._run(["docker", "network", "ls", "-q"]).split()
        if not names:
            return set(), []
        try:
            nets = json.loads(self._run(["docker", "network", "inspect", *names]))
        except ValueError as exc:
            raise ConfigError("docker network inspect 출력을 해석하지 못했습니다.") from exc
        ifaces: set[str] = set()
        subnets: list[str] = []
        for net in nets:
            if net.get("Driver") != "bridge":
                continue
            ifaces.add((net.get("Options") or {}).get("com.docker.network.bridge.name") or "br-" + net["Id"][:12])
            subnets += [c["Subnet"] for c in (net.get("IPAM") or {}).get("Config") or [] if c.get("Subnet")]
        return ifaces, subnets

    def proxy_network_exists(self) -> bool:
        try:
            self._run(["docker", "network", "inspect", PROXY_NETWORK])
        except ConfigError:
            return False
        return True


def auth_disabled(environ: dict, env_file: Path | None) -> bool:
    if environ.get("WTS_AUTH_DISABLED") == "true":
        return True
    if env_file is None or not env_file.is_file():
        return False
    try:
        for line in env_file.read_text("utf-8").splitlines():
            stripped = re.sub(r"^export\s+", "", line.strip())
            key, sep, raw = stripped.partition("=")
            if not sep or key.strip() != "WTS_AUTH_DISABLED":
                continue
            raw = raw.strip()
            if raw[:1] in ("'", '"') and raw.find(raw[0], 1) > 0:
                value = raw[1:raw.find(raw[0], 1)]
            else:
                value = raw.split("#", 1)[0]
            if value.strip() == "true":
                return True
    except (OSError, UnicodeDecodeError) as exc:
        raise ConfigError("env 파일을 읽지 못했습니다(값은 출력하지 않습니다).") from exc
    return False


def check_auth_disabled_guard(v: Verified) -> None:
    """C4·N9: WTS_AUTH_DISABLED=true 인데 외부 도달 가능한 모드는 거부, 사설 LAN 은 경고."""
    if v.mode == "domain":
        raise ConfigError("WTS_AUTH_DISABLED=true 상태에서는 domain 모드를 쓸 수 없습니다(로그인을 켠 뒤 다시 시도).")
    ip = ipaddress.ip_address(v.host_ip)
    if ip in TAILSCALE_NET or (v.is_ipv6 and ip in V6_GUA):
        raise ConfigError("WTS_AUTH_DISABLED=true 상태에서는 Tailscale(100.64/10)·IPv6 GUA 주소의 LAN 모드를 쓸 수 없습니다.")
    print("경고: WTS_AUTH_DISABLED=true — 로그인 없이 이 사설 주소로 접속이 열립니다. 인증 끄기는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM(1:1 NAT 포함)에서는 금지입니다.", file=sys.stderr)


def check_local_interface(v: Verified, probes) -> None:
    bridge_ifaces, bridge_subnets = probes.docker_bridges()
    target = ipaddress.ip_address(v.host_ip)
    if any(target in ipaddress.ip_network(s, strict=False) for s in bridge_subnets if ipaddress.ip_network(s, strict=False).version == target.version):
        raise ConfigError("선택한 주소가 Docker 네트워크 서브넷에 속합니다.")
    for iface in probes.ip_addr():
        name = iface.get("ifname", "")
        if name == "docker0" or name.startswith(("br-", "veth")) or name in bridge_ifaces:
            continue
        for info in iface.get("addr_info", []):
            if info.get("tentative") or info.get("dadfailed") or info.get("local") is None:
                continue
            try:
                if ipaddress.ip_address(info["local"]) == target:
                    return
            except ValueError:
                continue
    raise ConfigError("선택한 주소가 이 호스트의 유효한 비-Docker 인터페이스 주소가 아닙니다.")


def check_ipv6_userland_proxy(probes) -> None:
    try:
        info = probes.docker_info()
        if any("rootless" in str(opt) for opt in info.get("SecurityOptions") or []):
            raise ConfigError("rootless Docker 에서는 IPv6 LAN publish 를 지원하지 않습니다.")
        if probes.daemon_json().get("userland-proxy") is False:
            raise ConfigError("daemon.json 에 userland-proxy=false 가 있어 IPv6 publish 를 쓸 수 없습니다.")
        if "--userland-proxy=false" in probes.dockerd_args():
            raise ConfigError("dockerd 가 --userland-proxy=false 로 실행 중이라 IPv6 publish 를 쓸 수 없습니다.")
    except ConfigError:
        raise
    except Exception as exc:  # 조회 실패는 fail-closed
        raise ConfigError(f"IPv6 userland-proxy 판별 실패: {type(exc).__name__}") from exc


def verify_access(config: Path, env_file: Path | None, probes=None, environ=None) -> Verified:
    """--check/--render/--apply 가 공유하는 유일한 검증 경로."""
    probes = probes or HostProbes()
    environ = os.environ if environ is None else environ
    try:
        text = config.read_text("utf-8")
    except (OSError, UnicodeDecodeError) as exc:
        raise ConfigError(f"접속 설정 파일을 읽지 못했습니다: {config}") from exc
    conf = parse_access_conf(text)
    v = validate_origin(conf["ACCESS_MODE"], conf["PUBLIC_ORIGIN"])
    if auth_disabled(environ, env_file):
        check_auth_disabled_guard(v)
    if v.mode == "lan":
        check_local_interface(v, probes)
        if v.is_ipv6:
            check_ipv6_userland_proxy(probes)
    elif not probes.proxy_network_exists():
        raise ConfigError(f"Docker 망 {PROXY_NETWORK} 가 없습니다. 먼저 `docker network create {PROXY_NETWORK}` 로 만드세요.")
    return v


def render_compose_override(v: Verified) -> dict:
    env = {"WTS_ACCESS_MODE": v.mode, "WTS_PUBLIC_ORIGIN": v.origin}
    if v.mode == "lan":
        port = {"target": 8080, "published": str(v.port), "host_ip": v.host_ip, "protocol": "tcp"}
        return {"services": {"api-gateway": {"environment": env}, "web-gateway": {"ports": [port]}}}
    return {
        "services": {
            "api-gateway": {"environment": env},
            "web-gateway": {"networks": {"default": {}, "wts_web_proxy": {"aliases": ["wts-web-gateway"]}}},
        },
        "networks": {"wts_web_proxy": {"name": PROXY_NETWORK, "external": True}},
    }


def write_generated(data: dict, output: Path) -> None:
    output = Path(output)
    chain = [output, output.parent]
    if REPO_ROOT in output.parents:
        chain += [p for p in output.parents if REPO_ROOT in p.parents or p == REPO_ROOT]
    if any(p.is_symlink() for p in chain):
        raise ConfigError("생성물 경로 또는 부모가 심볼릭 링크입니다.")
    output.parent.mkdir(parents=True, exist_ok=True)
    if _atomic_write_json_common is not None:
        _atomic_write_json_common(
            output, data, indent=2, ensure_ascii=True, newline="\n", mode=0o644
        )
        return
    fd, tmp = tempfile.mkstemp(dir=output.parent, prefix=".compose.generated.", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(data, handle, indent=2)
            handle.write("\n")
        os.chmod(tmp, 0o644)
        os.replace(tmp, output)
    except BaseException:
        Path(tmp).unlink(missing_ok=True)
        raise


def main(argv=None, probes=None, runner=subprocess.run, environ=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--check", action="store_true", help="검증만 수행(서비스 무변경)")
    mode.add_argument("--render", action="store_true", help="검증 후 compose.generated.json 생성")
    mode.add_argument("--apply", action="store_true", help="검증·렌더 후 deploy-compose.sh --apply-access 위임")
    parser.add_argument("--config", type=Path, default=DEFAULT_CONFIG)
    parser.add_argument("--output", type=Path, default=DEFAULT_OUTPUT)
    parser.add_argument("--env-file", type=Path, default=DEFAULT_ENV)
    parser.add_argument("--namespace")
    parser.add_argument("--tag")
    parser.add_argument("--dev", action="store_true")
    args = parser.parse_args(argv)
    if args.apply and (args.config, args.output, args.env_file) != (DEFAULT_CONFIG, DEFAULT_OUTPUT, DEFAULT_ENV):
        print("접속 설정 오류: --apply 는 기본 경로(--config·--output·--env-file)만 쓸 수 있습니다.\n" + KEEP_MSG, file=sys.stderr)
        return 1
    try:
        v = verify_access(args.config, args.env_file, probes, environ)
        if args.check:
            print(f"접속 설정 검증 통과: mode={v.mode} origin={v.origin}")
            return 0
        write_generated(render_compose_override(v), args.output)
        print(f"생성: {args.output}")
        if args.render:
            return 0
    except ConfigError as exc:
        print(f"접속 설정 오류: {exc}\n{KEEP_MSG}", file=sys.stderr)
        return 1
    cmd = [str(DEPLOY_SCRIPT), "--apply-access"]
    if args.dev:
        cmd.append("--dev")
    for flag, value in (("--tag", args.tag), ("--namespace", args.namespace)):
        if value:
            cmd += [flag, value]
    return runner(cmd, check=False).returncode


if __name__ == "__main__":
    sys.exit(main())
