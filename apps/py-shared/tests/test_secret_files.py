from __future__ import annotations

import os

import pytest
from mtd_shared.secret_files import (
    SecretFileError,
    load_owner_secret_files,
    parse_required_filenames,
)

ALLOWLIST = {
    "finnhub-api-key": "FINNHUB_API_KEY",
    "openai-api-key": "OPENAI_API_KEY",
}


def write_secret(root, name: str, value: str | bytes = "secret", mode: int = 0o600):
    path = root / name
    if isinstance(value, bytes):
        path.write_bytes(value)
    else:
        path.write_text(value, encoding="utf-8")
    path.chmod(mode)
    return path


def load(directory=None, **kwargs):
    kwargs.setdefault("allowlist", ALLOWLIST)
    kwargs.setdefault("dir_env_var", "TEST_CREDENTIALS_DIR")
    kwargs.setdefault("required_env_var", "TEST_REQUIRED_CREDENTIAL_FILES")
    return load_owner_secret_files(directory, **kwargs)


def test_parse_required_filenames_trims_dedupes_and_rejects_unknown() -> None:
    assert parse_required_filenames(
        " openai-api-key, finnhub-api-key,,openai-api-key ", ALLOWLIST
    ) == {"openai-api-key", "finnhub-api-key"}
    assert parse_required_filenames("", ALLOWLIST) == set()
    with pytest.raises(
        SecretFileError,
        match="credential filename is not allowlisted",
    ) as excinfo:
        parse_required_filenames("z-extra,a-extra", ALLOWLIST)
    assert str(excinfo.value) == (
        "credential filename is not allowlisted: ['a-extra', 'z-extra']"
    )


def test_unset_or_empty_directory_returns_empty(monkeypatch) -> None:
    monkeypatch.delenv("TEST_CREDENTIALS_DIR", raising=False)
    assert load() == {}
    monkeypatch.setenv("TEST_CREDENTIALS_DIR", "  ")
    assert load() == {}


def test_directory_must_exist_and_be_real_directory(tmp_path) -> None:
    missing = tmp_path / "missing"
    with pytest.raises(SecretFileError) as excinfo:
        load(missing)
    assert str(excinfo.value) == f"credential directory is missing: {missing}"

    regular_file = tmp_path / "not-a-dir"
    regular_file.write_text("x", encoding="utf-8")
    with pytest.raises(SecretFileError) as excinfo:
        load(regular_file)
    assert str(excinfo.value) == (
        f"credential directory is not a real directory: {regular_file}"
    )

    real_dir = tmp_path / "real"
    real_dir.mkdir()
    symlink = tmp_path / "linked"
    symlink.symlink_to(real_dir, target_is_directory=True)
    with pytest.raises(SecretFileError) as excinfo:
        load(symlink)
    assert str(excinfo.value) == (
        f"credential directory is not a real directory: {symlink}"
    )


def test_loads_allowlisted_files_and_preserves_trimming_and_env(
    tmp_path, monkeypatch
) -> None:
    monkeypatch.delenv("OPENAI_API_KEY", raising=False)
    monkeypatch.delenv("FINNHUB_API_KEY", raising=False)
    write_secret(tmp_path, "openai-api-key", "sk-file\r\n")
    write_secret(tmp_path, "finnhub-api-key", "finnhub-value\n")

    loaded = load(tmp_path, required_files={"openai-api-key", "finnhub-api-key"})

    assert loaded == {
        "FINNHUB_API_KEY": "finnhub-value",
        "OPENAI_API_KEY": "sk-file",
    }
    assert os.environ["FINNHUB_API_KEY"] == "finnhub-value"
    assert os.environ["OPENAI_API_KEY"] == "sk-file"


def test_environment_selection_and_required_list(tmp_path, monkeypatch) -> None:
    write_secret(tmp_path, "openai-api-key", "env-value")
    monkeypatch.setenv("TEST_CREDENTIALS_DIR", str(tmp_path))
    monkeypatch.setenv(
        "TEST_REQUIRED_CREDENTIAL_FILES", "openai-api-key, finnhub-api-key"
    )
    with pytest.raises(SecretFileError) as excinfo:
        load()
    assert str(excinfo.value) == (
        "required credential file is missing: ['finnhub-api-key']"
    )

    monkeypatch.setenv("TEST_REQUIRED_CREDENTIAL_FILES", "openai-api-key")
    assert load() == {"OPENAI_API_KEY": "env-value"}


def test_rejects_unallowlisted_file_or_required_name(tmp_path, monkeypatch) -> None:
    write_secret(tmp_path, "extra-b")
    write_secret(tmp_path, "extra-a")
    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path, required_files=set())
    assert str(excinfo.value) == (
        "credential directory contains an unallowlisted filename: "
        "['extra-a', 'extra-b']"
    )

    other = tmp_path / "other"
    other.mkdir()
    write_secret(other, "openai-api-key")
    with pytest.raises(SecretFileError) as excinfo:
        load(other, required_files={"not-in-allowlist"})
    assert str(excinfo.value) == (
        "credential filename is not allowlisted: ['not-in-allowlist']"
    )


def test_rejects_missing_required_file(tmp_path) -> None:
    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path, required_files={"openai-api-key"})
    assert str(excinfo.value) == (
        "required credential file is missing: ['openai-api-key']"
    )


def test_rejects_symlink_file_via_nofollow(tmp_path) -> None:
    root = tmp_path / "secrets"
    root.mkdir()
    target = write_secret(tmp_path, "target", "secret")
    (root / "openai-api-key").symlink_to(target)

    with pytest.raises(SecretFileError) as excinfo:
        load(root)

    assert str(excinfo.value) == (
        "credential file cannot be opened safely: openai-api-key"
    )
    assert "secret" not in os.environ.values()


def test_rejects_non_regular_file(tmp_path) -> None:
    (tmp_path / "openai-api-key").mkdir()

    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path)

    assert str(excinfo.value) == (
        "credential file is not regular: openai-api-key"
    )


def test_rejects_loose_permissions(tmp_path) -> None:
    write_secret(tmp_path, "openai-api-key", "secret", mode=0o640)

    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path)

    assert str(excinfo.value) == (
        "credential file mode must be 0600: openai-api-key"
    )


def test_enforces_max_bytes_boundary(tmp_path) -> None:
    write_secret(tmp_path, "openai-api-key", b"12345")

    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path, max_bytes=4)
    assert str(excinfo.value) == (
        "credential file is too large: openai-api-key"
    )

    assert load(tmp_path, max_bytes=5) == {"OPENAI_API_KEY": "12345"}


def test_rejects_invalid_utf8(tmp_path) -> None:
    write_secret(tmp_path, "openai-api-key", b"\xff\xfe")

    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path)

    assert str(excinfo.value) == (
        "credential file is not UTF-8: openai-api-key"
    )


def test_rejects_empty_content_after_line_trimming(tmp_path) -> None:
    write_secret(tmp_path, "openai-api-key", "\r\n\n")

    with pytest.raises(SecretFileError) as excinfo:
        load(tmp_path)

    assert str(excinfo.value) == (
        "credential file is empty: openai-api-key"
    )
