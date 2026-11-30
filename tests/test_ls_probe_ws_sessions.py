"""Exercise the two manual tools against loopback-only coordinator and WebSocket peers."""

import base64
from collections import deque
from contextlib import contextmanager
import hashlib
import hmac
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import threading

import pytest


ROOT = Path(__file__).resolve().parents[1]
PROBE = "ls-socket-probe"
INVESTOR = "ls-investor-trkey-verify"
SECRET = b"fixture-authentication-material-only"
TOKEN = "fixture-ws-token-only"


@pytest.fixture
def peer(tmp_path):
    with TemporaryDirectory(dir=tmp_path) as raw_dir:
        directory = Path(raw_dir)
        secret = directory / "secret"
        secret.write_bytes(SECRET)
        owners = {"ls-market-feed": "a" * 32, "core-engine": "b" * 32}

        class State:
            def __init__(self):
                self.owners = owners
                self.slots = {}
                self.events = []
                self.expecting_socket = deque()
                self.live = {}
                self.connected = threading.Event()
                self.full = False
                self.lose_reserve_reply = False
                self.reserve_persistence_failed = False
                self.reset_after_ack = False

            @property
            def occupied(self):
                return (3 if self.full else 0) + sum(row["state"] == "reserved" for row in self.slots.values())

            def view(self):
                return {"schema_version": 1, "owners": self.owners, "complete": True,
                        "occupied": self.occupied, "limit": 3, "slots": list(self.slots.values())}

        state = State()

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def respond(self, data, status=200):
                body = json.dumps(data).encode()
                self.send_response(status)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def deny(self, code, status=409):
                self.respond({"code": code, "details": {"ws_sessions": state.view()}}, status)

            def do_POST(self):
                raw = self.rfile.read(int(self.headers["Content-Length"]))
                expected = hmac.new(SECRET, raw, hashlib.sha256).hexdigest()
                assert hmac.compare_digest(self.headers["X-LS-Signature"], expected)
                q = json.loads(raw)
                caller = q["caller"]
                assert caller in (PROBE, INVESTOR)
                slot = q.get("slot")
                key = caller, slot
                if self.path == "/v2/ws-token":
                    assert q["profile"] == "prod"
                    assert q["ws_session_schema_version"] == 1
                    assert state.owners[caller] == q["process_boot_id"]
                    key = next(key for key, row in reversed(list(state.slots.items()))
                               if key[0] == caller and row["state"] == "reserved")
                    state.expecting_socket.append(key)
                    state.events.append(("ws-token", q))
                    self.respond({"access_token": TOKEN})
                    return

                assert self.path == "/v2/ws-sessions"
                assert q["schema_version"] == 1
                action = q["action"]
                state.events.append((action, q))
                if action == "start":
                    if q["previous_boot_id"] != state.owners.get(caller, ""):
                        self.deny("owner_boot_mismatch")
                        return
                    state.owners[caller] = q["boot_id"]
                    state.slots = {k: row for k, row in state.slots.items() if k[0] != caller}
                if action in ("reserve", "release"):
                    assert state.owners[caller] == q["boot_id"]
                    if slot not in (("0", "1", "2") if caller == PROBE else ("0",)):
                        self.deny("invalid_socket_slot")
                        return
                    if action == "reserve" and state.occupied >= 3:
                        self.deny("ws_session_capacity_unavailable")
                        return
                    if action == "release":
                        assert q["close_completed"] is True
                        if key in state.live:
                            assert state.live[key].wait(2), "release arrived while the client socket was still open"
                            del state.live[key]
                    state.slots[key] = {"caller": caller, "slot": slot, "revision": q["revision"],
                                        "boot_id": q["boot_id"],
                                        "state": "reserved" if action == "reserve" else "released"}
                    if action == "reserve" and state.lose_reserve_reply:
                        self.connection.shutdown(socket.SHUT_RDWR)
                        return
                    if action == "reserve" and state.reserve_persistence_failed:
                        self.deny("ws_session_persistence_unavailable", 503)
                        return
                self.respond(state.view())

            def do_GET(self):
                assert self.path == "/websocket"
                key = state.expecting_socket.popleft()
                state.live[key] = closed = threading.Event()
                nonce = self.headers["Sec-WebSocket-Key"]
                accept = base64.b64encode(hashlib.sha1((nonce + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest())
                state.events.append(("connect", key))
                self.send_response(101)
                self.send_header("Upgrade", "websocket")
                self.send_header("Connection", "Upgrade")
                self.send_header("Sec-WebSocket-Accept", accept.decode())
                self.end_headers()
                state.connected.set()
                self.connection.settimeout(12)
                try:
                    while header := self.rfile.read(2):
                        opcode, length = header[0] & 15, header[1] & 127
                        assert header[1] & 128
                        if length == 126:
                            length = int.from_bytes(self.rfile.read(2), "big")
                        mask = self.rfile.read(4)
                        payload = bytes(value ^ mask[i % 4] for i, value in enumerate(self.rfile.read(length)))
                        if opcode == 8:
                            if self.rfile.read(1) == b"":
                                state.events.append(("close", key))
                            break
                        assert opcode == 1
                        message = json.loads(payload)
                        assert message["header"]["token"] == TOKEN
                        assert message["header"]["tr_type"] in ("3", "4")
                        if message["header"]["tr_type"] == "3":
                            ack = json.dumps({"header": {"tr_cd": message["body"]["tr_cd"], "rsp_cd": "00000"}}).encode()
                            self.wfile.write(bytes([0x81, len(ack)]) + ack)
                            if state.reset_after_ack:
                                self.connection.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
                                # Abort the TCP connection before HTTP-server teardown can send FIN.
                                os.close(self.connection.detach())
                                return
                finally:
                    closed.set()

        with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
            thread = threading.Thread(target=server.serve_forever)
            thread.start()
            host, port = server.server_address
            state.env = {**os.environ, "LS_COORDINATOR_URL": f"http://{host}:{port}",
                         "LS_PROD_WS_URL": f"ws://{host}:{port}/websocket",
                         "LS_COORDINATOR_AUTH_SECRET_FILE": str(secret),
                         "LS_WS_PROBE_LOCK_DIR": str(directory / "locks"),
                         "HOLD_S": "0", "PACE_MS": "0", "NO_PROXY": "*",
                         "PYTHONDONTWRITEBYTECODE": "1"}
            try:
                yield state
            finally:
                server.shutdown()
                thread.join()


@contextmanager
def tool(peer, caller, *args, prelude=None, **env):
    script = str(ROOT / "scripts" / (caller + ".py"))
    default_args = ["1"] if caller == PROBE else ["--minutes", "0", "--key", "UBT:U301"]
    cmd = [sys.executable, script, *(args or default_args)]
    if prelude:
        cmd[1:1] = ["-c", prelude]
    with subprocess.Popen(cmd, env={**peer.env, **env}, text=True,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
        try:
            yield proc
        finally:
            if proc.poll() is None:
                proc.kill()


def finish(proc, *, ok=True):
    stdout, stderr = proc.communicate(timeout=8)
    assert TOKEN not in stdout + stderr
    assert (proc.returncode == 0) == ok, (stdout, stderr)
    return stderr


@pytest.mark.parametrize("caller", [PROBE, INVESTOR])
def test_tool_uses_reserved_socket_and_returns_after_close(peer, caller):
    with tool(peer, caller) as proc:
        finish(proc)
    assert [event for event, _ in peer.events if event != "release"] == [
        "status", "start", "reserve", "ws-token", "connect", "close",
    ]
    release = next(q for event, q in peer.events if event == "release")
    reserve = next(q for event, q in peer.events if event == "reserve")
    assert release["close_completed"] is True
    assert (release["slot"], release["revision"], release["boot_id"]) == (
        reserve["slot"], reserve["revision"], reserve["boot_id"],
    )
    assert peer.occupied == 0


@pytest.mark.parametrize("caller", [PROBE, INVESTOR])
def test_capacity_refusal_fails_without_retry_or_dial(peer, caller):
    peer.full = True
    with tool(peer, caller) as proc:
        stderr = finish(proc, ok=False)
    assert "ws_session_capacity_unavailable" in stderr
    assert "occupied/limit=3/3" in stderr
    assert [event for event, _ in peer.events] == ["status", "start", "reserve"]


def test_probe_fourth_slot_refusal_closes_and_releases_open_slots(peer):
    with tool(peer, PROBE, "4") as proc:
        stderr = finish(proc, ok=False)
    assert "invalid_socket_slot" in stderr
    assert [q["slot"] for event, q in peer.events if event == "reserve"] == ["0", "1", "2", "3"]
    assert [q["slot"] for event, q in peer.events if event == "release"] == ["2", "1", "0"]
    assert peer.occupied == 0


def test_probe_lock_preserves_live_boot_then_restart_clears_crashed_slot(peer):
    with tool(peer, PROBE, HOLD_S="30") as first:
        assert peer.connected.wait(8)
        old_boot = peer.owners[PROBE]
        assert peer.occupied == 1
        before = list(peer.events)
        with tool(peer, PROBE) as concurrent:
            assert "tool_already_running" in finish(concurrent, ok=False)
        assert peer.events == before
        assert peer.owners[PROBE] == old_boot
        assert peer.occupied == 1
        first.kill()
        first.wait(timeout=8)
    assert peer.occupied == 1
    assert all(event != "release" for event, _ in peer.events)
    with tool(peer, PROBE) as restarted:
        finish(restarted)
    start = [q for event, q in peer.events if event == "start"][-1]
    assert start["previous_boot_id"] == old_boot
    assert start["boot_id"] != old_boot
    assert peer.owners[PROBE] == start["boot_id"]
    assert peer.occupied == 0


def test_lost_reserve_reply_is_fenced_without_dial(peer):
    peer.lose_reserve_reply = True
    with tool(peer, PROBE) as proc:
        assert "coordinator_transport_error" in finish(proc, ok=False)
    assert [event for event, _ in peer.events] == ["status", "start", "reserve", "release"]
    assert peer.occupied == 0


def test_reserve_persistence_error_with_snapshot_is_fenced_without_dial(peer):
    peer.reserve_persistence_failed = True
    with tool(peer, PROBE) as proc:
        stderr = finish(proc, ok=False)
    assert "ws_session_persistence_unavailable (HTTP 503)" in stderr
    assert "occupied/limit=1/3" in stderr
    assert [event for event, _ in peer.events] == ["status", "start", "reserve", "release"]
    reserve, release = [q for _, q in peer.events[-2:]]
    assert release == {**reserve, "action": "release", "close_completed": True}
    assert peer.occupied == 0


def test_tcp_reset_preserves_original_read_error_and_returns_slot(peer):
    peer.reset_after_ack = True
    with tool(peer, INVESTOR, "--minutes", "1", "--no-control", "--key", "UBT:U301") as proc:
        stderr = finish(proc, ok=False)
    assert "ConnectionResetError" in stderr
    assert [event for event, _ in peer.events] == ["status", "start", "reserve", "ws-token", "connect", "release"]
    assert peer.events[-1][1]["close_completed"] is True
    assert peer.occupied == 0


def test_close_failure_keeps_slot_reserved(peer):
    prelude = """
import pathlib, runpy, sys
script = sys.argv.pop(1)
sys.path.insert(0, str(pathlib.Path(script).parent))
from ls_probe_websocket import WSClient
connect = WSClient.connect
class FailingClose:
    def __init__(self, sock):
        self.sock = sock
    def __getattr__(self, name):
        return getattr(self.sock, name)
    def close(self):
        raise OSError("synthetic transport close failure")
def connect_and_wrap(self, url):
    connect(self, url)
    self.sock = FailingClose(self.sock)
WSClient.connect = connect_and_wrap
runpy.run_path(script, run_name="__main__")
"""
    with tool(peer, PROBE, prelude=prelude) as proc:
        assert "socket_close_unconfirmed" in finish(proc, ok=False)
    assert "release" not in [event for event, _ in peer.events]
    assert peer.occupied == 1
