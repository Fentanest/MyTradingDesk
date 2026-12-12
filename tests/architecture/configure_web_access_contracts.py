"""configure-web-access.py 계약(WTS #124 B2a). 실 Docker·운영 .env 를 쓰지 않고 가짜 probe 로 검증한다."""
from __future__ import annotations

import importlib.util
import json
import os
import re
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "scripts/configure-web-access.py"
EXAMPLE = ROOT / "config/web-access.example.conf"

spec = importlib.util.spec_from_file_location("configure_web_access", SCRIPT)
cwa = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cwa)


def nic(name, *addrs, **flags):
    return {"ifname": name, "addr_info": [{"local": a, **flags} for a in addrs]}


class FakeProbes:
    def __init__(self, ifaces=None, bridges=None, info=None, daemon=None, dockerd="", proxy=True, info_error=False):
        self.ifaces = ifaces if ifaces is not None else [
            nic("lo", "127.0.0.1"),
            nic("eth0", "192.168.10.20", "100.64.1.5", "fd00::5", "2400:1::5"),
        ]
        self.bridges = bridges or (set(), [])
        self.info = info if info is not None else {"SecurityOptions": ["name=apparmor"]}
        self.daemon = daemon or {}
        self.dockerd = dockerd
        self.proxy = proxy
        self.info_error = info_error

    def ip_addr(self):
        return self.ifaces

    def docker_bridges(self):
        return self.bridges

    def docker_info(self):
        if self.info_error:
            raise cwa.ConfigError("docker info 조회 실패")
        return self.info

    def daemon_json(self):
        return self.daemon

    def dockerd_args(self):
        return self.dockerd

    def proxy_network_exists(self):
        return self.proxy


def write_conf(tmp_path, mode, origin):
    path = tmp_path / "access.conf"
    path.write_text(f"# c\n\nACCESS_MODE={mode}\nPUBLIC_ORIGIN={origin}\n", "utf-8")
    return path


def run(tmp_path, mode, origin, *flags, probes=None, environ=None, env_text=None, runner=None):
    conf = write_conf(tmp_path, mode, origin)
    env_file = tmp_path / "env"
    if env_text is not None:
        env_file.write_text(env_text, "utf-8")
    argv = [flags[0], "--config", str(conf), "--output", str(tmp_path / "out/compose.generated.json"), "--env-file", str(env_file), *flags[1:]]
    return cwa.main(argv, probes or FakeProbes(), runner or (lambda *a, **k: None), environ if environ is not None else {})


def test_example_conf_is_parseable_and_has_no_secret_or_real_host():
    text = EXAMPLE.read_text("utf-8")
    conf = cwa.parse_access_conf(text)
    assert conf == {"ACCESS_MODE": "lan", "PUBLIC_ORIGIN": "http://192.168.10.20:8080"}
    cwa.validate_origin(conf["ACCESS_MODE"], conf["PUBLIC_ORIGIN"])
    assert not re.search(r"(?i)secret|token|password|api[_-]?key", text)
    # 작업 폴더 권한은 umask 에 따라 0755/0775 로 달라진다 — 실행 비트와 other 쓰기 금지만 보고, 정본은 git 추적 모드로 단언한다.
    mode = SCRIPT.stat().st_mode & 0o777
    assert (mode & 0o111) == 0o111 and (mode & 0o002) == 0
    git_env = {k: v for k, v in os.environ.items() if k not in {
        "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
        "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX"}}
    tracked = subprocess.run(
        ["git", "ls-files", "-s", "--", "scripts/configure-web-access.py"],
        cwd=ROOT, env=git_env, capture_output=True, text=True, check=True,
    ).stdout
    assert tracked.startswith("100755 "), tracked


@pytest.mark.parametrize("text", [
    "ACCESS_MODE=lan\n",
    "PUBLIC_ORIGIN=http://10.0.0.1\n",
    "ACCESS_MODE=lan\nACCESS_MODE=domain\nPUBLIC_ORIGIN=http://10.0.0.1\n",
    "ACCESS_MODE=lan\nPUBLIC_ORIGIN=http://10.0.0.1\nEXTRA=1\n",
    "ACCESS_MODE=lan\nPUBLIC_ORIGIN=http://$HOST\n",
    "ACCESS_MODE=lan\nPUBLIC_ORIGIN=`id`\n",
    'ACCESS_MODE="lan"\nPUBLIC_ORIGIN=http://10.0.0.1\n',
    "ACCESS_MODE=lan\nPUBLIC_ORIGIN=http://10.0.0.1;x\n",
    "ACCESS_MODE=lan\nPUBLIC_ORIGIN=\n",
    "ACCESS_MODE=lan\nnot a pair\nPUBLIC_ORIGIN=http://10.0.0.1\n",
])
def test_parse_rejects_malformed(text):
    with pytest.raises(cwa.ConfigError):
        cwa.parse_access_conf(text)


