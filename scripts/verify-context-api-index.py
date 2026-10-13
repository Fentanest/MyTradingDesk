#!/usr/bin/env python3
"""Verify the context-service route index independently from broker specs.

The route contract is explicit and source-backed. Importing the FastAPI app was
rejected because it starts service initialization and background schedulers;
the verifier parses decorators from ``service/app.py`` without executing it.
Broker files are intentionally outside this check and belong to
``verify-api-spec-index.py``.
"""

from __future__ import annotations

import argparse
import ast
import collections
import re
import sys
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[1]
SOURCE_PATH = REPO_ROOT / "apps/context-service/service/app.py"
INDEX_PATH = REPO_ROOT / "docs/broker-apis/README.md"
HTTP_METHODS = frozenset(
    {"get", "post", "put", "patch", "delete", "options", "head", "websocket"}
)

# Do not derive this expected set from the current source. A route change must
# update both this manifest and the human index in the same commit.
EXPECTED_ROUTES = (
    ("POST", "/api/ops/source-maintenance/start", "운영"),
    ("GET", "/api/ops/source-maintenance/status", "운영"),
    ("POST", "/api/ops/source-maintenance/end", "운영"),
    ("POST", "/api/ops/sec/recovery-probe", "운영"),
    ("POST", "/api/ops/cftc/refresh", "운영"),
    ("GET", "/health/live", "헬스"),
    ("GET", "/health/ready", "헬스"),
    ("GET", "/health", "헬스"),
    ("GET", "/health/sources", "헬스"),
    ("GET", "/health/profiles", "헬스"),
    ("GET", "/health/board", "헬스"),
    ("GET", "/diagnostics/credential-status", "진단"),
    ("POST", "/diagnostics/credentials/{credential_id}/validate", "진단"),
    ("GET", "/api/cache/instruments/{market}/{symbol}", "캐시"),
    ("POST", "/api/cache/instruments", "캐시"),
    ("GET", "/api/cache/breakeven/{account_scope}/{market}/{symbol}", "캐시"),
    ("POST", "/api/cache/breakeven", "캐시"),
    ("GET", "/api/context/{market}/{ticker}/bundle", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/updates", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/headlines", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/community", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/financials", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/reports", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/official", "컨텍스트 조회"),
    ("GET", "/api/context/{market}/{ticker}/company-overview", "컨텍스트 조회"),
    ("GET", "/sources/{market}/{ticker}/{source_scope}", "컨텍스트 조회"),
    ("POST", "/api/context/{market}/{ticker}/refresh", "컨텍스트 제어"),
    ("POST", "/api/context/{market}/{ticker}/prefetch", "컨텍스트 제어"),
    ("GET", "/api/nps/holdings", "NPS"),
    ("GET", "/api/nps/briefing", "NPS"),
    ("POST", "/api/nps/refresh", "NPS"),
)


class ContractError(RuntimeError):
    """The route source and checked-in index have drifted."""


def require(condition: bool, message: str) -> None:
    if not condition:
        raise ContractError(message)


def source_routes() -> tuple[tuple[str, str], ...]:
    tree = ast.parse(SOURCE_PATH.read_text(encoding="utf-8"), filename=str(SOURCE_PATH))
    routes: list[tuple[str, str]] = []
    for node in ast.walk(tree):
        if not isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            continue
        for decorator in node.decorator_list:
            if not isinstance(decorator, ast.Call) or not isinstance(
                decorator.func, ast.Attribute
            ):
                continue
            owner = decorator.func.value
            method = decorator.func.attr.lower()
            if (
                not isinstance(owner, ast.Name)
                or owner.id != "app"
                or method not in HTTP_METHODS
            ):
                continue
            require(decorator.args, f"라우트 decorator 경로 인자 누락: {node.name}")
            route_arg = decorator.args[0]
            require(
                isinstance(route_arg, ast.Constant)
                and isinstance(route_arg.value, str),
                f"라우트 경로는 문자열 상수여야 합니다: {node.name}",
            )
            routes.append((method.upper(), route_arg.value))
    return tuple(routes)


def documented_route_block() -> str:
    index = INDEX_PATH.read_text(encoding="utf-8-sig")
    start_marker = "<!-- context-service-routes:start -->"
    end_marker = "<!-- context-service-routes:end -->"
    require(
        index.count(start_marker) == 1,
        "context-service 라우트 시작 marker가 정확히 1개여야 합니다",
    )
    require(
        index.count(end_marker) == 1,
        "context-service 라우트 종료 marker가 정확히 1개여야 합니다",
    )
    start = index.index(start_marker) + len(start_marker)
    end = index.index(end_marker, start)
    heading_prefix = index[:start]
    require(
        "### Context-Service 현행 라우트 (31개)" in heading_prefix,
        "context-service 31개 제목 누락",
    )
    return index[start:end]


def check() -> None:
    expected = tuple((method, path) for method, path, _category in EXPECTED_ROUTES)
    require(
        len(expected) == 31, f"명시 라우트 허용목록은 31개여야 합니다: {len(expected)}"
    )
    require(
        len(expected) == len(set(expected)), "명시 라우트 허용목록에 중복이 있습니다"
    )

    actual = source_routes()
    require(
        len(actual) == len(set(actual)),
        "service/app.py에 중복 method/path 라우트가 있습니다",
    )
    missing = sorted(set(expected) - set(actual))
    unexpected = sorted(set(actual) - set(expected))
    require(not missing, f"service/app.py 라우트 누락: {missing}")
    require(not unexpected, f"service/app.py 허용목록 밖 라우트: {unexpected}")

    route_block = documented_route_block()
    documented_tokens = re.findall(
        r"`(GET|POST|PUT|PATCH|DELETE|OPTIONS|HEAD|WEBSOCKET) ([^`]+)`", route_block
    )
    require(
        len(documented_tokens) == len(set(documented_tokens)),
        "문서 라우트 표에 중복이 있습니다",
    )
    require(
        set(documented_tokens) == set(expected),
        "문서 라우트 표와 명시 허용목록이 일치하지 않습니다",
    )
    for method, path, category in EXPECTED_ROUTES:
        token = f"`{method} {path}`"
        row = next((line for line in route_block.splitlines() if token in line), "")
        require(
            row.startswith(f"| {category} |"),
            f"라우트 분류 불일치: {method} {path} -> {category}",
        )

    counts = collections.Counter(
        category for _method, _path, category in EXPECTED_ROUTES
    )
    summary = ", ".join(f"{category} {count}" for category, count in counts.items())
    print(f"context-service API 인덱스 통과: {len(expected)} routes ({summary})")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--check", action="store_true", help="소스·명시 허용목록·문서 인덱스를 대조"
    )
    args = parser.parse_args()
    if not args.check:
        parser.error("--check가 필요합니다")
    try:
        check()
    except (ContractError, OSError, SyntaxError) as exc:
        print(f"context-service API 인덱스 실패: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
