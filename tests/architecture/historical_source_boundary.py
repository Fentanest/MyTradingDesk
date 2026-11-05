"""Track E5 repo-wide historical-source boundary.

Conclusion: every non-pruned UTF-8 text file, regardless of extension (including
files with no extension), is walked recursively. Historical broker transports
are legal only in the exact ingestion/backfill, repair, today-only live-leg,
operator-protected fixed read-only validation, SPLIT §6 broker history cache,
U15 KIS stock-info, and U16 LS index display paths below;
registries are a separate exact list. Docs, fixtures, checked-in
generated code, broker examples, and disabled explorers are scanned and
classified. Large generated/vendor/runtime-data and repository-metadata trees
are pruned only through an explicit owner/reason policy.

Rejected: directory-scoped runtime exemptions, wildcard/glob allowlists, deriving
expected paths from current matches, and treating an unreachable-but-importable
price adapter as harmless. A store miss must remain an E1 request, never a broker
fallback.
M1-B classifies one archive-only allocator fixture explicitly; hiding its TR
literal from the detector or exempting the whole benchmark directory was rejected.
C0 classifies its exact cfg(test) regression module as an offline fixture: its
history TR is synthetic response metadata and runners use the mock executor.
Sibling files and same-named modules remain subject to the normal detector.
M2's exact cfg(test) reader module and N17's exact synthetic HTTP JSON are
offline inputs too; admitting their directories or hiding TR literals is rejected.
"""

from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass
from pathlib import Path

import pytest

from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]

# Documentation is an explicit non-runtime class, not a runtime allowlist. Other
# extensions are deliberately not enumerated: configs, templates, notebooks, and
# extensionless launchers must be unable to hide a transport string.
DOCUMENT_SUFFIXES = {".adoc", ".md", ".markdown", ".rst"}

LS_HISTORY_CODES = (
    "t8451|t8452|t8409|t8429|t3518|g3203|g3204|"
    "t2216|t8461|t8464|t8465|t8466|o3103|o3108|o3117|o3139"
)
KIS_HISTORY_CODES = (
    "FHKIF03020100|FHKIF03020200|FHKBJ773701C0|FHKST644100C0|FHPST04320000|FHPST04540000|"
    "FHPPG04600101|FHPPG04600001|HHPPG046600C1|FHPPG04650101|"
    "FHPPG04650201|FHPST04820000|FHKST111900C0"
)
BOUNDARY_MARKERS = {
    "ls_chart_helper": re.compile(
        r"\b(?:fetch_(?:daily_chart|minute_chart|index_chart|index_minute_chart|"
        r"overseas_index_chart|overseas_index_series|overseas_daily_chart|overseas_minute_chart)|"
        r"post_overseas_chart|call_ingestion_page)\s*\("
    ),
    "ls_repair_transport": re.compile(
        r"\b(?:(?:self\.)?coordinator\.execute|minute_day)\s*\("
    ),
    # Any exact history TR literal is visible. Requiring a following `:` would
    # miss a raw `send_coordinated(..., "t8429", ...)` bypass.
    "ls_history_identifier": re.compile(
        rf"[\"'](?:{LS_HISTORY_CODES})[\"']|"
        rf"(?:(?::=|=|:|,|\()\s*)`(?:{LS_HISTORY_CODES})`"
    ),
    "ls_history_proxy": re.compile(
        r"[\"']/api/ls/(?:index-minute|index-chart|overseas-index|overseas/candles)|"
        r"(?:(?::=|=|:|,|\()\s*)`/api/ls/"
        r"(?:index-minute|index-chart|overseas-index|overseas/candles)"
    ),
    "kis_history": re.compile(
        rf"\b(?:{KIS_HISTORY_CODES})\b|"
        r"[\"']/uapi/(?:domestic-stock|overseas-price|domestic-bond)/[^\"']*"
        r"(?:chartprice|candles)|"
        r"(?:(?::=|=|:|,|\()\s*)`/uapi/"
        r"(?:domestic-stock|overseas-price|domestic-bond)/[^`]*(?:chartprice|candles)"
    ),
    "toss_history": re.compile(
        r"(?:MarketIndicatorCandles\s*\(|/api/v1/market-indicators/"
        r"[\s\S]{0,240}?/candles)"
    ),
    "retired_context_cache": re.compile(
        r"[\"']/api/cache/candles|(?:(?::=|=|:|,|\()\s*)`/api/cache/candles"
    ),
    "yfinance_price": re.compile(
        r"\b(?:yf|yfinance)\.download\s*\(|"
        r"\bfrom\s+yfinance\s+import\s+[^\n]*\bdownload\b|"
        r"\.history\s*\("
    ),
    "alpha_price": re.compile(
        r"TIME_SERIES_(?:DAILY|INTRADAY|WEEKLY|MONTHLY)|"
        r"_make_api_request\(\s*[\"'](?:SMA|EMA|MACD|RSI|BBANDS|ATR)[\"']"
    ),
}


