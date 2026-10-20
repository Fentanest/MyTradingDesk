from __future__ import annotations

from pathlib import Path

import yaml

from .conftest import normalize_source
import ast

ROOT = Path(__file__).resolve().parents[2]


def test_tradingagents_runtime_delegates_report_artifact_helpers_to_runtime_reports_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_report_access_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_report_access.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_reports_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_reports.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_report_access import (" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_report_access'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "build_run_manifest" in runtime_manager_bindings_source
    assert "build_run_structured_report" in runtime_manager_bindings_source
    assert "resolve_run_saved_report_dir" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_report_access'
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "resolve_run_combined_report_paths" in runtime_state_service_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_reports'
               for node in ast.walk(ast.parse(runtime_report_access_source)))
    assert "infer_combined_report_paths" in runtime_report_access_source
    assert "load_or_build_report_manifest" in runtime_report_access_source
    assert "load_or_build_structured_report" in runtime_report_access_source
    assert "saved_report_dir_for_result" in runtime_report_access_source
    assert "def _resolve_saved_report_artifact(" not in runtime_source
    assert "def resolve_saved_report_artifact(" in runtime_reports_source
    assert "def infer_combined_report_paths(" in runtime_reports_source
    assert "def load_or_build_report_manifest(" in runtime_reports_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'load_or_build_structured_report'
               for node in ast.walk(ast.parse(runtime_reports_source)))
    assert "infer_combined_report_paths(" not in runtime_source
    assert "load_or_build_report_manifest(" not in runtime_source
    assert "load_or_build_structured_report(" not in runtime_source




def test_tradingagents_runtime_delegates_restore_helpers_to_runtime_restore_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_restore_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_restore.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_restore import (" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_restore'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "build_snapshot_restore_seed" in runtime_manager_bindings_source
    assert "build_legacy_summary_restore_seed" in runtime_manager_bindings_source
    assert "discover_runtime_snapshot_paths" in runtime_manager_bindings_source
    assert "discover_legacy_summary_paths" in runtime_manager_bindings_source
    assert "REPORT_ANALYST_MAP" not in runtime_source
    assert "canonical_structured_report_path" not in runtime_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'discover_runtime_snapshot_paths'
               for node in ast.walk(ast.parse(runtime_restore_source)))
    assert "def discover_legacy_summary_paths(" in runtime_restore_source
    assert "def build_snapshot_restore_seed(" in runtime_restore_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'build_legacy_summary_restore_seed'
               for node in ast.walk(ast.parse(runtime_restore_source)))




def test_tradingagents_runtime_delegates_section_helpers_to_runtime_sections_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_sections_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_sections.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_sections import (" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_sections'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "rebuild_grouped_sections" in runtime_manager_bindings_source
    assert "reconstruct_individual_reports_from_grouped" in runtime_manager_bindings_source
    assert "refresh_report_views" in runtime_manager_bindings_source
    assert "def _compose_grouped_section(" not in runtime_source
    assert "def _rebuild_grouped_sections(" not in runtime_source
    assert "def _reconstruct_individual_reports_from_grouped(" not in runtime_source
    assert "def _refresh_report_views(" not in runtime_source
    assert "def compose_grouped_section(" in runtime_sections_source
    assert "def rebuild_grouped_sections(" in runtime_sections_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'reconstruct_individual_reports_from_grouped'
               for node in ast.walk(ast.parse(runtime_sections_source)))
    assert "def refresh_report_views(" in runtime_sections_source




