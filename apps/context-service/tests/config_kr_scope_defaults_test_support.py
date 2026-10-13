from __future__ import annotations

from service.config import get_kr_context_scope_profile


def load_kr_bundle_and_panel_profiles():
    bundle_profile = get_kr_context_scope_profile("bundle")
    direct_profile = get_kr_context_scope_profile("reports")
    return bundle_profile, direct_profile
