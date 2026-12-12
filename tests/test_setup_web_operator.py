"""AUTH-05: a local lifecycle; no operational files, Docker or network."""
import importlib.util
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts/setup-web-operator.py"


class SetupWebOperatorTest(unittest.TestCase):
    def test_create_refuse_reset_and_failed_publication(self):
        # tempfile must stay inside the worktree, even when invoked without TMPDIR.
        scratch = ROOT / ".sol-logs/AUTH-05/tmp"
        scratch.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=scratch) as folder:
            target = Path(folder) / "private/operator-token"

            def run(*extra):
                result = subprocess.run(
                    [sys.executable, str(SCRIPT), "--file", str(target), *extra],
                    capture_output=True, text=True, check=False,
                )
                # Failure messages never include file contents either.
                if target.exists():
                    self.assertTrue(target.read_text().strip() not in result.stdout + result.stderr,
                                    "secret appeared in process output")
                return result

            first = run()
            self.assertEqual(first.returncode, 0, first.stderr)
            original = target.read_bytes()
            self.assertTrue(re.fullmatch(rb"[0-9a-f]{64}\n", original), "invalid secret format")
            self.assertEqual(stat.S_IMODE(target.stat().st_mode), 0o600)
            self.assertEqual(stat.S_IMODE(target.parent.stat().st_mode), 0o700)
            self.assertTrue(os.access(target, os.R_OK))
            refused = run()
            self.assertEqual(refused.returncode, 1)
            self.assertIn("--reset", refused.stderr)
            self.assertTrue(target.read_bytes() == original, "refusal changed the secret")
            owner = (target.stat().st_uid, target.stat().st_gid)
            reset = run("--reset")
            self.assertEqual(reset.returncode, 0, reset.stderr)
            self.assertTrue(target.read_bytes() != original, "reset did not rotate the secret")
            self.assertTrue(original.decode().strip() not in reset.stdout + reset.stderr,
                            "previous secret appeared in process output")
            self.assertEqual((target.stat().st_uid, target.stat().st_gid), owner)
            self.assertEqual(stat.S_IMODE(target.stat().st_mode), 0o600)
            self.assertEqual(stat.S_IMODE(target.parent.stat().st_mode), 0o700)
            self.assertIn("all sessions will end", reset.stdout)
            for guide in ("data/web-access/access.conf", "configure-web-access.py", "docs/wts-web-access.md"):
                self.assertIn(guide, first.stdout)

            spec = importlib.util.spec_from_file_location("setup_web_operator", SCRIPT)
            module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(module)
            current = target.read_bytes()
            with patch.object(module.os, "replace", side_effect=OSError("fixture publication failure")):
                with self.assertRaises(OSError):
                    module.prepare(target, reset=True)
            self.assertTrue(target.read_bytes() == current, "failed publication changed the secret")
            self.assertEqual(list(target.parent.iterdir()), [target])


if __name__ == "__main__":
    unittest.main()
