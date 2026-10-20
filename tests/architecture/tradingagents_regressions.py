from __future__ import annotations

from pathlib import Path
import tomllib

import yaml

import ast

ROOT = Path(__file__).resolve().parents[2]


def test_tradingagents_production_ruff_scope_is_pinned_without_broad_ignores():
    pyproject = tomllib.loads(
        (ROOT / "apps/tradingagents/pyproject.toml").read_text(encoding="utf-8")
    )
    dev_dependencies = pyproject["project"]["optional-dependencies"]["dev"]
    ruff = pyproject["tool"]["ruff"]
    lint = ruff["lint"]

    assert "ruff>=0.16,<0.17" in dev_dependencies
    assert lint["select"] == ["F", "B"]
    assert "ignore" not in lint and "per-file-ignores" not in lint
    assert set(ruff["extend-exclude"]) == {"cli", "samples", "tests"}


def test_tradingagents_korea_sources_regressions_are_split_by_source_family():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_korea_sources.py").exists()
    assert not (tests_dir / "test_korea_sources_naver.py").exists()
    assert not (tests_dir / "test_korea_sources_wrapper.py").exists()
    assert (tests_dir / "test_korea_sources_wrapper_fetch_text.py").is_file()
    assert (tests_dir / "test_korea_sources_wrapper_fetch_json.py").is_file()
    assert (tests_dir / "test_korea_sources_wrapper_fetch_fmkorea_board_html_adapter.py").is_file()
    assert (tests_dir / "test_korea_sources_wrapper_fetch_fmkorea_board_html_retry.py").is_file()
    assert not (tests_dir / "test_korea_sources_naver_discussion.py").exists()
    assert not (tests_dir / "korea_sources_naver_discussion_test_support.py").exists()
    assert (tests_dir / "korea_sources_naver_discussion_response_support.py").is_file()
    assert (tests_dir / "korea_sources_naver_discussion_api_support.py").is_file()
    assert (tests_dir / "korea_sources_naver_discussion_legacy_support.py").is_file()
    assert not (tests_dir / "test_korea_sources_naver_discussion_api.py").exists()
    assert not (tests_dir / "test_korea_sources_naver_discussion_legacy_fallback.py").exists()
    assert (tests_dir / "test_korea_sources_naver_discussion_api_request.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_discussion_api_parser.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_discussion_legacy_list.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_discussion_legacy_detail.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_discussion_legacy_detail_request.py").is_file()
    assert not (tests_dir / "test_korea_sources_naver_company_news.py").exists()
    assert (tests_dir / "korea_sources_naver_company_news_test_support.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_company_news_headlines.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_company_news_body.py").is_file()
    assert (tests_dir / "test_korea_sources_naver_company_news_request.py").is_file()
    assert not (tests_dir / "test_korea_sources_thinkpool.py").exists()
    assert not (tests_dir / "test_korea_sources_thinkpool_snapshot.py").exists()
    assert (tests_dir / "korea_sources_thinkpool_snapshot_test_support.py").is_file()
    assert (tests_dir / "test_korea_sources_thinkpool_issue_news_snapshot.py").is_file()
    assert (tests_dir / "test_korea_sources_thinkpool_module_snapshot.py").is_file()
    assert not (tests_dir / "test_korea_sources_thinkpool_discussion.py").exists()
    assert (tests_dir / "korea_sources_thinkpool_discussion_test_support.py").is_file()
    assert (tests_dir / "test_korea_sources_thinkpool_discussion_list.py").is_file()
    assert (tests_dir / "test_korea_sources_thinkpool_discussion_detail.py").is_file()
    assert not (tests_dir / "test_korea_sources_policy.py").exists()
    assert (tests_dir / "korea_sources_policy_test_support.py").is_file()
    assert (tests_dir / "test_korea_sources_policy_join_order.py").is_file()
    assert (tests_dir / "test_korea_sources_policy_ecos_limit.py").is_file()
    assert not (tests_dir / "test_korea_sources_community.py").exists()
    assert not (tests_dir / "test_korea_sources_community_fmkorea_fallback.py").exists()
    assert (tests_dir / "korea_sources_community_fmkorea_test_support.py").is_file()
    assert (tests_dir / "test_korea_sources_community_fmkorea_security_block.py").is_file()
    assert (tests_dir / "test_korea_sources_community_fmkorea_fallback_content.py").is_file()
    assert (tests_dir / "test_korea_sources_community_fmkorea_retry.py").is_file()
    assert not (tests_dir / "test_korea_sources_community_toss_export.py").exists()
    assert (tests_dir / "korea_sources_community_toss_test_support.py").is_file()
    assert (tests_dir / "test_korea_sources_community_toss_env_source.py").is_file()
    assert (tests_dir / "test_korea_sources_community_toss_rendered_content.py").is_file()




