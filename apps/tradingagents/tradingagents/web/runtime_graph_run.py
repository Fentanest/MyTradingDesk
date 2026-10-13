from __future__ import annotations

import os
from typing import Any, Callable, Dict, Mapping, Tuple

from .runtime_model import RunCancelledError
from tradingagents.source_progress import (
    analysis_started_message,
    collection_result_messages,
    collection_started_message,
)


class ContextBundleUnavailableError(RuntimeError):
    """번들을 못 받았을 때 그래프를 아예 시작하지 않기 위한 예외.

    이 포크의 애널리스트 4종은 live tool 을 하나도 바인딩하지 않는다
    (`GraphSetup.setup_graph()` 이 `uses_tools=True` 를 거부한다). 즉 번들이
    비면 **데이터가 0 이고 회복 경로도 없다**. 그런데도 종전 동작은 경고 한 줄만
    남기고 전체 그래프를 끝까지 돌려서, 실측 런(aadf90a32a74)은 LLM 10회·107k
    토큰을 태우고 모든 절이 "데이터 없음"인 보고서를 만들었다. 기본값을
    중단으로 바꾸고, 굳이 빈 컨텍스트로 돌리고 싶을 때만 env 로 연다.
    """


def allow_empty_context_bundle() -> bool:
    """`TRADINGAGENTS_ALLOW_EMPTY_BUNDLE=1` 일 때만 빈 번들 실행을 허용한다."""
    raw = (os.environ.get("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE") or "").strip().lower()
    return raw in {"1", "true", "yes", "on"}


def configure_graph_market_context(
    run: Any,
    request: Mapping[str, Any],
    config: Mapping[str, Any],
    graph: Any,
    *,
    infer_market_profile_fn: Callable[[str, str], str],
    set_config_fn: Callable[[Dict[str, Any]], None],
) -> str:
    resolved_market_profile = infer_market_profile_fn(
        request["ticker"],
        request.get("market_profile") or config.get("market_profile", "auto"),
    )
    run.market_profile = resolved_market_profile
    graph.market_profile = resolved_market_profile
    graph.ticker = request["ticker"]
    set_config_fn({"market_profile": resolved_market_profile})
    graph._resolve_pending_entries(request["ticker"])
    return resolved_market_profile


