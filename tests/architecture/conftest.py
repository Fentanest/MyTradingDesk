"""아키텍처 계약 파일의 설명형 파일명을 pytest 디렉터리 수집에 연결한다.

이 디렉터리는 오래전부터 ``compose_contracts.py``처럼 ``test_`` 접두사 없는
설명형 파일명을 사용한다. 파일이나 ``*.py``를 명시하면 pytest가 initial path로
수집하지만, 디렉터리만 넘기면 기본 ``test_*.py`` 규약 때문에 0건이 된다.
디렉터리/상위 tests 수집일 때만 이 훅이 모듈을 만들고, 명시 파일·glob은 pytest
기본 수집기에 맡겨 같은 테스트가 두 번 실행되지 않게 한다.
"""

from pathlib import Path
import ast
import json
import re
import warnings
from functools import lru_cache

import pytest


ARCHITECTURE_DIR = Path(__file__).parent.resolve()


@lru_cache(maxsize=256)
def normalize_source(source: str) -> str:
    """Compare code tokens, not layout; keep literal values and token boundaries.

    Only positive source-fragment contracts use this. In particular, never feed
    its output to a forbidden-pattern (``not in``) assertion. Quoted whitespace
    is data, and operators, argument order and statement order remain intact.
    This is lexical normalization, not proof of execution or an AST substitute.
    Python imports and JSX attributes are checked separately with their ASTs.
    """
    tokens = re.findall(
        r'"""[\s\S]*?"""|\'\'\'[\s\S]*?\'\'\''
        r'|"(?:\\.|[^"\\\n])*"|\'(?:\\.|[^\'\\\n])*\''
        r'|`(?:\\.|[^`\\])*`'
        r'|(?:0[xX][\da-fA-F_]+|0[oO][0-7_]+|\d[\d_]*(?:\.[\d_]+)?)'
        r'|[\w$]+|===|!==|=>|:=|==|!=|<=|>=|&&|\|\||\+\+|--|'
        r'\*\*|::|->|\?\.|[^\s]',
        source,
    )
    result = []
    for token in tokens:
        if token.startswith(("'", '"')):
            try:
                # Other languages permit escapes Python warns about (e.g. \s).
                with warnings.catch_warnings():
                    warnings.simplefilter("ignore", SyntaxWarning)
                    token = json.dumps(ast.literal_eval(token), ensure_ascii=False)
            except (ValueError, SyntaxError):
                # Foreign-language escape syntax: preserve its content exactly.
                token = json.dumps(token[1:-1], ensure_ascii=False)
        elif re.fullmatch(r"\d[\d_]*", token):
            token = str(int(token.replace("_", "")))
        result.append(token)
    # Delimit both ends so a symbol/value cannot match part of another token.
    return "\x1f" + "\x1f".join(result) + "\x1f"


def pytest_collect_file(
    file_path: Path,
    parent: pytest.Collector,
) -> pytest.Module | None:
    if (
        file_path.parent.resolve() != ARCHITECTURE_DIR
        or file_path.suffix != ".py"
        or file_path.name in {"__init__.py", "conftest.py"}
        or parent.session.isinitpath(file_path)
    ):
        return None
    return pytest.Module.from_parent(parent, path=file_path)