def test_tradingagents_runtime_regressions_are_split_by_runtime_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_web_runtime_controls.py").exists()
    assert not (tests_dir / "test_web_runtime_execution_helpers.py").exists()
    assert not (tests_dir / "test_web_runtime_execution_pipeline.py").exists()
    assert not (tests_dir / "test_web_runtime_execution_state_updates.py").exists()
    assert not (tests_dir / "test_web_runtime_execution_setup.py").exists()
    assert not (tests_dir / "test_web_runtime_manager_services.py").exists()
    assert not (tests_dir / "test_web_runtime_manager_queries.py").exists()
    assert not (tests_dir / "test_web_runtime_restore_and_worker.py").exists()
    assert not (tests_dir / "test_web_runtime_bindings_threads.py").exists()
    assert not (tests_dir / "test_web_runtime_manager_control.py").exists()
    assert not (tests_dir / "test_web_runtime_manager_threads.py").exists()
    assert (tests_dir / "test_web_runtime_manager_worker_start.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_bootstrap.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_worker_loop.py").is_file()
    assert not (tests_dir / "test_web_runtime_manager_reports.py").exists()
    assert not (tests_dir / "test_web_runtime_clear_saved_reports.py").exists()
    assert (tests_dir / "test_web_runtime_clear_saved_reports_cleanup.py").is_file()
    assert (tests_dir / "test_web_runtime_clear_saved_reports_active_guard.py").is_file()
    assert (tests_dir / "test_web_runtime_report_docx_listing.py").is_file()
    assert not (tests_dir / "test_web_runtime_report_accessors.py").exists()
    assert not (tests_dir / "runtime_report_accessors_test_support.py").exists()
    assert (tests_dir / "runtime_results_root_manager_support.py").is_file()
    assert (tests_dir / "runtime_report_accessors_manager_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_artifact_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_dir_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_request_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_run_payload_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_run_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_registration_support.py").is_file()
    assert (tests_dir / "runtime_report_saved_report_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_report_saved_paths.py").is_file()
    assert (tests_dir / "test_web_runtime_report_docx_handles.py").is_file()
    assert not (tests_dir / "test_web_runtime_query_api.py").exists()
    assert not (tests_dir / "test_web_runtime_query_payloads.py").exists()
    assert not (tests_dir / "test_web_runtime_query_run_payloads.py").exists()
    assert not (tests_dir / "runtime_query_payload_test_support.py").exists()
    assert not (tests_dir / "runtime_query_runs_support.py").exists()
    assert (tests_dir / "runtime_query_old_run_support.py").is_file()
    assert (tests_dir / "runtime_query_new_run_support.py").is_file()
    assert (tests_dir / "runtime_query_serialize_calls_support.py").is_file()
    assert (tests_dir / "runtime_query_serialize_fn_support.py").is_file()
    assert (tests_dir / "runtime_query_serialize_support.py").is_file()
    assert (tests_dir / "test_web_runtime_query_list_payloads.py").is_file()
    assert (tests_dir / "test_web_runtime_query_detail_payload.py").is_file()
    assert (tests_dir / "test_web_runtime_query_optional_value.py").is_file()
    assert (tests_dir / "test_web_runtime_query_report_lookup.py").is_file()
    assert not (tests_dir / "test_web_runtime_read_service_runs.py").exists()
    assert (tests_dir / "test_web_runtime_read_service_snapshots.py").is_file()
    assert (tests_dir / "test_web_runtime_read_service_artifacts.py").is_file()
    assert (tests_dir / "test_web_runtime_read_service_report_lookup.py").is_file()
    assert not (tests_dir / "test_web_runtime_read_service_meta.py").exists()
    assert not (tests_dir / "runtime_read_service_meta_test_support.py").exists()
    assert (tests_dir / "runtime_read_service_meta_env_support.py").is_file()
    assert (tests_dir / "runtime_read_service_meta_queue_support.py").is_file()
    assert (tests_dir / "runtime_read_service_meta_state_support.py").is_file()
    assert not (tests_dir / "runtime_read_service_meta_build_support.py").exists()
    assert (tests_dir / "runtime_read_service_meta_provider_inputs_support.py").is_file()
    assert (tests_dir / "runtime_read_service_meta_ui_inputs_support.py").is_file()
    assert (tests_dir / "runtime_read_service_meta_inputs_support.py").is_file()
    assert (tests_dir / "runtime_read_service_meta_payload_support.py").is_file()
    assert (tests_dir / "test_web_runtime_read_service_meta_providers.py").is_file()
    assert (tests_dir / "test_web_runtime_read_service_meta_queue.py").is_file()
    assert not (tests_dir / "test_web_runtime_submit_defaults.py").exists()
    assert (tests_dir / "test_web_runtime_submit_backend_defaults.py").is_file()
    assert (tests_dir / "test_web_runtime_submit_request_defaults.py").is_file()
    assert not (tests_dir / "test_web_runtime_control_service_actions.py").exists()
    assert (tests_dir / "test_web_runtime_control_submit_queue.py").is_file()
    assert not (tests_dir / "test_web_runtime_control_cleanup.py").exists()
    assert (tests_dir / "test_web_runtime_control_checkpoints.py").is_file()
    assert (tests_dir / "test_web_runtime_control_saved_reports.py").is_file()
    assert (tests_dir / "test_web_runtime_execution_state_seed.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_config_prepare.py").exists()
    assert (tests_dir / "test_web_runtime_execution_graph_config.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_prepare_execution.py").exists()
    assert not (tests_dir / "runtime_prepare_execution_test_support.py").exists()
    assert (tests_dir / "runtime_prepare_execution_run_support.py").is_file()
    assert (tests_dir / "runtime_prepare_execution_request_support.py").is_file()
    assert (tests_dir / "runtime_prepare_execution_state_support.py").is_file()
    assert (tests_dir / "runtime_prepare_execution_stats_support.py").is_file()
    assert (tests_dir / "runtime_prepare_execution_tracker_support.py").is_file()
    assert (tests_dir / "runtime_prepare_execution_graph_class_support.py").is_file()
    assert (tests_dir / "runtime_prepare_execution_graph_support.py").is_file()
    assert not (tests_dir / "test_web_runtime_prepare_execution.py").exists()
    assert (tests_dir / "test_web_runtime_prepare_execution_wiring.py").is_file()
    assert (tests_dir / "test_web_runtime_prepare_execution_messages.py").is_file()
    assert (tests_dir / "test_web_runtime_results_dir.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_manager_api.py").exists()
    assert (tests_dir / "test_web_runtime_execution_context_bundle.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_final_summary.py").exists()
    assert (tests_dir / "test_web_runtime_execution_individual_updates.py").is_file()
    assert (tests_dir / "test_web_runtime_execution_summary_payload.py").is_file()
    assert not (tests_dir / "test_web_runtime_manager_lookup_state.py").exists()
    assert not (tests_dir / "test_web_runtime_report_lookup_results.py").exists()
    assert not (tests_dir / "runtime_report_lookup_test_support.py").exists()
    assert not (tests_dir / "runtime_report_lookup_runs_support.py").exists()
    assert (tests_dir / "runtime_report_lookup_artifact_support.py").is_file()
    assert (tests_dir / "runtime_report_lookup_completed_run_support.py").is_file()
    assert (tests_dir / "runtime_report_lookup_running_run_support.py").is_file()
    assert (tests_dir / "runtime_report_lookup_run_fixture_support.py").is_file()
    assert (tests_dir / "runtime_report_lookup_manifest_support.py").is_file()
    assert (tests_dir / "runtime_report_lookup_structured_payload_support.py").is_file()
    assert (tests_dir / "runtime_report_lookup_build_support.py").is_file()
    assert (tests_dir / "test_web_runtime_report_lookup_artifacts.py").is_file()
    assert (tests_dir / "test_web_runtime_report_lookup_manifest.py").is_file()
    assert (tests_dir / "test_web_runtime_clear_saved_reports_state.py").is_file()
    assert not (tests_dir / "test_web_runtime_manager_meta_payload.py").exists()
    assert not (tests_dir / "test_web_runtime_manager_meta_env.py").exists()
    assert (tests_dir / "test_web_runtime_manager_provider_meta.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_service_meta.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_structured_report_payload.py").is_file()
    assert not (tests_dir / "test_web_runtime_manager_bindings.py").exists()
    assert (tests_dir / "test_web_runtime_manager_callback_bindings.py").is_file()
    assert not (tests_dir / "test_web_runtime_manager_config_bindings.py").exists()
    assert (tests_dir / "test_web_runtime_manager_config_helper_bindings.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_persist_env.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_private_bindings.py").is_file()
    assert (tests_dir / "test_web_runtime_manager_runtime_bindings.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_graph_run.py").exists()
    assert not (tests_dir / "runtime_graph_run_test_support.py").exists()
    assert (tests_dir / "runtime_graph_run_seed_support.py").is_file()
    assert not (tests_dir / "runtime_graph_run_fake_support.py").exists()
    assert not (tests_dir / "runtime_graph_run_graph_support.py").exists()
    assert (tests_dir / "runtime_graph_run_stream_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_propagator_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_workflow_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_memory_log_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_graph_state_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_memory_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_checkpointer_support.py").is_file()
    assert (tests_dir / "runtime_graph_run_stats_support.py").is_file()
    assert not (tests_dir / "runtime_graph_run_runtime_support.py").exists()
    assert (tests_dir / "test_web_runtime_execution_graph_market_context.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_graph_execution.py").exists()
    assert not (tests_dir / "runtime_graph_execution_test_support.py").exists()
    assert (tests_dir / "runtime_graph_execution_state_support.py").is_file()
    assert not (tests_dir / "runtime_graph_execution_run_support.py").exists()
    assert not (tests_dir / "runtime_graph_execution_context_support.py").exists()
    assert (tests_dir / "runtime_graph_execution_bundle_support.py").is_file()
    assert (tests_dir / "runtime_graph_execution_callback_support.py").is_file()
    assert (tests_dir / "runtime_graph_execution_config_support.py").is_file()
    assert (tests_dir / "runtime_graph_execution_result_support.py").is_file()
    assert (tests_dir / "runtime_graph_execution_execute_support.py").is_file()
    assert (tests_dir / "test_web_runtime_graph_checkpoint_context.py").is_file()
    assert (tests_dir / "test_web_runtime_graph_stream_persistence.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_run_service.py").exists()
    assert not (tests_dir / "runtime_run_service_test_support.py").exists()
    assert (tests_dir / "runtime_data_cache_manager_support.py").is_file()
    assert (tests_dir / "runtime_run_manager_bootstrap_support.py").is_file()
    assert (tests_dir / "runtime_run_manager_request_support.py").is_file()
    assert (tests_dir / "runtime_run_manager_state_support.py").is_file()
    assert (tests_dir / "runtime_run_manager_storage_support.py").is_file()
    assert (tests_dir / "runtime_run_manager_test_support.py").is_file()
    assert not (tests_dir / "runtime_run_service_fake_support.py").exists()
    assert (tests_dir / "runtime_run_service_graph_class_support.py").is_file()
    assert (tests_dir / "runtime_run_service_tracker_support.py").is_file()
    assert (tests_dir / "runtime_run_service_graph_support.py").is_file()
    assert not (tests_dir / "runtime_run_service_patch_support.py").exists()
    assert not (tests_dir / "runtime_run_service_execution_patch_support.py").exists()
    assert not (tests_dir / "runtime_run_service_prepare_patch_support.py").exists()
    assert (tests_dir / "runtime_run_service_prepare_runtime_patch_support.py").is_file()
    assert (tests_dir / "runtime_run_service_results_context_patch_support.py").is_file()
    assert (tests_dir / "runtime_run_service_graph_execution_patch_support.py").is_file()
    assert (tests_dir / "runtime_run_service_artifact_persist_support.py").is_file()
    assert (tests_dir / "runtime_run_service_checkpoint_clear_support.py").is_file()
    assert (tests_dir / "runtime_run_service_artifact_patch_support.py").is_file()
    assert (tests_dir / "test_web_runtime_execution_run_preflight.py").is_file()
    assert (tests_dir / "test_web_runtime_execution_run_completion.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_finalization.py").exists()
    assert not (tests_dir / "runtime_finalization_test_support.py").exists()
    assert (tests_dir / "runtime_finalization_run_support.py").is_file()
    assert (tests_dir / "runtime_finalization_payload_support.py").is_file()
    assert (tests_dir / "runtime_finalization_state_support.py").is_file()
    assert (tests_dir / "runtime_finalization_apply_support.py").is_file()
    assert (tests_dir / "runtime_finalization_complete_support.py").is_file()
    assert (tests_dir / "runtime_finalization_completion_support.py").is_file()
    assert (tests_dir / "test_web_runtime_apply_final_state.py").is_file()
    assert not (tests_dir / "test_web_runtime_finalize_completed_run.py").exists()
    assert (tests_dir / "test_web_runtime_finalize_completed_status.py").is_file()
    assert (tests_dir / "test_web_runtime_finalize_completed_messages.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_artifacts.py").exists()
    assert not (tests_dir / "test_web_runtime_execution_persist_artifacts.py").exists()
    assert not (tests_dir / "runtime_artifact_test_support.py").exists()
    assert (tests_dir / "runtime_artifact_run_support.py").is_file()
    assert (tests_dir / "runtime_artifact_final_state_support.py").is_file()
    assert (tests_dir / "runtime_artifact_metadata_support.py").is_file()
    assert (tests_dir / "runtime_artifact_payload_support.py").is_file()
    assert not (tests_dir / "runtime_artifact_bundle_support.py").exists()
    assert (tests_dir / "runtime_artifact_prepared_run_support.py").is_file()
    assert (tests_dir / "runtime_artifact_persist_support.py").is_file()
    assert (tests_dir / "test_web_runtime_saved_report_bundle.py").is_file()
    assert (tests_dir / "test_web_runtime_final_state_summary_artifact.py").is_file()
    assert (tests_dir / "test_web_runtime_execution_storage_snapshot.py").is_file()
    assert not (tests_dir / "test_web_runtime_execution_report_updates.py").exists()
    assert not (tests_dir / "runtime_report_updates_test_support.py").exists()
    assert (tests_dir / "runtime_report_updates_manager_support.py").is_file()
    assert (tests_dir / "runtime_report_updates_section_support.py").is_file()
    assert (tests_dir / "runtime_report_updates_individual_support.py").is_file()
    assert (tests_dir / "runtime_report_updates_content_support.py").is_file()
    assert (tests_dir / "runtime_report_updates_status_support.py").is_file()
    assert (tests_dir / "runtime_report_updates_apply_support.py").is_file()
    assert (tests_dir / "test_web_runtime_live_docx_materialization.py").is_file()
    assert not (tests_dir / "test_web_runtime_report_update_persistence.py").exists()
    assert (tests_dir / "test_web_runtime_report_update_state.py").is_file()
    assert (tests_dir / "test_web_runtime_report_update_snapshot.py").is_file()
    assert not (tests_dir / "test_web_runtime_restart_state.py").exists()
    assert not (tests_dir / "test_web_runtime_restart_reset.py").exists()
    assert not (tests_dir / "runtime_restart_test_support.py").exists()
    assert (tests_dir / "runtime_results_root_manager_support.py").is_file()
    assert (tests_dir / "runtime_restart_manager_support.py").is_file()
    assert (tests_dir / "runtime_restart_request_support.py").is_file()
    assert (tests_dir / "runtime_restart_run_payload_support.py").is_file()
    assert (tests_dir / "runtime_restart_run_support.py").is_file()
    assert (tests_dir / "runtime_restart_output_state_support.py").is_file()
    assert (tests_dir / "runtime_restart_state_support.py").is_file()
    assert (tests_dir / "test_web_runtime_restart_runtime_state.py").is_file()
    assert (tests_dir / "test_web_runtime_restart_message_tail.py").is_file()
    assert not (tests_dir / "test_web_runtime_run_serialization.py").exists()
    assert not (tests_dir / "runtime_run_serialization_test_support.py").exists()
    assert (tests_dir / "runtime_run_serialization_manager_support.py").is_file()
    assert (tests_dir / "runtime_run_serialization_messages_support.py").is_file()
    assert (tests_dir / "runtime_run_serialization_tool_calls_support.py").is_file()
    assert (tests_dir / "runtime_run_serialization_logs_support.py").is_file()
    assert (tests_dir / "runtime_run_serialization_run_support.py").is_file()
    assert (tests_dir / "runtime_run_serialization_registration_support.py").is_file()
    assert (tests_dir / "runtime_run_serialization_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_run_list_serialization.py").is_file()
    assert (tests_dir / "test_web_runtime_run_detail_serialization.py").is_file()
    assert not (tests_dir / "test_web_runtime_restore_reports.py").exists()
    assert not (tests_dir / "runtime_restore_reports_test_support.py").exists()
    assert (tests_dir / "runtime_results_root_manager_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_manager_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_dir_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_markdown_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_artifact_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_request_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_run_payload_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_run_support.py").is_file()
    assert (tests_dir / "runtime_restore_reports_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_restore_manifest.py").is_file()
    assert (tests_dir / "test_web_runtime_restore_structured_payload.py").is_file()
    assert not (tests_dir / "test_web_runtime_persisted_restore.py").exists()
    assert not (tests_dir / "test_web_runtime_restore_requeue.py").exists()
    assert not (tests_dir / "runtime_restore_requeue_test_support.py").exists()
    assert (tests_dir / "runtime_restore_requeue_manager_support.py").is_file()
    assert (tests_dir / "runtime_restore_requeue_dir_support.py").is_file()
    assert (tests_dir / "runtime_restore_requeue_payload_support.py").is_file()
    assert (tests_dir / "runtime_restore_requeue_state_support.py").is_file()
    assert (tests_dir / "runtime_restore_requeue_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_restore_requeue_status.py").is_file()
    assert (tests_dir / "test_web_runtime_restore_requeue_cleared_state.py").is_file()
    assert not (tests_dir / "test_web_runtime_restore_legacy_summary.py").exists()
    assert not (tests_dir / "runtime_restore_legacy_summary_test_support.py").exists()
    assert (tests_dir / "runtime_restore_legacy_manager_support.py").is_file()
    assert (tests_dir / "runtime_restore_legacy_artifact_support.py").is_file()
    assert (tests_dir / "runtime_restore_legacy_payload_support.py").is_file()
    assert (tests_dir / "runtime_restore_legacy_summary_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_restore_legacy_summary_paths.py").is_file()
    assert (tests_dir / "test_web_runtime_restore_legacy_summary_sections.py").is_file()
    assert not (tests_dir / "test_web_runtime_chunk_worker.py").exists()
    assert not (tests_dir / "test_web_runtime_chunk_report_updates.py").exists()
    assert not (tests_dir / "runtime_chunk_updates_test_support.py").exists()
    assert (tests_dir / "runtime_chunk_updates_manager_support.py").is_file()
    assert (tests_dir / "runtime_chunk_updates_tracker_support.py").is_file()
    assert (tests_dir / "runtime_chunk_updates_chunk_support.py").is_file()
    assert (tests_dir / "runtime_chunk_updates_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_chunk_state_updates.py").is_file()
    assert (tests_dir / "test_web_runtime_chunk_section_markdown.py").is_file()
    assert not (tests_dir / "test_web_runtime_chunk_events.py").exists()
    assert not (tests_dir / "runtime_chunk_events_test_support.py").exists()
    assert (tests_dir / "runtime_chunk_events_manager_support.py").is_file()
    assert (tests_dir / "runtime_chunk_events_tracker_support.py").is_file()
    assert (tests_dir / "runtime_chunk_events_message_class_support.py").is_file()
    assert (tests_dir / "runtime_chunk_events_message_payload_support.py").is_file()
    assert (tests_dir / "runtime_chunk_events_message_support.py").is_file()
    assert (tests_dir / "runtime_chunk_events_fixture_support.py").is_file()
    assert (tests_dir / "test_web_runtime_chunk_message_dedupe.py").is_file()
    assert (tests_dir / "test_web_runtime_chunk_tool_call_log.py").is_file()
    assert not (tests_dir / "test_web_runtime_worker_cycle.py").exists()
    assert not (tests_dir / "runtime_worker_cycle_test_support.py").exists()
    assert (tests_dir / "runtime_worker_cycle_queue_support.py").is_file()
    assert (tests_dir / "runtime_worker_cycle_snapshot_support.py").is_file()
    assert (tests_dir / "test_web_runtime_worker_cycle_running.py").is_file()
    assert (tests_dir / "test_web_runtime_worker_cycle_failure.py").is_file()




