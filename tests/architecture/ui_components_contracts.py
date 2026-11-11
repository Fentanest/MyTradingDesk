"""Repository layout contracts for split UI/backend regression surfaces.

P4b conclusion: LEAN's GatewayClient is now control-plane only, so the former
broker-history payload/response support tree is retired. The historical-store
provider contract and explicit absence tests replace it; keeping the old fixture
inventory was rejected because it would describe entrypoints production removed.

N13 conclusion: DeskResizable keeps the former maxHeight contract by default,
while the order-book-only contentMinimum path separates preferred and applied
height. Pinning the old JSX shorthand was rejected because it would hide that
opt-in ownership boundary instead of checking it.
"""

from __future__ import annotations

import json
import re
import shlex
import subprocess
from pathlib import Path

import pytest
import yaml

from .conftest import normalize_source, code_without_comments, parse_entries

ROOT = Path(__file__).resolve().parents[2]


def extract_ts_functions(source_path: Path | str, *, jsx: bool = False, templates: bool = False):
    """Read function bodies, JSX props, or template text/expressions with TypeScript."""
    script = ROOT / "tests/architecture/ts_ast_extract.mjs"
    from_stdin = jsx or templates
    try:
        result = subprocess.run(
            ["node", str(script), "--templates" if templates else "--jsx" if jsx else str(source_path)],
            input=str(source_path) if from_stdin else None,
            capture_output=True,
            text=True,
            check=False,
        )
    except FileNotFoundError as error:
        raise AssertionError("Node.js is required for the TypeScript AST contract") from error
    assert result.returncode == 0, f"TypeScript AST extraction failed: {result.stderr}"
    parsed = json.loads(result.stdout)
    return parsed if from_stdin else parsed["functions"]


def assert_market_rules_reset_contract(source_path: Path) -> None:
    functions = extract_ts_functions(source_path)
    kr_reset = functions.get("resetKrOverlay")
    common_reset = functions.get("resetCommonOverlay")
    assert kr_reset is not None, "missing resetKrOverlay declaration"
    assert common_reset is not None, "missing resetCommonOverlay declaration"
    assert "resetCommonOverlay" in kr_reset["calls"], "KR reset must call common reset"
    assert "next.orderbookMeta" in common_reset["deletes"], (
        "common reset must delete orderbookMeta"
    )
    assert "next.tiles" in common_reset["deletes"], "common reset must delete tiles"


def css_declarations(source: str, selector: str) -> dict[str, str]:
    """Compare selectors with whitespace folding only; consume every declaration."""
    rules = [body for head, body in re.findall(r"([^{}]+)\{([^{}]*)\}", code_without_comments(source))
             if " ".join(head.split()) == " ".join(selector.split())]
    assert len(rules) == 1, f"expected one CSS rule: {selector}"
    entries = parse_entries(rules[0], r"\s*([\w-]+)\s*:\s*([^;{}]+?)\s*(?:;\s*|$)")
    declarations = dict(entries)
    assert len(entries) == len(declarations), "duplicate CSS declaration"
    return declarations
















MARKET_RULES_DISCRIMINATION_CASES = (
    ("baseline", True),
    ("kr_copy", False),
    ("remove_orderbook_meta", False),
    ("remove_tiles", False),
    ("comment_kr_call", False),
    ("comment_orderbook_meta", False),
    ("comment_tiles", False),
    ("kr_comment_close", True),
    ("cross_function_comment_braces", False),
    ("nested_block", True),
    ("regex_kr_call", False),
    ("regex_orderbook_meta", False),
    ("regex_cross_function_braces", False),
    ("regex_close_brace", True),
    ("nested_template_kr_call", False),
    ("nested_template_tiles", False),
    ("template_interpolation_tiles", True),
)

MARKET_RULES_FAILURE_MESSAGES = {
    "kr_copy": "KR reset must call common reset",
    "comment_kr_call": "KR reset must call common reset",
    "cross_function_comment_braces": "KR reset must call common reset",
    "regex_kr_call": "KR reset must call common reset",
    "regex_cross_function_braces": "KR reset must call common reset",
    "nested_template_kr_call": "KR reset must call common reset",
    "remove_orderbook_meta": "common reset must delete orderbookMeta",
    "comment_orderbook_meta": "common reset must delete orderbookMeta",
    "regex_orderbook_meta": "common reset must delete orderbookMeta",
    "remove_tiles": "common reset must delete tiles",
    "comment_tiles": "common reset must delete tiles",
    "nested_template_tiles": "common reset must delete tiles",
}


