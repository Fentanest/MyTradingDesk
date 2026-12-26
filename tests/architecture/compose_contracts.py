# WTS exact domain mounts and broker credential ownership.
# Archive writers belong outside this stack.
from __future__ import annotations

import importlib.util
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
from pathlib import Path

import pytest
import yaml

from .conftest import normalize_source
from .dockerfile_include_contracts import _production_includes

ROOT = Path(__file__).resolve().parents[2]


def _load_compose() -> dict:
    compose_path = ROOT / "docker-compose.yml"
    return yaml.safe_load(compose_path.read_text(encoding="utf-8"))






def test_deploy_path_rejects_an_external_revision_before_compose_build():
    script = ROOT / "scripts/deploy-compose.sh"
    assert os.access(script, os.X_OK)
    env = os.environ.copy()
    env["IMAGE_REVISION"] = "not-a-real-commit"
    result = subprocess.run(
        ["bash", str(script), "--check"],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert result.returncode == 2
    assert "actual HEAD와 다릅니다" in result.stderr






ACCESS_CONF = "# synthetic\nACCESS_MODE=domain\nPUBLIC_ORIGIN=https://wts.example\n"


def _install_web_access(root, *, conf=ACCESS_CONF):
    """Synthetic access.conf + the real configure-web-access.py inside a fixture checkout."""
    script = root / "scripts/configure-web-access.py"
    script.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(ROOT / "scripts/configure-web-access.py", script)
    if conf is not None:
        (root / "data/web-access").mkdir(parents=True, exist_ok=True)
        (root / "data/web-access/access.conf").write_text(conf, encoding="utf-8")


def _docker_network_stub(bin_dir):
    """Pass everything to the real docker except the proxy-network probe (no daemon in tests)."""
    real = shutil.which("docker")
    stub = bin_dir / "docker"
    stub.write_text(f'#!/usr/bin/env bash\n[[ "$1 $2" == "network inspect" ]] && exit 0\nexec {real} "$@"\n')
    stub.chmod(0o755)


def test_image_overrides_are_cli_only_and_preserve_10_service_9_image_contract(tmp_path):
    # SPLIT-INTEG6: --check renders real Compose config without a daemon. A
    # linked worktree need not contain the operator's .env; never copy secrets.
    # Copy the exact deploy inputs into a committed synthetic checkout; the script reads its own
    # repository, never one chosen by the caller's environment.
    for relative in ("scripts/deploy-compose.sh", "scripts/source-build-images.tsv", "docker-compose.yml"):
        target = tmp_path / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(ROOT / relative, target)
    _install_web_access(tmp_path)
    _git(tmp_path, "init", "-q")
    _git(tmp_path, "add", "-A")
    _git(tmp_path, "commit", "-q", "-m", "fixture")
    (tmp_path / ".env").write_text("# synthetic contract environment\n", encoding="utf-8")
    (tmp_path / "bin").mkdir()
    _docker_network_stub(tmp_path / "bin")
    env = _git_env()
    env["PATH"] = f"{tmp_path / 'bin'}:{env['PATH']}"
    script = tmp_path / "scripts/deploy-compose.sh"
    result = subprocess.run(
        [
            "bash",
            str(script),
            "--check",
            "--namespace",
            "local/contract",
            "--tag",
            "test-tag",
        ],
        cwd=tmp_path,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert result.returncode == 0, result.stderr
    assert "services=10 images=9" in result.stdout

    env["IMAGE_TAG"] = "ambient-tag"
    rejected = subprocess.run(
        ["bash", str(script), "--check"],
        cwd=ROOT,
        env=env,
        text=True,
        capture_output=True,
        check=False,
    )
    assert rejected.returncode == 2
    assert "명시적 CLI 인자" in rejected.stderr




def test_runtime_secret_provisioning_owns_portfolio_hmac_without_printing_values():
    source = (ROOT / "scripts/provision-runtime-secrets.sh").read_text(encoding="utf-8")

    assert "PORTFOLIO_ACCOUNT_HMAC_HOST_FILE" in source
    assert "portfolio-account-hmac-key" in source
    assert 'provision "$PORTFOLIO_HMAC_SECRET"' in source
    assert "secrets.token_hex(32)" in source
    assert "values not displayed" in source

    materializer = (ROOT / "scripts/materialize-owner-secret-files.py").read_text(
        encoding="utf-8"
    )
    assert normalize_source('"tradingagents-web": TRADINGAGENTS_MAPPING', language="python") in normalize_source(materializer, language="python")
    assert normalize_source('"tradingagents-cli": TRADINGAGENTS_MAPPING', language="python") in normalize_source(materializer, language="python")
    assert normalize_source('"context-service": CONTEXT_SERVICE_MAPPING', language="python") in normalize_source(materializer, language="python")
    assert normalize_source('"context-service": Path("context-service/credentials")', language="python") in normalize_source(materializer, language="python")






def test_ls_market_feed_uses_explicit_config_and_coordinator_secret_only():
    feed = _load_compose()["services"]["ls-market-feed"]

    assert "env_file" not in feed
    assert set(feed["secrets"]) == {"ls_coordinator_market_feed"}
    assert feed["environment"]["LS_COORDINATOR_AUTH_SECRET_FILE"] == (
        "/run/secrets/ls_coordinator_market_feed"
    )










def test_wts_ls_pool_has_only_prod_credential_input():
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text())["services"]
    env = services["ls-coordinator"]["environment"]
    assert "LS_PROD_APP" not in env and "LS_PROD_SEC" not in env
    assert env["LS_COORDINATOR_CREDENTIALS_DIR"] == "/run/secrets/ls-coordinator-credentials"
    assert not any(key.startswith("LS_WS_") for key in env)



def _materializer():
    spec = importlib.util.spec_from_file_location(
        "wts_key_files_materializer", ROOT / "scripts/materialize-owner-secret-files.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_owner_secret_fingerprint_tracks_file_metadata_not_values(tmp_path):
    module = _materializer()
    key = tmp_path / "kis-prod-app"
    key.write_text("value-a")
    os.utime(key, ns=(1_000_000_000, 1_000_000_000))
    before = module.secret_fingerprint(tmp_path)
    key.write_text("value-b")  # same size and mtime, different value
    os.utime(key, ns=(1_000_000_000, 1_000_000_000))
    assert module.secret_fingerprint(tmp_path) == before
    os.utime(key, ns=(2_000_000_000, 2_000_000_000))
    assert module.secret_fingerprint(tmp_path) != before


def test_materializer_removes_temp_file_when_replace_fails(tmp_path, monkeypatch):
    module = _materializer()

    def broken_replace(_source, _target):
        raise OSError("injected replace failure")

    monkeypatch.setattr(module.os, "replace", broken_replace)
    try:
        module.atomic_write_secret(tmp_path / "ls-prod-app", "synthetic")
    except OSError as error:
        assert "injected" in str(error)
    else:
        raise AssertionError("replace failure must propagate")
    assert list(tmp_path.iterdir()) == []



def test_materializer_short_write_keeps_existing_file_and_retry_updates(tmp_path, monkeypatch):
    module = _materializer()
    target = tmp_path / "kis-prod-app"
    target.write_text("old-value")
    target.chmod(0o600)
    real_write = os.write
    calls = []

    def short_write(fd, data):
        calls.append(len(data))
        return real_write(fd, bytes(data[:3])) if len(calls) == 1 else 0

    monkeypatch.setattr(module.os, "write", short_write)
    try:
        module.atomic_write_secret(target, "new-value")
    except OSError:
        pass
    assert target.read_text() == "old-value"
    assert sorted(path.name for path in tmp_path.iterdir()) == ["kis-prod-app"]
    monkeypatch.setattr(module.os, "write", real_write)
    assert module.atomic_write_secret(target, "new-value") is True  # retry completes
    assert target.read_text() == "new-value"


def test_materializer_env_inline_comment_and_interpolation(tmp_path):
    script = ROOT / "scripts/materialize-owner-secret-files.py"
    secrets = tmp_path / "secrets"
    (secrets / "core-engine").mkdir(parents=True)
    kept = secrets / "core-engine/kis-prod-sec"
    kept.write_text("old-sec")
    kept.chmod(0o600)
    env_file = tmp_path / ".env"

    def run():
        return subprocess.run([sys.executable, str(script), "--env-file", str(env_file), "--secrets-root",
                               str(secrets)], text=True, capture_output=True, check=False)

    env_file.write_text("KIS_PROD_APP=new-app # memo\nKIS_PROD_SEC= # keep the file\n")
    result = run()
    assert result.returncode == 0, result.stderr
    assert (secrets / "core-engine/kis-prod-app").read_text() == "new-app"
    assert kept.read_text() == "old-sec"

    env_file.write_text("KIS_PROD_APP=new-app\nLS_PROD_APP=${OTHER_KEY}\n")
    result = run()
    assert result.returncode != 0 and "LS_PROD_APP" in result.stderr
    assert not (secrets / "ls-coordinator/credentials/ls-prod-app").exists()



def test_materializer_env_escaped_double_quote_matches_compose(tmp_path):
    env_file = tmp_path / ".env"
    env_file.write_text('REDDIT_USER_AGENT="synthetic \\"client\\"" # memo\n'
                        "KIS_PROD_APP='lit\\\\$x'\n", encoding="utf-8")
    values, interpolated = _materializer().parse_env(env_file)
    assert values["REDDIT_USER_AGENT"] == 'synthetic "client"'
    assert values["KIS_PROD_APP"] == "lit\\\\$x" and not interpolated


def test_core_engine_has_no_env_file_and_only_owner_file_credentials():
    # CREDENTIAL-OWNER: no WTS service injects .env wholesale after core-engine's
    # env_file removal, so other services' secrets can never reach this process.
    services = _load_compose()["services"]
    for name, service in services.items():
        assert "env_file" not in service, f"{name} still injects .env wholesale"
    core = services["core-engine"]
    env = core["environment"]
    forbidden = {
        "KIS_PROD_APP", "KIS_PROD_SEC", "KIS_HTS_ID", "KIS_PROD_ACCOUNT", "KIS_USER_AGENT",
        "KIWOOM_PROD_APP_KEY", "KIWOOM_PROD_SECRET_KEY", "KIWOOM_PROD_ACCOUNT",
        "LS_PROD_ACCOUNT", "LS_PROD_APP", "LS_PROD_SEC", "LS_PROD_ACCOUNT_PASSWORD",
        "TOSSINVEST_PROD_APP_KEY", "TOSSINVEST_PROD_SECRET_KEY",
    }
    assert forbidden.isdisjoint(env)
    assert not any(key.endswith("_API_KEY") for key in env)
    assert env["CORE_ENGINE_CREDENTIALS_DIR"] == "/run/secrets/core-engine"
    assert env["FILL_NOTICE_SOURCE"] == "${FILL_NOTICE_SOURCE:-socket}"
    assert env["KIWOOM_PROD_URL"] == "${KIWOOM_PROD_URL:-}"
    assert env["KIWOOM_PROD_WS_URL"] == "${KIWOOM_PROD_WS_URL:-wss://api.kiwoom.com:10000}"
    assert env["LS_PROD_WS_URL"] == "${LS_PROD_WS_URL:-wss://openapi.ls-sec.co.kr:9443/websocket}"
    # LS REST stays on the central coordinator-only egress boundary.
    assert env["LS_PROD_URL"] == ""
    assert env["KIS_PRODUCT_CODE"] == "${KIS_PRODUCT_CODE:-01}"
    module = _materializer()
    assert module.SERVICE_MAPPINGS["core-engine"] == {
        "KIS_PROD_APP": "kis-prod-app",
        "KIS_PROD_SEC": "kis-prod-sec",
        "KIS_HTS_ID": "kis-hts-id",
        "KIS_PROD_ACCOUNT": "kis-prod-account",
        "KIS_USER_AGENT": "kis-user-agent",
        "LS_PROD_ACCOUNT": "ls-prod-account",
        "KIWOOM_PROD_ACCOUNT": "kiwoom-prod-account",
        "KIWOOM_PROD_APP_KEY": "kiwoom-prod-app-key",
        "KIWOOM_PROD_SECRET_KEY": "kiwoom-prod-secret-key",
    }
    assert module.SERVICE_DIRECTORIES["core-engine"] == Path("core-engine")


_DEPLOY_DOCKER_MOCK = r'''#!/usr/bin/env python3
import csv, json, os, sys
args = sys.argv[1:]
fingerprints = {k: v for k, v in os.environ.items() if k.endswith("_OWNER_SECRET_FINGERPRINT")}
with open(os.environ["MOCK_CALL_LOG"], "a") as log:
    log.write(json.dumps({"args": args, "fingerprints": fingerprints}) + "\n")
revision = os.environ.get("IMAGE_REVISION") or os.environ["MOCK_REVISION"]
rows = list(csv.reader(open(os.environ["MOCK_TSV"]), delimiter="\t"))
if args[0] == "compose":
    start = args.index("docker-compose.yml") + 1
    while args[start] == "-f":
        start += 2  # image override and generated web-access files
    tail = args[start:]
    if tail[:1] == ["build"] and os.environ.get("MOCK_EDIT_DURING_BUILD"):
        open(os.environ["MOCK_EDIT_DURING_BUILD"], "a").close()  # source changes while building
    fail_once = os.environ["MOCK_FAIL_WAIT"]
    if tail[:3] == ["up", "-d", "--wait"] and os.path.exists(fail_once):
        os.remove(fail_once)
        sys.exit(1)
    if tail[-3:] == ["config", "--format", "json"]:
        builds = json.loads(os.environ["MOCK_BUILDS"])
        volumes = json.loads(os.environ.get("MOCK_VOLUMES", "{}"))
        print(json.dumps({"services": {s: {"image": f"local/{o}:t", "volumes": volumes.get(s, []),
                                           "build": {"args": {"VCS_REF": revision}, **builds[s]}}
                                       for s, o, _ in rows}}))
    elif tail[:3] == ["ps", "--all", "--quiet"]:
        print("cid-" + tail[3])
    sys.exit(0)
if args[:2] == ["buildx", "bake"] and "--push" not in args and os.environ.get("MOCK_EDIT_DURING_BUILD"):
    open(os.environ["MOCK_EDIT_DURING_BUILD"], "a").close()  # source changes while baking
def live_mounts(service):
    declared = json.loads(os.environ.get("MOCK_VOLUMES", "{}")).get(service, [])
    missing = os.environ.get("MOCK_MISSING_MOUNT", "")  # "service:target"
    return [v for v in declared if f"{service}:{v['target']}" != missing]


if args[:2] == ["image", "inspect"]:
    print("stale-revision" if args[-1] == os.environ.get("MOCK_STALE_IMAGE") else revision)
elif args[0] == "inspect":
    fmt = args[2]
    if "json .Mounts" in fmt:
        print(json.dumps([{"Type": "bind", "Source": "/host" + v["target"], "Destination": v["target"],
                           "RW": not v.get("read_only", False)} for v in live_mounts(args[3][4:])]))
    else:
        print("healthy" if "Health" in fmt else "running" if "State.Status" in fmt else revision)
elif args[0] == "exec":
    service, command = args[1][4:], args[2:]
    if command[:2] == ["cat", "/proc/1/mountinfo"]:
        for n, v in enumerate(live_mounts(service)):
            mode = "ro" if v.get("read_only") else "rw"
            print(f"{n + 40} 30 8:1 /host{v['target']} {v['target']} {mode},relatime - ext4 /dev/sda1 rw")
    elif command[:1] == ["test"]:
        sys.exit(1 if os.environ.get("MOCK_NO_CALENDAR_FILE") == service else 0)
    elif command[:2] == ["wget", "-qO-"]:
        bad = os.environ.get("MOCK_CALENDAR_UNHEALTHY") == service
        print(json.dumps({"status": "ready", "calendar_reader": {"status": "unavailable" if bad else "healthy"}}))
'''


# Variables that make git ignore the directory it is run in and act on another repository.
# A fixture helper that inherits them from the caller writes into that repository.
GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                      "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in GIT_REPOSITORY_ENV}


def _git(cwd, *args):
    return subprocess.check_output(["git", "-C", str(cwd), "-c", "user.name=contract",
                                    "-c", "user.email=contract@example.invalid",
                                    "-c", "commit.gpgsign=false", *args], env=_git_env(), text=True).strip()


def test_fixture_git_helper_ignores_inherited_repository_variables(tmp_path, monkeypatch):
    """GIT_DIR from the caller must not redirect fixture git calls into another repository.

    Both repositories are throwaway: `other` plays the repository the caller's environment points at.
    """
    other, fixture = tmp_path / "other", tmp_path / "fixture"
    other.mkdir()
    fixture.mkdir()
    clean = _git_env()
    for args in (("init", "-q"), ("-c", "user.name=a", "-c", "user.email=a@example.invalid",
                                  "commit", "-q", "--allow-empty", "-m", "base")):
        subprocess.run(["git", "-C", str(other), *args], env=clean, check=True)

    def snapshot():
        return ((other / ".git/config").read_text(), (other / ".git/HEAD").read_text(),
                subprocess.check_output(["git", "-C", str(other), "rev-parse", "HEAD"], env=clean, text=True),
                subprocess.check_output(["git", "-C", str(other), "count-objects"], env=clean, text=True))

    before = snapshot()
    monkeypatch.setenv("GIT_DIR", str(other / ".git"))
    monkeypatch.setenv("GIT_WORK_TREE", str(other))
    monkeypatch.setenv("GIT_INDEX_FILE", str(other / ".git/index"))
    (fixture / "f.txt").write_text("x", encoding="utf-8")
    _git(fixture, "init", "-q")
    _git(fixture, "add", "-A")
    _git(fixture, "commit", "-q", "-m", "fixture")
    assert (fixture / ".git").is_dir()
    assert snapshot() == before


def _deploy_harness(tmp_path):
    """docker is a synthetic recorder; the real deploy script and materializer run on fixtures.

    The fixtures are a committed synthetic Git checkout, so the build-input cleanliness gate
    sees only the fixture tree, never the developer's worktree.
    """
    for relative in ("scripts/deploy-compose.sh", "scripts/push-images.sh", "scripts/build-images.sh",
                     "scripts/source-build-images.tsv",
                     "scripts/materialize-owner-secret-files.py", "docker-compose.yml"):
        target = tmp_path / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(ROOT / relative, target)
    # Real build contexts with their real .dockerignore files and the real .gitignore, so the
    # build-input gate judges the same ignore rules as a checkout.
    builds = {}
    for name, service in _load_compose()["services"].items():
        if "build" not in service:
            continue
        context = tmp_path / service["build"]["context"]
        dockerfile = service["build"].get("dockerfile", "Dockerfile")
        builds[name] = {"context": str(context), "dockerfile": dockerfile}
        for relative in (Path(service["build"]["context"]) / ".dockerignore",
                         Path(service["build"]["context"]) / dockerfile,
                         Path(service["build"]["context"]) / (dockerfile + ".dockerignore")):
            if (ROOT / relative).exists():
                (tmp_path / relative).parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(ROOT / relative, tmp_path / relative)
    (tmp_path / ".gitignore").write_text((ROOT / ".gitignore").read_text(encoding="utf-8")
                                         + "\n/bin/\n/calls.jsonl\n/fail-wait-once\n", encoding="utf-8")
    _install_web_access(tmp_path)
    _git(tmp_path, "init", "-q")
    _git(tmp_path, "add", "-A")
    _git(tmp_path, "commit", "-q", "-m", "fixture")
    (tmp_path / ".env").write_text("KIS_PROD_APP=synthetic-app\nKIS_PROD_SEC=synthetic-sec\n"
                                   "LS_PROD_APP=synthetic-ls-app\nLS_PROD_SEC=\n", encoding="utf-8")
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    (bin_dir / "docker").write_text(_DEPLOY_DOCKER_MOCK)
    (bin_dir / "docker").chmod(0o755)
    calls = tmp_path / "calls.jsonl"
    volumes = {}
    for name, service in _load_compose()["services"].items():
        for entry in service.get("volumes", []):
            match = re.search(r":(/[^:]*)(?::(ro|rw))?$", entry) if isinstance(entry, str) else None
            if match and entry.startswith(("$", ".", "/")):
                volumes.setdefault(name, []).append(
                    {"type": "bind", "target": match.group(1), "read_only": match.group(2) == "ro"})
    env = _git_env()
    env.update(
        PATH=f"{bin_dir}:{env['PATH']}", MOCK_CALL_LOG=str(calls), MOCK_VOLUMES=json.dumps(volumes),
        MOCK_TSV=str(tmp_path / "scripts/source-build-images.tsv"),
        MOCK_BUILDS=json.dumps(builds),
        MOCK_FAIL_WAIT=str(tmp_path / "fail-wait-once"),
        MOCK_REVISION=_git(tmp_path, "rev-parse", "HEAD"),
    )
    env.pop("IMAGE_REVISION", None)

    def deploy(*, expect_ok: bool = True) -> dict[str, str]:
        """Run one deploy; return the fingerprints exported to the last compose up."""
        calls.write_text("")
        result = subprocess.run(["bash", str(tmp_path / "scripts/deploy-compose.sh")], cwd=tmp_path,
                                env=env, text=True, capture_output=True, check=False)
        assert (result.returncode == 0) == expect_ok, result.stderr
        assert "synthetic" not in result.stdout + result.stderr
        records = [json.loads(line) for line in calls.read_text().splitlines()]
        assert not any("--force-recreate" in r["args"] for r in records)
        ups = [r for r in records if "up" in r["args"]]
        assert ups and all(r["fingerprints"] == ups[0]["fingerprints"] for r in ups)
        return ups[-1]["fingerprints"]

    deploy.env = env
    return deploy


def test_deploy_passes_value_free_secret_fingerprints_to_plain_compose_up(tmp_path):
    module = _materializer()
    services = _load_compose()["services"]
    for service in module.SERVICE_MAPPINGS:
        label = services[service]["labels"]["mytradingdesk.owner-secret-fingerprint"]
        assert label == "${" + module.fingerprint_variable(service) + ":-unmaterialized}", service
    deploy = _deploy_harness(tmp_path)
    first = deploy()
    assert set(first) == {module.fingerprint_variable(s) for s in module.SERVICE_MAPPINGS}
    secrets = tmp_path / "data/secrets"
    assert (secrets / "core-engine/kis-prod-app").read_text() == "synthetic-app"
    assert not (secrets / "ls-coordinator/credentials/ls-prod-sec").exists()  # empty value: no file
    assert deploy() == first  # unchanged .env: same labels, compose keeps containers

    (tmp_path / ".env").write_text("KIS_PROD_APP=synthetic-app-2\nKIS_PROD_SEC=synthetic-sec\nLS_PROD_APP=\n",
                                   encoding="utf-8")  # rotated KIS key, LS value cleared
    rotated = deploy()
    changed = {name for name in first if first[name] != rotated[name]}
    assert changed == {"API_GATEWAY_OWNER_SECRET_FINGERPRINT", "CORE_ENGINE_OWNER_SECRET_FINGERPRINT"}
    assert (secrets / "ls-coordinator/credentials/ls-prod-app").read_text() == "synthetic-ls-app"


def test_deploy_retry_after_failed_recreate_passes_the_new_fingerprints_again(tmp_path):
    deploy = _deploy_harness(tmp_path)
    first = deploy()
    (tmp_path / ".env").write_text("KIS_PROD_APP=synthetic-app-2\nKIS_PROD_SEC=synthetic-sec\n",
                                   encoding="utf-8")
    (tmp_path / "fail-wait-once").write_text("")  # files replaced, then compose up --wait fails
    attempted = deploy(expect_ok=False)
    assert attempted["CORE_ENGINE_OWNER_SECRET_FINGERPRINT"] != first["CORE_ENGINE_OWNER_SECRET_FINGERPRINT"]
    # Retry: the files already match .env, yet the containers still carry the old label.
    assert deploy() == attempted



def test_deploy_stops_before_compose_when_secrets_root_is_not_writable(tmp_path):
    if os.geteuid() == 0:
        pytest.skip("root ignores directory permissions")
    deploy = _deploy_harness(tmp_path)
    secrets = tmp_path / "data/secrets"
    secrets.mkdir(parents=True)
    secrets.chmod(0o500)
    try:
        result = subprocess.run(["bash", str(tmp_path / "scripts/deploy-compose.sh")], cwd=tmp_path,
                                env=deploy.env, text=True, capture_output=True, check=False)
    finally:
        secrets.chmod(0o700)
    assert result.returncode != 0
    assert "Permission" in result.stderr
    records = [json.loads(line) for line in (tmp_path / "calls.jsonl").read_text().splitlines()]
    assert not any("up" in r["args"] for r in records)


def _run_script(tmp_path, env, script, *args):
    (tmp_path / "calls.jsonl").write_text("")
    result = subprocess.run(["bash", str(tmp_path / "scripts" / script), *args], cwd=tmp_path,
                            env=env, text=True, capture_output=True, check=False)
    records = [json.loads(line)["args"] for line in (tmp_path / "calls.jsonl").read_text().splitlines()]
    return result, records


def _compose_tail(records, verb):
    return [r for r in records if r[0] == "compose" and _tail_after_files(r)[:1] == [verb]]


def _tail_after_files(record):
    i = record.index("docker-compose.yml") + 1
    while record[i] == "-f":
        i += 2
    return record[i:]


def test_go_build_dependencies_are_in_each_service_context(tmp_path):
    builds_to_check = {
        "api-gateway": ".",
        "ls-coordinator": ".",
        "ls-market-feed": "./...",
    }
    services = _load_compose()["services"]
    go_env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOFLAGS="", GOWORK="off")
    missing = {}
    for service, target in builds_to_check.items():
        build = services[service]["build"]
        module = (ROOT / build["context"] / build["dockerfile"]).parent
        listed = subprocess.check_output(
            ["go", "list", "-buildvcs=false", "-mod=readonly", "-deps", "-f",
             '{{range .GoFiles}}{{$.Dir}}/{{.}}{{"\\n"}}{{end}}', target],
            cwd=module, env=go_env, text=True,
        )
        paths = map(Path, listed.splitlines())
        files = sorted({p.relative_to(ROOT).as_posix() for p in paths if p.is_relative_to(ROOT)})
        assert files, f"{service}: go list returned no repository Go files"

        fixture = tmp_path / service
        deploy = _deploy_harness(fixture)
        builds = json.loads(deploy.env["MOCK_BUILDS"])
        # Exercise the deploy guard for this context alone. Other services' mock
        # contexts stay empty so their ignore rules cannot mask an exclusion.
        empty = fixture / "empty-context"
        empty.mkdir()
        for name in builds.keys() - {service}:
            builds[name] = {"context": str(empty), "dockerfile": "Dockerfile"}
        for relative in files:
            probe = fixture / relative
            probe.parent.mkdir(parents=True, exist_ok=True)
            probe.touch()
        # Stage the probes so the guard reports each file instead of a directory.
        _git(fixture, "add", "--force", "--", *files)
        env = dict(deploy.env, MOCK_BUILDS=json.dumps(builds))
        result, _ = _run_script(fixture, env, "deploy-compose.sh", "--build-only")
        assert result.returncode == 2 and "빌드 입력이 revision" in result.stderr, result.stderr
        excluded = sorted(set(files) - set(result.stderr.splitlines()))
        if excluded:
            missing[service] = excluded

    assert not missing, f"Go dependencies excluded from their Docker build contexts: {missing}"


# --- W#62: 9개 소스 빌드 서비스의 이미지 빌드 문맥 게이트 -------------------------------------
# Dockerfile COPY 원천과 빌드에 꼭 필요한 계약·잠금·소스 파일이 그 문맥의 .dockerignore 에 가려지지
# 않는지 정적으로 확인한다. 이미지 빌드를 돌리지 않으므로 호스트에서 다 보이는 파일이 Docker 문맥에서
# 빠져 빌드만 깨지는 사고(N46류)를 전체 검사에서 잡는다. ignore 해석은 배포 스크립트의 것을 그대로 쓴다.
def _ignore_matcher():
    text = (ROOT / "scripts/deploy-compose.sh").read_text(encoding="utf-8")
    body = text.split("<<'PY'\n", 1)[1].split("\ndef first_included", 1)[0]
    namespace: dict = {}
    exec(compile(body, "deploy-compose.sh:ignore-matcher", "exec"), namespace)  # noqa: S102 - 저장소 자체 코드
    return namespace["compile_pattern"], namespace["excluded"]


def _parse_ignore(text, compile_pattern):
    patterns = []
    for line in text.splitlines():
        if line.startswith("#"):
            continue
        line = line.strip()
        if not line:
            continue
        negated = line[0] == "!"
        if negated:
            line = line[1:].strip()
        if line:
            line = os.path.normpath(line)
            if len(line) > 1 and line[0] == "/":
                line = line[1:]
        patterns.append((negated, line, compile_pattern(line)))
    return patterns


def _copy_sources(dockerfile_text):
    """비-`--from` COPY/ADD 의 원천 인자. 줄 이음과 `--chown` 같은 옵션은 처리한다."""
    sources = []
    for line in re.sub(r"\\\r?\n", " ", dockerfile_text).splitlines():
        parts = line.split()
        if len(parts) < 3 or parts[0].upper() not in ("COPY", "ADD"):
            continue
        flags = [p for p in parts[1:] if p.startswith("--")]
        args = [p for p in parts[1:] if not p.startswith("--")]
        if any(f.startswith("--from=") for f in flags) or any(a.startswith("<<") for a in args):
            continue
        sources.extend(args[:-1])
    return sources


def _glob_regex(pattern):
    out, i = "", 0
    while i < len(pattern):
        ch = pattern[i]
        i += 1
        if ch == "*":
            out += "[^/]*"
        elif ch == "?":
            out += "[^/]"
        elif ch == "[":
            end = pattern.find("]", i)
            out += re.escape(ch) if end < 0 else "[" + pattern[i:end] + "]"
            i = i if end < 0 else end + 1
        else:
            out += re.escape(ch)
    return re.compile(out + "$")


def _expand_source(context_rel, source, tracked):
    """COPY 원천 하나가 가리키는 저장소 상대 경로(추적 파일)들. 디렉터리는 그 아래 전부."""
    rel = os.path.normpath(source.lstrip("/"))
    prefix = "" if context_rel in ("", ".") else context_rel.rstrip("/") + "/"
    base = prefix if rel == "." else prefix + rel
    if rel == ".":
        return sorted(p for p in tracked if p.startswith(prefix))
    regex = _glob_regex(base)
    hits = set()
    for path in tracked:
        parts = path.split("/")
        if any(regex.match("/".join(parts[:k])) for k in range(1, len(parts) + 1)):
            hits.add(path)
    return sorted(hits)


def _context_violations(service, context_rel, dockerfile_text, ignore_text, tracked, required, tree_required=()):
    """빌드 문맥에서 누락되는 필수 입력 목록(서비스·경로 지목). 비면 통과."""
    compile_pattern, excluded = _ignore_matcher()
    patterns = _parse_ignore(ignore_text, compile_pattern)
    prefix = "" if context_rel in ("", ".") else context_rel.rstrip("/") + "/"

    def kept(path):
        return path.startswith(prefix) and not excluded(patterns, path[len(prefix):])

    problems = []
    for source in _copy_sources(dockerfile_text):
        files = _expand_source(context_rel, source, tracked)
        if not files:
            problems.append(f"{service}: COPY 원천이 저장소에 없음: {source}")
        elif not any(kept(p) for p in files):
            problems.append(f"{service}: COPY 원천이 .dockerignore 로 모두 제외됨: {source}")
    for path in required:
        if path not in tracked:
            problems.append(f"{service}: 필수 입력이 저장소에 없음: {path}")
        elif not kept(path):
            problems.append(f"{service}: 필수 입력이 빌드 문맥에서 제외됨: {path}")
    for tree in tree_required:
        for path in sorted(p for p in tracked if p.startswith(tree.rstrip("/") + "/")):
            if not kept(path):
                problems.append(f"{service}: 필수 입력이 빌드 문맥에서 제외됨: {path}")
    return problems


_GO_EMBED = re.compile(r"^//go:embed\s+(.+)$", re.M)


def _go_embed_targets(tracked):
    """운영 .go 파일의 //go:embed 패턴이 가리키는 추적 파일 경로."""
    targets = set()
    for path in tracked:
        if not path.endswith(".go") or path.endswith("_test.go") or not (ROOT / path).is_file():
            continue
        for match in _GO_EMBED.finditer((ROOT / path).read_text(encoding="utf-8")):
            for pattern in shlex.split(match.group(1)):
                found = _expand_source("", os.path.normpath(os.path.join(os.path.dirname(path), pattern)), tracked)
                targets.update(found or [os.path.join(os.path.dirname(path), pattern)])
    return targets


def _service_requirements(service, tracked):
    """서비스별로 Dockerfile COPY 만으로는 안 드러나는 빌드 필수 입력(저장소 상대 경로)."""
    oa = "apps/open-trading-api/"
    required, trees = [], []
    if service in ("api-gateway", "ls-coordinator", "ls-market-feed"):
        module = {"api-gateway": "api-gateway-go", "ls-coordinator": "ls-coordinator",
                  "ls-market-feed": "ls-market-feed"}[service]
        for name in (module, "order-guard-go"):
            required += [p for p in (f"{oa}{name}/go.mod", f"{oa}{name}/go.sum") if p in tracked or p.endswith("go.mod")]
        embeds = {p for p in _go_embed_targets(tracked)
                  if p.startswith(f"{oa}{module}/") or p.startswith(f"{oa}order-guard-go/")}
        required += sorted(embeds)
    elif service == "core-engine":
        required += [f"{oa}core-engine-rust/Cargo.toml", f"{oa}core-engine-rust/Cargo.lock"]
        trees += [f"{oa}core-engine-rust/src"]
        required += [t.relative_to(ROOT).as_posix() for _s, _l, t in _production_includes()]
    elif service in ("workspace-ui", "watch-bot-live-ui"):
        fe = f"{oa}strategy_builder/frontend/"
        required += [fe + n for n in ("package.json", "package-lock.json", "next.config.ts", "tsconfig.json",
                                      "middleware.ts", "postcss.config.mjs")]
        trees += [fe + "src"]
    elif service == "tradingagents-web":
        ta = "apps/tradingagents/"
        required += [ta + n for n in ("pyproject.toml", "docker-entrypoint.sh", "LICENSE", "NOTICE")]
        required += ["apps/py-shared/pyproject.toml"]
        trees += [ta + "tradingagents", ta + "cli", "apps/py-shared/mtd_shared"]
    elif service == "context-service":
        required += [
            "apps/py-shared/pyproject.toml",
            "apps/tradingagents/pyproject.toml",
            "apps/context-service/pyproject.toml",
        ]
        trees += [
            "apps/py-shared/mtd_shared",
            "apps/tradingagents/tradingagents",
            "apps/tradingagents/cli",
            "apps/context-service/service",
        ]
    elif service == "web-gateway":
        required += ["apps/web-gateway/nginx.conf"]
        trees += ["apps/web-gateway/html", f"{oa}frontend-shared/src/design"]
    return sorted(set(required)), trees


def _tracked_files():
    out = subprocess.check_output(["git", "ls-files", "-z"], cwd=ROOT, env=_git_env()).decode("utf-8", "surrogateescape")
    return {p for p in out.split("\0") if p}


def _real_context_inputs(service, build):
    context = (ROOT / build["context"]).resolve()
    dockerfile = context / build.get("dockerfile", "Dockerfile")
    ignore = Path(str(dockerfile) + ".dockerignore")
    if not ignore.exists():
        ignore = context / ".dockerignore"
    ignore_text = ignore.read_text(encoding="utf-8") if ignore.exists() else ""
    return context.relative_to(ROOT).as_posix(), dockerfile.read_text(encoding="utf-8"), ignore_text


def test_every_source_build_context_contains_its_dockerfile_and_required_inputs():
    services = _load_compose()["services"]
    rows = [line.split("\t") for line in (ROOT / "scripts/source-build-images.tsv").read_text().splitlines()]
    build_services = sorted(r[0] for r in rows if r[2] == "build")
    assert len(build_services) == 9, build_services
    tracked = _tracked_files()
    problems = []
    for service in build_services:
        context_rel, dockerfile_text, ignore_text = _real_context_inputs(service, services[service]["build"])
        required, trees = _service_requirements(service, tracked)
        assert required, f"{service}: 필수 입력 목록이 비었다(검사기 0건)"
        problems += _context_violations(service, context_rel, dockerfile_text, ignore_text, tracked, required, trees)
    assert not problems, "이미지 빌드 문맥 누락:\n" + "\n".join(problems)


def test_build_context_gate_names_the_service_and_path_when_a_required_input_is_ignored():
    # 합성 문맥: 저장소 루트가 문맥, ignore 가 `*` 뒤에 필요한 파일만 다시 넣는다.
    tracked = {"app/Cargo.toml", "app/Cargo.lock", "app/src/main.rs", "contracts/a.json"}
    dockerfile = "COPY app/Cargo.toml app/Cargo.lock ./\nCOPY contracts/a.json /app/\nCOPY app/src ./src\n"
    good = "*\n!app/Cargo.toml\n!app/Cargo.lock\n!app/src/**\n!contracts/**\n"
    required = ["app/Cargo.lock", "contracts/a.json"]
    assert _context_violations("svc", ".", dockerfile, good, tracked, required, ["app/src"]) == []

    # 필수 계약 파일을 다시 넣는 줄을 뺀다 → COPY 원천과 필수 입력 양쪽에서 서비스·경로를 지목한다.
    bad = good.replace("!contracts/**\n", "")
    found = _context_violations("svc", ".", dockerfile, bad, tracked, required, ["app/src"])
    assert found == ["svc: COPY 원천이 .dockerignore 로 모두 제외됨: contracts/a.json",
                     "svc: 필수 입력이 빌드 문맥에서 제외됨: contracts/a.json"], found
    # 잠금 파일 하나만 빠져도 그 경로가 지목된다.
    found = _context_violations("svc", ".", dockerfile, good.replace("!app/Cargo.lock\n", ""), tracked, required, [])
    assert "svc: 필수 입력이 빌드 문맥에서 제외됨: app/Cargo.lock" in found, found
    # 소스 트리의 파일 하나가 제외돼도 지목된다.
    found = _context_violations("svc", ".", dockerfile, good + "app/src/main.rs\n", tracked, [], ["app/src"])
    assert "svc: 필수 입력이 빌드 문맥에서 제외됨: app/src/main.rs" in found, found
    # 저장소에 없는 COPY 원천도 지목된다.
    assert _context_violations("svc", ".", "COPY missing.json /x\n", good, tracked, [], []) == [
        "svc: COPY 원천이 저장소에 없음: missing.json"]


def test_verify_checks_live_bind_mounts_and_calendar_visibility_inside_containers(tmp_path):
    # W#64: 정상 → 통과. 중첩 마운트 유실·달력 미가시·core 달력 미준비는 서비스와 경로를 지목하고 실패한다.
    deploy = _deploy_harness(tmp_path)
    volumes = json.loads(deploy.env["MOCK_VOLUMES"])
    assert {"/app/data/shared", "/app/data/shared/last-known-quotes", "/app/data/diagnostics",
            "/app/data/strategy-builder"} <= {v["target"] for v in volumes["api-gateway"]}, volumes["api-gateway"]
    assert "/app/data/operations" in {v["target"] for v in volumes["core-engine"]}

    ok, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--verify")
    assert ok.returncode == 0, ok.stderr
    assert any(r[:1] == ["exec"] and r[2:4] == ["cat", "/proc/1/mountinfo"] for r in records)
    assert any(r[:1] == ["exec"] and r[2] == "wget" for r in records)

    lost = dict(deploy.env, MOCK_MISSING_MOUNT="api-gateway:/app/data/shared/last-known-quotes")
    result, _ = _run_script(tmp_path, lost, "deploy-compose.sh", "--verify")
    assert result.returncode == 1, result.stdout
    assert "api-gateway: /app/data/shared/last-known-quotes" in result.stderr, result.stderr
    assert "배포 revision 확인 완료" not in result.stdout

    no_file = dict(deploy.env, MOCK_NO_CALENDAR_FILE="core-engine")
    result, _ = _run_script(tmp_path, no_file, "deploy-compose.sh", "--verify")
    assert result.returncode == 1 and "core-engine" in result.stderr and "wts-calendar.json" in result.stderr, result.stderr

    unhealthy = dict(deploy.env, MOCK_CALENDAR_UNHEALTHY="core-engine")
    result, _ = _run_script(tmp_path, unhealthy, "deploy-compose.sh", "--verify")
    assert result.returncode == 1 and "core-engine: calendar_reader.status" in result.stderr, result.stderr


def test_build_refuses_to_label_uncommitted_build_inputs_with_head(tmp_path):
    # D20: a HEAD label is valid only when every file in a build context that its
    # .dockerignore keeps (plus Dockerfile, ignore file, compose file) matches HEAD.
    deploy = _deploy_harness(tmp_path)
    frontend = tmp_path / "apps/open-trading-api/strategy_builder/frontend"
    # Outside every context's kept set: root note and git-ignored .env are excluded by the root .dockerignore.
    (tmp_path / "review-note.txt").write_text("x")
    (tmp_path / "docs").mkdir()
    (tmp_path / "docs/draft.md").write_text("x")
    ok, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert ok.returncode == 0, ok.stderr
    assert len(_compose_tail(records, "build")) == 1 and "images=9" in ok.stdout

    # Excluded by the frontend .dockerignore (**/dist): never reaches the image, so allowed.
    (frontend / "public/dist").mkdir(parents=True)
    (frontend / "public/dist/sw-p10-probe.js").write_text("x")
    ok, _ = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert ok.returncode == 0, ok.stderr

    probe = frontend / "coverage/lcov.info"  # git-ignored (coverage/) but kept by the frontend context
    probe.parent.mkdir(parents=True)
    probe.write_text("x")
    assert _git(tmp_path, "check-ignore", str(probe))
    for mode in ("--build-only", None):
        dirty, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", *([mode] if mode else []))
        assert dirty.returncode == 2 and "빌드 입력 1개" in dirty.stderr and "coverage/lcov.info" in dirty.stderr, dirty.stderr
        assert not _compose_tail(records, "build") and not _compose_tail(records, "up")
    probe.unlink()

    (tmp_path / "docker-compose.yml").write_text(  # tracked edit of the build definition
        (tmp_path / "docker-compose.yml").read_text(encoding="utf-8") + "\n", encoding="utf-8")
    dirty, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert dirty.returncode == 2 and not _compose_tail(records, "build")
    _git(tmp_path, "checkout", "--", "docker-compose.yml")

    # Race: the tree changes while compose builds; the deploy must stop before any container change.
    env = dict(deploy.env, MOCK_EDIT_DURING_BUILD=str(frontend / "late-edit.ts"))
    raced, records = _run_script(tmp_path, env, "deploy-compose.sh")
    assert raced.returncode == 2 and "빌드 뒤" in raced.stderr
    assert len(_compose_tail(records, "build")) == 1 and not _compose_tail(records, "up")


def test_build_input_guard_ignores_inherited_repository_variables(tmp_path):
    # A caller whose GIT_DIR names another repository must not make the guard judge that one.
    # `other` is a throwaway repository that has the dirty checkout state committed, so a guard
    # that followed GIT_DIR would see a clean tree and pass.
    checkout, other = tmp_path / "checkout", tmp_path / "other"
    checkout.mkdir()
    other.mkdir()
    deploy = _deploy_harness(checkout)
    _git(other, "init", "-q")
    compose = checkout / "docker-compose.yml"
    compose.write_text(compose.read_text(encoding="utf-8") + "\n", encoding="utf-8")
    foreign = ("--git-dir", str(other / ".git"), "--work-tree", str(checkout))
    _git(checkout, *foreign, "add", "-A")
    _git(checkout, *foreign, "commit", "-q", "-m", "dirty state")
    assert _git(checkout, "status", "--porcelain") == "M docker-compose.yml"
    env = dict(deploy.env, GIT_DIR=str(other / ".git"))
    dirty, records = _run_script(checkout, env, "deploy-compose.sh", "--build-only")
    assert dirty.returncode == 2 and "빌드 입력" in dirty.stderr, dirty.stderr
    assert not _compose_tail(records, "build") and not _compose_tail(records, "up")


def test_tokens_keys_and_local_artifacts_are_outside_every_build_context(tmp_path):
    # Credentials and local build/cache output must not be sent by any build context.
    deploy = _deploy_harness(tmp_path)
    ota = "apps/open-trading-api"
    for relative in (f"{ota}/backtester/data/open-trading-api/kis/tokens/KIS20260826",
                     f"{ota}/strategy_builder/data/open-trading-api/kis/tokens/KIS20260617",
                     f"{ota}/api-gateway-go/.kis_token_prod.json", f"{ota}/api-gateway-go/certs/client.key",
                     "apps/tradingagents/.env", "apps/context-service/.env.local",
                     f"{ota}/ls-market-feed/ls-market-feed", f"{ota}/core-engine-rust/target/release/core-engine-rust",
                     "apps/tradingagents/tests/__pycache__/t.cpython-312.pyc",
                     f"{ota}/strategy_builder/frontend/tsconfig.tsbuildinfo",
                     f"{ota}/strategy_builder/frontend/src/run.log"):
        (tmp_path / relative).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / relative).write_text("synthetic")
    result, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--build-only")
    assert result.returncode == 0, result.stderr
    assert len(_compose_tail(records, "build")) == 1


