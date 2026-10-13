from __future__ import annotations

import json
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[4]
DOCUMENT_PATH = (
    REPO_ROOT
    / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
)
TEMPLATES_DIR = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental"

DOCUMENT_SECTION_2_IDEA_REPRESENTATIVES = {
    "거래량 동반 볼린저 밴드 돌파": "bb_volume_breakout_3m",
    "RSI + EMA 기반 눌림목 진입": "rsi_ema_pullback_3m",
    "장 초반 첫 고가 기준 재돌파/정배열 전환": "opening_range_reclaim_3m",
    "MACD 오실레이터 다이버전스 반전": "macd_bull_divergence_3m",
    "VWAP 위 대칭 수렴 후 돌파": "vwap_compression_breakout_15m",
    "20이평 지지 + 스토캐스틱 슬로우 골든크로스": "ma20_stoch_pullback_15m",
    "ORB(Opening Range Breakout) 변형": "orb_supercycle_trail_15m",
}




def test_document_section_2_strategy_ideas_map_to_executed_representative_presets() -> None:
    document_text = DOCUMENT_PATH.read_text(encoding="utf-8")
    failures: list[str] = []

    for idea_text, strategy_id in DOCUMENT_SECTION_2_IDEA_REPRESENTATIVES.items():
        if idea_text not in document_text:
            failures.append(f"document section 2 missing strategy idea text: {idea_text}")
        if strategy_id not in document_text:
            failures.append(f"document section 2 missing representative preset id: {strategy_id}")
        if not (TEMPLATES_DIR / f"{strategy_id}.kis.yaml").exists():
            failures.append(f"missing representative template file: {strategy_id}")



    assert not failures, "\n".join(failures)
