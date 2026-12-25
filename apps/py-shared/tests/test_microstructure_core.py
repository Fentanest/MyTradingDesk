from __future__ import annotations

from types import SimpleNamespace

from mtd_shared.microstructure_core import (
    compute_options_chain_summary,
    extract_pdf_excerpt_text,
    format_kr_broker_and_flow,
    format_options_chain_analysis,
)


class _FakeSeries:
    def __init__(self, values):
        self.values = list(values)

    def fillna(self, default):
        return _FakeSeries(
            [default if value is None else value for value in self.values]
        )

    def sum(self):
        return sum(self.values)


class _FakeFrame:
    def __init__(self, columns: list[str], rows: list[dict]):
        self.columns = list(columns)
        self._rows = [dict(row) for row in rows]

    @property
    def empty(self) -> bool:
        return not self._rows

    def get(self, key, default=None):
        if key not in self.columns:
            return default
        return _FakeSeries([row.get(key) for row in self._rows])

    def copy(self):
        return _FakeFrame(self.columns, self._rows)

    def sort_values(self, by, ascending=False):
        del ascending
        ordered = sorted(
            self._rows,
            key=lambda row: tuple(row.get(name) or 0 for name in by),
            reverse=True,
        )
        return _FakeFrame(self.columns, ordered)

    def head(self, limit):
        return _FakeFrame(self.columns, self._rows[:limit])

    def dropna(self, how="all"):
        del how
        return _FakeFrame(
            self.columns,
            [row for row in self._rows if any(v is not None for v in row.values())],
        )

    def iterrows(self):
        for index, row in enumerate(self._rows):
            yield index, SimpleNamespace(get=row.get)


def _option_frame(rows):
    columns = ["strike", "openInterest", "volume", "impliedVolatility"]
    return _FakeFrame(columns, rows)


def test_compute_options_chain_summary_and_render() -> None:
    calls = _option_frame(
        [
            {"strike": 100.0, "openInterest": 10, "volume": 5, "impliedVolatility": 0.2},
            {"strike": 105.0, "openInterest": 30, "volume": 7, "impliedVolatility": 0.3},
        ]
    )
    puts = _option_frame(
        [{"strike": 95.0, "openInterest": 20, "volume": 2, "impliedVolatility": 0.25}]
    )
    summary = compute_options_chain_summary(calls, puts)
    assert summary["call_oi"] == 40
    assert summary["put_oi"] == 20
    assert summary["call_volume"] == 12
    assert summary["put_volume"] == 2
    assert summary["put_call_oi_ratio"] == 0.5
    rendered = format_options_chain_analysis(
        "NVDA", [("2026-09-18", summary)]
    )
    assert "## Options chain analysis for NVDA" in rendered
    assert "### Expiry 2026-09-18" in rendered
    assert "- Call OI / Put OI: 40 / 20" in rendered
    assert "- Top call strikes by OI:" in rendered
    assert "strike=105.0, oi=30, vol=7, iv=0.3" in rendered
    assert "- Top put strikes by OI:" in rendered


def test_format_options_chain_unavailable_when_no_summaries() -> None:
    assert format_options_chain_analysis("AAPL", []) == (
        "<options chain unavailable: option expiries exist but could not be parsed for AAPL>"
    )


def test_format_kr_broker_and_flow_renders_tables() -> None:
    broker = _FakeFrame(
        ["매도상위", "매수상위", "거래량", "거래량.1"],
        [{"매도상위": "미래에셋", "매수상위": "키움", "거래량": "10", "거래량.1": "20"}],
    )
    history = _FakeFrame(
        ["날짜 날짜", "종가 종가", "기관 순매매량", "외국인 순매매량", "외국인 보유율"],
        [
            {
                "날짜 날짜": "2026-08-28",
                "종가 종가": "70000",
                "기관 순매매량": "5",
                "외국인 순매매량": "7",
                "외국인 보유율": "55.0",
            }
        ],
    )
    rendered = format_kr_broker_and_flow("005930", [broker, history])
    assert "## Korean institutional / broker flow for 005930" in rendered
    assert "### Broker ranking snapshot" in rendered
    assert "Sell top: 미래에셋 (10) | Buy top: 키움 (20)" in rendered
    assert "### Foreign / institution history" in rendered
    assert "2026-08-28: close=70000" in rendered


def test_format_kr_broker_and_flow_empty_placeholder() -> None:
    assert format_kr_broker_and_flow("005930", []) == (
        "<institutional / broker flow unavailable: no parseable Naver investor tables found for 005930>"
    )


def test_extract_pdf_excerpt_text_normalizes_and_truncates() -> None:
    class Page:
        def __init__(self, text):
            self.text = text

        def extract_text(self):
            if isinstance(self.text, Exception):
                raise self.text
            return self.text

    reader = SimpleNamespace(
        pages=[Page("  first   page "), Page(RuntimeError("bad")), Page("second")]
    )
    assert (
        extract_pdf_excerpt_text(
            reader,
            pages=3,
            char_limit=100,
            normalize=lambda text: " ".join(text.split()),
        )
        == "first page\nsecond"
    )
    assert extract_pdf_excerpt_text(SimpleNamespace(pages=[Page("")])) == (
        "<PDF text extraction returned no readable text>"
    )
    assert (
        extract_pdf_excerpt_text(
            SimpleNamespace(pages=[Page("abcdef")]),
            char_limit=3,
        )
        == "abc"
    )
