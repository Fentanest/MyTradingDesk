from __future__ import annotations

from kr_bundle_community_capture_support import install_kr_bundle_community_capture_fakes
from kr_bundle_disclosure_capture_support import install_kr_bundle_disclosure_capture_fakes


def install_kr_bundle_content_capture_fakes(monkeypatch, captured: dict[str, str] | None = None):
    if captured is None:
        captured = {}

    install_kr_bundle_community_capture_fakes(monkeypatch, captured)
    install_kr_bundle_disclosure_capture_fakes(monkeypatch, captured)

    return captured
