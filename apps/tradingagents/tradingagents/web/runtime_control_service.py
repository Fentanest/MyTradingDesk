from __future__ import annotations

from copy import deepcopy
from datetime import datetime, timedelta
from pathlib import Path
from typing import (
    Any,
    Callable,
    Dict,
    Mapping,
    MutableMapping,
    MutableSequence,
    Optional,
    Sequence,
    Type,
)

from ._runtime_clock import iso_timestamp, utc_now
from .runtime_manager_api import clear_saved_reports_state
from .runtime_submit import build_submitted_run


class ClientRequestConflict(ValueError):
    """A submission ID was reused with different analysis inputs."""


def submit_runtime_run(
    payload: Dict[str, Any],
    condition: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    analysis_run_cls: Type[Any],
    analyst_options: Sequence[Dict[str, Any]],
    analyst_order: Sequence[str],
    provider_metadata: Mapping[str, Any],
    default_config: Mapping[str, Any],
    normalize_ticker_symbol_fn: Callable[[str], str],
    detect_asset_type_fn: Callable[[str], str],
    default_backend_url_fn: Callable[[str], Optional[str]],
    initialize_run_state_fn: Callable[[Any], None],
    initialize_run_storage_fn: Callable[[Any], None],
    persist_run_snapshot_fn: Callable[[Any], None],
    run_id_factory: Callable[[], str],
    build_submitted_run_fn: Callable[..., Any] = build_submitted_run,
    now_fn: Callable[[], datetime] = utc_now,
) -> str:
    client_request_id = payload.get("client_request_id")
    if client_request_id is not None and (
        not isinstance(client_request_id, str) or not 1 <= len(client_request_id) <= 128
    ):
        raise ValueError("client_request_id must be a string of 1 to 128 characters.")
    run = build_submitted_run_fn(
        payload,
        analysis_run_cls=analysis_run_cls,
        analyst_options=analyst_options,
        analyst_order=analyst_order,
        provider_metadata=provider_metadata,
        default_config=dict(default_config),
        normalize_ticker_symbol_fn=normalize_ticker_symbol_fn,
        detect_asset_type_fn=detect_asset_type_fn,
        default_backend_url_fn=default_backend_url_fn,
        run_id_factory=run_id_factory,
    )
    run.submitted_request = deepcopy(run.request)
    with condition:
        # Reuse the persisted request and creation time, including restored runs.
        # The fixed 24h window is bounded by retained/restored run history (100
        # snapshots after restart); clearing that history also removes the key.
        if client_request_id is not None:
            for existing in runs.values():
                if existing.request.get("client_request_id") != client_request_id:
                    continue
                if not existing.created_at:
                    continue
                created_at = datetime.fromisoformat(existing.created_at.replace("Z", "+00:00"))
                if now_fn() - created_at >= timedelta(hours=24):
                    continue
                original_request = existing.submitted_request or existing.request
                if original_request != run.submitted_request:
                    raise ClientRequestConflict("client_request_id already used with different analysis inputs.")
                return existing.run_id
        initialize_run_state_fn(run)
        initialize_run_storage_fn(run)
        # Save the key before making paid work available to the worker.
        persist_run_snapshot_fn(run)
        runs[run.run_id] = run
        queue.append(run.run_id)
        condition.notify_all()
    return run.run_id


def cancel_runtime_run(
    run_id: str,
    condition: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
    now_fn: Callable[[], datetime] = utc_now,
) -> Dict[str, Any]:
    """분석 강제 중지. queued면 큐에서 빼 즉시 취소, running이면 다음 chunk 경계에서
    중단하도록 플래그를 세운다(graph 루프가 RunCancelledError를 던진다)."""
    with condition:
        run = runs.get(run_id)
        if run is None:
            return {"ok": False, "reason": "not_found"}
        status = run.status
        if status == "queued":
            try:
                queue.remove(run_id)
            except ValueError:
                pass
            run.status = "cancelled"
            run.completed_at = iso_timestamp(now_fn())
            run.messages.append(
                {
                    "timestamp": iso_timestamp(now_fn()),
                    "type": "시스템",
                    "content": "대기열에서 분석을 취소했습니다.",
                }
            )
            result = {"ok": True, "mode": "dequeued", "status": "cancelled"}
        elif status == "running":
            run.cancel_requested = True
            result = {"ok": True, "mode": "cancel_requested", "status": "running"}
        else:
            return {"ok": False, "reason": f"not_cancellable:{status}"}
    persist_run_snapshot_fn(run)
    return result


def requeue_runtime_run(
    run_id: str,
    condition: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
    now_fn: Callable[[], datetime] = utc_now,
) -> Dict[str, Any]:
    """멈춘/실패/취소된 분석을 다시 큐에 넣어 재시작한다(체크포인트가 있으면 이어서)."""
    with condition:
        run = runs.get(run_id)
        if run is None:
            return {"ok": False, "reason": "not_found"}
        if run.status == "running":
            return {"ok": False, "reason": "already_running"}
        run.status = "queued"
        run.cancel_requested = False
        run.error = None
        run.completed_at = None
        if run_id not in queue:
            queue.append(run_id)
        run.messages.append(
            {
                "timestamp": iso_timestamp(now_fn()),
                "type": "시스템",
                "content": "분석을 다시 시작합니다.",
            }
        )
        condition.notify_all()
    persist_run_snapshot_fn(run)
    return {"ok": True, "status": "queued"}


def clear_runtime_checkpoints(
    lock: Any,
    runs: MutableMapping[str, Any],
    *,
    data_cache_dir: str,
    clear_all_checkpoints_fn: Callable[[str], int],
) -> int:
    with lock:
        running = any(run.status == "running" for run in runs.values())
    if running:
        raise RuntimeError("Cannot clear checkpoints while a run is in progress.")
    return clear_all_checkpoints_fn(data_cache_dir)


def clear_runtime_saved_reports(
    condition: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    results_root: Path,
    clear_saved_reports_state_fn: Callable[..., Dict[str, int]] = clear_saved_reports_state,
) -> Dict[str, int]:
    with condition:
        result = clear_saved_reports_state_fn(
            results_root=results_root,
            runs=runs,
            queue=queue,
        )
        condition.notify_all()
    return result
