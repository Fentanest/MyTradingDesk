from __future__ import annotations

from collections.abc import Callable, Iterable, Mapping
from dataclasses import dataclass
from time import monotonic
from typing import Any

from tradingagents.run_constants import ANALYST_ORDER, ANALYST_REPORT_MAP


@dataclass(frozen=True)
class AnalystNodeSpec:
    key: str
    agent_node: str
    clear_node: str
    report_key: str
    # Upstream metadata for the tool-round graph. The KR fork runs a
    # bundle-only graph (analysts read a pre-fetched context bundle instead of
    # calling live tools), so ``tool_node`` is carried but unused while
    # ``uses_tools`` stays False. GraphSetup rejects any spec that flips it.
    tool_node: str | None = None
    uses_tools: bool = False


@dataclass(frozen=True)
class AnalystExecutionPlan:
    specs: list[AnalystNodeSpec]


ANALYST_NODE_SPECS: dict[str, AnalystNodeSpec] = {
    "market": AnalystNodeSpec(
        key="market",
        agent_node="Market Analyst",
        clear_node="Msg Clear Market",
        report_key="market_report",
        tool_node="tools_market",
    ),
    "social": AnalystNodeSpec(
        # Wire key stays "social" for saved-config back-compat; the
        # user-facing label is "Sentiment Analyst" to match the rename
        # that landed in v0.2.5 (sentiment_analyst now ingests news +
        # StockTwits + Reddit, not just social media).
        key="social",
        agent_node="Sentiment Analyst",
        clear_node="Msg Clear Sentiment",
        report_key="sentiment_report",
        tool_node="tools_social",
    ),
    "news": AnalystNodeSpec(
        key="news",
        agent_node="News Analyst",
        clear_node="Msg Clear News",
        report_key="news_report",
        tool_node="tools_news",
    ),
    "fundamentals": AnalystNodeSpec(
        key="fundamentals",
        agent_node="Fundamentals Analyst",
        clear_node="Msg Clear Fundamentals",
        report_key="fundamentals_report",
        tool_node="tools_fundamentals",
    ),
}


def build_analyst_execution_plan(
    selected_analysts: Iterable[str],
) -> AnalystExecutionPlan:
    specs: list[AnalystNodeSpec] = []
    for analyst_key in selected_analysts:
        spec = ANALYST_NODE_SPECS.get(analyst_key)
        if spec is None:
            raise ValueError(f"unknown analyst key: {analyst_key}")
        specs.append(spec)

    if not specs:
        raise ValueError("at least one analyst must be selected")

    return AnalystExecutionPlan(specs=specs)


def get_initial_analyst_node(plan: AnalystExecutionPlan) -> str:
    return plan.specs[0].agent_node


class AnalystWallTimeTracker:
    def __init__(self, plan: AnalystExecutionPlan):
        self.plan = plan
        self._started_at: dict[str, float] = {}
        self._wall_times: dict[str, float] = {}

    def mark_started(self, analyst_key: str, started_at: float | None = None) -> None:
        if analyst_key not in ANALYST_NODE_SPECS:
            raise ValueError(f"unknown analyst key: {analyst_key}")
        self._started_at.setdefault(analyst_key, monotonic() if started_at is None else started_at)

    def mark_completed(
        self,
        analyst_key: str,
        completed_at: float | None = None,
    ) -> None:
        if analyst_key not in ANALYST_NODE_SPECS:
            raise ValueError(f"unknown analyst key: {analyst_key}")
        if analyst_key in self._wall_times:
            return
        started_at = self._started_at.get(analyst_key)
        if started_at is None:
            return
        finished_at = monotonic() if completed_at is None else completed_at
        self._wall_times[analyst_key] = max(0.0, finished_at - started_at)

    def get_wall_times(self) -> dict[str, float]:
        return dict(self._wall_times)

    def format_summary(self) -> str:
        parts = []
        for spec in self.plan.specs:
            duration = self._wall_times.get(spec.key)
            if duration is not None:
                label = spec.agent_node.removesuffix(" Analyst")
                parts.append(f"{label} {duration:.2f}s")
        if not parts:
            return "Analyst wall time: pending"
        return "Analyst wall time: " + " | ".join(parts)


def apply_research_team_status(
    agents: Iterable[str],
    status: str,
    update_agent_status: Callable[[str, str], None],
) -> None:
    for agent in agents:
        update_agent_status(agent, status)


def transition_analyst_statuses(
    *,
    selected_analysts: Iterable[str],
    chunk: Mapping[str, Any],
    agent_names: Mapping[str, str],
    target_key_for: Callable[[str], str],
    write_report: Callable[[str, str], None],
    has_report_for: Callable[[str], bool],
    update_agent_status: Callable[[str, str], None],
    bull_researcher_agent: str,
    is_agent_pending: Callable[[str], bool],
    wall_time_tracker: AnalystWallTimeTracker | None = None,
) -> None:
    """Advance analyst statuses from a chunk with caller-supplied storage adapters."""
    selected = list(selected_analysts)
    found_active = False

    if wall_time_tracker is not None:
        sync_analyst_tracker_from_chunk(wall_time_tracker, chunk)

    for analyst_key in ANALYST_ORDER:
        if analyst_key not in selected:
            continue

        agent_name = agent_names[analyst_key]
        report_key = ANALYST_REPORT_MAP[analyst_key]
        target_key = target_key_for(analyst_key)

        if chunk.get(report_key):
            write_report(target_key, chunk[report_key])

        has_report = has_report_for(target_key)
        if has_report:
            update_agent_status(agent_name, "completed")
        elif not found_active:
            update_agent_status(agent_name, "in_progress")
            found_active = True
        else:
            update_agent_status(agent_name, "pending")

    if (
        not found_active
        and selected
        and is_agent_pending(bull_researcher_agent)
    ):
        update_agent_status(bull_researcher_agent, "in_progress")


def sync_analyst_tracker_from_chunk(
    tracker: AnalystWallTimeTracker,
    chunk: dict[str, str],
    now: float | None = None,
) -> None:
    current_time = monotonic() if now is None else now
    active_found = False

    for spec in tracker.plan.specs:
        has_report = bool(chunk.get(spec.report_key))

        if has_report:
            tracker.mark_started(spec.key, started_at=current_time)
            tracker.mark_completed(spec.key, completed_at=current_time)
            continue

        if not active_found:
            tracker.mark_started(spec.key, started_at=current_time)
            active_found = True
