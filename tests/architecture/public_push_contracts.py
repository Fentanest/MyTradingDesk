"""공개 push 검사(`scripts/check-public-push.sh`)의 비밀값 분류·차단 계약 (WTS #86, BT 와 동기).

모든 시험은 키 이름과 합성 값만 쓴다. 실제 `.env`·`data/secrets` 는 읽지 않는다.
"""

from __future__ import annotations

import os
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "scripts" / "check-public-push.sh"
EXAMPLE = ROOT / ".env.example"

WTS_SECRET_KEYS = (
    "ALPHA_VANTAGE_API_KEY",
    "ANTHROPIC_API_KEY",
    "AWS_BEARER_TOKEN_BEDROCK",
    "AWS_PROFILE",
    "AZURE_OPENAI_API_KEY",
    "AZURE_OPENAI_DEPLOYMENT_NAME",
    "AZURE_OPENAI_ENDPOINT",
    "BOK_ECOS_API_KEY",
    "DASHSCOPE_API_KEY",
    "DASHSCOPE_CN_API_KEY",
    "DEEPSEEK_API_KEY",
    "FINNHUB_API_KEY",
    "FRED_API_KEY",
    "GOOGLE_API_KEY",
    "GROQ_API_KEY",
    "KIS_HTS_ID",
    "KIS_PROD_ACCOUNT",
    "KIS_PROD_APP",
    "KIS_PROD_FUTURE_ACCOUNT",
    "KIS_PROD_SEC",
    "KIS_USER_AGENT",
    "KIWOOM_PROD_ACCOUNT",
    "KIWOOM_PROD_APP_KEY",
    "KIWOOM_PROD_SECRET_KEY",
    "KRX_OPENAPI_KEY",
    "LS_PROD_ACCOUNT",
    "LS_PROD_ACCOUNT_PASSWORD",
    "LS_PROD_APP",
    "LS_PROD_SEC",
    "MINIMAX_API_KEY",
    "MINIMAX_CN_API_KEY",
    "MISTRAL_API_KEY",
    "MOONSHOT_API_KEY",
    "NEXT_PUBLIC_BACKTEST_URL",
    "NVIDIA_API_KEY",
    "OPENAI_API_KEY",
    "OPENAI_COMPATIBLE_API_KEY",
    "OPENDART_API_KEY",
    "OPENROUTER_API_KEY",
    "POSTGRES_PASSWORD",
    "REDDIT_CLIENT_ID",
    "REDDIT_CLIENT_SECRET",
    "REDDIT_USER_AGENT",
    "SEC_API_USER_AGENT",
    "TOSSINVEST_PROD_APP_KEY",
    "TOSSINVEST_PROD_SECRET_KEY",
    "WTS_PUBLIC_ORIGIN",
    "XAI_API_KEY",
    "ZHIPU_API_KEY",
    "ZHIPU_CN_API_KEY",
)

