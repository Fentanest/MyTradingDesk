"""FRED 원본 시계열을 미장 관점의 매크로 국면 블록으로 렌더링한다.

미장 국면은 종목과 무관하므로 요청 날짜·실제 FRED series ID 묶음 단위로 원본 map을
프로세스 전역 single-flight 캐시에 넣는다. 날짜를 키에서 빼면 과거 분석에 미래 관측치가
섞이므로 ``observation_start``와 ``observation_end``를 모두 계약으로 둔다.
"""

from __future__ import annotations

from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

from service.config import get_settings

from .source_cache import source_response_cache
from .us_macro_fred import FredSeries, fetch_fred_series_map, resolve_series_id


_REGIME_SERIES = (
    ("fed_funds_rate", "정책금리", "%"),
    ("2y_treasury", "미 국채 2년", "%"),
    ("10y_treasury", "미 국채 10년", "%"),
    ("10y_2y_spread", "10년-2년 스프레드", "%p"),
    ("core_cpi", "근원 CPI", "index"),
    ("core_pce", "근원 PCE", "index"),
    ("unemployment_rate", "실업률", "%"),
    ("initial_claims", "신규 실업수당 청구", "건"),
    ("BAMLH0A0HYM2", "하이일드 신용스프레드", "%p"),
)


@dataclass(frozen=True)
class _FredSeriesMapSnapshot:
    series_map: dict[str, FredSeries]
    fetched_at: str


class _AllFredSeriesFailed(RuntimeError):
    """실패 map을 전역 TTL 캐시에 넣지 않으면서 호출자에게 상태를 돌려준다."""

    def __init__(self, snapshot: _FredSeriesMapSnapshot):
        super().__init__("FRED returned no usable series")
        self.snapshot = snapshot


def _fetched_at() -> str:
    return datetime.now(UTC).replace(microsecond=0).isoformat().replace("+00:00", "Z")


def _fetch_regime_series_snapshot(
    aliases: list[str],
    *,
    observation_start: str,
    observation_end: str,
    timeout_seconds: float,
    force_refresh: bool,
) -> _FredSeriesMapSnapshot:
    resolved_series_ids: list[str] = []
    for alias in aliases:
        try:
            resolved_series_ids.append(resolve_series_id(alias))
        except ValueError:
            # fetch_fred_series_map의 "절대 raise하지 않는다" 계약과 같은 방식으로
            # 잘못된 별칭도 결과 안의 FredSeries.error로 격리한다.
            resolved_series_ids.append(str(alias))
    cache_key = (
        "fred_series_map",
        tuple(sorted(resolved_series_ids)),
        observation_start,
        observation_end,
    )

    def load() -> _FredSeriesMapSnapshot:
        snapshot = _FredSeriesMapSnapshot(
            series_map=fetch_fred_series_map(
                aliases,
                observation_start=observation_start,
                observation_end=observation_end,
                timeout_seconds=timeout_seconds,
            ),
            fetched_at=_fetched_at(),
        )
        if not snapshot.series_map or all(not series.points for series in snapshot.series_map.values()):
            raise _AllFredSeriesFailed(snapshot)
        return snapshot

    try:
        return source_response_cache.get_or_load(
            cache_key,
            load,
            ttl_seconds=get_settings().bundle_ttl_seconds,
            force_refresh=force_refresh,
        )
    except _AllFredSeriesFailed as exc:
        return exc.snapshot


def _latest_line(label: str, unit: str, series: FredSeries) -> str:
    if not series.points:
        return f"- {label}: unavailable ({series.error or 'no observations'})"
    latest_date, latest = series.points[-1]
    change = None
    if len(series.points) >= 2:
        change = latest - series.points[-2][1]
    suffix = "" if unit == "index" else f" {unit}"
    delta = "" if change is None else f" · 직전 관측 대비 {change:+.3f}"
    return f"- {label}: {latest:.3f}{suffix} ({latest_date}){delta}"


def fetch_us_macro_regime(
    analysis_date: str,
    *,
    look_back_days: int = 730,
    timeout_seconds: float = 12.0,
    force_refresh: bool = False,
) -> str:
    end = datetime.strptime(analysis_date, "%Y-%m-%d")
    start = (end - timedelta(days=look_back_days)).strftime("%Y-%m-%d")
    aliases = [alias for alias, _label, _unit in _REGIME_SERIES]
    snapshot = _fetch_regime_series_snapshot(
        aliases,
        observation_start=start,
        observation_end=analysis_date,
        timeout_seconds=timeout_seconds,
        force_refresh=force_refresh,
    )
    series_map = snapshot.series_map
    if not series_map or all(not series.points for series in series_map.values()):
        return f"<US macro regime unavailable for {analysis_date}: FRED returned no usable series>"
    lines = [
        "## 미국 매크로 국면 (FRED)",
        f"- 기준일: {analysis_date} (이후 관측치 제외)",
        f"- 수집 시각: {snapshot.fetched_at}",
        "- 해석 주의: 발표 주기가 다른 지표의 최신 관측치를 나란히 표시하며 동일 시점 비교가 아닙니다.",
        "",
    ]
    for alias, label, unit in _REGIME_SERIES:
        series = series_map.get(alias) or FredSeries(
            alias=alias,
            series_id=resolve_series_id(alias),
            error="missing series response",
        )
        lines.append(_latest_line(label, unit, series))
    return "\n".join(lines).strip()
