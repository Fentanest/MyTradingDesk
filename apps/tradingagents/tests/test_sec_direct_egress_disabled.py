from __future__ import annotations

import pytest

from tradingagents.dataflows import sec_sources


def test_tradingagents_sec_transport_is_fail_closed() -> None:
    with pytest.raises(sec_sources.SecDirectEgressDisabled, match="context-service bundle"):
        sec_sources._request_json("https://data.sec.gov/submissions/example.json")

    with pytest.raises(sec_sources.SecDirectEgressDisabled, match="context-service bundle"):
        sec_sources._request_text("https://www.sec.gov/Archives/example.htm")
