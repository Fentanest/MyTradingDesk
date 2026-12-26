#!/usr/bin/env python3
"""Migrate allowlisted .env credentials into owner-specific startup files.

The script never prints values. Writes use an owner-only temporary file plus
fsync/atomic replace, and symlink targets are rejected. Copying the whole .env
was rejected because each consumer would retain unrelated credentials. BL-4 adds
context-service's six static consumers; observed-only pruning was rejected.
WTS-KEY-FILES: the LS coordinator and core-engine read their broker key pair
from owner files too, and deploy-compose.sh runs this script before compose up.
A changed .env value replaces the file (an empty value keeps it), and
--fingerprints prints one value-free fingerprint per service directory (file
names, mtime_ns, sizes). Compose puts it in a service label, so a plain
`compose up` recreates that service in dependency/health order, including on a
retry after a failed deploy. Remembering "changed services" for
--force-recreate was rejected: a failed recreate left the old key running and
the retry saw nothing changed. ls-market-feed keeps its env alias: it runs as
UID 65532, which cannot read these 0600 host files.
"""

from __future__ import annotations

import argparse
import ast
import hashlib
import os
import re
import shlex
import stat
import sys
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

try:
    from _mtd_common.secret_materializer import (  # noqa: E402
        atomic_write_secret,
        fingerprint_variable,
        parse_env,
        secret_fingerprint,
    )
except ModuleNotFoundError:  # standalone copy (deploy fixture / operator checkout)
    def closing_quote(value: str, quote: str) -> int:
        index = 1
        while index < len(value):
            if quote == '"' and value[index] == "\\":
                index += 2
                continue
            if value[index] == quote:
                return index
            index += 1
        return -1

    def parse_env(path: Path) -> tuple[dict[str, str], set[str]]:
        values: dict[str, str] = {}
        interpolated: set[str] = set()
        for raw_line in path.read_text(encoding="utf-8").splitlines():
            line = raw_line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, raw_value = line.split("=", 1)
            key = key.strip()
            value = raw_value.strip()
            quote = value[:1] if value[:1] in "\"'" else ""
            if quote:
                end = closing_quote(value, quote)
                trailing = value[end + 1 :].strip() if end != -1 else ""
                if end == -1 or (trailing and not trailing.startswith("#")):
                    raise SystemExit(f"invalid quoted value for {key}")
                if quote == "'":
                    value = value[1:end]
                else:
                    try:
                        value = ast.literal_eval(value[: end + 1])
                    except (SyntaxError, ValueError):
                        raise SystemExit(f"invalid quoted value for {key}") from None
            else:
                value = re.split(r"\s#", raw_value, maxsplit=1)[0].strip()
            if quote != "'" and "$" in value:
                interpolated.add(key)
            values[key] = value
        return values, interpolated

    def atomic_write_secret(path: Path, value: str) -> bool:
        try:
            existing = path.lstat()
        except FileNotFoundError:
            existing = None
        if existing is not None:
            if stat.S_ISLNK(existing.st_mode) or not stat.S_ISREG(existing.st_mode):
                raise SystemExit(f"refusing non-regular credential target: {path}")
            if stat.S_IMODE(existing.st_mode) != 0o600:
                raise SystemExit(f"existing credential file mode must be 0600: {path}")
            try:
                fd = os.open(path, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0))
                try:
                    current = b""
                    while chunk := os.read(fd, 65_536):
                        current += chunk
                finally:
                    os.close(fd)
            except PermissionError:
                raise SystemExit(
                    f"cannot read credential file: {path}; fix ownership: "
                    f'sudo chown -- "$(id -u):$(id -g)" {shlex.quote(str(path))}'
                ) from None
            if current == value.encode("utf-8"):
                return False
        temporary = path.with_name(f".{path.name}.tmp-{os.getpid()}")
        flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
        fd = os.open(temporary, flags, 0o600)
        try:
            try:
                pending = memoryview(value.encode("utf-8"))
                while pending:
                    written = os.write(fd, pending)
                    if written <= 0:
                        raise OSError(f"credential write made no progress: {path.name}")
                    pending = pending[written:]
                os.fsync(fd)
            finally:
                os.close(fd)
            os.replace(temporary, path)
        except BaseException:
            temporary.unlink(missing_ok=True)
            raise
        path.chmod(0o600)
        return True

    def secret_fingerprint(directory: Path) -> str:
        digest = hashlib.sha256()
        if directory.is_dir():
            for entry in sorted(directory.iterdir()):
                info = entry.lstat()
                digest.update(f"{entry.name}\0{info.st_mtime_ns}\0{info.st_size}\n".encode())
        return digest.hexdigest()

    def fingerprint_variable(service: str) -> str:
        return service.upper().replace("-", "_") + "_OWNER_SECRET_FINGERPRINT"