def test_tradingagents_runtime_delegates_persisted_run_restore_loop_to_runtime_persisted_runs_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_persisted_runs_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_persisted_runs.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_persisted_runs import load_persisted_runs" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_persisted_runs'
               and {('load_persisted_runs', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert normalize_source('restored_runs, pending_requeue = load_persisted_runs(', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert "def load_persisted_runs(" in runtime_persisted_runs_source
    assert "discover_runtime_snapshot_paths_fn" in runtime_persisted_runs_source
    assert "build_snapshot_restore_seed_fn" in runtime_persisted_runs_source
    assert "discover_legacy_summary_paths_fn" in runtime_persisted_runs_source
    assert "build_legacy_summary_restore_seed_fn" in runtime_persisted_runs_source
    assert "reconstruct_individual_reports_from_grouped_fn" in runtime_persisted_runs_source
    assert "prepare_run_for_restart_fn" in runtime_persisted_runs_source
    assert "refresh_report_views_fn" in runtime_persisted_runs_source
    assert normalize_source('base_dir = Path(results_root) / "by_date"', language="python") in normalize_source(runtime_persisted_runs_source, language="python")
    assert normalize_source('snapshot_paths = discover_runtime_snapshot_paths_fn(base_dir, limit=limit)', language="python") in normalize_source(runtime_persisted_runs_source, language="python")
    assert normalize_source('legacy_summary_paths = discover_legacy_summary_paths_fn(', language="python") in normalize_source(runtime_persisted_runs_source, language="python")
    assert "snapshot_paths = discover_runtime_snapshot_paths(" not in runtime_source
    assert "legacy_summary_paths = discover_legacy_summary_paths(" not in runtime_source




def test_tradingagents_runtime_delegates_report_access_helpers_to_runtime_report_access_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_report_access_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_report_access.py"
    ).read_text(encoding="utf-8")
    runtime_read_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_read_service.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_report_access import (" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_report_access'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "build_run_manifest" in runtime_manager_bindings_source
    assert "build_run_structured_report" in runtime_manager_bindings_source
    assert "resolve_run_saved_report_dir" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_report_access'
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "resolve_run_combined_report_paths" in runtime_state_service_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_report_access'
               for node in ast.walk(ast.parse(runtime_read_service_source)))
    assert "resolve_run_report_file" in runtime_read_service_source
    assert "resolve_run_report_docx_file" in runtime_read_service_source
    assert "resolve_run_section_docx_file" in runtime_read_service_source
    assert "resolve_run_agent_docx_file" in runtime_read_service_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'resolve_run_combined_report_paths'
               for node in ast.walk(ast.parse(runtime_report_access_source)))
    assert "def resolve_run_report_file(" in runtime_report_access_source
    assert "def resolve_run_report_docx_file(" in runtime_report_access_source
    assert "def build_run_manifest(" in runtime_report_access_source
    assert "def build_run_structured_report(" in runtime_report_access_source
    assert "infer_combined_report_paths(" in runtime_report_access_source
    assert "load_or_build_report_manifest(" in runtime_report_access_source
    assert "load_or_build_structured_report(" in runtime_report_access_source
    assert "resolve_run_report_file(" not in runtime_source
    assert "resolve_run_report_docx_file(" not in runtime_source
    assert "resolve_run_section_docx_file(" not in runtime_source
    assert "resolve_run_agent_docx_file(" not in runtime_source
    assert "infer_combined_report_paths(" not in runtime_source
    assert "load_or_build_report_manifest(" not in runtime_source
    assert "load_or_build_structured_report(" not in runtime_source




def test_tradingagents_runtime_delegates_model_helpers_to_runtime_model_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_model_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_model.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_model'
               and {('detect_asset_type', None), ('AnalysisRun', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_source)))
    assert "@dataclass" not in runtime_source
    assert "class AnalysisRun:" not in runtime_source
    assert "if is_crypto_ticker(ticker):" not in runtime_source
    assert "@dataclass" in runtime_model_source
    assert "class AnalysisRun:" in runtime_model_source
    assert "processed_message_ids" in runtime_model_source
    assert "lock: threading.Lock" in runtime_model_source
    assert normalize_source('def detect_asset_type(ticker: str) -> str:', language="python") in normalize_source(runtime_model_source, language="python")
    assert normalize_source('if is_crypto_ticker(ticker):', language="python") in normalize_source(runtime_model_source, language="python")




def test_tradingagents_runtime_delegates_control_surface_to_runtime_control_service_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_control_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_control_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_control_service'
               for node in ast.walk(ast.parse(runtime_source)))
    assert "submit_runtime_run" in runtime_source
    assert "clear_runtime_checkpoints" in runtime_source
    assert "clear_runtime_saved_reports" in runtime_source
    assert "def submit_runtime_run(" in runtime_control_service_source
    assert "def clear_runtime_checkpoints(" in runtime_control_service_source
    assert "def clear_runtime_saved_reports(" in runtime_control_service_source
    assert "with condition:" in runtime_control_service_source
    assert "build_submitted_run_fn(" in runtime_control_service_source
    assert "build_submitted_run(" not in runtime_source
    assert "clear_saved_reports_state(" not in runtime_source




def test_tradingagents_runtime_delegates_submit_helpers_to_runtime_submit_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_submit_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_submit.py"
    ).read_text(encoding="utf-8")
    runtime_control_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_control_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_submit'
               and {('build_submitted_run', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_control_service_source)))
    assert "build_submitted_run_fn(" in runtime_control_service_source
    assert 'raise ValueError("Ticker is required.")' not in runtime_source
    assert 'raise ValueError("LLM provider is required.")' not in runtime_source
    assert 'raise ValueError("Analysis date must use YYYY-MM-DD.")' not in runtime_source
    assert 'raise ValueError("Quick-thinking model is required.")' not in runtime_source
    assert "def build_submitted_run(" in runtime_submit_source
    assert normalize_source('raise ValueError("Ticker is required.")', language="python") in normalize_source(runtime_submit_source, language="python")
    assert normalize_source('raise ValueError("LLM provider is required.")', language="python") in normalize_source(runtime_submit_source, language="python")
    assert normalize_source('raise ValueError("Analysis date must use YYYY-MM-DD.")', language="python") in normalize_source(runtime_submit_source, language="python")
    assert normalize_source('raise ValueError("Quick-thinking model is required.")', language="python") in normalize_source(runtime_submit_source, language="python")
    assert normalize_source('if asset_type == "crypto":', language="python") in normalize_source(runtime_submit_source, language="python")
    assert normalize_source('request["backend_url"] = request.get("backend_url") or default_backend_url_fn(request["llm_provider"])', language="python") in normalize_source(runtime_submit_source, language="python")




