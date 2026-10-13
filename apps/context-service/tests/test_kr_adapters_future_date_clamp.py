from __future__ import annotations

from kr_candidate_dates_test_support import load_future_clamped_candidates


def test_candidate_dates_clamps_future_analysis_dates_to_today():
    expected_today, candidates = load_future_clamped_candidates()

    assert candidates[0] == expected_today
