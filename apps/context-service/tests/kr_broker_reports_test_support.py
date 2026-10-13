from __future__ import annotations

from service.providers.adapters import kr_research


def render_kr_broker_reports(monkeypatch) -> str:
    sample_html = """
    <table>
      <tr>
        <td><a class="stock_item">삼성전자</a></td>
        <td><a href="company_read.naver?id=1">반도체 업황 점검</a></td>
        <td>미래에셋증권</td>
        <td class="date" style="padding-left:5px">2026.05.23</td>
        <td class="date">321</td>
        <td><a href="https://stock.pstatic.net/stock-research/company/sample.pdf">PDF</a></td>
      </tr>
    </table>
    """
    monkeypatch.setattr(kr_research, "fetch_text", lambda *args, **kwargs: sample_html)
    monkeypatch.setattr(kr_research, "_extract_pdf_excerpt", lambda *args, **kwargs: "리포트 요약")
    return kr_research.get_broker_reports("005930.KS")
