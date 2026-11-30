"""Authenticated client for the central LS REST egress.

Callers submit a logical TR/body; they never choose an upstream URL or carry LS
OAuth credentials.  Coordinator retries reuse one request_id, so the server can
deduplicate a lost coordinator response without duplicating broker traffic.
"""

from __future__ import annotations

import fcntl
import hashlib
import hmac
from http.client import HTTPException
import json
import os
from pathlib import Path
import random
import time
import urllib.error
import urllib.request
from typing import Mapping
from uuid import uuid4


class LSCoordinatedHTTPError(RuntimeError):
    def __init__(self, tr: str, status: int, body: str, *, outcome_unknown: bool = False):
        super().__init__(f"LS {tr} HTTP {status}: {body[:200]}")
        self.status = status
        self.body = body
        self.outcome_unknown = outcome_unknown


class WSSessionError(RuntimeError):
    def __init__(self, status: int | None, code: str, snapshot: dict | None = None, body: str = ""):
        self.status = status
        self.code = code
        self.snapshot = snapshot
        self.body = body
        message = f"LS WebSocket: {code}"
        if status is not None:
            message += f" (HTTP {status})"
        if snapshot and type(snapshot.get("occupied")) is int and type(snapshot.get("limit")) is int:
            message += f" [occupied/limit={snapshot['occupied']}/{snapshot['limit']}]"
        super().__init__(message)

    @classmethod
    def from_http(cls, status: int, body: str) -> WSSessionError:
        try:
            payload = json.loads(body)
        except ValueError:
            payload = None
        if not isinstance(payload, dict):
            payload = {}
        details = payload.get("details")
        snapshot = details.get("ws_sessions") if isinstance(details, dict) else None
        code = payload.get("code")
        return cls(status, code if isinstance(code, str) else "coordinator_http_error",
                   snapshot if isinstance(snapshot, dict) else None, body)


def _default_secret_path() -> Path:
    explicit = os.environ.get("LS_COORDINATOR_AUTH_SECRET_FILE", "").strip()
    if explicit:
        return Path(explicit)
    container = Path("/run/secrets/ls_coordinator_repair_operator")
    if container.exists():
        return container
    return Path(__file__).resolve().parents[1] / "data" / "secrets" / "ls-coordinator" / "ls-coordinator-repair-operator.key"


