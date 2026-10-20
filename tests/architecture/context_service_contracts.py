from __future__ import annotations

from pathlib import Path

import yaml

from .conftest import normalize_source
import ast

ROOT = Path(__file__).resolve().parents[2]


def test_sec_recovery_control_plane_is_secret_authenticated_and_single_worker():
    compose = yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))
    service = compose["services"]["context-service"]
    assert service["environment"]["SEC_OPS_AUTH_REQUIRED"] == "true"
    assert service["environment"]["SEC_OPS_TOKEN_FILE"] == "/run/secrets/sec_ops_token"
    assert service["environment"]["SEC_RECOVERY_PROBE_TICKER"] == "${SEC_RECOVERY_PROBE_TICKER:-MSFT}"
    assert service["environment"]["SEC_RECOVERY_FILE_GID"] == "${SEC_RECOVERY_FILE_GID:-1000}"
    assert service["environment"]["SEC_REQUEST_MIN_INTERVAL_SECONDS"] == "${SEC_REQUEST_MIN_INTERVAL_SECONDS:-1.1}"
    assert service["environment"]["SEC_RECOVERY_DIAGNOSTIC_ANCHOR"] == "${SEC_RECOVERY_DIAGNOSTIC_ANCHOR:-}"
    assert service["deploy"]["replicas"] == 1
    assert service["secrets"] == ["sec_ops_token"]
    assert compose["secrets"]["sec_ops_token"]["file"].endswith("sec-ops-token}")

    app_source = (ROOT / "apps/context-service/service/app.py").read_text(encoding="utf-8")
    assert "uvicorn.run(" in app_source
    main = next(node for node in ast.parse(app_source).body
                if isinstance(node, ast.FunctionDef) and node.name == "main")
    assert any(isinstance(node, ast.Call) and ast.unparse(node.func) == "uvicorn.run"
               and any(keyword.arg == "workers" and ast.literal_eval(keyword.value) == 1
                       for keyword in node.keywords)
               for node in ast.walk(main))
    assert normalize_source('"coordination_mode": "single-process"', language="python") in normalize_source(app_source, language="python")
    assert '"/api/ops/sec/recovery-probe"' in app_source
    assert "secrets.compare_digest" in app_source
    assert "confirm_exact_url_browser_success" in app_source
    assert normalize_source('source_maintenance.build(\n                    "financials_diagnostic"', language="python") in normalize_source(app_source, language="python")

    sec_source = (
        ROOT / "apps/context-service/service/providers/adapters/us_sec.py"
    ).read_text(encoding="utf-8")
    assert sec_source.count("recovery_cooldown_override=True") == 1
    assert "browser impersonation is forbidden" in sec_source
    assert '"response_diagnostics"' in sec_source
    assert normalize_source('fcntl.flock(descriptor, fcntl.LOCK_EX)', language="python") in normalize_source(sec_source, language="python")
    assert '"sec-egress-rate-state.json"' in sec_source
    backoff = next(node.value for node in ast.parse(sec_source).body
                   if isinstance(node, ast.Assign)
                   and any(isinstance(target, ast.Name) and target.id == "_SEC_RATE_BACKOFF_SECONDS"
                           for target in node.targets))
    # The one-day value is policy; multiplication layout is not.
    assert all(isinstance(node, (ast.Expression, ast.Constant, ast.BinOp, ast.Mult))
               for node in ast.walk(ast.Expression(backoff)))
    assert eval(compile(ast.Expression(backoff), "<SEC backoff>", "eval"), {"__builtins__": {}}) == 86400


def test_sec_direct_transport_inventory_is_context_adapter_only():
    runtime_roots = [
        ROOT / "apps/context-service/service",
        ROOT / "apps/tradingagents/tradingagents",
    ]
    domain_files = set()
    for runtime_root in runtime_roots:
        for path in runtime_root.rglob("*.py"):
            if "sec.gov" in path.read_text(encoding="utf-8", errors="ignore"):
                domain_files.add(path.relative_to(ROOT).as_posix())
    assert domain_files == {
        "apps/context-service/service/providers/adapters/us_sec.py",
        "apps/tradingagents/tradingagents/dataflows/sec_sources.py",
    }
    disabled = (ROOT / "apps/tradingagents/tradingagents/dataflows/sec_sources.py").read_text(encoding="utf-8")
    assert "raise SecDirectEgressDisabled" in disabled
    assert "requests.get" not in disabled


def test_tradingagents_stays_bundle_only_and_context_service_driven():
    graph_setup = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "graph"
        / "setup.py"
    ).read_text(encoding="utf-8")
    context_client = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "context_service.py"
    ).read_text(encoding="utf-8")

    assert "tool-round analysts are not supported by the bundle-only graph" in graph_setup
    assert normalize_source('or "http://context-service:8003"', language="python") in normalize_source(context_client, language="python")
    assert '/api/context/{market}/{ticker}/bundle' in context_client
def test_tradingagents_runtime_keeps_context_bundle_and_clear_api_after_jinja_retirement():
    runtime_path = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "runtime.py"
    )
    runtime_source = runtime_path.read_text(encoding="utf-8")
    for py_file in runtime_path.parent.glob("runtime_*.py"):
        runtime_source += "\n" + py_file.read_text(encoding="utf-8")
    web_app_source = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "web"
        / "app.py"
    ).read_text(encoding="utf-8")
    react_page_source = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "strategy_builder"
        / "frontend"
        / "src"
        / "app"
        / "markets"
        / "agents"
        / "page.tsx"
    ).read_text(encoding="utf-8")

    assert normalize_source('def clear_saved_reports(self) -> Dict[str, int]:', language="python") in normalize_source(runtime_source, language="python")
    assert "context_bundle_summary" in runtime_source
    assert "context-service bundle 수신" in runtime_source
    assert '@app.post("/api/reports/clear")' in web_app_source
    assert "context_bundle_status" in react_page_source
    assert "context_bundle_summary" in react_page_source
    assert "Jinja2Templates" not in web_app_source
    assert "StaticFiles" not in web_app_source




def test_tradingagents_context_bundle_analyst_regressions_are_split_by_analyst_family():
    tests_dir = ROOT / "apps" / "tradingagents" / "tests"

    assert not (tests_dir / "test_context_bundle_analysts.py").exists()
    assert (tests_dir / "context_bundle_analyst_llm_support.py").is_file()
    assert (tests_dir / "context_bundle_analyst_state_support.py").is_file()
    assert (tests_dir / "context_bundle_analysts_test_support.py").is_file()
    assert (tests_dir / "test_context_bundle_market_analyst.py").is_file()
    assert (tests_dir / "test_context_bundle_news_analyst.py").is_file()
    assert (tests_dir / "test_context_bundle_sentiment_analyst.py").is_file()
    assert (tests_dir / "test_context_bundle_fundamentals_analyst.py").is_file()