def execute_runtime_graph(
    graph: Any,
    run: Any,
    request: Mapping[str, Any],
    config: Mapping[str, Any],
    *,
    resolved_market_profile: str,
    stats_handler: Any,
    wall_time_tracker: Any,
    fetch_context_bundle_fn: Callable[..., Any],
    summarize_context_bundle_fn: Callable[[Any], Dict[str, Any]],
    apply_context_bundle_meta_fn: Callable[[Any, Mapping[str, Any]], None],
    build_context_bundle_messages_fn: Callable[[Any, Mapping[str, Any]], list[tuple[str, str]]],
    append_message_fn: Callable[[Any, str, str], None],
    process_chunk_fn: Callable[[Any, Dict[str, Any], Any], None],
    get_checkpointer_fn: Callable[[str, str], Any],
    checkpoint_step_fn: Callable[[str, str, str], Any],
    clear_checkpoint_fn: Callable[[str, str, str], Any],
    thread_id_fn: Callable[[str, str], str],
) -> Tuple[Dict[str, Any], Any]:
    checkpointer_ctx = None
    final_state: Dict[str, Any] = {}
    fetched_context_bundle = None
    try:
        if config.get("checkpoint_enabled"):
            checkpointer_ctx = get_checkpointer_fn(config["data_cache_dir"], request["ticker"])
            saver = checkpointer_ctx.__enter__()
            graph.graph = graph.workflow.compile(checkpointer=saver)
            step = checkpoint_step_fn(config["data_cache_dir"], request["ticker"], str(request["analysis_date"]))
            if step is not None:
                note = f"체크포인트 {step}단계부터 이어서 실행합니다."
            else:
                note = "체크포인트가 없어 처음부터 시작합니다."
            run.checkpoint_note = note
            append_message_fn(run, "시스템", note)

        message_type, content = collection_started_message()
        append_message_fn(run, message_type, content)
        fetched = fetch_context_bundle_fn(
            ticker=request["ticker"],
            market_profile=resolved_market_profile,
            analysis_date=request["analysis_date"],
        )
        # 에러 사유를 함께 주는 페처(`fetch_context_bundle_with_error`)와, 번들만
        # 주는 종전 페처(테스트 스텁 포함) 둘 다 받는다.
        if isinstance(fetched, tuple):
            fetched_context_bundle, bundle_error = fetched
        else:
            fetched_context_bundle, bundle_error = fetched, None

        context_bundle_meta = summarize_context_bundle_fn(fetched_context_bundle)
        if bundle_error and not fetched_context_bundle:
            context_bundle_meta = {**context_bundle_meta, "warning": bundle_error}
        apply_context_bundle_meta_fn(run, context_bundle_meta)
        for message_type, content in build_context_bundle_messages_fn(
            fetched_context_bundle,
            context_bundle_meta,
        ):
            append_message_fn(run, message_type, content)
        for message_type, content in collection_result_messages(context_bundle_meta):
            append_message_fn(run, message_type, content)

        # 번들이 없으면 여기서 끝낸다 — 아래 그래프는 번들 말고는 데이터 출처가 없다.
        if fetched_context_bundle is None and not allow_empty_context_bundle():
            reason = (
                context_bundle_meta.get("warning")
                or "context-service bundle 을 받지 못했습니다."
            )
            append_message_fn(
                run,
                "오류",
                f"{reason} 데이터 없이 분석해도 의미가 없어 실행을 중단합니다. "
                f"빈 컨텍스트로도 강행하려면 TRADINGAGENTS_ALLOW_EMPTY_BUNDLE=1 을 설정하세요.",
            )
            raise ContextBundleUnavailableError(reason)

        message_type, content = analysis_started_message()
        append_message_fn(run, message_type, content)

        # 리서처 2인·리스크 3인은 state["instrument_context"]를 읽는다(업스트림 #814
        # 오종목 환각 방지). CLI/propagate 경로만 이걸 채우면 같은 종목이라도 web 실행의
        # 프롬프트가 달라지므로 web 에서도 동일하게 1회 해석해 싣는다.
        init_agent_state = graph.propagator.create_initial_state(
            request["ticker"],
            request["analysis_date"],
            asset_type=request["asset_type"],
            market_profile=resolved_market_profile,
            past_context=graph.memory_log.get_past_context(request["ticker"]),
            instrument_context=graph.resolve_instrument_context(
                request["ticker"],
                request["asset_type"],
                market_profile=resolved_market_profile,
            ),
            context_bundle=fetched_context_bundle,
        )
        args = graph.propagator.get_graph_args(callbacks=[stats_handler])
        if config.get("checkpoint_enabled"):
            tid = thread_id_fn(request["ticker"], str(request["analysis_date"]))
            args.setdefault("config", {}).setdefault("configurable", {})["thread_id"] = tid

        trace = []
        for chunk in graph.graph.stream(init_agent_state, **args):
            # 강제 중지는 LangGraph 노드 경계에서만 걸린다. 즉 사용자가 버튼을
            # 누른 시점에 진행 중이던 LLM 호출은 끊지 못하고 끝까지 돌며, 그
            # 호출은 이미 과금됐다. 그러니 도착한 chunk 는 먼저 반영하고 나서
            # 중단한다 — 취소를 먼저 던지면 방금 돈을 낸 노드의 보고서와
            # 토큰 집계가 그대로 버려져, 사용자는 청구된 작업을 화면에서
            # 볼 수도 없게 된다. chunk 반영은 LLM 호출이 없어 추가 비용이 없다.
            process_chunk_fn(run, chunk, wall_time_tracker)
            run.stats = stats_handler.get_stats()
            trace.append(chunk)
            # 체크포인트가 켜져 있으면 여기까지의 진행은 저장돼 재시작 시 이어진다.
            if run.cancel_requested:
                raise RunCancelledError()

        for chunk in trace:
            final_state.update(chunk)

        graph.curr_state = final_state
        graph._log_state(request["analysis_date"], final_state)
        # Restored production runs always own a run_id. Lightweight graph
        # harnesses and older callers may not; the memory format deliberately
        # keeps the linkage additive instead of making graph execution depend
        # on the web runtime model.
        research_run_id = getattr(run, "run_id", None)
        decision_args = dict(
            ticker=request["ticker"],
            trade_date=request["analysis_date"],
            final_trade_decision=final_state["final_trade_decision"],
        )
        if research_run_id:
            decision_args["research_run_id"] = research_run_id
        graph.memory_log.store_decision(**decision_args)
        if config.get("checkpoint_enabled"):
            clear_checkpoint_fn(config["data_cache_dir"], request["ticker"], str(request["analysis_date"]))
    finally:
        if checkpointer_ctx is not None:
            checkpointer_ctx.__exit__(None, None, None)
            graph.graph = graph.workflow.compile()

    return final_state, fetched_context_bundle
