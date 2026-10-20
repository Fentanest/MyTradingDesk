"""Shared name checks for the fixed N13 selections; never execute test sources."""
import ast
import re


def check_names(actual, expected):
    assert expected and len(set(expected)) == len(expected), 'empty/duplicate selection'
    missing = sorted(set(expected) - set(actual))
    assert not missing, 'undefined selected tests: ' + ', '.join(missing)


def defined_tests(path):
    source = path.read_text(encoding='utf-8')
    if path.suffix == '.py':
        return [node.name for node in ast.walk(ast.parse(source))
                if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef))
                and node.name.startswith('test_')]
    source = re.sub(r'/\*.*?\*/', '', source, flags=re.S)
    if path.suffix == '.go':
        return re.findall(r'^func\s+(Test\w+)\s*\(', source, re.M)
    # The fixed frontend suites use literal, top-level node:test titles.
    return [ast.literal_eval(match.group(1)) for match in re.finditer(
        r'''^\s*(?:test|it)\s*\(\s*((?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'))\s*,''',
        source, re.M)]


def check_selection(base, selection):
    assert selection['files'], 'empty file selection'
    actual = [name for file in selection['files'] for name in defined_tests(base / file)]
    check_names(actual, selection['tests'])
    return len(selection['tests'])
