"""Pydantic schemas used by agents that produce structured output.

The framework's primary artifact is still prose: each agent's natural-language
reasoning is what users read in the saved markdown reports and what the
downstream agents read as context.  Structured output is layered onto the
three decision-making agents (Research Manager, Trader, Portfolio Manager)
so that:

- Their outputs follow consistent section headers across runs and providers
- Each provider's native structured-output mode is used (json_schema for
  OpenAI/xAI, response_schema for Gemini, tool-use for Anthropic)
- Schema field descriptions become the model's output instructions, freeing
  the prompt body to focus on context and the rating-scale guidance
- A render helper turns the parsed Pydantic instance back into the same
  markdown shape the rest of the system already consumes, so display,
  memory log, and saved reports keep working unchanged

Every render helper also carries a ``fallback_format_contract`` attribute
listing the exact markdown labels it emits.  When the structured call fails
and ``invoke_structured_or_freetext`` drops to plain generation, the schema is
no longer in play, so that contract is appended to the prompt instead —
otherwise ``report_manifest`` finds none of its labels and the whole
entry/exit contract required by project rule 8 silently becomes ``null``.
"""

from __future__ import annotations

from collections.abc import Callable
from enum import Enum
from typing import Literal, Optional, TypeVar

from pydantic import BaseModel, Field, field_validator

_RenderFn = TypeVar("_RenderFn", bound=Callable[..., str])

# Shared wording for every field the markdown parser reads back. The parser
# keeps multi-line blocks intact, so the detail is welcome — what breaks it is
# a value that starts on the *next* line, because then the label line is empty
# and the block begins with an unrelated heading.
_VALUE_ON_LABEL_LINE = (
    "Start this value on the same line as its label and never open it with a "
    "markdown heading or a blank line; put any detailed breakdown on the "
    "following lines."
)


def _fallback_contract(contract: str) -> Callable[[_RenderFn], _RenderFn]:
    """Attach a free-text label contract to a render helper.

    ``invoke_structured_or_freetext`` reads it off the render function, so the
    contract lives next to the renderer that defines the labels instead of
    being duplicated at every agent call site.
    """

    def decorate(render: _RenderFn) -> _RenderFn:
        render.fallback_format_contract = contract
        return render

    return decorate


def _build_label_contract(*labels: str) -> str:
    lines = "\n".join(labels)
    return (
        "\n\nFormat your answer as the following lines, in this order, one label "
        "per line with the value on the same line as its label. Keep the labels "
        "in English and in bold exactly as written even when the body text is in "
        "another language — automated execution reads them mechanically, and a "
        "value pushed onto the next line is lost:\n" + lines
    )

# LLMs sometimes write a placeholder string ("None", "N/A", ...) into an optional
# numeric field instead of omitting it. Coerce those to None so the structured
# call validates instead of erroring (#1058). Pydantic still parses real numeric
# strings ("189.5") to float.
_NULLISH_FLOAT = {"", "none", "n/a", "na", "null", "nil", "-", "tbd", "unknown"}


def _coerce_optional_float(value):
    """Normalise an LLM-written optional numeric field before validation.

    Three shapes show up in practice: a placeholder string ("None", "N/A") in
    place of an omitted value (#1058); a percentage where a price was asked for
    ("15%", #1288); and a human-formatted price ("$1,234.50"). A percentage
    cannot be salvaged into an absolute level -- reading "15%" as 15 would put a
    stop at $15 on a $600 stock -- so it is dropped like a placeholder, leaving
    one bad field to null out instead of failing the whole proposal. A formatted
    price is reduced to its number.

    Anything that is not a single number is dropped the same way. A range
    ("150-160") or a hedge ("around 150") would otherwise reach pydantic, fail
    validation, and discard the whole decision, losing every field the model got
    right along with the price.
    """
    if not isinstance(value, str):
        return value
    text = value.strip()
    if text.lower() in _NULLISH_FLOAT or text.endswith("%"):
        return None
    cleaned = text.replace(",", "").lstrip("$€£¥").strip()
    try:
        return float(cleaned)
    except ValueError:
        return None