WTS_NON_SECRET_KEYS = (
    "API_GATEWAY_DATA_DIR",
    "AWS_DEFAULT_REGION",
    "CANDLE_SLOT_CONTRACT_DIR",
    "CONTEXT_SERVICE_DATA_DIR",
    "CONTEXT_SERVICE_KR_BUNDLE_TOSS_LIMIT",
    "CORE_ENGINE_DATA_DIR",
    "DAILY_PORTFOLIO_SNAPSHOT_ENABLED",
    "DIAGNOSTICS_DATA_DIR",
    "FEED_AUCTION_INDICATION",
    "FEED_FILL_BUDGET_MODE",
    "FILL_NOTICE_SOURCE",
    "IMAGE_TAG",
    "KIS_COLLECTION_RPS",
    "KIS_PRODUCT_CODE",
    "KIS_PROD_COLLECTION_PERCENT",
    "KIS_PROD_URL",
    "KIS_PROD_WS_URL",
    "KIWOOM_PRODUCT_CODE",
    "KIWOOM_PROD_URL",
    "KIWOOM_PROD_WS_URL",
    "LS_FEED_AUTHORITY_DATA_DIR",
    "LS_FEED_AUTHORITY_GID",
    "LS_FEED_AUTHORITY_UID",
    "LS_FEED_CONNECT_STAGGER_MS",
    "LS_FEED_INCLUDE_NONCOMMON",
    "LS_FEED_MARKETS",
    "LS_FEED_MARKET_MODE",
    "LS_FEED_REGISTER_INTERVAL_MS",
    "LS_FEED_SUBSCRIBE",
    "LS_FEED_WATCHLIST_POLL_SECONDS",
    "LS_FEED_WATCHLIST_ROOT",
    "LS_PROD_URL",
    "LS_PROD_WS_URL",
    "MARKET_CANDLE_CAPTURE_ENABLED",
    "MCP_HOST",
    "MCP_PORT",
    "OLLAMA_BASE_URL",
    "OPENAI_API_VERSION",
    "OPEN_TRADING_API_MODE",
    "OPERATIONS_DATA_DIR",
    "ORDER_ACCOUNT_PROFILE_DEFAULT",
    "ORDER_BROKER_PROVIDER_DEFAULT",
    "POSTGRES_DATA_DIR",
    "POSTGRES_DB",
    "POSTGRES_PORT",
    "POSTGRES_USER",
    "PREDICTION_MARKET_SNAPSHOT_SCHEDULER_ENABLED",
    "REDIS_PORT",
    "RUST_LOG",
    "SEC_RECOVERY_DIAGNOSTIC_ANCHOR",
    "SEC_REQUEST_MIN_INTERVAL_SECONDS",
    "SHARED_DATA_DIR",
    "STRATEGY_BUILDER_DATA_DIR",
    "TOSSINVEST_COMMUNITY_EXPORT_DIR",
    "TOSSINVEST_COMMUNITY_EXPORT_PATH",
    "TOSSINVEST_COMMUNITY_HTML",
    "TOSSINVEST_PROD_URL",
    "TRADINGAGENTS_ANTHROPIC_EFFORT",
    "TRADINGAGENTS_BENCHMARK_TICKER",
    "TRADINGAGENTS_CACHE_DIR",
    "TRADINGAGENTS_CHECKPOINT_ENABLED",
    "TRADINGAGENTS_DATA_DIR",
    "TRADINGAGENTS_DEEP_THINK_LLM",
    "TRADINGAGENTS_GID",
    "TRADINGAGENTS_GOOGLE_THINKING_LEVEL",
    "TRADINGAGENTS_LLM_BACKEND_URL",
    "TRADINGAGENTS_LLM_MAX_RETRIES",
    "TRADINGAGENTS_LLM_PROVIDER",
    "TRADINGAGENTS_MARKET_PROFILE",
    "TRADINGAGENTS_MAX_DEBATE_ROUNDS",
    "TRADINGAGENTS_MAX_RISK_ROUNDS",
    "TRADINGAGENTS_MEMORY_LOG_PATH",
    "TRADINGAGENTS_OPENAI_REASONING_EFFORT",
    "TRADINGAGENTS_OUTPUT_LANGUAGE",
    "TRADINGAGENTS_QUICK_THINK_LLM",
    "TRADINGAGENTS_RESULTS_DIR",
    "TRADINGAGENTS_STATE_DIR",
    "TRADINGAGENTS_TEMPERATURE",
    "TRADINGAGENTS_TOSS_EXPORTS_DIR",
    "TRADINGAGENTS_UID",
    "WATCH_BOT_DEFAULT_LIMIT_AMOUNT",
    "WATCH_BOT_DEFAULT_LIMIT_BASIS",
    "WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT",
    "WEB_GATEWAY_PORT",
    "WTS_AUTH_DISABLED",
    "WTS_LIVE_ORDERS_ENABLED",
)

# BT `.env.example` 의 번호 붙은 키풀 — 전부 비밀이어야 한다.
BT_SECRET_KEYS = tuple(
    f"{prefix}_{n}"
    for prefix in ("KIS_PROD_APP", "KIS_PROD_SEC", "LS_PROD_APP", "LS_PROD_SEC")
    for n in (1, 2, 3)
)
BT_NON_SECRET_KEYS = (
    "API_GATEWAY_REQUIRED_CREDENTIAL_FILES",
    "APP_GID",
    "APP_UID",
    "CANDLE_STORE_DATA_DIR",
    "DOCKER_GID",
    "KIS_REIMPORT_DATA_DIR",
    "LEAN_ENGINE_IMAGE",
    "TZ",
    "US_MINUTE_EVICTION_RISK_THRESHOLD",
    "US_MINUTE_OVERHEAD_FACTOR",
)
UNKNOWN_KEYS = ("NEW_BROKER_CERT", "CUSTOM_WEBHOOK_TOKEN", "UNKNOWN_CREDENTIAL")


def run_script(*args: str, cwd: Path = ROOT) -> subprocess.CompletedProcess:
    env = {k: v for k, v in os.environ.items() if k != "PUBLIC_PUSH_SECRET_FILES"}
    return subprocess.run(
        ["bash", str(SCRIPT), *args], cwd=cwd, env=env, capture_output=True, text=True
    )


def classify_file(path: Path) -> dict[str, str]:
    r = run_script("--classify-keys-from", "--include-commented", str(path))
    assert r.returncode == 0, r.stderr
    return dict(line.split("=", 1) for line in r.stdout.splitlines())


def test_env_example_classification_table_matches_exactly():
    expected = {k: "secret" for k in WTS_SECRET_KEYS}
    expected.update({k: "non-secret" for k in WTS_NON_SECRET_KEYS})
    assert len(expected) == 136
    assert classify_file(EXAMPLE) == expected


@pytest.mark.parametrize("key", WTS_SECRET_KEYS + BT_SECRET_KEYS + UNKNOWN_KEYS)
def test_classify_key_secret(key):
    r = run_script("--classify-key", key)
    assert (r.returncode, r.stdout.strip()) == (0, "secret")


@pytest.mark.parametrize("key", WTS_NON_SECRET_KEYS + BT_NON_SECRET_KEYS)
def test_classify_key_non_secret(key):
    r = run_script("--classify-key", key)
    assert (r.returncode, r.stdout.strip()) == (0, "non-secret")


