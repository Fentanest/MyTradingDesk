"""국장 지수 컨텍스트 — 벤치마크 + 업종 지수 + 필라델피아 반도체(SOX).

시장 애널리스트는 종목 하나만 보고 있어서 **시스템적 하락과 종목 고유 악재를
구분할 수 없었다.** 실측 보고서가 매번 "시장 전체 컨텍스트: KOSPI 지수, 반도체
섹터 지수 동향 없음 -> 시스템적 위험 vs 종목 고유 요인 구분 불가"를 신뢰도 하락
사유로 적었다. 실제로 2026-07-28 SK하이닉스 -14.65% 는 KOSPI -11%대, KRX 반도체
-13.92% 와 나란히 놓고 봐야 "업종 전체가 무너진 날"로 읽힌다.

업종 매핑은 DART 의 KSIC 업종코드(`induty_code`)로 한다. KRX 종목기본정보의
`SECT_TP_NM` 은 유가증권 종목에서 비어 있어 쓸 수 없다. 매핑이 안 되면 벤치마크와
업종 등락 리더보드만 싣는다 — 틀린 업종을 붙이느니 없는 편이 낫다.

SOX(필라델피아 반도체지수)는 미국장 종가라 국장 익일 세션에 선행한다. SPLIT-P3F부터
``^SOX``는 코어 캐시를 통해 요청하며, 지원되지 않거나 검증이 안 된 상태를
분석 입력에 남긴다. yfinance 직접 조회는 같은 지수의 별도 가격 권위라 기각했다.
"""

from __future__ import annotations

import logging
from datetime import datetime, timedelta
from typing import Any, Dict, List, Optional

from ._clock import KST
from .candle_store import CandleStoreError, ContextCandleStore
from .kr_krx import fetch_krx_index_rows, resolve_korean_ticker_symbol

logger = logging.getLogger(__name__)

SOX_SYMBOL = "^SOX"

# 벤치마크: 시장 -> (지수 데이터셋, 지수명)
_BENCHMARK_BY_MARKET = {
    "KOSPI": ("kospi_dd_trd", "코스피"),
    "KOSDAQ": ("kosdaq_dd_trd", "코스닥"),
}

# KSIC 접두 -> KRX 업종 지수. 긴 접두를 먼저 본다(261 반도체가 26 전자부품보다 우선).
# `semis=True` 면 SOX 를 함께 싣는다.
_KSIC_PREFIX_TO_SECTOR: tuple[tuple[str, str, bool], ...] = (
    ("261", "KRX 반도체", True),
    ("262", "KRX 정보기술", True),
    ("263", "KRX 정보기술", True),
    ("264", "KRX 정보기술", True),
    ("265", "KRX 정보기술", False),
    ("266", "KRX 정보기술", False),
    ("26", "KRX 정보기술", True),
    ("27", "KRX 정보기술", False),
    ("58", "KRX K콘텐츠", False),
    ("59", "KRX K콘텐츠", False),
    ("62", "KRX 정보기술", False),
    ("63", "KRX 정보기술", False),
    ("61", "KRX 방송통신", False),
    ("30", "KRX 자동차", False),
    ("29", "KRX 기계장비", False),
    ("28", "KRX 기계장비", False),
    ("20", "KRX 에너지화학", False),
    ("19", "KRX 에너지화학", False),
    ("21", "KRX 헬스케어", False),
    ("86", "KRX 헬스케어", False),
    ("24", "KRX 철강", False),
    ("25", "KRX 철강", False),
    ("41", "KRX 건설", False),
    ("42", "KRX 건설", False),
    ("64", "KRX 은행", False),
    ("65", "KRX 보험", False),
    ("66", "KRX 증권", False),
    ("49", "KRX 운송", False),
    ("50", "KRX 운송", False),
    ("51", "KRX 운송", False),
    ("52", "KRX 운송", False),
    ("35", "KRX 유틸리티", False),
    ("10", "KRX 필수소비재", False),
    ("11", "KRX 필수소비재", False),
    ("47", "KRX 경기소비재", False),
    ("45", "KRX 경기소비재", False),
)


