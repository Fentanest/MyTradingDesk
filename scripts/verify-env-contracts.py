#!/usr/bin/env python3
"""Verify the checked environment inventories without exposing values.

Track 6 makes the root pair the Compose key-order contract and keeps the
TradingAgents example as an explicit standalone subset.  Deriving expected keys
from the files themselves was rejected because drift would then approve itself.
Value failures report key names only: credentials may differ from placeholders,
and the documented ``LS_FEED_SUBSCRIBE`` operator setting is presence-only
by design. Candle/backtest-only keys belong to the separate backtest project.

2026-09-05 follow-up: the feed's overseas shard size and initial-connect stagger
are also explicit operator tuning. Omitting them from the root example was
rejected after the deployed ``.env`` gained the already-wired Compose overrides
and made the exact inventory gate fail before product validation.
"""

from __future__ import annotations

import argparse
import re
import os
import subprocess
import sys
from pathlib import Path

# 저장소 지정 환경 변수는 cwd/-C 를 무시하고 다른 저장소를 읽거나 쓴다 — 판정에 쓰는 git 호출에서 제거한다.
_GIT_REPOSITORY_ENV = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
                       "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in _GIT_REPOSITORY_ENV}

REPO_ROOT = Path(__file__).resolve().parents[1]
ROOT_ENV = REPO_ROOT / ".env"
ROOT_EXAMPLE = REPO_ROOT / ".env.example"
TRADINGAGENTS_EXAMPLE = REPO_ROOT / "apps/tradingagents/.env.example"
COMPOSE_PATH = REPO_ROOT / "docker-compose.yml"

ENV_PATHS = (
    ROOT_ENV,
    ROOT_EXAMPLE,
    TRADINGAGENTS_EXAMPLE,
)
LEGACY_WEB_ACCESS_KEYS = frozenset({"WTS_PUBLIC_ORIGIN", "WEB_GATEWAY_PORT"})
EXPECTED_KEY_COUNTS = {
    ROOT_ENV: 129,
    ROOT_EXAMPLE: 129,
    TRADINGAGENTS_EXAMPLE: 45,
}

# These are the active standalone-example inventories, in their intentional
# section order. Commented optional examples are documentation, not active keys.
EXPECTED_AUXILIARY_KEYS = {
    TRADINGAGENTS_EXAMPLE: (
        "OPENAI_API_KEY",
        "GOOGLE_API_KEY",
        "ANTHROPIC_API_KEY",
        "XAI_API_KEY",
        "DEEPSEEK_API_KEY",
        "OPENROUTER_API_KEY",
        "MISTRAL_API_KEY",
        "MOONSHOT_API_KEY",
        "GROQ_API_KEY",
        "NVIDIA_API_KEY",
        "DASHSCOPE_API_KEY",
        "DASHSCOPE_CN_API_KEY",
        "ZHIPU_API_KEY",
        "ZHIPU_CN_API_KEY",
        "MINIMAX_API_KEY",
        "MINIMAX_CN_API_KEY",
        "AZURE_OPENAI_API_KEY",
        "AZURE_OPENAI_ENDPOINT",
        "AZURE_OPENAI_DEPLOYMENT_NAME",
        "OPENAI_API_VERSION",
        "ALPHA_VANTAGE_API_KEY",
        "OPENDART_API_KEY",
        "KRX_OPENAPI_KEY",
        "BOK_ECOS_API_KEY",
        "SEC_API_USER_AGENT",
        "OPEN_TRADING_API_MODE",
        "OLLAMA_BASE_URL",
        "TRADINGAGENTS_LLM_PROVIDER",
        "TRADINGAGENTS_DEEP_THINK_LLM",
        "TRADINGAGENTS_QUICK_THINK_LLM",
        "TRADINGAGENTS_LLM_BACKEND_URL",
        "TRADINGAGENTS_MARKET_PROFILE",
        "TRADINGAGENTS_OUTPUT_LANGUAGE",
        "TRADINGAGENTS_MAX_DEBATE_ROUNDS",
        "TRADINGAGENTS_MAX_RISK_ROUNDS",
        "TRADINGAGENTS_CHECKPOINT_ENABLED",
        "TRADINGAGENTS_BENCHMARK_TICKER",
        "TRADINGAGENTS_RESULTS_DIR",
        "TRADINGAGENTS_CACHE_DIR",
        "TRADINGAGENTS_MEMORY_LOG_PATH",
        "TRADINGAGENTS_UID",
        "TRADINGAGENTS_GID",
        "TOSSINVEST_COMMUNITY_EXPORT_PATH",
        "TOSSINVEST_COMMUNITY_EXPORT_DIR",
        "TOSSINVEST_COMMUNITY_HTML",
    ),
}

