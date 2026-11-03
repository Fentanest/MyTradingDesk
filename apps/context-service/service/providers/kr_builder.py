from __future__ import annotations

from typing import Any, Callable
import re

from .adapters.kr_microstructure import (
    DERIVATIVES_HEADINGS,
    ORDER_BOOK_HEADING,
    SHORT_LOAN_HEADINGS,
    select_microstructure_sections,
)
from .adapters.statement_history import build_growth_change_markdown
from .common import NON_BLOCKING_AUX_TASKS, SourceBlockResult, TaskValue
from .kr_task_registry import build_kr_named_tasks


def _thinkpool_headlines(markdown: str) -> str:
    """Use the collected news section, excluding summary and analysis modules."""
    marker = "### Recent ThinkPool headlines"
    if marker not in markdown:
        return ""
    news = markdown.split(marker, 1)[1].split("### ThinkPool analysis modules", 1)[0]
    # Preserve the provider's date text; do not infer a year for MM/DD.
    return re.sub(r"(?m)^(### .+)$", r"\1\n- Source: ThinkPool", news).strip()


def build_kr_bundle(
    ticker: str,
    analysis_date: str,
    *,
    scope: str,
    group_tasks: dict[str, set[str]],
    get_settings_fn: Callable[[], Any],
    now_iso_fn: Callable[[], str],
    seven_days_back_fn: Callable[[str], str],
    normalize_ticker_fn: Callable[[str, str], str],
    resolve_scope_groups_fn: Callable[[str], set[str]],
    get_scope_profile_fn: Callable[[str], Any],
    resolve_company_query_fn: Callable[[str], str],
    run_named_tasks_fn: Callable[..., tuple[dict[str, TaskValue], dict[str, Exception], dict[str, int]]],
    resolve_task_output_fn: Callable[[str, str, dict[str, TaskValue], dict[str, Exception]], str],
    resolve_source_block_result_fn: Callable[..., SourceBlockResult],
    parse_simple_headlines_fn: Callable[[str], list[str]],
    fetch_naver_finance_company_news_fn: Callable[..., str],
    fetch_global_wire_news_fn: Callable[..., str],
    fetch_naver_stock_discussion_fn: Callable[..., str],
    fetch_thinkpool_stock_discussion_fn: Callable[..., str],
    fetch_thinkpool_issue_news_report_snapshot_fn: Callable[..., str],
    fetch_toss_stock_community_fn: Callable[..., str],
    get_recent_disclosures_dart_fn: Callable[..., str],
    fetch_korean_policy_feeds_fn: Callable[..., str],
    fetch_us_kr_macro_linkage_fn: Callable[..., str],
    get_normalized_insider_activity_dart_fn: Callable[..., str],
    get_company_overview_dart_fn: Callable[..., str],
    get_listing_info_krx_fn: Callable[..., str],
    get_financial_statement_details_dart_fn: Callable[..., str],
    get_recent_periodic_report_body_dart_fn: Callable[..., str],
    get_prioritized_note_sections_dart_fn: Callable[..., str],
    get_broker_reports_fn: Callable[..., str],
    get_earnings_call_transcript_fn: Callable[..., str],
    get_market_snapshot_krx_fn: Callable[..., str],
    get_domestic_price_snapshot_ls_fn: Callable[..., str],
    get_market_microstructure_overview_fn: Callable[..., str],
    get_kr_technical_indicators_fn: Callable[..., str],
    fetch_kr_index_context_fn: Callable[..., str],
    get_industry_code_dart_fn: Callable[..., str | None],
    fetch_prediction_markets_fn: Callable[..., SourceBlockResult],
    prediction_markets_error_result_fn: Callable[[Exception], SourceBlockResult],
    fetch_rate_expectations_fn: Callable[..., SourceBlockResult],
    rate_expectations_error_result_fn: Callable[[Exception], SourceBlockResult],
    build_kr_markdown_blocks_fn: Callable[..., dict[str, str]],
    build_kr_status_bundle_fn: Callable[..., tuple[str, dict[str, str]]],
    build_kr_panel_sources_fn: Callable[..., dict[str, list[dict[str, Any]]]],
    build_panel_fn: Callable[..., dict[str, Any]],
    build_statement_history_groups_fn: Callable[..., list[dict[str, Any]]],
    enrich_kr_report_entries_fn: Callable[..., dict[str, Any]],
    derive_kr_company_name_fn: Callable[..., str],
    build_market_summary_cards_fn: Callable[..., list[dict[str, Any]]],
    build_source_descriptor_fn: Callable[..., dict[str, Any]],
    merge_markdown_blocks_fn: Callable[..., str],
) -> dict[str, Any]:
    settings = get_settings_fn()
    generated_at = now_iso_fn()
    start_date = seven_days_back_fn(analysis_date)
    normalized_ticker = normalize_ticker_fn(ticker, analysis_date)
    company_query = normalized_ticker
    included_groups = resolve_scope_groups_fn(scope)
    profile = get_scope_profile_fn(scope)
    # 회사명 조회는 yfinance `.info` 호출(실측 0.4~1.2초)이고, Toss 는 이 값을
    # 표시용 토픽 라벨로만 쓴다(subject id 는 티커에서 만든다). 그래서 수집 여부와
    # 라벨 조회를 별도 플래그로 가른다 — 번들은 라벨을 포기하고 게시물을 받는다.
    toss_company_query = (
        resolve_company_query_fn(normalized_ticker)
        if profile.toss_resolve_company_query
        else ""
    )
    enabled_tasks = {
        task_name
        for group_name in included_groups
        for task_name in group_tasks[group_name]
    }
    task_results, task_errors, task_timings_ms = run_named_tasks_fn(
        build_kr_named_tasks(
            enabled_tasks=enabled_tasks,
            normalized_ticker=normalized_ticker,
            toss_company_query=toss_company_query,
            start_date=start_date,
            analysis_date=analysis_date,
            scope=scope,
            profile=profile,
            fetch_naver_finance_company_news_fn=fetch_naver_finance_company_news_fn,
            fetch_global_wire_news_fn=fetch_global_wire_news_fn,
            fetch_naver_stock_discussion_fn=fetch_naver_stock_discussion_fn,
            fetch_thinkpool_stock_discussion_fn=fetch_thinkpool_stock_discussion_fn,
            fetch_thinkpool_issue_news_report_snapshot_fn=fetch_thinkpool_issue_news_report_snapshot_fn,
            fetch_toss_stock_community_fn=fetch_toss_stock_community_fn,
            get_recent_disclosures_dart_fn=get_recent_disclosures_dart_fn,
            fetch_korean_policy_feeds_fn=fetch_korean_policy_feeds_fn,
            fetch_us_kr_macro_linkage_fn=fetch_us_kr_macro_linkage_fn,
            get_normalized_insider_activity_dart_fn=get_normalized_insider_activity_dart_fn,
            get_company_overview_dart_fn=get_company_overview_dart_fn,
            get_listing_info_krx_fn=get_listing_info_krx_fn,
            get_financial_statement_details_dart_fn=get_financial_statement_details_dart_fn,
            get_recent_periodic_report_body_dart_fn=get_recent_periodic_report_body_dart_fn,
            get_prioritized_note_sections_dart_fn=get_prioritized_note_sections_dart_fn,
            get_broker_reports_fn=get_broker_reports_fn,
            get_earnings_call_transcript_fn=get_earnings_call_transcript_fn,
            get_market_snapshot_krx_fn=get_market_snapshot_krx_fn,
            get_domestic_price_snapshot_ls_fn=get_domestic_price_snapshot_ls_fn,
            get_market_microstructure_overview_fn=get_market_microstructure_overview_fn,
            get_kr_technical_indicators_fn=get_kr_technical_indicators_fn,
            fetch_kr_index_context_fn=fetch_kr_index_context_fn,
            get_industry_code_dart_fn=get_industry_code_dart_fn,
            fetch_prediction_markets_fn=fetch_prediction_markets_fn,
            fetch_rate_expectations_fn=fetch_rate_expectations_fn,
        ),
        max_workers=min(max(len(enabled_tasks), 1), 24),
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

    domestic_media_block = resolve_task_output_fn(
        "domestic_media",
        "naver_finance_company_news",
        task_results,
        task_errors,
    )
    index_context_block = resolve_task_output_fn(
        "index_context",
        "krx_index_context",
        task_results,
        task_errors,
    )
    global_wire_news_block = resolve_task_output_fn(
        "global_wire_news",
        "yahoo_global_wire_news",
        task_results,
        task_errors,
    )
    naver_discussion_block = resolve_task_output_fn(
        "naver_discussion",
        "naver_stock_discussion",
        task_results,
        task_errors,
    )
    thinkpool_discussion_block = resolve_task_output_fn(
        "thinkpool_discussion",
        "thinkpool_stock_discussion",
        task_results,
        task_errors,
    )
    thinkpool_signal_block = resolve_task_output_fn(
        "thinkpool_signal",
        "thinkpool_issue_news_report_snapshot",
        task_results,
        task_errors,
    )
    toss_community_block = resolve_task_output_fn(
        "toss_community",
        "toss_stock_community",
        task_results,
        task_errors,
    )
    official_disclosures_block = resolve_task_output_fn(
        "official_disclosures",
        "recent_disclosures_dart",
        task_results,
        task_errors,
    )
    policy_feed_block = resolve_task_output_fn(
        "policy_feed",
        "korean_policy_feeds",
        task_results,
        task_errors,
    )
    us_macro_linkage_block = resolve_task_output_fn(
        "us_macro_linkage",
        "us_kr_macro_linkage",
        task_results,
        task_errors,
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
    insider_activity_block = resolve_task_output_fn(
        "insider_activity",
        "normalized_insider_activity_dart",
        task_results,
        task_errors,
    )
    company_overview_block = resolve_task_output_fn(
        "company_overview",
        "company_overview_dart",
        task_results,
        task_errors,
    )
    listing_info_block = resolve_task_output_fn(
        "listing_info",
        "listing_info_krx",
        task_results,
        task_errors,
    )
    official_financial_statement_block = resolve_task_output_fn(
        "financial_statements",
        "financial_statement_details_dart",
        task_results,
        task_errors,
    )
    official_report_body_block = resolve_task_output_fn(
        "official_report_body",
        "recent_periodic_report_body_dart",
        task_results,
        task_errors,
    )
    official_note_sections_block = resolve_task_output_fn(
        "official_note_sections",
        "prioritized_note_sections_dart",
        task_results,
        task_errors,
    )
    broker_reports_block = resolve_task_output_fn(
        "broker_reports",
        "broker_reports",
        task_results,
        task_errors,
    )
    earnings_call_block = resolve_task_output_fn(
        "earnings_call",
        "earnings_call_transcript",
        task_results,
        task_errors,
    )
    market_snapshot_block = resolve_task_output_fn(
        "market_snapshot",
        "market_snapshot_krx",
        task_results,
        task_errors,
    )
    market_microstructure_block = resolve_task_output_fn(
        "market_microstructure",
        "market_microstructure_overview",
        task_results,
        task_errors,
    )
    # short/loan은 microstructure fan-out에서 이미 같은 종목을 조회한다. 별도 태스크로
    # 다시 호출하지 않고 그 1회 결과의 섹션을 분리해 카드와 프롬프트가 공유한다.
    short_loan_block = select_microstructure_sections(
        market_microstructure_block,
        include=SHORT_LOAN_HEADINGS,
    )
    technical_indicators_block = resolve_task_output_fn(
        "technical_indicators",
        "technical_indicators",
        task_results,
        task_errors,
    )

    markdown_blocks = build_kr_markdown_blocks_fn(
        company_overview_block=company_overview_block,
        listing_info_block=listing_info_block,
        official_disclosures_block=official_disclosures_block,
        official_report_body_block=official_report_body_block,
        official_note_sections_block=official_note_sections_block,
        thinkpool_signal_block=thinkpool_signal_block,
        broker_reports_block=broker_reports_block,
        earnings_call_block=earnings_call_block,
        official_financial_statement_block=official_financial_statement_block,
        naver_discussion_block=naver_discussion_block,
        thinkpool_discussion_block=thinkpool_discussion_block,
        toss_community_block=toss_community_block,
    )
    filings_markdown = markdown_blocks["filings_markdown"]
    reports_markdown = markdown_blocks["reports_markdown"]
    overview_markdown = markdown_blocks["overview_markdown"]
    financials_markdown = markdown_blocks["financials_markdown"]
    community_markdown = markdown_blocks["community_markdown"]
    bundle_status, source_status = build_kr_status_bundle_fn(
        included_groups=included_groups,
        task_errors=blocking_task_errors,
        company_overview_block=company_overview_block,
        listing_info_block=listing_info_block,
        domestic_media_block=domestic_media_block,
        global_wire_news_block=global_wire_news_block,
        policy_feed_block=policy_feed_block,
        insider_activity_block=insider_activity_block,
        thinkpool_signal_block=thinkpool_signal_block,
        naver_discussion_block=naver_discussion_block,
        thinkpool_discussion_block=thinkpool_discussion_block,
        toss_community_block=toss_community_block,
        filings_markdown=filings_markdown,
        financials_markdown=financials_markdown,
        reports_markdown=reports_markdown,
        market_snapshot_block=market_snapshot_block,
        short_loan_block=short_loan_block,
        market_microstructure_block=market_microstructure_block,
        index_context_block=index_context_block,
    )
    overview_status = source_status["overview"]
    panel_sources = build_kr_panel_sources_fn(
        generated_at=generated_at,
        cache_ttl_seconds=settings.bundle_ttl_seconds,
        company_overview_block=company_overview_block,
        listing_info_block=listing_info_block,
        official_financial_statement_block=official_financial_statement_block,
        thinkpool_signal_block=thinkpool_signal_block,
        broker_reports_block=broker_reports_block,
        earnings_call_block=earnings_call_block,
        official_disclosures_block=official_disclosures_block,
        official_report_body_block=official_report_body_block,
        official_note_sections_block=official_note_sections_block,
        domestic_media_block=domestic_media_block,
        global_wire_news_block=global_wire_news_block,
        policy_feed_block=policy_feed_block,
        insider_activity_block=insider_activity_block,
        naver_discussion_block=naver_discussion_block,
        thinkpool_discussion_block=thinkpool_discussion_block,
        toss_community_block=toss_community_block,
    )

    company_overview_panel = build_panel_fn(
        "종목 개요",
        overview_markdown,
        kind="company_overview",
        status=overview_status,
        sources=panel_sources["company_overview"],
    )
    financials_panel = build_panel_fn(
        "재무제표",
        financials_markdown,
        kind="financials",
        status=source_status["financials"],
        sources=panel_sources["financials"],
    )
    statement_history_groups = build_statement_history_groups_fn(
        normalized_ticker,
        curr_date=analysis_date,
        market="kr",
    )
    growth_change_blocks = build_growth_change_markdown(statement_history_groups)
    if isinstance(financials_panel.get("meta"), dict):
        financials_panel["meta"]["statement_history_groups"] = statement_history_groups
    broker_reports_panel = build_panel_fn(
        "증권사 리포트",
        reports_markdown,
        kind="broker_reports",
        status=source_status["reports"],
        sources=panel_sources["broker_reports"],
    )
    official_filings_panel = build_panel_fn(
        "공시 / 원문",
        filings_markdown,
        kind="official_filings",
        status=source_status["official"],
        sources=panel_sources["official_filings"],
    )
    headlines_panel = build_panel_fn(
        "헤드라인",
        # 패널은 데스크 표시용이라 국내 매체와 와이어를 함께 보여준다. 애널리스트
        # 블록 쪽은 논조 대비를 살리려고 분리한 채 두는 것과 목적이 다르다.
        merge_markdown_blocks_fn(
            domestic_media_block, global_wire_news_block,
            _thinkpool_headlines(thinkpool_signal_block),
        ),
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
    report_entries = broker_reports_panel.get("meta", {}).get("report_entries", [])
    default_company_name = ""
    if isinstance(report_entries, list) and report_entries:
        default_company_name = derive_kr_company_name_fn(
            normalized_ticker=normalized_ticker,
            analysis_date=analysis_date,
            company_overview_panel=company_overview_panel,
        )
    broker_reports_panel = enrich_kr_report_entries_fn(
        broker_reports_panel,
        normalized_ticker=normalized_ticker,
        default_company_name=default_company_name,
    )

    return {
        "market_summary_cards": build_market_summary_cards_fn(
            "kr",
            {
                "official_snapshot_block": market_snapshot_block,
                "microstructure_block": market_microstructure_block,
                "orderbook_summary": market_microstructure_block,
                "institutional_flow_summary": market_snapshot_block,
                "short_loan_summary": short_loan_block,
                "derivatives_summary": market_microstructure_block,
            },
        ),
        "status": bundle_status,
        "scope": scope,
        "market": "kr",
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
            "headline_items": parse_simple_headlines_fn(thinkpool_signal_block),
        },
        "source_status": source_status,
        "source_timings_ms": task_timings_ms,
        "warnings": warnings,
        "analyst_blocks": {
            # 애널리스트용 market 블록은 데스크 카드와 달리 재조립한다.
            # (1) 10단계 호가창 제외 — 분석 런은 수십 분이 걸려 결정 시점에는
            #     이미 낡은 스냅샷이고, 장 시작 전 실행이면 전 레벨이 0으로 와서
            #     "데이터 부재"로 신뢰도만 깎는다. 데스크 카드에는 그대로 남긴다.
            # (2) microstructure / orderbook / derivatives 가 **같은 병합 문자열**을
            #     가리켜 프롬프트에 동일 블록이 3번 실리던 중복을 섹션 단위로 분리.
            "market": {
                "official_snapshot_block": market_snapshot_block,
                "microstructure_block": select_microstructure_sections(
                    market_microstructure_block,
                    exclude=(ORDER_BOOK_HEADING,) + DERIVATIVES_HEADINGS + SHORT_LOAN_HEADINGS,
                ),
                "institutional_flow_summary": market_snapshot_block,
                "short_loan_summary": short_loan_block,
                "derivatives_summary": select_microstructure_sections(
                    market_microstructure_block,
                    include=DERIVATIVES_HEADINGS,
                ),
                "technical_indicators_block": technical_indicators_block,
                # 벤치마크/업종 지수가 없으면 애널리스트는 종목 급락이 시장 전체
                # 때문인지 종목 고유 악재인지 가를 수 없어 매번 신뢰도를 깎았다.
                "index_context_block": index_context_block,
            },
            "sentiment": {
                "news_block": domestic_media_block,
                "domestic_media_block": domestic_media_block,
                # 심리 분석가야말로 이 블록이 필요하다. 실측 런에서 국내 매체만
                # 보고는 ADR -18% 를 설명하지 못해 종토방 3건으로 "sell the news"
                # 를 추정해야 했는데, 그 근거가 해외 와이어에 그대로 있었다.
                "global_wire_news_block": global_wire_news_block,
                "naver_discussion_block": naver_discussion_block,
                "thinkpool_discussion_block": thinkpool_discussion_block,
                "thinkpool_signal_block": thinkpool_signal_block,
                "toss_community_block": toss_community_block,
                "official_disclosures_block": official_disclosures_block,
                "sources": [
                    build_source_descriptor_fn(
                        "OpenDART 공시",
                        official_disclosures_block,
                        reliability_tier="High",
                        noise_level="Low",
                        market_relevance="High",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                    build_source_descriptor_fn(
                        "Naver 종토방",
                        naver_discussion_block,
                        reliability_tier="Medium",
                        noise_level="High",
                        market_relevance="High",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                    build_source_descriptor_fn(
                        "ThinkPool 구조화 시그널",
                        thinkpool_signal_block,
                        reliability_tier="Medium",
                        noise_level="Medium",
                        market_relevance="High",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                    build_source_descriptor_fn(
                        "Toss 커뮤니티",
                        toss_community_block,
                        reliability_tier="Low",
                        noise_level="High",
                        market_relevance="Medium",
                        last_refresh_at=generated_at,
                        cache_ttl_seconds=settings.bundle_ttl_seconds,
                    ),
                ],
            },
            "news": {
                "news_block": domestic_media_block,
                "domestic_media_block": domestic_media_block,
                # 국내 매체와 병합하지 않는다. 두 소스가 같은 실적을 정반대로
                # 프레이밍하는 일이 실제로 있고(국내 "사상 최대" vs 로이터
                # "misses forecasts"), 합치면 그 대비가 사라진다.
                "global_wire_news_block": global_wire_news_block,
                "official_disclosures_block": official_disclosures_block,
                "policy_feed_block": policy_feed_block,
                "us_macro_linkage_block": us_macro_linkage_block,
                "prediction_markets_block": prediction_markets.block,
                "prediction_markets_status": prediction_markets.status,
                "prediction_markets_fetched_at": prediction_markets.fetched_at,
                "prediction_markets_topics": prediction_markets.metadata.get("topics", {}),
                "rate_expectations_block": rate_expectations.block,
                "rate_expectations_status": rate_expectations.status,
                "rate_expectations_fetched_at": rate_expectations.fetched_at,
                "rate_expectations_metadata": rate_expectations.metadata,
                "insider_activity_block": insider_activity_block,
                "thinkpool_signal_block": thinkpool_signal_block,
                "company_catalysts": merge_markdown_blocks_fn(
                    official_disclosures_block,
                    domestic_media_block,
                    global_wire_news_block,
                ),
                "sector_catalysts": thinkpool_signal_block,
                # 국내 정책 피드 + 미국 매크로→국장 연동 계량치를 함께 준다.
                # 링키지 블록은 news_analyst 가 전용 섹션으로 따로 인쇄한다.
                # 여기에 합치면 같은 표·통계가 한 프롬프트에 두 번 실려 토큰을
                # 낭비하고, 규칙 7~11 이 가리키는 대상도 모호해진다.
                "macro_catalysts": policy_feed_block,
                "broad_risks": merge_markdown_blocks_fn(
                    insider_activity_block,
                    policy_feed_block,
                ),
            },
            "fundamentals": {
                "official_company_block": company_overview_block,
                "official_listing_block": listing_info_block,
                "official_financial_statement_block": official_financial_statement_block,
                "official_report_body_block": official_report_body_block,
                "official_note_sections_block": official_note_sections_block,
                "broker_reports_block": broker_reports_block,
                "earnings_call_block": earnings_call_block,
                "latest_statement_set": official_financial_statement_block,
                "qoq_changes": growth_change_blocks.get("qoq") or official_financial_statement_block,
                "yoy_changes": growth_change_blocks.get("yoy") or official_financial_statement_block,
                "note_highlights": official_note_sections_block,
                "management_commentary": merge_markdown_blocks_fn(
                    official_report_body_block,
                    earnings_call_block,
                ),
                "broker_report_digest": broker_reports_block,
                "deep_dive_block": merge_markdown_blocks_fn(
                    official_report_body_block,
                    official_note_sections_block,
                    earnings_call_block,
                    broker_reports_block,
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