@dataclass(frozen=True)
class Allowance:
    owner: str
    reason: str


# Exact handwritten runtime callers. These are the only executable paths that
# may reach a historical price transport (including the SPLIT §6 cache and U15
# stock-info display, or the approved today-only LS leg).
TRANSPORT_ALLOWLIST = {
    "apps/open-trading-api/api-gateway-go/handlers/product_market_history.go": Allowance(
        "SPLIT-P3K3/F1 product chart owner (Codx)",
        "three exact KIS display tuples: domestic derivative D/1m and individual bond D; F1 adds only Toss KR_BOND_* chart_1d via existing MarketIndicatorCandles symbol/auth/pace gate; one page, 60s success/failure cache, no persistence/store fallback",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/kis_investor_rest.go": Allowance(
        "SPLIT P3-h1 investor REST owner (Codx)",
        "U20 exact ten KIS investor/member/program/short/partition surfaces; date conditions only, no tr_cont paging",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/kis_program_investor_recorder.go": Allowance(
        "SPLIT P3-h1 0466 recorder owner (Codx)",
        "H4 dedicated today-only exchange/market observations; invokes the same 60s cached REST reader",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/history_cache_kis.go": Allowance(
        "SPLIT-P3A §6 KIS history-cache bridge owner (Codx)",
        "Split plan §6: four fixed read-only KIS stock/index daily-period/minute tuples for the core-owned disposable cache; no candle-store or ledger fallback",
    ),
    "apps/open-trading-api/api-gateway-go/kis/history_cache.go": Allowance(
        "SPLIT-P3A §6 KIS history-cache admission owner (Codx)",
        "Split plan §6: exact history_cache origin, GET/TR/path/period admission for FHKST03010100, FHKST03010230, FHKUP03500100 and FHKUP03500200; no store bypass",
    ),
    "apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs": Allowance(
        "SPLIT-P3A §6 broker history-cache provider owner (Codx)",
        "Split plan §6: bounded KIS bridge and LS g3203/g3204/t3518 reads for the disposable cache through existing budgets; no candle-store, ledger or WAL fallback",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/wts_stock_info.go": Allowance(
        "SPLIT-P3E U15 KIS stock-info bridge owner (Codx)",
        "Split plan U15/§9: fixed read-only KIS stock-info tuples include FHKUP03500100 industry-index trend display; API reads only, no stored-history fallback",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/overseas_index_time.go": Allowance(
        "SPLIT-P3D U16 US index display owner (Codx)",
        "U16 US indices use LS: /api/ls/overseas-index-series/ proxies bounded t3518 display queries; no index_us store fallback",
    ),
    "apps/open-trading-api/core-engine-rust/src/ls_api.rs": Allowance(
        "SPLIT-P3D/P3E2 index and KIS stock-info owner (Codx)",
        "U16 bounded LS index display; P3E2/U20 KIS-only 0416 disk history and bounded 0404/0454 display queries; no retired route or LS saved-history fallback",
    ),
    "apps/open-trading-api/core-engine-rust/src/history_cache/revalidation.rs": Allowance(
        "UC-4 periodic chart check owner (Codx)",
        "pure observation comparison; transport stays in the common bounded history-cache provider",
    ),
    "apps/open-trading-api/core-engine-rust/src/us_chart_lane.rs": Allowance(
        "UC-2 validation budget owner (Codx)",
        "process-wide g3203/g3204 token accounting; no direct broker transport",
    ),
    "apps/open-trading-api/core-engine-rust/src/us_forming_response.rs": Allowance(
        "UC-2 display observation transport owner (Codx)",
        "bounded g3203 active-session observation; display-only output, no canonical writer",
    ),
    "apps/open-trading-api/core-engine-rust/src/us_chart_observation.rs": Allowance(
        "UC-2 observation contract owner (Codx)",
        "pure provider-page completion and dated policy classification; no storage or broker I/O",
    ),
    "apps/open-trading-api/ls-coordinator/egress.go": Allowance(
        "LS central egress owner",
        "single upstream dispatch plus exact caller/TR/path admission",
    ),
    "apps/open-trading-api/api-gateway-go/kis/client.go": Allowance(
        "Gateway KIS transport owner",
        "exact ingestion bond, U20 investor REST and SPLIT-P3K3 three product display tuples; automatic transport remains GET/path/TR allowlisted",
    ),
    "apps/open-trading-api/api-gateway-go/toss/client.go": Allowance(
        "Gateway Toss transport owner",
        "locked and paced KR_BOND yield-candle transport",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/market_calendar.go": Allowance(
        "N1 calendar evidence owner",
        "one daily CTCA0903R plus exact-date KIS DJI and LS SPY evidence; immutable cache only",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/system_ops.go": Allowance(
        "Phase-3 operator validation owner",
        "authenticated two-step manual probe with fixed KIS quote and Toss bond-yield target; no arbitrary URL or automatic schedule",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/market_overseas_chart.go": Allowance(
        "Desk live-chart owner",
        "store-first US chart proxy whose LS leg is restricted to the current trading day",
    ),
    "apps/open-trading-api/core-engine-rust/src/ls_overseas_chart.rs": Allowance(
        "Desk US live-leg owner",
        "store-first reader; broker requests are bounded to the current trading day",
    ),
    "apps/open-trading-api/core-engine-rust/src/ls_rest.rs": Allowance(
        "Core LS typed transport owner",
        "typed chart transport used only by listed writers, repairs, and live legs",
    ),
    "apps/open-trading-api/core-engine-rust/src/ls_coordinator.rs": Allowance(
        "Core signed coordinator client owner",
        "internal coordinator transport binds confirmed period TRs to the negotiated signed execution window",
    ),
    "apps/context-service/service/providers/adapters/rates_futures.py": Allowance(
        "Context rates-futures owner",
        "exact E3 exception: unseeded ZQ futures curve, never equity/index price fallback",
    ),
}

