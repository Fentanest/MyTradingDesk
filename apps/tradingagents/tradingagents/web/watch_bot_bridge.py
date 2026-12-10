"""테마 D2 Unit3 — 리포트 구조화 트레이드플랜 → 감시봇(watch-bot) 잡 브리지.

2999 리포트의 ``structured_trade_plan`` (entry_price / stop_loss / price_target /
ticker / signal)을 읽어 core-engine watch-bot 잡으로 변환·생성한다. 사장님 결정에
따라 진입은 **"진입가 지정가 진입"** — 현재가가 ``entry_price`` 이하로 내려올 때
``bar_close``마다 1회 매수(지정가, 테마 B1)하고, 그 후 잡 레벨 보호
스톱(``stop_loss``)·익절(``price_target``)로 청산한다(테마 D2 Unit1).

설계 메모
---------
* **진입 그래프**: ``trigger(bar_close) → condition(expression) → action(buy) →
  state(position_state=long)`` 4노드. condition 식은
  ``state.position_state == "flat" && close <= $entry_price`` — flat일 때만 1회
  매수한다. ``entry_price``는 ``params``로 주입해 ``$entry_price``로 참조한다.
* **재진입 방지(낙하 칼날 잡기 차단)**: 매수 시 position_state를 ``long``으로
  쓰고, 보호 청산은 graph 밖(config 레벨, D2 Unit1)에서 처리하므로 청산 후에도
  position_state가 ``long``으로 남는다 → 스톱아웃(가격 < entry) 후 동일가 재매수가
  막힌다. 사실상 1회성 브래킷 진입.
* **지정가 진입**: ``order_price_type="limit"`` (B1). 조건이 ``close <= entry``일
  때만 발화하므로 시장이 이미 진입가 부근 → marketable limit이 진입가 근처에서
  체결된다.
* **백엔드 무변경**: 기존 operand/expression 조건 + B1 지정가 + D2 보호청산을
  그대로 재사용한다 — core-engine 코드 변경 없음.
* **입력 우선 검증**: gateway URL 확인보다 트레이드플랜을 먼저 검증한다. 잘못된
  HOLD/SELL 입력을 배포 설정 오류(502)로 위장하는 순서는 기각한다.

이 브리지는 매수(BUY) 시그널 + 유효한 ``entry_price``가 있는 리포트만 잡으로
만든다(롱-온리 현물 시스템이므로 SELL/HOLD는 거부).
"""

from __future__ import annotations

import hashlib
import os
import re
from typing import Any, Dict, List, Optional, Sequence

import requests

__all__ = [
    "WatchBotBridgeError",
    "TradePlanInputError",
    "build_entry_algorithm_graph",
    "build_watch_bot_builder_state",
    "build_watch_bot_job_request",
    "create_watch_bot_jobs",
    "derive_watch_bot_client_request_id",
]

_MAX_CLIENT_REQUEST_ID_LEN = 128


def derive_watch_bot_client_request_id(
    client_request_id: str,
    *,
    target: str,
    run_id: str | None = None,
) -> str:
    """Derive a deterministic <=128-char core ``client_request_id`` per target."""
    token = client_request_id.strip()
    scope = (run_id or "").strip()
    raw = f"ta:{scope}:{target}:{token}" if scope else f"ta:{target}:{token}"
    if len(raw) <= _MAX_CLIENT_REQUEST_ID_LEN:
        return raw
    digest = hashlib.sha256(raw.encode("utf-8")).hexdigest()
    return f"ta:{target}:{digest}"

# 게이트웨이 watch-bot 워크스페이스 프리픽스 (api-gateway-go RegisterAutoTrading).
_WORKSPACE_PATH = {
    "dry": "/auto-trading/dry-run/jobs",
    "live": "/auto-trading/live-order/jobs",
}

# 유효 실행 브로커 (frontend types/execution.ts와 동일). 한투(hantu)는 별도 도입 시 추가.
_VALID_BROKERS = {"kis", "kiwoom", "ls", "toss"}
_DEFAULT_BROKER = (os.getenv("WATCH_BOT_DEFAULT_BROKER", "kis") or "kis").strip().lower()


class WatchBotBridgeError(RuntimeError):
    """게이트웨이 호출/생성 실패."""


class TradePlanInputError(ValueError):
    """리포트가 잡 생성에 필요한 트레이드플랜을 갖추지 못함(매수 시그널/진입가 등)."""


