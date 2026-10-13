from __future__ import annotations

from pathlib import Path


ADAPTERS = Path(__file__).parents[1] / "service" / "providers" / "adapters"


def test_us_runtime_yfinance_is_confined_to_microstructure_and_zq():
    offenders = []
    for path in sorted(ADAPTERS.glob("us_*.py")):
        source = path.read_text(encoding="utf-8")
        if "import yfinance" in source and path.name != "us_microstructure.py":
            offenders.append(path.name)
    assert offenders == []

    rates_source = (ADAPTERS / "rates_futures.py").read_text(encoding="utf-8")
    assert "import yfinance" in rates_source
    for migrated in ("us_finance.py", "us_news.py", "us_finnhub.py", "us_candles.py", "statement_history_us_sec.py"):
        assert "import yfinance" not in (ADAPTERS / migrated).read_text(encoding="utf-8")


def test_us_microstructure_does_not_use_yfinance_info_or_recommendation_trend():
    source = (ADAPTERS / "us_microstructure.py").read_text(encoding="utf-8")
    assert ".info" not in source
    assert ".fast_info" not in source
    assert ".recommendations" not in source
    assert ".options" in source
    assert ".institutional_holders" in source
    assert ".upgrades_downgrades" in source