def test_tradingagents_memory_log_regressions_are_split_by_behavior_slice():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_memory_log.py").exists()
    assert not (tests_dir / "test_memory_log_core.py").exists()
    assert not (tests_dir / "test_memory_log_deferred_reflection.py").exists()
    assert not (tests_dir / "test_memory_log_store_and_parse.py").exists()
    assert not (tests_dir / "memory_log_test_support.py").exists()
    assert (tests_dir / "memory_log_storage_support.py").is_file()
    assert (tests_dir / "memory_log_completed_entry_support.py").is_file()
    assert (tests_dir / "memory_log_returns_fixture_support.py").is_file()
    assert not (tests_dir / "memory_log_pm_support.py").exists()
    assert (tests_dir / "memory_log_pm_state_support.py").is_file()
    assert (tests_dir / "memory_log_pm_llm_support.py").is_file()
    assert not (tests_dir / "test_memory_log_store_writes.py").exists()
    assert not (tests_dir / "test_memory_log_store_persistence.py").exists()
    assert (tests_dir / "test_memory_log_store_creates_file.py").is_file()
    assert (tests_dir / "test_memory_log_store_append_order.py").is_file()
    assert (tests_dir / "test_memory_log_store_idempotent.py").is_file()
    assert not (tests_dir / "test_memory_log_batch_outcomes.py").exists()
    assert (tests_dir / "test_memory_log_batch_update_resolution.py").is_file()
    assert (tests_dir / "test_memory_log_pending_tag_format.py").is_file()
    assert not (tests_dir / "test_memory_log_rating_parse.py").exists()
    assert (tests_dir / "test_memory_log_rating_basics.py").is_file()
    assert (tests_dir / "test_memory_log_rating_markdown_priority.py").is_file()
    assert not (tests_dir / "test_memory_log_load_entries.py").exists()
    assert not (tests_dir / "test_memory_log_load_entries_basics.py").exists()
    assert (tests_dir / "test_memory_log_load_entries_empty.py").is_file()
    assert (tests_dir / "test_memory_log_load_entries_single.py").is_file()
    assert (tests_dir / "test_memory_log_load_entries_multiple.py").is_file()
    assert not (tests_dir / "test_memory_log_load_entries_content.py").exists()
    assert (tests_dir / "test_memory_log_load_entries_markdown_separator.py").is_file()
    assert (tests_dir / "test_memory_log_load_entries_decision_content.py").is_file()
    assert not (tests_dir / "test_memory_log_past_context.py").exists()
    assert not (tests_dir / "test_memory_log_past_context_basics.py").exists()
    assert not (tests_dir / "test_memory_log_pending_entries.py").exists()
    assert (tests_dir / "test_memory_log_pending_only.py").is_file()
    assert (tests_dir / "test_memory_log_no_log_noop.py").is_file()
    assert not (tests_dir / "test_memory_log_past_context_empty.py").exists()
    assert (tests_dir / "test_memory_log_empty_context.py").is_file()
    assert (tests_dir / "test_memory_log_pending_context_excluded.py").is_file()
    assert not (tests_dir / "test_memory_log_past_context_sections.py").exists()
    assert (tests_dir / "test_memory_log_same_context_sections.py").is_file()
    assert (tests_dir / "test_memory_log_cross_context_sections.py").is_file()
    assert not (tests_dir / "test_memory_log_past_context_limits.py").exists()
    assert (tests_dir / "test_memory_log_same_context_limit.py").is_file()
    assert (tests_dir / "test_memory_log_cross_context_limit.py").is_file()
    assert not (tests_dir / "test_memory_log_rotation.py").exists()
    assert not (tests_dir / "test_memory_log_rotation_noop.py").exists()
    assert (tests_dir / "test_memory_log_rotation_disabled_default.py").is_file()
    assert (tests_dir / "test_memory_log_rotation_under_cap.py").is_file()
    assert not (tests_dir / "test_memory_log_rotation_pruning.py").exists()
    assert (tests_dir / "test_memory_log_rotation_prunes_oldest.py").is_file()
    assert (tests_dir / "test_memory_log_rotation_preserves_pending.py").is_file()
    assert not (tests_dir / "test_memory_log_outcome_updates.py").exists()
    assert not (tests_dir / "test_memory_log_outcome_formatting.py").exists()
    assert (tests_dir / "test_memory_log_outcome_tag_replacement.py").is_file()
    assert (tests_dir / "test_memory_log_outcome_entry_fields.py").is_file()
    assert (tests_dir / "test_memory_log_outcome_roundtrip.py").is_file()
    assert not (tests_dir / "test_memory_log_outcome_integrity.py").exists()
    assert (tests_dir / "test_memory_log_outcome_preserves_other_entries.py").is_file()
    assert (tests_dir / "test_memory_log_outcome_atomic_write.py").is_file()
    assert (tests_dir / "test_memory_log_outcome_no_log_path.py").is_file()
    assert not (tests_dir / "test_memory_log_reflector.py").exists()
    assert not (tests_dir / "test_memory_log_reflector_output.py").exists()
    assert (tests_dir / "test_memory_log_reflector_llm_output.py").is_file()
    assert (tests_dir / "test_memory_log_reflector_return_prompt.py").is_file()
    assert not (tests_dir / "test_memory_log_reflector_benchmark_label.py").exists()
    assert (tests_dir / "test_memory_log_reflector_custom_benchmark.py").is_file()
    assert (tests_dir / "test_memory_log_reflector_default_benchmark.py").is_file()
    assert not (tests_dir / "test_memory_log_fetch_returns.py").exists()
    assert not (tests_dir / "test_memory_log_fetch_returns_success.py").exists()
    assert (tests_dir / "test_memory_log_fetch_returns_full_history.py").is_file()
    assert (tests_dir / "test_memory_log_fetch_returns_short_benchmark.py").is_file()
    assert not (tests_dir / "test_memory_log_fetch_returns_edge_cases.py").exists()
    assert (tests_dir / "test_memory_log_fetch_returns_too_recent.py").is_file()
    assert (tests_dir / "test_memory_log_fetch_returns_delisted.py").is_file()
    assert not (tests_dir / "test_memory_log_benchmark_resolution.py").exists()
    assert not (tests_dir / "test_memory_log_benchmark_map.py").exists()
    assert (tests_dir / "test_memory_log_benchmark_override.py").is_file()
    assert not (tests_dir / "test_memory_log_benchmark_suffix_map.py").exists()
    assert (tests_dir / "test_memory_log_benchmark_known_suffixes.py").is_file()
    assert (tests_dir / "test_memory_log_benchmark_case_insensitive.py").is_file()
    assert not (tests_dir / "test_memory_log_benchmark_fallbacks.py").exists()
    assert (tests_dir / "test_memory_log_benchmark_us_default.py").is_file()
    assert (tests_dir / "test_memory_log_benchmark_unknown_suffix.py").is_file()
    assert not (tests_dir / "test_memory_log_pending_resolution.py").exists()
    assert (tests_dir / "test_memory_log_pending_skip_other_tickers.py").is_file()
    assert (tests_dir / "test_memory_log_pending_completion.py").is_file()
    assert not (tests_dir / "test_memory_log_portfolio_manager_injection.py").exists()
    assert not (tests_dir / "test_memory_log_pm_prompt.py").exists()
    assert not (tests_dir / "test_memory_log_pm_initial_state.py").exists()
    assert (tests_dir / "test_memory_log_pm_context_passthrough.py").is_file()
    assert (tests_dir / "test_memory_log_pm_context_default.py").is_file()
    assert not (tests_dir / "test_memory_log_pm_prompt_section.py").exists()
    assert (tests_dir / "test_memory_log_pm_prompt_with_context.py").is_file()
    assert (tests_dir / "test_memory_log_pm_prompt_without_context.py").is_file()
    assert not (tests_dir / "test_memory_log_pm_decision_output.py").exists()
    assert (tests_dir / "test_memory_log_pm_structured_markdown.py").is_file()
    assert (tests_dir / "test_memory_log_pm_freetext_fallback.py").is_file()
    assert not (tests_dir / "test_memory_log_context_selection.py").exists()
    assert not (tests_dir / "test_memory_log_context_selection_sections.py").exists()
    assert (tests_dir / "test_memory_log_context_selection_same_ticker.py").is_file()
    assert (tests_dir / "test_memory_log_context_selection_cross_reflection.py").is_file()
    assert not (tests_dir / "test_memory_log_context_selection_limits.py").exists()
    assert (tests_dir / "test_memory_log_context_selection_n_same.py").is_file()
    assert (tests_dir / "test_memory_log_context_selection_n_cross.py").is_file()
    assert (tests_dir / "test_memory_log_pm_full_cycle.py").is_file()
    assert not (tests_dir / "test_memory_log_legacy_removal.py").exists()
    assert (tests_dir / "memory_log_legacy_pipeline_test_support.py").is_file()
    assert not (tests_dir / "test_memory_log_removed_symbols.py").exists()
    assert (tests_dir / "test_memory_log_removed_financial_situation.py").is_file()
    assert (tests_dir / "test_memory_log_removed_bm25.py").is_file()
    assert not (tests_dir / "test_memory_log_legacy_graph_api.py").exists()
    assert (tests_dir / "test_memory_log_removed_graph_reflect_api.py").is_file()
    assert (tests_dir / "test_memory_log_removed_pm_memory_param.py").is_file()
    assert (tests_dir / "test_memory_log_legacy_pipeline.py").is_file()




