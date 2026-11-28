"""KR equity identifiers shared by Context cache and provider adapters."""

import re

_SHORT_CODE = re.compile(r"[0-9][0-9A-Z]{5}")
_NUMERIC_ALIAS = re.compile(r"[0-9]{1,6}")


def normalize_domestic_stock_code(raw: str) -> str | None:
    text = raw.strip()
    if not text.isascii():
        return None
    code = text.upper()
    if code.startswith("A"):
        suffix = code[1:]
        if _SHORT_CODE.fullmatch(suffix) or _NUMERIC_ALIAS.fullmatch(suffix):
            code = suffix
    if _SHORT_CODE.fullmatch(code):
        return code
    if _NUMERIC_ALIAS.fullmatch(code):
        return code.zfill(6)
    return None


def domestic_code_from_ticker(ticker: str) -> str | None:
    """Resolve six-character equity tickers and known Context suffix aliases."""
    text = ticker.strip()
    if text[-3:].upper() in {".KS", ".KQ"}:
        text = text[:-3]
    return normalize_domestic_stock_code(text) if len(text) in (6, 7) else None