def test_push_with_latest_pushes_version_and_latest_only_for_a_version_tag(tmp_path):
    deploy = _deploy_harness(tmp_path)
    result, records = _run_script(tmp_path, deploy.env, "push-images.sh", "--tag", "v1.2.3", "--with-latest")
    assert result.returncode == 0, result.stderr
    pushes = [r[1] for r in records if r[0] == "push"]
    assert len(pushes) == 18 and sum(image.endswith(":latest") for image in pushes) == 9
    for extra in (("--with-latest",), ("--tag", "latest", "--with-latest"), ("--dev", "--with-latest")):
        result, records = _run_script(tmp_path, deploy.env, "push-images.sh", *extra)
        assert result.returncode == 2 and not [r for r in records if r[0] == "push"], extra


def test_build_images_entrypoint_single_arch_builds_verifies_then_pushes_version_and_latest(tmp_path):
    deploy = _deploy_harness(tmp_path)
    result, records = _run_script(tmp_path, deploy.env, "build-images.sh", "--tag", "v1.2.3", "--with-latest")
    assert result.returncode == 0, result.stderr
    assert [r for r in records if r[0] == "compose" and "build" in r]
    assert len([r for r in records if r[:2] == ["image", "inspect"]]) >= 9
    pushes = [r[1] for r in records if r[0] == "push"]
    assert len(pushes) == 18 and sum(i.endswith(":latest") for i in pushes) == 9
    assert not [r for r in records if r[:2] == ["buildx", "bake"]]


