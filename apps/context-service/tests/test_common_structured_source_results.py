from __future__ import annotations

import pytest

from service.providers.common import (
    SourceBlockResult,
    resolve_source_block_result,
    resolve_task_output,
    run_named_tasks,
)


def test_run_named_tasks_preserves_string_none_and_structured_values() -> None:
    structured = SourceBlockResult(
        block="curve",
        status="ok",
        fetched_at="2026-08-20T20:30:00Z",
        metadata={"quote_source": "yfinance"},
    )

    results, errors, timings = run_named_tasks(
        {
            "text": lambda: "plain",
            "none": lambda: None,
            "structured": lambda: structured,
            "failure": lambda: (_ for _ in ()).throw(RuntimeError("boom")),
        }
    )

    assert results == {"text": "plain", "none": "", "structured": structured}
    assert str(errors["failure"]) == "boom"
    assert set(timings) == {"text", "none", "structured", "failure"}


def test_string_and_structured_resolvers_reject_the_wrong_value_kind() -> None:
    result = SourceBlockResult(block="signal", status="empty")
    with pytest.raises(TypeError, match="structured source result"):
        resolve_task_output("signal", "signal", {"signal": result}, {})

    with pytest.raises(TypeError, match="string source result"):
        resolve_source_block_result(
            "signal",
            {"signal": "plain"},
            {},
            on_error=lambda exc: SourceBlockResult(block=str(exc), status="unavailable"),
        )


def test_structured_resolver_delegates_error_metadata_to_adapter() -> None:
    result = resolve_source_block_result(
        "signal",
        {},
        {"signal": RuntimeError("upstream")},
        on_error=lambda exc: SourceBlockResult(
            block=f"unavailable: {exc}",
            status="unavailable",
            metadata={"reason": str(exc)},
        ),
    )
    assert result.status == "unavailable"
    assert result.metadata == {"reason": "upstream"}


def test_source_result_validates_block_and_topic_statuses() -> None:
    with pytest.raises(ValueError, match="unsupported block status"):
        SourceBlockResult(block="", status="typo")  # type: ignore[arg-type]

    with pytest.raises(ValueError, match="unsupported topic status"):
        SourceBlockResult(
            block="",
            status="partial",
            metadata={"topics": {"next_fomc": {"status": "partial"}}},
        )
