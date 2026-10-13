"""국민연금(NPS) 지분공시 스냅샷 · 일별 브리핑 오케스트레이션/영속/스케줄.

* 보유 현황 스냅샷: DART 5%+ 대량보유 → 최신 종가로 5%+ 한정 근사 비중.
* 일별 변동 브리핑: 매 KRX 장 마감 이후 / NXT 장 마감 이후 각 1회 접수분 검사.
* 영속: data_root/nps/ 하위 JSON (도커 볼륨으로 재기동에도 유지).

가격은 api-gateway 일봉 엔드포인트(코어엔진 DB 캔들스토어 우선)에서 최신 종가를
끌어와 당일 price-cache에 저장, KRX/NXT 두 실행이 재사용한다(호출 최소화).
"""

from __future__ import annotations

import json
import logging
import os
import threading
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

import requests

from .config import get_settings
from .providers.adapters.kr_nps import build_nps_daily_changes, build_nps_holdings

logger = logging.getLogger(__name__)

_KST = timezone(timedelta(hours=9))

# 보유 스냅샷 재빌드 최소 간격(초). API GET은 이보다 신선하면 캐시를 준다.
_HOLDINGS_MAX_AGE_SECONDS = 13 * 3600

# 보유 유니버스 탐색 시작일. NPS_DATA_START_DATE(YYYYMMDD, 기본 2023-01-01)부터
# 오늘까지를 lookback으로 환산 → "데이터 시작일"이 그 날짜. 넓혀야 오래 정적으로
# 보유(최근 재보고 없음)하는 대형주까지 잡힌다 — 예: 현대차는 국민연금 7.15% 보유인데
# 최근 대량보유 보고가 2024-09-25라 좁은 창(180일)이면 누락됐다. corp_code 없는 sweep은
# 3개월 제한이라 내부에서 80일 청크로 쪼개고, 발견은 첫 시드 1회만(이후 universe.json 증분).
_NPS_DATA_START_DATE = os.getenv("NPS_DATA_START_DATE", "20200101").strip()


def _default_lookback_days() -> int:
    if _NPS_DATA_START_DATE:
        try:
            start_dt = datetime.strptime(_NPS_DATA_START_DATE, "%Y%m%d")
            days = (kst_now().replace(tzinfo=None) - start_dt).days
            if days > 30:
                return days
        except ValueError:
            pass
    return int(os.getenv("NPS_LOOKBACK_DAYS", "120"))


_LOCK = threading.Lock()
_BUILDING = threading.Event()


# ---------------------------------------------------------------------------
# 시간/파일 유틸
# ---------------------------------------------------------------------------
def kst_now() -> datetime:
    return datetime.now(timezone.utc).astimezone(_KST)


def _nps_dir() -> Path:
    path = Path(get_settings().data_root) / "nps"
    path.mkdir(parents=True, exist_ok=True)
    (path / "briefings").mkdir(parents=True, exist_ok=True)
    return path


def _read_json(path: Path) -> dict[str, Any] | None:
    if not path.exists():
        return None
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:  # noqa: BLE001
        logger.warning("nps read failed %s: %s", path, exc)
        return None


