"""F2 operator switch values may change during the documented rollout."""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "scripts/verify-env-contracts.py"


@pytest.fixture(scope="module")
def verifier():
    spec = importlib.util.spec_from_file_location("verify_env_contracts", SCRIPT)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def documents_with_f2_values(verifier, notice: str, budget: str):
    example_keys, example_values = verifier.load_env(verifier.ROOT_EXAMPLE)
    assert example_values["FILL_NOTICE_SOURCE"] == "socket"
    assert example_values["FEED_FILL_BUDGET_MODE"] == "legacy"
    root_values = dict(example_values)
    root_values["FILL_NOTICE_SOURCE"] = notice
    root_values["FEED_FILL_BUDGET_MODE"] = budget
    return {
        verifier.ROOT_ENV: (example_keys, root_values),
        verifier.ROOT_EXAMPLE: (example_keys, example_values),
        **{
            path: verifier.load_env(path)
            for path in verifier.EXPECTED_AUXILIARY_KEYS
        },
    }


@pytest.mark.parametrize("notice", ["socket", "gateway"])
@pytest.mark.parametrize("budget", ["legacy", "f2"])
def test_documented_f2_operator_values_pass(verifier, notice: str, budget: str):
    verifier.verify_inventories(documents_with_f2_values(verifier, notice, budget))


@pytest.mark.parametrize(
    ("key", "notice", "budget"),
    [
        ("FILL_NOTICE_SOURCE", "unsupported", "legacy"),
        ("FEED_FILL_BUDGET_MODE", "socket", "unsupported"),
    ],
)
def test_undocumented_f2_operator_values_fail_without_disclosing_value(
    verifier, key: str, notice: str, budget: str
):
    documents = documents_with_f2_values(verifier, notice, budget)
    with pytest.raises(verifier.ContractError, match="F2 전환 스위치 허용 값 밖") as exc:
        verifier.verify_inventories(documents)
    assert key in str(exc.value)
    assert "unsupported" not in str(exc.value)


@pytest.mark.parametrize("value", ["off", "on"])
def test_n13_auction_operator_switch(verifier, value: str):
    documents = documents_with_f2_values(verifier, "socket", "legacy")
    assert documents[verifier.ROOT_EXAMPLE][1]["FEED_AUCTION_INDICATION"] == "on"
    documents[verifier.ROOT_ENV][1]["FEED_AUCTION_INDICATION"] = value
    verifier.verify_inventories(documents)


def test_n13_examples_only_never_reads_operator_env(verifier, monkeypatch):
    original = verifier.load_env
    reads = []

    def read(path):
        assert path != verifier.ROOT_ENV
        reads.append(path)
        return original(path)

    monkeypatch.setattr(verifier, "load_env", read)
    monkeypatch.setattr(verifier, "verify_auxiliary_references", lambda _: None)
    monkeypatch.setattr(verifier, "verify_references", lambda _: None)
    verifier.check(examples_only=True)
    assert verifier.ROOT_ENV not in reads


def test_n13_switch_rejects_unknown_without_echo(verifier):
    documents = documents_with_f2_values(verifier, "socket", "legacy")
    documents[verifier.ROOT_ENV][1]["FEED_AUCTION_INDICATION"] = "unsupported"
    with pytest.raises(verifier.ContractError) as exc:
        verifier.verify_inventories(documents)
    assert "FEED_AUCTION_INDICATION" in str(exc.value)
    assert "unsupported" not in str(exc.value)


def test_wts_rejects_numbered_broker_key_without_echoing_value(verifier):
    documents = documents_with_f2_values(verifier, "socket", "legacy")
    keys, values = documents[verifier.ROOT_ENV]
    documents[verifier.ROOT_ENV] = (keys + ("LS_WS_APP_1",), {**values, "LS_WS_APP_1": "obsolete-fixture"})
    with pytest.raises(verifier.ContractError, match="폐기된 추가 키") as exc:
        verifier.verify_inventories(documents)
    assert "LS_WS_APP_1" in str(exc.value)
    assert "obsolete-fixture" not in str(exc.value)


def test_legacy_web_access_keys_are_gone_and_fail_closed_without_value(verifier):
    documents = documents_with_f2_values(verifier, "socket", "legacy")
    example_keys, example_values = documents[verifier.ROOT_EXAMPLE]
    assert not {"WTS_PUBLIC_ORIGIN", "WEB_GATEWAY_PORT"} & set(example_keys)
    assert len(example_keys) == 129
    for legacy in ("WTS_PUBLIC_ORIGIN", "WEB_GATEWAY_PORT"):
        documents = documents_with_f2_values(verifier, "socket", "legacy")
        keys, values = documents[verifier.ROOT_ENV]
        documents[verifier.ROOT_ENV] = ((*keys, legacy), {**values, legacy: "fake-secret-value-zzz"})
        with pytest.raises(verifier.ContractError, match="access.conf") as exc:
            verifier.verify_inventories(documents)
        assert legacy in str(exc.value)
        assert "fake-secret-value-zzz" not in str(exc.value)


def test_live_order_operator_opt_in(verifier):
    documents = documents_with_f2_values(verifier, "socket", "legacy")
    assert documents[verifier.ROOT_EXAMPLE][1]["WTS_LIVE_ORDERS_ENABLED"] == "false"
    documents[verifier.ROOT_ENV][1]["WTS_LIVE_ORDERS_ENABLED"] = "true"
    verifier.verify_inventories(documents)
    compose = verifier.COMPOSE_PATH.read_text()
    assert compose.count("WTS_LIVE_ORDERS_ENABLED: ${WTS_LIVE_ORDERS_ENABLED:-false}") == 2
