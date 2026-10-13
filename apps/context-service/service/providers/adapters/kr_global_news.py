"""국장 종목의 해외 와이어(영문) 뉴스.

국장 번들의 헤드라인은 Naver 금융 뉴스 하나뿐이었다. 그런데 국내 매체와
해외 와이어는 **같은 사건을 다르게 프레이밍한다** — 실측(000660.KS,
2026-07-29 2Q 잠정실적)에서 국내 5건은 전부 "사상 최대 실적 / 영업이익
6.5배"였고 컨센서스 하회를 언급한 건이 하나도 없었는데, 같은 시각 로이터는
"sixfold rise ... **misses forecasts**" 로 나갔다. 그 결과 심리 분석가는
ADR -18% 를 설명하지 못한 채 종토방 글 3건에 기대 "sell the news" 를
추정하고 신뢰도를 깎아야 했다.

`yfinance` 의 `.news` 는 `.KS`/`.KQ` 티커에도 정상 응답한다(실측 10건, 그중
5건이 SK하이닉스 직접 거명). 국내 매체 블록과 **합치지 않고 별도 블록**으로
싣는다 — 두 소스의 논조 차이 자체가 신호이므로 병합하면 그 대비가 사라진다.
"""

from __future__ import annotations

from datetime import datetime, timedelta

import yfinance as yf

from .common_yfinance import extract_article_data, render_published_at, yf_retry

DEFAULT_GLOBAL_WIRE_LIMIT = 20


def fetch_global_wire_news(
    ticker: str,
    start_date: str,
    end_date: str,
    limit: int = DEFAULT_GLOBAL_WIRE_LIMIT,
) -> str:
    """`ticker` 에 대한 해외 와이어 헤드라인을 마크다운 블록으로 만든다."""
    try:
        news = yf_retry(lambda: yf.Ticker(ticker).get_news(count=limit)) or []
    except Exception as exc:  # 번들 전체를 죽이지 않는다 — 이 블록만 비운다.
        return f"Error fetching global wire news for {ticker}: {exc}"

    if not news:
        return f"No global wire news found for {ticker}"

    start_dt = datetime.strptime(start_date, "%Y-%m-%d")
    end_dt = datetime.strptime(end_date, "%Y-%m-%d")
    lines: list[str] = []
    rendered = 0

    for article in news:
        data = extract_article_data(article)
        pub_date = data.get("pub_date")
        if pub_date is not None:
            # 야후 pubDate 는 UTC. 국장 analysis_date 는 KST 라 하루 여유를 둔다
            # (07-29 07:57 KST 기사 = 07-28 22:57 UTC).
            pub_naive = pub_date.replace(tzinfo=None)
            if not (start_dt <= pub_naive <= end_dt + timedelta(days=1)):
                continue

        lines.append(f"### {data['title']}")
        lines.append(f"- Source: {data['publisher']} (global wire)")
        if rendered_published_at := render_published_at(pub_date):
            lines.append(f"- Published: {rendered_published_at}")
        if data["link"]:
            lines.append(f"- Link: {data['link']}")
        if data["summary"]:
            lines.append(f"- Body excerpt: {data['summary']}")
        lines.append("")
        rendered += 1

    if rendered == 0:
        return f"No global wire news found for {ticker} between {start_date} and {end_date}"

    header = (
        f"## Global wire coverage for {ticker}, from {start_date} to {end_date}\n\n"
        "_영문 와이어(로이터/WSJ/Barron's 등) 기준. 국내 매체 블록과 논조가 갈리면 "
        "그 차이 자체를 신호로 다루고, 어느 쪽이 컨센서스·가이던스를 언급했는지 명시할 것._\n\n"
    )
    return header + "\n".join(lines).strip()
