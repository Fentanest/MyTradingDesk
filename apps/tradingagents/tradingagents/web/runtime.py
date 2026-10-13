from __future__ import annotations

from collections import deque
from datetime import datetime
import os
from pathlib import Path
import threading
from typing import Any, Dict, List, Optional
from uuid import uuid4

from cli.announcements import fetch_announcements
from .runtime_config import (
    OUTPUT_LANGUAGE_OPTIONS,
    PROVIDER_METADATA,
    PROVIDER_OPTIONS,
    RESEARCH_DEPTH_OPTIONS,
    build_runtime_model_options,
    default_backend_url,
    fetch_openrouter_models,
)
from .runtime_read_service import (
    get_runtime_run_detail,
    get_runtime_meta,
    list_runtime_runs,
    lookup_runtime_reports,
    resolve_runtime_agent_docx_file,
    resolve_runtime_report_docx_file,
    resolve_runtime_report_file,
    resolve_runtime_section_docx_file,
    resolve_runtime_structured_report,
)
from .runtime_control_service import (
    cancel_runtime_run,
    clear_runtime_checkpoints,
    clear_runtime_saved_reports,
    requeue_runtime_run,
    submit_runtime_run,
)
from .runtime_model import AnalysisRun, detect_asset_type
from .runtime_manager_bindings import (
    bind_runtime_manager_callbacks,
    bind_runtime_manager_config_helpers,
    bind_runtime_manager_private_helpers,
    bind_runtime_manager_runtime_helpers,
)
from .runtime_state_service import serialize_runtime_run_summary
from .runtime_manager_threads import (
    bootstrap_runtime_manager,
)
from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.run_constants import (
    ANALYST_OPTIONS,
    ANALYST_ORDER,
    INDIVIDUAL_TO_GROUPED_SECTION,
    REPORT_SECTION_TITLES,
)
from tradingagents.tickers import normalize_ticker_symbol
from tradingagents.graph.checkpointer import (
    clear_all_checkpoints,
)
from tradingagents.llm_clients.api_key_env import (
    PROVIDER_API_KEY_ENV,
    get_api_key_env,
)
from tradingagents.llm_clients.model_catalog import get_model_options

__all__ = [
    "INDIVIDUAL_TO_GROUPED_SECTION",
    "REPORT_SECTION_TITLES",
    "TradingAgentsWebManager",
    "datetime",
    "os",
]