# ---------------------------------------------------------------------------
# Shared rating types
# ---------------------------------------------------------------------------


class PortfolioRating(str, Enum):  # noqa: UP042 - Keep str/format as PortfolioRating.BUY; reports use .value.
    """5-tier rating used by the Research Manager and Portfolio Manager."""

    BUY = "Buy"
    OVERWEIGHT = "Overweight"
    HOLD = "Hold"
    UNDERWEIGHT = "Underweight"
    SELL = "Sell"


class TraderAction(str, Enum):  # noqa: UP042 - Keep str/format as TraderAction.BUY; reports use .value.
    """3-tier transaction direction used by the Trader.

    The Trader's job is to translate the Research Manager's investment plan
    into a concrete transaction proposal: should the desk execute a Buy, a
    Sell, or sit on Hold this round.  Position sizing and the nuanced
    Overweight / Underweight calls happen later at the Portfolio Manager.
    """

    BUY = "Buy"
    HOLD = "Hold"
    SELL = "Sell"


# ---------------------------------------------------------------------------
# Research Manager
# ---------------------------------------------------------------------------


class ResearchPlan(BaseModel):
    """Structured investment plan produced by the Research Manager.

    Hand-off to the Trader: the recommendation pins the directional view,
    the rationale captures which side of the bull/bear debate carried the
    argument, and the strategic actions translate that into concrete
    instructions the trader can execute against.
    """

    recommendation: PortfolioRating = Field(
        description=(
            "The investment recommendation. Exactly one of Buy / Overweight / "
            "Hold / Underweight / Sell. Conflicting arguments alone are not a "
            "reason to Hold: commit to the stronger side, sized by how "
            "decisively it wins. Choose Hold only when the evidence is still "
            "balanced after weighing, or too thin to support a call."
        ),
    )
    rationale: str = Field(
        description=(
            "Conversational summary of the key points from both sides of the "
            "debate. Explicitly include the strongest bull reason, the "
            "strongest bear reason, the decisive factor, and why this rating "
            "beats the nearest alternative. Speak naturally, as if to a teammate."
        ),
    )
    strongest_bull_reason: Optional[str] = Field(
        default=None,
        description="The single strongest bullish reason supporting the recommendation.",
    )
    strongest_bear_reason: Optional[str] = Field(
        default=None,
        description="The single strongest bearish reason that had to be weighed against the recommendation.",
    )
    decisive_factor: Optional[str] = Field(
        default=None,
        description="The decisive factor that ultimately tipped the recommendation.",
    )
    adjacent_alternative: Optional[str] = Field(
        default=None,
        description="The closest alternative rating that was rejected, for example Hold or Overweight.",
    )
    why_not_adjacent_alternative: Optional[str] = Field(
        default=None,
        description="Why the chosen rating is better than the closest rejected alternative.",
    )
    strategic_actions: str = Field(
        description=(
            "Concrete steps for the trader to implement the recommendation, "
            "including action-now guidance, position sizing guidance consistent "
            "with the rating and relative to a standard allocation (the research "
            "team does not see the caller's holdings; the trader and portfolio "
            "manager apply the actual position), entry and stop levels as plain numbers, the "
            "take-profit ladder, and invalidate / revisit conditions. "
            "Open with one self-contained sentence naming the action, the size, "
            "and the entry / stop / first take-profit levels in numbers, then "
            "break the plan out below it. " + _VALUE_ON_LABEL_LINE
        ),
    )
    invalidate_revisit_conditions: Optional[str] = Field(
        default=None,
        description=(
            "Specific invalidate / revisit conditions for the recommendation, as "
            "concrete checkable triggers with their levels — one trigger per "
            "line, or separated by `;`. " + _VALUE_ON_LABEL_LINE
        ),
    )


RESEARCH_PLAN_LABEL_CONTRACT = _build_label_contract(
    "**Recommendation**: <Buy|Overweight|Hold|Underweight|Sell>",
    "**Rationale**: <conversational summary of both sides>",
    "**Strongest Bull Reason**: <one reason>",
    "**Strongest Bear Reason**: <one reason>",
    "**Decisive Factor**: <what tipped it>",
    "**Adjacent Alternative**: <the closest rejected rating>",
    "**Why Not Adjacent Alternative**: <why the chosen rating wins>",
    "**Strategic Actions**: <action, size, entry / stop / take-profit numbers, then detail>",
    "**Invalidate / Revisit Conditions**: <concrete triggers with levels>",
)


