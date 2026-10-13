from tradingagents.report_manifest import ticker_aliases


def test_ticker_aliases_cover_domestic_variants():
    assert ticker_aliases("005930") == ["005930", "005930.KQ", "005930.KS", "A005930"]
    assert ticker_aliases("A005930") == ["005930", "005930.KQ", "005930.KS", "A005930"]
    assert ticker_aliases("005930.KS") == ["005930", "005930.KS", "A005930"]