def test_context_service_provider_regressions_are_split_by_market_and_contract_slice():
    tests_dir = ROOT / "apps" / "context-service" / "tests"

    # b9826e1d의 미장 소스 재편에서 yfinance 전용 슬라이스 27개를 폐기하고
    # SEC/Finnhub/FRED/경계 계약 11개로 교체했다. 실제 디렉터리를 glob해 기대값을
    # 만들면 파일 삭제를 자동 승인하므로, 이 의미 단위 inventory를 정본으로 둔다.
    retired_us_yfinance_slice_files = {
        "test_providers_us_bundle_sec_report_context.py",
        "test_us_local_adapters_broker_reports_action_index_dates.py",
        "test_us_local_adapters_broker_reports_actions.py",
        "test_us_local_adapters_broker_reports_filtering.py",
        "test_us_local_adapters_broker_reports_recommendation_index_dates.py",
        "test_us_local_adapters_broker_reports_recommendations.py",
        "test_us_local_adapters_earnings_transcript.py",
        "test_us_local_adapters_financial_statement_fallback.py",
        "test_us_local_adapters_fundamentals.py",
        "test_us_news_company_feed.py",
        "test_us_news_global_feed.py",
        "us_broker_flow_recommendation_support.py",
        "us_broker_reports_frame_support.py",
        "us_broker_reports_render_support.py",
        "us_broker_reports_request_support.py",
        "us_broker_reports_table_test_support.py",
        "us_broker_reports_ticker_support.py",
        "us_earnings_transcript_env_support.py",
        "us_earnings_transcript_filing_support.py",
        "us_earnings_transcript_test_support.py",
        "us_financial_statement_fallback_test_support.py",
        "us_fundamentals_payload_support.py",
        "us_fundamentals_test_support.py",
        "us_news_company_feed_test_support.py",
        "us_news_company_payload_support.py",
        "us_news_global_feed_test_support.py",
        "us_news_global_payload_support.py",
    }
    us_source_rewire_contract_files = {
        "test_common_structured_source_results.py",
        "test_prediction_market_snapshot.py",
        "test_prediction_markets_adapter.py",
        "test_rates_futures_adapter.py",
        "test_source_cache.py",
        "test_statement_history_us_sec.py",
        "test_us_aux_source_bundle_contract.py",
        "test_us_candles_adapter.py",
        "test_us_finnhub_adapter.py",
        "test_us_sec_request_policy.py",
        "test_us_yfinance_boundary.py",
    }
    assert len(retired_us_yfinance_slice_files) == 27
    assert len(us_source_rewire_contract_files) == 11
    for filename in retired_us_yfinance_slice_files:
        assert not (tests_dir / filename).exists(), filename
    for filename in us_source_rewire_contract_files:
        assert (tests_dir / filename).is_file(), filename

    assert not (tests_dir / "test_providers.py").exists()
    assert not (tests_dir / "test_providers_common_contracts.py").exists()
    assert not (tests_dir / "test_providers_common_panel_meta.py").exists()
    assert not (tests_dir / "test_providers_common_core_contracts.py").exists()
    assert not (tests_dir / "test_providers_common_panel_build.py").exists()
    assert not (tests_dir / "test_providers_us_bundles.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_profiles.py").exists()
    assert not (tests_dir / "test_providers_kr_bundles.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_content_community.py").exists()
    assert not (tests_dir / "test_kr_adapters.py").exists()
    assert not (tests_dir / "test_kr_policy_and_toss_adapters.py").exists()
    assert not (tests_dir / "test_us_adapters.py").exists()
    assert not (tests_dir / "test_us_local_adapters.py").exists()
    assert not (tests_dir / "test_providers_common_market_summary.py").exists()
    assert not (tests_dir / "test_providers_common_market_summary_cards.py").exists()
    assert (tests_dir / "common_market_summary_snapshot_block_support.py").is_file()
    assert (tests_dir / "common_market_summary_short_loan_block_support.py").is_file()
    assert (tests_dir / "common_market_summary_derivatives_block_support.py").is_file()
    assert (tests_dir / "common_market_summary_cards_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_market_summary_snapshot_card.py").is_file()
    assert (tests_dir / "test_providers_common_market_summary_short_loan_card.py").is_file()
    assert (tests_dir / "test_providers_common_market_summary_derivatives_card.py").is_file()
    assert (tests_dir / "common_market_summary_backfill_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_market_summary_backfill.py").is_file()
    assert (tests_dir / "common_panel_normalization_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_normalization.py").is_file()
    assert not (tests_dir / "test_providers_common_filing_descriptor.py").exists()
    assert not (tests_dir / "test_providers_common_filing_entries.py").exists()
    assert (tests_dir / "common_filing_entries_report_block_support.py").is_file()
    assert (tests_dir / "common_filing_entries_diagnostic_block_support.py").is_file()
    assert (tests_dir / "common_filing_entries_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_filing_entry_sections.py").is_file()
    assert (tests_dir / "test_providers_common_filing_entry_metadata.py").is_file()
    assert (tests_dir / "common_markdown_merge_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_markdown_merge.py").is_file()
    assert (tests_dir / "common_source_descriptor_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_source_descriptor.py").is_file()
    assert (tests_dir / "common_scope_guardrails_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_scope_guardrails.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_build_reports.py").exists()
    assert (tests_dir / "common_panel_build_broker_reports_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_broker_reports.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_build_official_filings.py").exists()
    assert (tests_dir / "common_panel_build_official_filings_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_sec_filing_entry.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_opendart_entry.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_build_financials.py").exists()
    assert (tests_dir / "common_panel_build_financials_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_statement_groups.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_statement_format.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_build_overview.py").exists()
    assert (tests_dir / "common_panel_build_company_profile_summary_test_support.py").is_file()
    assert (tests_dir / "common_panel_build_generic_fundamentals_test_support.py").is_file()
    assert (tests_dir / "common_panel_build_company_overview_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_company_profile_summary.py").is_file()
    assert (tests_dir / "test_providers_common_panel_build_generic_fundamentals.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_content.py").exists()
    assert not (tests_dir / "test_providers_common_panel_meta_summary.py").exists()
    assert (tests_dir / "common_panel_meta_meaningful_summary_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_meaningful_summary.py").is_file()
    assert (tests_dir / "common_panel_meta_section_title_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_section_title_summary.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_headlines.py").exists()
    assert (tests_dir / "common_panel_meta_headline_entries_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_headline_digest_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_headline_entries.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_headline_digest.py").is_file()
    assert (tests_dir / "common_panel_meta_statement_metrics_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_statement_metrics.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_reports.py").exists()
    assert not (tests_dir / "test_providers_common_panel_meta_report_block_entries.py").exists()
    assert not (tests_dir / "test_providers_common_panel_meta_report_entry_blocks.py").exists()
    assert (tests_dir / "common_panel_meta_report_entry_structure_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_report_entry_aliases_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_report_entry_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_report_entry_structure.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_report_entry_aliases.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_report_entry_inference.py").exists()
    assert (tests_dir / "common_panel_meta_report_entry_published_at_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_report_entry_broker_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_report_entry_inference_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_report_entry_published_at.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_report_entry_broker.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_report_source_inference.py").exists()
    assert (tests_dir / "common_panel_meta_thinkpool_source_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_management_commentary_source_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_opendart_report_source_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_report_source_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_thinkpool_source.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_broker_actions.py").exists()
    assert (tests_dir / "common_panel_meta_broker_action_summary_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_broker_action_summary.py").is_file()
    assert (tests_dir / "common_panel_meta_recommendation_rows_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_recommendation_rows.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_report_fallback_sources.py").exists()
    assert (tests_dir / "test_providers_common_panel_meta_management_commentary_source.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_opendart_report_source.py").is_file()
    assert not (tests_dir / "test_providers_common_panel_meta_filings.py").exists()
    assert (tests_dir / "common_panel_meta_filing_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_filing_entries_test_support.py").is_file()
    assert (tests_dir / "common_panel_meta_filing_snapshot_test_support.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_filing_entries.py").is_file()
    assert (tests_dir / "test_providers_common_panel_meta_filing_snapshot.py").is_file()
    assert not (tests_dir / "test_providers_us_bundle_contracts.py").exists()
    assert (tests_dir / "us_bundle_contract_test_support.py").is_file()
    assert (tests_dir / "test_providers_us_bundle_plan_metadata.py").is_file()
    assert (tests_dir / "test_providers_us_bundle_source_failure.py").is_file()
    assert (tests_dir / "test_providers_us_bundle_community.py").is_file()
    assert not (tests_dir / "test_providers_us_bundle_reports.py").exists()
    assert (tests_dir / "test_providers_us_bundle_broker_report_entries.py").is_file()
    assert not (tests_dir / "test_providers_us_bundle_financials.py").exists()
    assert (tests_dir / "us_bundle_financials_test_support.py").is_file()
    assert (tests_dir / "test_providers_us_bundle_financials_scope.py").is_file()
    assert (tests_dir / "test_providers_us_bundle_financials_fallback.py").is_file()
    assert not (tests_dir / "test_providers_kr_bundle_contracts.py").exists()
    assert (tests_dir / "test_providers_kr_bundle_plan_metadata.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_panel_meta.py").is_file()
    assert not (tests_dir / "test_providers_kr_bundle_ticker_normalization.py").exists()
    assert not (tests_dir / "kr_bundle_ticker_test_support.py").exists()
    assert not (tests_dir / "kr_bundle_provider_capture_support.py").exists()
    assert (tests_dir / "kr_bundle_community_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_disclosure_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_content_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_official_reference_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_report_reference_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_reference_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_market_reference_capture_support.py").is_file()
    assert (tests_dir / "kr_bundle_normalization_support.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_plain_ticker.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_prefixed_ticker.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_partial_status.py").is_file()
    assert not (tests_dir / "test_providers_kr_bundle_reports.py").exists()
    assert (tests_dir / "kr_bundle_reports_company_context_support.py").is_file()
    assert (tests_dir / "kr_bundle_reports_noop_support.py").is_file()
    assert (tests_dir / "kr_bundle_reports_report_source_support.py").is_file()
    assert (tests_dir / "kr_bundle_reports_source_support.py").is_file()
    assert (tests_dir / "kr_bundle_reports_test_support.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_report_company_source.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_report_thinkpool_links.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_report_opendart_context.py").is_file()
    assert (tests_dir / "test_providers_kr_bundle_report_company_rewrite.py").is_file()
    assert (tests_dir / "kr_scope_content_noop_support.py").is_file()
    assert (tests_dir / "kr_scope_reference_noop_support.py").is_file()
    assert (tests_dir / "kr_scope_noop_callable_support.py").is_file()
    assert (tests_dir / "kr_scope_test_support.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_content_news_reports.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_news_limits.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_report_limits.py").exists()
    assert (tests_dir / "test_providers_kr_scope_bundle_news_budget.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_news_scope_budget.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_bundle_report_budget.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_reports_scope_budget.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_content_thinkpool.py").exists()
    assert (tests_dir / "test_providers_kr_scope_thinkpool_bundle_budget.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_thinkpool_community_budget.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_content_toss.py").exists()
    assert (tests_dir / "kr_scope_toss_test_support.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_toss_bundle_budget.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_toss_bundle_lookup.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_toss_community_budget.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_market_macro.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_market_snapshot.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_bundle_kis_snapshot.py").exists()
    assert (tests_dir / "test_providers_kr_scope_bundle_kis_limit.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_bundle_kis_preferred.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_market_snapshot_scope.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_policy_feeds.py").exists()
    assert (tests_dir / "test_providers_kr_scope_policy_bundle_budget.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_policy_macro_budget.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_insider_activity.py").exists()
    assert (tests_dir / "test_providers_kr_scope_insider_bundle_timeout.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_insider_news_timeout.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_reports_overview.py").exists()
    assert not (tests_dir / "test_providers_kr_scope_reports_limits.py").exists()
    assert (tests_dir / "kr_scope_reports_limits_test_support.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_report_body_limits.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_note_section_limits.py").is_file()
    assert not (tests_dir / "test_providers_kr_scope_reports_fallbacks.py").exists()
    assert (tests_dir / "kr_scope_reports_fallback_test_support.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_earnings_call_fallback.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_thinkpool_signal_fallback.py").is_file()
    assert (tests_dir / "test_providers_kr_scope_company_overview_guardrail.py").is_file()
    assert not (tests_dir / "test_kr_adapters_discussion.py").exists()
    assert (tests_dir / "kr_naver_discussion_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_naver_discussion.py").is_file()
    assert (tests_dir / "kr_thinkpool_discussion_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_thinkpool_discussion.py").is_file()
    assert not (tests_dir / "test_kr_adapters_research.py").exists()
    assert not (tests_dir / "test_kr_adapters_earnings_call.py").exists()
    assert not (tests_dir / "test_kr_adapters_earnings_call_fallback.py").exists()
    assert (tests_dir / "kr_earnings_call_dart_fallback_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_earnings_call_dart_fallback.py").is_file()
    assert (tests_dir / "kr_earnings_call_skip_body_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_earnings_call_skip_body.py").is_file()
    assert (tests_dir / "kr_earnings_call_options_test_support.py").is_file()
    assert (tests_dir / "test_kr_sources_earnings_call_options.py").is_file()
    assert not (tests_dir / "test_kr_adapters_thinkpool_snapshot.py").exists()
    assert (tests_dir / "kr_thinkpool_snapshot_analysis_summary_support.py").is_file()
    assert (tests_dir / "kr_thinkpool_snapshot_issue_keywords_support.py").is_file()
    assert (tests_dir / "kr_thinkpool_snapshot_payload_support.py").is_file()
    assert (tests_dir / "kr_thinkpool_snapshot_test_support.py").is_file()
    assert (tests_dir / "kr_thinkpool_snapshot_render_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_thinkpool_snapshot_skip_modules.py").is_file()
    assert (tests_dir / "test_kr_adapters_thinkpool_snapshot_links.py").is_file()
    assert (tests_dir / "kr_broker_reports_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_broker_reports.py").is_file()
    assert not (tests_dir / "test_kr_adapters_official_financials.py").exists()
    assert (tests_dir / "kr_symbol_resolution_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_symbol_resolution.py").is_file()
    assert (tests_dir / "kr_disclosures_placeholder_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_disclosures_placeholder.py").is_file()
    assert (tests_dir / "kr_financial_statement_details_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_financial_statement_details.py").is_file()
    assert not (tests_dir / "test_kr_adapters_market_microstructure.py").exists()
    assert (tests_dir / "kr_microstructure_overview_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_microstructure_overview.py").is_file()
    assert not (tests_dir / "test_kr_adapters_microstructure_futureoption.py").exists()
    assert (tests_dir / "kr_microstructure_futureoption_top_payload_support.py").is_file()
    assert (tests_dir / "kr_microstructure_futureoption_futures_payload_support.py").is_file()
    assert (tests_dir / "kr_microstructure_futureoption_response_support.py").is_file()
    assert (tests_dir / "kr_microstructure_futureoption_payload_support.py").is_file()
    assert (tests_dir / "kr_microstructure_futureoption_request_support.py").is_file()
    assert (tests_dir / "kr_microstructure_futureoption_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_microstructure_futureoption_requests.py").is_file()
    assert (tests_dir / "test_kr_adapters_microstructure_futureoption_render.py").is_file()
    assert not (tests_dir / "test_kr_adapters_microstructure_derivatives.py").exists()
    assert (tests_dir / "kr_microstructure_stock_futures_payload_support.py").is_file()
    assert (tests_dir / "kr_microstructure_stock_options_payload_support.py").is_file()
    assert (tests_dir / "kr_microstructure_derivatives_payload_support.py").is_file()
    assert (tests_dir / "kr_microstructure_derivatives_request_support.py").is_file()
    assert (tests_dir / "kr_microstructure_derivatives_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_microstructure_stock_futures.py").is_file()
    assert (tests_dir / "test_kr_adapters_microstructure_stock_options.py").is_file()
    assert not (tests_dir / "kr_short_interest_test_support.py").exists()
    assert not (tests_dir / "kr_short_interest_payload_support.py").exists()
    assert (tests_dir / "kr_short_interest_daily_payload_support.py").is_file()
    assert (tests_dir / "kr_short_interest_loan_payload_support.py").is_file()
    assert (tests_dir / "kr_short_interest_rank_payload_support.py").is_file()
    assert (tests_dir / "kr_short_interest_response_support.py").is_file()
    assert (tests_dir / "kr_short_interest_callback_support.py").is_file()
    assert (tests_dir / "kr_short_interest_request_support.py").is_file()
    assert (tests_dir / "kr_short_interest_render_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_microstructure_short_interest.py").is_file()
    assert not (tests_dir / "test_kr_adapters_date_helpers.py").exists()
    assert (tests_dir / "kr_future_clamp_candidate_dates_support.py").is_file()
    assert (tests_dir / "kr_weekend_rollover_candidate_dates_support.py").is_file()
    assert (tests_dir / "kr_candidate_dates_test_support.py").is_file()
    assert (tests_dir / "test_kr_adapters_future_date_clamp.py").is_file()
    assert (tests_dir / "test_kr_adapters_weekend_rollover.py").is_file()
    assert not (tests_dir / "test_kr_policy_adapters.py").exists()
    assert (tests_dir / "kr_policy_test_support.py").is_file()
    assert (tests_dir / "kr_policy_feed_sections_test_support.py").is_file()
    assert (tests_dir / "kr_policy_skip_ecos_test_support.py").is_file()
    assert (tests_dir / "kr_policy_skip_motie_test_support.py").is_file()
    assert (tests_dir / "kr_policy_secondary_urls_test_support.py").is_file()
    assert not (tests_dir / "test_kr_policy_feed_flags.py").exists()
    assert (tests_dir / "test_kr_policy_feed_sections.py").is_file()
    assert not (tests_dir / "test_kr_policy_include_flags.py").exists()
    assert (tests_dir / "test_kr_policy_skip_ecos.py").is_file()
    assert (tests_dir / "test_kr_policy_skip_motie.py").is_file()
    assert (tests_dir / "test_kr_policy_secondary_urls.py").is_file()
    assert not (tests_dir / "test_kr_toss_adapters.py").exists()
    assert (tests_dir / "kr_toss_export_html_test_support.py").is_file()
    assert (tests_dir / "test_kr_toss_export_html.py").is_file()
    assert (tests_dir / "kr_toss_public_html_fallback_test_support.py").is_file()
    assert (tests_dir / "test_kr_toss_public_html_fallback.py").is_file()
    assert not (tests_dir / "test_kr_toss_deferred_metadata.py").exists()
    assert (tests_dir / "kr_toss_defer_comment_feed_test_support.py").is_file()
    assert (tests_dir / "test_kr_toss_defer_comment_feed.py").is_file()
    assert (tests_dir / "kr_toss_defer_metadata_lookup_test_support.py").is_file()
    assert (tests_dir / "test_kr_toss_defer_metadata_lookup.py").is_file()
    assert (tests_dir / "us_stocktwits_payload_support.py").is_file()
    assert (tests_dir / "us_stocktwits_test_support.py").is_file()
    assert not (tests_dir / "test_us_local_adapters_financials.py").exists()
    assert (tests_dir / "us_financial_statement_fallback_payload_support.py").is_file()
    assert not (tests_dir / "test_us_local_adapters_sec_xbrl_details.py").exists()
    assert not (tests_dir / "us_sec_xbrl_test_support.py").exists()
    assert not (tests_dir / "us_sec_xbrl_fixture_support.py").exists()
    assert (tests_dir / "us_sec_xbrl_revenue_fixture_support.py").is_file()
    assert (tests_dir / "us_sec_xbrl_balance_fixture_support.py").is_file()
    assert (tests_dir / "us_sec_xbrl_cashflow_fixture_support.py").is_file()
    assert (tests_dir / "us_sec_xbrl_balance_cashflow_fixture_support.py").is_file()
    assert (tests_dir / "us_sec_xbrl_facts_payload_support.py").is_file()
    assert (tests_dir / "us_sec_xbrl_request_support.py").is_file()
    assert (tests_dir / "us_sec_xbrl_render_support.py").is_file()
    assert (tests_dir / "test_us_local_adapters_sec_xbrl_revenue_history.py").is_file()
    assert (tests_dir / "test_us_local_adapters_sec_xbrl_balance_cashflow.py").is_file()
    assert not (tests_dir / "test_us_local_adapters_research.py").exists()
    assert not (tests_dir / "test_us_local_adapters_broker_reports.py").exists()
    assert not (tests_dir / "test_us_local_adapters_broker_reports_tables.py").exists()
    assert not (tests_dir / "test_us_local_adapters_broker_reports_index_dates.py").exists()
    assert not (tests_dir / "test_us_local_adapters_market_microstructure.py").exists()
    assert (tests_dir / "us_market_microstructure_overview_test_support.py").is_file()
    assert (tests_dir / "test_us_local_adapters_market_microstructure_overview.py").is_file()
    assert not (tests_dir / "test_us_local_adapters_broker_flow.py").exists()
    assert not (tests_dir / "us_broker_flow_test_support.py").exists()
    assert (tests_dir / "us_broker_flow_frame_support.py").is_file()
    assert (tests_dir / "us_broker_flow_ticker_support.py").is_file()
    assert (tests_dir / "us_broker_flow_request_support.py").is_file()
    assert (tests_dir / "us_broker_flow_render_support.py").is_file()
    assert (tests_dir / "test_us_local_adapters_broker_flow_render.py").is_file()
    assert (tests_dir / "test_us_local_adapters_broker_flow_filtering.py").is_file()
    assert not (tests_dir / "test_us_local_adapters_futureoption_proxy.py").exists()
    assert not (tests_dir / "us_futureoption_proxy_test_support.py").exists()
    for retired in (
        "us_futureoption_proxy_price_payload_support.py",
        "us_futureoption_proxy_detail_payload_support.py",
        "us_futureoption_proxy_trend_payload_support.py",
        "us_futureoption_proxy_payload_support.py",
        "us_futureoption_proxy_response_support.py",
        "us_futureoption_proxy_request_support.py",
        "us_futureoption_proxy_render_support.py",
        "test_us_local_adapters_futureoption_proxy_params.py",
        "test_us_local_adapters_futureoption_proxy_render.py",
        "test_us_local_adapters_futureoption_proxy_roll.py",
    ):
        assert not (tests_dir / retired).exists(), retired
    assert (tests_dir / "test_us_local_adapters_derivatives_context_render.py").is_file()
    assert (tests_dir / "test_us_stocktwits_summary.py").is_file()




