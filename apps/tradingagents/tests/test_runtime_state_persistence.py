import pytest

from tradingagents.runtime_state import (
    apply_persisted_runtime_env,
    load_runtime_env_store,
    persist_runtime_env_value,
    persist_runtime_env_values,
    RuntimeCredentialPersistenceDisabled,
    runtime_env_state_path,
)


def test_runtime_state_never_reads_writes_or_recreates_plaintext(tmp_path, monkeypatch):
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path / "state"))
    monkeypatch.delenv("OPENAI_API_KEY", raising=False)
    monkeypatch.delenv("GOOGLE_API_KEY", raising=False)

    state_path = runtime_env_state_path()
    state_path.parent.mkdir(parents=True)
    state_path.write_text('{"OPENAI_API_KEY":"legacy-secret"}\n', encoding="utf-8")

    assert load_runtime_env_store() == {}
    assert apply_persisted_runtime_env() == {}
    assert "OPENAI_API_KEY" not in __import__("os").environ
    with pytest.raises(RuntimeCredentialPersistenceDisabled):
        persist_runtime_env_value("OPENAI_API_KEY", "sk-test")
    with pytest.raises(RuntimeCredentialPersistenceDisabled):
        persist_runtime_env_values({"GOOGLE_API_KEY": "google-test"})
    assert state_path.read_text(encoding="utf-8") == '{"OPENAI_API_KEY":"legacy-secret"}\n'
