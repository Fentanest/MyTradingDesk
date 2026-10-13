from __future__ import annotations

from kr_bundle_official_reference_capture_support import (
    install_kr_bundle_official_reference_capture_fakes,
)
from kr_bundle_market_reference_capture_support import (
    install_kr_bundle_market_reference_capture_fakes,
)
from kr_bundle_report_reference_capture_support import (
    install_kr_bundle_report_reference_capture_fakes,
)


def install_kr_bundle_reference_capture_fakes(monkeypatch, captured: dict[str, str] | None = None):
    if captured is None:
        captured = {}

    install_kr_bundle_official_reference_capture_fakes(monkeypatch, captured)
    install_kr_bundle_report_reference_capture_fakes(monkeypatch, captured)
    install_kr_bundle_market_reference_capture_fakes(monkeypatch, captured)

    return captured
