#!/usr/bin/env python3
"""Actual WTS processes: policy readiness, no-follow state root, exclusive ownership.

Runs only a freshly built core binary on temporary state and loopback. The child
inherits no credentials; outbound HTTP uses a closed loopback proxy. It never
constructs a removed candle ledger or selects a removed Rust recovery test.
"""
import hashlib
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
import tempfile
import time
import unittest
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
RUST = ROOT / "apps/open-trading-api/core-engine-rust"


class WTSStartupTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        configured = os.environ.get("MTD_CORE_BIN", "").strip()
        if configured:
            binary_path = Path(configured).resolve()
            if not binary_path.is_file() or not os.access(binary_path, os.X_OK):
                raise RuntimeError(f"MTD_CORE_BIN is not an executable file: {binary_path}")
            cls.binary = str(binary_path)
        else:
            output = subprocess.check_output([
                "cargo", "build", "--offline", "--locked", "-j", "4",
                "--bin", "core-engine-rust", "--message-format=json",
            ], cwd=RUST, text=True)
            artifacts = {row["executable"] for line in output.splitlines()
                         if (row := json.loads(line)).get("reason") == "compiler-artifact"
                         and row.get("executable")
                         and row.get("target", {}).get("name") == "core-engine-rust"}
            assert len(artifacts) == 1, artifacts
            cls.binary = artifacts.pop()
        cls.http = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="p4e-wts-startup-")
        self.root = Path(self.tmp.name)
        # All three dotenv search directories are inside the isolated fixture.
        self.cwd = self.root / "runtime/child"
        self.cwd.mkdir(parents=True)
        self.policy = self.root / "temporary-order-policy.json"
        self.policy.write_bytes((RUST.parent / "contracts/temporary-order-policy.json").read_bytes())
        self.children = []

    def tearDown(self):
        for process, log, _ in self.children:
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                process.wait(timeout=10)
            log.close()
        evidence = os.environ.get("WTS_STARTUP_EVIDENCE_DIR")
        if evidence:
            destination = Path(evidence) / self._testMethodName
            destination.mkdir(parents=True, exist_ok=True)
            for source in self.root.glob("*.log"):
                (destination / source.name).write_bytes(source.read_bytes())
        self.tmp.cleanup()

    def start(self, name, data, policy=None):
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        missing = str(self.root / "no-secret")
        env = {
            "PATH": os.environ["PATH"], "DATA_ROOT": str(data), "PORT": str(port),
            "RUST_LOG": "info", "TEMPORARY_ORDER_POLICY_FILE": str(policy or self.policy),
            "LS_COORDINATOR_AUTH_SECRET_FILE": missing,
            "LS_COORDINATOR_INGESTION_AUTH_SECRET_FILE": missing,
            "API_GATEWAY_INTERNAL_URL": "http://127.0.0.1:9",
            "CONTEXT_SERVICE_URL": "http://127.0.0.1:9",
            "HTTP_PROXY": "http://127.0.0.1:9", "HTTPS_PROXY": "http://127.0.0.1:9",
            "NO_PROXY": "127.0.0.1,localhost", "TOKIO_WORKER_THREADS": "4",
        }
        path = self.root / f"{name}.log"
        log = path.open("w")
        process = subprocess.Popen([self.binary], cwd=self.cwd, env=env,
                                   stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
        self.children.append((process, log, path))
        return process, port, path

    def ready(self, child, expected):
        process, port, log = child
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            self.assertIsNone(process.poll(), log.read_text())
            try:
                response = self.http.open(f"http://127.0.0.1:{port}/health/ready", timeout=.2)
            except urllib.error.HTTPError as error:
                response = error
            except OSError:
                time.sleep(.05)
                continue
            with response:
                self.assertEqual(response.code, expected)
                return json.load(response)
        self.fail(log.read_text())

    def rejected(self, child):
        process, _, log = child
        self.assertNotEqual(process.wait(timeout=10), 0)
        self.assertIn("WTS state ownership unavailable", log.read_text())

    def test_bad_policy_rejects_readiness(self):
        bad = self.root / "bad-policy.json"
        bad.write_text('{"version":999}\n')
        child = self.start("bad-policy", self.root / "state", bad)
        payload = self.ready(child, 503)
        self.assertEqual(payload["code"], "service_unavailable")
        self.assertEqual(payload["details"]["status"], "not_ready")
        self.assertIs(payload["details"]["temporary_order_policy"]["supported"], False)
        with self.http.open(f"http://127.0.0.1:{child[1]}/health/live", timeout=.2) as live:
            self.assertEqual(live.status, 200)

    def test_symlink_root_and_lock_are_rejected_before_state_write(self):
        outside = self.root / "outside"
        outside.mkdir()
        link = self.root / "link"
        link.symlink_to(outside, target_is_directory=True)
        self.rejected(self.start("root-link", link / "new-root"))
        self.assertFalse((outside / "new-root").exists())
        state = self.root / "lock-state"
        state.mkdir()
        marker = outside / "marker"
        marker.write_text("unchanged")
        (state / "WTS-STATE.lock").symlink_to(marker)
        self.rejected(self.start("lock-link", state))
        self.assertEqual(marker.read_text(), "unchanged")
        self.assertEqual(list(state.iterdir()), [state / "WTS-STATE.lock"])

    def test_owner_contention_preserves_incumbent_and_releases_on_exit(self):
        state = self.root / "state"
        incumbent = self.start("incumbent", state)
        payload = self.ready(incumbent, 200)
        self.assertEqual(payload["temporary_order_policy"]["policy_revision"],
                         hashlib.sha256(self.policy.read_bytes()).hexdigest())
        lock = state / "WTS-STATE.lock"
        identity = (lock.stat().st_dev, lock.stat().st_ino)
        self.rejected(self.start("contender", state))
        self.ready(incumbent, 200)
        self.assertEqual((lock.stat().st_dev, lock.stat().st_ino), identity)
        os.killpg(incumbent[0].pid, signal.SIGTERM)
        self.assertEqual(incumbent[0].wait(timeout=10), 0)
        self.ready(self.start("successor", state), 200)
        self.assertEqual((lock.stat().st_dev, lock.stat().st_ino), identity)


if __name__ == "__main__":
    unittest.main(verbosity=2)
