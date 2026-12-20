import functools
import logging
import re
from collections.abc import Mapping, Sequence
from typing import Any

import yfinance as yf
from langchain_core.messages import HumanMessage, RemoveMessage
from tradingagents.dataflows.market_profile import (
    infer_market_profile,
    normalize_market_profile,
)

# Import tools from separate utility files
from tradingagents.agents.utils.core_stock_tools import (
    get_stock_data,
    get_official_exchange_snapshot,
    list_official_krx_services,
    get_official_krx_service_data,
    get_options_chain_analysis,
    get_realtime_quote_orderbook,
    get_institutional_broker_flow,
    get_short_interest_data,
)
from tradingagents.agents.utils.fundamental_data_tools import (
    get_balance_sheet,
    get_cashflow,
    get_fundamentals,
    get_income_statement,
    get_official_company_overview,
    get_official_exchange_listing_info,
    get_official_financial_statement_details,
    get_latest_periodic_report_body,
    get_official_filing_body,
    get_official_note_sections,
    get_earnings_call_transcript,
    get_broker_reports,
)
from tradingagents.agents.utils.macro_data_tools import get_macro_indicators
from tradingagents.agents.utils.market_data_validation_tools import get_verified_market_snapshot
from tradingagents.agents.utils.news_data_tools import (
    get_global_news,
    get_insider_transactions,
    get_news,
    get_official_disclosures,
    get_korean_domestic_media,
    get_korean_policy_feed,
    get_korean_insider_activity,
)
from tradingagents.agents.utils.prediction_markets_tools import get_prediction_markets
from tradingagents.agents.utils.technical_indicators_tools import get_indicators

# Public surface: the data tools are imported here so agents and the graph
# import them from one place, plus the instrument/language helpers defined below.
__all__ = [
    "get_stock_data",
    "get_indicators",
    "get_fundamentals",
    "get_balance_sheet",
    "get_cashflow",
    "get_income_statement",
    "get_news",
    "get_global_news",
    "get_insider_transactions",
    "get_macro_indicators",
    "get_prediction_markets",
    "get_verified_market_snapshot",
    "build_instrument_context",
    "resolve_instrument_identity",
    "get_instrument_context_from_state",
    "render_context_sections",
    "get_language_instruction",
    "create_msg_delete",
    "get_official_exchange_snapshot",
    "list_official_krx_services",
    "get_official_krx_service_data",
    "get_options_chain_analysis",
    "get_realtime_quote_orderbook",
    "get_institutional_broker_flow",
    "get_short_interest_data",
    "get_official_company_overview",
    "get_official_exchange_listing_info",
    "get_official_financial_statement_details",
    "get_latest_periodic_report_body",
    "get_official_filing_body",
    "get_official_note_sections",
    "get_earnings_call_transcript",
    "get_broker_reports",
    "get_official_disclosures",
    "get_korean_domestic_media",
    "get_korean_policy_feed",
    "get_korean_insider_activity",
    "format_investment_debate_heading",
    "format_investment_debate_block",
    "append_markdown_block",
    "opponent_argument_or_opening",
    "get_market_focus_instruction",
    "extract_reference_price_from_market_report",
    "build_price_unit_guardrail",
    "sanitize_decision_price_units",
]

logger = logging.getLogger(__name__)

from tradingagents.dataflows.utils import get_current_date  # noqa: E402


def get_language_instruction() -> str:
    """Return a prompt instruction for the configured output language.

    Returns empty string when English is selected, so no extra tokens are used.
    Applied to every agent whose output reaches the saved report —
    analysts, researchers, debaters, research manager, trader, and
    portfolio manager — so a non-English run produces a fully localized
    report rather than a mix of languages.
    """
    from tradingagents.dataflows.config import get_config
    from tradingagents.default_config import DEFAULT_CONFIG

    lang = get_config().get("output_language", DEFAULT_CONFIG["output_language"])
    if lang.strip().lower() == "english":
        return ""
    return f" Write your entire response in {lang}."


