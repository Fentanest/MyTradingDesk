"""Shared helpers for CLI Ollama env-display regression slices."""

from __future__ import annotations

import importlib


def reload_cli_utils_module():
    import cli.utils as cli_utils

    return importlib.reload(cli_utils)