def test_tradingagents_structured_agent_regressions_are_split_by_agent_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_structured_agents.py").exists()
    assert not (tests_dir / "test_structured_agents_render.py").exists()
    assert not (tests_dir / "test_structured_agents_render_trader_proposal.py").exists()
    assert (tests_dir / "test_structured_agents_render_trader_required.py").is_file()
    assert (tests_dir / "test_structured_agents_render_trader_optional.py").is_file()
    assert not (tests_dir / "test_structured_agents_render_research_plan.py").exists()
    assert (tests_dir / "test_structured_agents_render_research_required.py").is_file()
    assert (tests_dir / "test_structured_agents_render_research_ratings.py").is_file()
    assert not (tests_dir / "test_structured_agents_trader.py").exists()
    assert (tests_dir / "structured_agents_trader_llm_support.py").is_file()
    assert (tests_dir / "structured_agents_trader_state_support.py").is_file()
    assert (tests_dir / "structured_agents_trader_test_support.py").is_file()
    assert not (tests_dir / "test_structured_agents_trader_structured.py").exists()
    assert (tests_dir / "test_structured_agents_trader_markdown.py").is_file()
    assert (tests_dir / "test_structured_agents_trader_prompt_contract.py").is_file()
    assert (tests_dir / "test_structured_agents_trader_fallback.py").is_file()
    assert not (tests_dir / "test_structured_agents_research_manager.py").exists()
    assert (tests_dir / "structured_agents_research_manager_llm_support.py").is_file()
    assert (tests_dir / "structured_agents_research_manager_state_support.py").is_file()
    assert (tests_dir / "structured_agents_research_manager_test_support.py").is_file()
    assert not (tests_dir / "test_structured_agents_research_manager_structured.py").exists()
    assert (tests_dir / "test_structured_agents_research_manager_markdown.py").is_file()
    assert (tests_dir / "test_structured_agents_research_manager_prompt_scale.py").is_file()
    assert (tests_dir / "test_structured_agents_research_manager_fallback.py").is_file()




