from __future__ import annotations

from pathlib import Path

import pytest

from tradingagents.dataflows.utils import replace_file

from .memory_log_storage_support import DECISION_BUY, make_log


def _tmp_files(directory: Path) -> list[Path]:
    return list(directory.glob("*.tmp"))


def test_memory_log_update_with_outcome_propagates_permission_error(
    tmp_path: Path, monkeypatch
) -> None:
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)

    def fail_replace(_src, _dst) -> None:
        raise PermissionError("locked")

    monkeypatch.setattr("tradingagents.dataflows.utils.os.replace", fail_replace)

    with pytest.raises(PermissionError, match="locked"):
        log.update_with_outcome("NVDA", "2026-01-10", 0.042, 0.021, 5, "Correct.")

    assert _tmp_files(tmp_path) == []


def test_memory_log_update_with_realized_execution_propagates_permission_error(
    tmp_path: Path, monkeypatch
) -> None:
    log = make_log(tmp_path)
    log.store_decision(
        "005930.KS", "2026-01-10", DECISION_BUY, research_run_id="run-exec-1"
    )

    def fail_replace(_src, _dst) -> None:
        raise PermissionError("locked-exec")

    monkeypatch.setattr("tradingagents.dataflows.utils.os.replace", fail_replace)

    with pytest.raises(PermissionError, match="locked-exec"):
        log.update_with_realized_execution(
            research_run_id="run-exec-1",
            ticker="005930.KS",
            raw_return=0.05,
            holding_days=3,
            evidence="filled",
        )

    assert _tmp_files(tmp_path) == []


def test_replace_file_ignore_permission_error_flag_compat(
    tmp_path: Path, monkeypatch
) -> None:
    target = tmp_path / "cache.json"
    target.write_text("old", encoding="utf-8")

    def fail_replace(_src, _dst) -> None:
        raise PermissionError("busy")

    monkeypatch.setattr("tradingagents.dataflows.utils.os.replace", fail_replace)

    replace_file(
        target,
        lambda temp: Path(temp).write_text("new", encoding="utf-8"),
        ignore_permission_error=True,
    )
    assert target.read_text(encoding="utf-8") == "old"
    assert _tmp_files(tmp_path) == []
