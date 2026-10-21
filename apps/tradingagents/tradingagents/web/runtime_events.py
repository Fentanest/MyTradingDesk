from __future__ import annotations

import json
from typing import Any, Callable

from tradingagents.message_utils import classify_message_type

from ._runtime_clock import iso_timestamp, utc_now


def append_message_event(
    run: Any,
    message_type: str,
    content: str,
    *,
    persist_run_snapshot: Callable[[Any], None],
) -> None:
    if not content or not content.strip():
        return
    event = {
        "timestamp": iso_timestamp(utc_now()),
        "type": message_type,
        "content": content,
    }
    with run.lock:
        run.messages.append(event)
    if run.message_log_file:
        with open(run.message_log_file, "a", encoding="utf-8") as handle:
            handle.write(f"{event['timestamp']} [{message_type}] {content.replace(chr(10), ' ')}\n")
    persist_run_snapshot(run)


def append_tool_call_event(
    run: Any,
    tool_name: str,
    args: Any,
    *,
    persist_run_snapshot: Callable[[Any], None],
) -> None:
    if isinstance(args, str):
        payload = args
    else:
        try:
            payload = json.dumps(args, ensure_ascii=False, sort_keys=True)
        except TypeError:
            payload = str(args)
    event = {
        "timestamp": iso_timestamp(utc_now()),
        "name": tool_name,
        "args": payload,
    }
    with run.lock:
        run.tool_calls.append(event)
    if run.message_log_file:
        with open(run.message_log_file, "a", encoding="utf-8") as handle:
            handle.write(f"{event['timestamp']} [Tool Call] {tool_name}({payload})\n")
    persist_run_snapshot(run)


def process_chunk_events(
    run: Any,
    messages: list[Any],
    *,
    append_message: Callable[[Any, str, str], None],
    append_tool_call: Callable[[Any, str, Any], None],
) -> None:
    for message in messages:
        msg_id = getattr(message, "id", None)
        if msg_id is not None and msg_id in run.processed_message_ids:
            continue
        if msg_id is not None:
            run.processed_message_ids.add(msg_id)

        msg_type, content = classify_message_type(message)
        if content and content.strip():
            append_message(run, msg_type, content)

        if hasattr(message, "tool_calls") and message.tool_calls:
            for tool_call in message.tool_calls:
                if isinstance(tool_call, dict):
                    append_tool_call(run, tool_call["name"], tool_call["args"])
                else:
                    append_tool_call(run, tool_call.name, tool_call.args)