class Coordinator:
    def __init__(self, caller: str, base_url: str | None = None):
        self.caller = caller
        self.base = (base_url or os.environ.get("LS_COORDINATOR_URL") or "http://127.0.0.1:2996").strip().rstrip("/")
        if not self.base:
            raise RuntimeError("LS_COORDINATOR_URL이 비어 있어 LS REST를 전송할 수 없음")
        try:
            self._secret = _default_secret_path().read_bytes().strip()
        except OSError as exc:
            raise RuntimeError("LS coordinator auth secret을 읽을 수 없음") from exc
        if len(self._secret) < 32:
            raise RuntimeError("LS coordinator auth secret이 너무 짧음")

    def _post_json(self, path: str, payload: Mapping[str, object], timeout: float, *, retry: bool = True) -> dict:
        body = json.dumps(payload, separators=(",", ":")).encode()
        signature = hmac.new(self._secret, body, hashlib.sha256).hexdigest()
        last_error: BaseException | None = None
        attempts = 4 if retry else 1
        ws_request = path == "/v2/ws-sessions" or "ws_session_schema_version" in payload
        for attempt in range(attempts):
            request = urllib.request.Request(
                f"{self.base}{path}", data=body, method="POST",
                headers={"content-type": "application/json", "X-LS-Signature": signature},
            )
            try:
                with urllib.request.urlopen(request, timeout=timeout) as response:
                    return json.loads(response.read().decode())
            except urllib.error.HTTPError as exc:
                if ws_request:
                    try:
                        response_body = exc.read().decode(errors="replace")
                    except (HTTPException, OSError):
                        raise WSSessionError(exc.code, "coordinator_transport_error") from None
                    raise WSSessionError.from_http(exc.code, response_body) from None
                response_body = exc.read().decode(errors="replace")[:240]
                if exc.code < 500:
                    raise RuntimeError(f"LS coordinator {path} HTTP {exc.code}: {response_body}") from None
                last_error = RuntimeError(f"LS coordinator {path} HTTP {exc.code}: {response_body}")
            except (urllib.error.URLError, TimeoutError, OSError) as exc:
                if ws_request:
                    raise WSSessionError(None, "coordinator_transport_error") from None
                last_error = exc
            except (ValueError, HTTPException):
                if ws_request:
                    raise WSSessionError(None, "invalid_coordinator_response") from None
                raise
            if attempt + 1 >= attempts:
                break
            delay = min(0.2 * (2**attempt), 2.0) * random.uniform(0.8, 1.2)
            time.sleep(delay)
        raise RuntimeError(f"LS coordinator {path} retries exhausted: {last_error}") from None

    def execute(
        self,
        *,
        tr: str,
        lane: str,
        body: Mapping[str, object],
        cursor: str = "",
        work_unit: str = "",
        continuation_key: str = "",
        continuation: bool = False,
        timeout: float = 45,
    ) -> bytes:
        request_id = f"{self.caller}-{uuid4().hex}"
        order = tr.upper() in {"CSPAT00601", "CSPAT00701", "CSPAT00801", "COSAT00301", "COSAT00311"}
        response = self._post_json(
            "/v2/execute",
            {
                "request_id": request_id,
                "caller": self.caller,
                "tr": tr,
                "lane": lane,
                "logical_work_id": work_unit or tr,
                "cursor": cursor,
                "profile": "prod",
                "continuation_key": continuation_key,
                "continuation": continuation,
                "body": dict(body),
            },
            timeout,
            retry=not order,
        )
        payload = response.get("payload")
        encoded = json.dumps(payload, separators=(",", ":")).encode() if not isinstance(payload, str) else payload.encode()
        status = int(response.get("status") or 0)
        if bool(response.get("outcome_unknown")) or not 200 <= status < 300:
            raise LSCoordinatedHTTPError(tr, status, encoded.decode(errors="replace"), outcome_unknown=bool(response.get("outcome_unknown")))
        return encoded

    def ws_session(self, action: str, *, timeout: float = 30, **fields: object) -> dict:
        return self._post_json(
            "/v2/ws-sessions",
            {**fields, "schema_version": 1, "caller": self.caller, "action": action},
            timeout,
            retry=False,
        )

    def ws_token(self, *, timeout: float = 30, ws_session_schema_version: int | None = None,
                 process_boot_id: str = "") -> dict:
        payload = {"caller": self.caller, "profile": "prod"}
        if ws_session_schema_version is not None:
            payload.update(ws_session_schema_version=ws_session_schema_version, process_boot_id=process_boot_id)
        return self._post_json(
            "/v2/ws-token",
            payload,
            timeout,
            retry=ws_session_schema_version is None,
        )

    def complete(self, tr: str, lane: str, work_unit: str) -> None:
        # v2 transport reports every logical attempt terminally in the same process.
        _ = (tr, lane, work_unit)

    def read(
        self,
        request: urllib.request.Request,
        *,
        tr: str,
        lane: str,
        cursor: str = "",
        work_unit: str = "",
        timeout: float = 45,
        done: bool = False,
    ) -> bytes:
        """Compatibility shim while host tools shed URL/header construction."""
        _ = done
        if tr == "oauth2-token":
            return json.dumps(self.ws_token(timeout=timeout), separators=(",", ":")).encode()
        try:
            body = json.loads((request.data or b"{}").decode())
        except (json.JSONDecodeError, UnicodeDecodeError) as exc:
            raise RuntimeError("LS v2 body must be JSON") from exc
        continuation = request.get_header("tr_cont_key") or ""
        return self.execute(
            tr=tr,
            lane=lane,
            body=body,
            cursor=cursor,
            work_unit=work_unit,
            continuation_key=continuation,
            continuation=bool(continuation),
            timeout=timeout,
        )


