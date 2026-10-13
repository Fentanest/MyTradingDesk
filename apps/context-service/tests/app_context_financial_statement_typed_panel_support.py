from __future__ import annotations

from app_context_statement_history_groups_fixture_support import TYPED_HISTORY_GROUPS


def build_fake_financials_panel() -> dict:
    return {
        "kind": "financials",
        "title": "재무제표",
        "markdown": (
            "## OpenDART detailed financial statements for 005930.KS\n"
            "- 재무상태표: 자산총계 = 633339604000000 KRW"
            " (prev: 566942110000000, detail: -)\n"
            "- 재무상태표: 자본총계 = 486635976000000 KRW"
            " (prev: 436320337000000, detail: -)\n"
        ),
        "status": "ok",
        "meta": {
            "statement_history_groups": TYPED_HISTORY_GROUPS,
        },
    }
