from __future__ import annotations

from unittest.mock import patch

from .api_key_env_prompt_test_support import cli_utils  # noqa: F401


def test_ensure_api_key_updates_existing_env_file(monkeypatch, tmp_path, cli_utils):
    monkeypatch.delenv("OPENROUTER_API_KEY", raising=False)
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path / "state"))
    state_file = tmp_path / "state" / "runtime_env.json"
    state_file.parent.mkdir(parents=True, exist_ok=True)
    state_file.write_text('{"OPENAI_API_KEY": "sk-existing", "OTHER": "value"}\n')

    fake_prompt = type("P", (), {"ask": staticmethod(lambda: "sk-openrouter-new")})()
    with patch.object(cli_utils.questionary, "password", return_value=fake_prompt):
        cli_utils.ensure_api_key("openrouter")

    assert state_file.read_text() == '{"OPENAI_API_KEY": "sk-existing", "OTHER": "value"}\n'