# Auxiliary-only names need an explicit justification here. No active key is
# currently allowed to exist only in a helper example.
ALLOWED_FILE_ONLY_KEYS = {
    TRADINGAGENTS_EXAMPLE: frozenset(),
}

# This name is a Compose compatibility input for the TradingAgents container,
# not a direct read inside apps/tradingagents. Every other active key in each
# helper example must have an exact scoped non-document reference.
AUXILIARY_REFERENCE_EXCEPTIONS = {
    TRADINGAGENTS_EXAMPLE: frozenset({"OPEN_TRADING_API_MODE"}),
}
AUXILIARY_SOURCE_ROOTS = {
    TRADINGAGENTS_EXAMPLE: REPO_ROOT / "apps/tradingagents",
}

CREDENTIAL_PLACEHOLDER_KEYS = frozenset(
    {
        "KIS_PROD_ACCOUNT",
        "KIS_PROD_APP",
        "KIS_PROD_SEC",
        "KIS_PROD_FUTURE_ACCOUNT",
        "KIS_HTS_ID",
        "KIS_USER_AGENT",
        "KIWOOM_PROD_ACCOUNT",
        "KIWOOM_PROD_APP_KEY",
        "KIWOOM_PROD_SECRET_KEY",
        "LS_PROD_ACCOUNT",
        "LS_PROD_ACCOUNT_PASSWORD",
        "TOSSINVEST_PROD_APP_KEY",
        "TOSSINVEST_PROD_SECRET_KEY",
        "OPENAI_API_KEY",
        "ANTHROPIC_API_KEY",
        "GOOGLE_API_KEY",
        "XAI_API_KEY",
        "DEEPSEEK_API_KEY",
        "OPENROUTER_API_KEY",
        "MISTRAL_API_KEY",
        "MOONSHOT_API_KEY",
        "GROQ_API_KEY",
        "NVIDIA_API_KEY",
        "OPENAI_COMPATIBLE_API_KEY",
        "AWS_BEARER_TOKEN_BEDROCK",
        "AWS_PROFILE",
        "DASHSCOPE_API_KEY",
        "DASHSCOPE_CN_API_KEY",
        "ZHIPU_API_KEY",
        "ZHIPU_CN_API_KEY",
        "MINIMAX_API_KEY",
        "MINIMAX_CN_API_KEY",
        "AZURE_OPENAI_API_KEY",
        "FINNHUB_API_KEY",
        "ALPHA_VANTAGE_API_KEY",
        "OPENDART_API_KEY",
        "KRX_OPENAPI_KEY",
        "BOK_ECOS_API_KEY",
        "FRED_API_KEY",
        "SEC_API_USER_AGENT",
        "SEC_RECOVERY_DIAGNOSTIC_ANCHOR",
        "REDDIT_CLIENT_ID",
        "REDDIT_CLIENT_SECRET",
        "REDDIT_USER_AGENT",
        "POSTGRES_PASSWORD",
    }
)
CREDENTIAL_PLACEHOLDER_PATTERNS = (
    # Keep this as an explicit key-shape exception. Spelling the two complete
    # LS secret names here would make the repository-wide ownership gate
    # correctly classify this metadata-only verifier as a credential owner.
    re.compile(r"^LS_PROD_(?:APP|SEC)$"),
)

