from __future__ import annotations

import re
from collections.abc import Callable, Iterable, Mapping
from concurrent.futures import ThreadPoolExecutor, as_completed
from contextvars import copy_context
from dataclasses import dataclass, field
from datetime import UTC, datetime
from time import perf_counter
from typing import Any, Literal

from .market_cards import build_market_summary_cards
from .panel_meta import build_panel_meta, extract_filing_entries

PLACEHOLDER_PREFIXES = (
    "<",
    "No ",
    "Error ",
)

type TopicStatus = Literal[
    "ok",
    "empty",
    "incomplete",
    "search_truncated",
    "unavailable",
    "historical_unavailable",
    "future_unavailable",
]
type BlockStatus = TopicStatus | Literal["partial"]

_TOPIC_STATUSES = frozenset(
    {
        "ok",
        "empty",
        "incomplete",
        "search_truncated",
        "unavailable",
        "historical_unavailable",
        "future_unavailable",
    }
)
_BLOCK_STATUSES = _TOPIC_STATUSES | {"partial"}


@dataclass(frozen=True)
class SourceBlockResult:
    """구조 상태를 잃지 않고 태스크 실행기를 통과하는 보조 소스 결과."""

    block: str
    status: BlockStatus
    fetched_at: str | None = None
    metadata: dict[str, Any] = field(default_factory=dict)

    def __post_init__(self) -> None:
        if self.status not in _BLOCK_STATUSES:
            raise ValueError(f"unsupported block status: {self.status}")
        topics = self.metadata.get("topics")
        if isinstance(topics, Mapping):
            for topic, value in topics.items():
                if not isinstance(value, Mapping):
                    raise ValueError(f"topic metadata must be a mapping: {topic}")
                status = value.get("status")
                if status not in _TOPIC_STATUSES:
                    raise ValueError(f"unsupported topic status for {topic}: {status}")


type TaskValue = str | SourceBlockResult
type TaskReturn = TaskValue | None

NON_BLOCKING_AUX_TASKS = frozenset({"prediction_markets", "rate_expectations"})


def now_iso() -> str:
    return datetime.now(UTC).replace(microsecond=0).isoformat().replace("+00:00", "Z")


def first_non_empty(mapping: Mapping[str, Any], keys: Iterable[str]) -> str | None:
    for key in keys:
        value = mapping.get(key)
        if value in (None, ""):
            continue
        text = str(value).strip()
        if text:
            return text
    return None


def first_present_value(mapping: Mapping[str, Any], keys: Iterable[str]) -> str:
    return first_non_empty(mapping, keys) or "-"


def to_float(value: Any) -> float | None:
    if value in (None, "", "-"):
        return None
    try:
        return float(str(value).replace(",", "").strip())
    except (TypeError, ValueError):
        return None


def is_placeholder(text: str | None) -> bool:
    value = (text or "").strip()
    if not value:
        return True
    return any(value.startswith(prefix) for prefix in PLACEHOLDER_PREFIXES)


def normalize_status(value: str | None) -> str:
    normalized = (value or "").strip().lower()
    if normalized in {"ok", "empty", "partial", "stale", "error"}:
        return normalized
    if not normalized:
        return "empty"
    return "error"


def derive_aggregate_status(statuses: list[str] | tuple[str, ...] | set[str]) -> str:
    normalized = [normalize_status(status) for status in statuses]
    if not normalized:
        return "empty"
    if "stale" in normalized:
        return "stale"
    if all(status == "empty" for status in normalized):
        return "empty"
    if all(status == "ok" for status in normalized):
        return "ok"
    if "ok" in normalized:
        return "partial"
    if "partial" in normalized:
        return "partial"
    return "error"


def derive_group_status(
    blocks: list[str] | tuple[str, ...],
    *,
    had_error: bool = False,
) -> str:
    if any(not is_placeholder(block) for block in blocks):
        return "partial" if had_error else "ok"
    return "error" if had_error else "empty"


def error_placeholder(label: str, exc: Exception) -> str:
    return f"<{label} unavailable: {exc}>"


def resolve_task_output(
    name: str,
    label: str,
    results: Mapping[str, TaskValue],
    errors: dict[str, Exception],
) -> str:
    if name in results:
        value = results[name]
        if isinstance(value, SourceBlockResult):
            raise TypeError(f"{name} is a structured source result; use resolve_source_block_result")
        return value
    if name in errors:
        return error_placeholder(label, errors[name])
    return ""


