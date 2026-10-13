"""US 어댑터는 업스트림 `tradingagents.dataflows` 를 직접 임포트하지 않는다.

context-service 는 TradingAgents 와 독립적으로 배포되므로 데이터 수집은 이 패키지 안의
`adapters/us_*.py` 로컬 모듈만 써야 한다. 업스트림을 직접 임포트하면 두 패키지가
런타임에 결합되고, 포크의 쌍둥이 어댑터 중 어느 쪽이 실제로 도는지 알 수 없게 된다.

종전 이 테스트는 `"from .us_finance import get_fundamentals" in source`
처럼 **소스 문자열 정확 일치**로 검사했다. 그래서 임포트가 여러 줄로 포매팅되거나
심볼 하나가 추가되는 것만으로 깨졌고, 실제로 오래 빨간 채 방치됐다 — 즉 이 경계는
한동안 무검증이었다. 이제 AST 로 **불변식 자체**를 본다: 어떤 심볼이 어느 모듈에서
오는지. 포매팅에는 흔들리지 않고 경계 위반에는 반응한다.
"""

from __future__ import annotations

import ast

import pytest

from provider_boundaries_test_support import read_adapter_source

FORBIDDEN_ROOTS = ("tradingagents.dataflows", "tradingagents")

# 심볼 -> 반드시 이 로컬 모듈에서 와야 한다
EXPECTED_ORIGIN = {
    "fetch_reddit_posts": ".us_reddit",
    "fetch_stocktwits_messages": ".us_stocktwits",
    "get_global_news_yfinance": ".us_news",
    "get_news_yfinance": ".us_news",
    "get_fundamentals": ".us_finance",
    "get_market_microstructure_overview": ".us_microstructure",
    "get_broker_reports": ".us_finnhub",
}


def _import_origins(source: str) -> dict[str, str]:
    """`{심볼: 출처 모듈}`. 상대 임포트는 앞에 점을 붙여 표기한다."""
    origins: dict[str, str] = {}
    for node in ast.walk(ast.parse(source)):
        if isinstance(node, ast.ImportFrom):
            module = "." * node.level + (node.module or "")
            for alias in node.names:
                origins[alias.asname or alias.name] = module
        elif isinstance(node, ast.Import):
            for alias in node.names:
                origins[alias.asname or alias.name] = alias.name
    return origins


@pytest.fixture(scope="module")
def origins() -> dict[str, str]:
    return _import_origins(read_adapter_source("us_sources.py"))


def test_no_upstream_dataflows_import(origins):
    offenders = {
        symbol: module
        for symbol, module in origins.items()
        if any(module.startswith(root) for root in FORBIDDEN_ROOTS)
    }

    assert offenders == {}, f"업스트림 직접 임포트: {offenders}"


@pytest.mark.parametrize("symbol, module", sorted(EXPECTED_ORIGIN.items()))
def test_each_symbol_comes_from_its_local_adapter(origins, symbol, module):
    assert origins.get(symbol) == module


def test_every_import_is_local_to_this_package(origins):
    """전수 검사 — 화이트리스트에 없는 심볼이 슬쩍 밖에서 들어오는 것도 막는다."""
    external = {
        symbol: module
        for symbol, module in origins.items()
        if not module.startswith(".") and module not in {"__future__", "typing"}
    }

    assert external == {}, f"로컬 어댑터 밖에서 온 임포트: {external}"


def test_the_guard_actually_fires_on_a_violation():
    """가드 자체가 살아 있는지 — 위반 소스를 넣으면 잡아야 한다."""
    violating = "from tradingagents.dataflows.reddit import fetch_reddit_posts\n"
    origins = _import_origins(violating)

    assert origins["fetch_reddit_posts"] == "tradingagents.dataflows.reddit"
    assert any(
        origins["fetch_reddit_posts"].startswith(root) for root in FORBIDDEN_ROOTS
    )
