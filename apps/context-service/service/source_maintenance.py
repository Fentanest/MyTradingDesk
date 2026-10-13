"""Runtime source maintenance lease and complete bundle-build drain accounting.

The lease is deliberately process-local: it controls the exact context-service
process that owns refresher and detached build threads. A lease blocks new
registrations/builds, drains every tracked build, and permits one tagged probe
build. Provider adapters can inspect the current build tag before outbound I/O.
"""

from __future__ import annotations

from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass
import secrets
from threading import Condition
from time import monotonic
from typing import Iterator
from uuid import uuid4


class SourceMaintenanceBlocked(RuntimeError):
    """A normal build/outbound was rejected while a source lease is active."""


@dataclass(frozen=True)
class BuildContext:
    build_id: str
    origin: str
    lease_token: str | None


class SourceMaintenanceManager:
    def __init__(self) -> None:
        self._condition = Condition()
        # ContextVar + copy_context() at the task executor boundary keeps the
        # tagged probe identity on provider worker threads.  threading.local
        # silently lost it and made the one allowed SEC probe block itself.
        self._current_context: ContextVar[BuildContext | None] = ContextVar(
            f"source_maintenance_build_{id(self)}",
            default=None,
        )
        self._lease: dict[str, object] | None = None
        self._active: dict[str, dict[str, str]] = {}

    def begin(self, source: str, origin: str, drain_timeout_seconds: float) -> dict[str, object]:
        normalized_source = source.strip().lower()
        if normalized_source not in {"sec"}:
            raise ValueError(f"unsupported maintenance source: {source}")
        token = secrets.token_urlsafe(24)
        with self._condition:
            if self._lease is not None:
                raise SourceMaintenanceBlocked("a source maintenance lease is already active")
            self._lease = {
                "source": normalized_source,
                "origin": origin.strip() or "maintenance",
                "token": token,
                "probe_build_started": False,
                "probe_endpoint_sequence": [],
            }
            deadline = monotonic() + max(float(drain_timeout_seconds), 0.0)
            while self._active:
                remaining = deadline - monotonic()
                if remaining <= 0:
                    break
                self._condition.wait(remaining)
            if self._active:
                # A lease that did not drain cannot prove a single outbound
                # probe.  Roll the tentative lease back instead of returning a
                # token with drained=false.
                self._lease = None
                self._condition.notify_all()
                raise SourceMaintenanceBlocked(
                    "source maintenance drain timed out with active builds"
                )
            return self._snapshot_locked(include_token=True)

    def end(self, token: str) -> dict[str, object]:
        with self._condition:
            self._require_token_locked(token)
            if self._active:
                raise SourceMaintenanceBlocked("cannot release maintenance while a probe build is active")
            released = self._snapshot_locked(include_token=False)
            self._lease = None
            self._condition.notify_all()
            return released

    def end_by_operator(self) -> dict[str, object]:
        """Release the current lease using the separately authenticated ops plane.

        The HTTP control plane must never return the internal build lease token.
        Operator authentication is therefore the authority for generic cleanup.
        """
        with self._condition:
            if self._lease is None:
                return self._snapshot_locked(include_token=False)
            if self._active:
                raise SourceMaintenanceBlocked(
                    "cannot release maintenance while a probe build is active"
                )
            released = self._snapshot_locked(include_token=False)
            self._lease = None
            self._condition.notify_all()
            return released

    def status(self) -> dict[str, object]:
        with self._condition:
            return self._snapshot_locked(include_token=False)

    def registration_allowed(self) -> bool:
        with self._condition:
            return self._lease is None

    def normal_build_allowed(self) -> bool:
        return self.registration_allowed()

    def cache_only_required(self, lease_token: str | None) -> bool:
        with self._condition:
            if self._lease is None:
                return False
            return not secrets.compare_digest(str(self._lease["token"]), lease_token or "")

    @contextmanager
    def build(self, origin: str, lease_token: str | None = None) -> Iterator[BuildContext]:
        with self._condition:
            if self._lease is not None:
                expected = str(self._lease["token"])
                if not secrets.compare_digest(expected, lease_token or ""):
                    raise SourceMaintenanceBlocked("fresh context builds are cache-only during source maintenance")
                if bool(self._lease["probe_build_started"]):
                    raise SourceMaintenanceBlocked("the tagged maintenance probe build was already consumed")
                self._lease["probe_build_started"] = True
            build_id = uuid4().hex
            context = BuildContext(build_id=build_id, origin=origin, lease_token=lease_token)
            self._active[build_id] = {"origin": origin}
            context_token = self._current_context.set(context)
        try:
            yield context
        finally:
            self._current_context.reset(context_token)
            with self._condition:
                self._active.pop(build_id, None)
                self._condition.notify_all()

    def current_build(self) -> BuildContext | None:
        value = self._current_context.get()
        return value if isinstance(value, BuildContext) else None

    def outbound_allowed(self, source: str) -> tuple[bool, str]:
        normalized_source = source.strip().lower()
        with self._condition:
            if self._lease is None or self._lease["source"] != normalized_source:
                return True, self.current_build().origin if self.current_build() else "direct"
            context = self.current_build()
            if context is None or not secrets.compare_digest(
                str(self._lease["token"]), context.lease_token or ""
            ):
                return False, context.origin if context else "direct"
            # The build id distinguishes the several SEC HTTP legs belonging
            # to one financials probe from a later probe with the same human
            # label.  The adapter persists this origin while the recovery gate
            # is locked, so a successful ticker-map leg cannot accidentally
            # admit a different build during the 24-hour cooldown.
            return True, f"maintenance_probe:{context.build_id}:{context.origin}"

    def authorize_probe_endpoint(self, source: str, endpoint_class: str) -> None:
        """Enforce the one SEC recovery build's exact outbound leg order."""
        normalized_source = source.strip().lower()
        with self._condition:
            if self._lease is None or self._lease["source"] != normalized_source:
                return
            context = self.current_build()
            if context is None or not secrets.compare_digest(
                str(self._lease["token"]), context.lease_token or ""
            ):
                raise SourceMaintenanceBlocked("untagged maintenance outbound rejected")
            allowed = ("ticker_map", "submissions", "companyfacts")
            sequence = self._lease["probe_endpoint_sequence"]
            if not isinstance(sequence, list):
                raise SourceMaintenanceBlocked("invalid maintenance endpoint ledger")
            expected = allowed[len(sequence)] if len(sequence) < len(allowed) else None
            if endpoint_class != expected:
                raise SourceMaintenanceBlocked(
                    f"SEC recovery endpoint order rejected: expected={expected} got={endpoint_class}"
                )
            sequence.append(endpoint_class)

    def probe_endpoint_sequence(self) -> list[str]:
        with self._condition:
            if self._lease is None:
                return []
            value = self._lease.get("probe_endpoint_sequence")
            return list(value) if isinstance(value, list) else []

    def probe_completion_allowed(self, source: str, lease_token: str | None) -> bool:
        """Validate that an isolated probe finished under the active lease."""
        normalized_source = source.strip().lower()
        with self._condition:
            if self._lease is None or self._lease["source"] != normalized_source:
                return False
            if not secrets.compare_digest(
                str(self._lease["token"]), lease_token or ""
            ):
                return False
            return bool(self._lease["probe_build_started"]) and not self._active

    def _require_token_locked(self, token: str) -> None:
        if self._lease is None or not secrets.compare_digest(str(self._lease["token"]), token):
            raise PermissionError("invalid source maintenance lease token")

    def _snapshot_locked(self, *, include_token: bool) -> dict[str, object]:
        if self._lease is None:
            return {"active": False, "active_build_count": len(self._active), "active_builds": list(self._active.values())}
        snapshot: dict[str, object] = {
            "active": True,
            "source": self._lease["source"],
            "origin": self._lease["origin"],
            "drained": not self._active,
            "probe_build_started": self._lease["probe_build_started"],
            "probe_endpoint_sequence": list(self._lease["probe_endpoint_sequence"]),
            "active_build_count": len(self._active),
            "active_builds": list(self._active.values()),
        }
        if include_token:
            snapshot["lease_token"] = self._lease["token"]
        return snapshot


source_maintenance = SourceMaintenanceManager()