def test_context_service_provider_boundary_regressions_are_split_by_adapter_surface():
    tests_dir = ROOT / "apps" / "context-service" / "tests"

    assert not (tests_dir / "test_provider_boundaries.py").exists()
    assert (tests_dir / "provider_boundaries_provider_root_support.py").is_file()
    assert (tests_dir / "provider_boundaries_adapter_root_support.py").is_file()
    assert (tests_dir / "provider_boundaries_root_support.py").is_file()
    assert (tests_dir / "provider_boundaries_provider_read_support.py").is_file()
    assert (tests_dir / "provider_boundaries_adapter_read_support.py").is_file()
    assert (tests_dir / "provider_boundaries_read_support.py").is_file()
    assert (tests_dir / "provider_boundaries_test_support.py").is_file()
    assert (tests_dir / "test_provider_boundaries_provider_wrappers.py").is_file()
    assert (tests_dir / "test_provider_boundaries_us_sources.py").is_file()
    assert not (tests_dir / "test_provider_boundaries_kr_sources.py").exists()
    assert (tests_dir / "test_provider_boundaries_kr_adapter_sources.py").is_file()
    assert (tests_dir / "test_provider_boundaries_kr_policy_toss_sources.py").is_file()
    assert not (tests_dir / "test_provider_boundaries_kr_localization.py").exists()
    assert (tests_dir / "test_provider_boundaries_kr_local_adapters.py").is_file()
    assert (tests_dir / "test_provider_boundaries_kr_research_dart_fallback.py").is_file()
    assert (tests_dir / "test_provider_boundaries_kr_compat_bridge_removed.py").is_file()




