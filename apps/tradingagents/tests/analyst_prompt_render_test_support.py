"""애널리스트 4종의 *렌더된* system 프롬프트를 얻는 공용 헬퍼.

프롬프트 감사 회귀 가드는 소스 문자열 grep 이 아니라 실제로 조립된 프롬프트를
봐야 한다 — 국장/미장 분기, `render_context_sections` 중복 제거, `.partial()`
치환을 모두 통과한 뒤의 텍스트가 LLM 이 실제로 받는 것이기 때문이다.

네트워크는 쓰지 않는다: LLM 은 메시지를 받아 적기만 하는 더미이고, 번들은
여기 정의된 인메모리 딕셔너리다.
"""

from __future__ import annotations

from unittest.mock import MagicMock

from tradingagents.agents.analysts.fundamentals_analyst import (
    create_fundamentals_analyst,
)
from tradingagents.agents.analysts.market_analyst import create_market_analyst
from tradingagents.agents.analysts.news_analyst import create_news_analyst
from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst
from tradingagents.agents.schemas import SentimentBand, SentimentReport

from .context_bundle_analyst_llm_support import capture_llm

# 실번들(000660.KS)에서 관찰된 모양만 남긴 축약본. 마켓 블록이 서로 다른
# '가격' 세 개를 동시에 싣는 구조가 기준가 규칙 테스트의 전제다.
_KR_BLOCKS = {
    "market": {
        "official_snapshot_block": (
            "## KIS current price snapshot\n- Current price: 1662000\n"
            "- Market cap: 1294267500000000\n- PER / PBR: 30.8 / 10.57"
        ),
        "microstructure_block": (
            "### Foreign / institution history\n- 2026.07.27: close=1816000.0"
        ),
        "institutional_flow_summary": "Institutions net buyers",
        "short_loan_summary": "Short pressure mild",
        "derivatives_summary": "KOSPI200 futures board",
        "technical_indicators_block": "- Last close: 1,816,000.00\n- RSI(14): 42.04",
    },
    "news": {
        "domestic_media_block": "국내 미디어 기사 묶음",
        "us_macro_linkage_block": "| 2026-07-20 | 6,516.27 | 749.64 |",
        "company_catalysts": "직접 촉매",
        "sector_catalysts": "섹터 촉매",
        "macro_catalysts": "매크로 촉매",
        "broad_risks": "시장 리스크",
    },
    "fundamentals": {
        "official_company_block": "OpenDART 기업개황",
        "official_listing_block": "Listed shares: 712702365\nPar value: 5000",
        "official_financial_statement_block": "OpenDART 재무제표",
        "latest_statement_set": "최신 재무 세트",
        "qoq_changes": "QoQ",
        "yoy_changes": "YoY",
    },
    "sentiment": {
        "news_block": "야후 뉴스",
        "domestic_media_block": "국내 미디어",
        "naver_discussion_block": "네이버 종토방",
        "thinkpool_discussion_block": "씽크풀 토론",
        "thinkpool_signal_block": "씽크풀 시그널",
        "toss_community_block": "토스 커뮤니티",
        "official_disclosures_block": "OpenDART 공시",
    },
}

_US_BLOCKS = {
    "market": {
        "microstructure_block": "US microstructure snapshot",
        "orderbook_summary": "US microstructure snapshot",
        "institutional_flow_summary": "13F quarterly only",
        "short_loan_summary": "Bi-weekly settlement",
        "derivatives_summary": "Options chain skew",
        "technical_indicators_block": "- Last close: 180.00",
    },
    "news": {
        "us_macro_regime_block": "FRED: policy rate 3.75% | high-yield spread 3.2%",
        "prediction_markets_block": "Polymarket fetched_at=2026-07-28T20:30:00Z | Hold 0.70",
        "rate_expectations_block": "ZQ curve | quote_date=2026-07-28",
        "company_catalysts": "Direct catalysts",
        "sector_catalysts": "Sector catalysts",
        "macro_catalysts": "S&P 500 at 6,900",
        "broad_risks": "Broad risks",
    },
    "fundamentals": {
        "official_financial_statement_block": "SEC XBRL statements",
        "insider_activity_block": "Finnhub insider transactions and sentiment",
        "alt_data_block": "Finnhub lobbying / patents / H-1B / FDA",
        "latest_statement_set": "Latest statements",
        "qoq_changes": "QoQ",
        "yoy_changes": "YoY",
    },
    "sentiment": {
        "news_block": "Finnhub company news",
        "stocktwits_block": "StockTwits messages",
        "reddit_block": "Reddit posts",
    },
}

_ANALYST_FACTORIES = {
    "market": create_market_analyst,
    "news": create_news_analyst,
    "fundamentals": create_fundamentals_analyst,
}


def analyst_state(profile: str) -> dict[str, object]:
    """국장/미장 각각의 최소 상태. 번들은 인메모리 상수를 그대로 쓴다."""
    if profile == "kr":
        return {
            "messages": [("human", "000660.KS")],
            "company_of_interest": "000660.KS",
            "trade_date": "2026-07-28",
            "asset_type": "stock",
            "market_profile": "kr",
            "context_bundle": {
                "overview": {"company_query": "SK하이닉스"},
                "analyst_blocks": _KR_BLOCKS,
            },
        }
    return {
        "messages": [("human", "NVDA")],
        "company_of_interest": "NVDA",
        "trade_date": "2026-07-28",
        "asset_type": "stock",
        "market_profile": "us",
        "context_bundle": {
            "overview": {"company_query": "NVIDIA Corporation"},
            "analyst_blocks": _US_BLOCKS,
        },
    }


def _sentiment_llm(captured: dict[str, object]):
    """구조화 출력 경로를 타는 감성 분석가용 더미 LLM."""
    report = SentimentReport(
        overall_band=SentimentBand.MIXED,
        overall_score=5.0,
        confidence="medium",
        narrative="body",
    )
    structured = MagicMock()
    structured.invoke.side_effect = lambda prompt: (
        captured.__setitem__("messages", prompt) or report
    )
    llm = MagicMock()
    llm.with_structured_output.return_value = structured
    return llm


def render_analyst_prompt(analyst: str, profile: str) -> str:
    """``analyst`` 노드를 ``profile`` 상태로 한 번 돌리고 프롬프트 전문을 돌려준다."""
    captured: dict[str, object] = {}
    state = analyst_state(profile)
    if analyst == "sentiment":
        create_sentiment_analyst(_sentiment_llm(captured))(state)
    else:
        _ANALYST_FACTORIES[analyst](capture_llm(captured, "report"))(state)
    return "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )


ALL_ANALYSTS = ("market", "news", "fundamentals", "sentiment")
