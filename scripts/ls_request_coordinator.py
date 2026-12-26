#!/usr/bin/env python3
"""Authenticated client for the central LS REST egress.

Callers submit a logical TR/body; they never choose an upstream URL or carry LS
OAuth credentials.  Coordinator retries reuse one request_id, so the server can
deduplicate a lost coordinator response without duplicating broker traffic.
"""

from __future__ import annotations

import fcntl
import json
import os
from pathlib import Path
import random
import sys
import urllib.request
from uuid import uuid4

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from _mtd_common.ls_coordinator_client import (  # noqa: E402
    Coordinator as _SharedCoordinator,
    LSCoordinatedHTTPError,
    _default_secret_path,
)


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


class Coordinator(_SharedCoordinator):
    EXECUTE_PATH = "/v2/execute"
    ORDER_TRS = frozenset(
        {
            "CSPAT00601",
            "CSPAT00701",
            "CSPAT00801",
            "COSAT00301",
            "COSAT00311",
        }
    )
    ws_error_class = WSSessionError

    def _retry_delay(self, attempt: int) -> float:
        return min(0.2 * (2**attempt), 2.0) * random.uniform(0.8, 1.2)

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
        if tr == "oauth2-token":
            return json.dumps(self.ws_token(timeout=timeout), separators=(",", ":")).encode()
        return super().read(
            request,
            tr=tr,
            lane=lane,
            cursor=cursor,
            work_unit=work_unit,
            timeout=timeout,
            done=done,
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
