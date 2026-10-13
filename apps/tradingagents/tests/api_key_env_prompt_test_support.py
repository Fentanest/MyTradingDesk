from __future__ import annotations

import importlib

import pytest


@pytest.fixture
def cli_utils(monkeypatch):
    """Import cli.utils with a fresh environment so module-level state is consistent."""
    import cli.utils as cli_utils_module

    return importlib.reload(cli_utils_module)
