"""Guard the news analyst prompt against tool-signature drift (#1116).

The prompt used to advertise ``get_news(query, ...)`` while the tool takes a
``ticker``, tricking the LLM into hallucinating free-text query calls.
"""
import inspect

import pytest

import tradingagents.agents.analysts.news_analyst as na
from tradingagents.agents.utils.news_data_tools import get_news


@pytest.mark.unit
def test_get_news_takes_ticker_not_query():
    arg_names = set(get_news.args.keys())
    assert "ticker" in arg_names
    assert "query" not in arg_names


@pytest.mark.unit
def test_news_prompt_never_advertises_a_query_based_get_news():
    """Bundle-only variant of upstream's #1116 guard.

    This fork's news analyst binds no live tools — it reads the pre-fetched
    context-service bundle — so the prompt must not advertise ``get_news`` at
    all, and least of all the wrong ``get_news(query, ...)`` signature that
    upstream's guard was written for.
    """
    src = inspect.getsource(na)
    assert "get_news(query" not in src
    assert "bind_tools" not in src
