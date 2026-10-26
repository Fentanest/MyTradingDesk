"""SPLIT-P3G WTS calendar input seams; retained candle producers belong to P4.

The mixed intraday file's KR store response and store_routes/today remain candle
readers. Only begin_us is a WTS chart consumer. This fixed list does not classify
P3 chart/history cache work or allow arbitrary new legacy reads in these seams.
"""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
GO = ROOT / "apps/open-trading-api/api-gateway-go/handlers"
RUST = ROOT / "apps/open-trading-api/core-engine-rust/src"


def test_p3g_wts_calendar_consumers_have_no_legacy_reader():
    # The shared reader retains WTS validation; it must not fall back to the
    # retired ledger or bypass the process-owned reader installed by main.
    helper = (GO / "wts_calendar.go").read_text().split("func wtsCalendarForDeps", 1)[1].split("func (s *WTSCalendar) path", 1)[0]
    assert "if d.WTSCalendar != nil" in helper
    assert "return d.WTSCalendar" in helper
    assert "return NewWTSCalendar(d.DataRoot)" in helper
    main = (GO.parent / "main.go").read_text()
    assert "wtsCalendar := handlers.NewWTSCalendar(deps.DataRoot)" in main
    assert "deps.WTSCalendar = wtsCalendar" in main
    regions = {
        "shared reader": helper,
        "index freshness": (GO / "market_index_freshness.go").read_text(),
        "public query": (GO / "market_calendar_query.go").read_text(),
        "live entry": (RUST / "calendar_rules.rs").read_text().split("pub fn market_live_entry", 1)[1].split("/// Same live admission", 1)[0],
        "US intraday": (RUST / "intraday_adapter.rs").read_text().split("pub struct UsPending", 1)[1].split("pub fn us_chart", 1)[0],
    }
    for name, source in regions.items():
        for forbidden in [".MarketCalendar", "krDays(", "data_integrity_ledger::live_snapshot", "load_market_calendar(", "shared/market-calendar", "market-ledger.json", "d.RustEngine", "httpClientFactory"]:
            assert forbidden not in source, (name, forbidden)
        assert "wts_calendar::" in source or "NewWTSCalendar(" in source or "wtsCalendarForDeps(d).sessionSnapshot()" in source, name


def test_request_consumers_reuse_process_calendar_reader():
    for name in (
        "market_history_cache.go", "market_cache_today_window.go",
        "market_index_freshness.go", "market_index_time.go",
        "market_calendar_query.go", "market_us_minute_cache.go",
        "wts_official_projection.go", "calendar_contract.go",
    ):
        source = (GO / name).read_text()
        assert "NewWTSCalendar(" not in source, name
    assert "calendarReaderReadiness(d)" in (GO / "health.go").read_text()
    assert "wtsCalendarForDeps(d)" in (GO / "calendar_contract.go").read_text()