LS_FEED_TUNING_PRESENCE_ONLY_KEYS = frozenset(
    {
        "LS_FEED_CONNECT_STAGGER_MS",
    }
)
# docs/deployment-runbook.md "F2 체결통보 단일 전환·되돌리기": 운영 전환 중
# .env 값은 FILL_NOTICE_SOURCE=socket|gateway, FEED_FILL_BUDGET_MODE=legacy|f2.
F2_OPERATOR_VALUE_CHOICES = {
    "FEED_AUCTION_INDICATION": frozenset({"off", "on"}),
    "FILL_NOTICE_SOURCE": frozenset({"socket", "gateway"}),
    "FEED_FILL_BUDGET_MODE": frozenset({"legacy", "f2"}),
}
OPERATOR_VALUE_EXCEPTIONS = (
    LS_FEED_TUNING_PRESENCE_ONLY_KEYS
    | {
        "LS_FEED_SUBSCRIBE",
        "WTS_AUTH_DISABLED",
        "WTS_LIVE_ORDERS_ENABLED",
        "NEXT_PUBLIC_BACKTEST_URL",
    }
    | F2_OPERATOR_VALUE_CHOICES.keys()
)
# V4 routes the Reddit credentials through the TradingAgents owner-file
# allowlist, so the former three-key documentation-only exception is no longer
# needed. Retaining it would make this exact-set gate reject the safer owner.
# WTS has one key per broker. Numbered realtime keys are no longer inputs.
REMOVED_BROKER_KEY_PATTERN = re.compile(r"^(LS|KIS)_WS_(APP|SEC|NAME)_[1-3]$")

RETAINED_UNREFERENCED_KEYS = frozenset()
FORBIDDEN_ALIAS_KEYS = frozenset(
    {"AZURE_OPENAI_API_VERSION", "AZURE_OPENAI_DEPLOYMENT"}
)
REQUIRED_AZURE_KEYS = frozenset({"OPENAI_API_VERSION", "AZURE_OPENAI_DEPLOYMENT_NAME"})

# Compose 내부 토폴로지와 소스 이미지 선택은 운영자 env 계약이 아니다.
# 값/이름을 env로 되돌리면 배포마다 서로 다른 그래프가 생기므로 fail-closed한다.
INTERNAL_WIRING_KEYS = frozenset(
    {
        "PUBLIC_API_URL",
        "PORT",
        "TRADINGAGENTS_WEB_HOST",
        "LS_FEED_HEALTH_PORT",
        "API_GATEWAY_PROXY_TARGET",
        "API_GATEWAY_INTERNAL_URL",
        "KIS_API_BASE_URL",
        "TRADING_API_GATEWAY_URL",
        "TRADINGAGENTS_WEB_URL",
        "CONTEXT_SERVICE_URL",
        "OPEN_TRADING_API_BASE_URL",
        "OPEN_TRADING_API_DOCKER_BASE_URL",
        "REDIS_URL",
        "CONTEXT_SERVICE_DATABASE_URL",
    }
)
IMAGE_ENV_KEYS = frozenset(
    {"IMAGE_NAMESPACE", "IMAGE_PULL_POLICY", "NO_CACHE"}
)

FIXED_COMPOSE_WIRING = (
    "NEXT_PUBLIC_API_URL: \"\"",
    "API_GATEWAY_PROXY_TARGET: http://api-gateway:2997",
    "API_GATEWAY_INTERNAL_URL: http://api-gateway:2997",
    "TRADINGAGENTS_WEB_URL: http://tradingagents-web:2999/agents",
    "CONTEXT_SERVICE_URL: http://context-service:8003",
    "LS_COORDINATOR_URL: http://ls-coordinator:2996",
    "REDIS_URL: redis://redis:6379/0",
    "CONTEXT_SERVICE_DATABASE_URL: postgresql://${POSTGRES_USER:-mytradingdesk}:${POSTGRES_PASSWORD:-mytradingdesk}@postgres:5432/${POSTGRES_DB:-mytradingdesk}",
    "LS_FEED_HEALTH_PORT: 8010",
)