def _is_english_output() -> bool:
    from tradingagents.dataflows.config import get_config
    from tradingagents.default_config import DEFAULT_CONFIG

    lang = get_config().get("output_language", DEFAULT_CONFIG["output_language"])
    return lang.strip().lower() == "english"


def format_investment_debate_heading(side: str, round_number: int) -> str:
    """Return a readable per-turn heading for bull/bear research debate logs."""
    normalized_side = side.strip().lower()
    if normalized_side not in {"bull", "bear"}:
        raise ValueError(f"Unsupported debate side: {side}")

    label = "Bull" if normalized_side == "bull" else "Bear"
    is_first_round = round_number <= 1

    if _is_english_output():
        suffix = "Report" if is_first_round else "Rebuttal"
        return f"### {label} Round {round_number} {suffix}"

    suffix = "보고서" if is_first_round else "반박"
    return f"### {label}의 {round_number}차 {suffix}"


def format_investment_debate_block(side: str, round_number: int, content: str) -> str:
    body = (content or "").strip()
    heading = format_investment_debate_heading(side, round_number)
    return f"{heading}\n{body}" if body else heading


def append_markdown_block(history: str, block: str) -> str:
    previous = (history or "").strip()
    current = (block or "").strip()
    if not previous:
        return current
    if not current:
        return previous
    return f"{previous}\n\n{current}"


def get_market_focus_instruction(market_profile: str | None = None) -> str:
    """Return a concise market-specific focus instruction for prompts."""
    normalized = normalize_market_profile(market_profile) or "us"
    if normalized == "kr":
        return (
            "Focus on KRX trading context, KRW exchange-rate sensitivity, "
            "Bank of Korea policy, Korean export data, domestic policy news, "
            "and Korea-specific sector dynamics such as semiconductors, autos, "
            "batteries, and shipbuilding."
        )
    return (
        "Focus on Federal Reserve policy, Treasury yields, USD liquidity, "
        "US earnings and sector rotation, and broad macro spillovers into "
        "equities."
    )


def opponent_argument_or_opening(text: str, opponent: str) -> str:
    """Return the latest argument or an explicit first-speaker marker.

    An empty opponent response means the current agent opens the round. Naming
    that state prevents the model from inventing an argument to rebut.
    """
    text = (text or "").strip()
    if text:
        return text
    return f"(The {opponent} has not spoken yet — open the debate with your own case.)"


def _clean_identity_value(value: Any) -> str | None:
    """Return a trimmed string, or None for empty / placeholder-ish values."""
    if not isinstance(value, str):
        return None
    cleaned = value.strip()
    if not cleaned or cleaned.lower() in {"none", "n/a", "nan", "null"}:
        return None
    return cleaned


def resolve_instrument_identity(ticker: str) -> dict:
    """Resolve deterministic identity metadata (company name, sector, …) for a ticker.

    This exists to stop the pipeline from hallucinating a *different* company
    when a chart pattern suggests a different industry than the real one
    (#814): without a ground-truth name, the market analyst would pattern-match
    the price action to a narrative and invent an identity that then cascaded
    through every downstream agent.

    Best-effort by design: if yfinance is unavailable, rate-limited, or doesn't
    recognise the ticker, we return ``{}`` and the caller falls back to
    ticker-only context rather than failing before analysis starts. An answer
    is cached for the process; a failed lookup is asked again next time.

    The symbol is normalized first (e.g. ``XAUUSD`` -> ``GC=F``) so identity
    resolves for the same instrument the price path actually fetches (#983).
    """
    try:
        return _identity(ticker)
    except Exception as exc:  # noqa: BLE001 — fail open, never block the run
        logger.debug("Could not resolve instrument identity for %s: %s", ticker, exc)
        return {}


@functools.lru_cache(maxsize=256)
def _identity(ticker: str) -> dict:
    """The vendor's identity fields for ``ticker``; raises if the lookup fails."""
    from tradingagents.dataflows.symbol_utils import normalize_symbol

    info = yf.Ticker(normalize_symbol(ticker)).info or {}

    identity: dict[str, str] = {}
    company_name = _clean_identity_value(info.get("longName")) or _clean_identity_value(
        info.get("shortName")
    )
    if company_name:
        identity["company_name"] = company_name
    for source_key, target_key in (
        ("sector", "sector"),
        ("industry", "industry"),
        ("exchange", "exchange"),
        ("quoteType", "quote_type"),
    ):
        value = _clean_identity_value(info.get(source_key))
        if value:
            identity[target_key] = value
    return identity


