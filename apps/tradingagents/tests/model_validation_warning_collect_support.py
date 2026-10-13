import warnings

from .model_validation_dummy_client_support import DummyLLMClient


def collect_model_warnings(provider: str, model: str):
    client = DummyLLMClient(provider, model)
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        client.get_llm()
    return caught
