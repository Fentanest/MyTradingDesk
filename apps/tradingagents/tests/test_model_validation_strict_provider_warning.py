import unittest

import pytest

from .model_validation_test_support import collect_model_warnings


@pytest.mark.unit
class ModelValidationStrictProviderWarningTests(unittest.TestCase):
    def test_unknown_model_emits_warning_for_strict_provider(self):
        caught = collect_model_warnings("openai", "not-a-real-openai-model")

        self.assertEqual(len(caught), 1)
        self.assertIn("not-a-real-openai-model", str(caught[0].message))
        self.assertIn("openai", str(caught[0].message))
