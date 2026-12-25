from __future__ import annotations

import logging

import pytest

from mtd_shared.yfinance_utils import (
    flatten_columns,
    safe_float,
    safe_int,
    safe_scalar,
    yf_retry,
)


class _FakeRateLimitError(Exception):
    pass


YFRateLimitError = _FakeRateLimitError


@pytest.mark.parametrize(
    ("raw", "expected"),
    [(None, 0), ("", 0), ("1,234", 1234), ("12.9", 12), ("bad", 0)],
)
def test_safe_int(raw, expected) -> None:
    assert safe_int(raw) == expected


@pytest.mark.parametrize(
    ("raw", "expected"),
    [(None, 0.0), ("", 0.0), ("1,234.5", 1234.5), ("bad", 0.0)],
)
def test_safe_float(raw, expected) -> None:
    assert safe_float(raw) == expected


def test_safe_scalar_handles_none_and_nan() -> None:
    assert safe_scalar(None) == "-"
    assert safe_scalar(float("nan")) == "-"
    assert safe_scalar(3.5) == "3.5"
    assert safe_scalar("abc") == "abc"


def test_flatten_columns_handles_tuples_and_plain() -> None:
    class Frame:
        columns = [("Close", "AAPL"), ("Note", "nan"), "Open"]

    assert flatten_columns(Frame()) == ["Close AAPL", "Note", "Open"]


def test_yf_retry_retries_only_rate_limit_errors() -> None:
    calls = []
    sleeps = []

    def flaky():
        calls.append(1)
        if len(calls) < 3:
            raise YFRateLimitError("limited")
        return "ok"

    result = yf_retry(
        flaky,
        max_retries=3,
        base_delay=2.0,
        sleep_fn=sleeps.append,
        is_rate_limit_fn=lambda exc: isinstance(exc, _FakeRateLimitError),
    )
    assert result == "ok"
    assert sleeps == [2.0, 4.0]


def test_yf_retry_propagates_other_errors() -> None:
    sleep = []
    with pytest.raises(ValueError):
        yf_retry(
            lambda: (_ for _ in ()).throw(ValueError("boom")),
            sleep_fn=sleep.append,
            is_rate_limit_fn=lambda exc: isinstance(exc, _FakeRateLimitError),
        )
    assert sleep == []


def test_yf_retry_reraises_after_max_retries() -> None:
    sleeps = []

    def always():
        raise YFRateLimitError("limited")

    with pytest.raises(YFRateLimitError):
        yf_retry(
            always,
            max_retries=1,
            sleep_fn=sleeps.append,
            is_rate_limit_fn=lambda exc: isinstance(exc, _FakeRateLimitError),
        )
    assert sleeps == [2.0]


def test_yf_retry_default_matcher_uses_class_name() -> None:
    seen = []
    with pytest.raises(_FakeRateLimitError):
        yf_retry(
            lambda: (_ for _ in ()).throw(_FakeRateLimitError("x")),
            max_retries=0,
            sleep_fn=seen.append,
            logger=logging.getLogger("test"),
        )
    assert seen == []
