import importlib.util
import json
import re
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch


SCRIPTS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(SCRIPTS))
from n14_r13_replay import load_capture  # noqa: E402


class CaptureReplayTests(unittest.TestCase):
    @staticmethod
    def measure():
        spec = importlib.util.spec_from_file_location("n14_measure", SCRIPTS / "n14-r13-batch-measure.py")
        measure = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(measure)
        return measure

    def row(self, index):
        return {"schema_version": 1, "requested_at": "2026-09-28T01:00:00Z",
                "route": "batch", "codes": [f"{index+1:06d}"], "code_count": 1,
                "codes_truncated": False, "market_session": "j", "venue": "krx",
                "range": {"timeframe": "1m", "max_bars": 120,
                          "trading_date": "2026-09-28", "as_of": "2026-09-28T01:00:00Z"},
                "requester_key_hash": "a" * 64, "status": 503,
                "response_bytes": 60, "latency_ms": 1.5}

    def write(self, path, count):
        path.write_text("".join(json.dumps(self.row(index)) + "\n" for index in range(count)))

    def test_zero_and_below_minimum_are_unavailable(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "requests.jsonl"
            for count in (0, 19):
                self.write(path, count)
                with self.assertRaisesRegex(ValueError, "eligible batch requests"):
                    load_capture(path)
            spec = importlib.util.spec_from_file_location("n14_gate", SCRIPTS / "n14-r13-batch-gate.py")
            gate = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(gate)
            args = type("Args", (), {"workload": None, "workload_replay": path,
                                      "redis_url": "redis://127.0.0.1:6416/14", "measurements": None})()
            result = gate.run(args)
            self.assertEqual(len(result["cells"]), 12)
            self.assertTrue(all(cell["status"] == "unavailable" for cell in result["cells"]))

    def test_twenty_requests_supply_all_twelve_cells(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "requests.jsonl"
            self.write(path, 20)
            replay = load_capture(path)
            self.assertEqual(len(replay["cycles"]), 60)
            self.assertEqual(replay["cycles_by_size"], {50: 20, 100: 20, 200: 20})
            self.assertEqual(len(set(replay["cycles"][-1]["codes"])), 200)
            spec = importlib.util.spec_from_file_location("n14_gate", SCRIPTS / "n14-r13-batch-gate.py")
            gate = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(gate)
            args = type("Args", (), {"workload": None, "workload_replay": path,
                                      "redis_url": "redis://127.0.0.1:6416/14", "measurements": None})()
            result = gate.run(args)
            self.assertEqual(len(result["cells"]), 12)
            self.assertEqual(result["verdict"], "unavailable")
            self.assertEqual(result["workload"]["sha256"], replay["sha256"])

    def test_malformed_capture_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "requests.jsonl"
            self.write(path, 20)
            with path.open("a") as file:
                file.write("{broken\n")
            with self.assertRaisesRegex(ValueError, "invalid JSON"):
                load_capture(path)

    def test_rotated_capture_directory_preserves_order(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.write(root / "requests.jsonl.1", 19)
            (root / "requests.jsonl").write_text(json.dumps(self.row(19)) + "\n")
            replay = load_capture(root)
            self.assertEqual(replay["eligible_batch_requests"], 20)
            self.assertEqual(replay["cycles"][19]["codes"][0], "000020")

    def test_capture_compose_env_contract_is_off_by_default(self):
        root = SCRIPTS.parent
        compose = (root / "docker-compose.yml").read_text()
        example = (root / ".env.example").read_text()
        gateway = re.search(r"(?ms)^  api-gateway:\n(.*?)(?=^  [\w-]+:|\Z)", compose.split("\nservices:\n", 1)[1])
        self.assertIsNotNone(gateway)
        self.assertIn("MARKET_CANDLE_CAPTURE_ENABLED: ${MARKET_CANDLE_CAPTURE_ENABLED:-false}", gateway.group(1))
        self.assertIn("MARKET_CANDLE_CAPTURE_DIR: /app/data/diagnostics/candle-request-capture", gateway.group(1))
        self.assertIn("MARKET_CANDLE_CAPTURE_ENABLED=false", example)
        self.assertNotIn("MARKET_CANDLE_BATCH_POLICY_JSON:", compose)

    def test_replay_fixture_uses_captured_axis_and_date(self):
        measure = self.measure()

        class FakeRedis:
            def __init__(self):
                self.rows = []
                self.flushed = False

            def flushdb(self):
                self.flushed = True

            def pipeline(self):
                return self

            def hset(self, *args):
                self.rows.append(("hset", args))

            def rpush(self, *args):
                self.rows.append(("rpush", args))

            def execute(self):
                return None

        fake = FakeRedis()
        row = {"codes": ["005930"], "venue": "krx", "market_session": "j",
               "trading_date": "2026-09-28", "as_of": "2026-09-28T01:00:00Z", "max_bars": 120}
        measure.seed_replay(fake, row)
        self.assertTrue(fake.flushed)
        self.assertEqual(fake.rows[0], ("hset", ("md:feed:status", "feed_mode", "krx")))
        self.assertEqual(fake.rows[1][1][0], "md:candle:005930:1m")
        self.assertEqual(len(fake.rows[1][1]) - 1, 120)

    def test_post_normalizes_synthetic_session_and_rejects_partial_bars(self):
        measure = self.measure()
        row = {"codes": ["000001"], "market_session": "J", "venue": "krx", "max_bars": 1560}
        bodies = []
        count = [120]

        class Response:
            def raise_for_status(self):
                return None

            def json(self):
                return {"results": [{"code": "000001", "status": "ok", "bars": [{}] * count[0]}]}

        def post(_url, json, timeout):
            bodies.append(json)
            return Response()

        with patch.object(measure.requests, "post", side_effect=post):
            self.assertIsNone(measure.post_cycle(type("Server", (), {"address": "http://local"})(), row, 1)[0][1])
            count[0] = 1
            self.assertIn("bar-count mismatch", measure.post_cycle(type("Server", (), {"address": "http://local"})(), row, 1)[0][1])
        self.assertEqual([body["market_session"] for body in bodies], ["j", "j"])

    def test_replay_uses_max_bars_and_trading_date_for_exact_response(self):
        measure = self.measure()
        row = {"codes": ["005930"], "market_session": "j", "venue": "krx",
               "trading_date": "2026-09-28", "as_of": "2026-09-27T15:20:00Z", "max_bars": 30}
        expected = [int(instant.timestamp()) for instant in measure.replay_bar_instants(row)]
        self.assertEqual(len(expected), 20)
        returned = [expected]
        bodies = []

        class Response:
            def raise_for_status(self):
                return None

            def json(self):
                return {"results": [{"code": "005930", "status": "ok",
                                     "bars": [{"ts": ts} for ts in returned[0]]}]}

        def post(_url, json, timeout):
            bodies.append(json)
            return Response()

        with patch.object(measure.requests, "post", side_effect=post):
            server = type("Server", (), {"address": "http://local"})()
            self.assertIsNone(measure.post_cycle(server, row, 1)[0][1])
            returned[0] = expected[:-1]
            self.assertIn("bar-count mismatch", measure.post_cycle(server, row, 1)[0][1])
            returned[0] = expected[:-1] + [expected[0]]
            self.assertIn("bar-count mismatch", measure.post_cycle(server, row, 1)[0][1])
            row["max_bars"] = 5
            returned[0] = expected[:5]
            self.assertIsNone(measure.post_cycle(server, row, 1)[0][1])
        self.assertEqual({body["market_session"] for body in bodies}, {"j"})

    def test_partial_post_response_reduces_cell_completion(self):
        measure = self.measure()
        rows = [{"symbols": 50, "codes": ["000001"], "market_session": "J",
                 "max_bars": 1560}] * 20
        calls = [0]

        class FakeServer:
            def __init__(self, _binary, _directory):
                self.address = "http://local"
                self.peak = 100
                self.running = True

            def close(self):
                self.running = False

        class Response:
            def __init__(self, count):
                self.count = count

            def raise_for_status(self):
                return None

            def json(self):
                return {"results": [{"code": "000001", "status": "ok",
                                     "bars": [{}] * self.count}]}

        def post(_url, json, timeout):
            calls[0] += 1
            return Response(1 if calls[0] == 6 else 120)

        with patch.object(measure, "Server", FakeServer), patch.object(measure, "get_cycle"), \
             patch.object(measure.requests, "post", side_effect=post), \
             patch.object(measure, "db_clients", return_value=1):
            point = measure.cell(Path("/unused"), Path("/unused"), object(), rows, "warm", 1)
        self.assertEqual(calls[0], 21)  # one excluded warm prime + 20 measured POSTs
        self.assertEqual(point["completed_within_cycle_budget"], 19)
        self.assertEqual(point["failure_count"], 1)
        self.assertEqual(len(point["chunk_ms"]), 19)

    def test_twenty_mixed_venue_rows_restart_cached_gateway_for_get_and_warm_post(self):
        measure = self.measure()
        venues = ["krx"] * 7 + ["nxt"] * 7 + ["unified"] * 6
        sessions = {"krx": "j", "nxt": "nx", "unified": "un"}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "requests.jsonl"
            captured = []
            for index, venue in enumerate(venues):
                row = self.row(index)
                row["venue"] = venue
                row["market_session"] = sessions[venue]
                captured.append(row)
            path.write_text("".join(json.dumps(row) + "\n" for row in captured))
            rows = [row for row in load_capture(path)["cycles"] if row["symbols"] == 50]
        self.assertEqual([row["venue"] for row in rows], venues)
        servers = []

        class FakeServer:
            def __init__(self, _binary, directory):
                self.directory = directory
                self.cached_venue = None
                self.peak = 100
                self.running = True
                servers.append(self)

            def close(self):
                self.running = False

        class FakeRedis:
            venue = None

        rdb = FakeRedis()

        def check(server):
            if server.cached_venue is None:
                server.cached_venue = rdb.venue
            if server.cached_venue != rdb.venue:
                raise AssertionError("gateway reused cached venue after fixture transition")

        def get(server, codes, jobs, market):
            check(server)
            self.assertEqual(market, rdb.venue)

        def post(server, row, jobs):
            check(server)
            self.assertEqual(row["venue"], rdb.venue)
            return [(1, None)] * jobs

        def seed(_rdb, row):
            rdb.venue = row["venue"]

        with patch.object(measure, "Server", FakeServer), patch.object(measure, "seed_replay", side_effect=seed), \
             patch.object(measure, "get_cycle", side_effect=get), patch.object(measure, "post_cycle", side_effect=post), \
             patch.object(measure, "db_clients", return_value=1):
            point = measure.cell(Path("/unused"), Path("/unused"), rdb, rows, "warm", 1, replay=True)
        self.assertEqual(point["samples"], 20)
        self.assertEqual(point["completed_within_cycle_budget"], 20)
        self.assertEqual(point["failure_count"], 0)
        self.assertEqual(len([server for server in servers if server.directory.name.startswith("get-")]), 3)
        self.assertEqual(len([server for server in servers if server.directory.name.startswith("post-")]), 3)
        self.assertTrue(all(not server.running for server in servers))


if __name__ == "__main__":
    unittest.main()
