from __future__ import annotations

from service.config import get_kr_context_scope_profile, get_us_context_scope_profile


def load_market_and_reports_profiles():
    kr_reports_profile = get_kr_context_scope_profile("reports")
    kr_market_profile = get_kr_context_scope_profile("market")
    us_reports_profile = get_us_context_scope_profile("reports")
    us_market_profile = get_us_context_scope_profile("market")
    return kr_reports_profile, kr_market_profile, us_reports_profile, us_market_profile