def test_context_service_storage_regressions_are_split_by_cache_surface():
    tests_dir = ROOT / "apps" / "context-service" / "tests"

    assert not (tests_dir / "test_storage.py").exists()
    assert (tests_dir / "storage_bundle_payload_support.py").is_file()
    assert (tests_dir / "storage_settings_patch_support.py").is_file()
    assert (tests_dir / "storage_test_support.py").is_file()
    assert (tests_dir / "test_storage_analysis_date.py").is_file()
    assert (tests_dir / "test_storage_scope_isolation.py").is_file()
    assert (tests_dir / "test_storage_build_history.py").is_file()


def test_context_service_tests_never_write_the_compose_runtime_data_volume():
    conftest = (ROOT / "apps" / "context-service" / "tests" / "conftest.py").read_text(
        encoding="utf-8"
    )

    assert normalize_source('tempfile.mkdtemp(prefix="mytradingdesk-context-tests-")', language="python") in normalize_source(conftest, language="python")
    assert normalize_source('os.environ["CONTEXT_SERVICE_DATA_ROOT"] = _TEST_DATA_ROOT', language="python") in normalize_source(conftest, language="python")
    assert normalize_source('atexit.register(shutil.rmtree, _TEST_DATA_ROOT, ignore_errors=True)', language="python") in normalize_source(conftest, language="python")