def test_tradingagents_runtime_delegates_query_helpers_to_runtime_query_api_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_query_api_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_query_api.py"
    ).read_text(encoding="utf-8")
    runtime_read_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_read_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_read_service'
               for node in ast.walk(ast.parse(runtime_source)))
    assert "list_runtime_runs" in runtime_source
    assert "get_runtime_run_detail" in runtime_source
    assert "resolve_runtime_report_file" in runtime_source
    assert "lookup_runtime_reports" in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_query_api'
               for node in ast.walk(ast.parse(runtime_read_service_source)))
    assert "build_run_list_payloads" in runtime_read_service_source
    assert "build_run_detail_payload" in runtime_read_service_source
    assert "resolve_optional_run_value" in runtime_read_service_source
    assert "lookup_reports_for_runs" in runtime_read_service_source
    assert "runs.sort(key=lambda item: item.created_at, reverse=True)" not in runtime_source
    assert "raise KeyError(run_id)" not in runtime_source
    assert "def build_run_list_payloads(" in runtime_query_api_source
    assert "def build_run_detail_payload(" in runtime_query_api_source
    assert "def resolve_optional_run_value(" in runtime_query_api_source
    assert "def lookup_reports_for_runs(" in runtime_query_api_source
    assert normalize_source('sorted(runs, key=lambda item: item.created_at or "", reverse=True)', language="python") in normalize_source(runtime_query_api_source, language="python")
    assert "raise KeyError(run_id)" in runtime_query_api_source
    assert "build_report_lookup_results_fn(" in runtime_query_api_source




def test_tradingagents_runtime_delegates_read_surface_to_runtime_read_service_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_read_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_read_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_read_service'
               for node in ast.walk(ast.parse(runtime_source)))
    assert "get_runtime_meta" in runtime_source
    assert "list_runtime_runs" in runtime_source
    assert "get_runtime_run_detail" in runtime_source
    assert "resolve_runtime_report_file" in runtime_source
    assert "resolve_runtime_report_docx_file" in runtime_source
    assert "resolve_runtime_structured_report" in runtime_source
    assert "resolve_runtime_section_docx_file" in runtime_source
    assert "resolve_runtime_agent_docx_file" in runtime_source
    assert "lookup_runtime_reports" in runtime_source
    assert "def queue_length(" in runtime_read_service_source
    assert "def get_runtime_meta(" in runtime_read_service_source
    assert "def snapshot_runs_and_queue(" in runtime_read_service_source
    assert "def list_runtime_runs(" in runtime_read_service_source
    assert "def get_runtime_run_detail(" in runtime_read_service_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'resolve_runtime_structured_report'
               for node in ast.walk(ast.parse(runtime_read_service_source)))
    assert "def lookup_runtime_reports(" in runtime_read_service_source
    assert "with lock:" in runtime_read_service_source
    assert "build_run_list_payloads(" not in runtime_source
    assert "build_run_detail_payload(" not in runtime_source
    assert "resolve_optional_run_value(" not in runtime_source
    assert "lookup_reports_for_runs(" not in runtime_source




def test_tradingagents_runtime_delegates_report_update_helpers_to_runtime_report_updates_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_report_updates_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_report_updates.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_bindings'
               for node in ast.walk(ast.parse(runtime_source)))
    assert normalize_source('bind_runtime_manager_callbacks(self)', language="python") in normalize_source(runtime_source, language="python")
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_state_service'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "update_runtime_agent_status" in runtime_manager_bindings_source
    assert "update_runtime_individual_report" in runtime_manager_bindings_source
    assert "update_runtime_report_section" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_report_updates'
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "apply_runtime_agent_status" in runtime_state_service_source
    assert "apply_runtime_individual_report" in runtime_state_service_source
    assert "apply_runtime_report_section" in runtime_state_service_source
    assert "run.agent_reports[agent_key] = content" not in runtime_source
    assert "run.report_sections[section_name] = content" not in runtime_source
    assert "run.agent_status[agent] = status" not in runtime_source
    assert "def update_agent_status(" in runtime_report_updates_source
    assert "def update_report_section(" in runtime_report_updates_source
    assert "def update_individual_report(" in runtime_report_updates_source
    assert normalize_source('individual_to_grouped_section.get(agent_key)', language="python") in normalize_source(runtime_report_updates_source, language="python")
    assert "persist_run_snapshot(run)" in runtime_report_updates_source