TRADINGAGENTS_MAPPING = {
    "ALPHA_VANTAGE_API_KEY": "alpha-vantage-api-key",
    "ANTHROPIC_API_KEY": "anthropic-api-key",
    "AWS_BEARER_TOKEN_BEDROCK": "aws-bearer-token-bedrock",
    "AZURE_OPENAI_API_KEY": "azure-openai-api-key",
    "BOK_ECOS_API_KEY": "bok-ecos-api-key",
    "DASHSCOPE_API_KEY": "dashscope-api-key",
    "DASHSCOPE_CN_API_KEY": "dashscope-cn-api-key",
    "DEEPSEEK_API_KEY": "deepseek-api-key",
    "FINNHUB_API_KEY": "finnhub-api-key",
    "FRED_API_KEY": "fred-api-key",
    "GOOGLE_API_KEY": "google-api-key",
    "GROQ_API_KEY": "groq-api-key",
    "KRX_OPENAPI_KEY": "krx-openapi-key",
    "MINIMAX_API_KEY": "minimax-api-key",
    "MINIMAX_CN_API_KEY": "minimax-cn-api-key",
    "MISTRAL_API_KEY": "mistral-api-key",
    "MOONSHOT_API_KEY": "moonshot-api-key",
    "NVIDIA_API_KEY": "nvidia-api-key",
    "OPENAI_API_KEY": "openai-api-key",
    "OPENAI_COMPATIBLE_API_KEY": "openai-compatible-api-key",
    "OPENDART_API_KEY": "opendart-api-key",
    "OPENROUTER_API_KEY": "openrouter-api-key",
    "REDDIT_CLIENT_ID": "reddit-client-id",
    "REDDIT_CLIENT_SECRET": "reddit-client-secret",
    "REDDIT_USER_AGENT": "reddit-user-agent",
    "SEC_API_USER_AGENT": "sec-api-user-agent",
    "XAI_API_KEY": "xai-api-key",
    "ZHIPU_API_KEY": "zhipu-api-key",
    "ZHIPU_CN_API_KEY": "zhipu-cn-api-key",
}

CONTEXT_SERVICE_MAPPING = {
    "BOK_ECOS_API_KEY": "bok-ecos-api-key",
    "FINNHUB_API_KEY": "finnhub-api-key",
    "FRED_API_KEY": "fred-api-key",
    "KRX_OPENAPI_KEY": "krx-openapi-key",
    "OPENDART_API_KEY": "opendart-api-key",
    "SEC_API_USER_AGENT": "sec-api-user-agent",
}