def test_context_service_data_root_never_falls_back_to_the_source_tree():
    config_source = (
        ROOT / "apps" / "context-service" / "service" / "config.py"
    ).read_text(encoding="utf-8")
    gitignore = (ROOT / ".gitignore").read_text(encoding="utf-8")

    assert "Path.cwd()" not in config_source
    assert 'parent / "docker-compose.yml"' in config_source
    assert normalize_source('parent / "data" / "context-service"', language="python") in normalize_source(config_source, language="python")
    assert '"./data/context-service"' not in config_source
    assert "apps/context-service/data/context-service/" in gitignore




def test_context_service_app_regressions_are_split_by_endpoint_surface():
    tests_dir = ROOT / "apps" / "context-service" / "tests"

    assert not (tests_dir / "test_app.py").exists()
    assert not (tests_dir / "test_app_health_board.py").exists()
    assert (tests_dir / "test_app_health_status.py").is_file()
    assert (tests_dir / "app_health_status_fetch_support.py").is_file()
    assert not (tests_dir / "app_context_warm_disable_support.py").exists()
    assert not (tests_dir / "test_app_health_sources.py").exists()
    assert (tests_dir / "app_health_sources_fetch_support.py").is_file()
    assert (tests_dir / "app_health_sources_test_support.py").is_file()
    assert (tests_dir / "test_app_health_sources_kr.py").is_file()
    assert (tests_dir / "test_app_health_sources_us.py").is_file()
    assert (tests_dir / "test_app_health_profiles.py").is_file()
    assert (tests_dir / "app_health_profiles_test_support.py").is_file()
    assert not (tests_dir / "test_app_health_board_payload.py").exists()
    assert (tests_dir / "app_health_board_env_support.py").is_file()
    assert (tests_dir / "app_health_board_recent_builds_payload_support.py").is_file()
    assert (tests_dir / "app_health_board_recent_builds_support.py").is_file()
    assert (tests_dir / "app_health_board_test_support.py").is_file()
    assert (tests_dir / "app_health_board_fetch_support.py").is_file()
    assert (tests_dir / "test_app_health_board_overview.py").is_file()
    assert (tests_dir / "test_app_health_board_recent_builds.py").is_file()
    assert not (tests_dir / "test_app_cache_refresh.py").exists()
    assert not (tests_dir / "test_app_context_panels.py").exists()
    assert not (tests_dir / "test_app_context_scope_warm.py").exists()
    assert not (tests_dir / "test_app_context_bundle_endpoints.py").exists()
    assert not (tests_dir / "test_app_context_bundle_payload.py").exists()
    assert (tests_dir / "app_context_bundle_market_summary_support.py").is_file()
    assert (tests_dir / "app_context_bundle_panels_support.py").is_file()
    assert (tests_dir / "app_context_bundle_payload_test_support.py").is_file()
    assert (tests_dir / "app_context_bundle_callback_support.py").is_file()
    assert (tests_dir / "app_context_bundle_fetch_support.py").is_file()
    assert (tests_dir / "app_context_bundle_fetch_test_support.py").is_file()
    assert (tests_dir / "test_app_context_bundle_provider_call.py").is_file()
    assert (tests_dir / "test_app_context_bundle_response_payload.py").is_file()
    assert not (tests_dir / "test_app_context_panel_payload.py").exists()
    assert (tests_dir / "app_context_panel_envelope_support.py").is_file()
    assert (tests_dir / "app_context_panel_official_support.py").is_file()
    assert (tests_dir / "app_context_panel_payload_test_support.py").is_file()
    assert (tests_dir / "app_context_panel_bundle_support.py").is_file()
    assert (tests_dir / "app_context_panel_fetch_support.py").is_file()
    assert (tests_dir / "app_context_panel_fetch_test_support.py").is_file()
    assert (tests_dir / "test_app_context_panel_provider_call.py").is_file()
    assert (tests_dir / "test_app_context_panel_response_payload.py").is_file()
    assert not (tests_dir / "test_app_context_source_alias_payload.py").exists()
    assert (tests_dir / "app_context_source_alias_payload_test_support.py").is_file()
    assert (tests_dir / "app_context_source_alias_bundle_support.py").is_file()
    assert (tests_dir / "app_context_source_alias_fetch_support.py").is_file()
    assert (tests_dir / "app_context_source_alias_fetch_test_support.py").is_file()
    assert (tests_dir / "test_app_context_source_alias_provider_call.py").is_file()
    assert (tests_dir / "test_app_context_source_alias_response_payload.py").is_file()
    assert not (tests_dir / "test_app_context_prefetch.py").exists()
    assert (tests_dir / "app_context_prefetch_payload_support.py").is_file()
    assert (tests_dir / "app_context_prefetch_capture_support.py").is_file()
    assert (tests_dir / "app_context_prefetch_bundle_support.py").is_file()
    assert (tests_dir / "app_context_prefetch_fetch_support.py").is_file()
    assert (tests_dir / "app_context_prefetch_test_support.py").is_file()
    assert (tests_dir / "test_app_context_prefetch_provider_call.py").is_file()
    assert (tests_dir / "test_app_context_prefetch_response_payload.py").is_file()
    assert not (tests_dir / "test_app_context_bundle_warm_schedule.py").exists()
    assert not (tests_dir / "app_context_bundle_warm_schedule_payload_support.py").exists()
    assert (tests_dir / "app_context_panel_scope_isolation_payload_support.py").is_file()
    assert not (tests_dir / "app_context_bundle_warm_schedule_capture_support.py").exists()
    assert not (tests_dir / "app_context_bundle_warm_schedule_bundle_support.py").exists()
    assert not (tests_dir / "app_context_bundle_warm_schedule_fetch_support.py").exists()
    assert not (tests_dir / "app_context_bundle_warm_schedule_test_support.py").exists()
    assert (tests_dir / "test_app_context_panel_scope_isolation.py").is_file()
    assert not (tests_dir / "test_app_context_bundle_warm_schedule_force_refresh.py").exists()
    assert not (tests_dir / "test_app_context_financial_panels.py").exists()
    assert not (tests_dir / "test_app_context_financial_statement_format.py").exists()
    assert not (tests_dir / "app_context_financial_statement_payload_support.py").exists()
    assert (tests_dir / "app_context_financial_statement_bundle_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_typed_payload_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_typed_panel_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_legacy_payload_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_legacy_panel_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_http_fetch_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_fetch_support.py").is_file()
    assert (tests_dir / "app_context_financial_statement_test_support.py").is_file()
    assert (tests_dir / "app_context_statement_history_groups_fixture_support.py").is_file()
    assert (tests_dir / "app_context_financial_history_backfill_groups_support.py").is_file()
    assert (tests_dir / "app_context_financial_history_backfill_test_support.py").is_file()
    assert (tests_dir / "test_app_context_statement_format_restore.py").is_file()
    assert (tests_dir / "test_app_context_statement_history_groups.py").is_file()
    assert (tests_dir / "test_app_context_financial_history_backfill.py").is_file()
    assert not (tests_dir / "test_app_context_panel_meta.py").exists()
    assert not (tests_dir / "test_app_context_panel_meta_legacy_cache.py").exists()
    assert (tests_dir / "app_context_panel_meta_payload_support.py").is_file()
    assert (tests_dir / "app_context_panel_meta_bundle_support.py").is_file()
    assert (tests_dir / "app_context_panel_meta_fetch_support.py").is_file()
    assert (tests_dir / "app_context_panel_meta_test_support.py").is_file()
    assert (tests_dir / "test_app_context_panel_meta_backfill.py").is_file()
    assert (tests_dir / "test_app_context_panel_meta_source_labels.py").is_file()
    assert (tests_dir / "test_app_context_panel_meta_report_entries.py").is_file()
    assert (tests_dir / "test_app_context_panel_meta_recompute.py").is_file()
    assert not (tests_dir / "test_app_context_typed_content.py").exists()
    assert (tests_dir / "app_context_typed_content_payload_support.py").is_file()
    assert (tests_dir / "app_context_typed_content_bundle_support.py").is_file()
    assert (tests_dir / "app_context_typed_content_fetch_support.py").is_file()
    assert (tests_dir / "app_context_typed_content_test_support.py").is_file()
    assert (tests_dir / "test_app_context_typed_headlines.py").is_file()
    assert (tests_dir / "test_app_context_typed_filings.py").is_file()
    assert not (tests_dir / "test_app_context_refresh_routes.py").exists()
    assert (tests_dir / "app_context_refresh_bundle_support.py").is_file()
    assert (tests_dir / "app_context_refresh_fetch_support.py").is_file()
    assert (tests_dir / "app_context_refresh_test_support.py").is_file()
    assert (tests_dir / "test_app_context_refresh_force_rebuild.py").is_file()
    assert not (tests_dir / "test_app_context_bundle_scope_alias.py").exists()
    assert (tests_dir / "app_context_bundle_scope_alias_payload_support.py").is_file()
    assert (tests_dir / "app_context_bundle_scope_alias_bundle_support.py").is_file()
    assert (tests_dir / "app_context_bundle_scope_alias_fetch_support.py").is_file()
    assert (tests_dir / "app_context_bundle_scope_alias_test_support.py").is_file()
    assert (tests_dir / "test_app_context_bundle_scope_forwarding.py").is_file()
    assert (tests_dir / "test_app_context_bundle_scope_response.py").is_file()
    assert not (tests_dir / "test_app_context_bundle_cache_aliases.py").exists()
    assert (tests_dir / "app_context_bundle_cache_alias_payload_support.py").is_file()
    assert (tests_dir / "app_context_bundle_cache_alias_storage_support.py").is_file()
    assert (tests_dir / "app_context_bundle_cache_alias_callback_support.py").is_file()
    assert (tests_dir / "app_context_bundle_cache_alias_test_support.py").is_file()
    assert (tests_dir / "app_context_bundle_cache_requested_alias_load_support.py").is_file()
    assert (tests_dir / "app_context_bundle_cache_canonical_key_load_support.py").is_file()
    assert (tests_dir / "app_context_bundle_cache_alias_load_support.py").is_file()
    assert (tests_dir / "test_app_context_bundle_cache_key.py").is_file()
    assert (tests_dir / "test_app_context_requested_alias.py").is_file()
    assert not (tests_dir / "test_app_context_build_history.py").exists()
    assert (tests_dir / "app_context_build_history_overview_support.py").is_file()
    assert (tests_dir / "app_context_build_history_panels_support.py").is_file()
    assert (tests_dir / "app_context_build_history_payload_support.py").is_file()
    assert (tests_dir / "app_context_build_history_append_support.py").is_file()
    assert (tests_dir / "app_context_build_history_bundle_build_support.py").is_file()
    assert (tests_dir / "app_context_build_history_cache_read_support.py").is_file()
    assert (tests_dir / "app_context_build_history_cache_write_support.py").is_file()
    assert (tests_dir / "app_context_build_history_storage_support.py").is_file()
    assert (tests_dir / "app_context_build_history_capture_support.py").is_file()
    assert (tests_dir / "app_context_build_history_test_support.py").is_file()
    assert (tests_dir / "app_context_build_history_load_support.py").is_file()
    assert (tests_dir / "test_app_context_build_history_metadata.py").is_file()
    assert (tests_dir / "test_app_context_build_history_sources.py").is_file()




