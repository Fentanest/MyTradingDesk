"""테마 D2 Unit3 — 리포트→감시봇 잡 브리지 단위 테스트."""

from __future__ import annotations

import pytest

from tradingagents.web import watch_bot_bridge as bridge


def _buy_report(**overrides):
    report = {
        "run_id": "run-xyz",
        "ticker": "005930",
        "analysis_date": "2026-06-29",
        "signal": "BUY",
        "trade_plan": {
            "trader_action": "BUY",
            "entry_price": 70000,
            "stop_loss": 66000,
            "price_target": "78,000",
            "confidence": "medium",
            "confidence_source": "model",
        },
    }
    report.update(overrides)
    return report


def test_entry_graph_has_valid_watch_bot_node_kinds():
    algo = bridge.build_entry_algorithm_graph()
    graph = algo["graph"]
    assert graph["entryTrigger"] == "bar_close"
    kinds = {n["id"]: n["kind"] for n in graph["nodes"]}
    assert kinds == {
        "trigger": "trigger",
        "entry": "condition",
        "buy": "action",
        "set_long": "state",
    }
    # 진입 condition은 expression 모드 + entry_price 파라미터 참조.
    entry = next(n for n in graph["nodes"] if n["id"] == "entry")
    assert entry["data"]["mode"] == "expression"
    assert "$entry_price" in entry["data"]["expression"]
    assert 'position_state == "flat"' in entry["data"]["expression"]
    # buy로 가는 엣지는 true 브랜치.
    buy_edge = next(e for e in graph["edges"] if e["target"] == "buy")
    assert buy_edge["branch"] == "true"
    # position_state 기본값 flat.
    var = next(v for v in algo["stateVariables"] if v["name"] == "position_state")
    assert var["initialValue"] == "flat"


def test_build_request_injects_entry_stop_target():
    req = bridge.build_watch_bot_job_request(_buy_report(), target="dry")
    assert req["params"]["entry_price"] == 70000.0
    assert req["params"]["stop_loss"] == 66000.0
    assert req["params"]["price_target"] == 78000.0
    # D2 보호 스톱/익절을 절대가(u64)로 주입.
    assert req["protective_stop_price"] == 66000
    assert req["protective_take_profit_price"] == 78000
    # B1 지정가 진입.
    assert req["order_price_type"] == "limit"
    assert req["stocks"][0]["code"] == "005930"
    assert req["builder_state"]["algorithm"]["graph"]["entryTrigger"] == "bar_close"
    assert req["risk_policy"] == {
        "research_run_id": "run-xyz",
        "research_confidence": "medium",
        "research_confidence_source": "model",
        "research_sizing_multiplier": 0.75,
    }


@pytest.mark.parametrize(
    ("confidence", "source", "expected"),
    [
        ("low", "model", 0.50),
        ("medium", "model", 0.75),
        ("high", "model", 1.00),
        ("medium-high", "derived_from_rating", 1.00),
    ],
)
def test_research_confidence_is_consumed_once_and_only_reduces_size(
    confidence, source, expected
):
    report = _buy_report()
    report["trade_plan"]["confidence"] = confidence
    report["trade_plan"]["confidence_source"] = source
    policy = bridge.build_watch_bot_job_request(report, target="dry")["risk_policy"]
    assert policy["research_sizing_multiplier"] == expected
    assert 0 < policy["research_sizing_multiplier"] <= 1


def test_missing_or_unknown_research_confidence_fails_closed():
    for confidence, source in ((None, None), ("certain", "model"), ("high", "unknown")):
        report = _buy_report()
        report["trade_plan"]["confidence"] = confidence
        report["trade_plan"]["confidence_source"] = source
        with pytest.raises(bridge.TradePlanInputError):
            bridge.build_watch_bot_job_request(report, target="dry")


def test_dry_target_autostarts_paper_live_target_disabled_prod():
    dry = bridge.build_watch_bot_job_request(_buy_report(), target="dry")
    assert dry["dry_run"] is True
    assert dry["enabled"] is True
    assert dry["execution_profile"] == "paper"

    live = bridge.build_watch_bot_job_request(_buy_report(), target="live")
    # 실주문 잡은 비활성 생성(수동 검토 후 시작) — G4와 동일한 안전장치.
    assert live["dry_run"] is False
    assert live["enabled"] is False
    assert live["execution_profile"] == "prod"
    assert "(실주문)" in live["name"]


def test_broker_normalization_falls_back_to_default():
    req = bridge.build_watch_bot_job_request(
        _buy_report(), target="live", execution_provider="kiwoom"
    )
    assert req["execution_provider"] == "kiwoom"
    bad = bridge.build_watch_bot_job_request(
        _buy_report(), target="live", execution_provider="bogus"
    )
    assert bad["execution_provider"] == bridge._DEFAULT_BROKER


