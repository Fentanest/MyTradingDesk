from __future__ import annotations

import os
from unittest.mock import patch

from .api_key_env_prompt_test_support import cli_utils  # noqa: F401


def test_ensure_api_key_user_cancels_returns_none(monkeypatch, tmp_path, cli_utils):
    monkeypatch.delenv("XAI_API_KEY", raising=False)
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path / "state"))

    fake_prompt = type("P", (), {"ask": staticmethod(lambda: None)})()
    with patch.object(cli_utils.questionary, "password", return_value=fake_prompt):
        result = cli_utils.ensure_api_key("xai")

    assert result is None
    assert "XAI_API_KEY" not in os.environ
    state_file = tmp_path / "state" / "runtime_env.json"
    if state_file.exists():
        assert "XAI_API_KEY" not in state_file.read_text()
