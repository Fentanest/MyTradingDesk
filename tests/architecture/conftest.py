"""아키텍처 계약 파일의 설명형 파일명을 pytest 디렉터리 수집에 연결한다.

이 디렉터리는 오래전부터 ``compose_contracts.py``처럼 ``test_`` 접두사 없는
설명형 파일명을 사용한다. 파일이나 ``*.py``를 명시하면 pytest가 initial path로
수집하지만, 디렉터리만 넘기면 기본 ``test_*.py`` 규약 때문에 0건이 된다.
디렉터리/상위 tests 수집일 때만 이 훅이 모듈을 만들고, 명시 파일·glob은 pytest
기본 수집기에 맡겨 같은 테스트가 두 번 실행되지 않게 한다.
"""

from pathlib import Path
import ast
import io
import json
import re
import textwrap
import tokenize
from functools import lru_cache

import pytest


ARCHITECTURE_DIR = Path(__file__).parent.resolve()


_C_LITERAL = (
    r'\br(?P<raw_hashes>#{0,16})"[\s\S]*?"(?P=raw_hashes)'
    r'|"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\\n])*\'|`(?:\\.|[^`\\])*`'
)


@lru_cache(maxsize=256)
def code_without_comments(source: str, *, nested: bool = False) -> str:
    """Mask C-family comments, preserving literals, offsets and line breaks.

    Not for Python, shell, YAML, or regex/template-expression parsing.
    """
    pattern = re.compile(_C_LITERAL + r'|//[^\n]*|/\*')
    cursor = 0
    result = []
    while match := pattern.search(source, cursor):
        result.append(source[cursor:match.start()])
        end = match.end()
        if match[0] == "/*":
            depth = 1
            while depth:
                boundary = re.search(r"/\*|\*/", source[end:])
                assert boundary is not None, "unterminated block comment"
                if boundary[0] == "*/":
                    depth -= 1
                elif nested:
                    depth += 1
                end += boundary.end()
        if match[0].startswith(("//", "/*")):
            result.append(re.sub(r"[^\n]", " ", source[match.start():end]))
        else:
            result.append(match[0])
        cursor = end
    return "".join(result) + source[cursor:]


@lru_cache(maxsize=256)
def normalize_source(source: str, *, language: str = "c") -> str:
    """Compare positive code fragments while preserving literal spelling.

    C-family fragments keep quote kinds and leading zeros; comments are masked.
    Rust selects language="rust" for nested comments. TypeScript may select
    language="ts" to equate unescaped single/double-quoted strings only.
    Python MUST select language="python": tokenize keeps logical NEWLINE,
    INDENT and DEDENT (but ignores indentation width and continuation layout).
    Never use for CSS selectors, shell, YAML, forbidden-pattern assertions, or
    as proof of block scope/execution. Use their parser or explicit comparison.
    C-family newline-sensitive statements need a separate structural assertion.
    """
    if language == "python":
        tokens = []
        stream = tokenize.generate_tokens(io.StringIO(textwrap.dedent(source)).readline)
        try:
            for item in stream:
                kind, token = item.type, item.string
                if kind in (tokenize.COMMENT, tokenize.NL, tokenize.ENDMARKER):
                    continue
                if kind in (tokenize.INDENT, tokenize.DEDENT, tokenize.NEWLINE):
                    token = tokenize.tok_name[kind]
                elif kind == tokenize.STRING and token.startswith(("'", '"')):
                    token = repr(ast.literal_eval(token))
                elif kind == tokenize.NUMBER:
                    token = token.replace("_", "")
                tokens.append(token)
        except tokenize.TokenError as error:
            # Existing contracts also compare open call/dict prefixes.
            assert error.args[0] in ("EOF in multi-line statement", "unexpected EOF in multi-line statement"), error
        # A fragment may end before its enclosing statement/block ends.
        while tokens and tokens[-1] in ("NEWLINE", "DEDENT"):
            tokens.pop()
        return "\x1f" + "\x1f".join(tokens) + "\x1f"
    assert language in ("c", "rust", "ts"), language
    tokens = re.finditer(
        _C_LITERAL
        + r'|(?:0[xX][\da-fA-F_]+|0[oO][0-7_]+|\d[\d_]*(?:\.[\d_]+)?)'
        r'|[\w$]+|===|!==|=>|:=|==|!=|<=|>=|&&|\|\||\+\+|--|'
        r'\*\*|::|->|\?\.|\s+|[^\s]',
        code_without_comments(source, nested=language == "rust"),
    )
    result = []
    for match in tokens:
        token = match[0]
        if token.isspace():
            if "\n" in token and result and result[-1] in ("return", "throw", "break", "continue", "yield"):
                result.append("NEWLINE")
            continue
        if re.fullmatch(r"\d[\d_]*", token):
            token = token.replace("_", "")
        elif language == "ts" and token.startswith(("'", '"')) and "\\" not in token:
            token = json.dumps(token[1:-1], ensure_ascii=False)
        result.append(token)
    # Delimit both ends so a symbol/value cannot match part of another token.
    return "\x1f" + "\x1f".join(result) + "\x1f"


def parse_entries(source: str, pattern: str) -> list[tuple[str, ...]]:
    """Consume an entire small table body; reject skipped/unknown entries.

    The caller supplies separators in pattern and checks duplicate keys before
    building a dict/set. Not a general language parser or a substring search.
    """
    source = code_without_comments(source).strip()
    entries = []
    cursor = 0
    while cursor < len(source):
        match = re.compile(pattern, re.S).match(source, cursor)
        assert match is not None, f"unparsed table remainder: {source[cursor:cursor + 100]!r}"
        assert match.end() > cursor
        entries.append(match.groups())
        cursor = match.end()
    assert entries, "empty table"
    return entries


def braced_body(source: str, opening: int) -> str:
    """Extract one C-family brace body without treating literals as braces."""
    source = code_without_comments(source)
    assert source[opening] == "{"
    depth = 0
    for match in re.finditer(_C_LITERAL + r"|[{}]", source[opening:]):
        if match[0] == "{":
            depth += 1
        elif match[0] == "}":
            depth -= 1
            if depth == 0:
                return source[opening + 1:opening + match.start()]
    raise AssertionError("unterminated brace body")


def pytest_collect_file(
    file_path: Path,
    parent: pytest.Collector,
) -> pytest.Module | None:
    if (
        file_path.parent.resolve() != ARCHITECTURE_DIR
        or file_path.suffix != ".py"
        or file_path.name in {"__init__.py", "conftest.py"}
        or file_path.name.startswith("_")
        or parent.session.isinitpath(file_path)
    ):
        return None
    return pytest.Module.from_parent(parent, path=file_path)
