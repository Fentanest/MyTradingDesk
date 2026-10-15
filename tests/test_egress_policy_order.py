"""Offline regression for the production nft JSON normalizer; no nft calls."""

import copy
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]


class EgressPolicyOrderTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        source = (ROOT / "scripts/enforce-ls-egress-firewall.sh").read_text()
        cls.normalizer = re.search(
            r"^normalized_static_policy\(\) \{\n.*?^\}", source, re.M | re.S
        )[0]
        cls.expected = re.search(
            r'EXPECTED_POLICY_FINGERPRINT="([0-9a-f]+)"', source
        )[1]
        cls.fixture = json.loads(
            (ROOT / "tests/fixtures/ls-egress-wts-policy.json").read_text()
        )

    def fingerprint(self, payload):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory) / "policy.json"
            fixture.write_text(json.dumps(payload))
            # Only the real normalization function is loaded, with nft_run
            # replaced before invocation. The enforcing dispatcher is not loaded.
            script = (
                'set -euo pipefail\nTABLE_NAME=mtd_ls_egress\n'
                'nft_run() { cat "$POLICY_FIXTURE"; }\n'
                + self.normalizer + "\nnormalized_static_policy\n"
            )
            result = subprocess.run(
                ["bash", "-c", script], capture_output=True, check=False,
                env={"PATH": os.environ["PATH"], "POLICY_FIXTURE": str(fixture)},
            )
            self.assertEqual(result.returncode, 0, result.stderr.decode())
            return hashlib.sha256(result.stdout).hexdigest()

    def test_old_and_new_declaration_order_keep_existing_fingerprint(self):
        new = copy.deepcopy(self.fixture)
        new["nftables"] = [
            item for kind in ("table", "chain", "set", "rule")
            for item in self.fixture["nftables"] if kind in item
        ]
        self.assertEqual(self.fingerprint(self.fixture), self.expected)
        self.assertEqual(self.fingerprint(new), self.expected)

    def test_rule_relative_order_changes_fingerprint(self):
        changed = copy.deepcopy(self.fixture)
        indices = [i for i, item in enumerate(changed["nftables"])
                   if item.get("rule", {}).get("chain") == "forward"]
        first, second = indices[:2]
        rows = changed["nftables"]
        rows[first], rows[second] = rows[second], rows[first]
        self.assertNotEqual(self.fingerprint(changed), self.expected)

    def test_rule_content_changes_fingerprint(self):
        changed = copy.deepcopy(self.fixture)
        rule = next(item["rule"] for item in changed["nftables"]
                    if any("reject" in expr
                           for expr in item.get("rule", {}).get("expr", [])))
        index = next(i for i, expr in enumerate(rule["expr"]) if "reject" in expr)
        rule["expr"][index] = {"accept": None}
        self.assertNotEqual(self.fingerprint(changed), self.expected)


if __name__ == "__main__":
    unittest.main()
