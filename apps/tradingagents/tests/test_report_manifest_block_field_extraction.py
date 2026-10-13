"""Multi-line field values must survive extraction intact.

``_extract_markdown_field`` used ``\\s*`` between the label and its value, and
``\\s`` matches newlines. A label whose value started on the next line therefore
captured that next line — so ``**Strategic Actions**:`` followed by a blank line
was stored as the markdown heading that opened the block, and the entry/exit
ladder underneath it was thrown away (2026-07-27 ``000660.KS``).
"""

from __future__ import annotations

import pytest

from tradingagents.report_manifest import _extract_markdown_field

from .report_manifest_real_report_test_support import RESEARCH_PLAN_000660


@pytest.mark.unit
class TestBlockFieldExtraction:
    def test_block_value_is_not_replaced_by_its_opening_heading(self):
        actions = _extract_markdown_field(
            RESEARCH_PLAN_000660, "Strategic Actions", block=True
        )

        # The old parser returned exactly this heading and nothing else.
        assert actions != "## 📊 포지션 구축 전략: Overweight"
        assert actions.startswith("## 📊 포지션 구축 전략: Overweight")
        # Every section of the plan, including the exit ladder, is still there.
        assert "### 1. 초기 진입 (즉시 실행)" in actions
        assert "### 5. 익절 목표" in actions
        assert "**트레일링 스톱**: 240만원 돌파 이후 10% 트레일링 스톱 적용" in actions

    def test_block_stops_at_the_next_field_label(self):
        actions = _extract_markdown_field(
            RESEARCH_PLAN_000660, "Strategic Actions", block=True
        )

        assert "Invalidate / Revisit 조건" not in actions
        assert "**VIX 25 돌파" not in actions

    def test_block_is_not_truncated_by_its_own_bold_sub_bullets(self):
        """`- **포지션 규모**: …` looks like a label line but is part of the value."""
        actions = _extract_markdown_field(
            RESEARCH_PLAN_000660, "Strategic Actions", block=True
        )

        assert "- **포지션 규모**: 전체 포트폴리오 대비 최대 15~20%" in actions
        # Sections after that sub-bullet must not be cut off.
        assert "**2차 목표: 310만원**" in actions

    def test_invalidate_block_keeps_every_trigger(self):
        conditions = _extract_markdown_field(
            RESEARCH_PLAN_000660, "Invalidate / Revisit Conditions", block=True
        )

        assert conditions != "## 🚨 Invalidate / Revisit 조건"
        assert "VIX 25 돌파 + USD/KRW 1,550원 동시 발생" in conditions
        assert "SK하이닉스 자사주 매입 공시" in conditions

    def test_scalar_field_never_reaches_across_the_newline(self):
        """A label with an empty value yields None, not the following line."""
        text = "**Entry Price**: \n\n## 📊 포지션 구축 전략\n81500\n"

        assert _extract_markdown_field(text, "Entry Price") is None

    def test_scalar_field_stops_at_end_of_its_own_line(self):
        text = (
            "**Rating**: OVERWEIGHT\n"
            "Price Target: 90,000 - 94,000\n"
            "**Time Horizon**: 3M\n"
        )

        assert _extract_markdown_field(text, "Rating") == "OVERWEIGHT"

    def test_scalar_lookup_skips_an_empty_label_line_for_a_later_filled_one(self):
        text = "**Stop Loss**: \n\nsome prose\n\n**Stop Loss**: 1750000\n"

        assert _extract_markdown_field(text, "Stop Loss") == "1750000"