@pytest.mark.parametrize("mode,origin", [
    ("lan", "http://10.1.2.3"), ("lan", "http://172.16.0.1:8080"), ("lan", "http://192.168.10.20:8080"),
    ("lan", "http://100.64.0.9:8080"), ("lan", "http://[fd00::5]:8080"), ("lan", "http://[2400:1::5]:8080"),
    ("domain", "https://wts.example"), ("domain", "https://wts.example:8443"), ("domain", "https://203.0.113.5"),
])
def test_origin_accepts(mode, origin):
    assert cwa.validate_origin(mode, origin).origin == origin


@pytest.mark.parametrize("mode,origin", [
    ("lan", "http://192.168.1.1:80"), ("lan", "http://192.168.1.1:080"), ("domain", "https://wts.example:443"),
    ("domain", "https://wts.example:0443"), ("lan", "http://192.168.1.1:08080"), ("lan", "http://192.168.1.1:65536"),
    ("lan", "http://192.168.1.1:0"), ("domain", "https://WTS.example"), ("lan", "http://u@192.168.1.1"),
    ("lan", "http://192.168.1.1/"), ("lan", "http://192.168.1.1/x"), ("lan", "http://192.168.1.1?q=1"),
    ("lan", "http://192.168.1.1#f"), ("lan", "http://192.168.1.1 http://10.0.0.1"), ("lan", "http://*.example"),
    ("lan", "http://192.168.000.010"), ("lan", "http://8.8.8.8"), ("lan", "http://127.0.0.1"),
    ("lan", "http://169.254.1.1"), ("lan", "http://0.0.0.0"), ("lan", "http://224.0.0.1"),
    ("lan", "http://255.255.255.255"), ("lan", "http://nas.local"), ("lan", "https://192.168.1.1"),
    ("domain", "http://wts.example"), ("lan", "http://[::]"), ("lan", "http://[::1]"),
    ("lan", "http://[fe80::1]"), ("lan", "http://[fe80::1%25eth0]"), ("lan", "http://[fe80::1%eth0]"),
    ("lan", "http://[::ffff:192.168.0.1]"), ("lan", "http://[2001:db8::1]"), ("lan", "http://[ff02::1]"),
    ("lan", "http://[FD00::5]"), ("lan", "http://[fd00:0:0:0:0:0:0:5]"), ("domain", "https://-bad.example"),
    ("other", "http://192.168.1.1"),
])
def test_origin_rejects(mode, origin):
    with pytest.raises(cwa.ConfigError):
        cwa.validate_origin(mode, origin)


def test_origin_returns_structured_fields():
    assert cwa.validate_origin("lan", "http://192.168.10.20:8080") == ("lan", "http://192.168.10.20:8080", "192.168.10.20", 8080, False)
    assert cwa.validate_origin("lan", "http://[fd00::5]") == ("lan", "http://[fd00::5]", "fd00::5", 80, True)
    assert cwa.validate_origin("domain", "https://wts.example") == ("domain", "https://wts.example", None, 443, False)


DISABLED = {"WTS_AUTH_DISABLED": "true"}
GUARD_REJECT = [("domain", "https://wts.example"), ("lan", "http://[2400:1::5]:8080"), ("lan", "http://100.64.1.5:8080")]
GUARD_ALLOW = [("lan", "http://192.168.10.20:8080"), ("lan", "http://[fd00::5]:8080")]


@pytest.mark.parametrize("flag", ["--check", "--render"])
@pytest.mark.parametrize("mode,origin", GUARD_REJECT)
def test_auth_disabled_guard_rejects_by_environ_and_env_file(tmp_path, capsys, flag, mode, origin):
    assert run(tmp_path, mode, origin, flag, environ=DISABLED) == 1
    assert run(tmp_path, mode, origin, flag, env_text="WTS_AUTH_DISABLED=true\n") == 1
    assert not (tmp_path / "out").exists()
    # 같은 입력이 비활성 상태에서는 통과해야 가드가 원인임이 증명된다
    assert run(tmp_path, mode, origin, flag, env_text="WTS_AUTH_DISABLED=false\n") == 0


