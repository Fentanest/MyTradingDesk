#!/usr/bin/env python3
"""Regenerate Track 9 outputs and reject any scoped repository drift.

The expected output manifest is deliberately hard-coded below. Building an
allowlist from the current glob result was rejected because a newly generated
or stale file would then approve itself. Globs are used only to collect the
actual output set for comparison with that fixed manifest.

The deleted nested OpenAPI artifact has no tracked baseline. It is generated
twice under ``apps/open-trading-api/.pytest_cache`` and compared byte-for-byte;
creating ``apps/open-trading-api/docs/openapi.yaml`` remains a failure.
"""

from __future__ import annotations

import os
import re
import subprocess
import sys
import tempfile
from datetime import date, datetime, time, timedelta
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

REPO_ROOT = Path(__file__).resolve().parents[1]
OPEN_API_ROOT = REPO_ROOT / "apps/open-trading-api"
DEFAULT_OPENAPI_OUTPUT = OPEN_API_ROOT / "docs/openapi.yaml"

GO_GENERATION_SPECS = (
    ("domestic_stock", "quote"),
    ("overseas_stock", "quote"),
    ("domestic_bond", "quote"),
    ("domestic_futureoption", "quote"),
    ("overseas_futureoption", "quote"),
    ("elw", "quote"),
    ("etfetn", "quote"),
    ("domestic_stock", "account"),
    ("overseas_stock", "account"),
    ("domestic_bond", "account"),
    ("domestic_futureoption", "account"),
    ("overseas_futureoption", "account"),
    ("domestic_stock", "order"),
    ("overseas_stock", "order"),
    ("domestic_bond", "order"),
    ("domestic_futureoption", "order"),
    ("overseas_futureoption", "order"),
)

# Repository-relative, file-level allowlist. Do not replace with directory
# paths, wildcard pathspecs, or values discovered from the working tree.
EXPECTED_GENERATED_PATHS = (
    "apps/open-trading-api/ls-market-feed/generated/domestic-session-contract.json",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/domestic-session-contract.json",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/kis-us-reservation-contract.json",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/us-broker-order-window-contract.json",
    "apps/open-trading-api/contracts/generated/intraday-evidence-policy-v1.json",
    "apps/open-trading-api/core-engine-rust/src/generated_intraday_bundle.rs",
    "apps/open-trading-api/api-gateway-go/intraday/generated_bundle.go",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/intraday-evidence/intraday-evidence-v1.schema.json",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/intraday-evidence/us-session-contract.json",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/intraday-evidence/policy-v1.json",
    "apps/open-trading-api/tr_registry.json",
    "apps/open-trading-api/api-gateway-go/handlers/generated_kis_us_order_tr.json",
    "apps/open-trading-api/core-engine-rust/src/generated_kis_us_order_tr.json",
    "apps/open-trading-api/api-gateway-go/handlers/generated_kis_domestic_order_tr.json",
    "apps/open-trading-api/order-guard-go/generated_kis_domestic_order_tr.json",
    "apps/open-trading-api/core-engine-rust/src/generated_kis_domestic_order_tr.json",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_bond_account.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_bond_order.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_bond_quote.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_futureoption_account.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_futureoption_order.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_futureoption_quote.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_stock_account.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_stock_order.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_domestic_stock_quote.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_elw_quote.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_etfetn_quote.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_overseas_futureoption_account.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_overseas_futureoption_order.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_overseas_futureoption_quote.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_overseas_stock_account.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_overseas_stock_order.go",
    "apps/open-trading-api/api-gateway-go/handlers/generated_overseas_stock_quote.go",
    "apps/open-trading-api/core-engine-rust/src/ws_generated.rs",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/base.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticBondAccount.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticBondOrder.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticBondQuote.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticFutureoptionAccount.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticFutureoptionOrder.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticFutureoptionQuote.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticStockAccount.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticStockOrder.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/domesticStockQuote.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/elwQuote.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/etfetnQuote.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/index.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/overseasFutureoptionAccount.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/overseasFutureoptionOrder.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/overseasFutureoptionQuote.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/overseasStockAccount.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/overseasStockOrder.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/lib/api/generated/overseasStockQuote.ts",

    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/api/client-core.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/api/common-types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/api/n7s9-lrh-core.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/api/operator-ops.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/api/symbol-types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/api/workspace-types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/cache/session-cache.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/design/gateway-landing.css",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/design/primitives.css",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/design/strategy-flow-editor.css",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/design/tailwind-bridge.css",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/design/tokens.css",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/design/tokens.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-ds-theme.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-focus-trap.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-listbox-navigation.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-mounted.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-outside-click.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-page-visibility.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/hooks/use-visible-polling.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/nav/GlobalNavRail.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/nav/services.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/algorithmGraph.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/api-types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/builder-shared.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/builder-types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/condition-group.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/condition-metadata.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/constants.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/file-types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/fixtures/scope-counterexample.yaml",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/importError.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/movingAverageValidation.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/param-ref-cases.json",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/param-reference-fixture.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/paramLabels.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/resolveParamRef.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/riskValidation.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/runtimeSupport.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/strategy-timeframes.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlImporter.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlNormalization.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy/yamlSerializer.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/BooleanBracketGroup.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/IngredientsTray.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/StandingProtectionBar.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/StrategyFlowEditor.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/TokenConditionComposer.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/boolean-brackets.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/flow-model.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/risk-sizing-helpers.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/token-composer.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/strategy-editor/types.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/ui/icons.tsx",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/abort-signal.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/desk-format.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/korean-particles.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/listener-hub.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/market-sessions.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/runtime-guards.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/safe-crypto.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/service-links.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/technical-indicators.ts",
    "apps/open-trading-api/strategy_builder/frontend/src/generated/frontend-shared/utils/zoned-time.ts",
)


SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from _mtd_common.generated_drift import (  # noqa: E402
    ContractError,
    require,
    require_boolean,
    require_integer,
    require_list,
    require_object,
    require_string,
    validate_boundary_window as _validate_boundary_window,
    validate_us_minute_daytime_inclusion_contract as _validate_us_minute_daytime_inclusion_contract,
    validate_us_minute_parity_contract as _validate_us_minute_parity_contract,
    validate_us_minute_sibling_contracts as _validate_us_minute_sibling_contracts,
    validate_window,
    run as _run,
    collect_actual_outputs as _collect_actual_outputs,
    validate_output_manifest as _validate_output_manifest,
    require_tools as _require_tools,
    snapshot_worktree as _snapshot_worktree,
    restore_worktree as _restore_worktree,
    regeneration_drift as _regeneration_drift,
    load_contract as _load_contract,
)


def load_contract(name: str) -> dict[str, Any]:
    return _load_contract(name, OPEN_API_ROOT, REPO_ROOT)


def validate_contracts() -> None:
    domestic = load_contract("domestic-session-contract.json")
    require_integer(domestic.get("version"), "domestic.version")
    require(domestic["version"] == 3, "domestic.version: effective selector v3여야 합니다")
    require_string(domestic.get("timezone"), "domestic.timezone")
    boundaries = require_object(domestic.get("boundaries"), "domestic.boundaries")
    require(bool(boundaries), "domestic.boundaries: 비어 있으면 안 됩니다")
    for name, second in boundaries.items():
        require_string(name, "domestic.boundaries key")
        require_integer(second, f"domestic.boundaries.{name}")
        require(0 <= second <= 86_400, f"domestic.boundaries.{name}: 하루 범위를 벗어났습니다")

    required_boundary_probes = require_list(
        domestic.get("required_boundary_probes"), "domestic.required_boundary_probes"
    )
    require(
        required_boundary_probes
        == [
            "nxt_main_open",
            "nxt_close_restriction_open",
            "nxt_after_order_open",
            "nxt_after_execution_open",
            "krx_after_open",
            "krx_after_close",
        ],
        "domestic.required_boundary_probes: 공통 및 KRX 애프터 경계 순서여야 합니다",
    )

    selector = require_object(domestic.get("effective_selector"), "domestic.effective_selector")
    require(selector.get("field") == "market_trading_date", "domestic selector field")
    require(selector.get("timezone") == "Asia/Seoul", "domestic selector timezone")
    rules = require_list(selector.get("rules"), "domestic.effective_selector.rules")
    require(len(rules) == 1, "domestic selector must have one cutover")
    require(require_object(rules[0], "domestic selector rule").get("effective_from") == "2026-09-14", "domestic effective date")

    def validate_boundary_window(value: Any, where: str, label_keys: tuple[str, ...]) -> None:
        _validate_boundary_window(value, where, label_keys, boundaries)

    official = require_object(domestic.get("official_windows"), "domestic.official_windows")
    for venue in ("krx", "nxt"):
        for index, window in enumerate(
            require_list(official.get(venue), f"domestic.official_windows.{venue}")
        ):
            validate_boundary_window(
                window,
                f"domestic.official_windows.{venue}[{index}]",
                ("code", "activity"),
            )

    projections = require_object(domestic.get("projections"), "domestic.projections")
    venues = require_object(
        projections.get("venue_phase_windows"), "domestic.projections.venue_phase_windows"
    )
    for venue in ("krx", "nxt"):
        for index, window in enumerate(
            require_list(venues.get(venue), f"domestic.projections.venue_phase_windows.{venue}")
        ):
            validate_boundary_window(
                window,
                f"domestic.projections.venue_phase_windows.{venue}[{index}]",
                ("phase",),
            )
    validate_boundary_window(
        projections.get("krx_pre_offhours_window"),
        "domestic.projections.krx_pre_offhours_window",
        (),
    )
    for index, value in enumerate(
        require_list(projections.get("desk_windows"), "domestic.projections.desk_windows")
    ):
        validate_boundary_window(
            value,
            f"domestic.projections.desk_windows[{index}]",
            ("code", "label"),
        )
        window = require_object(value, f"domestic.projections.desk_windows[{index}]")
        for key in (
            "regular_open",
            "nxt_open",
            "single_price",
            "tradeable",
            "order_entry_only",
            "execution_open",
        ):
            require_boolean(window.get(key), f"domestic.projections.desk_windows[{index}].{key}")

    us = load_contract("us-session-contract.json")
    require_integer(us.get("version"), "us.version")
    require_string(us.get("timezone"), "us.timezone")
    for index, window in enumerate(require_list(us.get("windows"), "us.windows")):
        validate_window(
            window,
            f"us.windows[{index}]",
            start_key="start_min",
            end_key="end_min",
            upper_bound=1_440,
            label_keys=("code", "label"),
        )
    for index, value in enumerate(require_list(us.get("cases"), "us.cases")):
        case = require_object(value, f"us.cases[{index}]")
        for key in ("why", "instant", "et", "code", "trading_date"):
            require_string(case.get(key), f"us.cases[{index}].{key}")
        require_boolean(case.get("open"), f"us.cases[{index}].open")

    # 브로커 주문창은 시장 세션과 **다른 축**이라 별도 형제 계약 파일이 정본이다.
    # (kis-us-reservation-contract.json 과 같은 패턴.)
    broker = load_contract("us-broker-order-window-contract.json")
    require_integer(broker.get("version"), "broker.version")
    require(broker["version"] == 1, "broker.version: 1이어야 합니다")
    require_string(broker.get("timezone"), "broker.timezone")
    require(broker["timezone"] == "America/New_York", "broker.timezone: America/New_York")
    require(
        broker.get("extends") == "us-session-contract.json",
        "broker.extends: us-session-contract.json",
    )
    broker_windows = require_object(
        broker.get("broker_order_windows"), "broker.broker_order_windows"
    )
    require(
        set(broker_windows) == {"kiwoom", "kis", "toss", "ls"},
        "broker.broker_order_windows: kiwoom/kis/toss/ls 네 브로커여야 합니다",
    )
    policy_keys = {
        "source",
        "daytime_enabled",
        "daytime_start_et_min",
        "daytime_start_kst_min",
        "daytime_end_et_min",
        "premarket_enabled",
        "regular_enabled",
        "after_enabled",
        "after_end_et_min",
        "after_end_kst_min",
        "order_date_rollover",
    }
    nullable_minutes = (
        "daytime_start_et_min",
        "daytime_start_kst_min",
        "daytime_end_et_min",
        "after_end_et_min",
        "after_end_kst_min",
    )
    for provider, value in broker_windows.items():
        where = f"broker.broker_order_windows.{provider}"
        policy = require_object(value, where)
        require(set(policy) == policy_keys, f"{where}: 필드 집합이 계약과 다릅니다")
        require_string(policy.get("source"), f"{where}.source")
        for key in ("daytime_enabled", "premarket_enabled", "regular_enabled", "after_enabled"):
            require_boolean(policy.get(key), f"{where}.{key}")
        for key in nullable_minutes:
            minute = policy.get(key)
            require(
                minute is None
                or (isinstance(minute, int) and not isinstance(minute, bool) and 0 <= minute < 1_440),
                f"{where}.{key}: null 또는 0~1439 분이어야 합니다",
            )
        if policy["daytime_enabled"]:
            require(
                isinstance(policy.get("daytime_start_et_min"), int)
                and isinstance(policy.get("daytime_end_et_min"), int),
                f"{where}: daytime_enabled 면 시작·종료가 필요합니다",
            )
        else:
            require(
                policy.get("daytime_start_et_min") is None
                and policy.get("daytime_end_et_min") is None,
                f"{where}: daytime 미지원이면 시작·종료는 null 이어야 합니다",
            )
        rollover = require_object(policy.get("order_date_rollover"), f"{where}.order_date_rollover")
        require(
            set(rollover)
            == {
                "mode",
                "rollover_et_min",
                "effective_from",
                "legacy_mode",
                "legacy_rollover_et_min",
            },
            f"{where}.order_date_rollover: 필드 집합이 계약과 다릅니다",
        )
        require(
            rollover.get("mode") in ("et_minute", "et_date"),
            f"{where}.order_date_rollover.mode: et_minute|et_date",
        )
        if rollover["mode"] == "et_minute":
            minute = rollover.get("rollover_et_min")
            require(
                isinstance(minute, int) and not isinstance(minute, bool) and 0 <= minute < 1_440,
                f"{where}.order_date_rollover.rollover_et_min: 0~1439 분이어야 합니다",
            )
        else:
            require(
                rollover.get("rollover_et_min") is None,
                f"{where}.order_date_rollover.rollover_et_min: et_date 면 null",
            )
        effective_from = rollover.get("effective_from")
        legacy_mode = rollover.get("legacy_mode")
        legacy_minute = rollover.get("legacy_rollover_et_min")
        if effective_from is None:
            require(
                legacy_mode is None and legacy_minute is None,
                f"{where}.order_date_rollover: effective_from 이 null 이면 legacy_* 도 null",
            )
        else:
            require(
                isinstance(effective_from, str)
                and re.fullmatch(r"\d{4}-\d{2}-\d{2}", effective_from) is not None,
                f"{where}.order_date_rollover.effective_from: YYYY-MM-DD 문자열이어야 합니다",
            )
            require(
                legacy_mode in ("et_minute", "et_date"),
                f"{where}.order_date_rollover.legacy_mode: et_minute|et_date",
            )
            if legacy_mode == "et_minute":
                require(
                    isinstance(legacy_minute, int)
                    and not isinstance(legacy_minute, bool)
                    and 0 <= legacy_minute < 1_440,
                    f"{where}.order_date_rollover.legacy_rollover_et_min: 0~1439 분이어야 합니다",
                )
            else:
                require(
                    legacy_minute is None,
                    f"{where}.order_date_rollover.legacy_rollover_et_min: et_date 면 null",
                )
    for index, value in enumerate(
        require_list(broker.get("broker_order_cases"), "broker.broker_order_cases")
    ):
        where = f"broker.broker_order_cases[{index}]"
        case = require_object(value, where)
        for key in ("why", "provider", "instant", "phase", "order_date"):
            require_string(case.get(key), f"{where}.{key}")
        require_boolean(case.get("open"), f"{where}.open")
        require(case["provider"] in broker_windows, f"{where}.provider: 미등록 브로커")
        require(
            case["phase"] in ("closed", "daytime", "premarket", "regular", "after"),
            f"{where}.phase: 알 수 없는 세션 코드",
        )
        require(
            len(case["instant"]) >= 20 and case["instant"][10] == "T",
            f"{where}.instant: RFC3339 시각이어야 합니다",
        )

    # US 일봉 저장·확정 경계 공용 계약(WTS·BT 바이트 동일). cases 16건을
    # America/New_York 벽시계로 교차 계산해 계약 숫자가 실제 정산 경계와 같은지
    # 검증한다 — 표만 보고 표를 검증하지 않는다.
    settlement = load_contract("us-daily-settlement-contract.json")
    require_integer(settlement.get("version"), "settlement.version")
    require(settlement["version"] == 1, "settlement.version: 1이어야 합니다")
    require(
        settlement.get("timezone") == "America/New_York",
        "settlement.timezone: America/New_York",
    )
    require(
        settlement.get("extends") == "us-session-contract.json",
        "settlement.extends: us-session-contract.json",
    )
    require(settlement.get("provider") == "LS", "settlement.provider: LS")
    require(settlement.get("tr") == "g3204", "settlement.tr: g3204")
    require(settlement.get("market") == "us", "settlement.market: us")
    require(settlement.get("asset_class") == "equity", "settlement.asset_class: equity")
    require(
        settlement.get("periods") == ["D", "W", "M", "Y"],
        "settlement.periods: D/W/M/Y",
    )
    policy = require_object(
        settlement.get("us_equity_daily_storage_settlement"),
        "settlement.us_equity_daily_storage_settlement",
    )
    require(policy.get("mode") == "next_weekday_et_hhmm", "settlement.mode")
    require(policy.get("hour") == 9 and policy.get("minute") == 30, "settlement.hour/minute")
    require(policy.get("et_minute_of_day") == 570, "settlement.et_minute_of_day")
    require(policy.get("et_wall_clock") == "09:30:00", "settlement.et_wall_clock")
    require(policy.get("calendar_independent") is True, "settlement.calendar_independent")
    recovery = require_object(
        policy.get("holiday_unsettled_recovery"),
        "settlement.holiday_unsettled_recovery",
    )
    for key in ("bt", "wts"):
        require_string(recovery.get(key), f"settlement.holiday_unsettled_recovery.{key}")

    ny = ZoneInfo("America/New_York")

    def next_weekday(value: date) -> date:
        return value + timedelta(days={0: 1, 1: 1, 2: 1, 3: 1, 4: 3, 5: 2, 6: 1}[value.weekday()])

    def bucket_end(value: date, period: str) -> date:
        if period == "D":
            return value
        if period == "W":
            return value - timedelta(days=value.weekday()) + timedelta(days=4)
        if period == "M":
            first_next = (value.replace(day=1) + timedelta(days=32)).replace(day=1)
            last = first_next - timedelta(days=1)
        elif period == "Y":
            last = date(value.year, 12, 31)
        else:
            raise ContractError(f"settlement: 알 수 없는 period {period!r}")
        while last.weekday() >= 5:
            last -= timedelta(days=1)
        return last

    cases = require_list(settlement.get("cases"), "settlement.cases")
    require(len(cases) == 16, "settlement.cases: 16건이어야 합니다")
    seen_ids: set[str] = set()
    for index, value in enumerate(cases):
        where = f"settlement.cases[{index}]"
        case = require_object(value, where)
        for key in (
            "id", "bar_date", "period", "bucket_end",
            "settled_at_et", "received_at_et",
        ):
            require_string(case.get(key), f"{where}.{key}")
        for key in ("settled_at_ts", "received_at_ts"):
            require_integer(case.get(key), f"{where}.{key}")
        require_boolean(case.get("settled"), f"{where}.settled")
        require(case["id"] not in seen_ids, f"{where}.id: 중복 {case['id']!r}")
        seen_ids.add(case["id"])
        require(case["period"] in ("D", "W", "M", "Y"), f"{where}.period")
        bar_date = date.fromisoformat(case["bar_date"])
        expected_bucket_end = bucket_end(bar_date, case["period"])
        require(
            expected_bucket_end.isoformat() == case["bucket_end"],
            f"{where}.bucket_end: {expected_bucket_end.isoformat()} 이어야 합니다",
        )
        settled_local = datetime.combine(next_weekday(expected_bucket_end), time(9, 30), tzinfo=ny)
        require(
            int(settled_local.timestamp()) == case["settled_at_ts"],
            f"{where}.settled_at_ts: {int(settled_local.timestamp())} 이어야 합니다",
        )
        require(
            settled_local.isoformat(timespec="seconds") == case["settled_at_et"],
            f"{where}.settled_at_et: {settled_local.isoformat(timespec='seconds')} 이어야 합니다",
        )
        received_local = datetime.fromisoformat(case["received_at_et"])
        require(
            int(received_local.timestamp()) == case["received_at_ts"],
            f"{where}.received_at_ts: received_at_et 와 다릅니다",
        )
        require(
            (case["received_at_ts"] >= case["settled_at_ts"]) == case["settled"],
            f"{where}.settled: 수신 시각과 settled 플래그가 다릅니다",
        )

    market = load_contract("ls-market-event-contract.json")
    require_integer(market.get("version"), "market.version")
    redis = require_object(market.get("redis"), "market.redis")
    for key in (
        "trade_channel_pattern",
        "subscription_status_channel",
        "subscription_status_key_pattern",
    ):
        require_string(redis.get(key), f"market.redis.{key}")
    require(
        "{symbol}" in redis["trade_channel_pattern"],
        "market.redis.trade_channel_pattern: {symbol} 필요",
    )
    require(
        all(
            token in redis["subscription_status_key_pattern"]
            for token in ("{tr_cd}", "{symbol}")
        ),
        "market.redis.subscription_status_key_pattern: {tr_cd}/{symbol} 필요",
    )
    events = require_object(market.get("events"), "market.events")
    for name, kind, symbol_field in (
        ("trade", "trade", "shcode"),
        ("subscription_ack", "subscription_ack", "symbol"),
        ("subscription_reject", "subscription_reject", "symbol"),
    ):
        event = require_object(events.get(name), f"market.events.{name}")
        require(
            event.get("kind") == kind,
            f"market.events.{name}.kind={kind!r} 이어야 합니다",
        )
        require(
            event.get("symbol_field") == symbol_field,
            f"market.events.{name}.symbol_field={symbol_field!r} 이어야 합니다",
        )
        if name != "trade":
            required_fields = require_list(
                event.get("required_fields"), f"market.events.{name}.required_fields"
            )
            require(
                required_fields == ["tr_cd", "response_code", "observed_at"],
                f"market.events.{name}.required_fields: ACK/reject 진단 필드가 달라졌습니다",
            )
    observer = require_object(market.get("nasdaq_observer"), "market.nasdaq_observer")
    for key in ("main_manifest", "shadow_manifest", "trade_tr"):
        require_string(observer.get(key), f"market.nasdaq_observer.{key}")
    require(
        observer["trade_tr"] == "GSC", "market.nasdaq_observer.trade_tr: GSC여야 합니다"
    )
    require(
        "expected_symbols" not in observer,
        "market.nasdaq_observer.expected_symbols: 하드코딩 티커는 제거되어야 합니다",
    )
    required_exchanges = require_list(
        observer.get("required_listing_exchanges"),
        "market.nasdaq_observer.required_listing_exchanges",
    )
    require(
        required_exchanges == ["NASDAQ", "NYSE", "NYSE_ARCA"],
        "market.nasdaq_observer.required_listing_exchanges: 공식 상장소 3종이어야 합니다",
    )
    terminal = require_list(
        observer.get("terminal_states"), "market.nasdaq_observer.terminal_states"
    )
    require(
        terminal == ["captured", "explicit_reject"],
        "market.nasdaq_observer.terminal_states: capture/reject만 허용합니다",
    )

    routing_raw = (OPEN_API_ROOT / "contracts/order-session-routing-contract.json").read_text(
        encoding="utf-8"
    )
    require(
        re.search(r"[\uac00-\ud7a3\u1100-\u11ff\u3130-\u318f]", routing_raw) is None,
        "order-session-routing-contract.json: 한글 문자열 0바이트 원칙 위반",
    )
    require(
        re.search(r"\b\d{1,2}:\d{2}\b", routing_raw) is None,
        "order-session-routing-contract.json: 시각 숫자(HH:MM) 0바이트 원칙 위반",
    )
    routing = load_contract("order-session-routing-contract.json")
    require_integer(routing.get("version"), "routing.version")
    require(routing["version"] == 1, "routing.version: 1이어야 합니다")
    extends = require_list(routing.get("extends"), "routing.extends")
    require(
        extends
        == [
            "domestic-session-contract.json",
            "us-session-contract.json",
            "us-broker-order-window-contract.json",
        ],
        "routing.extends: domestic/us/us-broker 계약 3종이어야 합니다",
    )
    for parent in extends:
        require_string(parent, "routing.extends[]")
        require(
            (OPEN_API_ROOT / "contracts" / parent).is_file(),
            f"routing.extends: 참조 파일이 없습니다: {parent}",
        )

    domestic_routing = require_object(
        routing.get("domestic_routing"), "routing.domestic_routing"
    )
    for key in (
        "brokers",
        "axis_states",
        "requested_venues",
        "intents",
        "krx_continuous_phases",
        "krx_offhours_phases",
        "nxt_open_phases",
    ):
        items = require_list(domestic_routing.get(key), f"routing.domestic_routing.{key}")
        for idx, item in enumerate(items):
            if key == "requested_venues" and item == "":
                continue
            require_string(item, f"routing.domestic_routing.{key}[{idx}]")
    require(
        set(domestic_routing["brokers"]) == {"kis", "kiwoom", "ls", "toss"},
        "routing.domestic_routing.brokers: kis/kiwoom/ls/toss",
    )
    require(
        set(domestic_routing["axis_states"]) == {"KnownOpen", "KnownClosed", "Unknown"},
        "routing.domestic_routing.axis_states: KnownOpen/KnownClosed/Unknown",
    )
    require(
        set(domestic_routing["requested_venues"]) == {"", "KRX", "NXT", "SOR"},
        "routing.domestic_routing.requested_venues: '', KRX, NXT, SOR",
    )

    valid_krx_phases = (
        {w["phase"] for w in venues["krx"]}
        | {selector["legacy_overrides"]["krx_phase"]["phase"]}
        | {"pre_offhours_close"}
    )
    valid_nxt_phases = {w["phase"] for w in venues["nxt"]}
    for phase in (
        domestic_routing["krx_continuous_phases"] + domestic_routing["krx_offhours_phases"]
    ):
        require(
            phase in valid_krx_phases,
            f"routing.domestic_routing: 알 수 없는 KRX phase {phase!r}",
        )
    for phase in domestic_routing["nxt_open_phases"]:
        require(
            phase in valid_nxt_phases,
            f"routing.domestic_routing: 알 수 없는 NXT phase {phase!r}",
        )
    sor_phases = require_object(
        domestic_routing.get("sor_required_phases"),
        "routing.domestic_routing.sor_required_phases",
    )
    require(
        sor_phases.get("krx") in valid_krx_phases and sor_phases.get("nxt") in valid_nxt_phases,
        "routing.domestic_routing.sor_required_phases: 유효한 krx/nxt phase여야 합니다",
    )
    broker_codes = require_object(
        domestic_routing.get("broker_codes"), "routing.domestic_routing.broker_codes"
    )
    require(
        set(broker_codes) == set(domestic_routing["brokers"]),
        "routing.domestic_routing.broker_codes: brokers 집합과 일치해야 합니다",
    )

    allowlist = require_object(
        routing.get("execution_window_allowlist"), "routing.execution_window_allowlist"
    )
    valid_kr_windows = {
        "krx": {w["code"] for w in official["krx"]}
        | {selector["legacy_overrides"]["krx_window"]["code"]},
        "nxt": {w["code"] for w in official["nxt"]},
    }
    kr_allowlist = require_object(allowlist.get("kr"), "routing.execution_window_allowlist.kr")
    require(
        set(kr_allowlist) == {"kis", "kiwoom", "ls", "toss"},
        "routing.execution_window_allowlist.kr: kis/kiwoom/ls/toss",
    )
    for bname, bval in kr_allowlist.items():
        where = f"routing.execution_window_allowlist.kr.{bname}"
        bobj = require_object(bval, where)
        for idx, code in enumerate(require_list(bobj.get("continuous_codes"), f"{where}.continuous_codes")):
            require_string(code, f"{where}.continuous_codes[{idx}]")
        cont_windows = require_object(
            bobj.get("continuous_windows"), f"{where}.continuous_windows"
        )
        require(set(cont_windows) == {"krx", "nxt"}, f"{where}.continuous_windows: krx/nxt")
        for axis in ("krx", "nxt"):
            for idx, wcode in enumerate(
                require_list(cont_windows.get(axis), f"{where}.continuous_windows.{axis}")
            ):
                require_string(wcode, f"{where}.continuous_windows.{axis}[{idx}]")
                require(
                    wcode in valid_kr_windows[axis],
                    f"{where}.continuous_windows.{axis}: 없는 창 코드 {wcode!r}",
                )
        special = require_object(bobj.get("special_codes"), f"{where}.special_codes")
        for scode, sval in special.items():
            swhere = f"{where}.special_codes.{scode}"
            sobj = require_object(sval, swhere)
            axis = sobj.get("axis")
            require(axis in ("krx", "nxt"), f"{swhere}.axis: krx|nxt")
            for idx, wcode in enumerate(require_list(sobj.get("windows"), f"{swhere}.windows")):
                require_string(wcode, f"{swhere}.windows[{idx}]")
                require(
                    wcode in valid_kr_windows[axis],
                    f"{swhere}.windows: 없는 {axis} 창 코드 {wcode!r}",
                )

    valid_us_windows = {w["code"] for w in us["windows"]} | {
        "daytime_previous",
        "daytime_current",
    }
    us_allowlist = require_object(allowlist.get("us"), "routing.execution_window_allowlist.us")
    us_session_windows = require_object(
        us_allowlist.get("session_windows"),
        "routing.execution_window_allowlist.us.session_windows",
    )
    require(
        set(us_session_windows) == {"daytime", "non_daytime"},
        "routing.execution_window_allowlist.us.session_windows: daytime/non_daytime",
    )
    for skey, swindows in us_session_windows.items():
        for idx, wcode in enumerate(
            require_list(swindows, f"routing.execution_window_allowlist.us.session_windows.{skey}")
        ):
            require_string(wcode, f"routing.execution_window_allowlist.us.session_windows.{skey}[{idx}]")
            require(
                wcode in valid_us_windows,
                f"routing.execution_window_allowlist.us.session_windows.{skey}: 없는 US 창 코드 {wcode!r}",
            )
    if "broker_special_codes" in us_allowlist:
        us_special = require_object(
            us_allowlist.get("broker_special_codes"),
            "routing.execution_window_allowlist.us.broker_special_codes",
        )
        valid_brokers = set(domestic_routing["brokers"])
        for bname, bcodes in us_special.items():
            require(
                bname in valid_brokers,
                f"routing.execution_window_allowlist.us.broker_special_codes: 알 수 없는 브로커 {bname!r}",
            )
            bcodes_obj = require_object(
                bcodes, f"routing.execution_window_allowlist.us.broker_special_codes.{bname}"
            )
            for scode, swindows in bcodes_obj.items():
                require_string(
                    scode, f"routing.execution_window_allowlist.us.broker_special_codes.{bname}.key"
                )
                swhere = f"routing.execution_window_allowlist.us.broker_special_codes.{bname}.{scode}"
                for idx, wcode in enumerate(require_list(swindows, swhere)):
                    require_string(wcode, f"{swhere}[{idx}]")
                    require(
                        wcode in valid_us_windows,
                        f"{swhere}: 없는 US 창 코드 {wcode!r}",
                    )

    parity_cases = require_list(routing.get("parity_cases"), "routing.parity_cases")
    seen_parity_ids: set[str] = set()
    input_keys = {
        "broker",
        "krx_state",
        "krx_phase",
        "nxt_state",
        "nxt_phase",
        "krx_pre_offhours_active",
        "requested_venue",
        "intent",
    }
    expected_keys = {
        "allowed",
        "decision",
        "resolved_venue",
        "order_type_code",
        "zero_price",
        "gtp_allowed",
        "block_reason_code",
    }
    for index, value in enumerate(parity_cases):
        where = f"routing.parity_cases[{index}]"
        case = require_object(value, where)
        require_string(case.get("id"), f"{where}.id")
        require(case["id"] not in seen_parity_ids, f"{where}.id: 중복 {case['id']!r}")
        seen_parity_ids.add(case["id"])
        inp = require_object(case.get("input"), f"{where}.input")
        require(set(inp) == input_keys, f"{where}.input: 필드 집합이 계약과 다릅니다")
        for key in ("broker", "krx_state", "krx_phase", "nxt_state", "nxt_phase", "requested_venue", "intent"):
            require(isinstance(inp[key], str), f"{where}.input.{key}: string이어야 합니다")
        require_boolean(inp.get("krx_pre_offhours_active"), f"{where}.input.krx_pre_offhours_active")
        exp = require_object(case.get("expected"), f"{where}.expected")
        require(set(exp) == expected_keys, f"{where}.expected: 필드 집합이 계약과 다릅니다")
        for key in ("allowed", "zero_price", "gtp_allowed"):
            require_boolean(exp.get(key), f"{where}.expected.{key}")
        for key in ("decision", "resolved_venue", "order_type_code", "block_reason_code"):
            require(isinstance(exp[key], str), f"{where}.expected.{key}: string이어야 합니다")

    window_cases = require_list(
        routing.get("execution_window_parity_cases"), "routing.execution_window_parity_cases"
    )
    require(len(window_cases) > 0, "routing.execution_window_parity_cases: 비어 있으면 안 됩니다")
    seen_window_ids: set[str] = set()
    window_input_keys = {"broker", "market", "axis", "venue", "code_or_session", "window_code"}
    for index, value in enumerate(window_cases):
        where = f"routing.execution_window_parity_cases[{index}]"
        case = require_object(value, where)
        require_string(case.get("id"), f"{where}.id")
        require(case["id"] not in seen_window_ids, f"{where}.id: 중복 {case['id']!r}")
        seen_window_ids.add(case["id"])
        inp = require_object(case.get("input"), f"{where}.input")
        require(set(inp) == window_input_keys, f"{where}.input: 필드 집합이 계약과 다릅니다")
        for key in window_input_keys:
            require(isinstance(inp[key], str), f"{where}.input.{key}: string이어야 합니다")
        require_boolean(case.get("expected"), f"{where}.expected")

    print(
        "Validated contract schemas: domestic-session-contract.json, "
        "us-session-contract.json, us-daily-settlement-contract.json, "
        "ls-market-event-contract.json, order-session-routing-contract.json"
    )


