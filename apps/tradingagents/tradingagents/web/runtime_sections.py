from __future__ import annotations

import re
from typing import Any, Optional

from tradingagents.run_constants import (
    GROUPED_SECTION_COMPONENTS,
    GROUPED_SECTION_COMPONENT_TITLES,
)


def compose_grouped_section(run: Any, section_name: str) -> Optional[str]:
    if section_name == "investment_plan" and run.investment_debate_history:
        parts = [f"### 리서치 팀 토론 흐름\n{run.investment_debate_history}"]
        manager_decision = run.agent_reports.get("research_manager")
        if manager_decision:
            parts.append(f"### 리서치 매니저 결정\n{manager_decision}")
        return "\n\n".join(parts)

    if section_name == "final_trade_decision" and run.risk_debate_history:
        parts = [f"### 리스크 토론 흐름\n{run.risk_debate_history}"]
        final_decision = run.agent_reports.get("portfolio_manager")
        if final_decision:
            parts.append(f"### 포트폴리오 매니저 결정\n{final_decision}")
        return "\n\n".join(parts)

    component_keys = GROUPED_SECTION_COMPONENTS.get(section_name, [])
    if not component_keys:
        return run.report_sections.get(section_name)
    if len(component_keys) == 1:
        return run.agent_reports.get(component_keys[0]) or None

    component_titles = GROUPED_SECTION_COMPONENT_TITLES.get(section_name, {})
    parts = []
    for component_key in component_keys:
        content = run.agent_reports.get(component_key)
        if not content:
            continue
        heading = component_titles.get(component_key)
        parts.append(f"### {heading}\n{content}" if heading else content)
    return "\n\n".join(parts) if parts else None


def rebuild_grouped_sections(run: Any) -> None:
    for section_name in list(run.report_sections.keys()):
        run.report_sections[section_name] = compose_grouped_section(run, section_name)


def reconstruct_individual_reports_from_grouped(
    report_sections: dict[str, Optional[str]],
) -> dict[str, Optional[str]]:
    reconstructed: dict[str, Optional[str]] = {}
    single_section_map = {
        "market_report": "market_analyst",
        "sentiment_report": "sentiment_analyst",
        "news_report": "news_analyst",
        "fundamentals_report": "fundamentals_analyst",
        "trader_investment_plan": "trader",
    }
    for section_key, agent_key in single_section_map.items():
        if report_sections.get(section_key):
            reconstructed[agent_key] = report_sections.get(section_key)

    def extract_section_blob(markdown_text: Optional[str], headings: list[str]) -> Optional[str]:
        if not markdown_text:
            return None

        all_headings = [
            "### Bull Researcher Analysis",
            "### Bear Researcher Analysis",
            "### Research Manager Decision",
            "### Aggressive Analyst Analysis",
            "### Conservative Analyst Analysis",
            "### Neutral Analyst Analysis",
            "### Portfolio Manager Decision",
            "### 강세 리서처 분석",
            "### 약세 리서처 분석",
            "### 리서치 매니저 결정",
            "### 공격적 분석가 분석",
            "### 보수적 분석가 분석",
            "### 중립 분석가 분석",
            "### 포트폴리오 매니저 결정",
        ]
        boundary = "|".join(re.escape(item) for item in all_headings)
        for heading in headings:
            pattern = rf"{re.escape(heading)}\n(?P<body>.*?)(?=\n(?:{boundary})\n|\Z)"
            match = re.search(pattern, markdown_text, flags=re.S)
            if match:
                body = match.group("body").strip()
                if body:
                    return body
        return None

    investment_blob = report_sections.get("investment_plan")
    final_blob = report_sections.get("final_trade_decision")
    grouped_heading_map = {
        "bull_researcher": ["### Bull Researcher Analysis", "### 강세 리서처 분석"],
        "bear_researcher": ["### Bear Researcher Analysis", "### 약세 리서처 분석"],
        "research_manager": ["### Research Manager Decision", "### 리서치 매니저 결정"],
        "aggressive_analyst": ["### Aggressive Analyst Analysis", "### 공격적 분석가 분석"],
        "conservative_analyst": ["### Conservative Analyst Analysis", "### 보수적 분석가 분석"],
        "neutral_analyst": ["### Neutral Analyst Analysis", "### 중립 분석가 분석"],
        "portfolio_manager": ["### Portfolio Manager Decision", "### 포트폴리오 매니저 결정"],
    }
    for agent_key in ("bull_researcher", "bear_researcher", "research_manager"):
        extracted = extract_section_blob(investment_blob, grouped_heading_map[agent_key])
        if extracted:
            reconstructed[agent_key] = extracted
    for agent_key in ("aggressive_analyst", "conservative_analyst", "neutral_analyst", "portfolio_manager"):
        extracted = extract_section_blob(final_blob, grouped_heading_map[agent_key])
        if extracted:
            reconstructed[agent_key] = extracted
    return reconstructed


def refresh_report_views(run: Any) -> None:
    latest_section = None
    latest_content = None
    for section, content in run.report_sections.items():
        if content:
            latest_section = section
            latest_content = content
    run.current_report_section = latest_section
    run.current_report_markdown = latest_content
