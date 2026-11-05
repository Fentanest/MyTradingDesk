"""SPLIT-P4B gate: reject every legacy candle storage/ingestion dependency."""
import json
from collections import Counter
from pathlib import Path

from .n13_f1_raw_consumer_contracts import _rust_tokens

RUST = Path(__file__).resolve().parents[2] / "apps/open-trading-api/core-engine-rust/src"
FORBIDDEN = {
    "data_integrity_ledger", "series_ledger_store", "candle_wal",
    "candle_ingestion", "candle_ingestion_fetch", "ingestion_coordinates",
    "ingestion_observability", "historical_reader", "candle_store",
    "us_candle_store", "weekend_period_queue", "coordinate_retry",
    "candle_csv", "candle_due", "candle_integrity", "candle_provenance", "us_candle_update", "call_ingestion_page", "IngestionPage",
}
# P4-b is complete only with an empty retained dependency allowance.
RETAINED = json.loads(Path(__file__).with_name("split_core_retained.json").read_text())["paths"]


def _dependencies(source):
    return [(name, position) for name, position in _rust_tokens(source) if name in FORBIDDEN]


def _check_references(actual, retained):
    expected = {path: row["references"] for path, row in retained.items()}
    assert all(row["reason"] and row["chain"] and row["references"] for row in retained.values())
    assert actual == expected, (
        "Unreviewed or stale candle dependency allowances:\n"
        + "\n".join(
            f"{path}: actual={actual.get(path, {})}, retained={expected.get(path, {})}"
            for path in sorted(actual.keys() | expected.keys())
            if actual.get(path) != expected.get(path)
        )
    )


def test_p4b_reference_scanner_checks_code_and_ignores_documentation_literals():
    assert not _dependencies('// data_integrity_ledger::entry();\nconst NOTE: &str = r#"data_integrity_ledger::entry()"#;')
    assert _dependencies('use crate::{data_integrity_ledger};')
    assert _dependencies('fn read() { data_integrity_ledger::entry(); }')


def test_p4b_allowance_rejects_new_references_and_empty_selection():
    import pytest
    retained = {"state.rs": {"reason": "startup recovery", "chain": "startup", "references": {"candle_wal": 1}}}
    _check_references({"state.rs": {"candle_wal": 1}}, retained)
    for actual in [{}, {"state.rs": {"candle_wal": 2}}, {"other.rs": {"candle_wal": 1}}]:
        with pytest.raises(AssertionError):
            _check_references(actual, retained)


def test_p4b_remaining_core_has_only_explicit_retained_candle_dependencies():
    assert RETAINED == {}, "legacy dependencies must not gain allowances"
    sources = sorted(RUST.rglob("*.rs"))
    assert sources, "empty core source selection"
    actual = {}
    for path in sources:
        counts = dict(Counter(name for name, _ in _dependencies(path.read_text())))
        if counts:
            actual[str(path.relative_to(RUST))] = counts
    _check_references(actual, RETAINED)


def test_p4b_deleted_entrypoints_cannot_return():
    main = (RUST / "main.rs").read_text()
    assert '"/api/market-calendar"' not in main
    assert "market_calendar_response" not in main
    for path in [
        "benchmark_store.rs", "investor_flow_store.rs", "nasdaq_master.rs",
        "store_routes.rs", "store_routes/today.rs", "store_routes/today_tests.rs",
        "series_ledger_store/tool.rs", "series_ledger_store/logical_tool.rs",
        "series_ledger_store/cleanup.rs", "candle_wal/identity_cleanup.rs",
    ]:
        assert not (RUST / path).exists(), path
    for module in FORBIDDEN:
        assert not (RUST / f"{module}.rs").exists(), module


def test_p4b_moved_wts_helpers_do_not_depend_on_removed_owners():
    for name in [
        "wts_calendar/types.rs", "history_cache/query_window.rs",
        "history_cache/provider.rs", "history_cache/revalidation.rs", "candle_time.rs",
    ]:
        assert not _dependencies((RUST / name).read_text()), name
    main = (RUST / "main.rs").read_text()
    assert "mod us_chart_reconcile;" not in main
    assert "us_ticker_identity::migration" not in main


def test_p4b_wts_startup_keeps_state_admission_and_catalog_refresh():
    main = (RUST / "main.rs").read_text()
    assert main.index("EngineState::new_with_state_owner()") < main.index("state.watch_bot.bootstrap")
    assert "master::refresh_kis_domestic" in main
    assert "Extension(Arc::new(wts_owner))" in main
