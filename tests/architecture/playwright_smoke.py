from pathlib import Path


from .conftest import normalize_source

from .ui_components_contracts import extract_ts_functions

ROOT = Path(__file__).resolve().parents[2]
SPECS = ROOT / "tests" / "e2e" / "specs"


def _read(name: str) -> str:
    return (SPECS / name).read_text(encoding="utf-8")








def test_mutating_e2e_paths_are_opt_in_and_live_writes_are_absent():
    builder = _read("builder.desktop.spec.ts")
    agents = _read("agents.desktop.spec.ts")
    watch_bot = _read("watch-bot.desktop.spec.ts")
    builder_mobile = _read("builder.mobile.spec.ts")
    watch_bot_mobile = _read("watch-bot.mobile.spec.ts")
    desks_mobile = _read("desks.mobile.spec.ts")
    # W6 imports run in both projects through the offline suite. Its fixture
    # rejects every mutation not explicitly fulfilled by the spec.
    offline = (ROOT / "tests/e2e/support/n13-offline.ts").read_text(encoding="utf-8")
    assert 'from "../support/n13-offline"' in builder
    assert "builder.desktop.spec.ts" in builder_mobile
    assert "route.continue(" not in builder
    for route in (
        '**/api/workspace/strategy-builder/custom-strategies**',
        '**/custom-strategies/import',
        '**/api/strategies/execute',
        '**/api/strategies/validate',
        '**/dry-run/jobs',
    ):
        assert normalize_source(f'page.route("{route}",', language="ts") in normalize_source(builder, language="ts")
    assert normalize_source('if (method !== "GET") return { kind: "mutation" as const, pathname };', language="ts") in normalize_source(offline, language="ts")
    assert normalize_source('return route.fulfill(json({ error: "n13_mutation_not_owned_by_spec", path: match.pathname }, 451));', language="ts") in normalize_source(offline, language="ts")
    assert normalize_source('expect(counters.deniedMutations, "spec이 소유하지 않은 mutation").toBe(0);', language="ts") in normalize_source(offline, language="ts")
    assert 'AGENTS_MUTATION_E2E !== "1"' in agents
    assert 'WATCHBOT_DRY_MUTATION_E2E !== "1"' in watch_bot
    assert 'WATCHBOT_DRY_MUTATION_E2E !== "1"' in watch_bot_mobile
    assert 'DESK_ORDER_DRY_E2E !== "1"' in desks_mobile
    assert normalize_source('route("**/api/domestic-stock/order/execute"', language="ts") in normalize_source(desks_mobile, language="ts")
    assert normalize_source('confirmLiveHeader).toBeUndefined()', language="ts") in normalize_source(desks_mobile, language="ts")
    assert "WATCHBOT_LIVE_MUTATION_E2E" not in watch_bot
    assert "WATCHBOT_LIVE_MUTATION_E2E" not in watch_bot_mobile
    assert "X-Confirm-Live" not in watch_bot
