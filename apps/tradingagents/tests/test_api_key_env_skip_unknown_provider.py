from __future__ import annotations

from unittest.mock import patch

from .api_key_env_prompt_test_support import cli_utils  # noqa: F401


def test_ensure_api_key_unknown_provider_no_prompt(monkeypatch, cli_utils):
    with patch.object(cli_utils, "questionary") as mock_q:
        result = cli_utils.ensure_api_key("totally-fake-provider")
    assert result is None
    mock_q.password.assert_not_called()
