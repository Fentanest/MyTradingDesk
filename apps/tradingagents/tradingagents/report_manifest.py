from __future__ import annotations

import hashlib
import json
import re
from datetime import datetime
from pathlib import Path
from typing import Any

REPORT_MANIFEST_FILE = "report_manifest.json"
STRUCTURED_REPORT_FILE = "structured_trade_plan.json"
_KOREA_CODE_RE = re.compile(r"^(?:A)?(\d{6})(?:\.(KS|KQ))?$", re.IGNORECASE)

# Every label the decision agents can emit (see ``tradingagents.agents.schemas``
# render helpers and their fallback label contracts). Block-valued fields run
# until the *next* one of these labels, so this tuple is the field separator for
# multi-line values — a generic "any bold text followed by a colon" rule would
# truncate a strategic-actions block at its own sub-bullets
# (``- **포지션 규모**: …``), which is how the exit ladder used to disappear.
_FIELD_LABELS = (
    "Recommendation",
    "Rationale",
    "Strongest Bull Reason",
    "Strongest Bear Reason",
    "Decisive Factor",
    "Adjacent Alternative",
    "Why Not Adjacent Alternative",
    "Strategic Actions",
    "Invalidate / Revisit Conditions",
    "Action",
    "Reasoning",
    "Entry Price",
    "Stop Loss",
    "Take Profit",
    "Position Sizing",
    "Rating",
    "Executive Summary",
    "Action Now",
    "Size Bias",
    "Confidence",
    "Investment Thesis",
    "Top 3 Reasons",
    "Price Target",
    "Time Horizon",
)
_FIELD_LABEL_ALT = "|".join(re.escape(label) for label in _FIELD_LABELS)
_NEXT_FIELD_RE = re.compile(
    rf"^[^\S\n]*(?:[-*•][^\S\n]*)?"
    rf"(?:\*\*(?:{_FIELD_LABEL_ALT})[^\S\n]*:?\*\*|(?:{_FIELD_LABEL_ALT})[^\S\n]*[:\-–—])"
    rf"|^[^\S\n]*FINAL TRANSACTION PROPOSAL",
    re.MULTILINE | re.IGNORECASE,
)


def _coerce_timestamp(value: datetime | str | None) -> str | None:
    if isinstance(value, datetime):
        return value.isoformat(timespec="seconds")
    if isinstance(value, str):
        text = value.strip()
        if text:
            for candidate in (text, text.replace("Z", "+00:00")):
                try:
                    return datetime.fromisoformat(candidate).isoformat(timespec="seconds")
                except ValueError:
                    continue
            for fmt in ("%Y-%m-%d %H:%M:%S", "%Y%m%d_%H%M%S"):
                try:
                    return datetime.strptime(text, fmt).isoformat(timespec="seconds")
                except ValueError:
                    continue
            return text
    return None


def _extract_markdown_field(
    markdown_text: str | None,
    label: str,
    *,
    block: bool = False,
) -> str | None:
    """Pull `value` out of an agent's markdown for a labelled field.

    LLM formatting drifts, so accept the common variants rather than only the
    strict ``**Label**: value`` form (which silently dropped entry/stop/target
    when the model bolded differently). Tries, in order: bold label with the
    colon outside or inside the bold, an optional leading list bullet, a dash
    separator, and finally a plain ``Label: value`` line. First match wins.

    Only *horizontal* whitespace (``[^\\S\\n]``) may sit between the label and
    its value. The previous ``\\s*`` also matched newlines, so a label whose
    value started on the next line silently captured that next line instead —
    which is how ``**Strategic Actions**:`` followed by a blank line ended up
    stored as the single string ``## 📊 포지션 구축 전략: Overweight``.

    ``block=True`` returns the whole multi-line value, up to the next known
    field label (see ``_FIELD_LABELS``) or the trader's closing
    ``FINAL TRANSACTION PROPOSAL`` line. Use it for fields the schema describes
    as multi-section text (strategic actions, invalidate / revisit conditions,
    top 3 reasons); scalar fields stay single-line so a following unlabelled
    prose line can never be swallowed into a price or a rating.
    """
    if not markdown_text:
        return None
    label_re = re.escape(label)
    # Optional leading bullet/number, label rendered bold (`**L**:` / `**L:**`)
    # or plain, separated by `:` or an en/em dash.
    heads = (
        rf"^[^\S\n]*(?:[-*•][^\S\n]*)?\*\*{label_re}[^\S\n]*:?\*\*[^\S\n]*[:\-–—]?[^\S\n]*",
        rf"^[^\S\n]*(?:[-*•][^\S\n]*)?\*\*{label_re}\*\*[^\S\n]*[:\-–—][^\S\n]*",
        rf"^[^\S\n]*(?:[-*•][^\S\n]*)?{label_re}[^\S\n]*[:\-–—][^\S\n]*",
    )
    for head in heads:
        for match in re.finditer(head, markdown_text, re.MULTILINE | re.IGNORECASE):
            rest = markdown_text[match.end():]
            if block:
                stop = _NEXT_FIELD_RE.search(rest)
                raw = rest[: stop.start()] if stop else rest
            else:
                raw = rest.split("\n", 1)[0]
            value = raw.strip()
            if "\n" not in value:
                # Strip surrounding markdown emphasis the value itself may carry.
                value = value.strip("*").strip()
            if value:
                return value
    return None


