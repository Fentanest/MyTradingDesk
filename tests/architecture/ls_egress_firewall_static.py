"""WTS policy snapshot and shell mocks; no Docker, nft or namespace execution."""
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
FIREWALL = ROOT / "scripts/enforce-ls-egress-firewall.sh"
FIXTURE = ROOT / "tests/fixtures/ls-egress-wts-policy.json"


class WTSFirewallStaticTests(unittest.TestCase):
    def setUp(self):
        self.source = FIREWALL.read_text()
        self.fixture = json.loads(FIXTURE.read_text())

    def run_shell(self, statements, mock="", runtime_state=False):
        # Load the real definitions without entering the enforcing CLI dispatcher.
        prefix = self.source.split('if [ "$MODE" != "--bootstrap" ]', 1)[0]
        with tempfile.TemporaryDirectory() as directory:
            definitions = Path(directory) / "definitions.sh"
            definitions.write_text(prefix)
            environment = os.environ.copy()
            environment.update({
                "LS_EGRESS_PROJECT_ROOT": str(ROOT),
                "COMPOSE_PROJECT_NAME": "mtd-backtest",
                "MOCK_DATA_BIND": directory,
                "DEFINITIONS": str(definitions),
                "POLICY_FIXTURE": str(FIXTURE),
            })
            if runtime_state:
                environment.pop("LS_EGRESS_FIREWALL_STATE_FILE", None)
            else:
                environment["LS_EGRESS_FIREWALL_STATE_FILE"] = directory + "/state.json"
            result = subprocess.run(
                ["bash", "-c", mock + '\nsource "$DEFINITIONS"\n' + statements],
                cwd=ROOT, env=environment, capture_output=True, text=True, check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            return result.stdout

    def test_bootstrap_state_path_returns_before_docker(self):
        unit = (ROOT / "ops/systemd/mytradingdesk-ls-egress-bootstrap.service").read_text()
        service = unit.split("[Service]\n", 1)[1].split("[Install]", 1)[0]
        state_file = (
            "/home/better0101/projects/mytradingdesk/data/operations/repair-ledger/"
            "ls-egress-firewall.state.json"
        )
        self.assertIn(f"Environment=LS_EGRESS_FIREWALL_STATE_FILE={state_file}\n", service)
        self.assertIn("Before=docker.service\n", unit)
        self.assertIn(
            "ExecStart=/home/better0101/projects/mytradingdesk/scripts/"
            "enforce-ls-egress-firewall.sh --bootstrap\n", service,
        )
        result = self.run_shell('''
[ "$MODE" = --bootstrap ]
[ ! -e "$MOCK_DATA_BIND/docker-called" ]
printf '%s\\n' "$STATE_FILE"
''', mock=f'''
set -- --bootstrap
export LS_EGRESS_FIREWALL_STATE_FILE={state_file}
docker() {{ printf 'called\\n' > "$MOCK_DATA_BIND/docker-called"; return 99; }}
''')
        self.assertEqual(result, state_file + "\n")

    def test_policy_snapshot_and_reader_fingerprints(self):
        rendered = self.run_shell("""
nft_table_present() { return 1; }
render_full_policy
""")
        self.assertEqual(rendered, self.fixture["policy_text"])
        # Exercise the production JSON normalization with a recorded offline fixture.
        normalized = self.run_shell("""
nft_run() { cat "$POLICY_FIXTURE"; }
normalized_static_policy
""")
        fingerprint = hashlib.sha256(normalized.encode()).hexdigest()
        expected = re.search(r'EXPECTED_POLICY_FINGERPRINT="([0-9a-f]+)"', self.source)[1]
        self.assertEqual(fingerprint, expected)
        reader = (ROOT / "apps/open-trading-api/ls-coordinator/firewall_state.go").read_text()
        self.assertIn(f'expectedFirewallPolicyFingerprint = "{fingerprint}"', reader)
        block = re.search(
            r'^  # MTD_POLICY_SOURCE_BEGIN\n(.*?)^  # MTD_POLICY_SOURCE_END$',
            self.source, re.M | re.S,
        )[1]
        self.assertIn(hashlib.sha256(block.encode()).hexdigest(), self.source)

    def test_compose_project_and_wts_source_owners(self):
        mock = """
docker() {
  if [ "$1" = compose ]; then
    [ "$2" = -p ] && [ "$3" = mytradingdesk ] && [ "$4" = ps ] && [ "$5" = -q ] || return 90
    case "$6" in ls-coordinator|ls-market-feed|core-engine) ;; *) return 91 ;; esac
    printf 'wts-%s\\n' "$6"
  elif [ "$1" = inspect ]; then
    case "$4" in wts-ls-coordinator|wts-ls-market-feed|wts-core-engine) ;; *) return 92 ;; esac
    if [[ "$3" == *'.Mounts'* ]]; then printf '%s\\n' "$MOCK_DATA_BIND"
    elif [[ "$3" == *GlobalIPv6Address* ]]; then printf '\\n'
    else
      case "$4" in
        wts-ls-coordinator) printf '10.231.1.2\\n' ;;
        wts-ls-market-feed) printf '10.231.1.3\\n' ;;
        wts-core-engine) printf '10.231.1.4\\n' ;;
      esac
    fi
  else return 93
  fi
}
"""
        result = self.run_shell("""
[ "$STATE_FILE" = "$MOCK_DATA_BIND/repair-ledger/ls-egress-firewall.state.json" ]
resolve_container_identities_once
verify_current_container_identities
printf 'REST=%s WS=%s\\n' "$(array_csv TARGET_REST_SOURCES)" "$(array_csv TARGET_WS_SOURCES)"
""", mock, runtime_state=True)
        self.assertEqual(result, "REST=10.231.1.2 WS=10.231.1.3,10.231.1.4\n")

    def forward_verdict(self, bridge, port, limit_matches=True):
        rules = [item["rule"] for item in self.fixture["nftables"]
                 if item.get("rule", {}).get("chain") == "forward"]
        sets = {"@ls_ipv4": ["198.51.100.2"], "@kis_ipv4": ["198.51.100.4"],
                "@rest_sources": ["10.231.1.2"], "@ws_sources": ["10.231.1.3", "10.231.1.4"]}

        # Evaluate the fixture's ordered matches for one IPv4 nonowner packet.
        packet = {"iifname": bridge, "daddr": "198.51.100.2",
                  "saddr": "10.231.1.9", "dport": port}
        for rule in rules:
            for expression in rule["expr"]:
                if "match" in expression:
                    match = expression["match"]
                    left = match["left"]
                    if "payload" in left and left["payload"]["protocol"] == "ip6":
                        break
                    field = left["meta"]["key"] if "meta" in left else left["payload"]["field"]
                    value, right = packet[field], match["right"]
                    if isinstance(right, dict):
                        equal = any(
                            ipaddress.ip_address(value) in ipaddress.ip_network(
                                f'{entry["prefix"]["addr"]}/{entry["prefix"]["len"]}')
                            for entry in right["set"]
                        )
                    elif isinstance(right, str) and right.startswith("@"):
                        equal = value in sets[right]
                    else:
                        equal = value == right
                    if equal != (match["op"] == "=="):
                        break
                elif "limit" in expression:
                    if not limit_matches:
                        break
                elif any(action in expression for action in ("return", "accept", "reject")):
                    return next(action for action in ("return", "accept", "reject") if action in expression)
        return "policy accept"


    def test_other_bridge_returns_and_wts_nonowner_is_rejected(self):
        rules = [item["rule"] for item in self.fixture["nftables"]
                 if item.get("rule", {}).get("chain") == "forward"]
        self.assertEqual(rules[0]["expr"], [
            {"match": {"op": "!=", "left": {"meta": {"key": "iifname"}},
                       "right": "mtd-wts-ls"}}, {"return": None},
        ])
        for port in (8080, 9443):
            self.assertEqual(self.forward_verdict("mtd-bt-ls", port), "return")
            self.assertEqual(self.forward_verdict("mtd-wts-ls", port), "reject")
        print("counterexamples: other bridge 8080/9443=return; WTS nonowner 8080/9443=reject")

    def test_wts_nonowner_rejected_when_log_limit_exhausted(self):
        self.assertEqual(self.forward_verdict("mtd-wts-ls", 9443, limit_matches=False), "reject")
        print("counterexample: WTS nonowner 10.231.1.9 -> 198.51.100.2:9443, limit=false: reject")

    def runtime_gate(self, wts_nonowner):
        # Adapt the reviewer's coexistence counterexample; every Docker call is synthetic.
        mock = '''#!/usr/bin/python3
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
            print("LS_PROD_APP=synthetic\\nLS_PROD_SEC=synthetic\\nLS_PROD_URL=https://example.invalid:8080")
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
