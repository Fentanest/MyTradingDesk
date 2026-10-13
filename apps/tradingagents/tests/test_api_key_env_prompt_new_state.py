from __future__ import annotations

import os
from unittest.mock import patch

from .api_key_env_prompt_test_support import cli_utils  # noqa: F401


def test_ensure_api_key_prompts_and_writes_to_env(monkeypatch, tmp_path, cli_utils):
    monkeypatch.delenv("DEEPSEEK_API_KEY", raising=False)
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path / "state"))

    fake_prompt = type("P", (), {"ask": staticmethod(lambda: "sk-deepseek-test")})()
    with patch.object(cli_utils.questionary, "password", return_value=fake_prompt):
        result = cli_utils.ensure_api_key("deepseek")

    assert result == "sk-deepseek-test"
    assert os.environ["DEEPSEEK_API_KEY"] == "sk-deepseek-test"
    state_file = tmp_path / "state" / "runtime_env.json"
    assert not state_file.exists()