SERVICE_MAPPINGS = {
    "context-service": CONTEXT_SERVICE_MAPPING,
    "tradingagents-web": TRADINGAGENTS_MAPPING,
    "tradingagents-cli": TRADINGAGENTS_MAPPING,
    "api-gateway": {
        "FINNHUB_API_KEY": "finnhub-api-key",
        "KIS_PROD_APP": "kis-prod-app",
        "KIS_PROD_SEC": "kis-prod-sec",
        "KIS_HTS_ID": "kis-hts-id",
        "KIS_PROD_ACCOUNT": "kis-prod-account",
        "KIS_PROD_FUTURE_ACCOUNT": "kis-prod-future-account",
        "KIS_TOKEN": "kis-token",
        "KIS_USER_AGENT": "kis-user-agent",
        "KIWOOM_PROD_APP_KEY": "kiwoom-prod-app-key",
        "KIWOOM_PROD_SECRET_KEY": "kiwoom-prod-secret-key",
        "KIWOOM_PROD_ACCOUNT": "kiwoom-prod-account",
        "LS_PROD_ACCOUNT": "ls-prod-account",
        "LS_PROD_ACCOUNT_PASSWORD": "ls-prod-account-password",
        "TOSSINVEST_PROD_APP_KEY": "tossinvest-prod-app-key",
        "TOSSINVEST_PROD_SECRET_KEY": "tossinvest-prod-secret-key",
    },
    "ls-coordinator": {
        "LS_PROD_APP": "ls-prod-app",
        "LS_PROD_SEC": "ls-prod-sec",
    },
    # core-engine consumes exactly these nine owner files; broker keys, account
    # passwords and other services' keys never belong in this directory.
    "core-engine": {
        "KIS_PROD_APP": "kis-prod-app",
        "KIS_PROD_SEC": "kis-prod-sec",
        "KIS_HTS_ID": "kis-hts-id",
        "KIS_PROD_ACCOUNT": "kis-prod-account",
        "KIS_USER_AGENT": "kis-user-agent",
        "LS_PROD_ACCOUNT": "ls-prod-account",
        "KIWOOM_PROD_ACCOUNT": "kiwoom-prod-account",
        "KIWOOM_PROD_APP_KEY": "kiwoom-prod-app-key",
        "KIWOOM_PROD_SECRET_KEY": "kiwoom-prod-secret-key",
    },
}

SERVICE_DIRECTORIES = {
    "context-service": Path("context-service/credentials"),
    "tradingagents-web": Path("tradingagents-web"),
    "tradingagents-cli": Path("tradingagents-cli"),
    "api-gateway": Path("api-gateway"),
    "ls-coordinator": Path("ls-coordinator/credentials"),
    "core-engine": Path("core-engine"),
}


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--env-file", type=Path, default=Path(".env"))
    parser.add_argument("--secrets-root", type=Path, default=Path("data/secrets"))
    parser.add_argument(
        "--fingerprints",
        action="store_true",
        help="print NAME=fingerprint lines on stdout and the summary on stderr",
    )
    args = parser.parse_args()
    values, interpolated = parse_env(args.env_file)
    refused = sorted(
        name
        for mapping in SERVICE_MAPPINGS.values()
        for name in mapping
        if name in interpolated and values.get(name)
    )
    if refused:
        raise SystemExit(
            "credential values with $ interpolation are not supported "
            f"(single-quote the literal value): {', '.join(dict.fromkeys(refused))}"
        )
    counts: dict[str, int] = {}
    for service, mapping in SERVICE_MAPPINGS.items():
        root = args.secrets_root / SERVICE_DIRECTORIES[service]
        root.mkdir(parents=True, exist_ok=True, mode=0o700)
        root.chmod(0o700)
        written = 0
        for env_name, filename in mapping.items():
            value = values.get(env_name, "")
            if not value:
                continue
            written += int(atomic_write_secret(root / filename, value))
        counts[service] = written
    summary = ", ".join(
        f"{service}={count}" for service, count in sorted(counts.items())
    )
    message = f"materialized credential files (values suppressed): {summary}"
    if args.fingerprints:
        print(message, file=sys.stderr)
        for service in sorted(SERVICE_MAPPINGS):
            root = args.secrets_root / SERVICE_DIRECTORIES[service]
            print(f"{fingerprint_variable(service)}={secret_fingerprint(root)}")
    else:
        print(message)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