def market_rules_discrimination_source(source: str, case: str) -> str:
    def replace_once(before: str, after: str) -> None:
        nonlocal source
        assert source.count(before) >= 1, f"missing mutation anchor: {before}"
        source = source.replace(before, after, 1)

    if case in {"kr_copy", "comment_kr_call", "cross_function_comment_braces"}:
        replacement = (
            "  // const next = resetCommonOverlay(overlay);\n"
            "  const next = { ...overlay };"
            if case == "comment_kr_call"
            else "  const next = { ...overlay };"
        )
        replace_once("  const next = resetCommonOverlay(overlay);", replacement)
    if case in {"remove_orderbook_meta", "comment_orderbook_meta"}:
        replace_once(
            "  delete next.orderbookMeta;",
            "  // delete next.orderbookMeta;" if case == "comment_orderbook_meta" else "",
        )
    if case in {"remove_tiles", "comment_tiles"}:
        replace_once(
            "  delete next.tiles;",
            "  // delete next.tiles;" if case == "comment_tiles" else "",
        )
    if case in {"kr_comment_close", "cross_function_comment_braces"}:
        replace_once(
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n",
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n"
            + ("  // }\n" if case == "kr_comment_close" else "  // {\n"),
        )
    if case == "cross_function_comment_braces":
        replace_once(
            "function krExpectedAxis(",
            "// }\nfunction krExpectedAxis(",
        )
    if case == "nested_block":
        replace_once(
            "  const next = resetCommonOverlay(overlay);",
            "  if (true) { const nested = { value: 1 }; void nested; }\n"
            "  const next = resetCommonOverlay(overlay);",
        )
    if case in {"regex_kr_call", "nested_template_kr_call"}:
        fake_call = (
            "  void /const next = resetCommonOverlay(overlay)/;\n"
            if case == "regex_kr_call"
            else "  void `outer ${`const next = resetCommonOverlay(overlay)`}`;\n"
        )
        replace_once(
            "  const next = resetCommonOverlay(overlay);",
            fake_call + "  const next = { ...overlay };",
        )
    if case == "regex_orderbook_meta":
        replace_once(
            "  delete next.orderbookMeta;",
            "  void /delete next.orderbookMeta/;",
        )
    if case in {"nested_template_tiles", "template_interpolation_tiles"}:
        replacement = (
            "  void `outer ${`delete next.tiles`}`;"
            if case == "nested_template_tiles"
            else "  void `outer ${`inner ${delete next.tiles}`}`;"
        )
        replace_once("  delete next.tiles;", replacement)
    if case in {"regex_cross_function_braces", "regex_close_brace"}:
        replace_once(
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n",
            "function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {\n"
            + ("  void /[{]/;\n" if case == "regex_cross_function_braces" else "  void /[}]/;\n"),
        )
    if case == "regex_cross_function_braces":
        replace_once(
            "  const next = resetCommonOverlay(overlay);",
            "  const next = { ...overlay };",
        )
        replace_once("function krExpectedAxis(", "void /[}]/;\nfunction krExpectedAxis(")
    assert case in {name for name, _ in MARKET_RULES_DISCRIMINATION_CASES}
    return source




















def test_frontend_test_script_collects_every_tracked_typescript_test():
    frontend = (
        ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend"
    )
    package = json.loads((frontend / "package.json").read_text(encoding="utf-8"))
    test_script = package["scripts"]["test"]
    globs = [token for token in shlex.split(test_script) if "*.test.ts" in token]
    assert globs

    tests = [
        path
        for suffix in ("*.test.ts", "*.test.tsx")
        for path in (frontend / "src").rglob(suffix)
        if "generated" not in path.relative_to(frontend).parts
    ]
    unmatched = [
        path.relative_to(frontend).as_posix()
        for path in tests
        if not any(path.relative_to(frontend).match(pattern) for pattern in globs)
    ]
    assert not unmatched, unmatched



def test_order_surfaces_keep_dry_run_controls():
    """Safety lint only; layout and internal controller wiring are not contracts."""
    panel = (ROOT / "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/DeskTradePanel.tsx").read_text(encoding="utf-8")
    assert "주문 점검 (전송 안 함)" in panel
    assert "실전 주문 동의" in panel
    assert '\"X-Confirm-Live\": \"yes\"' in panel
