from __future__ import annotations

import json


def write_runtime_restore_legacy_summary(run_dir):
    (run_dir / "final_state_summary.json").write_text(
        json.dumps(
            {
                "trade_date": "2026-05-26",
                "company_of_interest": "NVDA",
                "market_profile": "us",
                "asset_type": "stock",
                "signal": "BUY",
                "market_report": "market body",
                "news_report": "news body",
                "investment_plan": "### Bull Researcher Analysis\nbull body",
                "trader_investment_plan": "trader body",
                "final_trade_decision": "### Portfolio Manager Decision\npm body",
            },
            ensure_ascii=False,
        ),
        encoding="utf-8",
    )