# ---------------------------------------------------------------------------
# 값 파싱 헬퍼
# ---------------------------------------------------------------------------

def _coerce_price(value: Any) -> Optional[float]:
    """리포트의 가격 필드(숫자/문자열, ₩·$·콤마·범위)를 float로 정규화."""
    if value is None:
        return None
    if isinstance(value, (int, float)):
        return float(value) if value == value else None  # NaN 제외
    text = str(value).strip()
    if not text:
        return None
    # "70,000 ~ 72,000" 같은 범위는 중간값.
    parts = re.findall(r"-?\d[\d,]*\.?\d*", text.replace("，", ","))
    nums: List[float] = []
    for raw in parts:
        try:
            nums.append(float(raw.replace(",", "")))
        except ValueError:
            continue
    if not nums:
        return None
    return sum(nums) / len(nums)


def _trade_plan(report: Dict[str, Any]) -> Dict[str, Any]:
    plan = report.get("trade_plan")
    return plan if isinstance(plan, dict) else {}


def _signal_is_buy(report: Dict[str, Any]) -> bool:
    candidates = [
        report.get("signal"),
        _trade_plan(report).get("trader_action"),
        _trade_plan(report).get("action_now"),
    ]
    for raw in candidates:
        if raw is None:
            continue
        token = str(raw).strip().lower()
        if not token:
            continue
        if any(k in token for k in ("buy", "매수", "long")):
            return True
        if any(k in token for k in ("sell", "매도", "short", "hold", "관망", "보유")):
            return False
    return False


def _report_ticker(report: Dict[str, Any]) -> str:
    ticker = str(report.get("ticker") or "").strip()
    if not ticker:
        raise TradePlanInputError("리포트에 ticker가 없습니다")
    return ticker


def _research_risk_policy(report: Dict[str, Any]) -> Dict[str, Any]:
    """Translate one structured confidence signal into a reduction-only R% scale.

    ``confidence_source=derived_from_rating`` means the confidence is already a
    restatement of the portfolio rating; the bridge deliberately consumes it
    once rather than multiplying rating and confidence and double-counting the
    same model judgement.
    """
    plan = _trade_plan(report)
    confidence = str(plan.get("confidence") or "").strip().lower()
    source = str(plan.get("confidence_source") or "").strip().lower()
    aliases = {
        "low": "low",
        "medium-low": "low",
        "medium": "medium",
        "medium-high": "high",
        "high": "high",
    }
    tier = aliases.get(confidence)
    if tier is None or source not in {"model", "derived_from_rating"}:
        raise TradePlanInputError(
            "리포트의 confidence/confidence_source가 구조화 계약(low|medium|high, "
            "model|derived_from_rating)을 충족하지 않습니다"
        )
    multiplier = {"low": 0.50, "medium": 0.75, "high": 1.00}[tier]
    run_id = str(report.get("run_id") or "").strip()
    if not run_id:
        raise TradePlanInputError("리서치 신뢰도 배수에는 run_id가 필요합니다")
    return {
        "research_run_id": run_id,
        "research_confidence": tier,
        "research_confidence_source": source,
        "research_sizing_multiplier": multiplier,
    }


# ---------------------------------------------------------------------------
# 그래프 / builder_state 합성
# ---------------------------------------------------------------------------

def build_entry_algorithm_graph() -> Dict[str, Any]:
    """진입가 지정가 1회 매수 알고리즘 그래프.

    조건 식은 ``params.entry_price`` (``$entry_price``)를 참조하므로 그래프 자체는
    종목/가격에 독립적이다(잡 생성 시 params로 entry_price를 주입).
    """
    return {
        "stateVariables": [
            {"name": "position_state", "initialValue": "flat"},
        ],
        "graph": {
            "entryTrigger": "bar_close",
            "nodes": [
                {
                    "id": "trigger",
                    "kind": "trigger",
                    "title": "bar_close",
                    "data": {"trigger": "bar_close"},
                },
                {
                    "id": "entry",
                    "kind": "condition",
                    "title": "진입가 지정가 진입",
                    "data": {
                        "mode": "expression",
                        # flat일 때만, 현재가가 진입가 이하로 내려오면 1회 매수.
                        "expression": 'state.position_state == "flat" && close <= $entry_price',
                    },
                },
                {
                    "id": "buy",
                    "kind": "action",
                    "title": "매수",
                    "data": {"action": "buy"},
                },
                {
                    "id": "set_long",
                    "kind": "state",
                    "title": "long",
                    "data": {
                        "variable": "position_state",
                        "state_action": "write",
                        "write_expression": '"long"',
                    },
                },
            ],
            "edges": [
                {"source": "trigger", "target": "entry", "branch": None},
                {"source": "entry", "target": "buy", "branch": "true"},
                {"source": "buy", "target": "set_long", "branch": None},
            ],
        },
    }


