import os

from tradingagents.runtime_state import runtime_env_state_path, tradingagents_state_dir


def test_runtime_state_uses_configured_state_dir(tmp_path, monkeypatch):
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path / "state"))

    assert tradingagents_state_dir() == tmp_path / "state"
    assert runtime_env_state_path() == tmp_path / "state" / "runtime_env.json"


def test_autouse_fixture_pins_state_dir_outside_the_source_tree(tmp_path):
    """conftest ``_isolate_tradingagents_state_dir`` must be in effect for every test.

    Without it the repo-root ``.env`` (loaded by ``tradingagents/__init__``)
    points ``TRADINGAGENTS_STATE_DIR`` at the relative ``./data/tradingagents/state``
    and credential observations land in ``apps/tradingagents/data``.
    """
    configured = os.environ.get("TRADINGAGENTS_STATE_DIR")
    assert configured == str(tmp_path / "tradingagents-state")
    assert tradingagents_state_dir() == tmp_path / "tradingagents-state"
    assert tradingagents_state_dir().is_absolute()
    repo_app_dir = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    assert not str(tradingagents_state_dir()).startswith(repo_app_dir)