def test_tradingagents_capability_table_regressions_are_split_by_match_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_capabilities.py").exists()
    assert (tests_dir / "test_capabilities_exact_id.py").is_file()
    assert (tests_dir / "test_capabilities_pattern_matches.py").is_file()
    assert not (tests_dir / "test_capabilities_minimax.py").exists()
    assert (tests_dir / "test_capabilities_minimax_tool_choice.py").is_file()
    assert (tests_dir / "test_capabilities_minimax_reasoning_split.py").is_file()
    assert (tests_dir / "test_capabilities_default.py").is_file()
    assert (tests_dir / "test_capabilities_dataclass.py").is_file()




def test_tradingagents_ollama_base_url_regressions_are_split_by_client_and_cli_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_ollama_base_url.py").exists()
    assert not (tests_dir / "test_ollama_client_base_url.py").exists()
    assert not (tests_dir / "test_ollama_resolver_base_url.py").exists()
    assert not (tests_dir / "test_ollama_resolver_env_defaults.py").exists()
    assert not (tests_dir / "test_ollama_resolver_defaults_and_env.py").exists()
    # 0.3.1 병합(322bacdf)이 업스트림 test_ollama_base_url.py 모놀리스를 재유입했고,
    # 후속잡(07263760)에서 ollama_base_url_resolver_* 이름으로 재분할됨.
    assert not (tests_dir / "ollama_resolver_test_support.py").exists()
    assert not (tests_dir / "test_ollama_resolver_default_base_url.py").exists()
    assert not (tests_dir / "test_ollama_resolver_env_base_url.py").exists()
    assert not (tests_dir / "test_ollama_resolver_call_time.py").exists()
    assert not (tests_dir / "test_ollama_resolver_provider_isolation.py").exists()
    assert (tests_dir / "ollama_base_url_resolver_support.py").is_file()
    assert (tests_dir / "test_ollama_base_url_resolver_default.py").is_file()
    assert (tests_dir / "test_ollama_base_url_resolver_env.py").is_file()
    assert (tests_dir / "test_ollama_base_url_resolver_call_time.py").is_file()
    assert (tests_dir / "test_ollama_base_url_resolver_provider_isolation.py").is_file()
    assert not (tests_dir / "test_ollama_client_env_binding.py").exists()
    assert (tests_dir / "ollama_client_env_test_support.py").is_file()
    assert (tests_dir / "test_ollama_client_env_pickup.py").is_file()
    assert (tests_dir / "test_ollama_client_explicit_override.py").is_file()
    assert not (tests_dir / "test_cli_ollama_dropdown.py").exists()
    assert (tests_dir / "cli_ollama_env_test_support.py").is_file()
    assert (tests_dir / "test_cli_ollama_dropdown_env.py").is_file()
    assert (tests_dir / "test_cli_ollama_dropdown_default.py").is_file()
    assert not (tests_dir / "test_cli_ollama_confirm_endpoint.py").exists()
    assert not (tests_dir / "test_cli_ollama_confirm_endpoint_display.py").exists()
    assert (tests_dir / "test_cli_ollama_confirm_endpoint_default_display.py").is_file()
    assert (tests_dir / "test_cli_ollama_confirm_endpoint_env_origin.py").is_file()
    assert not (tests_dir / "test_cli_ollama_confirm_endpoint_warnings.py").exists()
    assert (tests_dir / "test_cli_ollama_confirm_endpoint_scheme_warning.py").is_file()
    assert not (tests_dir / "test_cli_ollama_confirm_endpoint_port_hint.py").exists()
    assert (tests_dir / "test_cli_ollama_confirm_endpoint_remote_port.py").is_file()
    assert (tests_dir / "test_cli_ollama_confirm_endpoint_local_quiet.py").is_file()
    assert not (tests_dir / "test_ollama_model_catalog.py").exists()
    assert (tests_dir / "test_ollama_model_labels.py").is_file()
    assert (tests_dir / "test_ollama_model_custom_option.py").is_file()




