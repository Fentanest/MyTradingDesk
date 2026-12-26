from __future__ import annotations

from copy import deepcopy
from datetime import datetime
import os
from typing import Any, Callable, Dict, Sequence, Type

from ._market_clock import market_now, market_today_iso, market_zone


def build_submitted_run(
    payload: Dict[str, Any],
    *,
    analysis_run_cls: Type[Any],
    analyst_options: Sequence[Dict[str, Any]],
    analyst_order: Sequence[str],
    provider_metadata: Dict[str, Any],
    default_config: Dict[str, Any],
    normalize_ticker_symbol_fn: Callable[[str], str],
    detect_asset_type_fn: Callable[[str], str],
    default_backend_url_fn: Callable[[str], str | None],
    run_id_factory: Callable[[], str],
    # 기본 시계를 **존 명시**로 둔다(종전 naive `datetime.now` 는 컨테이너 TZ 를 탔다).
    # 주입은 그대로 가능하다 — 테스트가 가짜 시계를 넣는 계약을 지킨다.
    now_fn: Callable[[], datetime] = lambda: market_now("kr"),
) -> Any:
    ticker = normalize_ticker_symbol_fn(payload.get("ticker", ""))
    if not ticker:
        raise ValueError("Ticker is required.")
    # 문자셋은 cli/utils.is_valid_ticker_input 과 일치시켜야 한다. 정규화가
    # `XAUUSD` -> `GC=F`, `EURUSD` -> `EURUSD=X` 를 만들어내므로 `=` 를 막으면
    # 자기 정규화 결과를 되튕긴다.
    if (
        len(ticker) > 32
        or ticker in {".", ".."}
        or not any(ch.isalnum() for ch in ticker)
        or any(ch not in "._-^=" and not ch.isalnum() for ch in ticker)
    ):
        raise ValueError("Ticker contains unsupported characters.")

    asset_type = detect_asset_type_fn(ticker)
    analysts = payload.get("analysts") or [item["value"] for item in analyst_options]
    analysts = [analyst for analyst in analyst_order if analyst in analysts]
    if asset_type == "crypto":
        analysts = [analyst for analyst in analysts if analyst != "fundamentals"]
    if not analysts:
        raise ValueError("At least one analyst must be selected.")

    request = deepcopy(payload)
    request["ticker"] = ticker
    request["asset_type"] = asset_type
    request["analysts"] = analysts
    request["llm_provider"] = (request.get("llm_provider") or "").lower()
    if not request["llm_provider"]:
        raise ValueError("LLM provider is required.")
    if request["llm_provider"] not in provider_metadata:
        raise ValueError(f"Unsupported provider: {request['llm_provider']}")

    # **시장을 먼저 정한 뒤 날짜를 정한다.** 종전에는 순서가 반대라, 시장을 알기
    # 전에 컨테이너 로컬 날짜(KST)로 analysis_date 를 박았다. 그래서 미장 분석을
    # 아침에 넣으면 ET 로는 아직 열리지도 않은 날이 기본값이 됐다 — `_market_clock`
    # 모듈 주석의 거울상 사고.
    request.setdefault("market_profile", os.environ.get("TRADINGAGENTS_MARKET_PROFILE", "auto"))

    today = now_fn()
    # 주입된 naive 시계는 **국장 벽시계로 해석**한다(이 프로젝트의 기준 축).
    # 시장별 날짜는 그 하나의 순간에서 환산하므로, 시계가 두 군데서 들어오지 않는다.
    today_aware = today if today.tzinfo is not None else today.replace(tzinfo=market_zone("kr"))
    request.setdefault(
        "analysis_date", market_today_iso(request["market_profile"], now=today_aware)
    )
    try:
        analysis_date = datetime.strptime(request["analysis_date"], "%Y-%m-%d")
    except ValueError as exc:
        raise ValueError("Analysis date must use YYYY-MM-DD.") from exc
    # 미래 판정은 **KST 기준을 유지한다.** KST 는 ET 보다 13~14시간 앞서므로 KST
    # 날짜가 두 시장의 유효한 날짜를 모두 통과시킨다 — ET 기준으로 좁히면 국장
    # 사용자가 오늘을 넣지 못한다.
    if analysis_date.date() > today_aware.date():
        raise ValueError("Analysis date cannot be in the future.")

    request.setdefault("research_depth", 3)
    request.setdefault("output_language", default_config["output_language"])
    request.setdefault("checkpoint_enabled", bool(default_config["checkpoint_enabled"]))
    request.setdefault("clear_checkpoints", False)
    request["backend_url"] = request.get("backend_url") or default_backend_url_fn(request["llm_provider"])

    if not (request.get("output_language") or "").strip():
        raise ValueError("Output language is required.")
    if not (request.get("quick_model") or "").strip():
        raise ValueError("Quick-thinking model is required.")
    if not (request.get("deep_model") or "").strip():
        raise ValueError("Deep-thinking model is required.")

    return analysis_run_cls(
        run_id=run_id_factory(),
        request=request,
        ticker=ticker,
        asset_type=asset_type,
        market_profile=request["market_profile"],
        selected_analysts=analysts,
    )
