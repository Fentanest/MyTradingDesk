from pathlib import Path
import re


from .conftest import normalize_source

from .ui_components_contracts import extract_ts_functions

ROOT = Path(__file__).resolve().parents[2]
FE = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend" / "src"


def read(relative: str) -> str:
    return (FE / relative).read_text(encoding="utf-8")


def test_wts_keeps_import_and_execution_but_no_authoring_surface():
    formal_route = read("app/builder/page.tsx")
    workspace = read("components/board/builder/StrategyImportPage.tsx")
    assert "StrategyImportPage" in formal_route
    for consumer in ("parseYamlToBuilderState", "loadConfirmedStrategies", "saveStrategy"):
        assert consumer in workspace
    assert 'href="/watch-bot"' in workspace
    assert "backtestUrl" in workspace
    for removed in (
        "components/board/builder/BuilderWorkspacePage.tsx",
        "components/board/builder/BuilderDialog.tsx",
        "components/board/builder/editors/ConditionBuilder.tsx",
        "hooks/useStrategyBuilder.ts", "lib/builder/presets.ts",
    ):
        assert not (FE / removed).exists()
    assert not list((FE / "components/board/builder/editors").glob("*.tsx"))
    assert not (FE / "app/builder/wiki/page.tsx").exists()
    assert not (FE / "app/design-preview").exists()


def test_graph_trigger_contract_is_identical_in_rust_and_import_execution_module():
    expected = [
        ("bar_close", "봉 마감"),
        ("quote_tick", "실시간 시세 갱신"),
        ("session_open", "세션 시작"),
        ("session_close", "세션 종료"),
        ("order_fill", "주문 체결"),
        ("position_closed", "포지션 전량 청산"),
    ]
    rust = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "core-engine-rust"
        / "src"
        / "graph_runtime"
        / "model.rs"
    ).read_text(encoding="utf-8")
    frontend = read("generated/frontend-shared/strategy/runtimeSupport.ts")

    rust_block = re.search(
        r"WATCH_BOT_GRAPH_TRIGGERS:\s*\[&str;\s*6\]\s*=\s*\[(.*?)\];",
        rust,
        re.S,
    )
    assert rust_block is not None
    rust_values = re.findall(r'"([a-z_]+)"', rust_block.group(1))
    frontend_values = re.findall(r'value:\s*"([a-z_]+)"', frontend)
    frontend_contract = re.findall(
        r'value:\s*"([a-z_]+)"\s*,\s*label:\s*"([^"]+)"', frontend
    )
    assert rust_values == [value for value, _ in expected]
    assert frontend_values == [value for value, _ in expected]
    assert frontend_contract == expected
    assert "GRAPH_TRIGGER_DEFINITIONS" in read("lib/watch-bot-strategy.ts")


def test_imported_fill_event_condition_sources_serialize_and_execute():
    serializer = read("generated/frontend-shared/strategy/yamlSerializer.ts")
    rust_model = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "core-engine-rust"
        / "src"
        / "graph_runtime"
        / "model.rs"
    ).read_text(encoding="utf-8")
    rust_runtime = (
        ROOT
        / "apps"
        / "open-trading-api"
        / "core-engine-rust"
        / "src"
        / "graph_runtime"
        / "interpreter.rs"
    ).read_text(encoding="utf-8")

    assert any(template["head"] == 'event.' and len(template["spans"]) == 1
               and normalize_source(template["spans"][0]["expression"], language="ts") == normalize_source('left.eventField || "side"', language="ts")
               and template["spans"][0]["literal"] == ''
               for template in extract_ts_functions(serializer, templates=True))
    assert normalize_source('Value::String("event".to_string())', language="rust") in normalize_source(rust_model, language="rust")
    assert normalize_source('state.get(&format!("event.{field}"))', language="rust") in normalize_source(rust_runtime, language="rust")