def validate_us_minute_parity_contract() -> None:
    _validate_us_minute_parity_contract(OPEN_API_ROOT, REPO_ROOT)


def validate_us_minute_daytime_inclusion_contract() -> None:
    _validate_us_minute_daytime_inclusion_contract(OPEN_API_ROOT, REPO_ROOT)


def run(label: str, *command: str, cwd: Path = OPEN_API_ROOT, quiet: bool = False) -> None:
    _run(label, *command, cwd=cwd, quiet=quiet)


SINGLE_OUTPUTS = (
    OPEN_API_ROOT / "ls-market-feed/generated/domestic-session-contract.json",
    OPEN_API_ROOT / "strategy_builder/frontend/src/generated/domestic-session-contract.json",
    OPEN_API_ROOT / "strategy_builder/frontend/src/generated/kis-us-reservation-contract.json",
    OPEN_API_ROOT / "strategy_builder/frontend/src/generated/us-broker-order-window-contract.json",
    OPEN_API_ROOT / "tr_registry.json",
    OPEN_API_ROOT / "api-gateway-go/handlers/generated_kis_us_order_tr.json",
    OPEN_API_ROOT / "core-engine-rust/src/generated_kis_us_order_tr.json",
    OPEN_API_ROOT / "api-gateway-go/handlers/generated_kis_domestic_order_tr.json",
    OPEN_API_ROOT / "order-guard-go/generated_kis_domestic_order_tr.json",
    OPEN_API_ROOT / "core-engine-rust/src/generated_kis_domestic_order_tr.json",
    OPEN_API_ROOT / "contracts/generated/intraday-evidence-policy-v1.json",
    OPEN_API_ROOT / "core-engine-rust/src/generated_intraday_bundle.rs",
    OPEN_API_ROOT / "api-gateway-go/intraday/generated_bundle.go",
    OPEN_API_ROOT / "core-engine-rust/src/ws_generated.rs",
)

