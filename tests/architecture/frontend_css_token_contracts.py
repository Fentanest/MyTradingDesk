"""WTS frontend CSS token architecture contracts.

Source-only checks (no browser).  They keep the WTS ``ds-*`` token vocabulary
closed: every ``var(--token)`` referenced from frontend source must resolve to
a token defined by the checked-in stylesheets (including module CSS) or
injected at runtime by the root layout / element styles, and dark mode must
define the core surface/ink ramp with the expected luminance bounds.
"""

from __future__ import annotations

import re
from pathlib import Path

from ._helpers import (
    clean_source as _clean_source,
    css_definitions as _css_definitions,
    css_references as _css_references,
    find_matching_brace as _find_matching_brace,
    frontend_source_files,
    hex_luminance as _hex_luminance,
    read_text as _read,
    strip_css_comments as _strip_css_comments,
    strip_js_comments as _strip_js_comments,
)


ROOT = Path(__file__).resolve().parents[2]
FRONTEND = ROOT / "apps" / "open-trading-api" / "strategy_builder" / "frontend"
SRC = FRONTEND / "src"
STYLESHEETS = (
    SRC / "app" / "globals.css",
    SRC / "generated" / "frontend-shared" / "design" / "tokens.css",
    SRC / "generated" / "frontend-shared" / "design" / "primitives.css",
    SRC / "generated" / "frontend-shared" / "design" / "tailwind-bridge.css",
    SRC / "app" / "markets" / "agents" / "agents.module.css",
    SRC / "components" / "board" / "indices" / "indices-workbench.css",
    SRC / "components" / "portfolio" / "portfolio.module.css",
)
SOURCE_SUFFIXES = {".ts", ".tsx", ".css"}


def _source_files() -> list[Path]:
    return frontend_source_files(SRC, SOURCE_SUFFIXES)


def _runtime_definitions() -> set[str]:
    defined: set[str] = set()
    layout = _clean_source(SRC / "app" / "layout.tsx")
    match = re.search(r"const\s+fallbackFontVars\s*=\s*\{(.*?)\}\s*as\s+CSSProperties", layout, flags=re.S)
    assert match, "layout.tsx must keep its inline fallbackFontVars contract"
    defined.update(re.findall(r"""["'](--[A-Za-z0-9_-]+)["']\s*:""", match.group(1)))
    for path in _source_files():
        if path.suffix not in {".ts", ".tsx"}:
            continue
        cleaned = _clean_source(path)
        defined.update(
            re.findall(
                r"""setProperty\(\s*["'](--[A-Za-z0-9_-]+)["']""",
                cleaned,
            )
        )
        # Inline style objects may declare custom properties directly, e.g.
        # `style={{ "--ds-comm-cols": postCols }}`.
        defined.update(
            re.findall(
                r"""["'](--ds-[A-Za-z0-9_-]+)["']\s*:""",
                cleaned,
            )
        )
    return defined


def test_all_referenced_css_custom_properties_are_defined():
    defined: set[str] = set()
    for stylesheet in STYLESHEETS:
        assert stylesheet.is_file(), f"missing stylesheet: {stylesheet.relative_to(ROOT)}"
        defined.update(_css_definitions(_read(stylesheet)))
    defined.update(_runtime_definitions())

    references: dict[str, set[str]] = {}
    for path in _source_files():
        cleaned = _clean_source(path)
        for token in _css_references(cleaned):
            references.setdefault(token, set()).add(str(path.relative_to(FRONTEND)))

    assert references, "expected at least one CSS var reference"
    missing = {token: sorted(files) for token, files in references.items() if token not in defined}
    assert not missing, (
        "undefined CSS custom properties referenced by WTS frontend: "
        + ", ".join(f"{token} ({', '.join(files)})" for token, files in sorted(missing.items()))
    )


def test_dark_mode_defines_core_surface_and_ink_tokens():
    tokens_css = _strip_css_comments(_read(SRC / "generated" / "frontend-shared" / "design" / "tokens.css"))
    block_match = re.search(r"""(?m)^\s*\[data-theme="dark"\]\s*\{""", tokens_css)
    assert block_match, 'tokens.css must define a [data-theme="dark"] token block'
    open_index = block_match.end() - 1
    close_index = _find_matching_brace(tokens_css, open_index)
    dark_block = tokens_css[open_index + 1 : close_index]
    dark_tokens: dict[str, str] = {}
    for name, value in re.findall(r"(--[A-Za-z0-9_-]+)\s*:\s*([^;]+);", dark_block):
        dark_tokens[name] = value.strip()

    core_tokens = (
        "--ds-canvas",
        "--ds-surface",
        "--ds-surface-sunken",
        "--ds-hairline",
        "--ds-ink",
        "--ds-ink-secondary",
        "--ds-ink-muted",
        "--ds-primary",
    )
    missing = [token for token in core_tokens if not dark_tokens.get(token)]
    assert not missing, f"dark mode missing core tokens: {missing}"
    assert _hex_luminance(dark_tokens["--ds-canvas"]) < 0.08, "--ds-canvas dark value must stay dark"
    assert _hex_luminance(dark_tokens["--ds-surface"]) < 0.12, "--ds-surface dark value must stay dark"
    assert _hex_luminance(dark_tokens["--ds-ink"]) > 0.6, "--ds-ink dark value must stay readable"

    globals_css = _strip_css_comments(_read(SRC / "app" / "globals.css"))
    media = re.search(r"@media\s*\(\s*prefers-color-scheme:\s*dark\s*\)\s*\{", globals_css)
    assert media, "globals.css must keep its prefers-color-scheme dark bridge"
    media_close = _find_matching_brace(globals_css, media.end() - 1)
    dark_media = globals_css[media.end() : media_close]
    assert re.search(r"--background\s*:\s*var\(--color-bg\)", dark_media)
    assert re.search(r"--foreground\s*:\s*var\(--color-text-primary\)", dark_media)
    assert re.search(r"--color-bg\s*:\s*var\(--ds-canvas\)", globals_css)
    assert re.search(r"--color-text-primary\s*:\s*var\(--ds-ink\)", globals_css)