@_fallback_contract(RESEARCH_PLAN_LABEL_CONTRACT)
def render_research_plan(plan: ResearchPlan) -> str:
    """Render a ResearchPlan to markdown for storage and the trader's prompt context."""
    return "\n".join([
        f"**Recommendation**: {plan.recommendation.value}",
        "",
        f"**Rationale**: {plan.rationale}",
        *(["", f"**Strongest Bull Reason**: {plan.strongest_bull_reason}"] if plan.strongest_bull_reason else []),
        *(["", f"**Strongest Bear Reason**: {plan.strongest_bear_reason}"] if plan.strongest_bear_reason else []),
        *(["", f"**Decisive Factor**: {plan.decisive_factor}"] if plan.decisive_factor else []),
        *(["", f"**Adjacent Alternative**: {plan.adjacent_alternative}"] if plan.adjacent_alternative else []),
        *(["", f"**Why Not Adjacent Alternative**: {plan.why_not_adjacent_alternative}"] if plan.why_not_adjacent_alternative else []),
        "",
        f"**Strategic Actions**: {plan.strategic_actions}",
        *(["", f"**Invalidate / Revisit Conditions**: {plan.invalidate_revisit_conditions}"] if plan.invalidate_revisit_conditions else []),
    ])


# ---------------------------------------------------------------------------
# Trader
# ---------------------------------------------------------------------------


class TraderProposal(BaseModel):
    """Structured transaction proposal produced by the Trader.

    The trader reads the Research Manager's investment plan and the analyst
    reports, then turns them into a concrete transaction: what action to
    take, the reasoning that justifies it, and the practical levels for
    entry, stop-loss, and sizing.
    """

    action: TraderAction = Field(
        description="The transaction direction. Exactly one of Buy / Hold / Sell.",
    )
    reasoning: str = Field(
        description=(
            "The case for this action, anchored in the analysts' reports and "
            "the research plan. Two to four sentences."
        ),
    )
    entry_price: float | None = Field(
        default=None,
        description=(
            "Optional entry price target as an absolute number in the instrument's "
            "quote currency (e.g. 189.5), never a percentage or a range. Omit it "
            "if you cannot state a specific level."
        ),
    )
    stop_loss: float | None = Field(
        default=None,
        description=(
            "Optional stop-loss as an absolute price in the instrument's quote "
            "currency (e.g. 172.0), never a percentage. Convert a percentage "
            "distance to the price level it implies, or omit it."
        ),
    )
    take_profit: float | None = Field(
        default=None,
        description=(
            "First take-profit / scale-out price in the instrument's quote "
            "currency, as a plain number (no currency symbol, no range). This is "
            "the level automated execution books the first tranche at, so give "
            "the price you would actually sell into — not a long-horizon "
            "valuation target. Fill it whenever the action is Buy or Sell."
        ),
    )
    position_sizing: str | None = Field(
        default=None,
        description="Optional sizing guidance, e.g. '5% of portfolio'.",
    )

    @field_validator("entry_price", "stop_loss", "take_profit", mode="before")
    @classmethod
    def _nullish_float_to_none(cls, v):
        return _coerce_optional_float(v)


TRADER_PROPOSAL_LABEL_CONTRACT = _build_label_contract(
    "**Action**: <Buy|Hold|Sell>",
    "**Reasoning**: <2-4 sentences>",
    "**Entry Price**: <number only>",
    "**Stop Loss**: <number only>",
    "**Take Profit**: <number only, the first scale-out level>",
    "**Position Sizing**: <e.g. 5% of portfolio>",
    "FINAL TRANSACTION PROPOSAL: **BUY/HOLD/SELL**",
)