def test_non_buy_signal_is_rejected():
    for sig in ("SELL", "HOLD", "매도", "관망"):
        with pytest.raises(bridge.TradePlanInputError):
            bridge.build_watch_bot_job_request(
                _buy_report(signal=sig, trade_plan={"trader_action": sig, "entry_price": 100}),
                target="dry",
            )


def test_missing_entry_price_is_rejected():
    report = _buy_report()
    report["trade_plan"]["entry_price"] = None
    with pytest.raises(bridge.TradePlanInputError):
        bridge.build_watch_bot_job_request(report, target="dry")


def test_coerce_price_handles_currency_and_ranges():
    assert bridge._coerce_price("₩70,000") == 70000.0
    assert bridge._coerce_price("70,000 ~ 72,000") == 71000.0
    assert bridge._coerce_price("$123.45") == 123.45
    assert bridge._coerce_price(None) is None
    assert bridge._coerce_price("n/a") is None


def test_create_jobs_posts_to_each_workspace():
    calls = []

    class _Resp:
        status_code = 200

        def json(self):
            return {"status": "success", "data": {"id": "job-1"}}

    def fake_post(url, json=None, timeout=None):
        calls.append((url, json))
        return _Resp()

    results = bridge.create_watch_bot_jobs(
        _buy_report(),
        targets=["dry", "live"],
        execution_provider="ls",
        base_url="http://gw:2997",
        post=fake_post,
    )
    assert [r["target"] for r in results] == ["dry", "live"]
    assert all(r["ok"] for r in results)
    urls = [c[0] for c in calls]
    assert "http://gw:2997/api/auto-trading/dry-run/jobs" in urls
    assert "http://gw:2997/api/auto-trading/live-order/jobs" in urls
    # 게이트웨이에는 execution_provider가 바디로 전달돼야 함(JSON 프록시는 쿼리 미전달).
    assert all(c[1]["execution_provider"] == "ls" for c in calls)


def test_watch_job_endpoint_reads_report_and_creates_jobs(monkeypatch):
    from fastapi.testclient import TestClient

    from tradingagents.web import app as web_app

    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: _buy_report())
    captured = {}

    def fake_create(report, *, targets, execution_provider, quantity_per_trade):
        captured["targets"] = list(targets)
        captured["broker"] = execution_provider
        return [{"target": t, "ok": True, "status_code": 200, "job": {"config": {"name": "x"}}, "message": None} for t in targets]

    monkeypatch.setattr(web_app, "create_watch_bot_jobs", fake_create)

    client = TestClient(web_app.app)
    resp = client.post("/api/runs/run-xyz/watch-job", json={"targets": ["dry", "live"], "execution_provider": "ls"})
    assert resp.status_code == 200
    body = resp.json()
    assert body["status"] == "success"
    assert [r["target"] for r in body["results"]] == ["dry", "live"]
    assert captured["targets"] == ["dry", "live"]
    assert captured["broker"] == "ls"


def test_watch_job_endpoint_retry_with_same_key_does_not_create_again(tmp_path, monkeypatch):
    from fastapi.testclient import TestClient

    from tradingagents.default_config import DEFAULT_CONFIG
    from tradingagents.web import app as web_app

    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(tmp_path))
    web_app._watch_job_intents.clear_memory()
    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: _buy_report())
    calls = []

    def fake_create(
        report,
        *,
        targets,
        execution_provider,
        quantity_per_trade,
        client_request_id=None,
        run_id=None,
    ):
        calls.append((list(targets), client_request_id, run_id))
        return [{"target": t, "ok": True, "status_code": 200, "job": {"id": f"J{len(calls)}"}, "message": None} for t in targets]

    monkeypatch.setattr(web_app, "create_watch_bot_jobs", fake_create)
    client = TestClient(web_app.app)
    body = {"targets": ["dry"], "client_request_id": "k1"}
    first = client.post("/api/runs/run-xyz/watch-job", json=body)
    retry = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert first.status_code == retry.status_code == 200
    assert retry.json() == first.json() and len(calls) == 1
    assert calls[0] == (["dry"], "k1", "run-xyz")
    changed = client.post("/api/runs/run-xyz/watch-job", json={**body, "quantity_per_trade": 2})
    assert changed.status_code == 409 and len(calls) == 1
    other = client.post("/api/runs/run-xyz/watch-job", json={"targets": ["dry"], "client_request_id": "k2"})
    assert other.status_code == 200 and len(calls) == 2


