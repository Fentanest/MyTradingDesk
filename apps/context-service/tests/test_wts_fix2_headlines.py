from service.providers.common import build_panel
from service.providers.kr_builder import _thinkpool_headlines


def test_collected_thinkpool_headlines_reach_panel_without_analysis_modules():
    raw = ('## Snapshot\n- Link: https://example.test/stock\n'
           '### Recent ThinkPool headlines\n### [11/02] NAVER AI\n'
           '- Link: https://example.test/article\n'
           '### ThinkPool analysis modules\n### Investor module\n- Link: https://example.test/module')
    panel = build_panel('뉴스', _thinkpool_headlines(raw), kind='headlines', status='ok')
    rows = panel['meta']['headline_entries']
    assert [row['title'] for row in rows] == ['[11/02] NAVER AI']
    assert rows[0]['source'] == 'ThinkPool'
    assert rows[0]['link'] == 'https://example.test/article'
    assert _thinkpool_headlines('no news section') == ''


def test_panel_identity_is_preserved_from_bundle():
    from service.app import _build_panel_response
    panel = _build_panel_response({'market': 'us', 'ticker': 'SPCX',
                                  'panels': {'company_overview': {'kind': 'company_overview', 'status': 'ok', 'markdown': ''}}},
                                 'company_overview')
    assert panel['market'] == 'us'
    assert panel['ticker'] == 'SPCX'


def test_kr_bundle_wires_existing_news_into_headlines(monkeypatch):
    from kr_macro_linkage_scope_support import patch_kr_macro_linkage_scope_dependencies

    from service.providers import kr as provider
    patch_kr_macro_linkage_scope_dependencies(monkeypatch, skip={'fetch_thinkpool_issue_news_report_snapshot'})
    monkeypatch.setattr(provider, 'fetch_thinkpool_issue_news_report_snapshot',
                        lambda *args, **kwargs: '### Recent ThinkPool headlines\n### NAVER AI\n- Link: https://example.test/article')
    result = provider.build_kr_bundle('035420', '2026-11-04', scope='headlines')
    entries = result['panels']['headlines']['meta']['headline_entries']
    assert any(row['title'] == 'NAVER AI' and row['link'] == 'https://example.test/article' for row in entries)