@pytest.mark.parametrize("flag", ["--check", "--render"])
@pytest.mark.parametrize("mode,origin", GUARD_ALLOW)
def test_auth_disabled_guard_warns_but_allows_private(tmp_path, capsys, flag, mode, origin):
    assert run(tmp_path, mode, origin, flag, env_text="WTS_AUTH_DISABLED=true\n") == 0
    err = capsys.readouterr().err
    assert "WTS_AUTH_DISABLED" in err
    assert "신뢰하는 집·사무실 LAN 전용" in err and "클라우드 VM(1:1 NAT 포함)에서는 금지" in err


def test_auth_disabled_value_never_printed(tmp_path, capsys):
    run(tmp_path, "domain", "https://wts.example", "--check", env_text="SECRET_TOKEN=abc123xyz\nWTS_AUTH_DISABLED=true\n")
    out = capsys.readouterr()
    assert "abc123xyz" not in out.out + out.err


@pytest.mark.parametrize("probes", [
    FakeProbes(ifaces=[nic("eth0", "192.168.10.99")]),
    FakeProbes(ifaces=[nic("docker0", "192.168.10.20")]),
    FakeProbes(ifaces=[nic("br-0123456789ab", "192.168.10.20")]),
    FakeProbes(ifaces=[nic("veth1a2b", "192.168.10.20")]),
    FakeProbes(ifaces=[nic("mtd-br", "192.168.10.20")], bridges=({"mtd-br"}, [])),
    FakeProbes(ifaces=[nic("eth0", "192.168.10.20")], bridges=(set(), ["192.168.10.0/24"])),
    FakeProbes(ifaces=[nic("eth0", "192.168.10.20", tentative=True)]),
    FakeProbes(ifaces=[nic("eth0", "192.168.10.20", dadfailed=True)]),
])
def test_lan_rejects_non_host_nic_and_docker_bridges(tmp_path, probes):
    assert run(tmp_path, "lan", "http://192.168.10.20:8080", "--check", probes=probes) == 1


@pytest.mark.parametrize("ifname", ["eth0", "enp3s0", "wlan0"])
def test_lan_accepts_regular_nic(tmp_path, ifname):
    probes = FakeProbes(ifaces=[nic(ifname, "192.168.10.20"), nic("docker0", "172.17.0.1")], bridges=({"br-x"}, ["172.18.0.0/16"]))
    assert run(tmp_path, "lan", "http://192.168.10.20:8080", "--check", probes=probes) == 0


V6 = ("lan", "http://[fd00::5]:8080")


@pytest.mark.parametrize("probes,expected", [
    (FakeProbes(), 0),
    (FakeProbes(info={"SecurityOptions": ["name=seccomp", "name=rootless"]}), 1),
    (FakeProbes(daemon={"userland-proxy": False}), 1),
    (FakeProbes(daemon={"userland-proxy": True}), 0),
    (FakeProbes(dockerd="/usr/bin/dockerd --userland-proxy=false"), 1),
    (FakeProbes(info_error=True), 1),
])
def test_ipv6_userland_proxy_rule(tmp_path, probes, expected):
    assert run(tmp_path, *V6, "--check", probes=probes) == expected


def test_ipv4_does_not_probe_docker_info(tmp_path):
    assert run(tmp_path, "lan", "http://192.168.10.20:8080", "--check", probes=FakeProbes(info_error=True)) == 0


def test_domain_requires_proxy_network(tmp_path, capsys):
    assert run(tmp_path, "domain", "https://wts.example", "--check", probes=FakeProbes(proxy=False)) == 1
    err = capsys.readouterr().err
    assert "mtd-wts-web-proxy" in err and "docker network create" in err
    assert "계속 열려" in err


def test_check_writes_nothing_and_render_matches_spec(tmp_path):
    out = tmp_path / "out/compose.generated.json"
    assert run(tmp_path, "lan", "http://192.168.10.20:8080", "--check") == 0
    assert not out.exists()
    assert run(tmp_path, "lan", "http://192.168.10.20:8080", "--render") == 0
    assert json.loads(out.read_text()) == {"services": {
        "api-gateway": {"environment": {"WTS_ACCESS_MODE": "lan", "WTS_PUBLIC_ORIGIN": "http://192.168.10.20:8080"}},
        "web-gateway": {"ports": [{"target": 8080, "published": "8080", "host_ip": "192.168.10.20", "protocol": "tcp"}]}}}
    assert not list(out.parent.glob(".compose.generated.*"))