def test_context_service_statement_history_regressions_are_split_by_table_and_ratio_surface():
    tests_dir = ROOT / "apps" / "context-service" / "tests"

    assert not (tests_dir / "test_statement_history.py").exists()
    assert not (tests_dir / "statement_history_test_support.py").exists()
    assert not (tests_dir / "statement_history_fixture_support.py").exists()
    assert (tests_dir / "statement_history_columns_support.py").is_file()
    assert (tests_dir / "statement_history_metric_index_support.py").is_file()
    assert (tests_dir / "statement_history_frame_fixture_support.py").is_file()
    assert (tests_dir / "statement_history_annual_income_support.py").is_file()
    assert (tests_dir / "statement_history_annual_balance_support.py").is_file()
    assert (tests_dir / "statement_history_annual_cashflow_support.py").is_file()
    assert (tests_dir / "statement_history_annual_frame_support.py").is_file()
    assert (tests_dir / "statement_history_quarterly_income_support.py").is_file()
    assert (tests_dir / "statement_history_quarterly_balance_support.py").is_file()
    assert (tests_dir / "statement_history_quarterly_cashflow_support.py").is_file()
    assert (tests_dir / "statement_history_quarterly_frame_support.py").is_file()
    assert (tests_dir / "statement_history_ticker_stub.py").is_file()
    assert (tests_dir / "statement_history_build_support.py").is_file()
    assert (tests_dir / "test_statement_history_tables.py").is_file()
    assert (tests_dir / "test_statement_history_ratios.py").is_file()