def test_build_images_multi_arch_bakes_without_push_then_checks_inputs_then_pushes(tmp_path):
    deploy = _deploy_harness(tmp_path)
    result, records = _run_script(tmp_path, deploy.env, "build-images.sh", "--multi-arch", "--tag", "v1.2.3")
    assert result.returncode == 0, result.stderr
    bakes = [r for r in records if r[:2] == ["buildx", "bake"]]
    assert len(bakes) == 2 and "--push" not in bakes[0] and "--push" in bakes[1]
    for bake in bakes:  # the resolved (mock: ":t") image reaches every target; no latest without --with-latest
        tags = [a for a in bake if ".tags=" in a]
        assert len(tags) == 9 and all(a.endswith(":t") for a in tags)
    result, records = _run_script(tmp_path, deploy.env, "build-images.sh", "--multi-arch", "--tag", "v1.2.3", "--with-latest")
    assert result.returncode == 0, result.stderr
    assert sum(a.endswith(":latest") for a in [r for r in records if r[:2] == ["buildx", "bake"]][1]) == 9


def test_build_images_multi_arch_publishes_nothing_when_inputs_change_during_bake(tmp_path):
    deploy = _deploy_harness(tmp_path)
    env = dict(deploy.env, MOCK_EDIT_DURING_BUILD=str(tmp_path / "apps/open-trading-api/api-gateway-go/stray.go"))
    result, records = _run_script(tmp_path, env, "build-images.sh", "--multi-arch", "--tag", "v1.2.3")
    assert result.returncode != 0
    bakes = [r for r in records if r[:2] == ["buildx", "bake"]]
    assert len(bakes) == 1 and "--push" not in bakes[0]


