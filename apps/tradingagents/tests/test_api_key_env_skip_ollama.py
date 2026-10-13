from __future__ import annotations

from unittest.mock import patch

from .api_key_env_prompt_test_support import cli_utils  # noqa: F401


def test_ensure_api_key_no_op_for_ollama(monkeypatch, cli_utils):
    monkeypatch.delenv("OPENAI_API_KEY", raising=False)
    with patch.object(cli_utils, "questionary") as mock_q:
        result = cli_utils.ensure_api_key("ollama")
    assert result is None
    mock_q.password.assert_not_called()