# Existing callers and tests clear the identity cache through the public helper.
resolve_instrument_identity.cache_clear = _identity.cache_clear


def build_instrument_context(
    ticker: str,
    asset_type: str = "stock",
    identity: Mapping[str, str] | None = None,
    curr_date: str | None = None,
    market_profile: str | None = None,
) -> str:
    """Describe the exact instrument so agents preserve identity and ticker.

    When ``identity`` is provided (resolved deterministically via
    :func:`resolve_instrument_identity`), the company name and business
    classification are injected so agents anchor to the real company rather
    than pattern-matching the price chart to a wrong one (#814).

    ``market_profile`` is the KR fork's addition: when the instrument resolves
    to the Korean market the context also pins the agents to KRX trading
    conditions and the ``.KS`` / ``.KQ`` suffix. It is keyword-only in effect
    (4th parameter) so the upstream ``(ticker, asset_type, identity)`` calling
    convention keeps working unchanged.
    That profile carries no historical vintage: it describes the company today.
    For a run dated earlier, the context says so, since a company that has since
    renamed or been reclassified would otherwise anchor the whole graph to an
    identity it did not have on the analysis date.
    """
    is_crypto = asset_type == "crypto"
    instrument_label = "asset" if is_crypto else "instrument"
    context = (
        f"The {instrument_label} to analyze is `{ticker}`. "
        "Use this exact ticker in every tool call, report, and recommendation, "
        "preserving any exchange suffix (e.g. `.TO`, `.L`, `.HK`, `.T`, `-USD`)."
    )

    details = []
    if identity:
        name = identity.get("company_name") or identity.get("name")
        if name:
            details.append(f"{'Name' if is_crypto else 'Company'}: {name}")
        sector, industry = identity.get("sector"), identity.get("industry")
        if sector and industry:
            details.append(f"Business classification: {sector} / {industry}")
        elif sector:
            details.append(f"Sector: {sector}")
        elif industry:
            details.append(f"Industry: {industry}")
        if identity.get("exchange"):
            details.append(f"Exchange: {identity['exchange']}")

    if details:
        context += (
            f" Resolved identity: {'; '.join(details)}. "
            "Do not substitute a different company or ticker unless a tool "
            "result explicitly disproves this resolved identity."
        )
        today = get_current_date()
        if curr_date and str(curr_date) < today:
            context += (
                f" This identity is how the vendor describes the instrument today "
                f"({today}), not necessarily on {curr_date}: a name or "
                f"classification changed since then would read as the current one."
            )

    if is_crypto:
        context += (
            " Treat it as a crypto asset rather than a company, and do not "
            "assume company fundamentals are available."
        )
    elif infer_market_profile(ticker, market_profile) == "kr":
        context += (
            " This is a South Korea-listed equity, so ground the analysis in "
            "KRX trading conditions, Korean disclosures and domestic news flow, "
            "and preserve the exact `.KS` / `.KQ` suffix in every tool call."
        )
    return context


def render_context_sections(sections: Sequence[tuple[str, str]], *, min_dedupe_chars: int = 80) -> str:
    """Render ``### heading`` blocks, printing each distinct body only once.

    The context bundle deliberately exposes several *semantic* keys that can
    resolve to the same text (``news_block`` == ``domestic_media_block``,
    ``note_highlights`` == ``official_note_sections_block``, …). Printing each
    key under its own heading then ships the same body two or three times: it
    burns prompt budget and, worse, reads to the model as several independent
    sources corroborating each other.

    Keys stay as they are — the bundle contract is unchanged. Here the *second*
    and later appearances of an identical body become a one-line pointer to the
    heading that already carried it, so the semantic heading survives without
    the payload being repeated.

    Bodies shorter than ``min_dedupe_chars`` are always printed in full;
    collapsing a placeholder such as "No broker-report digest was supplied."
    into a pointer would be longer than the text it replaces.
    """
    joined: list[str] = []
    for heading, body in sections:
        text = str(body or "").strip()
        if text:
            joined.append(f"\n### {heading}\n{text}\n")
    return _dedupe_markdown_sections("".join(joined), min_dedupe_chars=min_dedupe_chars)


