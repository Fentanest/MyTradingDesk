from __future__ import annotations

from us_broker_flow_frame_support import FakeFrame
class FakeBrokerFlowTicker:
    @property
    def institutional_holders(self):
        return None

    @property
    def mutualfund_holders(self):
        return None

    @property
    def upgrades_downgrades(self):
        return FakeFrame(
            [
                {
                    "GradeDate": "2026-05-22",
                    "Firm": "Tigress Financial",
                    "Action": "main",
                    "FromGrade": "Strong Buy",
                    "ToGrade": "Strong Buy",
                }
            ]
        )
