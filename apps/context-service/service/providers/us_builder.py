from __future__ import annotations

from typing import Any, Callable

from .adapters.statement_history import build_growth_change_markdown
from .common import NON_BLOCKING_AUX_TASKS, SourceBlockResult, TaskValue
from .us_task_registry import build_us_named_tasks


def build_us_bundle(
    ticker: str,
    analysis_date: str,
    *,
    scope: str,
    group_tasks: dict[str, set[str]],
    get_settings_fn: Callable[[], Any],
    now_iso_fn: Callable[[], str],
    seven_days_back_fn: Callable[[str], str],
    normalize_ticker_fn: Callable[[str], str],
    resolve_scope_groups_fn: Callable[[str], set[str]],
    get_scope_profile_fn: Callable[[str], Any],
    run_named_tasks_fn: Callable[..., tuple[dict[str, TaskValue], dict[str, Exception], dict[str, int]]],
    resolve_task_output_fn: Callable[[str, str, dict[str, TaskValue], dict[str, Exception]], str],
    resolve_source_block_result_fn: Callable[..., SourceBlockResult],
    get_company_news_fn: Callable[..., str],
    get_global_news_yfinance_fn: Callable[..., str],
    fetch_stocktwits_messages_fn: Callable[..., str],
    fetch_reddit_posts_fn: Callable[..., str],
    get_us_financial_statements_block_fn: Callable[..., str],
    get_official_filing_body_fn: Callable[..., str],
    get_official_note_sections_fn: Callable[..., str],
    get_broker_reports_fn: Callable[..., str],
    fetch_us_macro_regime_fn: Callable[..., str],
    fetch_us_insider_activity_fn: Callable[..., str],
    fetch_us_alt_data_fn: Callable[..., str],
    fetch_prediction_markets_fn: Callable[..., SourceBlockResult],
    prediction_markets_error_result_fn: Callable[[Exception], SourceBlockResult],
    fetch_rate_expectations_fn: Callable[..., SourceBlockResult],
    rate_expectations_error_result_fn: Callable[[Exception], SourceBlockResult],
    get_fundamentals_fn: Callable[..., str],
    get_market_microstructure_overview_fn: Callable[..., str],
    get_technical_indicators_fn: Callable[..., str],
    build_us_markdown_blocks_fn: Callable[..., dict[str, str]],
    build_us_status_bundle_fn: Callable[..., tuple[str, dict[str, str]]],
    build_us_panel_sources_fn: Callable[..., dict[str, list[dict[str, Any]]]],
    build_panel_fn: Callable[..., dict[str, Any]],
    build_statement_history_groups_fn: Callable[..., list[dict[str, Any]]],
    enrich_us_report_entries_fn: Callable[..., dict[str, Any]],
    build_market_summary_cards_fn: Callable[..., list[dict[str, Any]]],
    build_source_descriptor_fn: Callable[..., dict[str, Any]],
    merge_markdown_blocks_fn: Callable[..., str],
) -> dict[str, Any]:
    settings = get_settings_fn()
    generated_at = now_iso_fn()
    start_date = seven_days_back_fn(analysis_date)
    normalized_ticker = normalize_ticker_fn(ticker)
    company_query = normalized_ticker
    included_groups = resolve_scope_groups_fn(scope)
    profile = get_scope_profile_fn(scope)
    enabled_tasks = {
        task_name
        for group_name in included_groups
        for task_name in group_tasks[group_name]
    }
    task_results, task_errors, task_timings_ms = run_named_tasks_fn(
        build_us_named_tasks(
            enabled_tasks=enabled_tasks,
            ticker=ticker,
            start_date=start_date,
            analysis_date=analysis_date,
            profile=profile,
            get_company_news_fn=get_company_news_fn,
            get_global_news_yfinance_fn=get_global_news_yfinance_fn,
            fetch_stocktwits_messages_fn=fetch_stocktwits_messages_fn,
            fetch_reddit_posts_fn=fetch_reddit_posts_fn,
            get_us_financial_statements_block_fn=get_us_financial_statements_block_fn,
            get_official_filing_body_fn=get_official_filing_body_fn,
            get_official_note_sections_fn=get_official_note_sections_fn,
            get_broker_reports_fn=get_broker_reports_fn,
            fetch_us_macro_regime_fn=fetch_us_macro_regime_fn,
            fetch_us_insider_activity_fn=fetch_us_insider_activity_fn,
            fetch_us_alt_data_fn=fetch_us_alt_data_fn,
            fetch_prediction_markets_fn=fetch_prediction_markets_fn,
            fetch_rate_expectations_fn=fetch_rate_expectations_fn,
            get_fundamentals_fn=get_fundamentals_fn,
            get_market_microstructure_overview_fn=get_market_microstructure_overview_fn,
            get_technical_indicators_fn=get_technical_indicators_fn,
        ),
        max_workers=min(max(len(enabled_tasks), 1), 16),
    )

    warnings = [
        f"{name} source failed: {exc}"
        for name, exc in sorted(task_errors.items())
    ]
    blocking_task_errors = {
        name: exc
        for name, exc in task_errors.items()
        if name not in NON_BLOCKING_AUX_TASKS
    }

    company_news_block = resolve_task_output_fn(
        "company_news",
        "company_news",
        task_results,
        task_errors,
    )
    global_news_block = resolve_task_output_fn(
        "global_news",
        "global_news_yfinance",
        task_results,
        task_errors,
    )
    stocktwits_block = resolve_task_output_fn(
        "stocktwits",
        "stocktwits_messages",
        task_results,
        task_errors,
    )
    reddit_block = resolve_task_output_fn(
        "reddit",
        "reddit_posts",
        task_results,
        task_errors,
    )
    official_financial_statement_block = resolve_task_output_fn(
        "financial_statements",
        "financial_statement_details_sec",
        task_results,
        task_errors,
    )
    official_filing_body_block = resolve_task_output_fn(
        "official_filing_body",
        "official_filing_body",
        task_results,
        task_errors,
    )
    official_note_sections_block = resolve_task_output_fn(
        "official_note_sections",
        "official_note_sections",
        task_results,
        task_errors,
    )
    us_macro_regime_block = resolve_task_output_fn(
        "us_macro_regime",
        "us_macro_regime",
        task_results,
        task_errors,
    )
    insider_activity_block = resolve_task_output_fn(
        "insider_activity", "finnhub_insider_activity", task_results, task_errors
    )
    alt_data_block = resolve_task_output_fn(
        "alt_data", "finnhub_alt_data", task_results, task_errors
    )
    prediction_markets = resolve_source_block_result_fn(
        "prediction_markets",
        task_results,
        task_errors,
        on_error=prediction_markets_error_result_fn,
    )
    rate_expectations = resolve_source_block_result_fn(
        "rate_expectations",
        task_results,
        task_errors,
        on_error=rate_expectations_error_result_fn,
    )
    broker_reports_block = resolve_task_output_fn(
        "broker_reports",
        "broker_reports",
        task_results,
        task_errors,
    )
    company_overview_block = resolve_task_output_fn(
        "company_overview",
        "fundamentals",
        task_results,
        task_errors,
    )
    market_microstructure_block = resolve_task_output_fn(
        "market_microstructure",
        "market_microstructure_overview",
        task_results,
        task_errors,
    )
    technical_indicators_block = resolve_task_output_fn(
        "technical_indicators",
        "technical_indicators",
        task_results,
        task_errors,
    )

    markdown_blocks = build_us_markdown_blocks_fn(
        company_news_block=company_news_block,
        global_news_block=global_news_block,
        stocktwits_block=stocktwits_block,
        reddit_block=reddit_block,
        official_filing_body_block=official_filing_body_block,
        official_note_sections_block=official_note_sections_block,
        broker_reports_block=broker_reports_block,
    )
    filings_markdown = markdown_blocks["filings_markdown"]
    reports_markdown = markdown_blocks["reports_markdown"]
    community_markdown = markdown_blocks["community_markdown"]
    headlines_markdown = markdown_blocks["headlines_markdown"]
    bundle_status, source_status = build_us_status_bundle_fn(
        included_groups=included_groups,
        task_errors=blocking_task_errors,
        company_overview_block=company_overview_block,
        company_news_block=company_news_block,
        global_news_block=global_news_block,
        broker_reports_block=broker_reports_block,
        stocktwits_block=stocktwits_block,
        reddit_block=reddit_block,
        official_financial_statement_block=official_financial_statement_block,
        filings_markdown=filings_markdown,
        reports_markdown=reports_markdown,
        community_markdown=community_markdown,
        market_microstructure_block=market_microstructure_block,
    )
    overview_status = source_status["overview"]
    panel_sources = build_us_panel_sources_fn(
        generated_at=generated_at,
        cache_ttl_seconds=settings.bundle_ttl_seconds,
        company_overview_block=company_overview_block,
        official_financial_statement_block=official_financial_statement_block,
        broker_reports_block=broker_reports_block,
        official_filing_body_block=official_filing_body_block,
        official_note_sections_block=official_note_sections_block,
        company_news_block=company_news_block,
        global_news_block=global_news_block,
        stocktwits_block=stocktwits_block,
        reddit_block=reddit_block,
    )

    company_overview_panel = build_panel_fn(
        "종목 개요",
        company_overview_block,
        kind="company_overview",
        status=overview_status,
        sources=panel_sources["company_overview"],
    )
    financials_panel = build_panel_fn(
        "재무제표",
        official_financial_statement_block,
        kind="financials",
        status=source_status["financials"],
        sources=panel_sources["financials"],
    )
    # SEC companyfacts belongs exclusively to the financials group.  Building
    # typed history for a market/news/panel-only request silently broadens the
    # requested source boundary and can consume the SEC outbound gate.
    statement_history_groups = (
        build_statement_history_groups_fn(
            normalized_ticker,
            curr_date=analysis_date,
            market="us",
        )
        if "financials" in included_groups
        else []
    )
    growth_change_blocks = build_growth_change_markdown(statement_history_groups)
    if isinstance(financials_panel.get("meta"), dict):
        financials_panel["meta"]["statement_history_groups"] = statement_history_groups
    broker_reports_panel = build_panel_fn(
        "브로커 코멘터리",
        reports_markdown,
        kind="broker_reports",
        status=source_status["reports"],
        sources=panel_sources["broker_reports"],
    )
    official_filings_panel = build_panel_fn(
        "SEC 원문 / 노트",
        filings_markdown,
        kind="official_filings",
        status=source_status["official"],
        sources=panel_sources["official_filings"],
    )
    headlines_panel = build_panel_fn(
        "헤드라인",
        headlines_markdown,
        kind="headlines",
        status=source_status["news"],
        sources=panel_sources["headlines"],
    )
    community_panel = build_panel_fn(
        "커뮤니티",
        community_markdown,
        kind="community",
        status=source_status["community"],
        sources=panel_sources["community"],
    )
    broker_reports_panel = enrich_us_report_entries_fn(
        broker_reports_panel,
        normalized_ticker=normalized_ticker,
    )

    return {
        "market_summary_cards": build_market_summary_cards_fn(
            "us",
            {
                "official_snapshot_block": "",
                "microstructure_block": market_microstructure_block,
                "orderbook_summary": market_microstructure_block,
                "institutional_flow_summary": market_microstructure_block,
                "short_loan_summary": market_microstructure_block,
                "derivatives_summary": market_microstructure_block,
            },
        ),
        "status": bundle_status,
        "scope": scope,
        "market": "us",
        "ticker": ticker,
        "requested_ticker": ticker,
        "normalized_ticker": normalized_ticker,
        "company_query": company_query,
        "analysis_date": analysis_date,
        "generated_at": generated_at,
        "cache_ttl_seconds": settings.bundle_ttl_seconds,
        "overview": {
            "requested_ticker": ticker,
            "normalized_ticker": normalized_ticker,
            "company_query": company_query,
        },
        "source_status": source_status,
        "source_timings_ms": task_timings_ms,
        "warnings": warnings,
        "analyst_blocks": {
            "market": {
                "official_snapshot_block": "",
                "microstructure_block": market_microstructure_block,
                "orderbook_summary": market_microstructure_block,
                "institutional_flow_summary": (
                    "US listings do not expose Korean-style daily institutional net-flow. "
                    "Institutional ownership is disclosed quarterly via 13F filings, not intraday. "
                    "Use the microstructure and technical-indicator blocks for positioning."
                ),
                "short_loan_summary": (
                    "US short interest is published on a bi-weekly exchange settlement schedule "
                    "(no daily series). Refer to the microstructure and technical-indicator blocks instead."
                ),
                "derivatives_summary": market_microstructure_block,
                "technical_indicators_block": technical_indicators_block,
            },
            "sentiment": {
                "news_block": company_news_block,
                "stocktwits_block": stocktwits_block,
                "reddit_block": reddit_block,
                "sources": [
                    build_source_descriptor_fn(
                        "SEC / official narrative",
                        official_filing_body_block,
                        reliability_tier="High",
                        noise_level="Low",
                        market_relevance="High",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                    build_source_descriptor_fn(
                        "Finnhub / institutional news",
                        company_news_block,
                        reliability_tier="High",
                        noise_level="Low",
                        market_relevance="High",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                    build_source_descriptor_fn(
                        "StockTwits",
                        stocktwits_block,
                        reliability_tier="Medium",
                        noise_level="High",
                        market_relevance="High",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                    build_source_descriptor_fn(
                        "Reddit",
                        reddit_block,
                        reliability_tier="Low",
                        noise_level="High",
                        market_relevance="Medium",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                ],
            },
            "news": {
                "news_block": company_news_block,
                "global_news_block": global_news_block,
                "official_disclosures_block": official_filing_body_block,
                "company_catalysts": merge_markdown_blocks_fn(
                    company_news_block,
                    official_filing_body_block,
                ),
                "sector_catalysts": broker_reports_block,
                "macro_catalysts": global_news_block,
                "broad_risks": global_news_block,
                "us_macro_regime_block": us_macro_regime_block,
                "prediction_markets_block": prediction_markets.block,
                "prediction_markets_status": prediction_markets.status,
                "prediction_markets_fetched_at": prediction_markets.fetched_at,
                "prediction_markets_topics": prediction_markets.metadata.get("topics", {}),
                "rate_expectations_block": rate_expectations.block,
                "rate_expectations_status": rate_expectations.status,
                "rate_expectations_fetched_at": rate_expectations.fetched_at,
                "rate_expectations_metadata": rate_expectations.metadata,
            },
            "fundamentals": {
                "official_company_block": company_overview_block,
                "official_listing_block": "",
                "official_financial_statement_block": official_financial_statement_block,
                "official_report_body_block": official_filing_body_block,
                "official_note_sections_block": official_note_sections_block,
                "broker_reports_block": broker_reports_block,
                "insider_activity_block": insider_activity_block,
                "alt_data_block": alt_data_block,
                "latest_statement_set": official_financial_statement_block,
                "qoq_changes": growth_change_blocks.get("qoq") or official_financial_statement_block,
                "yoy_changes": growth_change_blocks.get("yoy") or official_financial_statement_block,
                "note_highlights": official_note_sections_block,
                "management_commentary": official_filing_body_block,
                "broker_report_digest": broker_reports_block,
                "deep_dive_block": merge_markdown_blocks_fn(
                    official_filing_body_block,
                    official_note_sections_block,
                    broker_reports_block,
                    insider_activity_block,
                    alt_data_block,
                ),
            },
        },
        "panels": {
            "company_overview": company_overview_panel,
            "financials": financials_panel,
            "broker_reports": broker_reports_panel,
            "official_filings": official_filings_panel,
            "headlines": headlines_panel,
            "community": community_panel,
        },
    }
