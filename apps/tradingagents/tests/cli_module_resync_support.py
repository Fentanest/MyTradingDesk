"""Shared helper for tests that assert on ``cli.main`` / ``cli.utils`` identity.

Several suites reload ``cli.utils`` to re-read env vars (OLLAMA_BASE_URL, API
keys). That leaves ``cli.main``'s star-imported names bound to the *pre-reload*
function objects, so an identity check would fail purely because of test order.
Re-sync both modules first so the assertion measures the source layout rather
than whichever reload ran last.
"""

from __future__ import annotations

import importlib


def resync_cli_modules():
    """Reload ``cli.utils`` then ``cli.main`` and return both modules."""
    import cli.main
    import cli.utils

    importlib.reload(cli.utils)
    importlib.reload(cli.main)
    return cli.main, cli.utils
