"""Both public bundle adapters obey the same requested source boundary."""
import pytest

from service.providers import kr, us


@pytest.mark.parametrize('provider,ticker', [(kr, '005930'), (us, 'AAPL')])
def test_history_is_only_loaded_for_financial_scope(monkeypatch, provider, ticker):
    calls = []
    tasks = []
    if provider is kr:
        monkeypatch.setattr(kr, 'resolve_korean_ticker_symbol', lambda t, *a: t)
    monkeypatch.setattr(provider, 'run_named_tasks', lambda named, **kw: (tasks.extend(named) or {}, {}, {}))
    monkeypatch.setattr(provider, 'build_statement_history_groups', lambda *a, **kw: calls.append(kw) or [])
    build = provider.build_kr_bundle if provider is kr else provider.build_us_bundle

    market_bundle = build(ticker, '2026-10-20', scope='market')
    assert calls == []
    assert 'financial_statements' not in tasks
    assert market_bundle['scope'] == 'market'
    assert market_bundle['panels']['financials']['meta']['statement_history_groups'] == []

    financial_bundle = build(ticker, '2026-10-20', scope='financials')
    assert calls == [{'curr_date': '2026-10-20', 'market': financial_bundle['market']}]
    assert 'financial_statements' in tasks
    assert set(financial_bundle['panels']) == {
        'company_overview', 'financials', 'broker_reports', 'official_filings', 'headlines', 'community',
    }


def test_financial_scope_reuses_existing_overview_month_without_new_tasks(monkeypatch):
    from service.providers import bundle_builder
    calls, tasks = [], []
    monkeypatch.setattr(kr, 'resolve_korean_ticker_symbol', lambda t, *a: t)
    def run(named, **kwargs):
        tasks.extend(named)
        return {'financial_statements': '- Report: 반기보고서 (2025.09)\n- Receipt no: fixture-quarter'}, {}, {}
    monkeypatch.setattr(kr, 'run_named_tasks', run)
    monkeypatch.setattr(kr, 'build_statement_history_groups', lambda *a, **kw: calls.append(kw) or [])
    monkeypatch.setattr(bundle_builder, 'load_latest_bundle', lambda *a, **kw: {'panels': {'company_overview': {'markdown': 'Fiscal Year End: 03'}}})
    kr.build_kr_bundle('005930', '2026-10-20', scope='financials')
    assert 'company_overview' not in tasks and tasks == ['financial_statements']
    assert calls[0]['fiscal_context'] == {'fiscal_end_month': 3, 'reports': {'fixture-quarter': {'year': 2025, 'month': 9, 'name': '반기보고서'}}}
