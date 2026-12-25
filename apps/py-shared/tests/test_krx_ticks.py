from __future__ import annotations

import pytest

from mtd_shared.krx_ticks import krx_tick_size


@pytest.mark.parametrize(
    ("price", "expected"),
    [
        (0, 1),
        (1_999, 1),
        (2_000, 5),
        (4_999, 5),
        (5_000, 10),
        (19_999, 10),
        (20_000, 50),
        (49_999, 50),
        (50_000, 100),
        (199_999, 100),
        (200_000, 500),
        (499_999, 500),
        (500_000, 1_000),
        (1_816_000, 1_000),
    ],
)
def test_krx_tick_size_band_boundaries(price: float, expected: int) -> None:
    assert krx_tick_size(price) == expected