def resolve_source_block_result(
    name: str,
    results: Mapping[str, TaskValue],
    errors: Mapping[str, Exception],
    *,
    on_error: Callable[[Exception], SourceBlockResult],
) -> SourceBlockResult:
    if name in results:
        value = results[name]
        if not isinstance(value, SourceBlockResult):
            raise TypeError(f"{name} is a string source result; use resolve_task_output")
        return value
    if name in errors:
        return on_error(errors[name])
    return on_error(RuntimeError(f"{name} task was not enabled"))


def run_named_tasks(
    tasks: dict[str, Callable[[], TaskReturn]],
    *,
    max_workers: int | None = None,
) -> tuple[dict[str, TaskValue], dict[str, Exception], dict[str, int]]:
    if not tasks:
        return {}, {}, {}

    resolved_workers = max(1, min(max_workers or len(tasks), len(tasks)))
    results: dict[str, TaskValue] = {}
    errors: dict[str, Exception] = {}
    timings_ms: dict[str, int] = {}

    def _run_timed(task: Callable[[], TaskReturn]) -> tuple[TaskReturn, int]:
        started_at = perf_counter()
        value = task()
        return value, max(1, int((perf_counter() - started_at) * 1000))

    with ThreadPoolExecutor(max_workers=resolved_workers) as executor:
        future_map = {
            # ThreadPoolExecutor does not propagate ContextVar state by itself.
            # Copy once per task: a Context cannot be entered concurrently by
            # multiple workers.
            executor.submit(copy_context().run, _run_timed, task): name
            for name, task in tasks.items()
        }
        for future in as_completed(future_map):
            name = future_map[future]
            try:
                value, elapsed_ms = future.result()
            except Exception as exc:  # pragma: no cover - behavior verified via provider tests
                errors[name] = exc
                continue
            timings_ms[name] = elapsed_ms
            if value is None:
                results[name] = ""
            elif isinstance(value, SourceBlockResult):
                results[name] = value
            else:
                results[name] = str(value)

    for name in tasks:
        timings_ms.setdefault(name, 0)

    return results, errors, timings_ms


def estimate_sample_size(markdown: str | None) -> int | None:
    text = (markdown or "").strip()
    if not text or is_placeholder(text):
        return None
    bullet_count = sum(1 for line in text.splitlines() if line.strip().startswith("- "))
    if bullet_count:
        return bullet_count
    section_count = text.count("\n### ") + text.count("\n## ")
    return section_count or 1


def build_source_descriptor(
    name: str,
    markdown: str | None,
    *,
    reliability_tier: str,
    noise_level: str,
    market_relevance: str,
    last_refresh_at: str | None = None,
    cache_ttl_seconds: int | None = None,
    sample_size: int | None = None,
) -> dict[str, Any]:
    normalized = (markdown or "").strip()
    placeholder = is_placeholder(normalized)
    resolved_sample_size = sample_size if sample_size is not None else estimate_sample_size(normalized)
    return {
        "source": name,
        "status": "empty" if placeholder else "ok",
        "reliability_tier": reliability_tier,
        "sample_size": resolved_sample_size,
        "noise_level": noise_level,
        "market_relevance": market_relevance,
        "last_refresh_at": last_refresh_at,
        "cache_ttl_seconds": cache_ttl_seconds,
        "preview": "" if placeholder else normalized[:400],
    }


def markdown_sections(markdown: str) -> list[dict[str, Any]]:
    text = (markdown or "").strip()
    if not text:
        return []
    lines = text.splitlines()
    sections: list[dict[str, Any]] = []
    current: dict[str, Any] | None = None

    def ensure_current(title: str) -> dict[str, Any]:
        nonlocal current
        if current is None:
            current = {"title": title, "items": [], "paragraphs": []}
            sections.append(current)
        return current

    for raw_line in lines:
        line = raw_line.rstrip()
        stripped = line.strip()
        if not stripped:
            continue
        if stripped.startswith("### "):
            current = {"title": stripped[4:].strip(), "items": [], "paragraphs": []}
            sections.append(current)
            continue
        if stripped.startswith("## "):
            current = {"title": stripped[3:].strip(), "items": [], "paragraphs": []}
            sections.append(current)
            continue
        target = ensure_current("요약")
        if stripped.startswith("- "):
            target["items"].append(stripped[2:].strip())
        else:
            target["paragraphs"].append(stripped)
    return [section for section in sections if section["items"] or section["paragraphs"]]


