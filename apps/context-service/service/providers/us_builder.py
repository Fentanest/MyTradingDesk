from __future__ import annotations

from typing import Any, Callable

from .bundle_builder import build_context_bundle
from .common import SourceBlockResult, TaskValue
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
    normalized_ticker = normalize_ticker_fn(ticker)
    company_query = normalized_ticker

    def prepare_tasks(enabled_tasks, profile, start_date):
        return build_us_named_tasks(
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
        )

    def prepare_content(*, settings, generated_at, included_groups, task_results,
                        task_errors, blocking_task_errors, growth_change_blocks):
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

        def enrich_reports(panel, overview_panel):
            return enrich_us_report_entries_fn(panel, normalized_ticker=normalized_ticker)

        return {
            "status": bundle_status,
            "source_status": source_status,
            "overview": {},
            "panel_blocks": {
                "company_overview": company_overview_block,
                "financials": official_financial_statement_block,
                "broker_reports": reports_markdown,
                "official_filings": filings_markdown,
                "headlines": headlines_markdown,
                "community": community_markdown,
            },
            "panel_titles": {"broker_reports": "브로커 코멘터리", "official_filings": "SEC 원문 / 노트"},
            "panel_sources": panel_sources,
            "enrich_reports_fn": enrich_reports,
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
        }

    return build_context_bundle(
        ticker, analysis_date, market="us", scope=scope,
        normalized_ticker=normalized_ticker, company_query=company_query,
        group_tasks=group_tasks, get_settings_fn=get_settings_fn,
        now_iso_fn=now_iso_fn, seven_days_back_fn=seven_days_back_fn,
        resolve_scope_groups_fn=resolve_scope_groups_fn,
        get_scope_profile_fn=get_scope_profile_fn,
        prepare_tasks_fn=prepare_tasks, prepare_content_fn=prepare_content,
        run_named_tasks_fn=run_named_tasks_fn, max_workers=16,
        build_panel_fn=build_panel_fn,
        build_statement_history_groups_fn=build_statement_history_groups_fn,
    )
