from __future__ import annotations

from pathlib import Path

import yaml

from .conftest import normalize_source
import ast

ROOT = Path(__file__).resolve().parents[2]


def test_tradingagents_korea_sources_delegates_naver_helpers_to_split_module():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    naver_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_naver.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_naver', '_korea_sources_naver')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_korea_sources_naver.fetch_naver_finance_company_news(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_naver.fetch_naver_stock_discussion(', language="python") in normalize_source(korea_sources, language="python")
    assert "def _extract_naver_mobile_link(" not in korea_sources
    assert "def _extract_naver_news_body(" not in korea_sources
    assert "def _find_naver_discussion_payload(" not in korea_sources
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'fetch_naver_finance_company_news'
               for node in ast.walk(ast.parse(naver_sources)))
    assert "def fetch_naver_stock_discussion(" in naver_sources
    assert "def _extract_naver_mobile_link(" in naver_sources
    assert "def _extract_naver_news_body(" in naver_sources
    assert any(isinstance(node, ast.FunctionDef) and node.name == '_find_naver_discussion_payload'
               for node in ast.walk(ast.parse(naver_sources)))




def test_tradingagents_korea_sources_delegates_policy_helpers_to_split_module():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    policy_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_policy.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_policy', '_korea_sources_policy')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_korea_sources_policy.fetch_mofe_press_releases(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_policy.fetch_motie_press_releases(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_policy.fetch_bok_monetary_policy_updates(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_policy.fetch_bok_ecos_key_statistics(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_policy.fetch_korean_policy_feeds(', language="python") in normalize_source(korea_sources, language="python")
    assert "def _fetch_xml_root(" not in korea_sources
    assert "def _fetch_xml_root(" in policy_sources
    assert "def fetch_mofe_press_releases(" in policy_sources
    assert "def fetch_motie_press_releases(" in policy_sources
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'fetch_bok_monetary_policy_updates'
               for node in ast.walk(ast.parse(policy_sources)))
    assert "def fetch_bok_ecos_key_statistics(" in policy_sources
    assert "def fetch_korean_policy_feeds(" in policy_sources




def test_tradingagents_korea_sources_delegates_thinkpool_helpers_to_split_module():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    thinkpool_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_thinkpool.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_thinkpool', '_korea_sources_thinkpool')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_korea_sources_thinkpool.fetch_thinkpool_issue_news_report_snapshot(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_thinkpool.fetch_thinkpool_stock_discussion(', language="python") in normalize_source(korea_sources, language="python")
    assert "def _fetch_thinkpool_issue_keywords(" not in korea_sources
    assert "def _fetch_thinkpool_analysis_summary(" not in korea_sources
    assert "def _fetch_thinkpool_upjong(" not in korea_sources
    assert "def _fetch_thinkpool_modules(" not in korea_sources
    assert "def _parse_thinkpool_discussion_list(" not in korea_sources
    assert "def _fetch_thinkpool_discussion_detail(" not in korea_sources
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'fetch_thinkpool_issue_news_report_snapshot'
               for node in ast.walk(ast.parse(thinkpool_sources)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == 'fetch_thinkpool_stock_discussion'
               for node in ast.walk(ast.parse(thinkpool_sources)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == '_fetch_thinkpool_issue_keywords'
               for node in ast.walk(ast.parse(thinkpool_sources)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == '_fetch_thinkpool_analysis_summary'
               for node in ast.walk(ast.parse(thinkpool_sources)))
    assert "def _fetch_thinkpool_upjong(" in thinkpool_sources
    assert "def _fetch_thinkpool_modules(" in thinkpool_sources
    assert any(isinstance(node, ast.FunctionDef) and node.name == '_parse_thinkpool_discussion_list'
               for node in ast.walk(ast.parse(thinkpool_sources)))
    assert any(isinstance(node, ast.FunctionDef) and node.name == '_fetch_thinkpool_discussion_detail'
               for node in ast.walk(ast.parse(thinkpool_sources)))




def test_tradingagents_korea_sources_delegates_community_helpers_to_split_module():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    community_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_community.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_community', '_korea_sources_community')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_korea_sources_community.fetch_dcinside_stock_gallery(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_community.fetch_dcinside_krstock_search(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_community.fetch_fmkorea_stock_board(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_korea_sources_community.fetch_clien_stock_board(', language="python") in normalize_source(korea_sources, language="python")
    assert "def _parse_dc_post(" not in korea_sources
    assert "def _parse_fmkorea_stock_post(" not in korea_sources
    assert "def _parse_clien_stock_post(" not in korea_sources
    assert "def fetch_dcinside_stock_gallery(" in community_sources
    assert "def fetch_dcinside_krstock_search(" in community_sources
    assert "def fetch_fmkorea_stock_board(" in community_sources
    assert "def fetch_clien_stock_board(" in community_sources
    assert "def _parse_dc_post(" in community_sources
    assert "def _parse_fmkorea_stock_post(" in community_sources
    assert "def _parse_clien_stock_post(" in community_sources




def test_tradingagents_korea_sources_delegates_toss_helpers_to_split_module():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    toss_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_toss.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_toss', '_korea_sources_toss')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_korea_sources_toss.fetch_toss_stock_community(', language="python") in normalize_source(korea_sources, language="python")
    assert "def _fetch_toss_public_api(" not in korea_sources
    assert "def _parse_toss_community_html(" not in korea_sources
    assert "def fetch_toss_stock_community(" in toss_sources
    assert "def _fetch_toss_public_api(" in toss_sources
    assert "def _parse_toss_community_html(" in toss_sources
    assert 'TOSSINVEST_COMMUNITY_HTML' in toss_sources
    assert 'wts-info-api.tossinvest.com/api/v2/stock-infos' in toss_sources
    assert '"/community/posts/"' in toss_sources




