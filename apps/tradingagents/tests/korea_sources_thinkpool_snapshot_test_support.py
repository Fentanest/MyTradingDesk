import json

import requests

from tradingagents.dataflows import korea_sources


def _response(url: str, status_code: int, body: str, *, headers: dict[str, str] | None = None) -> requests.Response:
    response = requests.Response()
    response.status_code = status_code
    response.url = url
    response._content = body.encode("utf-8")
    response.encoding = "utf-8"
    response.headers.update(headers or {})
    return response


SUMMARY_PAYLOAD = {
    "boldSummary": {
        "stk_code": "005930",
        "text": "최근 1개월 동안 15개 증권사가 목표가 상향. 오늘 개인 1058199백만원 순매수",
    },
    "thinSummaryList": [
        {"sn": 16859906, "title": "'삼성전자' 52주 신고가 경신, 구조적 성장에 초점 - NH투자증권", "wDate": "05/22"},
        {"sn": 16859131, "title": "[리포트 브리핑]삼성전자, '구조적 성장에 초점' 목표가 490,000원 - NH투자증권", "wDate": "05/22"},
    ],
}

UPJONG_PAYLOAD = {
    "code": "005930",
    "ctName": "코스피 전기·전자",
    "type": "코스피",
    "header": "글로벌 IT기업",
}

ISSUE_PAYLOAD = [
    {"issn": 252, "is_str": "반도체", "source": "PC"},
    {"issn": 270, "is_str": "삼성그룹", "source": "PC"},
    {"issn": 600, "is_str": "HBM", "source": "PC"},
]

MODULE_PAYLOAD = [
    {
        "module_code": "TA_BUY05_08",
        "module_name": "수급 분석",
        "module_title": "<strong>22일 삼성전자,</strong><strong class=\"up\">투신 순매수 상위(3일연속)</strong>",
        "module_summary": "투신 순매수 상위에 지속적으로 랭킹되고 있는 종목입니다.",
        "module_date": "05/22 18:45",
        "module_cnts": "<div>3일 누적 기관 순매매 : 1,437,063 백만원</div><div>3일 누적 외국인 순매매 : -1,496,521 백만원</div>",
    }
]


def render_thinkpool_issue_news_report_snapshot(monkeypatch) -> str:
    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._THINKPOOL_ANALYSIS_SUMMARY_URL:
            return _response(url, 200, json.dumps(SUMMARY_PAYLOAD, ensure_ascii=False))
        if url == korea_sources._THINKPOOL_ANALYSIS_UPJONG_URL:
            return _response(url, 200, json.dumps(UPJONG_PAYLOAD, ensure_ascii=False))
        if url == korea_sources._THINKPOOL_ISSUE_KEYWORD_URL:
            return _response(url, 200, json.dumps(ISSUE_PAYLOAD, ensure_ascii=False))
        if url == korea_sources._THINKPOOL_ANALYSIS_MODULE_URL:
            return _response(url, 200, json.dumps(MODULE_PAYLOAD, ensure_ascii=False))
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)
    return korea_sources.fetch_thinkpool_issue_news_report_snapshot("005930.KS")