def test_context_service_scope_profile_regressions_are_split_by_market_and_alias_surface():
    tests_dir = ROOT / "apps" / "context-service" / "tests"

    assert not (tests_dir / "test_config.py").exists()
    assert not (tests_dir / "test_config_kr_scope_profiles.py").exists()
    assert (tests_dir / "config_kr_scope_defaults_test_support.py").is_file()
    assert (tests_dir / "test_config_kr_scope_defaults.py").is_file()
    assert (tests_dir / "config_kr_scope_env_override_test_support.py").is_file()
    assert (tests_dir / "test_config_kr_scope_env_override.py").is_file()
    assert not (tests_dir / "test_config_us_scope_profiles.py").exists()
    assert (tests_dir / "config_us_scope_defaults_test_support.py").is_file()
    assert (tests_dir / "test_config_us_scope_defaults.py").is_file()
    assert (tests_dir / "config_us_scope_env_override_test_support.py").is_file()
    assert (tests_dir / "test_config_us_scope_env_override.py").is_file()
    assert (tests_dir / "config_panel_scope_aliases_test_support.py").is_file()
    assert (tests_dir / "test_config_panel_scope_aliases.py").is_file()
    assert not (tests_dir / "test_us_profiles.py").exists()
    assert (tests_dir / "test_us_profile_content_budget.py").is_file()
    assert (tests_dir / "test_us_profile_financial_budget.py").is_file()