def _coerce_float(value: str | None) -> float | None:
    """Parse a price/number out of free text robustly.

    Handles currency symbols and units (₩, $, 원, KRW, USD), thousands commas,
    approximation markers (~, 약, about), and ranges (``50,000 - 52,000`` →
    midpoint) that previously made ``float()`` raise and drop the value entirely.
    """
    if value is None:
        return None
    text = str(value).strip()
    if not text:
        return None
    # Drop currency/units and approximation words so the digits remain.
    text = re.sub(r"(?i)\b(?:krw|usd|won|약|about|approx\.?)\b", " ", text)
    text = text.replace("₩", " ").replace("$", " ").replace("원", " ")
    text = text.replace(",", "").replace("~", " ").replace("≈", " ")
    # Collect numeric tokens (supports decimals and a leading sign).
    numbers = re.findall(r"[-+]?\d+(?:\.\d+)?", text)
    if not numbers:
        return None
    try:
        parsed = [float(token) for token in numbers]
    except ValueError:
        return None
    if not parsed:
        return None
    # A range like "50000 - 52000" → midpoint; a single value → itself.
    if len(parsed) >= 2 and re.search(r"\d\s*[\-–—]\s*\d", text):
        return (parsed[0] + parsed[1]) / 2.0
    return parsed[0]


def _sanitize_variable_token(value: str) -> str:
    return re.sub(r"[^A-Za-z0-9]+", "_", value.strip().upper()).strip("_")


def build_report_variable_name(prefix: str, analysis_date: str, ticker: str) -> str:
    suffix = _sanitize_variable_token(f"{analysis_date}_{ticker}")
    return f"{prefix}_{suffix or 'REPORT'}"


def ticker_aliases(ticker: str) -> list[str]:
    normalized = (ticker or "").strip().upper()
    if not normalized:
        return []

    aliases = {normalized}
    match = _KOREA_CODE_RE.fullmatch(normalized)
    if match:
        base_code = match.group(1)
        aliases.add(base_code)
        aliases.add(f"A{base_code}")
        suffix = (match.group(2) or "").upper()
        if suffix:
            aliases.add(f"{base_code}.{suffix}")
        else:
            aliases.add(f"{base_code}.KS")
            aliases.add(f"{base_code}.KQ")
        return sorted(aliases)

    if "." in normalized:
        aliases.add(normalized.split(".", 1)[0])
    return sorted(aliases)


def _stringify_scalar(value: Any) -> str | None:
    if value in (None, ""):
        return None
    if isinstance(value, float):
        if value.is_integer():
            return str(int(value))
        return f"{value}"
    return str(value)


def _build_variable_record(
    prefix: str,
    analysis_date: str,
    ticker: str,
    fields: dict[str, Any],
) -> dict[str, Any]:
    compact_fields = {
        key: value
        for key, value in fields.items()
        if value not in (None, "", [], {})
    }
    return {
        "name": build_report_variable_name(prefix, analysis_date, ticker),
        "value": ";".join(f"{key}={_stringify_scalar(value)}" for key, value in compact_fields.items()),
        "fields": compact_fields,
    }