@_fallback_contract(TRADER_PROPOSAL_LABEL_CONTRACT)
def render_trader_proposal(proposal: TraderProposal) -> str:
    """Render a TraderProposal to markdown.

    The trailing ``FINAL TRANSACTION PROPOSAL: **BUY/HOLD/SELL**`` line is
    preserved for backward compatibility with the analyst stop-signal text
    and any external code that greps for it.
    """
    parts = [
        f"**Action**: {proposal.action.value}",
        "",
        f"**Reasoning**: {proposal.reasoning}",
    ]
    if proposal.entry_price is not None:
        parts.extend(["", f"**Entry Price**: {proposal.entry_price}"])
    if proposal.stop_loss is not None:
        parts.extend(["", f"**Stop Loss**: {proposal.stop_loss}"])
    if proposal.take_profit is not None:
        parts.extend(["", f"**Take Profit**: {proposal.take_profit}"])
    if proposal.position_sizing:
        parts.extend(["", f"**Position Sizing**: {proposal.position_sizing}"])
    parts.extend([
        "",
        f"FINAL TRANSACTION PROPOSAL: **{proposal.action.value.upper()}**",
    ])
    return "\n".join(parts)


# ---------------------------------------------------------------------------
# Portfolio Manager
# ---------------------------------------------------------------------------


class PortfolioDecision(BaseModel):
    """Structured output produced by the Portfolio Manager.

    The model fills every field as part of its primary LLM call; no separate
    extraction pass is required. Field descriptions double as the model's
    output instructions, so the prompt body only needs to convey context and
    the rating-scale guidance.
    """

    rating: PortfolioRating = Field(
        description=(
            "The final position rating. Exactly one of Buy / Overweight / Hold / "
            "Underweight / Sell, picked based on the analysts' debate. "
            "Conflicting arguments alone are not a reason to Hold: commit to the "
            "stronger side, sized by how decisively it wins. Choose Hold only "
            "when the evidence is still balanced after weighing, or too thin to "
            "support a call."
        ),
    )
    executive_summary: str = Field(
        description=(
            "A concise action plan covering action now, size bias, entry "
            "strategy, key risk levels, and invalidate / revisit conditions. "
            "Two to four sentences."
        ),
    )
    action_now: Optional[str] = Field(
        default=None,
        description="Concrete action to take now, such as enter, add, trim, or wait.",
    )
    size_bias: Optional[str] = Field(
        default=None,
        description="Position sizing bias, for example small starter, full size, trim, or no exposure.",
    )
    confidence: Optional[Literal["low", "medium", "high"]] = Field(
        default=None,
        description=(
            "Confidence in this final rating, based on how consistent the risk "
            "debate was and how complete the underlying evidence is. Judge it "
            "independently — do not derive it from the rating itself. Use 'low' "
            "when the debate stayed genuinely split or a key data source was "
            "missing. Always fill this: when it is absent, downstream sizing "
            "falls back to a value mechanically derived from the rating, which "
            "carries no extra information."
        ),
    )
    investment_thesis: str = Field(
        description=(
            "Detailed reasoning anchored in specific evidence from the analysts' "
            "debate. Explicitly include the top 3 reasons for the decision and "
            "why this rating beats the nearest alternative. If prior lessons "
            "are referenced in the prompt context, incorporate them; otherwise "
            "rely solely on the current analysis."
        ),
    )
    top_3_reasons: Optional[str] = Field(
        default=None,
        description=(
            "Top 3 reasons supporting the final decision, as short numbered "
            "points ('1) … 2) … 3) …'). " + _VALUE_ON_LABEL_LINE
        ),
    )
    invalidate_revisit_conditions: Optional[str] = Field(
        default=None,
        description=(
            "Specific conditions that would invalidate the thesis or trigger a "
            "revisit, as concrete checkable triggers with their levels — one "
            "trigger per line, or separated by `;`. " + _VALUE_ON_LABEL_LINE
        ),
    )
    entry_price: float | None = Field(
        default=None,
        description=(
            "Final entry price authorised for execution, in the instrument's "
            "quote currency, as a plain number. Repeat the trader's level when "
            "you accept it; give your own number when the risk debate changed "
            "it. This overrides the trader's proposal downstream."
        ),
    )
    stop_loss: float | None = Field(
        default=None,
        description=(
            "Final stop-loss price authorised for execution, in the instrument's "
            "quote currency, as a plain number. When you mandate a staged stop, "
            "give the FIRST trigger here — that is the level automated execution "
            "must respect — and describe the rest in "
            "invalidate_revisit_conditions. This overrides the trader's proposal "
            "downstream."
        ),
    )
    price_target: float | None = Field(
        default=None,
        description=(
            "Take-profit / target price in the instrument's quote currency. This "
            "is the level automated execution books the position out at, so give "
            "the first scale-out level as a plain number (no currency symbol, no "
            "range) and describe any remaining ladder in the executive summary. "
            "Fill it whenever the debate supports any exit level at all."
        ),
    )
    time_horizon: str | None = Field(
        default=None,
        description=(
            "Expected holding period to reach the price target, e.g. "
            "'3-6 months' / '3~6개월'. Fill it whenever a price target is given."
        ),
    )

    @field_validator("price_target", "entry_price", "stop_loss", mode="before")
    @classmethod
    def _nullish_float_to_none(cls, v):
        return _coerce_optional_float(v)