def test_tradingagents_api_key_env_regressions_are_split_by_mapping_and_prompt_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_api_key_env.py").exists()
    assert not (tests_dir / "test_api_key_env_mapping.py").exists()
    assert not (tests_dir / "test_api_key_env_provider_table.py").exists()
    assert (tests_dir / "test_api_key_env_provider_choices.py").is_file()
    assert (tests_dir / "test_api_key_env_provider_resolution.py").is_file()
    assert not (tests_dir / "test_api_key_env_lookup_semantics.py").exists()
    assert not (tests_dir / "test_api_key_env_missing_key_cases.py").exists()
    assert (tests_dir / "test_api_key_env_ollama_no_key.py").is_file()
    assert (tests_dir / "test_api_key_env_unknown_provider_none.py").is_file()
    assert (tests_dir / "test_api_key_env_case_insensitive.py").is_file()
    assert not (tests_dir / "test_api_key_env_prompt.py").exists()
    assert (tests_dir / "api_key_env_prompt_test_support.py").is_file()
    assert not (tests_dir / "test_api_key_env_prompt_skip_paths.py").exists()
    assert (tests_dir / "test_api_key_env_existing_key.py").is_file()
    assert not (tests_dir / "test_api_key_env_skip_no_prompt.py").exists()
    assert (tests_dir / "test_api_key_env_skip_ollama.py").is_file()
    assert (tests_dir / "test_api_key_env_skip_unknown_provider.py").is_file()
    assert not (tests_dir / "test_api_key_env_prompt_writeback.py").exists()
    assert not (tests_dir / "test_api_key_env_prompt_submit.py").exists()
    assert (tests_dir / "test_api_key_env_prompt_new_state.py").is_file()
    assert (tests_dir / "test_api_key_env_prompt_merge_state.py").is_file()
    assert (tests_dir / "test_api_key_env_prompt_cancel.py").is_file()




def test_tradingagents_google_client_regressions_are_split_by_api_key_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_google_api_key.py").exists()
    assert (tests_dir / "google_api_key_test_support.py").is_file()
    assert (tests_dir / "test_google_api_key_unified.py").is_file()
    assert (tests_dir / "test_google_api_key_legacy.py").is_file()
    assert (tests_dir / "test_google_api_key_precedence.py").is_file()




def test_tradingagents_runtime_state_regressions_are_split_by_path_and_persistence_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_runtime_state.py").exists()
    assert (tests_dir / "test_runtime_state_paths.py").is_file()
    assert (tests_dir / "test_runtime_state_persistence.py").is_file()




def test_tradingagents_crypto_asset_regressions_are_split_by_detection_filter_and_state_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    # 업스트림 0.3.1 병합(322bacdf)으로 test_crypto_asset_mode.py 모놀리스가 재유입되어
    # 포크의 분할 테스트들과 공존한다(분할 계약은 아래 단언으로 계속 보장).
    assert (tests_dir / "test_crypto_asset_mode.py").is_file()
    assert not (tests_dir / "test_crypto_asset_detection.py").exists()
    assert (tests_dir / "test_crypto_asset_pair_detection.py").is_file()
    assert (tests_dir / "test_crypto_asset_default_stock.py").is_file()
    assert not (tests_dir / "test_crypto_asset_analyst_filter.py").exists()
    assert (tests_dir / "test_crypto_asset_filter_crypto.py").is_file()
    assert (tests_dir / "test_crypto_asset_filter_stock.py").is_file()
    assert (tests_dir / "test_crypto_asset_propagator_state.py").is_file()




def test_tradingagents_market_profile_regressions_are_split_by_detection_and_krx_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_market_profile_and_krx.py").exists()
    assert (tests_dir / "test_market_profile_detection.py").is_file()
    assert not (tests_dir / "test_krx_ticker_resolution.py").exists()
    assert (tests_dir / "krx_ticker_resolution_test_support.py").is_file()
    assert (tests_dir / "test_krx_ticker_kospi_listing.py").is_file()
    assert (tests_dir / "test_krx_ticker_kosdaq_snapshot.py").is_file()




def test_tradingagents_ticker_symbol_regressions_are_split_by_normalization_and_context_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_ticker_symbol_handling.py").exists()
    assert (tests_dir / "test_ticker_symbol_normalization.py").is_file()
    assert (tests_dir / "test_instrument_context_symbol.py").is_file()




def test_tradingagents_safe_ticker_regressions_are_split_by_acceptance_and_validation_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_safe_ticker_component.py").exists()
    assert (tests_dir / "test_safe_ticker_component_allowed_formats.py").is_file()
    assert (tests_dir / "test_safe_ticker_component_traversal_rejections.py").is_file()
    assert (tests_dir / "test_safe_ticker_component_input_validation.py").is_file()
    assert (tests_dir / "test_safe_ticker_component_join_safety.py").is_file()




def test_tradingagents_model_validation_regressions_are_split_by_catalog_and_warning_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_model_validation.py").exists()
    assert (tests_dir / "model_validation_dummy_client_support.py").is_file()
    assert (tests_dir / "model_validation_warning_collect_support.py").is_file()
    assert (tests_dir / "model_validation_test_support.py").is_file()
    assert (tests_dir / "test_model_validation_catalog.py").is_file()
    assert not (tests_dir / "test_model_validation_warnings.py").exists()
    assert (tests_dir / "test_model_validation_strict_provider_warning.py").is_file()
    assert (tests_dir / "test_model_validation_custom_passthrough.py").is_file()




def test_tradingagents_prompt_contract_regressions_are_split_by_role_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_prompt_contracts.py").exists()
    assert (tests_dir / "prompt_contracts_test_support.py").is_file()
    assert (tests_dir / "test_prompt_contracts_analyst_dataflow.py").is_file()
    assert (tests_dir / "test_prompt_contracts_analyst_roles.py").is_file()
    assert (tests_dir / "test_prompt_contracts_manager_researchers.py").is_file()




