from __future__ import annotations

from service.providers.adapters import kr_krx


def load_weekend_rollover_candidates():
    return kr_krx._candidate_dates("2026-05-23")
