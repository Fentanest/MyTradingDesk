from __future__ import annotations


def build_sample_derivatives_block() -> str:
    return (
        "## Official KIS domestic futureoption board summary\n\n"
        "- Source: open-trading-api -> KIS domestic futureoption quote REST\n\n"
        "### Futures board snapshot\n"
        "- KOSPI200: price=321, change=1, rate=0.2, volume=1000, open_interest=2000\n\n"
        "## KRX derivatives daily trading snapshot for 005930.KS\n\n"
        "- Source: KRX OpenAPI stock-linked derivatives daily trading services\n"
        "- KRX embedded source: https://data.krx.co.kr/example\n"
    )
