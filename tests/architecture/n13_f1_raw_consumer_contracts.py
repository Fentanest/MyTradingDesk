"""N13-F1 exact boundary for raw candle-store consumers.

Trading consumers must enter through the historical proof loader. Store owners
and frozen performance fixtures are not discovered by a directory wildcard.
"""

from pathlib import Path
from functools import lru_cache
import re
import os
import subprocess

import pytest

# 저장소 지정 환경 변수는 cwd/-C 를 무시하고 다른 저장소를 읽거나 쓴다 — 판정에 쓰는 git 호출에서 제거한다.
_GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                       "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in _GIT_REPOSITORY_ENV}


ROOT = Path(__file__).resolve().parents[2]
EXECUTABLE_EXTENSIONS = {
    ".Dockerfile", ".c", ".cc", ".cjs", ".cpp", ".cs", ".cts", ".dpr", ".go",
    ".h", ".hpp", ".html", ".java", ".js", ".jsx", ".kt", ".kts",
    ".mjs", ".mts", ".pas", ".php", ".pl", ".py", ".rb", ".rs",
    ".sh", ".swift", ".ts", ".tsx",
}
EXECUTABLE_FILENAMES = {"Dockerfile", "Makefile"}

# These Delphi-adjacent suffixes are data/configuration, not executable source.
# They remain explicit because the legacy sample is owned upstream and must not
# silently turn into a scanner gap if executable Delphi code moves into them.
NON_EXECUTABLE_EXTENSION_EXCLUSIONS = {
    ".dfm": {"purpose": "Delphi form resource", "owner": "legacy KIS sample"},
    ".dproj": {"purpose": "Delphi project metadata", "owner": "legacy KIS sample"},
}

# Macro-enabled workbooks can contain VBA, but the repository scanner cannot
# inspect their binary containers.  Keep this path list exact: adding another
# workbook must name its purpose and owner instead of widening an extension
# wildcard.
NON_EXECUTABLE_FILE_EXCLUSIONS = {
    "apps/open-trading-api/legacy/rest/vba_sample.xlsm": {
        "purpose": "KIS REST API VBA example workbook",
        "owner": "legacy KIS REST sample",
    },
    "apps/open-trading-api/legacy/rest/한국투자증권 오픈API엑셀_샘플(국내주식시세주문).xlsm": {
        "purpose": "KIS domestic stock quote/order Excel VBA example workbook",
        "owner": "legacy KIS REST sample",
    },
}

# The top-level data tree is populated by runtime service volumes, not source
# checkout content.  Some of those service-owned directories are deliberately
# unreadable to the host user, so repo-wide source discovery must not descend
# into them.
RUNTIME_SOURCE_SCAN_EXCLUSIONS = {
    "data/**": {
        "purpose": "runtime service volume data",
        "owner": "deployed service volumes",
    },
}

# Explicit file + function + purpose + owner registry.  It is deliberately not
# derived from the current matches: stale entries and new callers both fail.
ALLOW = {}

RAW_MODULES = {"candle_store", "us_candle_store"}
RAW_READERS = {"read_for_timeframe", "read_for_timeframe_tail"}
from ._helpers import (
    RUST_FUNCTION,
    collect_raw_module_aliases,
    is_raw_module_path,
    raw_reader_references,
    rust_function,
    rust_function_at,
    rust_module_path,
    rust_tokens,
    use_entries,
)

_rust_tokens = rust_tokens
_use_entries = use_entries
_rust_module_path = rust_module_path


def _is_raw_module_path(
    path: tuple[str, ...],
    exported_alias_paths: set[tuple[str, ...]] | frozenset[tuple[str, ...]],
) -> bool:
    return is_raw_module_path(path, exported_alias_paths, RAW_MODULES)


def _is_exported_raw_alias_path(
    path: tuple[str, ...],
    exported_alias_paths: frozenset[tuple[str, ...]],
) -> bool:
    from ._helpers import is_exported_raw_alias_path

    return is_exported_raw_alias_path(path, exported_alias_paths)


def _collect_raw_module_aliases(
    sources: dict[str, str],
) -> tuple[frozenset[tuple[str, ...]], dict[str, frozenset[str]]]:
    return collect_raw_module_aliases(sources, RAW_MODULES)


def _raw_reader_references(
    path: str,
    source: str,
    exported_alias_paths: frozenset[tuple[str, ...]],
    local_aliases: dict[str, frozenset[str]],
) -> tuple[tuple[int, ...], tuple[str, ...]]:
    return raw_reader_references(
        path, source, exported_alias_paths, local_aliases, RAW_MODULES, RAW_READERS
    )


def _function_at(source: str, offset: int) -> tuple[str, str]:
    return rust_function_at(source, offset)


def _function(source: str, name: str) -> str:
    return rust_function(source, name)


def _check_sources(sources: dict[str, str]) -> tuple[set[tuple[str, str]], int]:
    assert sources, "empty executable source selection"
    exported_alias_paths, local_aliases = _collect_raw_module_aliases(sources)
    aliases: dict[str, list[str]] = {}
    references: dict[str, list[int]] = {}
    for path, source in sources.items():
        source_references, source_aliases = _raw_reader_references(
            path,
            source,
            exported_alias_paths,
            local_aliases,
        )
        if source_aliases:
            aliases[path] = source_aliases
        if source_references:
            references[path] = source_references
    assert not aliases, {"raw_reader_alias_or_import": aliases}

    matched: set[tuple[str, str]] = set()
    call_count = 0
    bodies: dict[tuple[str, str], str] = {}
    for path, offsets in references.items():
        source = sources[path]
        for offset in offsets:
            function, body = _function_at(source, offset)
            key = (path, function)
            matched.add(key)
            bodies[key] = body
            call_count += 1

    assert matched == set(ALLOW), {
        "unowned": sorted(matched - set(ALLOW)),
        "stale_allowance": sorted(set(ALLOW) - matched),
    }
    for key, contract in ALLOW.items():
        for token in contract["required"]:
            assert token in bodies[key], f"missing boundary {token!r}: {key}"

    return matched, call_count


@lru_cache(maxsize=1)
def _repo_sources() -> dict[str, str]:
    git_paths = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"],
        cwd=ROOT,
        env=_git_env(),
    ).decode().split("\0")
    rg_paths = subprocess.check_output(
        [
            "rg",
            "--files",
            "--hidden",
            "-0",
            *(
                option
                for path in RUNTIME_SOURCE_SCAN_EXCLUSIONS
                for option in ("--glob", f"!{path}")
            ),
        ],
        cwd=ROOT,
    ).decode().split("\0")
    paths = set(git_paths) | set(rg_paths)
    return {
        path: (ROOT / path).read_text(errors="replace")
        for path in paths
        if path
        and (
            Path(path).suffix in EXECUTABLE_EXTENSIONS
            or Path(path).name in EXECUTABLE_FILENAMES
        )
        and (ROOT / path).is_file()
        and ".git" not in Path(path).parts
    }
