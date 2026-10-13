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


LIST_HTML = """
<html>
  <body>
    <div class="list-group">
      <div class="post">
        <div class="top">
          <a href="/stockDiscuss/005930/cont/11883831"><span class="obj">[투데이리포트]삼성전자, "구조적 성장에 초점…" BUY-NH투자증권</span></a>
          <span class="recount">[1]</span>
        </div>
        <div class="btm">
          <span class="nickname float-start rpr-5">데이리포트</span>
          <span class="date float-start">09:36</span>
          <div class="info float-end">
            <span>조회 <em>55</em></span>
            <span>추/반 <em>0/0</em></span>
          </div>
        </div>
      </div>
    </div>
  </body>
</html>
"""

DETAIL_HTML = """
<html>
  <body>
    <div class="viewContent">
      <div>
        <p>NH투자증권에서 22일 삼성전자(005930)에 대해 "구조적 성장에 초점"이라며 투자의견을 'BUY'로 제시하였다.</p>
        <p>목표주가의 추이를 살펴보면 최근 3회 이상 지속적으로 상향조정되고 있다.</p>
      </div>
      <div class="board-top-btn"></div>
    </div>
    <script>
      window.__NUXT__=(function(){return {data:[{readData:{regdate:"2026/05/22 09:36"}}]}})();
    </script>
  </body>
</html>
"""


def render_thinkpool_stock_discussion(monkeypatch) -> str:
    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._THINKPOOL_DISCUSSION_LIST_URL:
            return _response(url, 200, LIST_HTML)
        if url == korea_sources._THINKPOOL_DISCUSSION_DETAIL_URL.format(code="005930", sn="11883831"):
            return _response(url, 200, DETAIL_HTML)
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)
    return korea_sources.fetch_thinkpool_stock_discussion("005930.KS", limit=2, detail_limit=1)