def _write_json(path: Path, payload: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    tmp.replace(path)


def _holdings_path() -> Path:
    return _nps_dir() / "holdings-latest.json"


def _briefing_latest_path() -> Path:
    return _nps_dir() / "briefings" / "latest.json"


def _briefing_path(session_date: str, session: str) -> Path:
    return _nps_dir() / "briefings" / f"{session_date}-{session}.json"


def _briefing_last_change_path() -> Path:
    # 국민연금 약식 대량보유는 월 1회 일괄 보고라 대부분의 날은 변동 0이다.
    # 마지막으로 실제 변동이 접수된 배치를 따로 보관해 박스가 비지 않게 한다.
    return _nps_dir() / "briefings" / "last-change.json"


def _state_path() -> Path:
    return _nps_dir() / "state.json"


# 발견된 corp 유니버스 영속(재빌드마다 넓은 sweep 반복 방지). 값 = [corp_name, stock_code].
_INCREMENTAL_SWEEP_DAYS = int(os.getenv("NPS_INCREMENTAL_SWEEP_DAYS", "95"))
# 최초 시드 발견 sweep 상한(일). 정적 대형주(예: 현대차, 최근 보고 2024-09)까지
# 잡으려면 넓어야 한다. 기본 2600일(≈7.1년, 2020-01 이전 커버). 병렬 sweep+유니버스
# 영속이라 한 번만 무겁고(≈8분) 이후 재빌드는 증분(95일)이라 가볍다.
_SWEEP_CAP_DAYS = int(os.getenv("NPS_SWEEP_CAP_DAYS", "2600"))


def _universe_path() -> Path:
    return _nps_dir() / "universe.json"


def _load_universe() -> dict[str, list]:
    raw = _read_json(_universe_path())
    return raw if isinstance(raw, dict) else {}


def _save_universe(universe: dict[str, list]) -> None:
    _write_json(_universe_path(), universe)


def _report_cache_path() -> Path:
    return _nps_dir() / "report-cache.json"


def _load_report_cache() -> dict[str, Any]:
    """신고서 원문 파싱 결과 캐시 `{rcept_no: 파싱값}`.

    접수된 공시는 불변이라 **영구 캐시**다. majorstock 미수록분을 원문으로 되살릴 때
    (kr_nps._nps_document_rows) 같은 신고서를 두 번 내려받지 않게 한다 — 첫 빌드만
    무겁고 이후 재빌드는 신규 신고분만 받는다.
    """
    raw = _read_json(_report_cache_path())
    return raw if isinstance(raw, dict) else {}


def _save_report_cache(cache: dict[str, Any]) -> None:
    _write_json(_report_cache_path(), cache)


def _price_cache_path(as_of_date: str) -> Path:
    return _nps_dir() / f"price-cache-{as_of_date}.json"


# ---------------------------------------------------------------------------
# 가격(최신 종가) — 5%+ 한정 근사 비중용
# ---------------------------------------------------------------------------
def _make_price_fn(as_of_date: str):
    """LS bulk snapshot을 한 번 읽고 당일 캐시를 공유하는 가격 클로저."""
    base = get_settings().open_trading_api_base_url.rstrip("/")
    cache_path = _price_cache_path(as_of_date)
    cache: dict[str, float] = {}
    raw = _read_json(cache_path)
    # 과거 파일은 KIS/일봉 출처가 섞인 평문 code→price map이었다. provenance가
    # 없는 값은 승계하지 않고 LS bulk 형식만 읽어 source 경계를 보존한다.
    cached_prices = (
        raw.get("prices")
        if isinstance(raw, dict) and raw.get("source") == "ls-redis"
        else None
    )
    if isinstance(cached_prices, dict):
        for code, value in cached_prices.items():
            try:
                cache[code] = float(value)
            except (TypeError, ValueError):
                continue

    def _flush() -> None:
        if cache:
            _write_json(cache_path, {"source": "ls-redis", "prices": cache})

    def _prepare(codes: list[str]) -> None:
        pending = sorted({code for code in codes if code and code not in cache})
        if not pending:
            return
        url = f"{base}/api/markets/realtime/prices"
        try:
            resp = requests.get(
                url,
                params={"codes": ",".join(pending), "market": "UN"},
                timeout=15,
            )
            resp.raise_for_status()
            payload = resp.json()
        except Exception:  # noqa: BLE001 - 가격은 best-effort
            return
        for quote in payload.get("quotes") or []:
            if not isinstance(quote, dict) or not quote.get("present"):
                continue
            code = str(quote.get("code") or "").strip()
            try:
                value = float(quote.get("price") or 0)
            except (TypeError, ValueError):
                continue
            if code and value > 0:
                cache[code] = value
        _flush()

    def _latest_close(code: str) -> float | None:
        if not code:
            return None
        return cache.get(code)

    _latest_close.prepare = _prepare  # type: ignore[attr-defined]
    _latest_close.flush = _flush  # type: ignore[attr-defined]
    return _latest_close


# ---------------------------------------------------------------------------
# 보유 스냅샷
# ---------------------------------------------------------------------------
def refresh_holdings(
    *, lookback_days: int | None = None, with_price: bool = True
) -> dict[str, Any]:
    lookback = lookback_days or _default_lookback_days()
    if _BUILDING.is_set():
        # 이미 다른 스레드가 빌드 중이면 중복 빌드를 피하고 기존 스냅샷을 준다.
        existing = _read_json(_holdings_path())
        if existing is not None:
            return existing
    _BUILDING.set()
    try:
        from .providers.adapters import kr_nps

        as_of = kst_now().strftime("%Y%m%d")
        price_fn = _make_price_fn(as_of) if with_price else None

        # 유니버스 영속 + 발견 sweep 상한: 552일 전체 sweep은 ~560페이지라 병렬로도
        # 무겁고 스로틀을 유발한다. 발견은 상한(_SWEEP_CAP_DAYS, 기본 180일)까지만
        # 훑고(활발히 리밸런싱하는 NPS라 최근 180일이면 현 유니버스 거의 포착),
        # 이후 재빌드는 최근 창(_INCREMENTAL_SWEEP_DAYS)만 훑어 신규 corp만 union·누적.
        # 표시용 lookback(데이터 시작일)은 그대로 두고(종목별 이력은 majorstock이 제공),
        # 발견 창만 제한한다.
        known = _load_universe()
        seed_sweep = min(lookback, _SWEEP_CAP_DAYS)
        sweep_days = _INCREMENTAL_SWEEP_DAYS if known else seed_sweep
        discovered = kr_nps.discover_nps_universe(end_date=as_of, lookback_days=sweep_days)
        universe = {**known, **discovered}
        if universe:
            _save_universe(universe)

        report_cache = _load_report_cache()
        cached_before = len(report_cache)
        snapshot = kr_nps.build_holdings_from_universe(
            universe,
            end_date=as_of,
            lookback_days=lookback,
            price_fn=price_fn,
            report_cache=report_cache,
        )
        if len(report_cache) != cached_before:
            _save_report_cache(report_cache)
        if price_fn is not None and hasattr(price_fn, "flush"):
            price_fn.flush()  # type: ignore[attr-defined]
        snapshot["generated_at"] = kst_now().isoformat()
        snapshot["building"] = False
        _write_json(_holdings_path(), snapshot)
        logger.info(
            "NPS holdings refreshed: %s holdings (priced %s, document-recovered %s, "
            "unresolved %s / stale-latest %s, report cache %s)",
            snapshot.get("total_holdings"),
            snapshot.get("priced_count"),
            snapshot.get("document_recovered"),
            snapshot.get("document_unresolved"),
            snapshot.get("document_stale_latest"),
            len(report_cache),
        )
        return snapshot
    finally:
        _BUILDING.clear()


def _building_placeholder() -> dict[str, Any]:
    return {
        "generated_at": None,
        "as_of_date": kst_now().strftime("%Y%m%d"),
        "lookback_days": _default_lookback_days(),
        "source": "OpenDART 지분공시(주식등의대량보유상황보고서 · majorstock.json)",
        "coverage_note": (
            "DART 5% 대량보유 공시 기준. 5% 미만 보유분은 미공시라 누락 — "
            "비중은 5%+ 유니버스 한정 근사(보유주식수×최신종가)."
        ),
        "total_holdings": 0,
        "priced_count": 0,
        "total_market_value": None,
        "weight_basis": None,
        "holdings": [],
        "building": True,
    }


def get_holdings(*, max_age_seconds: int = _HOLDINGS_MAX_AGE_SECONDS) -> dict[str, Any]:
    """캐시 우선. 없으면 백그라운드 빌드 시작 + '집계 중' placeholder(동기 블로킹 회피).

    최초 빌드는 majorstock 수백 콜로 수십 초 걸릴 수 있어 게이트웨이 타임아웃을
    넘기지 않도록 동기 블로킹하지 않는다. 프론트는 building=true 를 보고 폴링한다.
    """
    path = _holdings_path()
    cached = _read_json(path)
    if cached is None:
        if not _BUILDING.is_set():
            _spawn(lambda: _guarded(refresh_holdings))
        return _building_placeholder()
    age = time.time() - path.stat().st_mtime if path.exists() else 1e9
    if age > max_age_seconds and not _BUILDING.is_set():
        _spawn(lambda: _guarded(refresh_holdings))
    return cached


# ---------------------------------------------------------------------------
# 일별 변동 브리핑 (KRX 마감 후 / NXT 마감 후)
# ---------------------------------------------------------------------------
def _summarize_ko(briefing: dict[str, Any]) -> str:
    counts = briefing.get("counts") or {}
    total = briefing.get("change_count") or 0
    if total == 0:
        return "국민연금 신규 지분공시 없음 — 5%+ 대량보유 변동 미접수."
    parts = []
    for label in ("매수", "매도", "신규", "목적변경"):
        n = counts.get(label) or 0
        if n:
            parts.append(f"{label} {n}")
    head = " · ".join(parts) if parts else "변동"
    top = (briefing.get("changes") or [])[:1]
    tail = ""
    if top:
        t = top[0]
        irds = t.get("stkrt_irds")
        arrow = "↑" if (irds or 0) > 0 else ("↓" if (irds or 0) < 0 else "·")
        if irds is not None:
            tail = f" 최대변동 {t.get('name')} {arrow}{abs(irds):.2f}%p"
    return f"국민연금 지분공시 {total}건 ({head}).{tail}"


def run_daily_briefing(
    session: str, *, session_date: str | None = None, refresh_after: bool = True
) -> dict[str, Any]:
    """session: 'KRX' | 'NXT'. 해당일 접수된 국민연금 지분공시 변동내역 스냅샷 + 보유 갱신."""
    target = session_date or kst_now().strftime("%Y%m%d")
    briefing = build_nps_daily_changes(target)
    briefing["session"] = session
    briefing["generated_at"] = kst_now().isoformat()
    briefing["summary_ko"] = _summarize_ko(briefing)

    _write_json(_briefing_path(target, session), briefing)
    _write_json(_briefing_latest_path(), briefing)

    # 변동이 있으면 "마지막 변동 배치" 보관 + (오늘 실행이면) 보유 스냅샷(비중) 최신화.
    if briefing.get("change_count"):
        _write_json(_briefing_last_change_path(), briefing)
        if refresh_after:
            try:
                refresh_holdings()
            except Exception as exc:  # noqa: BLE001
                logger.warning("NPS holdings refresh after briefing failed: %s", exc)

    _mark_ran(target, session)
    logger.info("NPS %s briefing for %s: %s changes", session, target, briefing.get("change_count"))
    return briefing


def seed_briefing_if_empty() -> None:
    """콜드 기동 시 브리핑이 비어 있으면 최근 변동 배치를 1회 시드.

    국민연금 약식 대량보유는 월 1회 일괄 보고라, 최근 40일 D001을 한 번 훑어
    가장 최근 접수일의 변동 배치를 last-change로 채워 박스가 즉시 내용을 갖게 한다.
    """
    if _read_json(_briefing_last_change_path()) is not None:
        return
    from .providers.adapters.kr_nps import (
        _DETAIL_LARGE_HOLDING,
        _norm_date,
        _sweep_nps_disclosures,
    )

    end = kst_now()
    bgn = end - timedelta(days=45)
    items = _sweep_nps_disclosures(
        bgn.strftime("%Y%m%d"), end.strftime("%Y%m%d"), detail_ty=_DETAIL_LARGE_HOLDING
    )
    dates = sorted(
        {_norm_date(i.get("rcept_dt")) for i in items if i.get("rcept_dt")}, reverse=True
    )
    # 최신순으로 훑어 '실제 변동이 있는' 첫 배치를 시드(단건 공시가 majorstock에 아직
    # 반영 안 돼 0건인 날은 건너뜀). 비용 상한을 위해 최대 10개 날짜만 시도.
    for date in dates[:10]:
        try:
            briefing = run_daily_briefing("AUTO", session_date=date, refresh_after=False)
        except Exception as exc:  # noqa: BLE001
            logger.warning("NPS briefing seed failed for %s: %s", date, exc)
            continue
        if briefing.get("change_count"):
            return


def get_briefing() -> dict[str, Any] | None:
    return _read_json(_briefing_latest_path())


def get_last_change_briefing() -> dict[str, Any] | None:
    return _read_json(_briefing_last_change_path())


def list_recent_briefings(limit: int = 14) -> list[dict[str, Any]]:
    briefings_dir = _nps_dir() / "briefings"
    files = sorted(
        (p for p in briefings_dir.glob("*-*.json") if p.name != "latest.json"),
        reverse=True,
    )
    out: list[dict[str, Any]] = []
    for path in files[:limit]:
        payload = _read_json(path)
        if payload:
            out.append(
                {
                    "session_date": payload.get("session_date"),
                    "session": payload.get("session"),
                    "change_count": payload.get("change_count"),
                    "counts": payload.get("counts"),
                    "summary_ko": payload.get("summary_ko"),
                    "generated_at": payload.get("generated_at"),
                }
            )
    return out


# ---------------------------------------------------------------------------
# 스케줄 상태 마커
# ---------------------------------------------------------------------------
def _load_state() -> dict[str, Any]:
    return _read_json(_state_path()) or {}


def _mark_ran(session_date: str, session: str) -> None:
    state = _load_state()
    state.setdefault("runs", {})[f"{session_date}:{session}"] = kst_now().isoformat()
    state["last_run_at"] = kst_now().isoformat()
    _write_json(_state_path(), state)


def _has_ran(session_date: str, session: str) -> bool:
    return f"{session_date}:{session}" in (_load_state().get("runs") or {})


# ---------------------------------------------------------------------------
# 백그라운드 실행 유틸
# ---------------------------------------------------------------------------
def _guarded(fn) -> None:
    try:
        fn()
    except Exception as exc:  # noqa: BLE001
        logger.warning("NPS background task failed: %s", exc)


def _spawn(fn) -> None:
    threading.Thread(target=fn, name="nps-task", daemon=True).start()
