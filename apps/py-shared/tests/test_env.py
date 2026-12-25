from __future__ import annotations

import pytest

from mtd_shared.env import env_bool, env_float, env_int, env_str, parse_bool


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("1", True),
        ("true", True),
        (" YES ", True),
        ("on", True),
        ("0", False),
        ("false", False),
        ("no", False),
        ("off", False),
    ],
)
def test_parse_bool(raw: str, expected: bool) -> None:
    assert parse_bool(raw) is expected


def test_parse_bool_rejects_unknown() -> None:
    with pytest.raises(ValueError):
        parse_bool("maybe")


def test_env_bool_defaults_and_unknown() -> None:
    assert env_bool("FLAG", True, env={}) is True
    assert env_bool("FLAG", False, env={"FLAG": "1"}) is True
    assert env_bool("FLAG", True, env={"FLAG": "0"}) is False
    assert env_bool("FLAG", True, env={"FLAG": "maybe"}) is False
    assert (
        env_bool("FLAG", True, env={"FLAG": "maybe"}, unknown=True) is True
    )


def test_env_int_float_str(monkeypatch) -> None:
    assert env_int("PORT", 8003, env={}) == 8003
    assert env_int("PORT", 8003, env={"PORT": " 9000 "}) == 9000
    assert env_float("TTL", 1.5, env={"TTL": "2.25"}) == 2.25
    assert env_str("NAME", "fallback", env={}) == "fallback"
    assert env_str("NAME", "fallback", env={"NAME": ""}) == ""
    monkeypatch.setenv("MTD_TEST_INT", "42")
    assert env_int("MTD_TEST_INT", 0) == 42
    with pytest.raises(ValueError):
        env_int("MTD_TEST_INT", 0, env={"MTD_TEST_INT": "bad"})
