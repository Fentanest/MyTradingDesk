"""List splitting must not mistake in-sentence decimals for list markers.

``_split_text_items`` matched ``(?<!\\w)(\\d+)[.)]\\s*`` — with ``\\s*`` allowing
zero whitespace, that also fired inside ``PER 10.8배``, ``-39.2%`` and
``현재가(181.6만원)``. Because the replacement was a bare newline, the captured
digits were deleted rather than restored, corrupting the very price levels an
execution consumer reads out of ``invalidators`` / ``top_reasons``.
"""

from __future__ import annotations

import pytest

from tradingagents.report_manifest import _extract_markdown_field, _split_text_items

from .report_manifest_real_report_test_support import RESEARCH_PLAN_000660


@pytest.mark.unit
class TestSplitTextItems:
    def test_in_sentence_decimals_keep_all_their_digits(self):
        value = (
            "- **현재가(181.6만원) 근처에서 목표 비중의 50% 진입**\n"
            "- 현재 PER 10.8배(연율 환산), 52주 최고가 대비 -39.2% 하락한 수준"
        )

        items = _split_text_items(value)

        assert items == [
            "현재가(181.6만원) 근처에서 목표 비중의 50% 진입",
            "현재 PER 10.8배(연율 환산), 52주 최고가 대비 -39.2% 하락한 수준",
        ]

    def test_leading_numbered_markers_still_split(self):
        value = "1. 첫 번째 트리거\n2) 두 번째 트리거\n3. 세 번째 트리거"

        assert _split_text_items(value) == [
            "첫 번째 트리거",
            "두 번째 트리거",
            "세 번째 트리거",
        ]

    def test_inline_numbered_markers_still_split(self):
        assert _split_text_items("1) Demand 2) Margin resilience 3) Mix improvement") == [
            "Demand",
            "Margin resilience",
            "Mix improvement",
        ]

    def test_headings_and_sub_titles_are_not_items(self):
        value = (
            "## 🚨 Invalidate / Revisit 조건\n\n"
            "### 즉시 비중 축소 (Underweight/Sell 전환) 트리거:\n"
            "1. **VIX 25 돌파 + USD/KRW 1,550원 동시 발생** — 매크로 패닉 국면"
        )

        assert _split_text_items(value) == [
            "VIX 25 돌파 + USD/KRW 1,550원 동시 발생 — 매크로 패닉 국면",
        ]

    def test_real_run_invalidators_keep_their_levels(self):
        conditions = _extract_markdown_field(
            RESEARCH_PLAN_000660, "Invalidate / Revisit Conditions", block=True
        )

        items = _split_text_items(conditions)

        assert len(items) == 12
        assert items[0].startswith("2분기 실적 쇼크: 영업이익이 25조 원 미만(전분기 대비 -33% 이상)")
        assert "VIX 25 돌파 + USD/KRW 1,550원 동시 발생 — 매크로 패닉 국면" in items
        assert "대차 잔고 추이 (15.46억 주 → 14억 주 미만 감소 시 긍정)" in items

    def test_real_run_strategic_actions_keep_the_exit_ladder(self):
        actions = _extract_markdown_field(
            RESEARCH_PLAN_000660, "Strategic Actions", block=True
        )

        items = _split_text_items(actions)

        assert "1차 목표: 240~260만원 (PER 15~16배 수준, +32~43% 상승) → 진입 물량의 1/3 익절" in items
        assert "2차 목표: 310만원 (메리츠증권 목표가, +71%) → 추가 1/3 익절" in items
        assert "하드 스톱: 151.4만원 (볼린저 밴드 하단, SMA120=200일선 근처)" in items