# A list marker is "1." / "2)" with at least one space after it. Requiring that
# space is what separates a marker from a decimal: the old `(\d+)[.)]\s*` also
# fired inside `PER 10.8\ubc30`, `-39.2%`, `\ud604\uc7ac\uac00(181.6\ub9cc\uc6d0)` and \u2014 because the
# replacement dropped the captured digits \u2014 deleted `10`, `39`, `181` outright.
_LIST_MARKER_RE = re.compile(r"(?<![\w.])(?:[-*\u2022][^\S\n]*)?\d{1,2}[.)][^\S\n]+")


def _split_text_items(value: str | None) -> list[str]:
    if not value:
        return []
    normalized = re.sub(r"\r\n?", "\n", value.strip())
    # Section headings structure the block, they are never entries an execution
    # consumer can act on. Drop them whole, before the list-marker pass, so
    # `### 1. \ucd08\uae30 \uc9c4\uc785` cannot leave its title behind as a phantom item.
    normalized = "\n".join(
        line for line in normalized.split("\n") if not line.lstrip().startswith("#")
    )
    normalized = _LIST_MARKER_RE.sub("\n", normalized)
    items: list[str] = []
    for part in re.split(r"(?:\n+|;\s*)", normalized):
        cleaned = re.sub(r"^[\-\*\u2022\s]+", "", part.strip()).replace("**", "").strip()
        # A trailing colon marks a sub-title introducing the next lines.
        if not cleaned or cleaned.endswith(":"):
            continue
        items.append(cleaned)
    return items


def _confidence_from_rating(portfolio_rating: str | None, recommendation: str | None) -> str | None:
    value = (portfolio_rating or recommendation or "").strip().lower()
    if value in {"buy", "sell"}:
        return "high"
    if value in {"overweight", "underweight"}:
        return "medium-high"
    if value == "hold":
        return "medium"
    return None


def _build_max_loss_assumption(entry_price: float | None, stop_loss: float | None) -> dict[str, float] | None:
    if entry_price is None or stop_loss is None or entry_price == 0:
        return None
    price_move = round(abs(entry_price - stop_loss), 4)
    percent = round((price_move / abs(entry_price)) * 100, 4)
    return {
        "price_move": price_move,
        "percent_from_entry": percent,
    }


def _build_context_bundle_ref(
    context_bundle: dict[str, Any] | None,
    *,
    ticker: str,
    analysis_date: str,
    market_profile: str | None,
) -> dict[str, Any]:
    overview = (context_bundle or {}).get("overview") or {}
    payload = {
        "requested_ticker": overview.get("requested_ticker") or ticker,
        "normalized_ticker": overview.get("normalized_ticker") or ticker,
        "analysis_date": overview.get("analysis_date") or analysis_date,
        "market_profile": overview.get("market_profile") or market_profile,
        "bundle_status": (context_bundle or {}).get("status"),
        "source_count": len((context_bundle or {}).get("source_timings_ms") or {}),
    }
    digest = hashlib.sha1(
        json.dumps(payload, ensure_ascii=False, sort_keys=True).encode("utf-8"),
    ).hexdigest()[:12]
    payload["context_bundle_id"] = f"context-{digest}"
    return payload