def _dedupe_markdown_sections(text: str, *, min_dedupe_chars: int) -> str:
    """Collapse repeated ``### `` sections anywhere in ``text`` to a pointer.

    Works on the flattened output rather than on the section list because the
    repetition is not only across keys: several bundle blocks are themselves
    merges of other blocks (``deep_dive_block`` carries the report body and the
    earnings-call excerpt that are also shipped on their own), so the duplicate
    lives one level down. Splitting the finished text on ``### `` catches both
    levels with one rule.
    """
    chunks = re.split(r"\n(?=### )", text)
    seen: dict[str, str] = {}
    out: list[str] = []
    for chunk in chunks:
        if not chunk.startswith("### ") or "\n" not in chunk:
            out.append(chunk)
            continue
        heading, body = chunk.split("\n", 1)
        key = body.strip()
        if len(key) < min_dedupe_chars:
            out.append(chunk)
            continue
        first = seen.get(key)
        if first is not None:
            out.append(f"{heading}\n(identical to `{first}` above — not repeated)\n")
            continue
        seen[key] = heading
        out.append(chunk)
    return "\n".join(out)


def get_instrument_context_from_state(state: Mapping[str, Any]) -> str:
    """Return the instrument context for the current run.

    Prefers the identity-resolved context computed once at run start and
    stored on the state (see ``TradingAgentsGraph.resolve_instrument_context``).
    Falls back to a ticker-only context — with no network lookup — when the
    state was constructed without it (bare programmatic states, tests), so a
    consumer is never forced to make a yfinance call mid-graph. The fallback
    still honours the state's ``market_profile`` so KR runs keep the KRX hint.
    """
    context = state.get("instrument_context")
    if isinstance(context, str) and context.strip():
        return context
    return build_instrument_context(
        str(state["company_of_interest"]),
        state.get("asset_type", "stock"),
        market_profile=state.get("market_profile"),
    )


# The market report is LLM prose, so the anchor sentence that carries the
# current price is written in whatever style the model picked that run. The
# anchor head is fixed (현재가 / 현재 주가 / 기준가 / Current Price …) but the
# *gap* between the head and the number is not, so it is matched against a
# small whitelist of separators and Korean subject particles rather than a
# free `[^0-9]{0,n}` run: a loose gap happily swallows "현재가 대비 +71%" and
# returns 71 as the reference price.
_REF_PRICE_ANCHOR = (
    r"(?:현재\s*(?:주가|가격|종가|가)|기준\s*(?:주가|가격|가)"
    r"|(?:마지막|직전|전일)\s*종가)"
)
_REF_PRICE_GAP = r"[\s:：\*\(\[=≈약은는이가]{0,12}"
_REF_PRICE_NUMBER = r"([0-9][0-9,]*(?:\.\d+)?)"