def test_push_accepts_the_nine_image_contract_and_pushes_nothing_on_bad_input(tmp_path):
    # D21: the real list mode yields 9 unique images; push must accept them and report the real count.
    deploy = _deploy_harness(tmp_path)
    pushed, records = _run_script(tmp_path, deploy.env, "push-images.sh")
    assert pushed.returncode == 0, pushed.stderr
    pushes = [r for r in records if r[0] == "push"]
    assert len(pushes) == len({r[1] for r in pushes}) == 9
    assert pushed.stdout.strip().endswith("images=9")

    stale = dict(deploy.env, MOCK_STALE_IMAGE=pushes[-1][1])  # only the last image is stale
    result, records = _run_script(tmp_path, stale, "push-images.sh")
    assert result.returncode == 1 and not [r for r in records if r[0] == "push"]

    lister = tmp_path / "scripts/deploy-compose.sh"
    images = "\n".join(r[1] for r in pushes)
    for stub in (f"printf '%s\\n' {shlex.quote(images)} | head -8",          # incomplete list
                 f"printf '%s\\n' {shlex.quote(images)}; exit 3"):            # full list, then failure
        lister.write_text(f"#!/usr/bin/env bash\n{stub}\n")
        result, records = _run_script(tmp_path, deploy.env, "push-images.sh")
        assert result.returncode != 0 and not [r for r in records if r[0] == "push"], stub


