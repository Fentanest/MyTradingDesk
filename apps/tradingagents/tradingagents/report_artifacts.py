from __future__ import annotations

import re
from datetime import datetime

from mtd_shared.symbols import safe_ticker_component


def _coerce_datetime(value: datetime | str | None) -> datetime | None:
    if isinstance(value, datetime):
        return value
    if isinstance(value, str):
        text = value.strip()
        if text:
            for candidate in (text, text.replace("Z", "+00:00")):
                try:
                    return datetime.fromisoformat(candidate)
                except ValueError:
                    continue
            for fmt in ("%Y-%m-%d %H:%M:%S", "%Y%m%d_%H%M%S"):
                try:
                    return datetime.strptime(text, fmt)
                except ValueError:
                    continue
    # An unknown time stays unknown; it is never replaced with the current time.
    return None


def report_timestamp_token(value: datetime | str | None = None) -> str:
    moment = _coerce_datetime(value)
    return moment.strftime("%Y%m%d_%H%M%S") if moment else "unknown-time"


def report_timestamp_display(value: datetime | str | None = None) -> str:
    moment = _coerce_datetime(value)
    return moment.strftime("%Y-%m-%d %H:%M:%S") if moment else "미확인"


def report_label_slug(value: str) -> str:
    normalized = re.sub(r"[^A-Za-z0-9._-]+", "-", (value or "").strip().lower())
    return normalized.strip("-") or "report"


def _safe_ticker_component(value: str, *, max_len: int = 32) -> str:
    return safe_ticker_component(value, max_len=max_len)


def report_artifact_prefix(ticker: str, created_at: datetime | str | None = None) -> str:
    return f"{report_timestamp_token(created_at)}_{_safe_ticker_component(ticker)}"


def build_report_artifact_filename(
    ticker: str,
    created_at: datetime | str | None,
    stem: str,
    suffix: str,
) -> str:
    return f"{report_artifact_prefix(ticker, created_at)}_{report_label_slug(stem)}{suffix}"


def build_indexed_report_artifact_filename(
    ticker: str,
    created_at: datetime | str | None,
    index: int,
    stem: str,
    suffix: str,
) -> str:
    return f"{index:02d}_{build_report_artifact_filename(ticker, created_at, stem, suffix)}"
