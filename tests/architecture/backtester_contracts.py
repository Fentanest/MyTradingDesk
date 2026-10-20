from __future__ import annotations

from pathlib import Path


from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]


def test_strategy_preview_rejects_live_only_graphs_before_any_market_data_read():
    core = ROOT / "apps" / "open-trading-api" / "core-engine-rust" / "src"
    main = (core / "main.rs").read_text(encoding="utf-8")
    model = (core / "graph_runtime" / "model.rs").read_text(encoding="utf-8")

    execute_body = main.split("async fn execute_strategy(", 1)[1].split(
        "fn resolve_execute_runtime(", 1
    )[0]
    guard_at = execute_body.index("preview_unsupported_reason(&runtime)")
    for forbidden_before_guard in (
        "load_symbol_name_map",
        "history::fetch(",
        "history::context(",
        "series_fetch::fetch_feed_minute_candles_batch_checked(",
    ):
        assert execute_body.index(forbidden_before_guard) > guard_at

    assert normalize_source('graph_runtime::model::live_only_entry_triggers(plan)', language="rust") in normalize_source(main, language="rust")
    for trigger in ("quote_tick", "order_fill", "position_closed"):
        assert f'"{trigger}"' in model
    assert "LIVE_ONLY_SIMULATION_BLOCK_REASON" in main
    assert "모의실행에서는 '실전 전용' 평가 시점이 포함된 잡을 시작할 수 없습니다" in model
    assert normalize_source('"error_code": "live_only_preview_unsupported"', language="rust") in normalize_source(main, language="rust")
