"""A missing frequency must not discard official data from another frequency."""
import pandas as pd
import pytest

from service.providers.adapters import statement_history as history


@pytest.mark.parametrize('market', ['kr', 'us'])
@pytest.mark.parametrize('outcome', ['empty', 'error', 'annual_only'])
def test_official_history_preserves_partial_data_and_failure_meaning(monkeypatch, market, outcome):
    annual = {'income': pd.DataFrame({'2025-12-31': {'Total Revenue': 1_000_000}})} if outcome == 'annual_only' else {}
    def load(*args):
        if outcome == 'error':
            raise OSError('unavailable')
        return (annual, {}, {}) if market == 'kr' else (annual, {})
    monkeypatch.setattr(history, 'get_kr_dart_dataframes', load)
    monkeypatch.setattr(history, 'get_us_sec_dataframes', load)
    fallback_calls = []
    class EmptyYahoo:
        income_stmt = balance_sheet = cashflow = pd.DataFrame()
        quarterly_income_stmt = quarterly_balance_sheet = quarterly_cashflow = pd.DataFrame()
    def yahoo(ticker):
        fallback_calls.append(ticker)
        return EmptyYahoo()
    monkeypatch.setattr(history.yf, 'Ticker', yahoo)
    monkeypatch.setattr(history, 'yf_retry', lambda fn: fn())

    groups = history.build_statement_history_groups('EXAMPLE', curr_date='2026-10-20', market=market)
    assert fallback_calls == []  # 과거 분석의 공식 무자료·장애·부분 자료 모두 Yahoo 금지.
    if outcome == 'empty':
        assert groups == []
    elif outcome == 'error':
        assert [(group['id'], group['status']) for group in groups] == [('fetch_failed', 'failed')]
    else:
        income = next(group for group in groups if group['id'] == 'income_annual')
        assert income['periods'] == ['2025']
        assert income['rows'][0]['values'] == [1.0]
        assert not any(group['granularity'] == 'quarterly' for group in groups)


def test_empty_fallback_keeps_partial_official_failure_visible(monkeypatch):
    annual = {'income': pd.DataFrame({'2025-12-31': {'Total Revenue': 1_000_000}})}
    failed = {'quarterly': {'income': {'2026-06-30'}}}
    monkeypatch.setattr(history, 'get_kr_dart_dataframes', lambda *a: (annual, {}, failed))
    monkeypatch.setitem(history._HISTORY_SOURCE_SPECS['kr'], 'fallback', lambda *a: ({}, {}))
    groups = history.build_statement_history_groups('EXAMPLE', curr_date='2026-10-20', market='kr')
    assert any(group['id'] == 'income_annual' for group in groups)
    assert any(group.get('status') == 'failed' for group in groups)