# (pattern, scale, profile) — ``profile`` is the market profile the pattern may
# be used for, ``None`` meaning both. Ordered strongest-evidence-first.
_REF_PRICE_PATTERNS: tuple[tuple[str, float, str | None], ...] = (
    # 만원 표기가 먼저다. "현재가 181.6만원" 을 원 패턴이 먼저 볼 일은 없지만,
    # 순서를 고정해 두면 두 표기가 한 문장에 섞여도 결과가 결정적이다.
    (rf"{_REF_PRICE_ANCHOR}{_REF_PRICE_GAP}{_REF_PRICE_NUMBER}\s*만\s*원", 10_000.0, "kr"),
    (rf"{_REF_PRICE_ANCHOR}{_REF_PRICE_GAP}{_REF_PRICE_NUMBER}\s*원", 1.0, "kr"),
    # `현재가(1,816,000)` — 단위 없이 괄호로만 감싼 표기. 괄호와 천 단위 콤마를
    # 동시에 요구해 "현재가는 52주 …" 같은 문장에서 52 를 집는 사고를 막는다.
    (rf"{_REF_PRICE_ANCHOR}\s*[\(\[]\s*([0-9]{{1,3}}(?:,[0-9]{{3}})+(?:\.\d+)?)\s*[\)\]]", 1.0, "kr"),
    # 출력 언어가 한국어면 미장 리포트도 한국어로 쓰인다. 달러 표기를 받지
    # 못하면 미장 트랙에서는 가드레일이 영구히 꺼진다.
    (rf"{_REF_PRICE_ANCHOR}{_REF_PRICE_GAP}\$\s*{_REF_PRICE_NUMBER}", 1.0, "us"),
    (rf"{_REF_PRICE_ANCHOR}{_REF_PRICE_GAP}{_REF_PRICE_NUMBER}\s*(?:달러|USD)", 1.0, "us"),
    # `마지막 종가(Last close): 189.50` 처럼 괄호를 닫고 콜론이 오는 표기가 잦아
    # 구분자 집합에 `)`/`]`/`*` 를 포함한다.
    (r"Current (?:Price|Close)[:\s\(\[\)\]\*]*\$?([0-9][0-9,]*(?:\.\d+)?)", 1.0, None),
    (r"current price[:\s\(\[\)\]\*]*\$?([0-9][0-9,]*(?:\.\d+)?)", 1.0, None),
    (r"Last close[:\s\(\[\)\]\*]*\$?([0-9][0-9,]*(?:\.\d+)?)", 1.0, None),
)


def extract_reference_price_from_market_report(
    report: str,
    *,
    market_profile: str | None = None,
) -> float | None:
    """Extract a best-effort current price reference from the market report.

    ``market_profile`` is optional and purely a narrowing hint: pass ``"kr"`` /
    ``"us"`` (or the raw state value) and the currency patterns for the other
    track are skipped, so a KRW-converted aside in a US report ("현재가 $189.50
    (약 26만원)") can never be mistaken for the reference price. Callers that
    omit it keep the previous "try everything" behaviour.

    Returns ``None`` when no anchor matches. Callers must not treat that as
    "no unit risk" — ``build_price_unit_guardrail`` turns it into an explicit
    "the automatic check is OFF" instruction instead of silently dropping the
    unit rules from the prompt.
    """
    if not report:
        return None

    wanted = normalize_market_profile(market_profile)
    if wanted not in ("kr", "us"):
        wanted = None

    for pattern, scale, profile in _REF_PRICE_PATTERNS:
        if wanted is not None and profile is not None and profile != wanted:
            continue
        match = re.search(pattern, report, flags=re.IGNORECASE)
        if not match:
            continue
        try:
            value = float(match.group(1).replace(",", "")) * scale
        except ValueError:
            continue
        if value > 0:
            return value
    return None


def _krx_tick_size(price: float, ticker: str) -> int:
    """Return the KRX quotation tick for ``price`` (호가가격단위, 2023-01-25~).

    KOSPI and KOSDAQ share the table up to 50,000원; above that KOSDAQ stays at
    100원 while KOSPI keeps widening. Used only to tell a decision agent what
    an *executable* price has to be rounded to — nothing here places an order.
    """
    if price < 2_000:
        return 1
    if price < 5_000:
        return 5
    if price < 20_000:
        return 10
    if price < 50_000:
        return 50
    if (ticker or "").strip().upper().endswith(".KQ"):
        return 100
    if price < 200_000:
        return 100
    if price < 500_000:
        return 500
    return 1_000