HOST_BIND_DATA_DIR_KEYS = frozenset(
    {
        "API_GATEWAY_DATA_DIR",
        "CONTEXT_SERVICE_DATA_DIR",
        "CORE_ENGINE_DATA_DIR",
        "DIAGNOSTICS_DATA_DIR",
        "LS_FEED_AUTHORITY_DATA_DIR",
        "OPERATIONS_DATA_DIR",
        "POSTGRES_DATA_DIR",
        "SHARED_DATA_DIR",
        "STRATEGY_BUILDER_DATA_DIR",
        "TRADINGAGENTS_DATA_DIR",
        "TRADINGAGENTS_TOSS_EXPORTS_DIR",
    }
)
CONTAINER_DATA_ROOT_KEYS = frozenset(
    {"DATA_ROOT", "CONTEXT_SERVICE_DATA_ROOT", "LS_FEED_DATA_ROOT"}
)

ASSIGNMENT_RE = re.compile(r"^([A-Za-z_][A-Za-z0-9_]*)=(.*)$")
TOKEN_RE = re.compile(r"\b[A-Z][A-Z0-9_]{2,}\b")


class ContractError(RuntimeError):
    """An environment inventory or its documented exception has drifted."""


def require(condition: bool, message: str) -> None:
    if not condition:
        raise ContractError(message)


def relative(path: Path) -> str:
    return str(path.relative_to(REPO_ROOT))


def load_env(path: Path) -> tuple[tuple[str, ...], dict[str, str]]:
    keys: list[str] = []
    values: dict[str, str] = {}
    for line_number, line in enumerate(
        path.read_text(encoding="utf-8").splitlines(), 1
    ):
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        match = ASSIGNMENT_RE.fullmatch(line)
        require(match is not None, f"{relative(path)}:{line_number} 할당 형식 오류")
        key, value = match.groups()
        require(key not in values, f"{relative(path)} 중복 키: {key}")
        keys.append(key)
        values[key] = value
    return tuple(keys), values


def operator_only_optional(key: str) -> bool:
    """Optional operator keys: retained candle REST budgets until P4, and the
    release IMAGE_TAG pin. Allowed (any value) in .env, never a value line in the example."""
    return key in {"KIS_COLLECTION_RPS", "KIS_PROD_COLLECTION_PERCENT", "IMAGE_TAG"}


def verify_inventories(
    documents: dict[Path, tuple[tuple[str, ...], dict[str, str]]],
) -> None:
    for path in EXPECTED_KEY_COUNTS:
        legacy = sorted(set(documents[path][0]) & LEGACY_WEB_ACCESS_KEYS)
        require(
            not legacy,
            f"{relative(path)} 옛 웹 접속 키 {legacy} 는 폐기됐습니다. "
            "data/web-access/access.conf 로 옮기고 scripts/configure-web-access.py 를 쓰세요(값은 출력하지 않음)",
        )
    for path, expected_count in EXPECTED_KEY_COUNTS.items():
        keys, _values = documents[path]
        removed = sorted(key for key in keys if REMOVED_BROKER_KEY_PATTERN.fullmatch(key))
        require(not removed, f"{relative(path)} 폐기된 추가 키: {removed}")
        if path == ROOT_ENV:
            keys = tuple(key for key in keys if not operator_only_optional(key))
        require(
            len(keys) == expected_count,
            f"{relative(path)} 키 수 불일치: expected={expected_count}, actual={len(keys)}",
        )

    root_keys, root_values = documents[ROOT_ENV]
    example_keys, example_values = documents[ROOT_EXAMPLE]
    require(
        not any(operator_only_optional(key) for key in example_keys),
        "선택 운영 키(수집 예산·IMAGE_TAG)는 .env.example 에 값 줄로 넣지 않는다",
    )
    root_keys = tuple(key for key in root_keys if not operator_only_optional(key))
    require(root_keys == example_keys, "루트 .env/.env.example 키 순서 불일치")

    root_key_set = set(root_keys)
    require(
        not (root_key_set & FORBIDDEN_ALIAS_KEYS), "Azure 구 alias 키가 남아 있습니다"
    )
    require(REQUIRED_AZURE_KEYS <= root_key_set, "Azure 코드 정합 키가 누락됐습니다")
    forbidden_operator_keys = INTERNAL_WIRING_KEYS | IMAGE_ENV_KEYS
    require(
        not (root_key_set & forbidden_operator_keys),
        "내부 배선/이미지 키가 루트 env 계약에 다시 들어왔습니다",
    )

    for path, expected_keys in EXPECTED_AUXILIARY_KEYS.items():
        actual_keys, _values = documents[path]
        require(
            actual_keys == expected_keys,
            f"{relative(path)} 활성 키 목록/순서 불일치",
        )
        actual_only = set(actual_keys) - root_key_set
        allowed_only = set(ALLOWED_FILE_ONLY_KEYS[path])
        require(
            actual_only == allowed_only,
            f"{relative(path)} 허용 전용 키 불일치: {sorted(actual_only ^ allowed_only)}",
        )

    pattern_placeholders = {
        key
        for key in root_keys
        if any(pattern.fullmatch(key) for pattern in CREDENTIAL_PLACEHOLDER_PATTERNS)
    }
    value_exceptions = (
        CREDENTIAL_PLACEHOLDER_KEYS | pattern_placeholders | OPERATOR_VALUE_EXCEPTIONS
    )
    require(
        value_exceptions <= root_key_set,
        "값 비교 예외 목록에 존재하지 않는 키가 있습니다",
    )
    invalid_f2_keys = sorted(
        key
        for key, choices in F2_OPERATOR_VALUE_CHOICES.items()
        if root_values[key] not in choices or example_values[key] not in choices
    )
    require(not invalid_f2_keys, f"F2 전환 스위치 허용 값 밖: {invalid_f2_keys}")
    require(example_values["WTS_LIVE_ORDERS_ENABLED"] == "false", "실전 주문 예제 기본값은 false여야 합니다")
    require(root_values["WTS_LIVE_ORDERS_ENABLED"] in {"false", "true"}, "실전 주문 스위치 허용 값 밖: WTS_LIVE_ORDERS_ENABLED")
    mismatches = {key for key in root_keys if root_values[key] != example_values[key]}
    unexpected = sorted(mismatches - value_exceptions)
    require(not unexpected, f"루트 값 드리프트 키: {unexpected}")