def test_classify_key_rejects_invalid_name():
    assert run_script("--classify-key", "BAD KEY").returncode == 2


def test_classify_keys_from_never_prints_values(tmp_path):
    f = tmp_path / "x.env"
    f.write_text("  export KIS_PROD_APP = x\nKIS_PROD_SEC=SyntheticValue9999\nRUST_LOG=SyntheticLog8888\n")
    r = run_script("--classify-keys-from", str(f))
    assert "Synthetic" not in r.stdout + r.stderr
    assert r.stdout.splitlines() == ["KIS_PROD_SEC=secret", "RUST_LOG=non-secret"]


# --- 합성 git 저장소 E2E ---------------------------------------------------

LEAKS = {
    "KIS_PROD_APP": "FakeKisAppAAAA1111",
    "KIS_PROD_SEC": "/FakeBase64Sec+9z/QQ==",
    "LS_PROD_APP": "p+(a)|b?{c}FakeLsApp",
    "LS_PROD_SEC": "FakeLsSecDDDD4444",
    "KIS_PROD_APP_1": "FakeKisApp1EEEE5555",
    "KIS_PROD_SEC_2": "FakeKisSec2FFFF6666",
    "LS_PROD_APP_3": "FakeLsApp3GGGG7777",
    "LS_PROD_SEC_1": "FakeLsSec1HHHH8888",
    "REDDIT_CLIENT_ID": "FakeRedditIdIIII9999",
    "SEC_API_USER_AGENT": "FakeAgentJJJJ0000",
    "WTS_PUBLIC_ORIGIN": "fake-origin-kkkk.example.net",
    "KIS_PROD_ACCOUNT": "1234-5678-90",
    "CUSTOM_WEBHOOK_TOKEN": "FakeHookTokenLLLL1212",
}
ENV_TEXT = (
    "# synthetic\n"
    + "".join(
        f"  export   {k}={v}\n" if k == "KIS_PROD_APP" else f"{k}=\"{v}\"\n"
        for k, v in LEAKS.items()
    )
    + "RUST_LOG=debug,hyper=info\nTRADINGAGENTS_DEEP_THINK_LLM=synthetic-model-name\n"
    + "LS_FEED_MARKETS=KOSPI,KOSDAQ\nPOSTGRES_PASSWORD=mytradingdesk\nREDDIT_USER_AGENT=mytradingdesk/0.1\n"
)
EXAMPLE_TEXT = "POSTGRES_PASSWORD=mytradingdesk\nREDDIT_USER_AGENT=mytradingdesk/0.1\n"


def git(repo: Path, *args: str) -> str:
    return subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *args],
        cwd=repo, check=True, capture_output=True, text=True,
    ).stdout.strip()


@pytest.fixture
def repo(tmp_path):
    git(tmp_path, "init", "-q", "-b", "main")
    (tmp_path / ".env").write_text(ENV_TEXT)
    (tmp_path / ".env.example").write_text(EXAMPLE_TEXT)
    (tmp_path / ".gitignore").write_text(".env\n")
    git(tmp_path, "add", ".gitignore", ".env.example")
    git(tmp_path, "commit", "-q", "-m", "base")
    return tmp_path


def commit_file(repo: Path, text: str, msg: str = "change") -> str:
    base = git(repo, "rev-parse", "HEAD")
    (repo / "note.txt").write_text(text)
    git(repo, "add", "note.txt")
    git(repo, "commit", "-q", "-m", msg)
    return base


@pytest.mark.parametrize("key", sorted(LEAKS))
def test_leak_in_diff_blocks_without_echoing_value(repo, key):
    base = commit_file(repo, f"x {LEAKS[key]} y\n")
    r = run_script(base, "HEAD", cwd=repo)
    assert r.returncode == 1, r.stdout + r.stderr
    assert key in r.stdout
    assert all(v not in r.stdout + r.stderr for v in LEAKS.values())


def test_hyphenless_account_blocks(repo):
    base = commit_file(repo, "acct 1234567890\n")
    r = run_script(base, "HEAD", cwd=repo)
    assert r.returncode == 1
    assert "1234567890" not in r.stdout + r.stderr


def test_leak_in_commit_message_blocks(repo):
    base = commit_file(repo, "clean\n", msg=f"oops {LEAKS['KIS_PROD_SEC']}")
    r = run_script(base, "HEAD", cwd=repo)
    assert r.returncode == 1
    assert LEAKS["KIS_PROD_SEC"] not in r.stdout + r.stderr


def test_non_secret_values_and_example_defaults_pass(repo):
    base = commit_file(
        repo,
        "RUST_LOG=debug,hyper=info\nTRADINGAGENTS_DEEP_THINK_LLM=synthetic-model-name\n"
        "LS_FEED_MARKETS=KOSPI,KOSDAQ\nPOSTGRES_PASSWORD=mytradingdesk\nREDDIT_USER_AGENT=mytradingdesk/0.1\n",
    )
    r = run_script(base, "HEAD", cwd=repo)
    assert r.returncode == 0, r.stdout + r.stderr