# SPLIT-P3K2 consumers use only the core cache API. These are not direct broker
# transport exemptions; keep each new consumer's owner/reason and store ban exact.
WTS_CHART_CACHE_CONSUMERS = {
    "apps/open-trading-api/api-gateway-go/handlers/market_chart_series.go": Allowance(
        "WTS-KRUS-FETCH shared chart cache executor (Codx)",
        "KIS/LS chart transport and validation only; no candle repository access",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/market_index_daily.go": Allowance(
        "SPLIT-P3K2 KIS index chart owner (Codx)",
        "§6/§9/U16 KIS index D/W/M/Y; official period bars only, no store synthesis",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/market_us_minute_cache.go": Allowance(
        "SPLIT-P3K2 LS minute chart cache consumer owner (Codx)",
        "§6 past 1m LS cache with actual listing axis and selected session; feed/display overlay remains separate",
    ),
}


# Registries contain the same identifiers but cannot initiate a request alone.
REGISTRY_ALLOWLIST = {
    "apps/open-trading-api/api-gateway-go/handlers/product_market_capabilities.go": Allowance(
        "SPLIT-P3K3/F1 product capability owner (Codx)",
        "static Toss KR_BOND_* chart_1d official selector/evidence metadata only; query transport is owned by the exact product_market_history.go allowance",
    ),
    # ff051bec / N15-R1 policy: release only with the exact sampled-window artifact.
    "apps/open-trading-api/contracts/us-minute-supply-policy-v1.json": Allowance(
        "N15-R1 sampled US minute supply-policy owner (Codx)",
        "static NFLX g3203 one-minute dated-window policy; no executable transport",
    ),
    # ff051bec / N16-D1 within N15-R1: release with the provider-only cache.
    "apps/open-trading-api/core-engine-rust/src/provider_minute_cache.rs": Allowance(
        "N16-D1 provider minute-cache owner (Codx)",
        "embedded supply-policy TR selects bounded in-memory cache admission; this module sends no request",
    ),
    "apps/open-trading-api/contracts/fixtures/ls-execute-physical-cap.json": Allowance(
        "N14-D physical-attempt fixture owner (Codx)",
        "static signed-window request fixture; contains no executable transport",
    ),
    "apps/open-trading-api/tools/n10p_native60_resolver/src/lib.rs": Allowance(
        "N10P preparation resolver owner (Codx)",
        "offline fixed-fixture resolver validates one provider mapping and cannot dispatch a request",
    ),
    "apps/open-trading-api/contracts/fixtures/market-calendar/reader-parity.json": Allowance(
        "N14-A cross-language calendar acceptance fixture owner (Codx)",
        "synthetic saved ledgers and local raw manifests contain exact provider identifiers; no executable transport",
    ),
    "apps/open-trading-api/contracts/fixtures/market-calendar/cal0e-requery-rounds.json": Allowance(
        "CAL-0e US calendar re-query fixture owner (Claude/Opus)",
        "synthetic saved provider-cache rounds contain exact provider identifiers and local raw references; no executable transport",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/market_calendar_resolver.go": Allowance(
        "N14-A gateway calendar evidence replay owner (Codx)",
        "revalidates only immutable raw references from the published ledger; TR names select parsers and cannot send requests",
    ),
    "apps/open-trading-api/contracts/candle-slot-fixtures.json": Allowance(
        "N2 expectation-contract owner",
        "retained provider observations and slot policy metadata; contains no transport implementation",
    ),
    "apps/open-trading-api/MCP/Kis Trading MCP/configs/domestic_stock.json": Allowance(
        "Upstream KIS MCP catalog owner",
        "static tool metadata registry; transport is not implemented in this file",
    ),
    "apps/open-trading-api/MCP/Kis Trading MCP/configs/overseas_stock.json": Allowance(
        "Upstream KIS MCP catalog owner",
        "static tool metadata registry; transport is not implemented in this file",
    ),
    "apps/open-trading-api/tr_registry.json": Allowance(
        "Open Trading API registry owner",
        "generated API inventory; execution admission remains in handwritten transports",
    ),
    "apps/open-trading-api/ls-coordinator/coordinator.go": Allowance(
        "LS coordinator owner",
        "official rate table for the exact ingestion TR set",
    ),
    "apps/open-trading-api/core-engine-rust/src/main.rs": Allowance(
        "Core route registry owner",
        "registers the approved store-first/current-day US chart route",
    ),

}