DIRECTORY_PATTERNS = (
    ("contracts/generated", "intraday-evidence-*"),
    ("core-engine-rust/src", "generated_intraday*"),
    ("api-gateway-go/intraday", "generated_*"),
    ("api-gateway-go/handlers", "generated_*.go"),
)

OUTPUT_TREES = (
    OPEN_API_ROOT / "strategy_builder/frontend/src/generated/intraday-evidence",
    OPEN_API_ROOT / "strategy_builder/frontend/src/lib/api/generated",
    OPEN_API_ROOT / "strategy_builder/frontend/src/generated/frontend-shared",
)


def collect_actual_outputs() -> set[str]:
    return _collect_actual_outputs(
        REPO_ROOT, OPEN_API_ROOT, SINGLE_OUTPUTS, DIRECTORY_PATTERNS, OUTPUT_TREES
    )


def validate_output_manifest() -> None:
    _validate_output_manifest(EXPECTED_GENERATED_PATHS, collect_actual_outputs())


def require_tools() -> None:
    _require_tools()


def snapshot_worktree(paths, root: Path = REPO_ROOT):
    return _snapshot_worktree(paths, root)


def restore_worktree(snapshot, root: Path = REPO_ROOT) -> None:
    _restore_worktree(snapshot, root)


def regeneration_drift(snapshot, root: Path = REPO_ROOT) -> list[str]:
    return _regeneration_drift(snapshot, root)