def test_tradingagents_doc_sync_regressions_are_split_by_registry_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_doc_sync_registry.py").exists()
    assert (tests_dir / "test_doc_sync_registry_entries.py").is_file()
    assert (tests_dir / "test_doc_sync_prompt_registry.py").is_file()
    assert (tests_dir / "test_doc_sync_source_registry.py").is_file()
    assert not (tests_dir / "test_doc_sync_markdown.py").exists()
    assert not (tests_dir / "test_doc_sync_matrix_markdown.py").exists()
    assert (tests_dir / "test_doc_sync_matrix_sections.py").is_file()
    assert (tests_dir / "test_doc_sync_matrix_checked_in_doc.py").is_file()
    assert (tests_dir / "test_doc_sync_matrix_write_target.py").is_file()
    assert not (tests_dir / "test_doc_sync_by_document_markdown.py").exists()
    assert (tests_dir / "test_doc_sync_by_document_sections.py").is_file()
    assert (tests_dir / "test_doc_sync_by_document_checked_in_doc.py").is_file()
    assert (tests_dir / "test_doc_sync_by_document_write_target.py").is_file()




def test_tradingagents_doc_sync_markdown_regressions_are_split_by_view_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_doc_sync_markdown.py").exists()
    assert not (tests_dir / "test_doc_sync_matrix_markdown.py").exists()
    assert (tests_dir / "test_doc_sync_matrix_sections.py").is_file()
    assert (tests_dir / "test_doc_sync_matrix_checked_in_doc.py").is_file()
    assert (tests_dir / "test_doc_sync_matrix_write_target.py").is_file()
    assert not (tests_dir / "test_doc_sync_by_document_markdown.py").exists()
    assert (tests_dir / "test_doc_sync_by_document_sections.py").is_file()
    assert (tests_dir / "test_doc_sync_by_document_checked_in_doc.py").is_file()
    assert (tests_dir / "test_doc_sync_by_document_write_target.py").is_file()




def test_tradingagents_signal_processing_regressions_are_split_by_parser_and_adapter_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_signal_processing.py").exists()
    assert (tests_dir / "test_signal_rating_parse.py").is_file()
    assert (tests_dir / "test_signal_processor_adapter.py").is_file()




def test_tradingagents_graph_setup_regressions_are_split_by_spec_and_wiring_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_graph_setup.py").exists()
    assert (tests_dir / "graph_setup_noop_node_support.py").is_file()
    assert (tests_dir / "graph_setup_bundle_patch_support.py").is_file()
    assert (tests_dir / "graph_setup_test_support.py").is_file()
    assert (tests_dir / "test_graph_default_specs.py").is_file()
    assert (tests_dir / "test_graph_bundle_only_wiring.py").is_file()
    assert (tests_dir / "test_graph_tool_round_rejection.py").is_file()




def test_tradingagents_env_override_regressions_are_split_by_override_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_env_overrides.py").exists()
    assert (tests_dir / "env_override_test_support.py").is_file()
    assert not (tests_dir / "test_env_override_defaults_and_strings.py").exists()
    assert (tests_dir / "test_env_override_defaults.py").is_file()
    assert (tests_dir / "test_env_override_string_values.py").is_file()
    assert not (tests_dir / "test_env_override_numeric_bool.py").exists()
    assert not (tests_dir / "test_env_override_numeric_and_bool.py").exists()
    assert (tests_dir / "test_env_override_integer_values.py").is_file()
    assert (tests_dir / "test_env_override_boolean_values.py").is_file()
    assert (tests_dir / "test_env_override_empty_passthrough.py").is_file()
    assert not (tests_dir / "test_env_override_validation.py").exists()
    assert (tests_dir / "test_env_override_invalid_integer.py").is_file()
    assert (tests_dir / "test_env_override_unknown_key.py").is_file()




def test_tradingagents_dataflows_config_regressions_are_split_by_isolation_and_merge_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_dataflows_config.py").exists()
    assert (tests_dir / "test_dataflows_config_isolation.py").is_file()
    assert (tests_dir / "test_dataflows_config_merge.py").is_file()




def test_tradingagents_minimax_regressions_are_split_by_reasoning_and_tool_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_minimax.py").exists()
    assert (tests_dir / "minimax_bound_kwargs_support.py").is_file()
    assert (tests_dir / "minimax_client_build_support.py").is_file()
    assert (tests_dir / "minimax_client_support.py").is_file()
    assert (tests_dir / "minimax_schema_support.py").is_file()
    assert (tests_dir / "minimax_test_support.py").is_file()
    assert (tests_dir / "test_minimax_reasoning_split.py").is_file()
    assert (tests_dir / "test_minimax_structured_output.py").is_file()




def test_tradingagents_anthropic_effort_regressions_are_split_by_support_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    # 업스트림 0.3.1 병합(322bacdf)이 #831 effort 게이트 테스트(test_anthropic_effort.py)를
    # 재유입시켜 분할 테스트들과 공존한다(분할 계약은 아래 단언으로 계속 보장).
    assert (tests_dir / "test_anthropic_effort.py").is_file()
    assert (tests_dir / "anthropic_effort_test_support.py").is_file()
    assert not (tests_dir / "test_anthropic_effort_blocked_models.py").exists()
    assert (tests_dir / "test_anthropic_effort_haiku_blocked.py").is_file()
    assert (tests_dir / "test_anthropic_effort_unknown_model.py").is_file()
    assert (tests_dir / "test_anthropic_effort_passthrough_kwargs.py").is_file()
    assert not (tests_dir / "test_anthropic_effort_supported_models.py").exists()
    assert (tests_dir / "test_anthropic_effort_current_models.py").is_file()
    assert (tests_dir / "test_anthropic_effort_future_patterns.py").is_file()
    assert (tests_dir / "test_anthropic_effort_mythos_preview.py").is_file()




def test_tradingagents_analyst_execution_regressions_are_split_by_plan_and_tracker_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    # 업스트림 0.3.1 병합(322bacdf)에서 plan 테스트가 test_analyst_execution.py로 재통합되고
    # test_analyst_execution_plan.py는 삭제됨(plan 단언 내용은 재통합 파일에 그대로 포함).
    assert (tests_dir / "test_analyst_execution.py").is_file()
    assert not (tests_dir / "test_analyst_execution_plan.py").exists()
    assert not (tests_dir / "test_analyst_wall_time_tracker.py").exists()
    assert (tests_dir / "test_analyst_wall_time_tracker_basics.py").is_file()
    assert (tests_dir / "test_analyst_wall_time_tracker_sync.py").is_file()




def test_tradingagents_research_debate_regressions_are_split_by_heading_and_join_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_research_debate_formatting.py").exists()
    assert not (tests_dir / "test_research_debate_headings.py").exists()
    assert (tests_dir / "test_research_debate_headings_korean.py").is_file()
    assert (tests_dir / "test_research_debate_headings_english.py").is_file()
    assert (tests_dir / "test_research_debate_markdown_join.py").is_file()




def test_tradingagents_web_app_report_regressions_are_split_by_export_and_clear_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_web_app_reports.py").exists()
    assert not (tests_dir / "web_app_reports_test_support.py").exists()
    assert (tests_dir / "web_app_reports_lookup_clear_support.py").is_file()
    assert (tests_dir / "web_app_reports_export_support.py").is_file()
    assert (tests_dir / "web_app_reports_manager_support.py").is_file()
    assert (tests_dir / "web_app_reports_artifact_fixture_support.py").is_file()
    assert (tests_dir / "web_app_reports_client_support.py").is_file()
    assert not (tests_dir / "test_web_app_report_exports.py").exists()
    assert (tests_dir / "test_web_app_report_lookup.py").is_file()
    assert (tests_dir / "test_web_app_report_artifact_exports.py").is_file()
    assert not (tests_dir / "test_web_app_runtime_clear_endpoints.py").exists()
    assert (tests_dir / "test_web_app_clear_checkpoints_endpoint.py").is_file()
    assert (tests_dir / "test_web_app_clear_reports_endpoint.py").is_file()