EXACT_NON_RUNTIME_EXCLUSIONS = {
    "apps/open-trading-api/api-gateway-go/handlers/testdata/p3h1-rest-official.json": (
        "test_fixture", "SPLIT P3-h1 REST fixture owner (Codx)",
        "one row per official workbook example; 0465 tick synthesized from documented fields; loopback only",
    ),
    "apps/open-trading-api/core-engine-rust/src/history_cache/tests.rs": (
        "test_fixture",
        "SPLIT-P3A §6 history-cache regression owner (Codx)",
        "Split plan §6: cfg(test)-only synthetic KIS and LS g3203/g3204/t3518 responses with fixture providers and loopback transport; no broker or candle-store bypass",
    ),
    "apps/open-trading-api/contracts/fixtures/market-calendar/weekend-rule-parity.json": (
        "test_fixture",
        "CAL-0a Rust/Go reader parity owner (Codx)",
        "retained synthetic raw/manifest inputs and exact expected ledger proofs, no executable transport",
    ),
    "apps/open-trading-api/core-engine-rust/src/us_forming_session/tests.rs": (
        "test_fixture",
        "N15-R3-4 F contract regression owner (Codx)",
        "cfg(test)-only synthetic calendar ledger and override; consumes B desk_context with no transport",
    ),
    # ff051bec / N15-R1 evidence: release only if the dated sample is retired.
    "apps/open-trading-api/contracts/fixtures/n15-supply-nflx-20260806-07.json": (
        "test_fixture",
        "N15-R1 sampled supply-evidence owner (Codx)",
        "preserved, non-executable NFLX g3203 observations for two dated windows",
    ),
    # ff051bec / N15-R1 t8452 evidence: release only with the metrics fixture.
    "apps/open-trading-api/contracts/fixtures/n15-t8452-wait-ledger.jsonl": (
        "test_fixture",
        "N15-R1 wait-metrics fixture owner (Codx)",
        "synthetic coordinator terminal events; no broker request can be dispatched",
    ),
    # 851b9589 / N15-R2: release with the isolated storage-refusal regression.
    # ff051bec / N15-R1 t8452 metric: release with the read-only analyzer.
    "scripts/n15-r1-t8452-wait-metrics.py": (
        "test_fixture",
        "N15-R1 wait-metrics analyzer owner (Codx)",
        "offline fixture/replay aggregation reads terminal events and creates no broker transport",
    ),
    "apps/open-trading-api/api-gateway-go/handlers/testdata/n17-expired-overseas.json": (
        "test_fixture",
        "N17 absolute-cache regression owner (Codx)",
        "synthetic expired HTTP response shared by actual Go handler and frontend decoder tests; no executable transport",
    ),
    "apps/open-trading-api/strategy_builder/core/data_fetcher.py": (
        "broker_explorer",
        "legacy strategy-builder compatibility owner",
        "explicit Track E exclusion; not wired into canonical desk/backtest consumers",
    ),
}

