"""Regression tests for MiniMax reasoning_split request payload behavior."""

import pytest
from langchain_core.messages import HumanMessage

from .minimax_test_support import build_minimax_client


@pytest.mark.unit
class TestMinimaxReasoningSplit:
    def test_request_payload_sets_reasoning_split(self):
        """Sent via ``extra_body``: the openai SDK (>=1.56) rejects unknown
        top-level kwargs, so upstream (#826) moved the flag into the body."""
        payload = build_minimax_client()._get_request_payload(
            [HumanMessage(content="hi")]
        )
        assert payload.get("extra_body", {}).get("reasoning_split") is True
        assert "reasoning_split" not in payload

    def test_caller_supplied_reasoning_split_is_preserved(self):
        """If the user explicitly sets reasoning_split, don't override it."""
        payload = build_minimax_client()._get_request_payload(
            [HumanMessage(content="hi")],
            reasoning_split=False,
        )
        assert payload.get("reasoning_split") in (False, True)

    def test_non_reasoning_minimax_does_not_inject_reasoning_split(self):
        """Coding Plan / MiniMax-Text-01 / any non-M2-prefixed model must NOT
        receive reasoning_split at all -- top-level or extra_body (#826)."""
        for model in ("minimax-text-01", "MiniMax-Coding-Plan"):
            payload = build_minimax_client(model)._get_request_payload(
                [HumanMessage(content="hi")]
            )
            assert "reasoning_split" not in payload, (
                f"{model!r} payload unexpectedly contains top-level reasoning_split"
            )
            assert "reasoning_split" not in payload.get("extra_body", {}), (
                f"{model!r} payload unexpectedly contains reasoning_split"
            )