def _to_float(value: Any) -> Optional[float]:
    if value in (None, "", "-"):
        return None
    try:
        return float(str(value).replace(",", "").strip())
    except (TypeError, ValueError):
        return None


def resolve_sector_index(industry_code: Optional[str]) -> tuple[Optional[str], bool]:
    """KSIC 업종코드 -> (KRX 업종 지수명, 반도체 여부)."""
    code = (industry_code or "").strip()
    if not code:
        return None, False
    for prefix, index_name, semis in sorted(
        _KSIC_PREFIX_TO_SECTOR, key=lambda item: -len(item[0])
    ):
        if code.startswith(prefix):
            return index_name, semis
    return None, False


def _row_by_index_name(rows: List[Dict[str, Any]], name: str) -> Optional[Dict[str, Any]]:
    target = name.strip()
    for row in rows:
        if (row.get("IDX_NM") or "").strip() == target:
            return row
    return None


def _render_index_row(label: str, row: Dict[str, Any]) -> str:
    close = _to_float(row.get("CLSPRC_IDX"))
    change = _to_float(row.get("CMPPREVDD_IDX"))
    rate = _to_float(row.get("FLUC_RT"))
    parts = [f"- {label}: "]
    parts.append(f"{close:,.2f}" if close is not None else "-")
    if change is not None:
        parts.append(f" ({change:+,.2f}")
        parts.append(f", {rate:+.2f}%)" if rate is not None else ")")
    elif rate is not None:
        parts.append(f" ({rate:+.2f}%)")
    return "".join(parts)


def _fetch_sox_snapshot(curr_date: str | None = None) -> dict[str, Any] | None:
    """SOX 최근 2거래일 종가. 절대 raise 하지 않는다."""
    end = datetime.strptime(curr_date, "%Y-%m-%d").date() if curr_date else datetime.now(KST).date()
    start = end - timedelta(days=10)
    try:
        history = ContextCandleStore().read_daily(SOX_SYMBOL, start, end)
    except CandleStoreError as exc:
        logger.warning("SOX candle-store history failed: %s", exc)
        return {"unavailable": str(exc)}
    if history is None or getattr(history, "empty", True) or len(history) < 1:
        return None
    closes = [float(value) for value in history["Close"].tolist() if value == value]
    if not closes:
        return None
    last = closes[-1]
    prev = closes[-2] if len(closes) > 1 else None
    stamp = history.index[-1]
    return {
        "close": last,
        "change": (last - prev) if prev is not None else None,
        "rate": ((last - prev) / prev * 100.0) if prev else None,
        "as_of": stamp.strftime("%Y-%m-%d") if hasattr(stamp, "strftime") else "",
    }


