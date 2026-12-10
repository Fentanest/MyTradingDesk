from __future__ import annotations

from copy import deepcopy
from urllib.error import HTTPError

import pytest
from us_reddit_test_support import bytes_response

from service import app
from service.cache import MemoryBundleCache
from service.providers.adapters import us_reddit


@pytest.mark.parametrize('market', ['kr', 'us'])
@pytest.mark.parametrize('tier', ['memory', 'durable'])
def test_failed_community_cache_retries_after_one_minute(monkeypatch, market, tier):
    failed = {
        'market': market, 'ticker': '005930' if market == 'kr' else 'AAPL',
        'analysis_date': '2026-11-05', 'scope': 'community', 'status': 'partial',
        'panels': {'community': {'status': 'partial', 'markdown': '## Toss Securities community\nStatus: unavailable'}},
    }
    recovered = deepcopy(failed)
    recovered['panels']['community']['markdown'] = '## Collected\n### A real post\n- Link: https://example.com/post'
    now = [1000.0]
    monkeypatch.setattr('service.cache.time.time', lambda: now[0])
    cache = MemoryBundleCache()
    key = f"{market}:{failed['ticker']}:2026-11-05:community"
    if tier == 'memory':
        cache.set(key, failed)
    monkeypatch.setattr(app, 'bundle_cache', cache)
    monkeypatch.setattr(app, 'load_cached_bundle', lambda *a, **kw: failed if tier == 'durable' and a[2] > 61 else None)
    monkeypatch.setattr(app, 'store_bundle', lambda *_: None)
    monkeypatch.setattr(app, '_record_bundle_build_history', lambda **_: None)
    builds = []
    def build(*args, **kwargs):
        builds.append(1)
        return recovered
    monkeypatch.setattr(app, '_build_bundle_before_deadline', build)
    now[0] += 61
    result = app._load_or_build_bundle(market, failed['ticker'], '2026-11-05', scope='community', register=False)
    assert len(builds) == 1
    assert 'A real post' in result['panels']['community']['markdown']


def test_reddit_429_is_one_combined_request_and_short_cached(monkeypatch):
    us_reddit._combined_cache.clear()
    now = [1000.0]
    monkeypatch.setattr(us_reddit.time, 'monotonic', lambda: now[0])
    calls = []
    def fail(request, **kwargs):
        calls.append(request.full_url)
        raise HTTPError(request.full_url, 429, 'limited', {}, None)
    monkeypatch.setattr(us_reddit, 'urlopen', fail)
    out = us_reddit.fetch_reddit_posts('AAPL', access_mode='rss')
    assert len(calls) == 1
    assert 'unavailable' in out.lower()
    us_reddit.fetch_reddit_posts('AAPL', access_mode='rss')
    assert len(calls) == 1
    now[0] += us_reddit._EMPTY_CACHE_TTL_SECONDS + 1
    def recovered(request, **kwargs):
        calls.append(request.full_url)
        return bytes_response(b'<feed xmlns="http://www.w3.org/2005/Atom"><entry><category term="stocks"/><title>Recovered discussion</title></entry></feed>')
    monkeypatch.setattr(us_reddit, 'urlopen', recovered)
    assert 'Recovered discussion' in us_reddit.fetch_reddit_posts('AAPL', access_mode='rss')
    assert len(calls) == 2
    us_reddit._combined_cache.clear()
