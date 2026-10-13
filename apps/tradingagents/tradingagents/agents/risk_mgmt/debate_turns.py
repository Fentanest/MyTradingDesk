"""Turn mechanics and shared prompt fragments for the three risk-debate analysts.

The Aggressive / Conservative / Neutral prompts differ only in persona and in
which two colleagues they answer.  Everything about *how a turn is structured* —
which round it is, whether the other seats have spoken yet, and what the turn
must look like when it is appended to the transcript the Portfolio Manager
reads — is identical, and keeping three hand-maintained copies is exactly how
the round bookkeeping went missing and how the output instructions ended up
contradicting themselves ("end with a labelled operating block" next to "output
without any special formatting").

Persona text stays in the three agent modules so each prompt is still readable
in one file; only the parts that must stay byte-identical live here.
"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Any

from tradingagents.agents.utils.agent_utils import append_markdown_block

__all__ = [
    "RISK_SPEAKER_ORDER",
    "RISK_OUTPUT_CONTRACT",
    "risk_round_number",
    "opponents_have_spoken",
    "build_rebuttal_rule",
    "build_round_directive",
    "build_risk_report_sections",
    "format_risk_debate_block",
    "append_risk_turn",
]

#: The router (``ConditionalLogic.should_continue_risk_analysis``) cycles the
#: seats in this fixed order, so ``count`` divided by the seat count is the
#: round number.
RISK_SPEAKER_ORDER = ("Aggressive", "Conservative", "Neutral")


RISK_OUTPUT_CONTRACT = """Output format — your turn is appended verbatim to a running transcript that the Portfolio Manager reads, so formatting discipline is part of the job:
- Write the argument itself as spoken debate: short paragraphs, no title line, no document headings (`#`, `##`, `###`), no tables.
- Do not declare a verdict for the meeting. A line such as "최종 결론", "최종 결정", or "Final decision" is the Portfolio Manager's call, not yours — you are one voice in the debate, not its chair.
- Keep the whole turn under roughly 800 words so the Portfolio Manager can read all three of us.
- End with a compact operating block. Render only that block in exactly this shape — these four English labels, one per line, nothing else after it:
**Preferred Sizing**: <portfolio weight and how you would stage it>
**Invalidation Trigger**: <price / flow / event level that kills the thesis>
**Monitoring Signal**: <what to watch and at what threshold>
**Hedge Stance**: <hedge or no hedge, and the instrument if hedging>"""


def risk_round_number(risk_debate_state: Mapping[str, Any]) -> int:
    """Return the 1-based round number of the turn that is about to be spoken."""
    try:
        count = int(risk_debate_state.get("count", 0) or 0)
    except (TypeError, ValueError):
        count = 0
    return max(count, 0) // len(RISK_SPEAKER_ORDER) + 1


def opponents_have_spoken(*responses: str) -> bool:
    """True when at least one of the other seats has already produced a turn."""
    return any((response or "").strip() for response in responses)


def build_rebuttal_rule(
    first_label: str,
    second_label: str,
    *,
    opponents_spoke: bool,
) -> str:
    """Return the rebuttal rule appropriate to what the transcript actually holds.

    The Aggressive analyst opens the risk debate with every ``current_*_response``
    still empty, yet the persona text orders it to answer "each point made by the
    conservative and neutral analysts".  The old one-line guard sat at the tail of
    a wall of text and lost; the invented positions then became the debate's real
    agenda.  Branching here means the losing instruction is not in the prompt at
    all on the opening turn.
    """
    if opponents_spoke:
        return (
            "Rebuttal rule: address only positions that appear verbatim in the blocks above. Quote or "
            "closely paraphrase the sentence you are answering before you answer it, and never invent a "
            f"position for the {first_label} or {second_label} analyst in order to knock it down."
        )
    return (
        f"Rebuttal rule: you are opening this debate. The {first_label} and {second_label} analysts have "
        "not spoken yet, so there is nothing to rebut — argue the trader's decision from the reports alone "
        f'and do not write a single sentence of the form "the {first_label} analyst says ..." or "the '
        f'{second_label} analyst says ...". Attributing a position to an analyst who has not spoken yet is '
        "a hard error: the position you invent for them becomes the agenda every later turn argues over, "
        "and the trader's actual proposal never gets independently checked."
    )


def build_round_directive(round_number: int) -> str:
    """Return the round-awareness directive for this turn."""
    if round_number <= 1:
        return (
            "Debate round: this is round 1, your opening turn. State your position once, in full."
        )
    return (
        f"Debate round: this is round {round_number}. Do not re-run an argument or an operating block you "
        "have already delivered — change only what the other analysts' newest turns force you to change, "
        "and name explicitly which of your earlier numbers you are revising and why. If nothing they said "
        "moves you, say so in two sentences and restate the operating block only."
    )


def build_risk_report_sections(state: Mapping[str, Any]) -> str:
    """Return the four analyst-report blocks under labels that match this fork.

    Upstream's labels ("Social Media Sentiment Report", "Latest World Affairs
    Report") are wrong here: the sentiment report merges official disclosures,
    domestic media and broker notes, and the news report is a ticker-first
    catalyst report.  The stale labels taught every downstream seat to discount
    the highest-reliability Korean primary sources as social-media noise.
    """
    # An analyst that was not selected leaves an empty report; printing it under
    # its label reads as a blank finding the debater then fills in (#1176).
    from tradingagents.agents.utils.agent_utils import report_or_absent

    return (
        f"Market Research Report: {report_or_absent(state['market_report'], 'market')}\n"
        "Multi-source Sentiment Report (official disclosures, domestic media, broker notes and retail "
        f"boards — not social media only): {report_or_absent(state['sentiment_report'], 'sentiment')}\n"
        "News and Catalyst Report (ticker catalysts first, then sector, then macro): "
        f"{report_or_absent(state['news_report'], 'news')}\n"
        f"Company Fundamentals Report: {report_or_absent(state['fundamentals_report'], 'fundamentals')}"
    )


def format_risk_debate_block(speaker: str, round_number: int, body: str) -> str:
    """Return a round-labelled transcript block for one risk-debate turn.

    The research debate already labels its turns; the risk debate concatenated
    raw ``history + "\\n" + argument``, so the Portfolio Manager could not tell
    which round a number came from and weighted a thrice-repeated argument as
    three independent reasons.
    """
    heading = f"### {speaker} Analyst — Round {round_number}"
    text = (body or "").strip()
    return f"{heading}\n{text}" if text else heading


def append_risk_turn(history: str, block: str) -> str:
    """Append one transcript block, keeping a blank line between turns."""
    return append_markdown_block(history, block)