def build_watch_bot_builder_state(report: Dict[str, Any]) -> Dict[str, Any]:
    """잡의 builder_state(algorithm.graph 포함)를 합성."""
    ticker = _report_ticker(report)
    analysis_date = str(report.get("analysis_date") or "").strip()
    name = f"[리포트] {ticker}" + (f" {analysis_date}" if analysis_date else "")
    return {
        "metadata": {
            "name": name,
            "description": f"2999 리서치 리포트 자동 생성 (run {report.get('run_id', '')})",
            "author": "report-bridge",
            "tags": ["report", "bracket"],
            "category": "report",
        },
        "algorithm": build_entry_algorithm_graph(),
    }


def build_watch_bot_job_request(
    report: Dict[str, Any],
    *,
    target: str,
    execution_provider: str = _DEFAULT_BROKER,
    quantity_per_trade: int = 1,
    enabled: Optional[bool] = None,
    client_request_id: str | None = None,
) -> Dict[str, Any]:
    """리포트 → watch-bot upsert 요청 바디(dict).

    ``target`` 은 ``"dry"`` 또는 ``"live"``. dry는 paper 프로파일·자동 시작(enabled),
    live는 prod 프로파일·**비활성 생성**(검토 후 수동 시작 — G4와 동일한 실계좌
    안전장치). ``enabled`` 를 직접 주면 기본 동작을 덮어쓴다.
    """
    if target not in ("dry", "live"):
        raise ValueError(f"target must be 'dry' or 'live', got {target!r}")
    if not _signal_is_buy(report):
        raise TradePlanInputError(
            "매수(BUY) 시그널 리포트만 감시봇 잡으로 만들 수 있습니다(현물 롱-온리)"
        )

    plan = _trade_plan(report)
    entry_price = _coerce_price(plan.get("entry_price"))
    if entry_price is None or entry_price <= 0:
        raise TradePlanInputError("리포트에 유효한 진입가(entry_price)가 없습니다")
    stop_loss = _coerce_price(plan.get("stop_loss"))
    price_target = _coerce_price(plan.get("price_target") or plan.get("take_profit"))

    ticker = _report_ticker(report)
    builder_state = build_watch_bot_builder_state(report)
    name = builder_state["metadata"]["name"]
    if target == "live":
        name = f"{name} (실주문)"

    is_dry = target == "dry"
    if enabled is None:
        # dry는 자동 시작, live는 비활성(수동 검토 후 시작).
        enabled = is_dry

    params: Dict[str, Any] = {"entry_price": entry_price}
    if stop_loss is not None:
        params["stop_loss"] = stop_loss
    if price_target is not None:
        params["price_target"] = price_target

    request: Dict[str, Any] = {
        "id": "",
        "name": name,
        "strategy_id": "",
        "strategy_name": "리포트 브래킷(지정가 진입)",
        "strategy_kind": "builder",
        "params": params,
        "builder_state": builder_state,
        "stocks": [{"code": ticker, "name": ticker}],
        "quantity_per_trade": max(1, int(quantity_per_trade)),
        # B1 — 진입가 부근 지정가 체결.
        "order_price_type": "limit",
        # D2 Unit1 — 리포트 손절/목표가를 잡 레벨 보호 스톱/익절로 강제.
        # u64(KRW) 필드 — 국장 기준. 미장 소수점은 반올림(근사).
        "dry_run": is_dry,
        "enabled": bool(enabled),
        "auto_sell": True,
        "execution_provider": _normalize_broker(execution_provider),
        "execution_profile": "paper" if is_dry else "prod",
        "risk_policy": _research_risk_policy(report),
    }
    if stop_loss is not None and round(stop_loss) >= 1:
        request["protective_stop_price"] = int(round(stop_loss))
    if price_target is not None and round(price_target) >= 1:
        request["protective_take_profit_price"] = int(round(price_target))
    if client_request_id is not None and client_request_id.strip():
        token = client_request_id.strip()
        if len(token) > _MAX_CLIENT_REQUEST_ID_LEN:
            token = derive_watch_bot_client_request_id(token, target=target)
        request["client_request_id"] = token

    return request


