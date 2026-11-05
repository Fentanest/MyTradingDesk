"""Exercise the actual analyst nodes with captured LLM input; no paid calls."""
import pytest

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst
from .context_bundle_analysts_test_support import base_state, capture_llm


def _prompt(factory, market, blocks):
    captured = {}
    state = base_state()
    state['market_profile'] = market
    state['company_of_interest'] = '005930.KS' if market == 'kr' else 'AAPL'
    state['context_bundle']['analyst_blocks'] = blocks
    factory(capture_llm(captured, 'report'))(state)
    return '\n'.join(str(message.content) for message in captured['messages'])


@pytest.mark.parametrize('market,keys,unplanned', [
    ('kr', ('naver_discussion_block', 'thinkpool_discussion_block'), 'reddit_block'),
    ('us', ('stocktwits_block', 'reddit_block'), 'naver_discussion_block'),
])
def test_sentiment_uses_one_ordered_deduplicating_source_plan(market, keys, unplanned):
    marker = 'Identical retail message with the same observation date.'
    prompt = _prompt(create_sentiment_analyst, market, {
        'sentiment': {keys[0]: marker, keys[1]: marker, unplanned: 'UNPLANNED SOURCE'},
    })
    assert prompt.count(marker) == 1
    assert 'UNPLANNED SOURCE' not in prompt