def _extract_plan_components(final_state: dict[str, Any]) -> dict[str, Any]:
    research_plan_text = final_state.get("investment_plan") or ""
    trader_plan_text = final_state.get("trader_investment_plan") or ""
    portfolio_decision_text = final_state.get("final_trade_decision") or ""

    return {
        "research_plan_text": research_plan_text,
        "trader_plan_text": trader_plan_text,
        "portfolio_decision_text": portfolio_decision_text,
        "research_recommendation": _extract_markdown_field(research_plan_text, "Recommendation"),
        "strongest_bull_reason": _extract_markdown_field(research_plan_text, "Strongest Bull Reason"),
        "strongest_bear_reason": _extract_markdown_field(research_plan_text, "Strongest Bear Reason"),
        "decisive_factor": _extract_markdown_field(research_plan_text, "Decisive Factor"),
        "adjacent_alternative": _extract_markdown_field(research_plan_text, "Adjacent Alternative"),
        "why_not_adjacent_alternative": _extract_markdown_field(research_plan_text, "Why Not Adjacent Alternative"),
        "research_actions": _extract_markdown_field(
            research_plan_text, "Strategic Actions", block=True
        ),
        "research_invalidation": _extract_markdown_field(
            research_plan_text, "Invalidate / Revisit Conditions", block=True
        ),
        "trader_action": _extract_markdown_field(trader_plan_text, "Action"),
        # The Portfolio Manager is the last decision maker in the pipeline, so
        # the levels it restates override the trader's proposal. Without this
        # the execution layer receives a stop the PM already discarded during
        # the risk debate (2026-07-27 000660.KS: PM's first stop 1,750,000 vs
        # the manifest's 1,514,000, i.e. -16.6% instead of -3.6%).
        "entry_price": _coerce_float(
            _extract_markdown_field(portfolio_decision_text, "Entry Price")
            or _extract_markdown_field(trader_plan_text, "Entry Price")
        ),
        "stop_loss": _coerce_float(
            _extract_markdown_field(portfolio_decision_text, "Stop Loss")
            or _extract_markdown_field(trader_plan_text, "Stop Loss")
        ),
        "take_profit": _coerce_float(
            _extract_markdown_field(portfolio_decision_text, "Take Profit")
            or _extract_markdown_field(trader_plan_text, "Take Profit")
        ),
        "position_sizing": _extract_markdown_field(trader_plan_text, "Position Sizing"),
        "portfolio_rating": _extract_markdown_field(portfolio_decision_text, "Rating"),
        "action_now": _extract_markdown_field(portfolio_decision_text, "Action Now"),
        "size_bias": _extract_markdown_field(portfolio_decision_text, "Size Bias"),
        "decision_confidence": _extract_markdown_field(portfolio_decision_text, "Confidence"),
        "top_3_reasons": _extract_markdown_field(
            portfolio_decision_text, "Top 3 Reasons", block=True
        ),
        "decision_invalidation": _extract_markdown_field(
            portfolio_decision_text, "Invalidate / Revisit Conditions", block=True
        ),
        "price_target": _coerce_float(_extract_markdown_field(portfolio_decision_text, "Price Target")),
        "time_horizon": _extract_markdown_field(portfolio_decision_text, "Time Horizon"),
        "executive_summary": _extract_markdown_field(portfolio_decision_text, "Executive Summary"),
    }


def build_report_manifest(
    final_state: dict[str, Any],
    *,
    ticker: str,
    analysis_date: str,
    generated_at: datetime | str | None,
    run_id: str | None = None,
    market_profile: str | None = None,
    signal: str | None = None,
    report_file: str | Path | None = None,
    report_docx_file: str | Path | None = None,
) -> dict[str, Any]:
    normalized_ticker = (ticker or "").strip().upper()
    components = _extract_plan_components(final_state)

    research_recommendation = components["research_recommendation"]
    strongest_bull_reason = components["strongest_bull_reason"]
    strongest_bear_reason = components["strongest_bear_reason"]
    decisive_factor = components["decisive_factor"]
    adjacent_alternative = components["adjacent_alternative"]
    why_not_adjacent_alternative = components["why_not_adjacent_alternative"]
    research_actions = components["research_actions"]
    research_invalidation = components["research_invalidation"]
    trader_action = components["trader_action"]
    entry_price = components["entry_price"]
    stop_loss = components["stop_loss"]
    take_profit = components["take_profit"]
    position_sizing = components["position_sizing"]
    portfolio_rating = components["portfolio_rating"] or signal
    action_now = components["action_now"]
    size_bias = components["size_bias"]
    top_3_reasons = components["top_3_reasons"]
    decision_invalidation = components["decision_invalidation"]
    price_target = components["price_target"]
    time_horizon = components["time_horizon"]
    executive_summary = components["executive_summary"]

    entry_fields = {
        "analysis_date": analysis_date,
        "ticker": normalized_ticker,
        "action": trader_action or research_recommendation,
        "entry_price": entry_price,
        "stop_loss": stop_loss,
        "position_sizing": position_sizing,
        "signal": signal,
    }
    exit_fields = {
        "analysis_date": analysis_date,
        "ticker": normalized_ticker,
        "rating": portfolio_rating,
        "take_profit": take_profit,
        "price_target": price_target,
        "time_horizon": time_horizon,
        "signal": signal,
    }

    return {
        "schema_version": 1,
        "run_id": run_id,
        "ticker": normalized_ticker,
        "ticker_aliases": ticker_aliases(normalized_ticker),
        "analysis_date": analysis_date,
        "generated_at": _coerce_timestamp(generated_at),
        "market_profile": market_profile,
        "signal": signal,
        "research_plan": {
            "recommendation": research_recommendation,
            "strongest_bull_reason": strongest_bull_reason,
            "strongest_bear_reason": strongest_bear_reason,
            "decisive_factor": decisive_factor,
            "adjacent_alternative": adjacent_alternative,
            "why_not_adjacent_alternative": why_not_adjacent_alternative,
            "strategic_actions": research_actions,
            "invalidate_revisit_conditions": research_invalidation,
        },
        "trade_plan": {
            "trader_action": trader_action,
            "entry_price": entry_price,
            "stop_loss": stop_loss,
            "take_profit": take_profit,
            "position_sizing": position_sizing,
            "portfolio_rating": portfolio_rating,
            "action_now": action_now,
            "size_bias": size_bias,
            "top_3_reasons": top_3_reasons,
            "invalidate_revisit_conditions": decision_invalidation,
            "price_target": price_target,
            "time_horizon": time_horizon,
            "executive_summary": executive_summary,
        },
        "variables": {
            "entry": _build_variable_record("ENTRY_SIGNAL", analysis_date, normalized_ticker, entry_fields),
            "exit": _build_variable_record("EXIT_SIGNAL", analysis_date, normalized_ticker, exit_fields),
        },
        "artifacts": {
            "markdown_report": str(report_file) if report_file else None,
            "docx_report": str(report_docx_file) if report_docx_file else None,
        },
    }