# N2 immutable probe evidence. Exact files only: new fixtures must be reviewed,
# not admitted by a directory wildcard or by discovering the current matches.
N2_SLOT_EVIDENCE_FILES = (
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-1m-request.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-1m-response.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-1m-ledger.jsonl",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-3m-request.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-3m-response.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-3m-ledger.jsonl",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-5m-request.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-5m-response.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-5m-ledger.jsonl",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-15m-request.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-15m-response.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-15m-ledger.jsonl",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-30m-request.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-30m-response.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-30m-ledger.jsonl",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-60m-request.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-60m-response.json",
    "apps/open-trading-api/contracts/fixtures/candle-slots/ls-t8452-005930-K-20260904-60m-ledger.jsonl",
)
EXACT_NON_RUNTIME_EXCLUSIONS.update({
    path: ("test_fixture", "N2 expectation-contract owner", "retained read-only LS request/response/ledger evidence")
    for path in N2_SLOT_EVIDENCE_FILES
})

EXCLUSION_POLICIES = {
    "documentation": Allowance("documentation owners", "non-runtime design and API evidence"),
    "test_fixture": Allowance("language test owners", "offline regression and fixture text"),
    "generated": Allowance("codegen owners", "generated adapters or build outputs; edit inputs only"),
    "vendor": Allowance("third-party package owners", "installed dependency source"),
    "broker_example": Allowance("upstream broker example owners", "non-runtime sample/explorer code"),
    "broker_explorer": Allowance("compatibility surface owners", "explicit non-canonical explorer"),
    "runtime_data": Allowance("runtime data owners", "mounted state, archives, and credentials"),
    "repository_metadata": Allowance("Git owner", "object database and worktree metadata"),
    "parallel_worktree": Allowance(
        "task dispatcher", "separate checkout; not part of the current candidate tree"
    ),
}

PRUNED_DIRECTORY_NAMES = {
    ".git": "repository_metadata",
    ".worktrees": "parallel_worktree",
    ".next": "generated",
    ".pytest_cache": "generated",
    ".sol-logs": "generated",
    ".venv-tests": "vendor",
    "__pycache__": "generated",
    "node_modules": "vendor",
    "target": "generated",
}


def _file_classification(relative: Path) -> str | None:
    posix = relative.as_posix()
    if posix in EXACT_NON_RUNTIME_EXCLUSIONS:
        return EXACT_NON_RUNTIME_EXCLUSIONS[posix][0]
    parts = relative.parts
    if (parts and parts[0] == "docs") or relative.suffix.lower() in DOCUMENT_SUFFIXES:
        return "documentation"
    if "vendor" in parts:
        return "vendor"
    if "legacy" in parts or "examples_llm" in parts or "examples_user" in parts:
        return "broker_example"
    if (
        "generated" in parts
        or "codegen" in parts
        or relative.name.startswith("generated_")
        or relative.name == "ws_generated.rs"
    ):
        return "generated"
    if (
        "tests" in parts
        or relative.name.endswith("_test.go")
        or ".test." in relative.name
        or ".spec." in relative.name
    ):
        return "test_fixture"
    return None


def _markers(source: str) -> set[str]:
    # Full-line comments are evidence, not execution. Keep inline literals and
    # all multiline strings visible, while avoiding Rust/Go module commentary
    # such as ``//! writer uses `t8429` `` becoming a runtime allowance.
    executable = re.sub(r"(?m)^\s*(?://[/!]?|#(?!\[))[^\n]*$", "", source)
    return {
        name for name, pattern in BOUNDARY_MARKERS.items() if pattern.search(executable)
    }


def _repo_matches() -> tuple[dict[str, set[str]], dict[str, list[str]]]:
    runtime: dict[str, set[str]] = {}
    excluded: dict[str, list[str]] = {name: [] for name in EXCLUSION_POLICIES}
    for base, directories, files in os.walk(ROOT, topdown=True, followlinks=False):
        base_path = Path(base)
        kept: list[str] = []
        for directory in directories:
            relative = (base_path / directory).relative_to(ROOT)
            category = PRUNED_DIRECTORY_NAMES.get(directory)
            if relative == Path("data"):
                category = "runtime_data"
            if category is None:
                kept.append(directory)
            else:
                excluded[category].append(relative.as_posix() + "/")
        directories[:] = kept

        for filename in files:
            path = base_path / filename
            relative = path.relative_to(ROOT)
            try:
                source = path.read_text(encoding="utf-8")
            except (OSError, UnicodeDecodeError):
                continue
            hits = _markers(source)
            if not hits:
                continue
            classification = _file_classification(relative)
            posix = relative.as_posix()
            if classification is None:
                runtime[posix] = hits
            else:
                excluded[classification].append(posix)
    return runtime, excluded


