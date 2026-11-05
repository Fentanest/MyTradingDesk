from __future__ import annotations

import json

from service.providers.adapters import kr_naver
from service.providers.common import build_panel


def test_current_naver_news_endpoint_reaches_typed_panel(monkeypatch):
    requests = []
    def fetch(url, **kwargs):
        requests.append((url, kwargs))
        return json.dumps({'clusters': [{'items': [
            {'title': 'NAVER 새 소식', 'officeId': '001', 'articleId': '0016423264', 'officeName': '연합뉴스', 'datetime': '202611050950', 'body': '기사 요약'},
            {'title': '같은 묶음의 추가 기사', 'officeId': '002', 'articleId': '123'},
        ]}, {'items': [{'title': '다음 소식', 'officeId': '003', 'articleId': '456'}]}]})
    monkeypatch.setattr(kr_naver, 'fetch_text', fetch)
    block = kr_naver.fetch_naver_finance_company_news('035420.KS', limit=2, body_fetch_limit=1)
    rows = build_panel('뉴스', block, kind='headlines')['meta']['headline_entries']
    assert [r['title'] for r in rows] == ['NAVER 새 소식', '다음 소식']
    assert rows[0]['link'] == 'https://n.news.naver.com/mnews/article/001/0016423264'
    assert rows[0]['published_at'] == '2026-11-05 09:50'
    assert rows[0]['source'] == '연합뉴스'
    assert '기사 요약' in block
    assert len(requests) == 1
    assert requests[0][0] == 'https://stock.naver.com/api/domestic/detail/news'
    assert requests[0][1]['params'] == {'itemCode': '035420', 'page': 1, 'pageSize': 2}
