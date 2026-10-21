"""Offline Docker mocks for WTS LS credential ownership; no broker calls."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]


class WTSRuntimeCredentialTests(unittest.TestCase):
    def runtime_gate(self, wts_nonowner):
        # Adapt the reviewer's coexistence counterexample; every Docker call is synthetic.
        mock = '''#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
with open(os.environ["MOCK_CALL_LOG"], "a") as log:
    log.write(json.dumps(args) + "\\n")
projects = {"wts-coordinator": "mytradingdesk", "candle-coordinator": "mtd-backtest"}
if os.environ["MOCK_WTS_NONOWNER"] == "1":
    projects["wts-nonowner"] = "mytradingdesk"
if args == ["compose", "-p", "mytradingdesk", "ps", "-q", "ls-coordinator"]:
    print("wts-coordinator")
elif args == ["ps", "-q", "--filter", "label=com.docker.compose.project=mytradingdesk"]:
    print("\\n".join(name for name, project in projects.items() if project == "mytradingdesk"))
elif args[:2] == ["inspect", "-f"] and args[3] in projects:
    if args[2] == "{{.Id}}":
        print(args[3])
    elif args[2] == "{{range .Config.Env}}{{println .}}{{end}}":
        if args[3] == "wts-coordinator":
            print("LS_PROD_URL=https://example.invalid:8080")
        else:
            print("LS_PROD_URL=https://example.invalid:8080")
    else:
        sys.exit(92)
else:
    sys.exit(93)
'''
        with tempfile.TemporaryDirectory() as directory:
            docker = Path(directory) / "docker"
            docker.write_text(mock)
            docker.chmod(0o755)
            calls = Path(directory) / "calls.jsonl"
            environment = os.environ.copy()
            environment.update(PATH=directory + ":" + environment["PATH"],
                LS_EGRESS_PROJECT_ROOT=str(ROOT), COMPOSE_PROJECT_NAME="mtd-backtest",
                MOCK_CALL_LOG=str(calls), MOCK_WTS_NONOWNER="1" if wts_nonowner else "0")
            result = subprocess.run(["bash", str(ROOT / "scripts/verify-ls-egress-runtime.sh")],
                cwd=ROOT, env=environment, capture_output=True, text=True, check=False)
            self.assertNotIn("candle-coordinator", calls.read_text())
            self.assertNotIn("synthetic", result.stdout + result.stderr)
            print(f"runtime mock: wts_nonowner={wts_nonowner} exit={result.returncode}")
            print(calls.read_text(), end="")
            return result

    def test_runtime_gate_ignores_candle_ls_url(self):
        result = self.runtime_gate(wts_nonowner=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("project-running=1 owner=1", result.stdout)

    def test_runtime_gate_rejects_wts_nonowner_ls_url(self):
        result = self.runtime_gate(wts_nonowner=True)
        self.assertEqual(result.returncode, 5, result.stderr)
        self.assertIn("non-egress running container owns LS REST material: wts-nonowner", result.stderr)


if __name__ == "__main__":
    unittest.main()