PORTFOLIO_DECISION_LABEL_CONTRACT = _build_label_contract(
    "**Rating**: <Buy|Overweight|Hold|Underweight|Sell>",
    "**Executive Summary**: <2-4 sentences>",
    "**Action Now**: <enter / add / trim / wait, with the concrete first step>",
    "**Size Bias**: <sizing bias and the portfolio weight>",
    "**Confidence**: <low|medium|high>",
    "**Investment Thesis**: <detailed reasoning>",
    "**Top 3 Reasons**: <1) … 2) … 3) …>",
    "**Invalidate / Revisit Conditions**: <concrete triggers with levels>",
    "**Entry Price**: <number only>",
    "**Stop Loss**: <number only>",
    "**Price Target**: <number only>",
    "**Time Horizon**: <e.g. 3-6개월>",
)


@_fallback_contract(PORTFOLIO_DECISION_LABEL_CONTRACT)
def render_pm_decision(decision: PortfolioDecision) -> str:
    """Render a PortfolioDecision back to the markdown shape the rest of the system expects.

    Memory log, CLI display, and saved report files all read this markdown,
    so the rendered output preserves the exact section headers (``**Rating**``,
    ``**Executive Summary**``, ``**Investment Thesis**``) that downstream
    parsers and the report writers already handle.
    """
    parts = [
        f"**Rating**: {decision.rating.value}",
        "",
        f"**Executive Summary**: {decision.executive_summary}",
        *(["", f"**Action Now**: {decision.action_now}"] if decision.action_now else []),
        *(["", f"**Size Bias**: {decision.size_bias}"] if decision.size_bias else []),
        *(["", f"**Confidence**: {decision.confidence.capitalize()}"] if decision.confidence else []),
        "",
        f"**Investment Thesis**: {decision.investment_thesis}",
        *(["", f"**Top 3 Reasons**: {decision.top_3_reasons}"] if decision.top_3_reasons else []),
        *(["", f"**Invalidate / Revisit Conditions**: {decision.invalidate_revisit_conditions}"] if decision.invalidate_revisit_conditions else []),
    ]
    if decision.entry_price is not None:
        parts.extend(["", f"**Entry Price**: {decision.entry_price}"])
    if decision.stop_loss is not None:
        parts.extend(["", f"**Stop Loss**: {decision.stop_loss}"])
    if decision.price_target is not None:
        parts.extend(["", f"**Price Target**: {decision.price_target}"])
    if decision.time_horizon:
        parts.extend(["", f"**Time Horizon**: {decision.time_horizon}"])
    return "\n".join(parts)


# ---------------------------------------------------------------------------
# Sentiment Analyst
# ---------------------------------------------------------------------------


