from __future__ import annotations

from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TESTS_DIR = Path(__file__).resolve().parent

SECTION_52_REQUIREMENT_TEXTS = {
    "기존 `entry/exit/risk` 구조를 최대한 유지한다.",
    "새 필드는 optional로 추가한다.",
    "기존 전략 문서는 수정 없이 계속 동작해야 한다.",
}
SECTION_52_DOCUMENT_ANCHORS = {
    "test_intraday_document_builder_yaml_coverage.py",
    "extended_risk_round_trip",
    "preset_yaml_validation",
}
SECTION_53_DOCUMENT_ANCHORS = {
    "test_intraday_document_watchbot_execution_coverage.py",
    "completed bar only evaluation",
    "no duplicate same-bar order",
}