def build_price_unit_guardrail(
    ticker: str,
    market_profile: str | None,
    current_price: float | None,
) -> str:
    """Return a concise unit-handling instruction for decision-making agents."""
    normalized = infer_market_profile(ticker, market_profile)

    if current_price is None or current_price <= 0:
        # 조용히 꺼지지 않는다. 예전에는 빈 문자열을 돌려줘서 단위 규칙이 통째로
        # 사라졌고, 그 사실을 프롬프트도 리포트도 알 수 없었다 (미장 트랙은 사실상
        # 상시 이 경로였다). 가드가 꺼졌다는 것과, 다음 단계가 앵커를 복구할 수
        # 있도록 어떤 형식으로 현재가를 다시 적어야 하는지를 명시한다.
        if normalized == "kr":
            return (
                " No machine-readable current price could be extracted from the market "
                "report, so the automatic KRW unit check is OFF for this turn. Locate the "
                "current price in the market report yourself and restate it once, verbatim "
                "in the form `현재가: N원`, before you quote any level. Then check every "
                "entry price, add-on trigger, stop-loss and price target against it — "
                "1만원 = 10,000원, 1억 = 100,000,000원, 1조 = 1,000,000,000,000원 — and "
                "never invent a price the market report does not contain; say the price is "
                "unavailable instead."
            )
        if normalized == "us":
            return (
                " No machine-readable current price could be extracted from the market "
                "report, so the automatic unit check is OFF for this turn. Locate the "
                "current price in the market report yourself and restate it once, verbatim "
                "in the form `Current Price: $N`, before you quote any level. Keep every "
                "entry price, stop-loss and price target on that same USD scale, and never "
                "invent a price the market report does not contain; say the price is "
                "unavailable instead."
            )
        return ""

    if normalized == "kr":
        current_price_int = int(round(current_price))
        current_price_manwon = current_price / 10_000
        tick = _krx_tick_size(current_price, ticker)
        return (
            " Current reference price from the market report is approximately "
            f"{current_price_int:,} KRW ({current_price_manwon:,.1f}만원). "
            "For Korean equities, keep every entry price, add-on trigger, stop-loss and "
            "price target on that same KRW scale, and write each executable level in 원 "
            f"with thousands separators (e.g. {current_price_int:,}원) rather than in 만원. "
            "The unit identities are exact: 1만원 = 10,000원, 1억 = 100,000,000원, "
            "1조 = 1,000,000,000,000원. Converting must neither drop nor add a zero — "
            "2,102,000원 is 210.2만원, never 2,100만원 (ten times too high) and never "
            "210,000원 (ten times too low). If you do write a 만원 figure, put the 원 value "
            "in parentheses right after it so the two can be checked against each other. "
            f"Sanity-check each level before you emit it by dividing it by {current_price_int:,}원: "
            "anything above 3x or below 1/3x of the reference is a unit error unless you "
            "explicitly intend that extreme scenario and say so in the same sentence. "
            "Index levels (KOSPI / KOSDAQ / KOSPI200) are points and the USD/KRW rate is 원 "
            "per dollar — neither is a price for this instrument — and any 억 / 조 figure you "
            "restate (market cap, revenue, profit, flows) must be re-derived from the source "
            "digits instead of copying an earlier turn's magnitude word. "
            f"Round every executable price to the KRX tick for this band ({tick:,}원)."
        )
    if normalized == "us":
        return (
            " Current reference price from the market report is approximately "
            f"{current_price:,.2f} USD. Keep every entry price, stop-loss, and "
            "price target in the same USD unit scale."
        )
    return ""