class SentimentBand(str, Enum):  # noqa: UP042 - Keep str/format as SentimentBand.BULLISH; reports use .value.
    """Discrete sentiment direction produced by the Sentiment Analyst.

    Six tiers keep the signal granular enough to be actionable while remaining
    small enough for every provider to map reliably from its JSON output.
    """

    BULLISH = "Bullish"
    MILDLY_BULLISH = "Mildly Bullish"
    NEUTRAL = "Neutral"
    MIXED = "Mixed"
    MILDLY_BEARISH = "Mildly Bearish"
    BEARISH = "Bearish"


class SentimentReport(BaseModel):
    """Structured sentiment report produced by the Sentiment Analyst.

    Replaces the previous free-form prose output so downstream consumers
    (dashboards, audit logs, PDF renderers, other agents) can read
    ``overall_band`` and ``overall_score`` without maintaining fragile regex
    fallbacks that drift with every model release. ``narrative`` preserves the
    rich source-by-source analysis; ``render_sentiment_report`` prepends a
    deterministic header so the saved report stays human-readable.
    """

    overall_band: SentimentBand = Field(
        description=(
            "Overall sentiment direction. Exactly one of: "
            "Bullish / Mildly Bullish / Neutral / Mixed / Mildly Bearish / Bearish. "
            "Use Mixed when sources point in clearly different directions. "
            "Use Neutral only when all sources are genuinely silent or non-committal."
        ),
    )
    overall_score: float = Field(
        ge=0.0,
        le=10.0,
        description=(
            "Numeric sentiment intensity on a 0–10 scale. "
            "0 = maximally bearish, 5 = neutral, 10 = maximally bullish. "
            "Guideline for consistency with overall_band: "
            "Bullish ~6.5–10, Mildly Bullish ~5.5–6.4, Neutral/Mixed ~4.5–5.5, "
            "Mildly Bearish ~3.5–4.4, Bearish ~0–3.4. "
            "Only the 0–10 bounds are enforced."
        ),
    )
    confidence: Literal["low", "medium", "high"] = Field(
        description=(
            "Confidence in the assessment based on data quality and sample size. "
            "Use 'low' when one or more sources returned a placeholder or fewer "
            "than 5 data points; 'medium' when data is present but sparse; "
            "'high' when all three sources returned substantive data."
        ),
    )
    narrative: str = Field(
        description=(
            "Full sentiment report. Do NOT restate the overall direction, score, "
            "or confidence anywhere in this text — they are rendered as a header "
            "above it. Cover, in order: "
            "(1) source-by-source breakdown with specific evidence (cite message "
            "counts, ratios, notable posts); "
            "(2) a reliability-weighting table with columns source / reliability "
            "tier / sample size / sentiment direction / confidence contribution; "
            "(3) cross-source divergences and alignments; "
            "(4) dominant narrative themes; "
            "(5) catalysts and risks surfaced by the data; "
            "(6) a markdown table summarising key sentiment signals, their "
            "direction, source, and supporting evidence. "
            "Keep it informative and substantive: develop each section thoroughly "
            "with concrete evidence so every point adds new signal for the trader."
        ),
    )


SENTIMENT_REPORT_LABEL_CONTRACT = (
    "\n\nFormat your answer with these two header lines first, exactly as "
    "written, then the report body below them — automated consumers read the "
    "header mechanically, so keep the labels in English and in bold even when "
    "the body is in another language:\n"
    "**Overall Sentiment:** **<Bullish|Mildly Bullish|Neutral|Mixed|"
    "Mildly Bearish|Bearish>** (Score: <0-10 with one decimal>/10)\n"
    "**Confidence:** <Low|Medium|High>\n"
    "Do not repeat the direction, score, or confidence anywhere in the body."
)


@_fallback_contract(SENTIMENT_REPORT_LABEL_CONTRACT)
def render_sentiment_report(report: SentimentReport) -> str:
    """Render a SentimentReport to the markdown shape the rest of the system expects.

    The structured header (band + score + confidence) is prepended to the
    narrative so the saved report is both human-readable and machine-parseable
    without regex.
    """
    return "\n".join([
        f"**Overall Sentiment:** **{report.overall_band.value}** "
        f"(Score: {report.overall_score:.1f}/10)",
        f"**Confidence:** {report.confidence.capitalize()}",
        "",
        report.narrative,
    ])