def _normalize_broker(value: Optional[str]) -> str:
    token = (value or "").strip().lower()
    return token if token in _VALID_BROKERS else _DEFAULT_BROKER


# ---------------------------------------------------------------------------
# 게이트웨이 호출
# ---------------------------------------------------------------------------

def _normalize_gateway_base_url(value: str) -> str:
    """OPEN_TRADING_API_BASE_URL → ``.../api`` 형태로 정규화(advanced_market_data와 동일 규칙)."""
    url = (value or "").strip().rstrip("/")
    if not url:
        return ""
    if re.search(r"/api$", url):
        return url
    return f"{url}/api"


def _gateway_base_url(explicit: Optional[str] = None) -> str:
    base = _normalize_gateway_base_url(
        explicit if explicit is not None else os.getenv("OPEN_TRADING_API_BASE_URL", "")
    )
    if not base:
        raise WatchBotBridgeError(
            "워치봇 연결 미설정"
        )
    return base


def create_watch_bot_jobs(
    report: Dict[str, Any],
    *,
    targets: Sequence[str],
    execution_provider: str = _DEFAULT_BROKER,
    quantity_per_trade: int = 1,
    base_url: Optional[str] = None,
    timeout: float = 30.0,
    post: Any = None,
    client_request_id: str | None = None,
    run_id: str | None = None,
) -> List[Dict[str, Any]]:
    """리포트로부터 dry/live 감시봇 잡을 생성한다.

    ``targets`` 는 ``"dry"``/``"live"`` 의 부분집합. 각 타깃마다 게이트웨이
    ``/auto-trading/{dry-run|live-order}/jobs`` 에 POST하고, 생성된 잡 요약 dict
    리스트를 돌려준다. 일부 실패해도 나머지는 진행하며, 결과 dict의 ``ok`` 플래그로
    성공 여부를 표시한다(첫 실패에서 중단하지 않음).
    """
    normalized = [t for t in dict.fromkeys(targets) if t in ("dry", "live")]
    if not normalized:
        raise ValueError("targets에는 'dry' 또는 'live'가 최소 하나 필요합니다")

    effective_run_id = run_id if run_id is not None else str(report.get("run_id") or "")
    requests_by_target = [
        (
            target,
            build_watch_bot_job_request(
                report,
                target=target,
                execution_provider=execution_provider,
                quantity_per_trade=quantity_per_trade,
                client_request_id=(
                    derive_watch_bot_client_request_id(
                        client_request_id,
                        target=target,
                        run_id=effective_run_id,
                    )
                    if client_request_id is not None and client_request_id.strip()
                    else None
                ),
            ),
        )
        for target in normalized
    ]
    base = _gateway_base_url(base_url)
    do_post = post or requests.post
    results: List[Dict[str, Any]] = []
    for target, body in requests_by_target:
        url = f"{base}{_WORKSPACE_PATH[target]}"
        try:
            response = do_post(url, json=body, timeout=timeout)
            payload = _safe_json(response)
            ok = getattr(response, "status_code", 0) < 400 and (
                not isinstance(payload, dict) or payload.get("status") != "error"
            )
            results.append(
                {
                    "target": target,
                    "ok": bool(ok),
                    "status_code": getattr(response, "status_code", None),
                    "job": payload.get("data") if isinstance(payload, dict) else None,
                    "message": payload.get("message") if isinstance(payload, dict) else None,
                }
            )
        except (TradePlanInputError, ValueError):
            # 입력 자체가 잘못됨 — 모든 타깃에서 동일하게 실패하므로 즉시 중단.
            raise
        except Exception as exc:  # noqa: BLE001 — 네트워크/직렬화 등은 타깃별 부분 실패로 보고.
            results.append(
                {"target": target, "ok": False, "status_code": None, "job": None, "message": str(exc)}
            )
    return results


def _safe_json(response: Any) -> Any:
    try:
        return response.json()
    except Exception:  # noqa: BLE001
        return None