# --- KRW unit sanitation ----------------------------------------------------
#
# A number followed by 원/만원 is only rescaled when its immediate context says
# it is a *price level*. Scanning every `NNN,NNN원` without context is what made
# the sanitizer corrupt correct output: on a 1,816,000원 name, `ATR 206,328원`
# and `주당 배당금 210,000원` both land inside the 8x-12x window and were
# silently multiplied by ten. Missing a real unit slip is much cheaper than
# rewriting a number that was right.
_KRW_PRICE_LABEL_RE = re.compile(
    r"진입|매수|매도|목표\s*주?가|목표가|손절|스톱|스탑|익절|청산|지지|저항|행사가"
    r"|현재\s*주?가|주가|종가|밴드\s*(?:상단|하단)"
    r"|entry|stop|target|price|level",
    re.IGNORECASE,
)
# 같은 창 안에 이 말이 있으면 가격이 아니라 KRW '수량'이다.
_KRW_NON_PRICE_RE = re.compile(
    r"금액|대금|규모|자금|평가액|시가총액|시총|배당|수익|손실|이익|매출|영업이익"
    r"|자산|부채|자본|현금|수수료|세금|ATR|변동폭|변동성|등락폭|밴드\s*폭|이격"
    r"|스프레드|주당|한도|예산|\d\s*[억조]"
    r"|amount|notional|per\s*share",
    re.IGNORECASE,
)
# 숫자 바로 뒤에 붙으면 그 숫자는 가격 레벨이다 ("2,100만원 돌파 시").
# 지지/저항은 `160,000원선을 … 지지선으로` 처럼 뒤늦게 붙는 경우가 많아 제외한다.
_KRW_LEVEL_TRIGGER_RE = re.compile(r"\s*(?:\*\*|\)|\])?\s*(?:재?돌파|이탈|하회|상회|터치|도달|안착)")
_KRW_NUMBER = r"(?:\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)"
_KRW_AMOUNT_RE = re.compile(
    rf"(?P<num>{_KRW_NUMBER})"
    rf"(?:(?P<sep>\s*[~∼〜]\s*)(?P<num2>{_KRW_NUMBER}))?"
    r"(?P<gap>\s*)(?P<unit>만\s*원|원)"
)
_KRW_STRUCTURED_LABEL_RE = re.compile(
    r"(?P<prefix>\*\*(?:Entry Price|Stop Loss|Price Target)\*\*:\s*)(?P<num>\d[\d,]*(?:\.\d+)?)"
)


def _looks_like_price_level(left: str, right: str) -> bool:
    """Decide whether a KRW amount is a tradable price level, from its context."""
    if _KRW_NON_PRICE_RE.search(left):
        return False
    if _KRW_LEVEL_TRIGGER_RE.match(right):
        return True
    return bool(_KRW_PRICE_LABEL_RE.search(left))


def sanitize_decision_price_units(
    markdown_text: str,
    ticker: str,
    market_profile: str | None,
    current_price: float | None,
) -> str:
    """Correct order-of-magnitude KRW unit slips in a decision agent's output.

    Both directions are corrected, because both happen: dropping a zero
    (1,816,000원 written as 181,600원) and adding one (2,102,000원 written as
    2,100만원). 만원 amounts are normalised to 원 before the comparison, since
    every observed 10x accident in production was a 만원/원 mix-up rather than a
    plain 원 typo.

    It stays deliberately narrow in two ways: only numbers whose surrounding
    text marks them as a price level are considered (see
    ``_looks_like_price_level``), and a number is rewritten only when the
    correction actually changes its value — an untouched amount is emitted
    byte-for-byte as the model wrote it.

    억 / 조 magnitudes (market cap, revenue) are intentionally not rescaled:
    there is no reference quantity to compare them against, so they are handled
    by the prompt guardrail instead.
    """
    if not markdown_text or current_price is None or current_price <= 0:
        return markdown_text
    if infer_market_profile(ticker, market_profile) != "kr":
        return markdown_text
    # 저가주에서는 10배 창에 걸리는 숫자가 '다른 수량'일 확률이 훨씬 높다.
    # 기존 동작과 같은 하한선을 유지한다.
    if current_price < 1_000_000:
        return markdown_text

    reference = float(current_price)

    def rescaled(value_krw: float) -> float:
        if value_krw <= 0:
            return value_krw
        if 8 <= reference / value_krw <= 12:
            return value_krw * 10
        if 8 <= value_krw / reference <= 12:
            return value_krw / 10
        return value_krw

    def format_prose(source: str, value: float) -> str:
        """Format a corrected amount the way a human would write it inline."""
        if "." in source:
            # 10배 보정은 소수점을 한 칸 옮긴다: 18.16만원 -> 181.6만원 이지
            # 181.60만원이 아니다. 여유 자리를 하나 두고 남는 0을 떨어낸다.
            decimals = len(source.split(".", 1)[1]) + 1
            return f"{value:.{decimals}f}".rstrip("0").rstrip(".") or "0"
        return f"{int(round(value)):,}"

    def format_float_field(source: str, value: float) -> str:
        """Keep a schema-rendered float looking like a float (``1816000.0``)."""
        if "." in source:
            decimals = len(source.split(".", 1)[1])
            return f"{value:.{decimals}f}"
        return f"{int(round(value)):,}"

    def corrected_token(raw: str, scale: float, formatter) -> str:
        value = float(raw.replace(",", ""))
        fixed = rescaled(value * scale) / scale
        if abs(fixed - value) < 1e-9:
            return raw
        return formatter(raw, fixed)

    def replace_amount(match: re.Match[str]) -> str:
        subject = match.string
        start, end = match.span()
        line_start = subject.rfind("\n", 0, start) + 1
        left = subject[max(line_start, start - 24):start]
        right = subject[end:end + 12]
        if not _looks_like_price_level(left, right):
            return match.group(0)

        scale = 10_000.0 if "만" in match.group("unit") else 1.0
        head = corrected_token(match.group("num"), scale, format_prose)
        tail = ""
        if match.group("num2") is not None:
            fixed = corrected_token(match.group("num2"), scale, format_prose)
            tail = f"{match.group('sep')}{fixed}"
        return f"{head}{tail}{match.group('gap')}{match.group('unit')}"

    def replace_structured(match: re.Match[str]) -> str:
        # `**Entry Price**: 1816000.0` — 스키마 렌더가 만든 라벨이라 문맥 판정이
        # 필요 없다. 값이 곧 실행 가격이므로 항상 검사한다.
        fixed = corrected_token(match.group("num"), 1.0, format_float_field)
        return f"{match.group('prefix')}{fixed}"

    text = _KRW_AMOUNT_RE.sub(replace_amount, markdown_text)
    return _KRW_STRUCTURED_LABEL_RE.sub(replace_structured, text)

