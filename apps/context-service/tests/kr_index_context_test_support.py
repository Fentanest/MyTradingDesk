from __future__ import annotations

from typing import Any

from service.providers.adapters import kr_index

BENCHMARK_ROWS = [
    {"IDX_CLSS": "KOSPI", "IDX_NM": "코스피", "CLSPRC_IDX": "6516.27", "CMPPREVDD_IDX": "-820.11", "FLUC_RT": "-11.18"},
    {"IDX_CLSS": "KOSPI", "IDX_NM": "전기전자", "CLSPRC_IDX": "94215.81", "CMPPREVDD_IDX": "-14832.0", "FLUC_RT": "-13.60"},
]

KRX_ROWS = [
    {"IDX_CLSS": "KRX", "IDX_NM": "KRX 반도체", "CLSPRC_IDX": "11197.59", "CMPPREVDD_IDX": "-1811.2", "FLUC_RT": "-13.92"},
    {"IDX_CLSS": "KRX", "IDX_NM": "KRX 자동차", "CLSPRC_IDX": "2686.89", "CMPPREVDD_IDX": "-188.6", "FLUC_RT": "-6.56"},
    {"IDX_CLSS": "KRX", "IDX_NM": "KRX 헬스케어", "CLSPRC_IDX": "3531.11", "CMPPREVDD_IDX": "-94.7", "FLUC_RT": "-2.61"},
    {"IDX_CLSS": "KRX", "IDX_NM": "KRX 은행", "CLSPRC_IDX": "1589.65", "CMPPREVDD_IDX": "-76.3", "FLUC_RT": "-4.58"},
    {"IDX_CLSS": "KRX", "IDX_NM": "KRX 철강", "CLSPRC_IDX": "2074.76", "CMPPREVDD_IDX": "-139.8", "FLUC_RT": "-6.31"},
    {"IDX_CLSS": "KRX", "IDX_NM": "KRX 정보기술", "CLSPRC_IDX": "4874.40", "CMPPREVDD_IDX": "-789.1", "FLUC_RT": "-13.93"},
]

SOX_SNAPSHOT = {"close": 7412.5, "change": -318.4, "rate": -4.12, "as_of": "2026-07-28"}


def patch_index_sources(
    monkeypatch,
    *,
    benchmark_rows: list[dict[str, Any]] | None = None,
    krx_rows: list[dict[str, Any]] | None = None,
    sox: dict[str, Any] | None = SOX_SNAPSHOT,
) -> dict[str, int]:
    """KRX 지수 응답과 SOX 조회를 가짜로 바꾸고, SOX 호출 횟수를 돌려준다."""
    calls = {"sox": 0}

    def fake_rows(api_id, curr_date=None, **_kwargs):
        if api_id == "krx_dd_trd":
            return (KRX_ROWS if krx_rows is None else krx_rows), "20260728", None
        return (BENCHMARK_ROWS if benchmark_rows is None else benchmark_rows), "20260728", None

    def fake_sox(_curr_date=None):
        calls["sox"] += 1
        return sox

    monkeypatch.setattr(kr_index, "fetch_krx_index_rows", fake_rows)
    monkeypatch.setattr(kr_index, "_fetch_sox_snapshot", fake_sox)
    monkeypatch.setattr(kr_index, "resolve_korean_ticker_symbol", lambda t, d=None: "000660.KS")
    return calls


def render_index_context(monkeypatch, *, industry_code: str | None = "2612", **kwargs) -> str:
    patch_index_sources(monkeypatch, **kwargs)
    return kr_index.fetch_kr_index_context(
        "000660.KS", "2026-07-29", industry_code=industry_code
    )