def test_compose_keeps_wts_go_rust_boundaries_without_backtest_services():
    compose = _load_compose()
    services = compose["services"]

    assert services["api-gateway"]["group_add"] == ["65532"]
    for service_name in ("api-gateway", "core-engine", "ls-coordinator", "context-service"):
        service = services[service_name]
        assert service["cap_drop"] == ["ALL"]
        assert "no-new-privileges:true" in service["security_opt"]

    assert "lean-backtester" not in services
    assert "backtester-ui" not in services
    assert "api-gateway" in services
    assert "core-engine" in services
    assert "context-service" in services
    assert "tradingagents-web" in services
    assert "workspace-ui" in services
    assert "watch-bot-live-ui" in services
    assert "strategy-builder-ui" not in services
    assert "trading-ui" not in services
    assert "watch-bot-dry-ui" not in services

    gateway_env = services["api-gateway"]["environment"]
    tradingagents_env = services["tradingagents-web"]["environment"]
    workspace_build_args = services["workspace-ui"]["build"]["args"]
    workspace_env = services["workspace-ui"]["environment"]
    watchbot_live_build_args = services["watch-bot-live-ui"]["build"]["args"]
    watchbot_live_env = services["watch-bot-live-ui"]["environment"]
    core_engine_env = services["core-engine"]["environment"]

    assert gateway_env["RUST_ENGINE_URL"] == "http://core-engine:2998"
    assert "LEAN_BACKTESTER_URL" not in gateway_env
    assert gateway_env["CONTEXT_SERVICE_URL"] == "http://context-service:8003"
    assert (
        gateway_env["TRADINGAGENTS_WEB_URL"] == "http://tradingagents-web:2999/agents"
    )
    assert gateway_env["LS_COORDINATOR_URL"] == "http://ls-coordinator:2996"
    assert gateway_env["REDIS_URL"] == "redis://redis:6379/0"
    assert (
        gateway_env["PORTFOLIO_ACCOUNT_HMAC_KEY_FILE"]
        == "/run/secrets/api-gateway/portfolio-account-hmac-key"
    )
    assert "env_file" not in services["api-gateway"]
    assert "env_file" not in services["tradingagents-web"]
    assert "env_file" not in services["tradingagents-cli"]
    assert "env_file" not in services["context-service"]
    assert gateway_env["API_GATEWAY_CREDENTIALS_DIR"] == "/run/secrets/api-gateway"
    # REST collection budgets remain until P4; WTS uses only PROD credentials.
    assert gateway_env["KIS_COLLECTION_RPS"] == "${KIS_COLLECTION_RPS:-10}"
    assert gateway_env["KIS_PROD_COLLECTION_PERCENT"] == "${KIS_PROD_COLLECTION_PERCENT:-50}"
    assert "KIS_WS_APP_2" not in gateway_env and "KIS_WS_SEC_2" not in gateway_env
    assert (
        tradingagents_env["TRADINGAGENTS_CREDENTIALS_DIR"]
        == "/run/secrets/tradingagents-web"
    )
    cli_env = services["tradingagents-cli"]["environment"]
    assert cli_env["TRADINGAGENTS_CREDENTIALS_DIR"] == "/run/secrets/tradingagents-cli"
    assert (
        cli_env["TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES"]
        == "${TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES:-}"
    )
    context_env = services["context-service"]["environment"]
    assert context_env["CONTEXT_SERVICE_CREDENTIALS_DIR"] == "/run/secrets/context-service"
    assert (
        context_env["CONTEXT_SERVICE_REQUIRED_CREDENTIAL_FILES"]
        == "${CONTEXT_SERVICE_REQUIRED_CREDENTIAL_FILES:-}"
    )
    forbidden_gateway_env = {
        "KIS_PROD_APP",
        "KIS_PROD_SEC",
        "KIS_HTS_ID",
        "KIS_PROD_ACCOUNT",
        "KIWOOM_PROD_APP_KEY",
        "KIWOOM_PROD_SECRET_KEY",
        "KIWOOM_PROD_ACCOUNT",
        "LS_PROD_ACCOUNT",
        "LS_PROD_ACCOUNT_PASSWORD",
        "TOSSINVEST_PROD_APP_KEY",
        "TOSSINVEST_PROD_SECRET_KEY",
    }
    assert forbidden_gateway_env.isdisjoint(gateway_env)
    assert not any(
        key.endswith(("_API_KEY", "_SECRET", "_PASSWORD", "_ACCOUNT"))
        for key in tradingagents_env
    )
    context_credential_names = {
        "BOK_ECOS_API_KEY",
        "FINNHUB_API_KEY",
        "FRED_API_KEY",
        "KRX_OPENAPI_KEY",
        "OPENDART_API_KEY",
        "SEC_API_USER_AGENT",
    }
    assert context_credential_names.isdisjoint(context_env)
    assert tradingagents_env["CONTEXT_SERVICE_URL"] == "http://context-service:8003"
    assert tradingagents_env["OPEN_TRADING_API_BASE_URL"] == "http://api-gateway:2997"
    assert workspace_build_args["NEXT_PUBLIC_APP_FLAVOR"] == "workspace"
    assert workspace_build_args["NEXT_PUBLIC_BASE_PATH"] == "/trading"
    assert workspace_build_args["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "dry-run"
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"]
        == "/api/auto-trading/dry-run"
    )
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        workspace_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert workspace_env["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "dry-run"
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"] == "/api/auto-trading/dry-run"
    )
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        workspace_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert watchbot_live_build_args["NEXT_PUBLIC_APP_FLAVOR"] == "watchbot"
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "live-order"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"]
        == "/api/auto-trading/live-order"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        watchbot_live_build_args["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND"] == "live-order"
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_API_PREFIX"]
        == "/api/auto-trading/live-order"
    )
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS"]
        == "${WATCH_BOT_DEFAULT_LIMIT_BASIS:-evaluation}"
    )
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_AMOUNT:-0}"
    )
    assert (
        watchbot_live_env["NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT"]
        == "${WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT:-0}"
    )
    assert core_engine_env["API_GATEWAY_INTERNAL_URL"] == "http://api-gateway:2997"
    assert core_engine_env["CONTEXT_SERVICE_URL"] == "http://context-service:8003"
    assert core_engine_env["LS_COORDINATOR_URL"] == "http://ls-coordinator:2996"
    # 단일 진입 계약: 웹 트래픽은 web-gateway(8080) 하위 경로만 쓴다. UI·피드·
    # 스크리너의 host publish는 폐기됐고, 게이트웨이/엔진/저장소는 호스트 진단
    # 전용 127.0.0.1 바인딩으로만 남는다(LAN 노출 금지).
    for retired in [
        "workspace-ui",
        "watch-bot-live-ui",
        "tradingagents-web",
        "ls-market-feed",
    ]:
        assert "ports" not in services[retired], retired
    assert services["api-gateway"]["ports"] == ["127.0.0.1:2997:2997"]
    assert services["core-engine"]["ports"] == ["127.0.0.1:2998:2998"]
    assert services["redis"]["ports"] == ["127.0.0.1:${REDIS_PORT:-6379}:6379"]
    assert services["postgres"]["ports"] == ["127.0.0.1:${POSTGRES_PORT:-5432}:5432"]
    assert "ports" not in services["web-gateway"]
    web_deps = services["web-gateway"]["depends_on"]
    assert "workspace-ui" in web_deps
    assert "watch-bot-live-ui" in web_deps
    assert "strategy-builder-ui" not in web_deps
    assert "trading-ui" not in web_deps
    assert "watch-bot-dry-ui" not in web_deps

    gateway_deps = services["api-gateway"]["depends_on"]
    assert gateway_deps["core-engine"]["condition"] == "service_healthy"
    assert "lean-backtester" not in gateway_deps
    assert "backtester-ui" not in web_deps
    assert gateway_deps["tradingagents-web"]["condition"] == "service_healthy"
    assert gateway_deps["context-service"]["condition"] == "service_healthy"