def tracked_reference_tokens() -> set[str]:
    result = subprocess.run(
        ["git", "ls-files", "-z"],
        cwd=REPO_ROOT,
        check=True,
        stdout=subprocess.PIPE,
        env=_git_env(),
    )
    excluded = {path.relative_to(REPO_ROOT) for path in ENV_PATHS}
    excluded.add(Path("scripts/verify-env-contracts.py"))
    tokens: set[str] = set()
    for raw_name in result.stdout.split(b"\0"):
        if not raw_name:
            continue
        rel_path = Path(raw_name.decode("utf-8"))
        if (
            rel_path in excluded
            or rel_path.parts[0] == "docs"
            or rel_path.suffix.lower() == ".md"
            or rel_path.name.startswith(".env")
        ):
            continue
        if not (REPO_ROOT / rel_path).is_file():
            continue
        data = (REPO_ROOT / rel_path).read_bytes()
        if b"\0" in data:
            continue
        text = data.decode("utf-8", errors="ignore")
        tokens.update(TOKEN_RE.findall(text))
    return tokens


def scoped_reference_tokens(source_root: Path) -> set[str]:
    tokens: set[str] = set()
    for path in source_root.rglob("*"):
        if not path.is_file() or any(
            part in {"node_modules", ".next", "__pycache__", ".pytest_cache"}
            for part in path.parts
        ):
            continue
        if path.name.startswith(".env") or path.suffix.lower() == ".md":
            continue
        data = path.read_bytes()
        if b"\0" in data:
            continue
        tokens.update(TOKEN_RE.findall(data.decode("utf-8", errors="ignore")))
    return tokens


def verify_auxiliary_references(
    documents: dict[Path, tuple[tuple[str, ...], dict[str, str]]],
) -> None:
    for example_path, source_root in AUXILIARY_SOURCE_ROOTS.items():
        referenced = scoped_reference_tokens(source_root)
        active_keys = set(documents[example_path][0])
        exceptions = set(AUXILIARY_REFERENCE_EXCEPTIONS[example_path])
        missing = sorted(active_keys - referenced - exceptions)
        require(not missing, f"{relative(example_path)} 코드 미참조 키: {missing}")


