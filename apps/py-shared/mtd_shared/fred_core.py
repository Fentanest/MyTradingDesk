"""Pure FRED catalog, observation parsing, and report formatting helpers.

HTTP transport, environment/credential reads, and credential observation stay
in the context-service and TradingAgents FRED adapters. This module is the
deterministic core shared between them.
"""

from __future__ import annotations

from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass
from typing import Any

# Curated human-friendly aliases -> FRED series IDs. Anything not listed is
# used verbatim as a raw FRED series ID.
MACRO_SERIES = {
    # Policy rate & Treasury yields
    "fed_funds_rate": "FEDFUNDS",
    "federal_funds_rate": "FEDFUNDS",
    "fed_funds": "FEDFUNDS",
    "2y_treasury": "DGS2",
    "10y_treasury": "DGS10",
    "30y_treasury": "DGS30",
    "10y_2y_spread": "T10Y2Y",
    "yield_curve": "T10Y2Y",
    # Inflation
    "cpi": "CPIAUCSL",
    "core_cpi": "CPILFESL",
    "pce": "PCEPI",
    "core_pce": "PCEPILFE",
    "inflation_expectations": "T10YIE",
    # Growth & output
    "real_gdp": "GDPC1",
    "gdp": "GDP",
    "industrial_production": "INDPRO",
    # Labor
    "unemployment_rate": "UNRATE",
    "unemployment": "UNRATE",
    "nonfarm_payrolls": "PAYEMS",
    "payrolls": "PAYEMS",
    "initial_claims": "ICSA",
    # Money & markets
    "m2": "M2SL",
    "money_supply": "M2SL",
    "vix": "VIXCLS",
    "dollar_index": "DTWEXBGS",
    # Sentiment & housing
    "consumer_sentiment": "UMCSENT",
    "housing_starts": "HOUST",
    "retail_sales": "RSAFS",
    # Euro area (for non-US tickers such as Euronext .PA)
    "ecb_deposit_rate": "ECBDFR",
    "ecb_main_refi_rate": "ECBMRRFR",
    "euro_hicp": "CP0000EZ19M086NEST",
    "euro_core_hicp": "00XEFDEZ19M086NEST",
    "euro_real_gdp": "CLVMNACSCAB1GQEA19",
    "germany_10y": "IRLTLT01DEM156N",
    "france_10y": "IRLTLT01FRM156N",
    "eur_usd": "DEXUSEU",
}


@dataclass(frozen=True)
class FredSeries:
    """One FRED series observation set; failures are represented by ``error``."""

    alias: str
    series_id: str
    points: tuple[tuple[str, float], ...] = ()
    error: str | None = None

    @property
    def ok(self) -> bool:
        return bool(self.points)


class FredRequestError(RuntimeError):
    """FRED request failure without the credential-bearing request URL."""


def resolve_series_id(indicator: str, *, include_guidance: bool = False) -> str:
    """Map a friendly alias to a FRED series ID, or pass a raw ID through."""
    key = str(indicator or "").strip().lower().replace(" ", "_").replace("-", "_")
    if key in MACRO_SERIES:
        return MACRO_SERIES[key]
    candidate = str(indicator or "").strip().upper()
    if not candidate or len(candidate) > 30 or any(c.isspace() for c in candidate):
        message = f"'{indicator}' is not a known macro alias or a valid FRED series ID"
        if include_guidance:
            message += (
                ". Use an alias (e.g. 'cpi', 'unemployment', '10y_treasury') or a raw "
                "FRED series ID (e.g. 'CPIAUCSL')."
            )
        raise ValueError(message)
    return candidate


def safe_series_id(indicator: str) -> str:
    try:
        return resolve_series_id(indicator)
    except ValueError:
        return str(indicator)


def parse_fred_observation_points(
    observations: Iterable[Mapping[str, Any]],
    *,
    observation_end: str = "",
) -> list[tuple[str, float]]:
    points: list[tuple[str, float]] = []
    for observation in observations:
        raw_value = observation.get("value")
        # FRED encodes a missing observation as ".".
        if raw_value in (".", None, ""):
            continue
        try:
            value = float(raw_value)
        except (TypeError, ValueError):
            continue
        observation_date = str(observation.get("date") or "").strip()
        if not observation_date:
            continue
        # Lookahead secondary defense: clip responses past the requested end.
        if observation_end and observation_date > observation_end:
            continue
        points.append((observation_date, value))
    points.sort(key=lambda item: item[0])
    return points


def extract_fred_observation_pairs(
    observations: Iterable[Mapping[str, Any]],
) -> list[tuple[str, str]]:
    return [
        (o["date"], o["value"])
        for o in observations
        if o.get("value") not in (".", None, "")
    ]


def format_fred_macro_report(
    *,
    series_id: str,
    title: str,
    units: str,
    frequency: str,
    seasonal: str,
    start_date: str,
    curr_date: str,
    pit: str,
    observations: Sequence[Mapping[str, Any]],
    max_rows: int = 40,
) -> str:
    points = extract_fred_observation_pairs(observations)

    header = (
        f"## FRED: {title} ({series_id})\n"
        f"- Units: {units}\n"
        f"- Frequency: {frequency}"
        f"{f' ({seasonal})' if seasonal else ''}\n"
        f"- Window: {start_date} to {curr_date}\n"
    )

    if not points:
        return header + (
            f"\nNo observations for {series_id} in this window at the {pit} "
            f"vintage. The series may report less frequently than the window "
            f"(try a longer look_back_days), or have no vintage published by "
            f"then (unpublished as of {pit}, or before ALFRED coverage begins)."
        )

    first_date, first_val = points[0]
    last_date, last_val = points[-1]
    try:
        delta = float(last_val) - float(first_val)
        base = float(first_val)
        pct = f" ({delta / base * 100:+.2f}%)" if base != 0 else ""
        summary = (
            f"\n**Latest:** {last_val} ({last_date}) | "
            f"**Change from {first_date} to {last_date}:** {delta:+.2f}{pct}, "
            f"from {first_val}\n"
        )
    except ValueError:
        summary = f"\n**Latest:** {last_val} ({last_date})\n"

    shown = points
    note = ""
    if len(points) > max_rows:
        shown = points[-max_rows:]
        note = f"\n_(showing the most recent {max_rows} of {len(points)} observations)_\n"

    table = (
        "\n| Date | Value |\n| --- | --- |\n"
        + "\n".join(f"| {d} | {v} |" for d, v in shown)
        + "\n"
    )

    return header + summary + note + table


__all__ = [
    "MACRO_SERIES",
    "FredRequestError",
    "FredSeries",
    "extract_fred_observation_pairs",
    "format_fred_macro_report",
    "parse_fred_observation_points",
    "resolve_series_id",
    "safe_series_id",
]