def test_track_d_volume_cutover_uses_app_roots_and_exact_domain_mounts():
    compose = _load_compose()
    services = compose["services"]

    # SPLIT P3-f: context/TradingAgents consume the core cache API; neither
    # equity nor index store mounts belong to these three consumers anymore.
    # W-U27 removes candle/backtest mounts; WTS exact mounts remain.
    expected = {
        "context-service": {
            "./data/secrets/context-service/credentials:/run/secrets/context-service:ro",
            "${CONTEXT_SERVICE_DATA_DIR:-./data/context-service}:/app/data",
            "${DIAGNOSTICS_DATA_DIR:-./data/diagnostics}/context-service:/app/data/diagnostics",
            "${TRADINGAGENTS_TOSS_EXPORTS_DIR:-./data/tradingagents/toss-exports}:/app/data/toss-exports:ro",
        },
        "tradingagents-web": {
            "${TRADINGAGENTS_DATA_DIR:-./data/tradingagents}:/app/data",
            "${TRADINGAGENTS_TOSS_EXPORTS_DIR:-./data/tradingagents/toss-exports}:/app/data/toss-exports:ro",
            "./data/secrets/tradingagents-web:/run/secrets/tradingagents-web:ro",
        },
        "tradingagents-cli": {
            "${TRADINGAGENTS_DATA_DIR:-./data/tradingagents}:/app/data",
            "${TRADINGAGENTS_TOSS_EXPORTS_DIR:-./data/tradingagents/toss-exports}:/app/data/toss-exports:ro",
            "./data/secrets/tradingagents-cli:/run/secrets/tradingagents-cli:ro",
        },
        "ls-coordinator": {
            "${OPERATIONS_DATA_DIR:-./data/operations}:/app/data",
            "./data/secrets/ls-coordinator/credentials:/run/secrets/ls-coordinator-credentials:ro",
        },
        "api-gateway": {
            "${API_GATEWAY_DATA_DIR:-./data/api-gateway}:/app/data",
            "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared",
            "${SHARED_DATA_DIR:-./data/shared}/last-known-quotes:/app/data/shared/last-known-quotes:ro",
            "${DIAGNOSTICS_DATA_DIR:-./data/diagnostics}:/app/data/diagnostics",
            "${STRATEGY_BUILDER_DATA_DIR:-./data/strategy-builder}:/app/data/strategy-builder",
            "./data/secrets/api-gateway:/run/secrets/api-gateway:ro",
        },
        "core-engine": {
            "${CORE_ENGINE_DATA_DIR:-./data/core-engine}:/app/data",
            "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared",
            "${SHARED_DATA_DIR:-./data/shared}/writer-authority:/app/data/shared/writer-authority:ro",
            "${OPERATIONS_DATA_DIR:-./data/operations}:/app/data/operations:ro",
            "./data/secrets/core-engine:/run/secrets/core-engine:ro",
        },
        "postgres": {
            "${POSTGRES_DATA_DIR:-./data/postgres}:/app/data",
        },
        "ls-market-feed": {
            "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared:ro",
            "${SHARED_DATA_DIR:-./data/shared}/last-known-quotes:/app/data/shared/last-known-quotes:rw",
            "${SHARED_DATA_DIR:-./data/shared}/writer-authority:/app/data/shared/writer-authority:rw",
            # N16-C1A: feed-owned IJ_ index observation journal (sole writer).
            "${SHARED_DATA_DIR:-./data/shared}/index-observations:/app/data/shared/index-observations:rw",
            "${LS_FEED_AUTHORITY_DATA_DIR:-./data/ls-feed-authority}:/app/data/authority:rw",
        },
    }
    for service, mounts in expected.items():
        assert set(services[service].get("volumes", [])) == mounts, service

    compose_text = (ROOT / "docker-compose.yml").read_text(encoding="utf-8")
    for service in services.values():
        assert all(
            "data/open-trading-api" not in mount for mount in service.get("volumes", [])
        )
    assert services["postgres"]["environment"]["PGDATA"] == "/app/data"
    assert "volumes" not in services["redis"]
    assert "anonymous `/data` mount" in compose_text

    context_env = services["context-service"]["environment"]
    assert context_env["TOSSINVEST_COMMUNITY_EXPORT_DIR"] == "/app/data/toss-exports"
    assert context_env["TOSSINVEST_COMMUNITY_EXPORT_PATH"] == ""
    assert context_env["CORE_ENGINE_URL"] == "http://core-engine:2998"
    assert (
        services["tradingagents-web"]["environment"]["CORE_ENGINE_URL"]
        == "http://core-engine:2998"
    )

    feed_env = services["ls-market-feed"]["environment"]
    assert feed_env["KIS_HTS_ID"] == "${KIS_HTS_ID:-}"
    assert "KIS_HTS_ID" not in services["api-gateway"]["environment"]
    assert feed_env["LS_FEED_DATA_ROOT"] == "/app/data/shared/catalog/us"
    assert (
        feed_env["LS_FEED_WATCHLIST_ROOT"]
        == "/app/data/shared/market-trends/watchlists"
    )