def test_e5_historical_sources_have_repo_wide_exact_allowlists() -> None:
    runtime, _ = _repo_matches()
    allowed = TRANSPORT_ALLOWLIST.keys() | REGISTRY_ALLOWLIST.keys()
    assert not (TRANSPORT_ALLOWLIST.keys() & REGISTRY_ALLOWLIST.keys())
    assert runtime.keys() == allowed, {
        "unallowlisted": sorted(runtime.keys() - allowed),
        "stale_allowlist": sorted(allowed - runtime.keys()),
        "markers": {path: sorted(hits) for path, hits in sorted(runtime.items())},
    }


def test_allowlists_are_static_exact_and_owned() -> None:
    all_entries = TRANSPORT_ALLOWLIST | REGISTRY_ALLOWLIST
    for path, allowance in all_entries.items():
        assert not any(character in path for character in "*?[]{}")
        assert (ROOT / path).is_file()
        assert allowance.owner.strip() and allowance.reason.strip()
    for category, allowance in EXCLUSION_POLICIES.items():
        assert category.strip() and allowance.owner.strip() and allowance.reason.strip()
    for path, (category, owner, reason) in EXACT_NON_RUNTIME_EXCLUSIONS.items():
        assert not any(character in path for character in "*?[]{}")
        assert (ROOT / path).is_file()
        assert category in EXCLUSION_POLICIES and owner.strip() and reason.strip()
    for directory, category in PRUNED_DIRECTORY_NAMES.items():
        assert directory.strip() and category in EXCLUSION_POLICIES

    source = Path(__file__).read_text(encoding="utf-8")
    assert normalize_source('TRANSPORT_ALLOWLIST = {', language="python") in normalize_source(source, language="python")
    assert normalize_source('REGISTRY_ALLOWLIST = {', language="python") in normalize_source(source, language="python")
    assert "TRANSPORT_ALLOWLIST = " + "runtime" not in source
    assert "REGISTRY_ALLOWLIST = " + "runtime" not in source


def test_detectors_cover_direct_bypasses_across_languages() -> None:
    fixtures = {
        "rust_helper": 'ls.fetch_index_chart("001", "D", start, end).await',
        "u16_index_helper": 'ls.fetch_overseas_index_series("SPI@SPX", "1d", 500).await',
        "u16_index_proxy": 'fetchCoreLSPayload(d, c, "/api/ls/overseas-index-series/SPX")',
        "rust_raw_tr": 'send_coordinated(&body, "t8429", lane, cursor, unit, cont).await',
        "go_raw_tr": "tr := `t8429`",
        "go_proxy": 'fetchCoreLSPayload(d, c, "/api/ls/index-chart/001")',
        "ts_proxy": "apiGet(`/api/ls/overseas-index/${code}`)",
        "python_kis": 'ka._url_fetch("/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice", tr, "", params)',
        "kis_bond_tr": 'trID := "FHKBJ773701C0"',
        "go_toss": 'path := "/api/v1/market-indicators/" + symbol + "/candles"',
        "python_yfinance": 'frame = yf.download(symbol, period="1y")',
        "python_yfinance_ticker": 'ticker = yfinance.Ticker(symbol)\nframe = ticker.history(period="1y")',
        "python_yfinance_import": 'from yfinance import download',
        "python_alpha": 'response = _make_api_request("TIME_SERIES_DAILY_ADJUSTED", params)',
        "retired_cache": 'client.get("/api/cache/candles")',
    }
    for label, source in fixtures.items():
        assert _markers(source), f"detector missed {label}"
    assert _file_classification(Path("CHANGELOG.md")) == "documentation"
    assert _file_classification(Path("tests/fixture.json")) == "test_fixture"
    assert _file_classification(Path("runtime/generated_adapter.go")) == "generated"
    assert _file_classification(Path("third_party/vendor/client.py")) == "vendor"
    assert _file_classification(Path("runtime/config.yaml")) is None
    assert _file_classification(Path("bin/extensionless-launcher")) is None




def test_m2_n17_fixture_exceptions_remain_exact_and_test_owned() -> None:
    fixture = Path("apps/open-trading-api/api-gateway-go/handlers/testdata/n17-expired-overseas.json")
    raw = (ROOT / fixture).read_text(encoding="utf-8")
    payload = json.loads(raw, parse_float=str)
    assert payload["current_bar_state"] == "missing_retryable"
    assert payload["current_bar_ts"] is None
    for relative in (fixture,):
        assert "ls_history_identifier" in _markers((ROOT / relative).read_text(encoding="utf-8"))
        assert _file_classification(relative) == "test_fixture"
        assert _file_classification(relative.with_name("other" + relative.suffix)) is None
    for consumer in (
        "apps/open-trading-api/api-gateway-go/handlers/market_overseas_chart_absolute_test.go",
        "apps/open-trading-api/strategy_builder/frontend/src/lib/api/overseas-market-cache-authority.test.ts",
    ):
        assert fixture.name in (ROOT / consumer).read_text(encoding="utf-8")