def test_context_service_provider_common_keeps_split_contract_and_extractor_boundaries():
    common_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "common.py"
    ).read_text(encoding="utf-8")
    market_cards_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "market_cards.py"
    ).read_text(encoding="utf-8")
    panel_meta_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'market_cards'
               and {('build_market_summary_cards', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(common_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'panel_meta'
               and {('build_panel_meta', None), ('extract_filing_entries', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(common_source)))
    assert "def build_market_summary_cards(" not in common_source
    assert "def build_panel_meta(" not in common_source
    assert "def extract_filing_entries(" not in common_source
    assert "def build_market_summary_cards(" in market_cards_source
    assert "def build_panel_meta(" in panel_meta_source
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'panel_meta_reports'
               and {('extract_filing_entries', None), ('extract_report_entries', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(panel_meta_source)))




def test_context_service_config_delegates_scope_profiles_to_schema_module():
    config_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "config.py"
    ).read_text(encoding="utf-8")
    scope_profiles_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "scope_profiles.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'scope_profiles'
               for node in ast.walk(ast.parse(config_source)))
    assert "get_kr_context_scope_profile" in config_source
    assert "get_us_context_scope_profile" in config_source
    assert "class KrContextScopeProfile" not in config_source
    assert "class UsContextScopeProfile" not in config_source
    assert "class KrContextScopeProfile" in scope_profiles_source
    assert "class UsContextScopeProfile" in scope_profiles_source
    assert "def get_kr_context_scope_profile(" in scope_profiles_source
    assert "def get_us_context_scope_profile(" in scope_profiles_source
    assert "CONTEXT_SERVICE_KR_BUNDLE" in scope_profiles_source
    assert "CONTEXT_SERVICE_US_PANEL" in scope_profiles_source




def test_context_service_panel_meta_keeps_report_and_filing_extractors_split():
    panel_meta_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta.py"
    ).read_text(encoding="utf-8")
    panel_meta_reports_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta_reports.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'panel_meta_reports'
               and {('extract_filing_entries', None), ('extract_report_entries', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(panel_meta_source)))
    assert "def extract_report_entries(" not in panel_meta_source
    assert "def extract_filing_entries(" not in panel_meta_source
    assert "def extract_report_entries(" in panel_meta_reports_source
    assert "def extract_filing_entries(" in panel_meta_reports_source




def test_context_service_panel_meta_keeps_financial_extractors_split():
    panel_meta_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta.py"
    ).read_text(encoding="utf-8")
    panel_meta_financials_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta_financials.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'panel_meta_financials'
               for node in ast.walk(ast.parse(panel_meta_source)))
    assert "def extract_statement_format(" not in panel_meta_source
    assert "def extract_statement_groups(" not in panel_meta_source
    assert "def extract_statement_metrics(" not in panel_meta_source
    assert "def extract_statement_format(" in panel_meta_financials_source
    assert "def extract_statement_groups(" in panel_meta_financials_source
    assert "def extract_statement_metrics(" in panel_meta_financials_source




def test_context_service_panel_meta_keeps_content_extractors_split():
    panel_meta_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta.py"
    ).read_text(encoding="utf-8")
    panel_meta_content_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "panel_meta_content.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'panel_meta_content'
               and {('extract_headline_entries', None), ('extract_community_entries', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(panel_meta_source)))
    assert "def extract_headline_entries(" not in panel_meta_source
    assert "def extract_community_entries(" not in panel_meta_source
    assert "def extract_headline_entries(" in panel_meta_content_source
    assert "def extract_community_entries(" in panel_meta_content_source




def test_context_service_kr_provider_keeps_support_helpers_outside_bundle_builder():
    kr_provider_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "kr.py"
    ).read_text(encoding="utf-8")
    kr_support_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "kr_support.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('kr_support', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(kr_provider_source)))
    assert normalize_source('return kr_support._enrich_kr_report_entries(', language="python") in normalize_source(kr_provider_source, language="python")
    assert normalize_source('return kr_support._derive_kr_company_name(', language="python") in normalize_source(kr_provider_source, language="python")
    assert normalize_source('return kr_support._resolve_company_query(', language="python") in normalize_source(kr_provider_source, language="python")
    assert normalize_source('return kr_support._normalize_kr_context_ticker(', language="python") in normalize_source(kr_provider_source, language="python")
    assert normalize_source('return kr_support._resolve_scope_groups(scope)', language="python") in normalize_source(kr_provider_source, language="python")
    assert "def _enrich_kr_report_entries(" in kr_support_source
    assert "def _derive_kr_company_name(" in kr_support_source
    assert "def _resolve_company_query(" in kr_support_source
    assert "def _normalize_kr_context_ticker(" in kr_support_source
    assert "def _resolve_scope_groups(" in kr_support_source




def test_context_service_kr_provider_delegates_bundle_build_to_builder_module():
    kr_provider_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "kr.py"
    ).read_text(encoding="utf-8")
    kr_builder_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "kr_builder.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'kr_builder'
               and {('build_kr_bundle', 'build_kr_bundle_impl')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(kr_provider_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'kr_task_registry'
               and {('KR_GROUP_TASKS', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(kr_provider_source)))
    assert normalize_source('return build_kr_bundle_impl(', language="python") in normalize_source(kr_provider_source, language="python")
    assert "def build_kr_bundle(" in kr_builder_source
    assert "group_tasks=KR_GROUP_TASKS" in kr_provider_source
    assert normalize_source('parse_simple_headlines_fn=parse_simple_headlines', language="python") in normalize_source(kr_provider_source, language="python")
    assert "from .kr_task_registry import build_kr_named_tasks" in kr_builder_source
    assert "build_kr_named_tasks(" in kr_builder_source




def test_context_service_us_provider_keeps_support_helpers_outside_bundle_builder():
    us_provider_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "us.py"
    ).read_text(encoding="utf-8")
    us_support_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "us_support.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('us_support', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(us_provider_source)))
    assert normalize_source('return us_support._enrich_us_report_entries(', language="python") in normalize_source(us_provider_source, language="python")
    assert normalize_source('return us_support._seven_days_back(analysis_date)', language="python") in normalize_source(us_provider_source, language="python")
    assert normalize_source('return us_support._resolve_scope_groups(scope)', language="python") in normalize_source(us_provider_source, language="python")
    assert normalize_source('return us_support._normalize_us_context_ticker(ticker)', language="python") in normalize_source(us_provider_source, language="python")
    assert normalize_source('return us_support._get_us_financial_statements_block(', language="python") in normalize_source(us_provider_source, language="python")
    assert "def _enrich_us_report_entries(" in us_support_source
    assert "def _seven_days_back(" in us_support_source
    assert "def _resolve_scope_groups(" in us_support_source
    assert "def _normalize_us_context_ticker(" in us_support_source
    assert any(isinstance(node, ast.FunctionDef) and node.name == '_get_us_financial_statements_block'
               for node in ast.walk(ast.parse(us_support_source)))




def test_context_service_us_provider_delegates_bundle_build_to_builder_module():
    us_provider_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "us.py"
    ).read_text(encoding="utf-8")
    us_builder_source = (
        ROOT
        / "apps"
        / "context-service"
        / "service"
        / "providers"
        / "us_builder.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'us_builder'
               and {('build_us_bundle', 'build_us_bundle_impl')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(us_provider_source)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'us_task_registry'
               and {('US_GROUP_TASKS', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(us_provider_source)))
    assert normalize_source('return build_us_bundle_impl(', language="python") in normalize_source(us_provider_source, language="python")
    assert "def build_us_bundle(" in us_builder_source
    assert "group_tasks=US_GROUP_TASKS" in us_provider_source
    assert normalize_source('build_statement_history_groups_fn=build_statement_history_groups', language="python") in normalize_source(us_provider_source, language="python")
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == 'us_task_registry'
               and {('build_us_named_tasks', None)} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(us_builder_source)))
    assert "build_us_named_tasks(" in us_builder_source