def test_web_gateway_denies_core_direct_access():
    # No current UI/WS/SSE consumer needs a direct core route: the read allowlist
    # is empty. Both the bare path and all descendants must stop at nginx.
    nginx = (ROOT / "apps/web-gateway/nginx.conf").read_text(encoding="utf-8")
    lexer = shlex.shlex(nginx, posix=True, punctuation_chars="{};")
    lexer.whitespace_split = True
    tokens = list(lexer)
    core_locations = []
    for start, token in enumerate(tokens):
        if token != "location":
            continue
        opening = tokens.index("{", start + 1)
        selector = tokens[start + 1:opening]
        if any("/core" in word for word in selector):
            core_locations.append(selector)
            assert tokens[opening + 1:opening + 5] == ["return", "404", ";", "}"]
    # ^~ keeps regex locations from taking over; disallow exact child exceptions.
    assert core_locations == [["=", "/core"], ["^~", "/core/"]]
    assert not any("core-engine" in token or ":2998" in token for token in tokens)


def test_deploy_check_fails_closed_without_access_conf_but_build_and_list_do_not_need_it(tmp_path):
    deploy = _deploy_harness(tmp_path)
    (tmp_path / "data/web-access/access.conf").unlink()
    refused, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--check")
    assert refused.returncode != 0 and "fail-closed" in refused.stderr
    assert not _compose_tail(records, "up") and not _compose_tail(records, "build")
    refused, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh")
    assert refused.returncode != 0 and not _compose_tail(records, "up")
    for mode in ("--build-only", "--list-images"):
        ok, _ = _run_script(tmp_path, deploy.env, "deploy-compose.sh", mode)
        assert ok.returncode == 0, ok.stderr


