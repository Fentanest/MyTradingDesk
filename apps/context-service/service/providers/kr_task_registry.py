from __future__ import annotations

from typing import Any, Callable

from .common import TaskReturn


KR_GROUP_TASKS: dict[str, set[str]] = {
    "overview": {"company_overview", "listing_info"},
    "news": {
        "domestic_media",
        "global_wire_news",
        "policy_feed",
        "insider_activity",
        "thinkpool_signal",
        "us_macro_linkage",
        "prediction_markets",
        "rate_expectations",
    },
    "community": {"naver_discussion", "thinkpool_discussion", "toss_community"},
    "official": {"official_disclosures", "official_report_body", "official_note_sections"},
    "financials": {"financial_statements"},
    "reports": {"thinkpool_signal", "broker_reports", "earnings_call"},
    "market": {
        "market_snapshot",
        "market_microstructure",
        "technical_indicators",
        "index_context",
    },
}


def build_kr_named_tasks(
    *,
    enabled_tasks: set[str],
    normalized_ticker: str,
    toss_company_query: str,
    start_date: str,
    analysis_date: str,
    scope: str,
    profile: Any,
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
    fetch_prediction_markets_fn: Callable[..., TaskReturn],
    fetch_rate_expectations_fn: Callable[..., TaskReturn],
) -> dict[str, Callable[[], TaskReturn]]:
    return {
        name: task
        for name, task in {
            "domestic_media": lambda: fetch_naver_finance_company_news_fn(
                normalized_ticker,
                start_date,
                analysis_date,
                limit=profile.domestic_news_limit,
                body_fetch_limit=profile.domestic_news_body_limit,
                list_timeout_seconds=profile.domestic_news_list_timeout_seconds,
            ),
            # 국내 매체와 병합하지 않고 별도 블록으로 실어 두 소스의 논조 차이가
            # 그대로 보이게 한다.
            "global_wire_news": lambda: fetch_global_wire_news_fn(
                normalized_ticker,
                start_date,
                analysis_date,
                limit=profile.global_wire_limit,
            ),
            # 업종 지수를 붙이려면 KSIC 업종코드가 필요한데 태스크들은 병렬로
            # 돌아 순서를 못 준다. 그래서 이 태스크가 직접 해석한다 — DART corp
            # code 매핑이 디스크 캐시라 회사개요 태스크와 겹쳐도 비용이 거의 없다.
            "index_context": lambda: fetch_kr_index_context_fn(
                normalized_ticker,
                analysis_date,
                industry_code=get_industry_code_dart_fn(normalized_ticker),
            ),
            "naver_discussion": lambda: fetch_naver_stock_discussion_fn(
                normalized_ticker,
                limit=profile.discussion_limit,
            ),
            "thinkpool_discussion": lambda: fetch_thinkpool_stock_discussion_fn(
                normalized_ticker,
                limit=profile.discussion_limit,
                detail_limit=profile.thinkpool_discussion_detail_limit,
            ),
            "thinkpool_signal": lambda: fetch_thinkpool_issue_news_report_snapshot_fn(
                normalized_ticker,
                headline_limit=profile.thinkpool_headline_limit,
                module_limit=profile.thinkpool_module_limit,
                include_modules=profile.thinkpool_include_modules,
            ),
            "toss_community": lambda: fetch_toss_stock_community_fn(
                normalized_ticker,
                toss_company_query,
                limit=profile.toss_limit,
                total_budget_seconds=profile.toss_total_budget_seconds,
                step_timeout_seconds=profile.toss_step_timeout_seconds,
                allow_public_html_fallback=profile.toss_allow_public_html_fallback,
                defer_comment_feed=profile.toss_defer_comment_feed,
                defer_metadata_lookup=profile.toss_defer_metadata_lookup,
            ),
            "official_disclosures": lambda: get_recent_disclosures_dart_fn(
                normalized_ticker,
                start_date,
                analysis_date,
            ),
            "policy_feed": lambda: fetch_korean_policy_feeds_fn(
                analysis_date,
                limit_per_source=profile.policy_limit_per_source,
                include_ecos=profile.policy_include_ecos,
                include_motie=profile.policy_include_motie,
                source_timeout_seconds=profile.policy_source_timeout_seconds,
                allow_secondary_urls=profile.policy_allow_secondary_urls,
            ),
            # 미국 매크로(FRED) ↔ 국장 지표(KOSPI/KOSDAQ/USDKRW/국고채)를 같은 날짜축에
            # 정렬해 상관·베타·민감도까지 계산한 블록. news 애널리스트가 이 수치로부터
            # 현재 국면의 국장 파급을 추론한다.
            "us_macro_linkage": lambda: fetch_us_kr_macro_linkage_fn(
                analysis_date=analysis_date,
                look_back_days=profile.us_macro_linkage_look_back_days,
                rolling_window=profile.us_macro_linkage_rolling_window,
                max_table_rows=profile.us_macro_linkage_max_rows,
                timeout_seconds=profile.us_macro_linkage_timeout_seconds,
            ),
            "prediction_markets": lambda: fetch_prediction_markets_fn("kr", analysis_date),
            "rate_expectations": lambda: fetch_rate_expectations_fn("kr", analysis_date),
            "insider_activity": lambda: get_normalized_insider_activity_dart_fn(
                normalized_ticker,
                analysis_date,
                max_items=profile.insider_max_items,
                include_major_shareholders=profile.insider_include_major_shareholders,
                request_timeout_seconds=profile.insider_activity_timeout_seconds,
            ),
            "company_overview": lambda: get_company_overview_dart_fn(
                normalized_ticker,
                analysis_date,
            ),
            "listing_info": lambda: get_listing_info_krx_fn(normalized_ticker, analysis_date),
            "financial_statements": lambda: get_financial_statement_details_dart_fn(
                normalized_ticker,
                analysis_date,
            ),
            "official_report_body": lambda: get_recent_periodic_report_body_dart_fn(
                normalized_ticker,
                analysis_date,
                max_headings=profile.report_body_max_headings,
                max_paragraphs=profile.report_body_max_paragraphs,
            ),
            "official_note_sections": lambda: get_prioritized_note_sections_dart_fn(
                normalized_ticker,
                analysis_date,
                max_sections=profile.note_sections_max_sections,
                max_paragraphs=profile.note_sections_max_paragraphs,
            ),
            "broker_reports": lambda: get_broker_reports_fn(
                normalized_ticker,
                analysis_date,
                limit=profile.broker_report_limit,
                pdf_excerpt_limit=profile.broker_pdf_excerpt_limit,
            ),
            "earnings_call": lambda: get_earnings_call_transcript_fn(
                normalized_ticker,
                analysis_date,
                include_fallback_body=profile.earnings_call_include_fallback_body,
                fallback_max_headings=profile.earnings_call_max_headings,
                fallback_max_paragraphs=profile.earnings_call_max_paragraphs,
            ),
            "market_snapshot": lambda: get_market_snapshot_krx_fn(
                normalized_ticker,
                analysis_date,
                candidate_limit=profile.market_snapshot_candidate_limit,
                request_timeout_seconds=profile.market_snapshot_timeout_seconds,
            )
            if scope != "bundle"
            else get_domestic_price_snapshot_ls_fn(
                normalized_ticker,
                analysis_date,
            ),
            "market_microstructure": lambda: get_market_microstructure_overview_fn(
                normalized_ticker,
                analysis_date,
                timeout_seconds=profile.market_microstructure_timeout_seconds,
            ),
            "technical_indicators": lambda: get_kr_technical_indicators_fn(
                normalized_ticker,
                analysis_date,
            ),
        }.items()
        if name in enabled_tasks
    }