def build_panel(
    title: str,
    markdown: str,
    *,
    kind: str,
    status: str | None = None,
    sources: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    normalized = (markdown or "").strip()
    sections = markdown_sections(normalized)
    return {
        "title": title,
        "kind": kind,
        "status": status or ("empty" if not normalized or is_placeholder(normalized) else "ok"),
        "markdown": normalized,
        "sections": sections,
        "meta": build_panel_meta(normalized, sections, kind=kind),
        "sources": [dict(source) for source in (sources or []) if isinstance(source, dict)],
    }


def normalize_panel_contract(panel: dict[str, Any]) -> dict[str, Any]:
    normalized = dict(panel or {})
    markdown = str(normalized.get("markdown") or "").strip()
    sections = normalized.get("sections")
    kind = str(normalized.get("kind") or "").strip()
    if not isinstance(sections, list):
        sections = markdown_sections(markdown)
    normalized["sections"] = sections
    rebuilt_meta = build_panel_meta(markdown, sections, kind=kind)
    existing_meta = normalized.get("meta")
    if isinstance(existing_meta, dict):
        rebuilt_meta = _merge_existing_panel_meta(rebuilt_meta, existing_meta)
    normalized["meta"] = rebuilt_meta
    normalized["sources"] = [
        dict(source)
        for source in (normalized.get("sources") or [])
        if isinstance(source, dict)
    ]
    return normalized


def _merge_existing_panel_meta(
    rebuilt_meta: dict[str, Any],
    existing_meta: dict[str, Any],
) -> dict[str, Any]:
    merged = dict(rebuilt_meta)
    preserved_list_keys = {
        "highlights",
        "key_facts",
        "statement_metrics",
        "statement_groups",
        "statement_history_groups",
        "report_entries",
        "filing_entries",
        "headline_entries",
        "community_entries",
    }
    preserved_dict_keys = {
        "company_profile",
        "statement_format",
    }
    for key in preserved_list_keys:
        value = existing_meta.get(key)
        if isinstance(value, list) and value:
            merged[key] = value
    for key in preserved_dict_keys:
        value = existing_meta.get(key)
        if isinstance(value, dict) and value:
            merged[key] = value
    existing_summary = str(existing_meta.get("summary") or "").strip()
    if existing_summary and not str(merged.get("summary") or "").strip():
        merged["summary"] = existing_summary
    return merged


def normalize_bundle_contract(bundle: dict[str, Any]) -> dict[str, Any]:
    normalized = dict(bundle or {})
    panels = normalized.get("panels")
    if isinstance(panels, dict):
        normalized["panels"] = {
            key: normalize_panel_contract(value if isinstance(value, dict) else {})
            for key, value in panels.items()
        }
    market = str(normalized.get("market") or "").strip().lower()
    analyst_blocks = normalized.get("analyst_blocks")
    if isinstance(analyst_blocks, dict):
        market_blocks = analyst_blocks.get("market")
        if isinstance(market_blocks, dict):
            existing_cards = normalized.get("market_summary_cards")
            if not isinstance(existing_cards, list) or not existing_cards:
                normalized["market_summary_cards"] = build_market_summary_cards(
                    market,
                    market_blocks,
                )
    return normalized


def merge_markdown_blocks(*blocks: str) -> str:
    normalized = [
        block.strip()
        for block in blocks
        if (block or "").strip() and not is_placeholder(block)
    ]
    return "\n\n".join(normalized)


def parse_simple_headlines(markdown: str) -> list[dict[str, str]]:
    items: list[dict[str, str]] = []
    for line in (markdown or "").splitlines():
        stripped = line.strip()
        if not stripped.startswith("- "):
            continue
        value = stripped[2:].strip()
        match = re.match(r"\[(?P<date>[^\]]+)\]\s*(?P<title>.*)", value)
        if match:
            items.append(
                {
                    "date": match.group("date").strip(),
                    "title": match.group("title").strip(),
                }
            )
        else:
            items.append({"date": "", "title": value})
    return items


__all__ = [
    "build_market_summary_cards",
    "build_panel",
    "build_panel_meta",
    "build_source_descriptor",
    "derive_aggregate_status",
    "derive_group_status",
    "error_placeholder",
    "estimate_sample_size",
    "extract_filing_entries",
    "first_non_empty",
    "first_present_value",
    "is_placeholder",
    "markdown_sections",
    "merge_markdown_blocks",
    "normalize_bundle_contract",
    "normalize_panel_contract",
    "normalize_status",
    "now_iso",
    "parse_simple_headlines",
    "resolve_task_output",
    "run_named_tasks",
    "to_float",
]