def build_structured_report(
    final_state: dict[str, Any],
    *,
    ticker: str,
    analysis_date: str,
    generated_at: datetime | str | None,
    run_id: str | None = None,
    market_profile: str | None = None,
    signal: str | None = None,
    report_file: str | Path | None = None,
    report_docx_file: str | Path | None = None,
    context_bundle: dict[str, Any] | None = None,
) -> dict[str, Any]:
    normalized_ticker = (ticker or "").strip().upper()
    components = _extract_plan_components(final_state)
    recommendation = components["research_recommendation"]
    portfolio_rating = components["portfolio_rating"] or signal
    strategic_actions = components["research_actions"]
    combined_invalidators = [
        *(_split_text_items(components["research_invalidation"])),
        *(_split_text_items(components["decision_invalidation"])),
    ]
    context_bundle_ref = _build_context_bundle_ref(
        context_bundle,
        ticker=normalized_ticker,
        analysis_date=analysis_date,
        market_profile=market_profile,
    )

    return {
        "schema_version": 1,
        "report_version": 1,
        "run_id": run_id,
        "ticker": normalized_ticker,
        "ticker_aliases": ticker_aliases(normalized_ticker),
        "analysis_date": analysis_date,
        "generated_at": _coerce_timestamp(generated_at),
        "market_profile": market_profile,
        "signal": signal,
        "thesis": {
            "summary": components["executive_summary"] or strategic_actions,
            "recommendation": recommendation,
            "portfolio_rating": portfolio_rating,
            "strongest_bull_reason": components["strongest_bull_reason"],
            "strongest_bear_reason": components["strongest_bear_reason"],
            "decisive_factor": components["decisive_factor"],
            "adjacent_alternative": components["adjacent_alternative"],
            "why_not_adjacent_alternative": components["why_not_adjacent_alternative"],
            "top_reasons": _split_text_items(components["top_3_reasons"]),
        },
        "trade_plan": {
            "trader_action": components["trader_action"],
            "action_now": components["action_now"],
            "entry_price": components["entry_price"],
            "stop_loss": components["stop_loss"],
            # An executable first scale-out beats a valuation target: booking a
            # limit order at a 12-month price target is not the same trade.
            "take_profit": components["take_profit"] or components["price_target"],
            "take_profit_source": (
                "trade_plan" if components["take_profit"] else
                "price_target" if components["price_target"] else None
            ),
            "price_target": components["price_target"],
            "position_sizing_hint": components["position_sizing"] or components["size_bias"],
            "position_sizing": components["position_sizing"],
            "size_bias": components["size_bias"],
            "time_horizon": components["time_horizon"],
            # A rating-derived confidence is a restatement of the rating, not a
            # second signal — say which one this is so sizing rules that
            # multiply rating x confidence do not double-count it.
            "confidence": components["decision_confidence"]
            or _confidence_from_rating(portfolio_rating, recommendation),
            "confidence_source": (
                "model" if components["decision_confidence"] else "derived_from_rating"
            ),
            "invalidators": combined_invalidators,
            "required_confirmations": _split_text_items(strategic_actions),
            "strategic_actions": strategic_actions,
        },
        "risk": {
            "position_sizing_hint": components["position_sizing"] or components["size_bias"],
            "max_loss_assumption": _build_max_loss_assumption(
                components["entry_price"],
                components["stop_loss"],
            ),
        },
        "sources": {
            "context_bundle_id": context_bundle_ref["context_bundle_id"],
            "context_bundle": context_bundle_ref,
        },
        "variables": {
            "entry": _build_variable_record(
                "ENTRY_SIGNAL",
                analysis_date,
                normalized_ticker,
                {
                    "analysis_date": analysis_date,
                    "ticker": normalized_ticker,
                    "action": components["trader_action"] or recommendation,
                    "entry_price": components["entry_price"],
                    "stop_loss": components["stop_loss"],
                    "position_sizing": components["position_sizing"],
                    "signal": signal,
                },
            ),
            "exit": _build_variable_record(
                "EXIT_SIGNAL",
                analysis_date,
                normalized_ticker,
                {
                    "analysis_date": analysis_date,
                    "ticker": normalized_ticker,
                    "rating": portfolio_rating,
                    "take_profit": components["take_profit"] or components["price_target"],
                    "price_target": components["price_target"],
                    "time_horizon": components["time_horizon"],
                    "signal": signal,
                },
            ),
        },
        "artifacts": {
            "markdown_report": str(report_file) if report_file else None,
            "docx_report": str(report_docx_file) if report_docx_file else None,
        },
    }


