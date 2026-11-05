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