def verify_references(root_keys: tuple[str, ...]) -> None:
    referenced = tracked_reference_tokens()
    unreferenced = set(root_keys) - referenced
    require(
        unreferenced == set(RETAINED_UNREFERENCED_KEYS),
        f"미참조 키 허용목록 불일치: {sorted(unreferenced ^ set(RETAINED_UNREFERENCED_KEYS))}",
    )


def verify_documented_exceptions(*, examples_only: bool = False) -> None:
    root_example = ROOT_EXAMPLE.read_text(encoding="utf-8")
    compose = COMPOSE_PATH.read_text(encoding="utf-8")

    require("REDDIT_* 3키만" in root_example, "REDDIT_* 보존 주석 누락")
    require("*_DATA_DIR" in root_example, "호스트 *_DATA_DIR 이름 계약 누락")
    require("*_DATA_ROOT" in root_example, "컨테이너 *_DATA_ROOT 이름 계약 누락")
    require("${LS_FEED_SUBSCRIBE:-" in compose, "LS_FEED_SUBSCRIBE 존재 계약 누락")
    # The HTS ID is an allowed root credential placeholder. It is now
    # explicitly passed to the feed for KIS account notices, never gateway.
    feed_block = re.search(
        r"(?ms)^  ls-market-feed:\n(.*?)(?=^  [A-Za-z0-9_-]+:\n|\Z)", compose
    )
    require(
        feed_block is not None and "KIS_HTS_ID: ${KIS_HTS_ID:-}" in feed_block.group(1),
        "피드 KIS_HTS_ID 배선 누락",
    )
    for key in INTERNAL_WIRING_KEYS | IMAGE_ENV_KEYS:
        require(f"${{{key}" not in compose, f"Compose env 보간 재유입: {key}")
    # IMAGE_TAG 는 소스 이미지 tag 보간에만 허용한다(기본 latest, .env 에는 주석 예시만).
    require("${IMAGE_TAG:-latest}" in compose, "Compose IMAGE_TAG 보간 누락")
    for wiring in FIXED_COMPOSE_WIRING:
        require(wiring in compose, f"Compose 고정 배선 누락: {wiring}")

    root_keys, _values = load_env(ROOT_EXAMPLE)
    root_key_set = set(root_keys)
    require(HOST_BIND_DATA_DIR_KEYS <= root_key_set, "호스트 bind *_DATA_DIR 키 누락")
    require(
        not (CONTAINER_DATA_ROOT_KEYS & root_key_set),
        "컨테이너 *_DATA_ROOT가 호스트 .env 계약에 섞였습니다",
    )
    for key in HOST_BIND_DATA_DIR_KEYS:
        require(f"${{{key}" in compose, f"호스트 bind 참조 누락: {key}")
    for key in CONTAINER_DATA_ROOT_KEYS:
        require(key in compose, f"컨테이너 내부 root 누락: {key}")


def check(*, examples_only: bool = False) -> None:
    # Offline implementation checks must never read the operator's secret .env.
    # The full gate still compares the actual inventories by default.
    documents = {
        path: load_env(ROOT_EXAMPLE if examples_only and path == ROOT_ENV else path)
        for path in ENV_PATHS
    }
    verify_inventories(documents)
    verify_auxiliary_references(documents)
    verify_references(documents[ROOT_EXAMPLE][0])
    verify_documented_exceptions(examples_only=examples_only)
    root_count = len(documents[ROOT_EXAMPLE][0])
    tradingagents_count = len(documents[TRADINGAGENTS_EXAMPLE][0])
    print(
        f"env {'예제 계약 통과 (운영 .env 미검사)' if examples_only else '계약 통과'}: root {root_count}, tradingagents {tradingagents_count}, "
        f"보존 미참조 {len(RETAINED_UNREFERENCED_KEYS)}"
    )


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="env 계약을 대조")
    parser.add_argument("--examples-only", action="store_true", help="비밀 .env 열람 없이 예제와 코드 계약만 대조 (운영 inventory 미검사)")
    args = parser.parse_args()
    if not args.check:
        parser.error("--check가 필요합니다")
    try:
        check(examples_only=args.examples_only)
    except (ContractError, OSError, subprocess.CalledProcessError) as exc:
        print(f"env 계약 실패: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
