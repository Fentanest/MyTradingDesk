"""``cli.main`` must not define its own ``get_ticker``.

Regression: cli/main.py had a duplicate get_ticker with an empty questionary
prompt (rendered as a bare "?") that shadowed the descriptive one in cli/utils.
Keep a single canonical definition.
"""

import unittest

import pytest

from .cli_module_resync_support import resync_cli_modules


@pytest.mark.unit
class CliGetTickerNoShadowTests(unittest.TestCase):
    def test_single_get_ticker_no_shadow(self):
        cli_main, cli_utils = resync_cli_modules()
        self.assertIs(cli_main.get_ticker, cli_utils.get_ticker)


if __name__ == "__main__":
    unittest.main()