_RESERVATION_NOT_GRANTED = frozenset({
    "ws_session_capacity_unavailable",
    "owner_unconfirmed",
    "owner_boot_mismatch",
    "socket_close_unconfirmed",
    "stale_socket_revision",
    "socket_revision_already_closed",
    "invalid_socket_slot",
    "invalid_process_boot_id",
    "unsupported_ws_session_contract",
    "coordinator_unavailable",
})


class WSSessionManager:
    """Own one manual tool boot and its monotonically increasing slot revisions."""

    def __init__(self, coordinator: Coordinator):
        self.coordinator = coordinator
        self.boot_id = uuid4().hex
        self.revision = 0
        self.lock = None
        self.lock_dir = Path(os.environ.get("LS_WS_PROBE_LOCK_DIR") or
                             Path(__file__).resolve().parents[1] / "data/shared/ws-probe-locks")

    def __enter__(self) -> WSSessionManager:
        self.lock_dir.mkdir(parents=True, exist_ok=True)
        lock = (self.lock_dir / f"{self.coordinator.caller}.lock").open("a")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            lock.close()
            raise WSSessionError(None, "tool_already_running") from None
        except BaseException:
            lock.close()
            raise
        self.lock = lock
        return self

    def __exit__(self, *exc):
        self.lock.close()
        self.lock = None

    @staticmethod
    def owners(view):
        if not isinstance(view, dict) or view.get("schema_version") != 1 or not isinstance(view.get("owners"), dict):
            raise WSSessionError(None, "invalid_session_snapshot")
        return view["owners"]

    def ensure_boot(self) -> None:
        view = self.coordinator.ws_session("status")
        previous = self.owners(view).get(self.coordinator.caller, "")
        view = self.coordinator.ws_session("start", boot_id=self.boot_id, previous_boot_id=previous)
        if self.owners(view).get(self.coordinator.caller) != self.boot_id:
            raise WSSessionError(None, "boot_unconfirmed", view)

    def _confirms(self, view: dict, slot: str, revision: int, state: str) -> bool:
        if self.owners(view).get(self.coordinator.caller) != self.boot_id or not isinstance(view.get("slots"), list):
            return False
        return any(
            isinstance(row, dict) and row.get("caller") == self.coordinator.caller
            and row.get("boot_id") == self.boot_id and row.get("slot") == slot
            and row.get("revision") == revision and row.get("state") == state
            for row in view["slots"]
        )

    def reserve(self, slot: str) -> int:
        self.revision += 1
        revision = self.revision
        try:
            view = self.coordinator.ws_session("reserve", boot_id=self.boot_id, slot=slot, revision=revision)
            if not self._confirms(view, slot, revision, "reserved") or view.get("complete") is not True or not (
                type(view.get("occupied")) is int and type(view.get("limit")) is int
                and 1 <= view["occupied"] <= view["limit"] == 3
            ):
                raise WSSessionError(None, "reservation_unconfirmed", view if isinstance(view, dict) else None)
        except (WSSessionError, KeyboardInterrupt) as exc:
            # A snapshot alone cannot establish that a failed reserve did not commit.
            not_granted = (
                isinstance(exc, WSSessionError) and exc.status is not None and exc.snapshot is not None
                and exc.code in _RESERVATION_NOT_GRANTED
            )
            if not not_granted:
                self.release(slot, revision)
            raise
        return revision

    def release(self, slot: str, revision: int) -> None:
        view = self.coordinator.ws_session("release", boot_id=self.boot_id, slot=slot,
                                           revision=revision, close_completed=True)
        if not self._confirms(view, slot, revision, "released"):
            raise WSSessionError(None, "release_unconfirmed", view if isinstance(view, dict) else None)

    def token(self, *, timeout: float = 30) -> str:
        payload = self.coordinator.ws_token(timeout=timeout, ws_session_schema_version=1,
                                            process_boot_id=self.boot_id)
        token = payload.get("access_token") if isinstance(payload, dict) else None
        if not isinstance(token, str) or not token:
            raise WSSessionError(None, "access_token_missing")
        return token
