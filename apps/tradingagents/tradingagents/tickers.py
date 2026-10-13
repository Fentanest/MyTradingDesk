from __future__ import annotations


CRYPTO_SUFFIXES = ("-USD", "-USDT", "-USDC", "-BTC", "-ETH")


def normalize_ticker_symbol(ticker: str) -> str:
    """Resolve user input to its canonical Yahoo symbol.

    Delegates to the data layer's ``normalize_symbol`` — the same single source
    of truth ``cli.utils.normalize_ticker_symbol`` uses — so a symbol typed into
    the web UI enters the pipeline exactly as the CLI would resolve it
    (``BTCUSD`` -> ``BTC-USD``, ``XAUUSD`` -> ``GC=F``). Upper-casing alone let
    the two entry points disagree, which meant different data-path lookups and
    different cache keys for the same instrument.

    Korean tickers (6-digit codes, ``.KS``/``.KQ``) and plain equities are
    returned unchanged by that mapping. The import is deferred and guarded the
    same way the CLI does it: the dataflows package pulls in optional vendor
    dependencies, and a normalization helper must not be the thing that breaks
    when one of them is missing.
    """
    raw = (ticker or "").strip()
    if not raw:
        return ""
    try:
        from tradingagents.dataflows.symbol_utils import normalize_symbol

        return normalize_symbol(raw) or raw.upper()
    except Exception:
        return raw.upper()


def is_crypto_ticker(ticker: str) -> bool:
    """Whether ``ticker`` names a crypto pair, judged on the canonical symbol.

    Normalizing first means broker-style spellings (``BTCUSD``, ``BTC-USDT``)
    classify as crypto here just as they do in ``cli.utils.detect_asset_type``,
    so the web runtime and the CLI pick the same pipeline for the same input.
    """
    return normalize_ticker_symbol(ticker).endswith(CRYPTO_SUFFIXES)
