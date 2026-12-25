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


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def _is_test_source(path: Path) -> bool:
    name = path.name
    return ".test." in name or ".spec." in name


def _source_files() -> list[Path]:
    files = [
        path
        for path in sorted(SRC.rglob("*"))
        if path.is_file()
        and path.suffix in SOURCE_SUFFIXES
        and not _is_test_source(path)
    ]
    assert files, "frontend source files must not be empty"
    return files


def _strip_css_comments(text: str) -> str:
    return re.sub(r"/\*.*?\*/", "", text, flags=re.S)


def _strip_js_comments(text: str) -> str:
    """Remove // and /* */ comments while preserving string/template bodies."""
    out: list[str] = []
    i = 0
    n = len(text)
    while i < n:
        ch = text[i]
        if ch in "\"'`":
            quote = ch
            out.append(ch)
            i += 1
            while i < n:
                c = text[i]
                out.append(c)
                if c == "\\" and i + 1 < n:
                    out.append(text[i + 1])
                    i += 2
                    continue
                i += 1
                if c == quote:
                    break
            continue
        if ch == "/" and i + 1 < n and text[i + 1] == "/":
            i += 2
            while i < n and text[i] not in "\r\n":
                i += 1
            continue
        if ch == "/" and i + 1 < n and text[i + 1] == "*":
            i += 2
            while i + 1 < n and not (text[i] == "*" and text[i + 1] == "/"):
                if text[i] == "\n":
                    out.append("\n")
                i += 1
            i += 2
            continue
        out.append(ch)
        i += 1
    return "".join(out)


def _clean_source(path: Path) -> str:
    text = _read(path)
    if path.suffix == ".css":
        return _strip_css_comments(text)
    return _strip_js_comments(text)


def _find_matching_brace(text: str, open_index: int) -> int:
    """Return index of the matching ``}`` for the brace at ``open_index``."""
    assert text[open_index] == "{"
    depth = 0
    i = open_index
    n = len(text)
    while i < n:
        ch = text[i]
        if ch in "\"'`":
            quote = ch
            i += 1
            while i < n:
                if text[i] == "\\":
                    i += 2
                    continue
                if text[i] == quote:
                    i += 1
                    break
                i += 1
            continue
        if ch == "{":
            depth += 1
        elif ch == "}":
            depth -= 1
            if depth == 0:
                return i
        i += 1
    raise AssertionError("unbalanced brace")


def _css_definitions(text: str) -> set[str]:
    return set(re.findall(r"(--[A-Za-z0-9_-]+)\s*:", _strip_css_comments(text)))


def _css_references(text: str) -> set[str]:
    return set(re.findall(r"var\(\s*(--[A-Za-z0-9_-]+)", text))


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


def _hex_luminance(value: str) -> float:
    raw = value.strip().strip(";").split()[0]
    assert re.fullmatch(r"#[0-9a-fA-F]{3}(?:[0-9a-fA-F]{3})?", raw), f"expected hex color, got {value!r}"
    digits = raw[1:]
    if len(digits) == 3:
        digits = "".join(ch * 2 for ch in digits)
    channels = [int(digits[i : i + 2], 16) / 255 for i in (0, 2, 4)]

    def linear(channel: float) -> float:
        return channel / 12.92 if channel <= 0.04045 else ((channel + 0.055) / 1.055) ** 2.4

    r, g, b = (linear(channel) for channel in channels)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b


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