def regenerate() -> None:
    run("Domestic session contract mirrors", sys.executable, "tools/codegen/gen_domestic_session_contract.py")
    run("N16 schema and content binding bundle", sys.executable, "tools/codegen/gen_intraday_evidence_bundle.py")
    run(
        "TR registry",
        sys.executable,
        "tools/build_tr_registry.py",
        "--pretty",
    )
    run("KIS US explicit TR mirrors", sys.executable, "tools/codegen/gen_kis_us_order_tr.py")
    run("KIS domestic explicit TR mirrors", sys.executable, "tools/codegen/gen_kis_domestic_order_tr.py")
    for category, surface in GO_GENERATION_SPECS:
        run(
            f"Go handler: {category}/{surface}",
            sys.executable,
            "tools/codegen/gen_go_handler.py",
            "--category",
            category,
            "--surface",
            surface,
        )
    run("TypeScript SDK", sys.executable, "tools/codegen/gen_ts_sdk.py")
    run("Rust websocket metadata", sys.executable, "tools/codegen/gen_ws_subscribe.py")

    require(not DEFAULT_OPENAPI_OUTPUT.exists(), f"삭제 유지 OpenAPI가 존재합니다: {DEFAULT_OPENAPI_OUTPUT}")
    cache_dir = OPEN_API_ROOT / ".pytest_cache"
    cache_dir.mkdir(parents=True, exist_ok=True)
    phase2_output = cache_dir / "phase2-openapi.yaml"
    with tempfile.TemporaryDirectory(prefix="track9-openapi.", dir=cache_dir) as temporary:
        comparison_output = Path(temporary) / "openapi.yaml"
        run(
            "OpenAPI temporary output",
            sys.executable,
            "tools/codegen/gen_openapi.py",
            "--output",
            str(phase2_output),
        )
        run(
            "OpenAPI deterministic comparison",
            sys.executable,
            "tools/codegen/gen_openapi.py",
            "--output",
            str(comparison_output),
        )
        require(
            phase2_output.read_bytes() == comparison_output.read_bytes(),
            "OpenAPI 임시 출력 두 건의 바이트가 다릅니다",
        )
    require(not DEFAULT_OPENAPI_OUTPUT.exists(), f"삭제 유지 OpenAPI가 재생성됐습니다: {DEFAULT_OPENAPI_OUTPUT}")
    print("Compared deterministic OpenAPI temp outputs; default output remains absent")

    run("Frontend shared mirrors", "node", "scripts/sync-frontend-shared.mjs")


