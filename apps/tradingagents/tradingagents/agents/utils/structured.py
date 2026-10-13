"""Shared helpers for invoking an agent with structured output and a graceful fallback.

The Portfolio Manager, Trader, and Research Manager all follow the same
canonical pattern:

1. At agent creation, wrap the LLM with ``with_structured_output(Schema)``
   so the model returns a typed Pydantic instance. If the provider does
   not support structured output (rare; mostly older Ollama models), the
   wrap is skipped and the agent uses free-text generation instead.
2. At invocation, run the structured call and render the result back to
   markdown. If the structured call itself fails for any reason
   (malformed JSON from a weak model, transient provider issue), fall
   back to a plain ``llm.invoke`` so the pipeline never blocks.

Centralising the pattern here keeps the agent factories small and ensures
all three agents log the same warnings when fallback fires.

The fallback is not format-neutral: on the structured path the schema plus
``render_*`` guarantee the ``**Label**: value`` markdown that
``tradingagents.report_manifest`` parses back into the entry/exit contract,
and on the fallback path nothing does.  A model told only "make the rating
explicit" answers with Korean headings such as ``## 1. 최종 등급``, every label
lookup misses, and the whole structured trade plan comes out ``null``.  So the
fallback re-states the label contract in the prompt, taken from the render
helper's ``fallback_format_contract`` attribute (see
``tradingagents.agents.schemas``) unless the caller passes one explicitly.
"""

from __future__ import annotations

import logging
from collections.abc import Callable
from typing import Any, TypeVar

from pydantic import BaseModel

logger = logging.getLogger(__name__)

T = TypeVar("T", bound=BaseModel)

# Schema-only structured output binds exactly one tool (the schema itself), so a
# model that reaches for a search tool emits an unknown tool call and the whole
# structured attempt is discarded for a free-text retry. Agents on this path
# state the constraint explicitly rather than relying on the binding alone
# (#1130).
NO_EXTERNAL_TOOLS = (
    "Use only the evidence provided in this prompt. Do not call external tools "
    "or search the web; if something is missing, say so explicitly."
)


def bind_structured(llm: Any, schema: type[T], agent_name: str) -> Any | None:
    """Return ``llm.with_structured_output(schema)`` or ``None`` if unsupported.

    Logs a warning when the binding fails so the user understands the agent
    will use free-text generation for every call instead of one-shot fallback.
    """
    try:
        return llm.with_structured_output(schema)
    except (NotImplementedError, AttributeError) as exc:
        logger.warning(
            "%s: provider does not support with_structured_output (%s); "
            "falling back to free-text generation",
            agent_name, exc,
        )
        return None


def _append_contract(prompt: Any, contract: str) -> Any:
    """Append the markdown label contract to whatever prompt shape the caller passed.

    Handles the three shapes in use: a plain string (Research Manager,
    Portfolio Manager), a list of ``{"role", "content"}`` dicts (Trader), and a
    list of LangChain message objects (Sentiment Analyst). Anything else is
    returned untouched rather than guessed at.
    """
    if isinstance(prompt, str):
        return prompt + contract
    if isinstance(prompt, list) and prompt:
        tail = prompt[-1]
        if isinstance(tail, dict) and "content" in tail:
            return [*prompt[:-1], {**tail, "content": tail["content"] + contract}]
        content = getattr(tail, "content", None)
        if isinstance(content, str) and hasattr(tail, "model_copy"):
            return [*prompt[:-1], tail.model_copy(update={"content": content + contract})]
    return prompt


def invoke_structured_or_freetext(
    structured_llm: Any | None,
    plain_llm: Any,
    prompt: Any,
    render: Callable[[T], str],
    agent_name: str,
    fallback_format_contract: str | None = None,
) -> str:
    """Run the structured call and render to markdown; fall back to free-text on any failure.

    ``prompt`` is whatever the underlying LLM accepts (a string for chat
    invocations, a list of message dicts for chat models that take that
    shape). The structured path receives it verbatim.

    The free-text path additionally gets ``fallback_format_contract`` appended
    (defaulting to ``render.fallback_format_contract``) so the markdown labels
    the schema would have guaranteed are still requested explicitly. Pass an
    empty string to opt out.
    """
    if structured_llm is not None:
        try:
            result = structured_llm.invoke(prompt)
            if result is None:
                # A thinking model can answer in plain text instead of calling
                # the tool, leaving the parser with nothing to return. Treat it
                # as a structured miss and fall back, with a clear reason.
                raise ValueError("structured output returned no parsed result")
            return render(result)
        except Exception as exc:
            logger.warning(
                "%s: structured-output invocation failed (%s); retrying once as free text",
                agent_name, exc,
            )

    # The schema no longer constrains the output here, so restate the markdown
    # label contract report_manifest reads. Without it the labels vanish and
    # every structured field silently becomes null.
    contract = fallback_format_contract
    if contract is None:
        contract = getattr(render, "fallback_format_contract", None)
    if contract:
        prompt = _append_contract(prompt, contract)

    response = plain_llm.invoke(prompt)
    return response.content
