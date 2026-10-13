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


SECURITY_HTML = """
<html>
  <head><title>에펨코리아 보안 시스템</title></head>
  <body>잠시 기다리면 사이트에 자동으로 접속됩니다.</body>
</html>
"""

SEARCH_HTML = """
<html>
  <body>
    <a href="/mgallery/board/view/?id=krstock&no=1588295&s_type=search_subject_memo&s_keyword=현대모비스&page=1">
      현대차 현대모비스 다복구해라 ㅅㅂ
    </a>
  </body>
</html>
"""

POST_HTML = """
<html>
  <body>
    <span class="title_subject">현대차 현대모비스 다복구해라 ㅅㅂ</span>
    <span class="gall_date" title="2026-05-20 22:56:25">2026.05.20 22:56:25</span>
    <span class="gall_count">조회 151</span>
    <span class="gall_reply_num">추천 0</span>
    <span class="gall_comment"><a href="#">댓글 4</a></span>
    <div class="write_div">병신 노조때매 현대만쳐맞냐</div></div></div>
  </body>
</html>
"""


def render_fmkorea_stock_board_with_dcinside_fallback(monkeypatch) -> str:
    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._FMKOREA_STOCK_BOARD_URL:
            return _response(
                url,
                430,
                SECURITY_HTML,
                headers={"Retry-After": "300"},
            )
        if url == korea_sources._DC_KRSTOCK_SEARCH_URL:
            return _response(url, 200, SEARCH_HTML)
        if "mgallery/board/view/?id=krstock&no=1588295" in url:
            return _response(url, 200, POST_HTML)
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)
    return korea_sources.fetch_fmkorea_stock_board(["현대모비스", "012330", "012330.KS"], limit=2)