def report_or_absent(text: str, source: str) -> str:
    """An analyst's report, or a marker saying it was never produced.

    A report is empty when its analyst was not selected, refused, or returned
    nothing. Interpolating that into a labelled section presents an absence as a
    blank finding, and the reading agent fills it in from nothing, the same way
    an empty opponent argument used to invite an invented rebuttal (#1176).
    """
    text = (text or "").strip()
    if text:
        return text
    return f"(No {source} report in this run: it is not available, not an empty finding.)"


def supplied_portfolio_context(state: Mapping[str, Any]) -> str:
    """The caller's portfolio block when one was supplied, else an empty string.

    This fork's decision prompts carry their own sizing rules and are run by the
    desk and watch-bot without a portfolio input; adding upstream's "not
    provided" notice would change every existing run. The block appears only
    when a caller actually passes ``portfolio`` (v0.5.0 #1304).
    """
    context = state.get("portfolio_context")
    return context.strip() if isinstance(context, str) and context.strip() else ""


def get_portfolio_context_from_state(state: Mapping[str, Any]) -> str:
    """Return the caller's portfolio block, or a notice that none was given.

    A run without portfolio context must not read as a flat book: the agents
    would otherwise size as if the caller held nothing, which is a claim about
    an account we were never told about.
    """
    context = state.get("portfolio_context")
    if isinstance(context, str) and context.strip():
        return context
    return (
        "Portfolio context: not provided. You do not know the caller's current "
        "holdings or cash, so do not assume a flat book; give direction and "
        "sizing guidance in terms the caller can apply to their own position."
    )


def create_msg_delete():
    def delete_messages(state):
        """Clear messages and add a context-anchored placeholder.

        The placeholder must not be a bare ``"Continue"``: some
        OpenAI-compatible providers interpret that literally as the user task
        and produce output about the word "continue" instead of analysing the
        instrument (#888). Anchoring it to the resolved instrument context and
        date keeps the next analyst on-task even if the provider treats the
        placeholder as a standalone request.
        """
        messages = state["messages"]
        removal_operations = [RemoveMessage(id=m.id) for m in messages]

        instrument_context = get_instrument_context_from_state(state)
        trade_date = state.get("trade_date", "the requested date")
        placeholder = HumanMessage(
            content=(
                f"Proceed with your assigned analysis for this workflow. "
                f"{instrument_context} The analysis date is {trade_date}."
            )
        )
        return {"messages": removal_operations + [placeholder]}

    return delete_messages