def _report_json_path(report_dir: str | Path, filename: str) -> Path:
    return Path(report_dir) / filename


def _write_report_json(report_dir: str | Path, filename: str, payload: dict[str, Any]) -> Path:
    report_path = _report_json_path(report_dir, filename)
    report_path.write_text(
        json.dumps(payload, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )
    return report_path


def _load_report_json(report_dir: str | Path, filename: str) -> dict[str, Any] | None:
    report_path = _report_json_path(report_dir, filename)
    if not report_path.exists():
        return None
    try:
        return json.loads(report_path.read_text(encoding="utf-8"))
    except Exception:
        return None


def manifest_path_for(report_dir: str | Path) -> Path:
    return _report_json_path(report_dir, REPORT_MANIFEST_FILE)


def write_report_manifest(report_dir: str | Path, manifest: dict[str, Any]) -> Path:
    return _write_report_json(report_dir, REPORT_MANIFEST_FILE, manifest)


def structured_report_path_for(report_dir: str | Path) -> Path:
    return _report_json_path(report_dir, STRUCTURED_REPORT_FILE)


def write_structured_report(report_dir: str | Path, payload: dict[str, Any]) -> Path:
    return _write_report_json(report_dir, STRUCTURED_REPORT_FILE, payload)


def load_structured_report(report_dir: str | Path) -> dict[str, Any] | None:
    return _load_report_json(report_dir, STRUCTURED_REPORT_FILE)


def canonical_structured_report_path(
    results_root: str | Path,
    *,
    market_profile: str | None,
    ticker: str,
    analysis_date: str,
) -> Path:
    market = (market_profile or "auto").strip().lower() or "auto"
    safe_ticker = (ticker or "").strip().upper()
    return Path(results_root) / "structured" / market / safe_ticker / f"{analysis_date}.json"


def write_canonical_structured_report(
    results_root: str | Path,
    payload: dict[str, Any],
) -> Path:
    target = canonical_structured_report_path(
        results_root,
        market_profile=payload.get("market_profile"),
        ticker=payload.get("ticker") or "",
        analysis_date=payload.get("analysis_date") or "",
    )
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(
        json.dumps(payload, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )
    return target


def load_report_manifest(report_dir: str | Path) -> dict[str, Any] | None:
    return _load_report_json(report_dir, REPORT_MANIFEST_FILE)