def test_apply_access_recreates_api_then_web_without_rebuild_and_keeps_fingerprints(tmp_path):
    deploy = _deploy_harness(tmp_path)
    first = deploy()
    for extra in ([], ["--dev"], ["--tag", "t1", "--namespace", "ns/x"]):
        done, records = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--apply-access", *extra)
        assert done.returncode == 0, done.stderr
        tails = [_tail_after_files(r) for r in records if r[0] == "compose"]
        assert not _compose_tail(records, "build")
        ordered = [t for t in tails if t[:1] in (["stop"], ["up"])]
        wait = ["--force-recreate", "--wait", "--wait-timeout", "600"]
        assert ordered == [["stop", "web-gateway"],
                           ["up", "-d", "--no-deps", *wait, "api-gateway"],
                           ["up", "-d", "--no-deps", *wait, "web-gateway"]]
        assert any(r[:1] == ["compose"] and "compose.generated.json" in " ".join(r) for r in records)
        stop_at = next(i for i, r in enumerate(records) if r[0] == "compose" and _tail_after_files(r)[:2] == ["stop", "web-gateway"])
        assert any(r[:2] == ["image", "inspect"] for r in records[:stop_at]), "이미지 검사는 web-gateway 정지 앞이어야 한다"
        calls = [json.loads(line) for line in (tmp_path / "calls.jsonl").read_text().splitlines()]
        assert all(c["fingerprints"] == first for c in calls if "up" in c["args"])
    # configure-web-access.py --apply delegates to the same single path.
    (tmp_path / "calls.jsonl").write_text("")
    env = dict(deploy.env, PYTHONDONTWRITEBYTECODE="1")
    done = subprocess.run([sys.executable, str(tmp_path / "scripts/configure-web-access.py"), "--apply", "--dev"],
                          cwd=tmp_path, env=env, text=True, capture_output=True, check=False)
    assert done.returncode == 0, done.stderr
    delegated = [json.loads(l)["args"] for l in (tmp_path / "calls.jsonl").read_text().splitlines()]
    assert any(r[0] == "compose" and _tail_after_files(r)[:2] == ["stop", "web-gateway"] for r in delegated)
    for mode in ("--no-cache", "--multi-arch"):
        bad, _ = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--apply-access", mode)
        assert bad.returncode == 2
    clash, _ = _run_script(tmp_path, deploy.env, "deploy-compose.sh", "--apply-access", "--check")
    assert clash.returncode == 2


def test_generated_web_access_override_shapes_publish_and_proxy_network(tmp_path):
    spec = importlib.util.spec_from_file_location("cwa_for_compose", ROOT / "scripts/configure-web-access.py")
    cwa = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(cwa)

    def config(mode, origin):
        out = tmp_path / f"{mode}.json"
        cwa.write_generated(cwa.render_compose_override(cwa.validate_origin(mode, origin)), out)
        done = subprocess.run(["docker", "compose", "--project-directory", str(ROOT), "-f", str(ROOT / "docker-compose.yml"),
                               "-f", str(out), "--profile", "*", "config", "--format", "json"],
                              capture_output=True, text=True, check=False)
        assert done.returncode == 0, done.stderr
        return json.loads(done.stdout)

    lan = config("lan", "http://192.168.10.20:8080")
    web = lan["services"]["web-gateway"]
    assert [(p["host_ip"], int(p["published"]), p["target"]) for p in web["ports"]] == [("192.168.10.20", 8080, 8080)]
    assert "mtd-wts-web-proxy" not in json.dumps(lan.get("networks", {}))
    assert lan["services"]["api-gateway"]["environment"]["WTS_ACCESS_MODE"] == "lan"
    domain = config("domain", "https://wts.example")
    web = domain["services"]["web-gateway"]
    assert not web.get("ports")
    assert domain["networks"]["wts_web_proxy"]["name"] == "mtd-wts-web-proxy"
    assert domain["networks"]["wts_web_proxy"]["external"] is True
    assert domain["services"]["api-gateway"]["environment"]["WTS_PUBLIC_ORIGIN"] == "https://wts.example"
