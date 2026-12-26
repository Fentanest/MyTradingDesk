"""TradingAgents graph orchestration.

P4b resolves deferred price outcomes from the canonical candle store. The
former yfinance history lookup was rejected because outcome reflection must use
the same confirmed bars as the original analysis and every other consumer.
"""

import json
import logging
import os
import re
from contextlib import contextmanager, nullcontext
from dataclasses import dataclass, field
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

# Only the instrument-identity helpers are imported from agent_utils: this fork's
# analysts read the context-service bundle instead of binding live tools, so
# upstream's ToolNode wiring (_create_tool_nodes) is intentionally not carried.
from tradingagents.agents.utils.agent_utils import (
    build_instrument_context,
    resolve_instrument_identity,
)
from tradingagents.agents.utils.memory import TradingMemoryLog
from tradingagents.context_service import fetch_context_bundle
from tradingagents.dataflows.candle_store import load_candle_store_ohlcv
from tradingagents.dataflows.config import run_config, set_config
from tradingagents.dataflows.market_profile import infer_market_profile
from tradingagents.dataflows.utils import safe_ticker_component
from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.llm_clients import (
    build_llm_kwargs,
    create_tier_client,
    tier_provider,
)
from tradingagents.llm_clients.factory import (
    _coerce_max_retries as _coerce_max_retries,
)
from tradingagents.llm_clients.factory import (
    _coerce_max_tokens as _coerce_max_tokens,
)
from tradingagents.reporting import write_report_tree
from tradingagents.web._market_clock import market_today_iso

from .checkpointer import checkpoint_step, clear_checkpoint, get_checkpointer, thread_id
from .conditional_logic import ConditionalLogic
from .propagation import Propagator
from .reflection import Reflector
from .setup import GraphSetup
from .signal_processing import SignalProcessor

logger = logging.getLogger(__name__)


def _validate_trade_date(trade_date) -> str:
    """The run date as a canonical ``YYYY-MM-DD`` string no later than today.

    Upstream (v0.5.0) bounds by the host date; this fork's clock is explicit
    KST (``market_today_iso``), which is never behind the US date, so a valid
    US run date is not rejected.
    """
    value = str(trade_date)
    try:
        canonical = datetime.strptime(value, "%Y-%m-%d").strftime("%Y-%m-%d") == value
    except ValueError:
        canonical = False
    if not canonical:
        raise ValueError(f"trade_date must be a date in YYYY-MM-DD format, got {trade_date!r}")
    if value > market_today_iso("kr"):
        raise ValueError(f"trade_date cannot be in the future: {value}")
    return value


def _by_day(closes, today_date):
    """Final closes keyed by their market's calendar date, unusable closes dropped.

    A missing or non-positive close is no price at all, not a bar to score
    on. A bar dated today (in the market's time zone) is the session still
    trading, whose close is only a live price, so it is not scored yet.
    """
    if closes is None or closes.empty or "Close" not in closes.columns:
        return closes.iloc[0:0] if closes is not None else closes
    closes = closes[closes["Close"] > 0]
    if getattr(closes.index, "tz", None) is not None:
        closes = closes.tz_localize(None)
    if not closes.empty:
        closes = closes[closes.index.date < today_date]
    return closes


@dataclass
class Settlement:
    """What a settlement pass did: the decisions it settled and those it could not."""

    settled: list[tuple[str, str]] = field(default_factory=list)        # (ticker, date)
    failed: list[tuple[str, str, str]] = field(default_factory=list)    # (ticker, date, reason)


