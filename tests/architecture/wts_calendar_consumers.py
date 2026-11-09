"""SPLIT-P3G WTS calendar input seams; retained candle producers belong to P4.

The mixed intraday file's KR store response and store_routes/today remain candle
readers. Only begin_us is a WTS chart consumer. This fixed list does not classify
P3 chart/history cache work or allow arbitrary new legacy reads in these seams.
"""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
GO = ROOT / "apps/open-trading-api/api-gateway-go/handlers"
RUST = ROOT / "apps/open-trading-api/core-engine-rust/src"