class TradingAgentsWebManager:
    def __init__(self) -> None:
        self._runs: Dict[str, AnalysisRun] = {}
        self._queue: deque[str] = deque()
        self._lock = threading.Lock()
        self._condition = threading.Condition(self._lock)
        self._openrouter_cache: Dict[str, Any] = {"fetched_at": 0.0, "models": []}
        bind_runtime_manager_private_helpers(
            self,
            results_root=DEFAULT_CONFIG["results_dir"],
        )
        bind_runtime_manager_runtime_helpers(
            self,
            results_root=DEFAULT_CONFIG["results_dir"],
            default_config=DEFAULT_CONFIG,
            analysis_run_cls=AnalysisRun,
        )
        bind_runtime_manager_callbacks(self)
        bind_runtime_manager_config_helpers(
            self,
            build_runtime_model_options_fn=build_runtime_model_options,
            default_backend_url_fn=default_backend_url,
            fetch_openrouter_models_fn=fetch_openrouter_models,
            get_model_options_fn=get_model_options,
        )
        bootstrap_runtime_manager(self)

    def get_meta(self) -> Dict[str, Any]:
        return get_runtime_meta(
            self._lock,
            self._queue,
            provider_options=PROVIDER_OPTIONS,
            provider_api_key_env=PROVIDER_API_KEY_ENV,
            analyst_options=ANALYST_OPTIONS,
            research_depth_options=RESEARCH_DEPTH_OPTIONS,
            output_language_options=OUTPUT_LANGUAGE_OPTIONS,
            default_config=DEFAULT_CONFIG,
            build_model_options_fn=self._get_model_options,
            get_api_key_env_fn=get_api_key_env,
            fetch_announcements_fn=fetch_announcements,
        )

    def submit_run(self, payload: Dict[str, Any]) -> str:
        return submit_runtime_run(
            payload,
            self._condition,
            self._runs,
            self._queue,
            analysis_run_cls=AnalysisRun,
            analyst_options=ANALYST_OPTIONS,
            analyst_order=ANALYST_ORDER,
            provider_metadata=PROVIDER_METADATA,
            default_config=DEFAULT_CONFIG,
            normalize_ticker_symbol_fn=normalize_ticker_symbol,
            detect_asset_type_fn=detect_asset_type,
            default_backend_url_fn=self._default_backend_url,
            initialize_run_state_fn=self._initialize_run_state,
            initialize_run_storage_fn=self._initialize_run_storage,
            persist_run_snapshot_fn=self._persist_run_snapshot,
            run_id_factory=lambda: uuid4().hex[:12],
        )

    def cancel_run(self, run_id: str) -> Dict[str, Any]:
        return cancel_runtime_run(
            run_id,
            self._condition,
            self._runs,
            self._queue,
            persist_run_snapshot_fn=self._persist_run_snapshot,
        )

    def requeue_run(self, run_id: str) -> Dict[str, Any]:
        return requeue_runtime_run(
            run_id,
            self._condition,
            self._runs,
            self._queue,
            persist_run_snapshot_fn=self._persist_run_snapshot,
        )

    def list_runs(self) -> List[Dict[str, Any]]:
        return list_runtime_runs(
            self._lock,
            self._runs,
            self._queue,
            serialize_run_summary_fn=serialize_runtime_run_summary,
        )

    def get_run(self, run_id: str) -> Dict[str, Any]:
        return get_runtime_run_detail(
            run_id,
            self._lock,
            self._runs,
            self._queue,
            serialize_run_fn=self._serialize_run,
        )

    def get_report_file(self, run_id: str) -> Optional[Path]:
        return resolve_runtime_report_file(run_id, self._lock, self._runs)

    def get_report_docx_file(self, run_id: str) -> Optional[Path]:
        return resolve_runtime_report_docx_file(run_id, self._lock, self._runs)

    def get_structured_report(self, run_id: str) -> Optional[Dict[str, Any]]:
        return resolve_runtime_structured_report(
            run_id,
            self._lock,
            self._runs,
            saved_report_dir_for_run_fn=self._saved_report_dir_for_run,
        )

    def get_section_docx_file(self, run_id: str, section_key: str) -> Optional[Path]:
        return resolve_runtime_section_docx_file(
            run_id,
            section_key,
            self._lock,
            self._runs,
        )

    def get_agent_docx_file(self, run_id: str, agent_key: str) -> Optional[Path]:
        return resolve_runtime_agent_docx_file(
            run_id,
            agent_key,
            self._lock,
            self._runs,
        )

    def lookup_reports(
        self,
        ticker: str,
        *,
        analysis_date: Optional[str] = None,
        limit: int = 5,
    ) -> Dict[str, Any]:
        return lookup_runtime_reports(
            ticker,
            self._lock,
            self._runs,
            analysis_date=analysis_date,
            limit=limit,
            manifest_for_run_fn=self._manifest_for_run,
            structured_report_for_run_fn=self._structured_report_for_run,
        )

    def clear_checkpoints(self) -> int:
        return clear_runtime_checkpoints(
            self._lock,
            self._runs,
            data_cache_dir=DEFAULT_CONFIG["data_cache_dir"],
            clear_all_checkpoints_fn=clear_all_checkpoints,
        )

    def clear_saved_reports(self) -> Dict[str, int]:
        return clear_runtime_saved_reports(
            self._condition,
            self._runs,
            self._queue,
            results_root=Path(DEFAULT_CONFIG["results_dir"]),
        )

    def _worker_loop(self) -> None:
        self._run_worker_loop()
