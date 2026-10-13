from __future__ import annotations

from kr_candidate_dates_test_support import load_weekend_rollover_candidates


def test_candidate_dates_rolls_weekend_back_to_previous_weekday():
    candidates = load_weekend_rollover_candidates()

    assert candidates[0] == "20260522"