def test_repo_scanner_rejects_empty_and_unallowlisted_synthetic_sources(tmp_path, monkeypatch) -> None:
    # Run the actual repository walk and exact-set assertion on an isolated
    # tree. A zero-hit scan must fail through stale_allowlist, not pass vacuously.
    monkeypatch.setitem(globals(), "ROOT", tmp_path)
    monkeypatch.setitem(globals(), "TRANSPORT_ALLOWLIST", {
        "runtime/allowed.rs": Allowance("synthetic owner", "scanner boundary fixture"),
    })
    monkeypatch.setitem(globals(), "REGISTRY_ALLOWLIST", {})
    allowed = tmp_path / "runtime/allowed.rs"
    allowed.parent.mkdir(parents=True)
    allowed.write_text('let tr = "g3204";', encoding="utf-8")
    test_e5_historical_sources_have_repo_wide_exact_allowlists()
    allowed.write_text("let unrelated = 1;", encoding="utf-8")
    with pytest.raises(AssertionError, match="stale_allowlist"):
        test_e5_historical_sources_have_repo_wide_exact_allowlists()
    assert _repo_matches()[0] == {}
    allowed.write_text('let tr = "g3204";', encoding="utf-8")
    for relative in (
        "runtime/nested/c0_tests.rs",
        "apps/open-trading-api/core-engine-rust/src/us_candle_update/other_c0_tests.rs",
        "apps/open-trading-api/core-engine-rust/src/series_ledger_store/other.rs",
        "runtime/nested/tests.rs",
        "apps/open-trading-api/api-gateway-go/handlers/testdata/other.json",
        "runtime/nested/n17-expired-overseas.json",
        "bin/extensionless-history",
    ):
        rogue = tmp_path / relative
        rogue.parent.mkdir(parents=True, exist_ok=True)
        rogue.write_text('let tr = "g3204";', encoding="utf-8")
        with pytest.raises(AssertionError, match="unallowlisted"):
            test_e5_historical_sources_have_repo_wide_exact_allowlists()
        runtime, _ = _repo_matches()
        assert runtime.keys() - TRANSPORT_ALLOWLIST.keys() == {relative}
        assert runtime[relative] == {"ls_history_identifier"}
        rogue.unlink()


def test_e3_consumer_bypasses_and_dead_price_adapters_stay_removed() -> None:
    core_routes = (ROOT / "apps/open-trading-api/core-engine-rust/src/main.rs").read_text()
    ls_handlers = (ROOT / "apps/open-trading-api/core-engine-rust/src/ls_api.rs").read_text()
    alpha_aggregate = (
        ROOT / "apps/tradingagents/tradingagents/dataflows/alpha_vantage.py"
    ).read_text()
    for route in ("/api/ls/index-minute/", "/api/ls/index-chart/", "/api/ls/overseas-index/"):
        assert route not in core_routes
    for handler in ("ls_index_minute", "ls_index_chart", "ls_overseas_index"):
        assert handler not in ls_handlers
    for removed in ("alpha_vantage_stock.py", "alpha_vantage_indicator.py"):
        assert not (
            ROOT / "apps/tradingagents/tradingagents/dataflows" / removed
        ).exists()
        assert removed.removesuffix(".py") not in alpha_aggregate




def test_cal0a_fixture_exceptions_remain_exact_and_test_owned() -> None:
    fixture = Path("apps/open-trading-api/contracts/fixtures/market-calendar/weekend-rule-parity.json")
    assert _file_classification(fixture) == "test_fixture"
    assert _file_classification(fixture.with_name("other-weekend-rule-parity.json")) is None