class TradingAgentsGraph:
    """Main class that orchestrates the trading agents framework."""

    def __init__(
        self,
        selected_analysts=("market", "social", "news", "fundamentals"),
        debug=False,
        config: dict[str, Any] = None,
        callbacks: list | None = None,
    ):
        """Initialize the trading agents graph and components.

        Args:
            selected_analysts: List of analyst types to include
            debug: Whether to run in debug mode
            config: Configuration dictionary. If None, uses default config
            callbacks: Optional list of callback handlers (e.g., for tracking LLM/tool stats)
        """
        self.debug = debug
        self.config = config or DEFAULT_CONFIG
        self._configured_market_profile = self.config.get("market_profile", "auto")
        self.callbacks = callbacks or []

        # Update the interface's config
        set_config(self.config)

        # Create necessary directories
        os.makedirs(self.config["data_cache_dir"], exist_ok=True)
        os.makedirs(self.config["results_dir"], exist_ok=True)

        # Initialize LLMs with provider-specific thinking configuration. A
        # tier can name its own provider and endpoint (#1440).
        extra = {"callbacks": self.callbacks} if self.callbacks else {}
        self.deep_thinking_llm = create_tier_client(self.config, "deep", **extra).get_llm()
        self.quick_thinking_llm = create_tier_client(self.config, "quick", **extra).get_llm()

        self.memory_log = TradingMemoryLog(self.config)

        # Initialize components
        self.conditional_logic = ConditionalLogic(
            max_debate_rounds=self.config["max_debate_rounds"],
            max_risk_discuss_rounds=self.config["max_risk_discuss_rounds"],
        )
        self.graph_setup = GraphSetup(
            self.quick_thinking_llm,
            self.deep_thinking_llm,
            self.conditional_logic,
        )

        self.propagator = Propagator(
            max_recur_limit=self.config.get("max_recur_limit", 100),
        )
        self.reflector = Reflector(self.quick_thinking_llm)
        self.signal_processor = SignalProcessor(self.quick_thinking_llm)

        # State tracking
        self.curr_state = None
        self.ticker = None
        self.market_profile = infer_market_profile(
            "",
            self._configured_market_profile,
        )
        self.log_states_dict = {}  # date to full state dict

        # Graph-shape-affecting run choices, kept for the checkpoint signature.
        self.selected_analysts = tuple(selected_analysts)

        # Set up the graph: keep the workflow for recompilation with a checkpointer.
        self.workflow = self.graph_setup.setup_graph(selected_analysts)
        self.graph = self.workflow.compile()
        self._checkpointer_ctx = None
        self._resuming = False

    def _get_provider_kwargs(self) -> dict[str, Any]:
        """Get provider-specific kwargs for LLM client creation."""
        return build_llm_kwargs(self.config)

    def _resolve_benchmark(self, ticker: str) -> str | None:
        """Pick the benchmark ticker for alpha calculation against ``ticker``.

        ``config["benchmark_ticker"]`` overrides everything when set; otherwise
        the suffix map matches the ticker's exchange suffix (e.g. ``.T`` for
        Tokyo). US-listed tickers without a dotted suffix fall through to the
        empty-suffix entry (SPY by default). Unrecognised suffixes (including
        US tickers with dots like ``BRK.B``) also fall back to the empty-suffix
        entry, which is the right default because the alpha calculation works
        in USD.
        """
        from tradingagents.dataflows.symbol_utils import normalize_symbol

        explicit = self.config.get("benchmark_ticker")
        if explicit:
            # Same alias mapping as the analyzed ticker; an unmapped alias finds
            # no prices, and the decision would stay pending for good.
            return normalize_symbol(explicit)
        benchmark_map = self.config.get("benchmark_map", {})
        ticker_upper = normalize_symbol(ticker)
        if re.fullmatch(r"\d[0-9A-Z]{5}", ticker_upper):
            # 접미사 없는 국장 코드 — 시장을 모르면 SPY 로 짐작하지 않는다.
            return None
        for suffix, benchmark in benchmark_map.items():
            if suffix and ticker_upper.endswith(suffix.upper()):
                return benchmark
        return benchmark_map.get("", "SPY")

    def _fetch_returns(
        self, ticker: str, trade_date: str, holding_days: int = 5,
        benchmark: str = "SPY",
    ) -> tuple[float | None, float | None, int | None, str | None]:
        """Fetch raw and alpha return for ticker over holding_days after trade_date.

        The position is entered at the first close after ``trade_date``: a run
        dated ``trade_date`` reads news published after that day's close (#1518).
        ``benchmark`` is the index used as the alpha baseline (resolved by the
        caller via ``_resolve_benchmark``). Returns ``(raw_return, alpha_return,
        holding_days, resolution_date)``, or all ``None`` when the full holding
        window has not traded yet (or the symbol is delisted / has no rows).
        A failure to read the prices is raised for the caller to report.
        """
        start = datetime.strptime(trade_date, "%Y-%m-%d")
        market = infer_market_profile(ticker)
        today_date = datetime.strptime(market_today_iso(market), "%Y-%m-%d").date()
        # The entry and holding_days more sessions all close after the decision
        # date and before today, with a day's slack for markets east of UTC.
        if (today_date - start.date()).days < holding_days + 1:
            return None, None, None, None
        today = datetime.combine(today_date, datetime.min.time())
        today_end = today + timedelta(days=1)

        end = start + timedelta(days=round((holding_days + 1) * 7 / 5) + 7)
        # From a week earlier, so the benchmark has a close on or before entry.
        bench_start = (start - timedelta(days=7)).strftime("%Y-%m-%d")

        def closes(until):
            end_str = min(until, today_end).strftime("%Y-%m-%d")
            stock = _by_day(
                load_candle_store_ohlcv(ticker, trade_date, end_str), today_date
            )
            stock = stock[stock.index > start]
            bench = _by_day(
                load_candle_store_ohlcv(benchmark, bench_start, end_str), today_date
            )
            return stock, bench

        def traded(stock, bench):
            return (
                len(stock) > holding_days
                and not bench.empty
                and bench.index[-1] >= stock.index[holding_days]
            )

        stock, bench = closes(end)
        # A window that has passed without trading through spans a closure longer
        # than the week allowed for holidays (a national holiday, a halt): ask
        # through today instead.
        if not traded(stock, bench) and end.date() < today_date:
            stock, bench = closes(today_end)

        # Require the full holding window to have traded. A rerun before it has
        # leaves the entry pending to retry next run, rather than settling on a
        # premature partial return (#1169).
        if len(stock) <= holding_days:
            return None, None, None, None
        entry, exit_ = stock.index[0], stock.index[holding_days]
        # The window is the stock's own sessions; the benchmark is valued at its
        # last close by each end, so both returns span the same dates even when
        # the calendars differ (a coin trades at weekends, an index does not).
        # It must have traded through the exit, or its close there may yet move.
        if bench.empty or bench.index[0] > entry or bench.index[-1] < exit_:
            return None, None, None, None

        raw = float((stock["Close"].iloc[holding_days] - stock["Close"].iloc[0])
                    / stock["Close"].iloc[0])
        bench_entry, bench_exit = bench["Close"].asof(entry), bench["Close"].asof(exit_)
        bench_ret = float((bench_exit - bench_entry) / bench_entry)
        alpha = raw - bench_ret
        # Every close used is known by the exit: the point-in-time cutoff for
        # injecting the lesson (#1251).
        resolution_date = exit_.strftime("%Y-%m-%d")
        return raw, alpha, holding_days, resolution_date

    def _resolve_pending_entries(self, ticker: str, *, wait: bool = True) -> Settlement:
        """Settle pending log entries for ticker at the start of a new run.

        One pass at a time per log (``memory_log.settling()``), so runs sharing
        a log never pay for the same reflection twice. Each outcome is written
        as soon as its reflection is done, so an interrupted pass keeps what it
        finished. Entries whose window has not traded yet are skipped; an entry
        whose prices or reflection could not be had stays pending and is
        reported as failed. Returns what was settled and what failed.
        """
        result = Settlement()
        lock = getattr(self.memory_log, "settling", None)
        scope = lock(wait=wait) if lock is not None else nullcontext(True)
        with scope as held:
            if not held:
                return result
            pending = [e for e in self.memory_log.get_pending_entries() if e["ticker"] == ticker]
            if not pending:
                return result

            benchmark = self._resolve_benchmark(ticker)
            for entry in pending:
                run_id = entry.get("run_id")
                if run_id:
                    outcome = self._fetch_watch_bot_outcome(run_id, ticker)
                    if outcome is not None:
                        raw_return = float(outcome["raw_return_pct"]) / 100.0
                        holding_days = max(
                            0, int((int(outcome.get("holding_seconds") or 0) + 86_399) // 86_400)
                        )
                        evidence = (
                            "Owned watch-bot closing-fill evidence: "
                            f"realized P&L {int(outcome['realized_pnl']):+d} {outcome['currency']}, "
                            f"return {raw_return:+.1%}, source {outcome['source']}, "
                            f"fill {outcome.get('fill_order_id') or 'client-intent'}. "
                            "Benchmark alpha is n/a because an execution fill does not prove a benchmark counterfactual."
                        )
                        if self.memory_log.update_with_realized_execution(
                            research_run_id=run_id,
                            ticker=ticker,
                            raw_return=raw_return,
                            holding_days=holding_days,
                            evidence=evidence,
                        ):
                            result.settled.append((ticker, entry["date"]))
                            continue
                if benchmark is None:
                    # 시장 미확인 — 알파 계산만 보류(체결 결과 기록은 위에서 이미 처리).
                    logger.warning("Benchmark market not confirmed for %s; alpha pending", ticker)
                    continue
                try:
                    raw, alpha, days, resolution_date = self._fetch_returns(
                        ticker, entry["date"], self.config.get("holding_period_days", 5),
                        benchmark=benchmark,
                    )
                except Exception as exc:
                    logger.warning("Prices for settling %s on %s were unavailable: %s",
                                   ticker, entry["date"], exc)
                    result.failed.append((ticker, entry["date"], f"prices unavailable: {exc}"))
                    continue
                if raw is None:
                    continue  # price not available yet — try again next run
                try:
                    reflection = self.reflector.reflect_on_final_decision(
                        final_decision=entry.get("decision", ""),
                        raw_return=raw,
                        alpha_return=alpha,
                        benchmark_name=benchmark,
                        holding_days=days,
                    )
                except Exception as exc:
                    # Reflection calls a provider: a transient failure leaves the entry
                    # pending for the next pass rather than stopping the analysis.
                    logger.warning("Reflection failed for %s on %s: %s", ticker, entry["date"], exc)
                    result.failed.append((ticker, entry["date"], f"reflection failed: {exc}"))
                    continue
                if self.memory_log.update_with_outcome(
                    ticker, entry["date"], raw, alpha, days, reflection,
                    resolution_date=resolution_date,
                ):
                    result.settled.append((ticker, entry["date"]))
        return result

    @staticmethod
    def _fetch_watch_bot_outcome(run_id: str, ticker: str) -> dict | None:
        """Read an evidence-backed outcome without mutating the execution ledger."""
        import os

        import requests

        base = (os.environ.get("OPEN_TRADING_API_BASE_URL") or "").rstrip("/")
        if not base:
            return None
        if not base.endswith("/api"):
            base += "/api"
        try:
            response = requests.get(
                f"{base}/auto-trading/research-outcomes/{run_id}", timeout=5
            )
            response.raise_for_status()
            rows = response.json().get("data") or []
        except (requests.RequestException, ValueError, AttributeError):
            return None
        matches = [
            row
            for row in rows
            if str(row.get("ticker") or "").upper() == ticker.upper()
            and isinstance(row.get("raw_return_pct"), (int, float))
        ]
        return matches[-1] if matches else None

    def resolve_instrument_context(
        self,
        ticker: str,
        asset_type: str = "stock",
        market_profile: str | None = None,
        curr_date: str | None = None,
    ) -> str:
        """Resolve ticker identity once and return the full instrument context.

        Deterministic yfinance lookup (cached, fail-open) injected into a
        context string so every agent anchors to the real company instead of
        hallucinating one from the price chart (#814). Both the propagate()
        path and the CLI call this so the resolved identity reaches the whole
        graph regardless of entry point. ``market_profile`` carries this fork's
        KR/US track hint; when omitted it is inferred from the ticker suffix
        inside ``build_instrument_context``.
        """
        identity = resolve_instrument_identity(ticker)
        return build_instrument_context(
            ticker,
            asset_type,
            identity,
            curr_date,
            market_profile=market_profile,
        )

    @staticmethod
    def _memory_as_of(trade_date) -> str | None:
        """Gate historical lessons using an explicit KST calendar cutoff."""
        today_kst = market_today_iso("kr")
        value = str(trade_date)
        return value if value < today_kst else None

    def _run_signature(self, asset_type: str, portfolio=None) -> str:
        """Graph-shape inputs that must invalidate a checkpoint if changed.

        Keyed into the checkpoint thread ID so a resume under a different analyst
        selection, debate/risk depth, or asset mode starts fresh instead of
        silently continuing the previous graph (#1089).

        ``market_profile`` belongs here too: this fork routes KR and US runs
        through different prompts, tool bundles and report expectations, so the
        same ticker+date under a flipped track is a different graph. Without it,
        resuming after switching tracks silently inherited the other track's
        partial reports. ``getattr`` because the attribute is only assigned once
        ``__init__``/``propagate`` has inferred the track, and callers (and the
        checkpoint tests) may hold an instance built before that point.
        """
        return "|".join([
            "analysts=" + ",".join(self.selected_analysts),
            f"debate={self.config['max_debate_rounds']}",
            f"risk={self.config['max_risk_discuss_rounds']}",
            f"asset={asset_type}",
            f"profile={getattr(self, 'market_profile', '') or ''}",
            # None, an empty book and a changed book are three different runs.
            f"portfolio={portfolio.fingerprint() if portfolio is not None else 'none'}",
        ])

    def propagate(
        self,
        company_name,
        trade_date,
        asset_type: str = "stock",
        market_profile: str | None = None,
        portfolio=None,
    ):
        """Run the trading agents graph for a company on a specific date.

        ``asset_type`` selects between the stock pipeline (default) and the
        crypto pipeline (``"crypto"``) shipped in #567 — the CLI auto-detects
        from the ticker; programmatic callers pass it explicitly.
        ``market_profile`` selects the market-specific analysis track
        (currently ``"us"`` or ``"kr"``); when omitted, the code infers it
        from the ticker suffix and active config. When
        ``checkpoint_enabled`` is set in config, the graph is recompiled with
        a per-ticker SqliteSaver so a crashed run can resume from the last
        successful node on a subsequent invocation with the same ticker+date.
        """
        trade_date = _validate_trade_date(trade_date)
        self.ticker = company_name
        resolved_market_profile = infer_market_profile(
            company_name,
            market_profile or self._configured_market_profile,
        )
        self.market_profile = resolved_market_profile
        set_config({"market_profile": resolved_market_profile})

        # Pending memory-log entries are settled in create_run_state (v0.5.0).
        with run_config({**self.config, "market_profile": resolved_market_profile}), \
                self.checkpoint_scope(company_name, trade_date, asset_type, portfolio) as checkpoint_thread_id:
            return self._run_graph(
                company_name,
                trade_date,
                asset_type=asset_type,
                market_profile=resolved_market_profile,
                checkpoint_thread_id=checkpoint_thread_id,
                portfolio=portfolio,
            )

    def begin_checkpoint(self, company_name, trade_date, asset_type: str = "stock", portfolio=None) -> str | None:
        """Compile with the per-run saver and return the resume thread id."""
        self._resuming = False
        if not self.config.get("checkpoint_enabled"):
            return None
        signature = self._run_signature(asset_type, portfolio)
        self._checkpointer_ctx = get_checkpointer(
            self.config["data_cache_dir"], company_name
        )
        saver = self._checkpointer_ctx.__enter__()
        self.graph = self.workflow.compile(checkpointer=saver)
        step = checkpoint_step(
            self.config["data_cache_dir"], company_name, str(trade_date), signature
        )
        self._resuming = step is not None
        if step is not None:
            logger.info("Resuming from step %d for %s on %s", step, company_name, trade_date)
        else:
            logger.info("Starting fresh for %s on %s", company_name, trade_date)
        return thread_id(company_name, str(trade_date), signature)

    def checkpoint_input(self, init_state):
        """Use ``None`` when resuming so message reducers do not duplicate state."""
        return None if self._resuming else init_state

    def end_checkpoint(self):
        """Close the saver and restore the uncheckpointed graph."""
        if self._checkpointer_ctx is not None:
            self._checkpointer_ctx.__exit__(None, None, None)
            self._checkpointer_ctx = None
            self.graph = self.workflow.compile()
        self._resuming = False

    @contextmanager
    def checkpoint_scope(self, company_name, trade_date, asset_type: str = "stock", portfolio=None):
        """Context-manager form of begin/end_checkpoint for the propagate path."""
        try:
            yield self.begin_checkpoint(company_name, trade_date, asset_type, portfolio)
        finally:
            self.end_checkpoint()

    def clear_checkpoint_on_success(self, company_name, trade_date, asset_type: str = "stock", portfolio=None):
        """Drop a completed run's checkpoint so a later run starts fresh (#1249)."""
        if self.config.get("checkpoint_enabled"):
            clear_checkpoint(
                self.config["data_cache_dir"], company_name, str(trade_date),
                self._run_signature(asset_type, portfolio),
            )

    def run_settings(self) -> dict:
        """What produces this graph's runs, for the saved report and state log.

        An allowlist: endpoints (a backend_url can carry credentials), keys and
        local paths are never recorded.
        """
        import tradingagents

        cfg = self.config
        return {
            "version": getattr(tradingagents, "__version__", "0.7.1+kr"),
            "llm_provider": cfg.get("llm_provider"),
            "deep_think_provider": tier_provider(cfg, "deep") if cfg.get("llm_provider") else None,
            "deep_think_llm": cfg.get("deep_think_llm"),
            "quick_think_provider": tier_provider(cfg, "quick") if cfg.get("llm_provider") else None,
            "quick_think_llm": cfg.get("quick_think_llm"),
            "analysts": list(self.selected_analysts),
            "max_debate_rounds": cfg.get("max_debate_rounds"),
            "max_risk_discuss_rounds": cfg.get("max_risk_discuss_rounds"),
            "output_language": cfg.get("output_language"),
            "data_vendors": dict(cfg.get("data_vendors") or {}),
            "tool_vendors": dict(cfg.get("tool_vendors") or {}),
        }

    def save_reports(self, final_state, ticker, save_path=None) -> Path:
        """Write the markdown report tree for a completed run, like the CLI does.

        Programmatic callers get the same on-disk reports the CLI produces. Pass
        an explicit ``save_path`` or let it default under ``results_dir``.
        """
        if save_path is None:
            stamp = datetime.now().strftime("%Y%m%d_%H%M%S")
            save_path = (
                Path(self.config["results_dir"])
                / "reports"
                / f"{safe_ticker_component(ticker)}_{stamp}"
            )
        settings = self.run_settings() if self is not None and hasattr(self, "run_settings") else None
        return write_report_tree(final_state, ticker, save_path, settings=settings)

    def create_run_state(
        self,
        company_name,
        trade_date,
        asset_type: str = "stock",
        portfolio=None,
        market_profile: str = "us",
        context_bundle: dict | None = None,
    ):
        """Build a run's initial state; propagate() and the CLI both start here.

        Settles this ticker's pending decisions first, then injects the lessons
        known by the trade date for the Portfolio Manager (#1251), the resolved
        instrument identity for every agent (#814), this fork's KR/US track and
        its context-service bundle. An entry point that assembled the state
        itself would skip the decision log. A caller that already fetched the
        bundle (the CLI, to refuse an empty one) passes it in.
        """
        trade_date = _validate_trade_date(trade_date)
        self._resolve_pending_entries(company_name)
        if context_bundle is None:
            context_bundle = fetch_context_bundle(
                ticker=company_name,
                market_profile=market_profile,
                analysis_date=str(trade_date),
            )
        return self.propagator.create_initial_state(
            company_name,
            trade_date,
            asset_type=asset_type,
            market_profile=market_profile,
            past_context=self.memory_log.get_past_context(
                company_name, as_of=self._memory_as_of(trade_date)
            ),
            instrument_context=self.resolve_instrument_context(
                company_name, asset_type, market_profile=market_profile, curr_date=trade_date
            ),
            context_bundle=context_bundle,
            portfolio_context=portfolio.render(company_name) if portfolio is not None else "",
        )

    def settle_pending(self, company_name, *, wait: bool = True) -> Settlement:
        """Settle this ticker's decisions whose holding window has now traded.

        A run settles its ticker's earlier decisions as it starts, so the most
        recent one stays pending until a later run. A caller that is done
        analyzing a ticker (a backtest sweep, a scheduled job) calls this to
        settle it now. Returns what was settled and what failed.
        """
        with run_config(self.config):
            return self._resolve_pending_entries(company_name, wait=wait)

    def settle_all_pending(self, *, wait: bool = True) -> Settlement:
        """Settle every ticker's decisions whose holding window has now traded (#1445).

        For a scheduler whose tickers rotate: a ticker it stops analysing would
        otherwise keep its decisions pending, and their lessons out of later runs.
        With ``wait=False`` a pass already running on the same log is not waited for.
        """
        result = Settlement()
        with run_config(self.config):
            for ticker in dict.fromkeys(
                e["ticker"] for e in self.memory_log.get_pending_entries()
            ):
                done = self._resolve_pending_entries(ticker, wait=wait)
                if done:
                    result.settled.extend(done.settled)
                    result.failed.extend(done.failed)
        return result

    def record_decision(self, company_name, trade_date, final_state):
        """Log a finished run's decision for reflection on the next same-ticker run."""
        decision = final_state.get("final_trade_decision")
        if not decision:
            logger.warning("No final decision for %s on %s; nothing logged", company_name, trade_date)
            return
        self.memory_log.store_decision(
            ticker=company_name, trade_date=trade_date, final_trade_decision=decision
        )

    def _run_graph(
        self,
        company_name,
        trade_date,
        asset_type: str = "stock",
        market_profile: str = "us",
        checkpoint_thread_id: str | None = None,
        portfolio=None,
    ):
        """Execute the graph and write the resulting state to disk and memory log."""
        init_agent_state = self.create_run_state(
            company_name, trade_date, asset_type, portfolio, market_profile=market_profile
        )
        args = self.propagator.get_graph_args()

        # Inject thread_id so same ticker+date+graph-shape resumes; a different
        # date or graph shape starts fresh (#1089).
        if checkpoint_thread_id is not None:
            args.setdefault("config", {}).setdefault("configurable", {})[
                "thread_id"
            ] = checkpoint_thread_id

        graph_input = self.checkpoint_input(init_agent_state)

        if self.debug:
            trace = []
            last_printed = None
            for chunk in self.graph.stream(graph_input, **args):
                if chunk["messages"]:
                    msg = chunk["messages"][-1]
                    # Nodes after the trader don't append to messages, so the
                    # same trailing message repeats across chunks. Print it only
                    # when it changes (#1027); the trace/state merge is unchanged.
                    signature = (type(msg).__name__, getattr(msg, "content", None))
                    if signature != last_printed:
                        msg.pretty_print()
                        last_printed = signature
                    trace.append(chunk)
            # Streamed chunks are per-node deltas. Merge them so the returned
            # state matches what graph.invoke() yields in the non-debug path.
            final_state = {}
            for chunk in trace:
                final_state.update(chunk)
        else:
            final_state = self.graph.invoke(graph_input, **args)

        # Store current state for reflection.
        self.curr_state = final_state

        # Log state to disk.
        self._log_state(trade_date, final_state)

        self.record_decision(company_name, trade_date, final_state)

        # Clear checkpoint on successful completion to avoid stale state.
        self.clear_checkpoint_on_success(company_name, trade_date, asset_type, portfolio)

        return final_state, self.process_signal(final_state["final_trade_decision"])

    def _log_state(self, trade_date, final_state):
        """Log the final state to a JSON file."""
        self.log_states_dict[str(trade_date)] = {
            "company_of_interest": final_state["company_of_interest"],
            "market_profile": final_state.get("market_profile", getattr(self, "market_profile", None)),
            "trade_date": final_state["trade_date"],
            "market_report": final_state["market_report"],
            "sentiment_report": final_state["sentiment_report"],
            "news_report": final_state["news_report"],
            "fundamentals_report": final_state["fundamentals_report"],
            "investment_debate_state": {
                "bull_history": final_state["investment_debate_state"]["bull_history"],
                "bear_history": final_state["investment_debate_state"]["bear_history"],
                "history": final_state["investment_debate_state"]["history"],
                "bull_round_count": final_state["investment_debate_state"].get("bull_round_count", 0),
                "bear_round_count": final_state["investment_debate_state"].get("bear_round_count", 0),
                "current_response": final_state["investment_debate_state"][
                    "current_response"
                ],
                "judge_decision": final_state["investment_debate_state"][
                    "judge_decision"
                ],
            },
            "trader_investment_decision": final_state["trader_investment_plan"],
            "risk_debate_state": {
                "aggressive_history": final_state["risk_debate_state"]["aggressive_history"],
                "conservative_history": final_state["risk_debate_state"]["conservative_history"],
                "neutral_history": final_state["risk_debate_state"]["neutral_history"],
                "history": final_state["risk_debate_state"]["history"],
                "judge_decision": final_state["risk_debate_state"]["judge_decision"],
            },
            "investment_plan": final_state["investment_plan"],
            "final_trade_decision": final_state["final_trade_decision"],
        }

        # Save to file. Reject ticker values that would escape the
        # results directory when joined as a path component.
        safe_ticker = safe_ticker_component(self.ticker)
        directory = Path(self.config["results_dir"]) / safe_ticker / "TradingAgentsStrategy_logs"
        directory.mkdir(parents=True, exist_ok=True)

        log_path = directory / f"full_states_log_{trade_date}.json"
        with open(log_path, "w", encoding="utf-8") as f:
            # Reports can be in any language and this file is read by a person.
            json.dump(self.log_states_dict[str(trade_date)], f, indent=4, ensure_ascii=False)

    def process_signal(self, full_signal):
        """Process a signal to extract the core decision."""
        return self.signal_processor.process_signal(full_signal)
