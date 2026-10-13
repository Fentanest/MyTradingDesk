from __future__ import annotations

from datetime import datetime
from pathlib import Path

from tradingagents.report_artifacts import (
    build_report_artifact_filename,
    report_timestamp_display,
)
from tradingagents.report_manifest import build_report_manifest, write_report_manifest


def save_report_to_disk(
    final_state,
    ticker: str,
    save_path: Path,
    generated_at=None,
    *,
    analysis_date: str | None = None,
    run_id: str | None = None,
    market_profile: str | None = None,
    signal: str | None = None,
    report_docx_file: Path | None = None,
):
    """Save the full report tree and emit a machine-readable manifest."""
    save_path.mkdir(parents=True, exist_ok=True)
    sections = []

    analysts_dir = save_path / "1_analysts"
    analyst_parts = []
    if final_state.get("market_report"):
        analysts_dir.mkdir(exist_ok=True)
        (analysts_dir / build_report_artifact_filename(ticker, generated_at, "market", ".md")).write_text(
            final_state["market_report"],
            encoding="utf-8",
        )
        analyst_parts.append(("Market Analyst", final_state["market_report"]))
    if final_state.get("sentiment_report"):
        analysts_dir.mkdir(exist_ok=True)
        (analysts_dir / build_report_artifact_filename(ticker, generated_at, "sentiment", ".md")).write_text(
            final_state["sentiment_report"],
            encoding="utf-8",
        )
        analyst_parts.append(("Sentiment Analyst", final_state["sentiment_report"]))
    if final_state.get("news_report"):
        analysts_dir.mkdir(exist_ok=True)
        (analysts_dir / build_report_artifact_filename(ticker, generated_at, "news", ".md")).write_text(
            final_state["news_report"],
            encoding="utf-8",
        )
        analyst_parts.append(("News Analyst", final_state["news_report"]))
    if final_state.get("fundamentals_report"):
        analysts_dir.mkdir(exist_ok=True)
        (analysts_dir / build_report_artifact_filename(ticker, generated_at, "fundamentals", ".md")).write_text(
            final_state["fundamentals_report"],
            encoding="utf-8",
        )
        analyst_parts.append(("Fundamentals Analyst", final_state["fundamentals_report"]))
    if analyst_parts:
        content = "\n\n".join(f"### {name}\n{text}" for name, text in analyst_parts)
        sections.append(f"## I. Analyst Team Reports\n\n{content}")

    if final_state.get("investment_debate_state"):
        research_dir = save_path / "2_research"
        debate = final_state["investment_debate_state"]
        research_parts = []
        if debate.get("bull_history"):
            research_dir.mkdir(exist_ok=True)
            (research_dir / build_report_artifact_filename(ticker, generated_at, "bull", ".md")).write_text(
                debate["bull_history"],
                encoding="utf-8",
            )
            research_parts.append(("Bull Researcher", debate["bull_history"]))
        if debate.get("bear_history"):
            research_dir.mkdir(exist_ok=True)
            (research_dir / build_report_artifact_filename(ticker, generated_at, "bear", ".md")).write_text(
                debate["bear_history"],
                encoding="utf-8",
            )
            research_parts.append(("Bear Researcher", debate["bear_history"]))
        if debate.get("judge_decision"):
            research_dir.mkdir(exist_ok=True)
            (research_dir / build_report_artifact_filename(ticker, generated_at, "manager", ".md")).write_text(
                debate["judge_decision"],
                encoding="utf-8",
            )
            research_parts.append(("Research Manager", debate["judge_decision"]))
        if research_parts:
            content = "\n\n".join(f"### {name}\n{text}" for name, text in research_parts)
            sections.append(f"## II. Research Team Decision\n\n{content}")

    if final_state.get("trader_investment_plan"):
        trading_dir = save_path / "3_trading"
        trading_dir.mkdir(exist_ok=True)
        (trading_dir / build_report_artifact_filename(ticker, generated_at, "trader", ".md")).write_text(
            final_state["trader_investment_plan"],
            encoding="utf-8",
        )
        sections.append(f"## III. Trading Team Plan\n\n### Trader\n{final_state['trader_investment_plan']}")

    if final_state.get("risk_debate_state"):
        risk_dir = save_path / "4_risk"
        risk = final_state["risk_debate_state"]
        risk_parts = []
        if risk.get("aggressive_history"):
            risk_dir.mkdir(exist_ok=True)
            (risk_dir / build_report_artifact_filename(ticker, generated_at, "aggressive", ".md")).write_text(
                risk["aggressive_history"],
                encoding="utf-8",
            )
            risk_parts.append(("Aggressive Analyst", risk["aggressive_history"]))
        if risk.get("conservative_history"):
            risk_dir.mkdir(exist_ok=True)
            (risk_dir / build_report_artifact_filename(ticker, generated_at, "conservative", ".md")).write_text(
                risk["conservative_history"],
                encoding="utf-8",
            )
            risk_parts.append(("Conservative Analyst", risk["conservative_history"]))
        if risk.get("neutral_history"):
            risk_dir.mkdir(exist_ok=True)
            (risk_dir / build_report_artifact_filename(ticker, generated_at, "neutral", ".md")).write_text(
                risk["neutral_history"],
                encoding="utf-8",
            )
            risk_parts.append(("Neutral Analyst", risk["neutral_history"]))
        if risk_parts:
            content = "\n\n".join(f"### {name}\n{text}" for name, text in risk_parts)
            sections.append(f"## IV. Risk Management Team Decision\n\n{content}")

        if risk.get("judge_decision"):
            portfolio_dir = save_path / "5_portfolio"
            portfolio_dir.mkdir(exist_ok=True)
            (portfolio_dir / build_report_artifact_filename(ticker, generated_at, "decision", ".md")).write_text(
                risk["judge_decision"],
                encoding="utf-8",
            )
            sections.append(f"## V. Portfolio Manager Decision\n\n### Portfolio Manager\n{risk['judge_decision']}")

    generated_text = report_timestamp_display(generated_at)
    header = f"# Trading Analysis Report: {ticker}\n\nGenerated: {generated_text}\n\n"
    report_path = save_path / build_report_artifact_filename(
        ticker,
        generated_at,
        "complete_report",
        ".md",
    )
    report_path.write_text(header + "\n\n".join(sections), encoding="utf-8")
    manifest = build_report_manifest(
        final_state,
        ticker=ticker,
        analysis_date=analysis_date or datetime.now().strftime("%Y-%m-%d"),
        generated_at=generated_at,
        run_id=run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_path,
        report_docx_file=report_docx_file,
    )
    write_report_manifest(save_path, manifest)
    return report_path