def test_tradingagents_korea_sources_delegates_shared_helpers_to_split_module():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    shared_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_shared.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_shared', '_korea_sources_shared')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_fmkorea_headers = _korea_sources_shared.fmkorea_headers', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_format_request_exception = _korea_sources_shared.format_request_exception', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_normalize_text = _korea_sources_shared.normalize_text', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_truncate_text = _korea_sources_shared.truncate_text', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_stock_code_from_ticker = _korea_sources_shared.stock_code_from_ticker', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_matches_query_terms = _korea_sources_shared.matches_query_terms', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_toss_html_matches_ticker = _korea_sources_shared.toss_html_matches_ticker', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_safe_date = _korea_sources_shared.safe_date', language="python") in normalize_source(korea_sources, language="python")
    assert "def _fmkorea_headers(" not in korea_sources
    assert "def _normalize_text(" not in korea_sources
    assert "def _safe_date(" not in korea_sources
    assert "def fmkorea_headers(" in shared_sources
    assert "def format_request_exception(" in shared_sources
    assert "def normalize_text(" in shared_sources
    assert "def truncate_text(" in shared_sources
    assert "def stock_code_from_ticker(" in shared_sources
    assert "def matches_query_terms(" in shared_sources
    assert "def toss_html_matches_ticker(" in shared_sources
    assert "def safe_date(" in shared_sources




def test_tradingagents_korea_sources_delegates_http_and_endpoint_helpers_to_split_modules():
    korea_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources.py"
    ).read_text(encoding="utf-8")
    http_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_http.py"
    ).read_text(encoding="utf-8")
    endpoint_sources = (
        ROOT
        / "apps"
        / "tradingagents"
        / "tradingagents"
        / "dataflows"
        / "korea_sources_endpoints.py"
    ).read_text(encoding="utf-8")

    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_http', '_korea_sources_http')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert any(isinstance(node, ast.ImportFrom) and node.level == 1 and node.module == None
               and {('korea_sources_endpoints', '_korea_sources_endpoints')} <= {(alias.name, alias.asname) for alias in node.names}
               for node in ast.walk(ast.parse(korea_sources)))
    assert normalize_source('_DEFAULT_HEADERS = _korea_sources_endpoints.DEFAULT_HEADERS', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_NAVER_DISCUSSION_API_URL = _korea_sources_endpoints.NAVER_DISCUSSION_API_URL', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_FMKOREA_STOCK_BOARD_URL = _korea_sources_endpoints.FMKOREA_STOCK_BOARD_URL', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('_BOK_ECOS_API_KEY_ENV = _korea_sources_endpoints.BOK_ECOS_API_KEY_ENV', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('return _korea_sources_http.request_text(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('return _korea_sources_http.fetch_text(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('return _korea_sources_http.fetch_json(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('return _korea_sources_http.fetch_fmkorea_board_html(', language="python") in normalize_source(korea_sources, language="python")
    assert normalize_source('return _korea_sources_http.read_optional_env_key(', language="python") in normalize_source(korea_sources, language="python")
    assert "requests.request(" not in korea_sources
    assert "urllib3.disable_warnings(" not in korea_sources
    assert "Mozilla/5.0 (X11; Linux x86_64)" not in korea_sources
    assert "https://stock.naver.com/api/community/discussion/posts" not in korea_sources
    assert "def request_text(" in http_sources
    assert "def fetch_text(" in http_sources
    assert "def fetch_json(" in http_sources
    assert "def read_optional_env_key(" in http_sources
    assert "def fetch_fmkorea_board_html(" in http_sources
    assert "urllib3.disable_warnings(" in http_sources
    assert normalize_source('DEFAULT_HEADERS = {', language="python") in normalize_source(endpoint_sources, language="python")
    assert normalize_source('NAVER_DISCUSSION_API_URL = "https://stock.naver.com/api/community/discussion/posts"', language="python") in normalize_source(endpoint_sources, language="python")
    assert normalize_source('FMKOREA_STOCK_BOARD_URL = "https://www.fmkorea.com/stock"', language="python") in normalize_source(endpoint_sources, language="python")
    assert normalize_source('BOK_ECOS_API_KEY_ENV = "BOK_ECOS_API_KEY"', language="python") in normalize_source(endpoint_sources, language="python")


