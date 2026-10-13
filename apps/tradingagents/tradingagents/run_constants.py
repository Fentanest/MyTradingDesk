from __future__ import annotations


ANALYST_ORDER = ["market", "social", "news", "fundamentals"]

ANALYST_REPORT_MAP = {
    "market": "market_report",
    "social": "sentiment_report",
    "news": "news_report",
    "fundamentals": "fundamentals_report",
}
REPORT_ANALYST_MAP = {value: key for key, value in ANALYST_REPORT_MAP.items()}

ANALYST_INDIVIDUAL_REPORT_MAP = {
    "market": "market_analyst",
    "social": "sentiment_analyst",
    "news": "news_analyst",
    "fundamentals": "fundamentals_analyst",
}

WEB_ANALYST_OPTIONS = [
    {"label": "시장 분석가", "value": "market"},
    {"label": "심리 분석가", "value": "social"},
    {"label": "뉴스 분석가", "value": "news"},
    {"label": "펀더멘털 분석가", "value": "fundamentals"},
]
CLI_ANALYST_AGENT_NAMES = {
    "market": "Market Analyst",
    "social": "Sentiment Analyst",
    "news": "News Analyst",
    "fundamentals": "Fundamentals Analyst",
}
WEB_ANALYST_AGENT_NAMES = {
    "market": "시장 분석가",
    "social": "심리 분석가",
    "news": "뉴스 분석가",
    "fundamentals": "펀더멘털 분석가",
}

CLI_REPORT_SECTION_TITLES = {
    "market_report": "Market Analysis",
    "sentiment_report": "Social Sentiment",
    "news_report": "News Analysis",
    "fundamentals_report": "Fundamentals Analysis",
    "investment_plan": "Research Team Decision",
    "trader_investment_plan": "Trading Team Plan",
    "final_trade_decision": "Portfolio Management Decision",
}
WEB_REPORT_SECTION_TITLES = {
    "market_report": "시장 분석",
    "sentiment_report": "소셜 심리",
    "news_report": "뉴스 분석",
    "fundamentals_report": "펀더멘털 분석",
    "investment_plan": "리서치 팀 결론",
    "trader_investment_plan": "트레이딩 팀 계획",
    "final_trade_decision": "포트폴리오 관리 최종 결정",
}

CLI_FIXED_AGENTS = {
    "Research Team": ["Bull Researcher", "Bear Researcher", "Research Manager"],
    "Trading Team": ["Trader"],
    "Risk Management": ["Aggressive Analyst", "Neutral Analyst", "Conservative Analyst"],
    "Portfolio Management": ["Portfolio Manager"],
}
WEB_FIXED_AGENTS = {
    "리서치 팀": ["강세 리서처", "약세 리서처", "리서치 매니저"],
    "트레이딩 팀": ["트레이더"],
    "리스크 관리": ["공격적 분석가", "중립 분석가", "보수적 분석가"],
    "포트폴리오 관리": ["포트폴리오 매니저"],
}

CLI_REPORT_SECTIONS = {
    "market_report": ("market", "Market Analyst"),
    "sentiment_report": ("social", "Sentiment Analyst"),
    "news_report": ("news", "News Analyst"),
    "fundamentals_report": ("fundamentals", "Fundamentals Analyst"),
    "investment_plan": (None, "Research Manager"),
    "trader_investment_plan": (None, "Trader"),
    "final_trade_decision": (None, "Portfolio Manager"),
}

INDIVIDUAL_REPORT_TITLES = {
    "market_analyst": "시장 분석가",
    "sentiment_analyst": "심리 분석가",
    "news_analyst": "뉴스 분석가",
    "fundamentals_analyst": "펀더멘털 분석가",
    "bull_researcher": "강세 리서처",
    "bear_researcher": "약세 리서처",
    "research_manager": "리서치 매니저",
    "trader": "트레이더",
    "aggressive_analyst": "공격적 분석가",
    "conservative_analyst": "보수적 분석가",
    "neutral_analyst": "중립 분석가",
    "portfolio_manager": "포트폴리오 매니저",
}

RESEARCH_TEAM_KEY = "리서치 팀"
AGENT_BULL_RESEARCHER = "강세 리서처"
AGENT_BEAR_RESEARCHER = "약세 리서처"
AGENT_RESEARCH_MANAGER = "리서치 매니저"
AGENT_TRADER = "트레이더"
AGENT_AGGRESSIVE = "공격적 분석가"
AGENT_NEUTRAL = "중립 분석가"
AGENT_CONSERVATIVE = "보수적 분석가"
AGENT_PORTFOLIO_MANAGER = "포트폴리오 매니저"

AGENT_INDIVIDUAL_REPORT_MAP = {
    AGENT_BULL_RESEARCHER: "bull_researcher",
    AGENT_BEAR_RESEARCHER: "bear_researcher",
    AGENT_RESEARCH_MANAGER: "research_manager",
    AGENT_TRADER: "trader",
    AGENT_AGGRESSIVE: "aggressive_analyst",
    AGENT_CONSERVATIVE: "conservative_analyst",
    AGENT_NEUTRAL: "neutral_analyst",
    AGENT_PORTFOLIO_MANAGER: "portfolio_manager",
}

GROUPED_SECTION_COMPONENTS = {
    "market_report": ["market_analyst"],
    "sentiment_report": ["sentiment_analyst"],
    "news_report": ["news_analyst"],
    "fundamentals_report": ["fundamentals_analyst"],
    "investment_plan": ["bull_researcher", "bear_researcher", "research_manager"],
    "trader_investment_plan": ["trader"],
    "final_trade_decision": [
        "aggressive_analyst",
        "conservative_analyst",
        "neutral_analyst",
        "portfolio_manager",
    ],
}

GROUPED_SECTION_COMPONENT_TITLES = {
    "investment_plan": {
        "bull_researcher": "강세 리서처 분석",
        "bear_researcher": "약세 리서처 분석",
        "research_manager": "리서치 매니저 결정",
    },
    "final_trade_decision": {
        "aggressive_analyst": "공격적 분석가 분석",
        "conservative_analyst": "보수적 분석가 분석",
        "neutral_analyst": "중립 분석가 분석",
        "portfolio_manager": "포트폴리오 매니저 결정",
    },
}

INDIVIDUAL_TO_GROUPED_SECTION = {
    component: section
    for section, components in GROUPED_SECTION_COMPONENTS.items()
    for component in components
}

# Backward-compatible aliases for the web runtime.
ANALYST_OPTIONS = WEB_ANALYST_OPTIONS
ANALYST_AGENT_NAMES = WEB_ANALYST_AGENT_NAMES
FIXED_AGENTS = WEB_FIXED_AGENTS
REPORT_SECTION_TITLES = WEB_REPORT_SECTION_TITLES