def test_render_lan_ipv6_and_default_port():
    data = cwa.render_compose_override(cwa.validate_origin("lan", "http://[fd00::5]"))
    assert data["services"]["web-gateway"]["ports"] == [{"target": 8080, "published": "80", "host_ip": "fd00::5", "protocol": "tcp"}]
    assert "networks" not in data and "networks" not in data["services"]["web-gateway"]


def test_render_domain_has_no_publish_and_external_proxy_network():
    data = cwa.render_compose_override(cwa.validate_origin("domain", "https://wts.example"))
    assert data == {
        "services": {
            "api-gateway": {"environment": {"WTS_ACCESS_MODE": "domain", "WTS_PUBLIC_ORIGIN": "https://wts.example"}},
            "web-gateway": {"networks": {"default": {}, "wts_web_proxy": {"aliases": ["wts-web-gateway"]}}}},
        "networks": {"wts_web_proxy": {"name": "mtd-wts-web-proxy", "external": True}}}


def test_render_rejects_symlinked_output(tmp_path):
    real = tmp_path / "real"
    real.mkdir()
    (tmp_path / "out").symlink_to(real)
    assert run(tmp_path, "lan", "http://192.168.10.20:8080", "--render") == 1
    assert not list(real.iterdir())


def _use_default_paths(monkeypatch, tmp_path):
    monkeypatch.setattr(cwa, "DEFAULT_CONFIG", tmp_path / "access.conf")
    monkeypatch.setattr(cwa, "DEFAULT_OUTPUT", tmp_path / "out/compose.generated.json")
    monkeypatch.setattr(cwa, "DEFAULT_ENV", tmp_path / "env")


@pytest.mark.parametrize("flag,idx", [("--config", 0), ("--output", 1), ("--env-file", 2)])
def test_apply_rejects_non_default_paths(tmp_path, monkeypatch, capsys, flag, idx):
    _use_default_paths(monkeypatch, tmp_path)
    write_conf(tmp_path, "lan", "http://192.168.10.20:8080")
    calls = []
    argv = ["--apply", flag, str(tmp_path / "other")]
    assert cwa.main(argv, FakeProbes(), lambda *a, **k: calls.append(a), {}) == 1
    assert calls == [] and not (tmp_path / "out").exists()


@pytest.mark.parametrize("flag", ["--check", "--render"])
@pytest.mark.parametrize("mode,origin", GUARD_REJECT)
@pytest.mark.parametrize("line", ["export WTS_AUTH_DISABLED=true", "WTS_AUTH_DISABLED = true",
                                  "WTS_AUTH_DISABLED=true # dev", 'WTS_AUTH_DISABLED="true"  # dev'])
def test_auth_disabled_guard_matches_compose_dotenv_notations(tmp_path, flag, mode, origin, line):
    assert run(tmp_path, mode, origin, flag, env_text=line + "\n") == 1
    assert not (tmp_path / "out").exists()


def test_apply_delegates_to_deploy_script_only(tmp_path, monkeypatch):
    _use_default_paths(monkeypatch, tmp_path)
    calls = []

    def runner(cmd, **kwargs):
        calls.append(cmd)
        return subprocess.CompletedProcess(cmd, 7)

    rc = run(tmp_path, "lan", "http://192.168.10.20:8080", "--apply", "--dev", "--tag", "t1", "--namespace", "ns", runner=runner)
    assert rc == 7  # 종료 코드 전파
    assert calls == [[str(ROOT / "scripts/deploy-compose.sh"), "--apply-access", "--dev", "--tag", "t1", "--namespace", "ns"]]
    assert (tmp_path / "out/compose.generated.json").exists()
    assert "docker compose" not in SCRIPT.read_text("utf-8").replace("독자 docker compose up 금지", "")


def test_apply_does_not_run_when_check_fails(tmp_path, monkeypatch):
    _use_default_paths(monkeypatch, tmp_path)
    calls = []
    assert run(tmp_path, "lan", "http://8.8.8.8", "--apply", runner=lambda *a, **k: calls.append(a)) == 1
    assert calls == []


def test_modes_are_mutually_exclusive(tmp_path):
    with pytest.raises(SystemExit):
        cwa.main(["--check", "--render"], FakeProbes(), None, {})
