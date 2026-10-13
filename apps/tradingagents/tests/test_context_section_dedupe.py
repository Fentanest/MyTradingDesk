"""컨텍스트 블록은 같은 본문을 프롬프트에 두 번 싣지 않는다.

번들은 같은 텍스트를 여러 semantic 키로 노출하고(`news_block` ==
`domestic_media_block`, `note_highlights` == `official_note_sections_block` …),
일부 블록은 다른 블록들의 병합이다(`deep_dive_block`). 키별로 그대로 인쇄하면
같은 본문이 두세 번 실려 프롬프트 예산을 태우고, 모델에게는 **서로를 뒷받침하는
독립 출처 여러 개**로 읽힌다.
"""

from __future__ import annotations

from tradingagents.agents.utils.agent_utils import render_context_sections

LONG_A = "A" * 200
LONG_B = "B" * 200


def test_identical_bodies_are_printed_once():
    out = render_context_sections([("First", LONG_A), ("Second", LONG_A)])

    assert out.count(LONG_A) == 1
    assert "### First" in out and "### Second" in out
    # 두 번째는 본문 대신 첫 번째를 가리키는 한 줄이 된다.
    assert "identical to `### First` above" in out


def test_distinct_bodies_both_survive():
    out = render_context_sections([("First", LONG_A), ("Second", LONG_B)])

    assert LONG_A in out and LONG_B in out
    assert "not repeated" not in out


def test_short_bodies_are_never_collapsed():
    """플레이스홀더를 포인터로 바꾸면 오히려 길어진다."""
    short = "No broker-report digest was supplied."
    out = render_context_sections([("First", short), ("Second", short)])

    assert out.count(short) == 2


def test_empty_bodies_are_dropped_entirely():
    out = render_context_sections([("First", ""), ("Second", None), ("Third", LONG_A)])

    assert "### First" not in out and "### Second" not in out
    assert "### Third" in out


def test_nested_subsections_are_deduped_too():
    """병합 블록이 부모 블록을 품고 있는 경우.

    `deep_dive_block` 처럼 다른 블록들을 이어 붙인 블록은 중복이 최상위가 아니라
    한 단계 아래에 있다. 이걸 놓치면 fundamentals 프롬프트에서 수천 자가 반복된다.
    """
    child = f"### Detailed line items\n{LONG_A}"
    merged = f"### Filing body\n{LONG_B}\n\n{child}"

    out = render_context_sections([("Merged bundle", merged), ("Standalone", child)])

    assert out.count(LONG_A) == 1
    assert LONG_B in out


def test_first_occurrence_keeps_its_full_body():
    out = render_context_sections([("Kept", LONG_A), ("Pointer", LONG_A)])

    kept = out.index("### Kept")
    pointer = out.index("### Pointer")
    assert kept < pointer
    assert LONG_A in out[kept:pointer]