def test_split_p4b_ax_and_rust_backtest_are_removed():
    base = ROOT / "apps/open-trading-api/core-engine-rust/src"
    for relative in ("ax_after_extension.rs", "ax_after_extension", "backtest_api.rs", "backtester"):
        path = base / relative
        assert not path.is_file() and not list(path.glob("*.rs")), relative
    for path in base.rglob("*.rs"):
        source = path.read_text(encoding="utf-8")
        for forbidden in ("ax_after_extension::", "mod ax_after_extension;", "backtester::", "backtest_api::", "AfterExtendedRegular"):
            assert forbidden not in source, (path, forbidden)
    main = (base / "main.rs").read_text(encoding="utf-8")
    for route in ("/api/backtest/", "/api/candles/", "/api/us-candles/", "/internal/candles/ingestion/", "/internal/candle-ingestion/"):
        assert not re.search(r'\.route\(\s*"' + re.escape(route), main), route
    for route in ("/api/history-cache", "/api/orders/execute", "/api/auto-trading/jobs", "/api/ls/overseas/candles/:symbol"):
        assert '"' + route + '"' in main, route
    display = (base / "session_display_candle.rs").read_text(encoding="utf-8")
    for kind in ("ProviderUnsettled", "OwnFeedAggregate", "QuoteSeed"):
        assert kind in display
    assert "impl From<" not in display and "impl Into<" not in display


def test_split_p3m1_order_account_paths_do_not_use_candle_storage() -> None:
    engine = ROOT / "apps/open-trading-api/core-engine-rust"
    for name in ("fill_runtime.rs", "gateway.rs"):
        source = (engine / "src/watch_bot" / name).read_text(encoding="utf-8")
        runtime = source.split("#[cfg(test)]", 1)[0]
        assert "crate::candle::" not in runtime
        assert "candle_store" not in runtime and "historical_reader" not in runtime
        assert normalize_source('crate::candle_time::kst_naive_to_epoch(', language="rust") in normalize_source(source, language="rust")
    utility = (engine / "src/candle_time.rs").read_text(encoding="utf-8")
    assert "pub fn kst_naive_to_epoch(" in utility
    assert "candle_store" not in utility and "historical_reader" not in utility
    gateway = ROOT / "apps/open-trading-api/api-gateway-go/handlers"
    display = (gateway / "projection_display.go").read_text(encoding="utf-8")
    last_known = (gateway / "last_known_prices.go").read_text(encoding="utf-8")
    pricing = (gateway / "pricing.go").read_text(encoding="utf-8")
    close_cache = (gateway / "projection_close_cache.go").read_text(encoding="utf-8")
    assert '"/api/history-cache"' in display
    assert normalize_source('return cachedLastKnownDailyCloseDTO(ctx,') in normalize_source(last_known)
    assert "cache.confirmed(ctx," in last_known
    confirmed = close_cache.split("func (cache *projectionCloseCache) confirmed(", 1)[1]
    assert "projectionConfirmedClose(ctx," in confirmed
    search = display.split("func projectionConfirmedClose(", 1)[1].split("func projectionPreviousClose(", 1)[0]
    assert "projectionDailyHistory(ctx," in search
    previous = display.split("func projectionPreviousClose(", 1)[1]
    assert normalize_source('deps.projectionCloses.previous(ctx,') in normalize_source(previous)
    cached_previous = close_cache.split("func (cache *projectionCloseCache) previous(", 1)[1].split("func (cache *projectionCloseCache) confirmed(", 1)[0]
    assert "cache.confirmed(ctx," in cached_previous
    assert "cachedLastKnownDailyCloseDTO(ctx," in display
    assert "projectionDisplayPrice(" in pricing
    assert "projectionPreviousClose(ctx," in pricing
    # Cover the complete display/last-known consumers, including the close
    # cache: cache misses must still use the core's confirmed history only.
    for source in (display, last_known, pricing, close_cache):
        for forbidden in ("candle_store", "historical_reader",
                          "fetchDailyChartFromStore(", "fetchOverseasChart(",
                          "HistoricalProductMarket", "CandleBatchReader",
                          '"/api/candles/', '"/api/ls/overseas/candles',
                          '"/api/cache/candles'):
            assert forbidden not in source


def test_p3k2_chart_consumers_have_zero_candle_repository_calls():
    shared = (ROOT / "apps/open-trading-api/api-gateway-go/handlers/market_chart_series.go").read_text()
    assert '"/api/history-cache"' in shared
    for path, allowance in WTS_CHART_CACHE_CONSUMERS.items():
        assert allowance.owner and allowance.reason
        source = (ROOT / path).read_text()
        assert "fetchChartCache(" in source or '"/api/history-cache"' in source or "serveChartSeries(ctx, d, input, now)" in source
        for forbidden in ("fetchCoreCandlePayload(", "/api/candles/", "os.Open(", "bufio.NewScanner("):
            assert forbidden not in source, (path, forbidden)
    minute = (ROOT / "apps/open-trading-api/api-gateway-go/handlers/market_minute_candles.go").read_text()
    assert "readUSCacheMinuteCandlesContext(" in minute
    assert "readUSStoreMinuteCandles" not in minute
    assert '"candle-store"' not in minute
