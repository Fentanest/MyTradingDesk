from __future__ import annotations

from tradingagents.web.runtime_execution import (
    apply_context_bundle_meta,
    build_context_bundle_messages,
    summarize_context_bundle,
)


def build_graph_execution_execute_kwargs(state, context_bundle):
    messages = state["messages"]
    processed_chunks = state["processed_chunks"]
    checkpoint_ctx = state["checkpoint_ctx"]
    cleared = state["cleared"]

    return {
        "fetch_context_bundle_fn": lambda **_: context_bundle,
        "summarize_context_bundle_fn": summarize_context_bundle,
        "apply_context_bundle_meta_fn": apply_context_bundle_meta,
        "build_context_bundle_messages_fn": build_context_bundle_messages,
        "append_message_fn": lambda candidate, message_type, content: messages.append(
            (message_type, content)
        ),
        "process_chunk_fn": lambda candidate, chunk, tracker: processed_chunks.append(chunk),
        "get_checkpointer_fn": lambda cache_dir, ticker: checkpoint_ctx,
        "checkpoint_step_fn": lambda cache_dir, ticker, analysis_date: 3,
        "clear_checkpoint_fn": lambda cache_dir, ticker, analysis_date: cleared.append(
            (cache_dir, ticker, analysis_date)
        ),
        "thread_id_fn": lambda ticker, analysis_date: f"thread:{ticker}:{analysis_date}",
    }
