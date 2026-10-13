import unittest

import pytest

from .model_validation_test_support import collect_model_warnings


@pytest.mark.unit
class ModelValidationCustomPassthroughTests(unittest.TestCase):
    def test_openrouter_and_ollama_accept_custom_models_without_warning(self):
        for provider in ("openrouter", "ollama"):
            with self.subTest(provider=provider):
                caught = collect_model_warnings(provider, "custom-model-name")
                self.assertEqual(caught, [])