def test_tradingagents_sec_source_regressions_are_split_by_statement_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_sec_sources.py").exists()
    assert not (tests_dir / "test_sec_sources_xbrl_details.py").exists()
    assert not (tests_dir / "sec_sources_xbrl_test_support.py").exists()
    assert not (tests_dir / "sec_sources_xbrl_fixture_support.py").exists()
    assert (tests_dir / "sec_sources_xbrl_revenue_fixture_support.py").is_file()
    assert (tests_dir / "sec_sources_xbrl_balance_cashflow_fixture_support.py").is_file()
    assert (tests_dir / "sec_sources_xbrl_facts_payload_support.py").is_file()
    assert (tests_dir / "sec_sources_xbrl_render_support.py").is_file()
    assert (tests_dir / "test_sec_sources_xbrl_revenue_history.py").is_file()
    assert (tests_dir / "test_sec_sources_xbrl_balance_cashflow.py").is_file()
    assert (tests_dir / "test_sec_sources_cross_market.py").is_file()




def test_tradingagents_checkpoint_resume_regressions_are_split_by_resume_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_checkpoint_resume.py").exists()
    assert (tests_dir / "checkpoint_resume_state_support.py").is_file()
    assert (tests_dir / "checkpoint_resume_graph_build_support.py").is_file()
    assert (tests_dir / "checkpoint_resume_test_support.py").is_file()
    assert (tests_dir / "test_checkpoint_resume_crash_resume.py").is_file()
    assert (tests_dir / "test_checkpoint_resume_clear_start.py").is_file()
    assert (tests_dir / "test_checkpoint_resume_date_isolation.py").is_file()




def test_tradingagents_deepseek_regressions_are_split_by_behavior_slice():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_deepseek_reasoning.py").exists()
    assert (tests_dir / "test_deepseek_input_messages.py").is_file()
    assert not (tests_dir / "test_deepseek_reasoning_content.py").exists()
    assert (tests_dir / "deepseek_reasoning_test_support.py").is_file()
    assert (tests_dir / "test_deepseek_reasoning_receive.py").is_file()
    assert not (tests_dir / "test_deepseek_reasoning_send.py").exists()
    assert (tests_dir / "test_deepseek_reasoning_send_messages.py").is_file()
    assert (tests_dir / "test_deepseek_reasoning_send_prompt_value.py").is_file()
    assert not (tests_dir / "test_deepseek_structured_output_capabilities.py").exists()
    assert (tests_dir / "deepseek_structured_output_bound_kwargs_support.py").is_file()
    assert (tests_dir / "deepseek_structured_output_client_build_support.py").is_file()
    assert (tests_dir / "deepseek_structured_output_client_support.py").is_file()
    assert (tests_dir / "deepseek_structured_output_schema_support.py").is_file()
    assert (tests_dir / "deepseek_structured_output_test_support.py").is_file()
    assert (tests_dir / "test_deepseek_structured_output_chat_tool_choice.py").is_file()
    assert not (tests_dir / "test_deepseek_structured_output_reasoner_suppression.py").exists()
    assert (tests_dir / "test_deepseek_structured_output_reasoner_model.py").is_file()
    assert not (tests_dir / "test_deepseek_structured_output_v_family_suppression.py").exists()
    assert not (tests_dir / "test_deepseek_structured_output_v4_family.py").exists()
    assert (tests_dir / "test_deepseek_structured_output_v4_flash.py").is_file()
    assert (tests_dir / "test_deepseek_structured_output_v4_pro.py").is_file()
    assert (tests_dir / "test_deepseek_structured_output_v_regex.py").is_file()
    assert (tests_dir / "test_deepseek_structured_output_schema_binding.py").is_file()
    assert (tests_dir / "test_deepseek_live_structured_output.py").is_file()
    assert (tests_dir / "test_deepseek_base_class_isolation.py").is_file()




def test_tradingagents_stocktwits_regressions_are_split_by_format_and_proxy_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_stocktwits.py").exists()
    assert (tests_dir / "test_stocktwits_message_formatting.py").is_file()
    assert (tests_dir / "test_stocktwits_proxy_endpoint.py").is_file()




def test_tradingagents_report_manifest_regressions_are_split_by_manifest_surface():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_report_manifest.py").exists()
    assert (tests_dir / "test_report_manifest_aliases.py").is_file()
    assert not (tests_dir / "test_report_manifest_manifest_io.py").exists()
    assert (tests_dir / "report_manifest_io_test_support.py").is_file()
    assert (tests_dir / "test_report_manifest_payload_variables.py").is_file()
    assert (tests_dir / "test_report_manifest_persistence_roundtrip.py").is_file()
    assert not (tests_dir / "test_report_manifest_structured_report.py").exists()
    assert not (tests_dir / "test_report_manifest_structured_trade_plan.py").exists()
    assert (tests_dir / "report_manifest_trade_plan_test_support.py").is_file()
    assert (tests_dir / "test_report_manifest_trade_plan_payload.py").is_file()
    assert (tests_dir / "test_report_manifest_trade_plan_persistence.py").is_file()
    assert (tests_dir / "test_report_manifest_context_bundle_ref.py").is_file()




def test_tradingagents_docs_keep_prompt_and_source_sync_checklist():
    docs_readme = (
        ROOT / "docs" / "tradingagents" / "README.md"
    ).read_text(encoding="utf-8")

    assert "## 변경 시 문서 동기화 체크리스트" in docs_readme
    assert "`agent-prompts.md`" in docs_readme
    assert "`agent-prompts-excerpts.md`" in docs_readme
    assert "`us-vs-kr-data-source-comparison.md`" in docs_readme
    assert "`kr-official-market-data-capabilities.md`" in docs_readme
    assert "`context-service -> TradingAgents` 번들 계약" in docs_readme




def test_tradingagents_doc_sync_registry_delegates_human_matrix_rendering_to_doc_sync_markdown_module():
    registry_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "doc_sync_registry.py"
    ).read_text(encoding="utf-8")
    markdown_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "doc_sync_markdown.py"
    ).read_text(encoding="utf-8")
    matrix_doc = (
        ROOT
        / "docs"
        / "tradingagents"
        / "doc-sync-matrix.md"
    ).read_text(encoding="utf-8")
    by_document_doc = (
        ROOT
        / "docs"
        / "tradingagents"
        / "doc-sync-by-document.md"
    ).read_text(encoding="utf-8")

    assert "PROMPT_DOC_SYNC_REGISTRY" in registry_source
    assert "DATA_SOURCE_DOC_SYNC_REGISTRY" in registry_source
    assert "def render_doc_sync_matrix(" not in registry_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'doc_sync_registry'
               for node in ast.walk(ast.parse(markdown_source)))
    assert "PROMPT_DOC_SYNC_REGISTRY" in markdown_source
    assert "DATA_SOURCE_DOC_SYNC_REGISTRY" in markdown_source
    assert "def render_doc_sync_matrix(" in markdown_source
    assert "def render_doc_sync_by_document(" in markdown_source
    assert "def _group_entries_by_doc_path(" in markdown_source
    assert "def write_doc_sync_matrix(" in markdown_source
    assert "def write_doc_sync_by_document(" in markdown_source
    assert "TradingAgents Doc Sync Matrix" in matrix_doc
    assert "## Documents By Sync Scope" in matrix_doc
    assert "TradingAgents Doc Sync By Document" in by_document_doc
    assert "## `docs/tradingagents/agent-prompts.md`" in by_document_doc