def test_tradingagents_runtime_delegates_serialization_helpers_to_runtime_serialization_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_serialization_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_serialization.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_bindings'
               for node in ast.walk(ast.parse(runtime_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_state_service'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "serialize_runtime_run" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_serialization'
               and {('serialize_run_summary_payload', None), ('serialize_run_payload', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "serialize_run_payload(" in runtime_state_service_source
    assert "serialize_run_summary_payload(" in runtime_state_service_source
    assert "def serialize_runtime_run_summary(" in runtime_state_service_source
    assert "def _serialize_run(" not in runtime_source
    assert "def serialize_runtime_run(" in runtime_state_service_source
    assert "def build_report_sections_payload(" in runtime_serialization_source
    assert "def sanitize_request_payload(" in runtime_serialization_source
    assert "def serialize_run_payload(" in runtime_serialization_source
    assert 'payload["messages_tail"]' in runtime_serialization_source
    assert 'payload["tool_calls_tail"]' in runtime_serialization_source
    assert "provider_api_key" in runtime_serialization_source
    assert "current_report_html" in runtime_serialization_source
    assert "def serialize_run_summary_payload(" in runtime_serialization_source




def test_tradingagents_runtime_delegates_chunk_update_helpers_to_runtime_chunk_updates_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_chunk_updates_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_chunk_updates.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_bindings'
               for node in ast.walk(ast.parse(runtime_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_state_service'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "process_runtime_chunk" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_chunk_updates'
               and {('apply_chunk_state_updates', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "apply_chunk_state_updates(" in runtime_state_service_source
    assert "def _update_research_team_status(" not in runtime_source
    assert "def _update_analyst_statuses(" not in runtime_source
    assert "def apply_chunk_state_updates(" in runtime_chunk_updates_source
    assert "def update_analyst_statuses(" in runtime_chunk_updates_source
    assert "def update_research_team_status(" in runtime_chunk_updates_source
    assert "investment_debate_state" in runtime_chunk_updates_source
    assert "risk_debate_state" in runtime_chunk_updates_source




def test_tradingagents_runtime_delegates_event_helpers_to_runtime_events_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_events_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_events.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_bindings'
               for node in ast.walk(ast.parse(runtime_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_state_service'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "append_runtime_message" in runtime_manager_bindings_source
    assert "process_runtime_chunk" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_events'
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "append_message_event" in runtime_state_service_source
    assert "append_tool_call_event" in runtime_state_service_source
    assert "process_chunk_events" in runtime_state_service_source
    assert "def append_message_event(" in runtime_events_source
    assert "def append_tool_call_event(" in runtime_events_source
    assert "def process_chunk_events(" in runtime_events_source
    assert normalize_source('run.processed_message_ids.add(msg_id)', language="python") in normalize_source(runtime_events_source, language="python")
    assert "classify_message_type" in runtime_events_source




def test_tradingagents_runtime_delegates_config_helpers_to_runtime_config_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_config_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_config.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_config'
               for node in ast.walk(ast.parse(runtime_source)))
    assert "RESEARCH_DEPTH_OPTIONS" in runtime_source
    assert "OUTPUT_LANGUAGE_OPTIONS" in runtime_source
    assert "PROVIDER_OPTIONS" in runtime_source
    assert "PROVIDER_METADATA" in runtime_source
    assert "build_runtime_model_options" in runtime_source
    assert "default_backend_url" in runtime_source
    assert "fetch_openrouter_models" in runtime_source
    assert normalize_source('bind_runtime_manager_config_helpers(', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('build_runtime_model_options_fn=build_runtime_model_options', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('default_backend_url_fn=default_backend_url', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('fetch_openrouter_models_fn=fetch_openrouter_models', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('get_model_options_fn=get_model_options', language="python") in normalize_source(runtime_source, language="python")
    assert "persist_runtime_env_request" not in runtime_manager_bindings_source
    assert "set_runtime_env_value" not in runtime_manager_bindings_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_config_helpers'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert normalize_source('manager._default_backend_url = default_backend_url_fn', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._fetch_openrouter_models = partial(', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._get_model_options = partial(', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert "def default_backend_url(" in runtime_config_source
    assert "def build_runtime_model_options(" in runtime_config_source
    assert "def fetch_openrouter_models(" in runtime_config_source
    assert "def persist_runtime_env_request(" not in runtime_config_source
    assert "def set_runtime_env_value(" not in runtime_config_source
    assert 'PROVIDER_OPTIONS = [' in runtime_config_source
    assert 'RESEARCH_DEPTH_OPTIONS = [' in runtime_config_source
    assert "def _default_backend_url(" not in runtime_source
    assert "def _fetch_openrouter_models(" not in runtime_source
    assert "def _get_model_options(" not in runtime_source




def test_tradingagents_runtime_delegates_lifecycle_helpers_to_runtime_lifecycle_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_lifecycle_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_lifecycle.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_lifecycle import (" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_lifecycle'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "initialize_run_state" in runtime_manager_bindings_source
    assert "prepare_run_for_restart" in runtime_manager_bindings_source
    assert "def initialize_run_state(" in runtime_lifecycle_source
    assert "def prepare_run_for_restart(" in runtime_lifecycle_source
    assert normalize_source('run.request["clear_checkpoints"] = False', language="python") in normalize_source(runtime_lifecycle_source, language="python")
    assert normalize_source('run.processed_message_ids.clear()', language="python") in normalize_source(runtime_lifecycle_source, language="python")
    assert "REPORT_SECTION_TITLES" in runtime_lifecycle_source
    assert "AGENT_INDIVIDUAL_REPORT_MAP" in runtime_lifecycle_source




def test_tradingagents_runtime_delegates_worker_helpers_to_runtime_worker_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_worker_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_worker.py"
    ).read_text(encoding="utf-8")
    runtime_manager_threads_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_threads.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_worker import run_worker_cycle" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_worker'
               and {('run_worker_cycle', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_manager_threads_source)))
    assert "run_worker_cycle(" in runtime_manager_threads_source
    assert "def start_queued_run(" in runtime_worker_source
    assert "def fail_run(" in runtime_worker_source
    assert "def run_worker_cycle(" in runtime_worker_source
    assert 'run.status = "running"' in runtime_worker_source
    assert 'run.status = "failed"' in runtime_worker_source
    failure_message = ast.parse('f"실행 실패: {type(exc).__name__}: {exc}"', mode="eval").body
    assert any(isinstance(key, ast.Constant) and key.value == "content"
               and ast.dump(value) == ast.dump(failure_message)
               for node in ast.walk(ast.parse(runtime_worker_source)) if isinstance(node, ast.Dict)
               for key, value in zip(node.keys, node.values))




def test_tradingagents_runtime_delegates_storage_helpers_to_runtime_storage_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_storage_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_storage.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")
    runtime_state_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_state_service.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_storage import (" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_bindings'
               for node in ast.walk(ast.parse(runtime_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_storage'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "initialize_run_storage" in runtime_manager_bindings_source
    assert "persist_run_snapshot" in runtime_manager_bindings_source
    assert "results_dir_for" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_state_service'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "update_runtime_section_docx" in runtime_manager_bindings_source
    assert "update_runtime_agent_docx" in runtime_manager_bindings_source
    assert "ensure_runtime_section_docx_files" in runtime_manager_bindings_source
    assert "ensure_runtime_agent_docx_files" in runtime_manager_bindings_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_storage'
               for node in ast.walk(ast.parse(runtime_state_service_source)))
    assert "update_live_section_docx" in runtime_state_service_source
    assert "update_live_agent_docx" in runtime_state_service_source
    assert "ensure_section_docx_files" in runtime_state_service_source
    assert "ensure_agent_docx_files" in runtime_state_service_source
    assert "def initialize_run_storage(" in runtime_storage_source
    assert "def persist_run_snapshot(" in runtime_storage_source
    assert "def report_generated_at(" in runtime_storage_source
    assert "def results_dir_for(" in runtime_storage_source
    assert "def section_docx_output_path(" in runtime_storage_source
    assert "def agent_docx_output_path(" in runtime_storage_source
    assert "def update_live_section_docx(" in runtime_storage_source
    assert "def update_live_agent_docx(" in runtime_storage_source
    assert "def ensure_section_docx_files(" in runtime_storage_source
    assert "def ensure_agent_docx_files(" in runtime_storage_source
    assert "_build_single_section_docx" in runtime_storage_source
    assert "build_indexed_report_artifact_filename" in runtime_storage_source
    assert "report_generated_at" not in runtime_source
    assert "section_docx_output_path" not in runtime_source
    assert "agent_docx_output_path" not in runtime_source
    assert "_build_single_section_docx" not in runtime_source
    assert "build_indexed_report_artifact_filename" not in runtime_source




def test_tradingagents_runtime_delegates_manager_callback_binding_to_runtime_manager_bindings_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_bindings'
               for node in ast.walk(ast.parse(runtime_source)))
    assert normalize_source('bind_runtime_manager_private_helpers(', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('bind_runtime_manager_runtime_helpers(', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('bind_runtime_manager_callbacks(self)', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('bind_runtime_manager_config_helpers(', language="python") in normalize_source(runtime_source, language="python")
    assert "from functools import partial" not in runtime_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_private_helpers'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_runtime_helpers'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_callbacks'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_config_helpers'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "partial(" in runtime_manager_bindings_source
    assert "_initialize_manager_run_storage" in runtime_manager_bindings_source
    assert "_persist_manager_run_snapshot" in runtime_manager_bindings_source
    assert "append_runtime_message" in runtime_manager_bindings_source
    assert "update_runtime_agent_status" in runtime_manager_bindings_source
    assert "update_runtime_report_section" in runtime_manager_bindings_source
    assert "update_runtime_individual_report" in runtime_manager_bindings_source
    assert "process_runtime_chunk" in runtime_manager_bindings_source
    assert "serialize_runtime_run" in runtime_manager_bindings_source




def test_tradingagents_runtime_delegates_private_manager_helpers_to_runtime_manager_bindings_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert normalize_source('bind_runtime_manager_private_helpers(', language="python") in normalize_source(runtime_source, language="python")
    assert normalize_source('results_root=DEFAULT_CONFIG["results_dir"]', language="python") in normalize_source(runtime_source, language="python")
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_private_helpers'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert normalize_source('manager._results_dir_for = partial(results_dir_for, results_root=results_root)', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._manifest_for_run = build_run_manifest', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._structured_report_for_run = build_run_structured_report', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._saved_report_dir_for_run = resolve_run_saved_report_dir', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._initialize_run_state = initialize_run_state', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._prepare_run_for_restart = partial(', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._initialize_run_storage = partial(_initialize_manager_run_storage, manager)', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('manager._persist_run_snapshot = partial(_persist_manager_run_snapshot, manager)', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert "manager._set_env_value = partial(" not in runtime_manager_bindings_source
    assert "manager._persist_runtime_env = partial(" not in runtime_manager_bindings_source
    assert "def _results_dir_for(" not in runtime_source
    assert "def _manifest_for_run(" not in runtime_source
    assert "def _structured_report_for_run(" not in runtime_source
    assert "def _saved_report_dir_for_run(" not in runtime_source
    assert "def _initialize_run_storage(" not in runtime_source
    assert "def _persist_run_snapshot(" not in runtime_source
    assert "def _initialize_run_state(" not in runtime_source
    assert "def _prepare_run_for_restart(" not in runtime_source
    assert "def _persist_runtime_env(" not in runtime_source
    assert "def _set_env_value(" not in runtime_source




def test_tradingagents_runtime_delegates_runtime_cycle_helpers_to_runtime_manager_bindings_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert normalize_source('bind_runtime_manager_runtime_helpers(', language="python") in normalize_source(runtime_source, language="python")
    assert 'default_config=DEFAULT_CONFIG' in runtime_source
    assert "analysis_run_cls=AnalysisRun" in runtime_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'bind_runtime_manager_runtime_helpers'
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert normalize_source('manager._load_persisted_runs = partial(', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert "manager._execute_run = partial(" in runtime_manager_bindings_source
    assert "def _load_manager_persisted_runs(" in runtime_manager_bindings_source
    assert "def _execute_manager_run(" in runtime_manager_bindings_source
    assert normalize_source('rebuild_grouped_sections_fn=rebuild_grouped_sections', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert normalize_source('refresh_report_views_fn=refresh_report_views', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert "persist_runtime_env_fn=manager._persist_runtime_env" not in runtime_manager_bindings_source
    assert normalize_source('results_dir_for_fn=manager._results_dir_for', language="python") in normalize_source(runtime_manager_bindings_source, language="python")
    assert "def _load_persisted_runs(" not in runtime_source
    assert "def _execute_run(" not in runtime_source




def test_tradingagents_runtime_delegates_thread_glue_to_runtime_manager_threads_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_manager_threads_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_threads.py"
    ).read_text(encoding="utf-8")
    runtime_worker_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_worker.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_threads'
               for node in ast.walk(ast.parse(runtime_source)))
    assert "bootstrap_runtime_manager" in runtime_source
    assert "def _worker_loop(" in runtime_source
    assert "bootstrap_runtime_manager(self)" in runtime_source
    assert normalize_source('_run_worker_loop()', language="python") in normalize_source(runtime_source, language="python")
    assert "self._load_persisted_runs()" not in runtime_source
    assert "self._worker = start_runtime_manager_worker(self)" not in runtime_source
    assert "target=self._worker_loop" not in runtime_source
    assert "threading.Thread(" not in runtime_source
    assert "def bootstrap_runtime_manager(" in runtime_manager_threads_source
    assert "def start_runtime_manager_worker(" in runtime_manager_threads_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'run_runtime_manager_worker_loop'
               for node in ast.walk(ast.parse(runtime_manager_threads_source)))
    assert normalize_source('manager._load_persisted_runs()', language="python") in normalize_source(runtime_manager_threads_source, language="python")
    assert normalize_source('manager._worker = start_worker_fn(manager)', language="python") in normalize_source(runtime_manager_threads_source, language="python")
    assert normalize_source('thread_cls(target=manager._worker_loop, daemon=True)', language="python") in normalize_source(runtime_manager_threads_source, language="python")
    assert "worker.start()" in runtime_manager_threads_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_worker'
               and {('run_worker_cycle', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_manager_threads_source)))
    assert "run_worker_cycle(" in runtime_manager_threads_source
    assert "def run_worker_cycle(" in runtime_worker_source
    # 함수 참조 직접 할당은 인스턴스 속성이라 self 미바인딩 → TypeError로 워커 즉사하던 버그를
    # partial(manager 캡처)로 고침 — runtime_manager_bindings.py:156의 현행 바인딩으로 단언 이동
    assert normalize_source('manager._run_worker_loop = partial(run_runtime_manager_worker_loop, manager)', language="python") in normalize_source(runtime_manager_bindings_source, language="python")




def test_tradingagents_runtime_delegates_run_execution_orchestration_to_runtime_run_service_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_run_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_run_service.py"
    ).read_text(encoding="utf-8")
    runtime_manager_bindings_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_bindings.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_run_service import execute_runtime_run" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_run_service'
               and {('execute_runtime_run', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_manager_bindings_source)))
    assert "execute_runtime_run(" in runtime_manager_bindings_source
    assert "def execute_runtime_run(" in runtime_run_service_source
    assert "prepare_runtime_execution(" in runtime_run_service_source
    assert "configure_graph_market_context(" in runtime_run_service_source
    assert "execute_runtime_graph(" in runtime_run_service_source
    assert "persist_runtime_artifacts(" in runtime_run_service_source
    assert "finalize_completed_run(" in runtime_run_service_source
    assert "prepare_runtime_execution(" not in runtime_source
    assert "configure_graph_market_context(" not in runtime_source
    assert "execute_runtime_graph(" not in runtime_source
    assert "persist_runtime_artifacts(" not in runtime_source
    assert "finalize_completed_run(" not in runtime_source




def test_tradingagents_runtime_delegates_setup_helpers_to_runtime_setup_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_setup_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_setup.py"
    ).read_text(encoding="utf-8")
    runtime_run_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_run_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_setup'
               for node in ast.walk(ast.parse(runtime_run_service_source)))
    assert "prepare_runtime_execution" in runtime_run_service_source
    assert "ensure_runtime_results_dir" in runtime_run_service_source
    assert "def prepare_runtime_execution(" in runtime_setup_source
    assert "def ensure_runtime_results_dir(" in runtime_setup_source
    assert "StatsCallbackHandler" in runtime_setup_source
    assert "TradingAgentsGraph" in runtime_setup_source
    message_call = ast.parse("append_message_fn(run, \"시스템\", f\"선택한 티커: {request['ticker']}\")", mode="eval").body
    assert any(isinstance(node, ast.Call) and ast.dump(node) == ast.dump(message_call)
               for node in ast.walk(ast.parse(runtime_setup_source)))
    assert normalize_source('update_agent_status_fn(run, first_analyst, "in_progress")', language="python") in normalize_source(runtime_setup_source, language="python")
    assert normalize_source('(results_dir / "reports").mkdir(parents=True, exist_ok=True)', language="python") in normalize_source(runtime_setup_source, language="python")
    assert "prepare_runtime_execution(" not in runtime_source
    assert "ensure_runtime_results_dir(" not in runtime_source




def test_tradingagents_runtime_delegates_execution_helpers_to_runtime_execution_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_execution_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_execution.py"
    ).read_text(encoding="utf-8")
    runtime_run_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_run_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_execution'
               for node in ast.walk(ast.parse(runtime_run_service_source)))
    assert "summarize_context_bundle" in runtime_run_service_source
    assert "apply_context_bundle_meta" in runtime_run_service_source
    assert "build_context_bundle_messages" in runtime_run_service_source
    assert "apply_final_state_to_run" in runtime_run_service_source
    assert "finalize_completed_run" in runtime_run_service_source
    assert "def build_runtime_graph_config(" in runtime_execution_source
    assert "def summarize_context_bundle(" in runtime_execution_source
    assert "def apply_context_bundle_meta(" in runtime_execution_source
    assert "def build_context_bundle_messages(" in runtime_execution_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'build_final_individual_updates'
               for node in ast.walk(ast.parse(runtime_execution_source)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'build_final_state_summary_payload'
               for node in ast.walk(ast.parse(runtime_execution_source)))
    assert "def apply_final_state_to_run(" in runtime_execution_source
    assert "def build_docx_sections(" in runtime_execution_source
    assert "def finalize_completed_run(" in runtime_execution_source
    assert normalize_source('config["max_debate_rounds"] = request["research_depth"]', language="python") in normalize_source(runtime_execution_source, language="python")
    assert "context-service bundle 수신:" in runtime_execution_source
    assert "final_trade_decision" in runtime_execution_source
    assert 'run.status = "completed"' in runtime_execution_source
    assert "summarize_context_bundle(" not in runtime_source
    assert "apply_final_state_to_run(" not in runtime_source
    assert "finalize_completed_run(" not in runtime_source




def test_tradingagents_runtime_delegates_manager_api_helpers_to_runtime_manager_api_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_manager_api_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_manager_api.py"
    ).read_text(encoding="utf-8")
    runtime_control_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_control_service.py"
    ).read_text(encoding="utf-8")
    runtime_read_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_read_service.py"
    ).read_text(encoding="utf-8")

    assert "from .runtime_manager_api import (" not in runtime_source
    assert "build_manager_meta" not in runtime_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_api'
               and {('clear_saved_reports_state', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_control_service_source)))
    assert "clear_saved_reports_state" in runtime_control_service_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_manager_api'
               for node in ast.walk(ast.parse(runtime_read_service_source)))
    assert "build_manager_meta" in runtime_read_service_source
    assert "resolve_structured_report_payload" in runtime_read_service_source
    assert "build_report_lookup_results" in runtime_read_service_source
    assert "def build_manager_meta(" in runtime_manager_api_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'resolve_structured_report_payload'
               for node in ast.walk(ast.parse(runtime_manager_api_source)))
    assert "def build_report_lookup_results(" in runtime_manager_api_source
    assert "def clear_saved_reports_state(" in runtime_manager_api_source
    assert 'provider == "ollama"' in runtime_manager_api_source
    assert normalize_source('raise RuntimeError("Cannot clear saved reports while a run is queued or running.")', language="python") in normalize_source(runtime_manager_api_source, language="python")
    assert normalize_source('def get_meta(self) -> Dict[str, Any]:', language="python") in normalize_source(runtime_source, language="python")
    assert "def lookup_reports(" in runtime_source
    assert normalize_source('def clear_saved_reports(self) -> Dict[str, int]:', language="python") in normalize_source(runtime_source, language="python")
    assert "clear_saved_reports_state" not in runtime_source
    assert "build_manager_meta" not in runtime_source
    assert "resolve_structured_report_payload" not in runtime_source
    assert "build_report_lookup_results" not in runtime_source




def test_tradingagents_runtime_delegates_artifact_helpers_to_runtime_artifacts_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_artifacts_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_artifacts.py"
    ).read_text(encoding="utf-8")
    runtime_run_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_run_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_artifacts'
               and {('persist_runtime_artifacts', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(runtime_run_service_source)))
    assert "persist_runtime_artifacts(" in runtime_run_service_source
    assert "def persist_runtime_artifacts(" in runtime_artifacts_source
    assert "save_report_to_disk" in runtime_artifacts_source
    assert "build_report_docx_bundle" in runtime_artifacts_source
    assert "build_report_manifest" in runtime_artifacts_source
    assert "build_structured_report" in runtime_artifacts_source
    assert "write_report_manifest" in runtime_artifacts_source
    assert "write_structured_report" in runtime_artifacts_source
    assert "write_canonical_structured_report" in runtime_artifacts_source
    assert "final_state_summary.json" in runtime_artifacts_source
    assert "persist_runtime_artifacts(" not in runtime_source




def test_tradingagents_runtime_delegates_graph_run_helpers_to_runtime_graph_run_module():
    runtime_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    ).read_text(encoding="utf-8")
    runtime_graph_run_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_graph_run.py"
    ).read_text(encoding="utf-8")
    runtime_run_service_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime_run_service.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'runtime_graph_run'
               for node in ast.walk(ast.parse(runtime_run_service_source)))
    assert "configure_graph_market_context" in runtime_run_service_source
    assert "execute_runtime_graph" in runtime_run_service_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'configure_graph_market_context'
               for node in ast.walk(ast.parse(runtime_graph_run_source)))
    assert "def execute_runtime_graph(" in runtime_graph_run_source
    assert normalize_source('graph._resolve_pending_entries(request["ticker"])', language="python") in normalize_source(runtime_graph_run_source, language="python")
    assert 'run.checkpoint_note = note' in runtime_graph_run_source
    assert normalize_source('args.setdefault("config", {}).setdefault("configurable", {})["thread_id"] = tid', language="python") in normalize_source(runtime_graph_run_source, language="python")
    assert "graph.memory_log.store_decision(" in runtime_graph_run_source
    assert normalize_source('graph.graph = graph.workflow.compile()', language="python") in normalize_source(runtime_graph_run_source, language="python")
    assert "configure_graph_market_context(" not in runtime_source
    assert "execute_runtime_graph(" not in runtime_source