def main() -> int:
    # 저장소 지정 환경 변수는 cwd 를 무시한다 — 재생성기·git diff 판정이 다른 저장소를 보지 않게 제거한다.
    for name in ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                 "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX"):
        os.environ.pop(name, None)
    try:
        require_tools()
        validate_contracts()
        validate_us_minute_parity_contract()
        validate_us_minute_daytime_inclusion_contract()
        regenerate()
        validate_output_manifest()
        run(
            "Tracked generated allowlist",
            "git",
            "ls-files",
            "--error-unmatch",
            "--",
            *EXPECTED_GENERATED_PATHS,
            cwd=REPO_ROOT,
            quiet=True,
        )
        run(
            "Generated drift diff",
            "git",
            "diff",
            "--exit-code",
            "--",
            *EXPECTED_GENERATED_PATHS,
            cwd=REPO_ROOT,
        )
    except (ContractError, OSError) as exc:
        print(f"생성물 계약 검사 실패: {exc}", file=sys.stderr)
        return 1
    except subprocess.CalledProcessError as exc:
        print(f"생성물 계약 명령 실패(exit {exc.returncode}): {' '.join(exc.cmd)}", file=sys.stderr)
        return exc.returncode or 1

    print("\n✅ Track 9 generated drift: explicit allowlist diff 0")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