def test_watch_job_endpoint_404_when_no_report(monkeypatch):
    from fastapi.testclient import TestClient

    from tradingagents.web import app as web_app

    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: None)
    client = TestClient(web_app.app)
    resp = client.post("/api/runs/missing/watch-job", json={"targets": ["dry"]})
    assert resp.status_code == 404


def test_watch_job_endpoint_rejects_non_positive_quantity():
    from fastapi.testclient import TestClient

    from tradingagents.web import app as web_app

    client = TestClient(web_app.app)
    resp = client.post(
        "/api/runs/run-xyz/watch-job",
        json={"targets": ["dry"], "quantity_per_trade": 0},
    )
    assert resp.status_code == 422


def test_watch_job_endpoint_422_for_non_buy(monkeypatch):
    from fastapi.testclient import TestClient

    from tradingagents.web import app as web_app

    hold = _buy_report(signal="HOLD")
    hold["trade_plan"]["trader_action"] = "HOLD"
    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: hold)
    client = TestClient(web_app.app)
    resp = client.post("/api/runs/run-xyz/watch-job", json={"targets": ["dry"]})
    assert resp.status_code == 422


def test_create_jobs_reports_partial_failure_without_aborting():
    class _OkResp:
        status_code = 200

        def json(self):
            return {"status": "success", "data": {"id": "job-dry"}}

    def fake_post(url, json=None, timeout=None):
        if "live-order" in url:
            raise RuntimeError("connection refused")
        return _OkResp()

    results = bridge.create_watch_bot_jobs(
        _buy_report(),
        targets=["dry", "live"],
        base_url="http://gw:2997",
        post=fake_post,
    )
    by_target = {r["target"]: r for r in results}
    assert by_target["dry"]["ok"] is True
    assert by_target["live"]["ok"] is False
    assert "connection refused" in by_target["live"]["message"]


def test_create_jobs_forwards_deterministic_client_request_id_per_target():
    calls = []

    class _Resp:
        status_code = 200

        def json(self):
            return {"status": "success", "data": {"id": "job-1"}}

    def fake_post(url, json=None, timeout=None):
        calls.append((url, json))
        return _Resp()

    bridge.create_watch_bot_jobs(
        _buy_report(),
        targets=["dry", "live"],
        base_url="http://gw:2997",
        post=fake_post,
        client_request_id="req-abc",
        run_id="run-xyz",
    )
    assert len(calls) == 2
    dry_key = calls[0][1]["client_request_id"]
    live_key = calls[1][1]["client_request_id"]
    assert dry_key != live_key
    assert dry_key == bridge.derive_watch_bot_client_request_id(
        "req-abc", target="dry", run_id="run-xyz"
    )
    assert live_key == bridge.derive_watch_bot_client_request_id(
        "req-abc", target="live", run_id="run-xyz"
    )
    assert len(dry_key) <= 128 and len(live_key) <= 128

    long_key = bridge.derive_watch_bot_client_request_id(
        "k" * 128, target="live", run_id="run-very-long-identifier"
    )
    assert len(long_key) <= 128
    assert long_key == bridge.derive_watch_bot_client_request_id(
        "k" * 128, target="live", run_id="run-very-long-identifier"
    )

    no_id_req = bridge.build_watch_bot_job_request(_buy_report(), target="dry")
    assert "client_request_id" not in no_id_req


def test_watch_job_endpoint_concurrent_two_requests_call_bridge_once(tmp_path, monkeypatch):
    import threading
    from concurrent.futures import ThreadPoolExecutor

    from fastapi.testclient import TestClient

    from tradingagents.default_config import DEFAULT_CONFIG
    from tradingagents.web import app as web_app

    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(tmp_path))
    web_app._watch_job_intents.clear_memory()
    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: _buy_report())
    calls = []

    def fake_create(
        report,
        *,
        targets,
        execution_provider,
        quantity_per_trade,
        client_request_id=None,
        run_id=None,
    ):
        calls.append((list(targets), client_request_id, run_id))
        return [
            {"target": t, "ok": True, "status_code": 200, "job": {"id": f"J-{len(calls)}"}, "message": None}
            for t in targets
        ]

    monkeypatch.setattr(web_app, "create_watch_bot_jobs", fake_create)
    client = TestClient(web_app.app)
    ready = threading.Barrier(2)
    body = {"targets": ["dry", "live"], "client_request_id": "conc-1"}

    def submit(_):
        ready.wait(timeout=5)
        return client.post("/api/runs/run-xyz/watch-job", json=body)

    with ThreadPoolExecutor(max_workers=2) as pool:
        first, second = list(pool.map(submit, range(2)))
    assert first.status_code == second.status_code == 200
    assert first.json() == second.json()
    assert len(calls) == 1


