from __future__ import annotations

import pytest
from mtd_shared.kr_web_common import (
    NAVER_MOBILE_NEWS_URL,
    extract_naver_editor_text,
    extract_naver_mobile_link,
    normalize_text,
    safe_date,
    stock_code_from_ticker,
    truncate_text,
)


def test_normalize_text_strips_markup_and_entities() -> None:
    raw = "  <p>First<br>line &amp; <b>bold</b></p>\n\n\n\nSecond\t part  "
    assert normalize_text(raw) == "First\nline & bold \n\nSecond part"


def test_truncate_text_respects_limit_and_suffix() -> None:
    assert truncate_text("<p>short text</p>", 30) == "short text"
    truncated = truncate_text("a" * 20, 10)
    assert truncated == "aaaaaaa..."
    assert len(truncated) == 10


@pytest.mark.parametrize(
    ("ticker", "expected"),
    [
        ("005930.KS", "005930"),
        ("005930", "005930"),
        (" 000660.KQ ", "000660"),
        ("AAPL", None),
        ("12345.KS", None),
        ("00593A.KS", None),
        ("", None),
    ],
)
def test_stock_code_from_ticker(ticker: str, expected: str | None) -> None:
    assert stock_code_from_ticker(ticker) == expected


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("2026-05-22T08:15:00Z", "2026-05-22 08:15"),
        ("2026.05.22 08:15", "2026-05-22 08:15"),
        ("2026/05/22 08:15:30", "2026-05-22 08:15"),
        ("2026-05-22", "2026-05-22 00:00"),
        ("20260522", "2026-05-22 00:00"),
        ("  ", ""),
    ],
)
def test_safe_date(raw: str, expected: str) -> None:
    assert safe_date(raw) == expected


def test_extract_naver_mobile_link_variants_and_fallback() -> None:
    href = "/item/news_read.naver?office_id=001&article_id=0012345678"
    expected = NAVER_MOBILE_NEWS_URL.format(office_id="001", article_id="0012345678")
    assert extract_naver_mobile_link(href) == expected
    camel = "https://n.news.naver.com/article?officeId=009&articleId=0001234567"
    assert extract_naver_mobile_link(camel).endswith("/009/0001234567")
    custom = extract_naver_mobile_link(
        href,
        naver_mobile_news_url="https://example.invalid/m/{office_id}/{article_id}",
    )
    assert custom == "https://example.invalid/m/001/0012345678"
    assert extract_naver_mobile_link("/item/board.naver?code=005930") == (
        "https://finance.naver.com/item/board.naver?code=005930"
    )


def test_extract_naver_editor_text_nested_deduped_and_limited() -> None:
    raw_json = (
        '{"document": {"components": ['
        '{"value": "첫 문단"}, {"value": [{"value": "첫 문단"}, {"value": "둘째 문단"}]}'
        "]}}"
    )
    assert extract_naver_editor_text(raw_json) == "첫 문단\n둘째 문단"

    many = "[" + ",".join(f'{{"value": "v{i}"}}' for i in range(25)) + "]"
    lines = extract_naver_editor_text(many).splitlines()
    assert len(lines) == 20
    assert lines[0] == "v0" and lines[-1] == "v19"


def test_extract_naver_editor_text_fallback_and_custom_normalizer() -> None:
    assert extract_naver_editor_text("<p>not json</p>") == "not json"
    seen: list[str] = []

    def custom_normalizer(value: str) -> str:
        seen.append(value)
        return value.strip().upper()

    raw_json = '{"value": "  hello  "}'
    assert extract_naver_editor_text(raw_json, normalize_text=custom_normalizer) == "HELLO"
    assert seen == ["  hello  "]