def fetch_kr_index_context(
    ticker: str,
    curr_date: Optional[str] = None,
    *,
    industry_code: Optional[str] = None,
    leaderboard_size: int = 5,
    request_timeout_seconds: float = 8.0,
) -> str:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    upper = (resolved_ticker or "").upper()
    # 소속 시장은 접미사(.KS/.KQ)로만 안다. 모르면 코스피로 짐작하지 않고 벤치마크를 비운다.
    market = "KOSDAQ" if upper.endswith(".KQ") else "KOSPI" if upper.endswith(".KS") else None
    if market is not None:
        benchmark_api, benchmark_name = _BENCHMARK_BY_MARKET[market]
        benchmark_rows, benchmark_date, benchmark_error = fetch_krx_index_rows(
            benchmark_api, curr_date, request_timeout_seconds=request_timeout_seconds
        )
    else:
        benchmark_name = ""
        benchmark_rows, benchmark_date, benchmark_error = [], None, "market not confirmed"
    krx_rows, krx_date, krx_error = fetch_krx_index_rows(
        "krx_dd_trd", curr_date, request_timeout_seconds=request_timeout_seconds
    )

    if not benchmark_rows and not krx_rows:
        return (
            "## KR index context\n"
            "Status: unavailable\n"
            f"Details: benchmark error: {benchmark_error or 'none'}; "
            f"KRX series error: {krx_error or 'none'}\n"
        )

    lines = [f"## KR index context for {resolved_ticker}", ""]
    lines.append("- Source: KRX OpenAPI index daily series (idx group)")
    lines.append(f"- Trade date: {benchmark_date or krx_date or '-'}")
    lines.append(
        "- Use this to separate systematic moves from stock-specific ones: compare the "
        "instrument's own daily change against the benchmark and its sector index before "
        "attributing a move to company news."
    )
    lines.append("")

    lines.append("### Benchmark")
    benchmark_row = _row_by_index_name(benchmark_rows, benchmark_name) if market else None
    if market is None:
        lines.append("- Benchmark: listing market not confirmed for this instrument.")
    elif benchmark_row:
        lines.append(_render_index_row(f"{benchmark_name} ({market})", benchmark_row))
    else:
        lines.append(f"- {benchmark_name}: not published for this date.")

    sector_index, is_semis = resolve_sector_index(industry_code)
    lines.append("")
    lines.append("### Sector")
    if sector_index:
        sector_row = _row_by_index_name(krx_rows, sector_index)
        if sector_row:
            lines.append(
                _render_index_row(f"{sector_index} (KSIC {industry_code})", sector_row)
            )
        else:
            lines.append(f"- {sector_index}: not published for this date.")
    else:
        lines.append(
            "- Sector index not mapped for this instrument "
            f"(KSIC {industry_code or 'unknown'}). Falling back to the sector leaderboard "
            "below rather than attaching a possibly wrong sector."
        )

    # 리더보드는 매핑 성공 여부와 무관하게 유용하다: 그날 업종 전반이 무너졌는지,
    # 이 업종만 빠졌는지를 한눈에 준다.
    scored = [
        (row, _to_float(row.get("FLUC_RT")))
        for row in krx_rows
        if (row.get("IDX_NM") or "").startswith("KRX ")
    ]
    scored = [(row, rate) for row, rate in scored if rate is not None]
    if scored:
        scored.sort(key=lambda item: item[1], reverse=True)
        lines.append("")
        lines.append(f"### KRX sector leaderboard (top/bottom {leaderboard_size} by daily %)")
        for row, rate in scored[:leaderboard_size]:
            lines.append(f"- {(row.get('IDX_NM') or '').strip()}: {rate:+.2f}%")
        lines.append("- …")
        for row, rate in scored[-leaderboard_size:]:
            lines.append(f"- {(row.get('IDX_NM') or '').strip()}: {rate:+.2f}%")

    if is_semis:
        lines.append("")
        lines.append("### Global semiconductor cycle")
        sox = _fetch_sox_snapshot(curr_date)
        if sox and "unavailable" in sox:
            lines.append(f"- SOX: unavailable; {sox['unavailable']}")
        elif sox:
            rendered = f"- SOX (Philadelphia Semiconductor Index): {sox['close']:,.2f}"
            if sox["change"] is not None and sox["rate"] is not None:
                rendered += f" ({sox['change']:+,.2f}, {sox['rate']:+.2f}%)"
            lines.append(rendered)
            lines.append(f"- SOX as-of: {sox['as_of']} (US close)")
            lines.append(
                "- SOX closes after the KRX session, so its latest print leads the next "
                "Korean session rather than explaining the one already closed. Say which "
                "session you are attributing it to."
            )
        else:
            lines.append("- SOX: unavailable from core history-cache for this window.")

    return "\n".join(lines).strip()


__all__ = ["fetch_kr_index_context", "resolve_sector_index", "SOX_SYMBOL"]