def test_watch_job_endpoint_persists_across_restart_and_expires_after_24h(tmp_path, monkeypatch):
    from datetime import UTC, datetime, timedelta

    from fastapi.testclient import TestClient

    from tradingagents.default_config import DEFAULT_CONFIG
    from tradingagents.web import app as web_app
    from tradingagents.web.watch_job_intents import WatchJobIntentStore

    clock = [datetime(2026, 12, 10, 0, 0, 0, tzinfo=UTC)]
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(tmp_path))
    monkeypatch.setattr(
        web_app,
        "_watch_job_intents",
        WatchJobIntentStore(web_app._watch_job_intents_root, now_fn=lambda: clock[0]),
    )
    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: _buy_report())
    calls = []

    def fake_create(
        report,
        *,
        targets,
        execution_provider,
        quantity_per_trade,
        client_request_id=None,
        run_id=None,
    ):
        calls.append((list(targets), client_request_id, run_id))
        return [
            {"target": t, "ok": True, "status_code": 200, "job": {"id": f"J-{len(calls)}"}, "message": None}
            for t in targets
        ]

    monkeypatch.setattr(web_app, "create_watch_bot_jobs", fake_create)
    client = TestClient(web_app.app)
    body = {"targets": ["dry"], "client_request_id": "restart-k1"}
    first = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert first.status_code == 200 and len(calls) == 1
    assert web_app._watch_job_intents.file_path().exists()

    # Simulate process restart: drop in-memory cache completely, keep disk ledger.
    web_app._watch_job_intents.clear_memory()
    clock[0] = clock[0] + timedelta(hours=23, minutes=59)
    replayed = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert replayed.status_code == 200
    assert replayed.json() == first.json()
    assert len(calls) == 1

    # Changed inputs against restored intent still return 409.
    conflict = client.post(
        "/api/runs/run-xyz/watch-job", json={**body, "quantity_per_trade": 3}
    )
    assert conflict.status_code == 409 and len(calls) == 1

    # After 24h TTL, intent expires and a new creation is allowed.
    clock[0] = datetime(2026, 12, 11, 0, 0, 0, tzinfo=UTC)
    after_ttl = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert after_ttl.status_code == 200 and len(calls) == 2


def test_watch_job_endpoint_does_not_cache_partial_failure_and_recovers_on_retry(
    tmp_path, monkeypatch
):
    from fastapi.testclient import TestClient

    from tradingagents.default_config import DEFAULT_CONFIG
    from tradingagents.web import app as web_app

    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(tmp_path))
    web_app._watch_job_intents.clear_memory()
    monkeypatch.setattr(web_app.manager, "get_structured_report", lambda run_id: _buy_report())
    attempts = []

    def fake_create(
        report,
        *,
        targets,
        execution_provider,
        quantity_per_trade,
        client_request_id=None,
        run_id=None,
    ):
        attempts.append(client_request_id)
        if len(attempts) == 1:
            return [
                {"target": "dry", "ok": True, "status_code": 200, "job": {"id": "J-dry"}, "message": None},
                {"target": "live", "ok": False, "status_code": None, "job": None, "message": "timeout"},
            ]
        return [
            {"target": "dry", "ok": True, "status_code": 200, "job": {"id": "J-dry"}, "message": None},
            {"target": "live", "ok": True, "status_code": 200, "job": {"id": "J-live"}, "message": None},
        ]

    monkeypatch.setattr(web_app, "create_watch_bot_jobs", fake_create)
    client = TestClient(web_app.app)
    body = {"targets": ["dry", "live"], "client_request_id": "partial-k1"}

    first = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert first.status_code == 200
    assert any(not item["ok"] for item in first.json()["results"])
    assert not web_app._watch_job_intents.file_path().exists()

    retry = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert retry.status_code == 200
    assert all(item["ok"] for item in retry.json()["results"])
    assert attempts == ["partial-k1", "partial-k1"]

    # Now persisted: third call returns cached completed result without calling bridge again.
    web_app._watch_job_intents.clear_memory()
    cached = client.post("/api/runs/run-xyz/watch-job", json=body)
    assert cached.status_code == 200
    assert cached.json() == retry.json()
    assert len(attempts) == 2


def test_watch_job_intents_follows_reloaded_default_config_results_dir(tmp_path, monkeypatch):
    import importlib

    import tradingagents.default_config as default_config_module
    from tradingagents.web import app as web_app

    reloaded = importlib.reload(default_config_module)
    monkeypatch.setitem(reloaded.DEFAULT_CONFIG, "results_dir", str(tmp_path))
    assert web_app._watch_job_intents.file_path() == tmp_path / "watch_job_intents.json"
