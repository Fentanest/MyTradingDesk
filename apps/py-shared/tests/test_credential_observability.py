from __future__ import annotations

import json
import logging
import os

import pytest
from mtd_shared.credential_observability import (
    build_credential_status,
    latest_observations,
    normalize_observation_label,
    record_credential_observation,
)

EVENT_FIELDS = {
    "timestamp",
    "owner",
    "logical_credential",
    "operation_class",
    "success_failure_class",
}


def test_normalize_observation_label_and_errors() -> None:
    assert normalize_observation_label("  Alpha-Vantage ") == "alpha-vantage"
    with pytest.raises(
        ValueError, match="invalid credential observation label"
    ):
        normalize_observation_label("bad label")
    with pytest.raises(
        ValueError, match="invalid credential observation credential"
    ):
        normalize_observation_label("bad label", "credential")
    with pytest.raises(
        ValueError, match="invalid credential observation operation class"
    ):
        normalize_observation_label("", "operation class")
    with pytest.raises(
        ValueError, match="invalid credential observation success/failure class"
    ):
        normalize_observation_label("x" * 129, "success/failure class")


def test_record_writes_exact_compact_five_field_event(tmp_path) -> None:
    ledger = tmp_path / "state" / "credential-observations.jsonl"

    record_credential_observation(
        owner="owner-a",
        ledger_path=ledger,
        logical_credential=" Alpha-Vantage ",
        operation_class="Business",
        success_failure_class="Success",
    )

    assert ledger.parent.is_dir()
    line = ledger.read_text(encoding="utf-8")
    assert line.endswith("\n")
    assert ": " not in line
    event = json.loads(line)
    assert set(event) == EVENT_FIELDS
    assert event["owner"] == "owner-a"
    assert event["logical_credential"] == "alpha-vantage"
    assert event["operation_class"] == "business"
    assert event["success_failure_class"] == "success"
    assert ledger.stat().st_mode & 0o777 == 0o640
    assert ledger.with_suffix(".lock").exists()


def test_field_labels_drive_validation_messages(tmp_path) -> None:
    ledger = tmp_path / "credentials.jsonl"
    with pytest.raises(ValueError, match="invalid credential observation credential"):
        record_credential_observation(
            owner="owner-a",
            ledger_path=ledger,
            logical_credential="bad label",
            operation_class="business",
            success_failure_class="success",
            field_labels=("credential", "operation class", "success/failure class"),
        )
    assert not ledger.exists()


def test_latest_observations_tracks_success_failure_and_skips_bad_lines(tmp_path) -> None:
    ledger = tmp_path / "credential-observations.jsonl"
    first = {
        "timestamp": "2026-01-01T00:00:00+00:00",
        "owner": "owner-a",
        "logical_credential": "alpha",
        "operation_class": "business",
        "success_failure_class": "success",
    }
    second = {
        "timestamp": "2026-01-01T00:00:01+00:00",
        "owner": "owner-a",
        "logical_credential": "alpha",
        "operation_class": "quota",
        "success_failure_class": "failure",
    }
    missing_field = dict(second, logical_credential="beta")
    missing_field.pop("owner")
    lines = [
        "not-json",
        json.dumps([]),
        json.dumps(missing_field),
        json.dumps({**second, "logical_credential": "UPPER"}),
        json.dumps(first),
        json.dumps(second),
    ]
    ledger.write_text("\n".join(lines) + "\n", encoding="utf-8")

    latest = latest_observations(ledger)

    assert latest == {
        "alpha": {
            "last_observed_at": second["timestamp"],
            "last_operation_class": "quota",
            "last_result_class": "failure",
            "last_success_at": first["timestamp"],
            "last_failure_at": second["timestamp"],
        }
    }
    assert latest_observations(tmp_path / "missing.jsonl") == {}


def test_record_appends_events_and_latest_reflects_last_event(tmp_path) -> None:
    ledger = tmp_path / "nested" / "credential-observations.jsonl"
    record_credential_observation(
        owner="owner-a",
        ledger_path=ledger,
        logical_credential="alpha",
        operation_class="business",
        success_failure_class="success",
    )
    record_credential_observation(
        owner="owner-a",
        ledger_path=ledger,
        logical_credential="alpha",
        operation_class="quota",
        success_failure_class="failure",
    )

    events = [
        json.loads(line)
        for line in ledger.read_text(encoding="utf-8").splitlines()
    ]
    latest = latest_observations(ledger)

    assert len(events) == 2
    assert latest["alpha"]["last_operation_class"] == "quota"
    assert latest["alpha"]["last_result_class"] == "failure"
    assert latest["alpha"]["last_success_at"] == events[0]["timestamp"]
    assert latest["alpha"]["last_failure_at"] == events[1]["timestamp"]


def test_record_rejects_ledger_symlink_and_logs_warning(tmp_path, caplog) -> None:
    target = tmp_path / "target.jsonl"
    target.write_text("original\n", encoding="utf-8")
    ledger = tmp_path / "credential-observations.jsonl"
    ledger.symlink_to(target)
    custom_logger = logging.getLogger("mtd_shared_test_logger")

    with caplog.at_level(logging.WARNING, logger="mtd_shared_test_logger"):
        record_credential_observation(
            owner="owner-a",
            ledger_path=ledger,
            logical_credential="alpha",
            operation_class="business",
            success_failure_class="success",
            lock=None,
            logger=custom_logger,
        )

    assert "credential observation recorder is unavailable" in caplog.text
    assert target.read_text(encoding="utf-8") == "original\n"


def test_record_swallows_oserror_when_parent_cannot_be_created(tmp_path, caplog) -> None:
    blocker = tmp_path / "blocker"
    blocker.write_text("not a directory", encoding="utf-8")
    ledger = blocker / "credential-observations.jsonl"
    custom_logger = logging.getLogger("mtd_shared_test_logger")

    with caplog.at_level(logging.WARNING, logger="mtd_shared_test_logger"):
        record_credential_observation(
            owner="owner-a",
            ledger_path=ledger,
            logical_credential="alpha",
            operation_class="business",
            success_failure_class="success",
            lock=None,
            logger=custom_logger,
        )

    assert "credential observation recorder is unavailable" in caplog.text


def test_build_credential_status_shape_and_configuration(tmp_path, monkeypatch) -> None:
    ledger = tmp_path / "credential-observations.jsonl"
    monkeypatch.setenv("ALPHA_VANTAGE_API_KEY", "configured")
    monkeypatch.delenv("OPENAI_API_KEY", raising=False)
    record_credential_observation(
        owner="owner-a",
        ledger_path=ledger,
        logical_credential="alpha",
        operation_class="business",
        success_failure_class="success",
    )

    status = build_credential_status(
        owner="owner-a",
        ledger_path=ledger,
        declared=(
            ("alpha", "api_key", "ALPHA_VANTAGE_API_KEY"),
            ("openai", "api_key", "OPENAI_API_KEY"),
        ),
    )

    assert status == {
        "credentials": [
            {
                "id": "alpha",
                "owner": "owner-a",
                "credential_kind": "api_key",
                "configured": True,
                "last_operation_class": "business",
                "last_result_class": "success",
                "last_observed_at": json.loads(
                    ledger.read_text(encoding="utf-8")
                )["timestamp"],
                "last_success_at": json.loads(
                    ledger.read_text(encoding="utf-8")
                )["timestamp"],
                "last_failure_at": "",
            },
            {
                "id": "openai",
                "owner": "owner-a",
                "credential_kind": "api_key",
                "configured": False,
                "last_operation_class": "",
                "last_result_class": "",
                "last_observed_at": "",
                "last_success_at": "",
                "last_failure_at": "",
            },
        ]
    }
    assert os.environ["ALPHA_VANTAGE_API_KEY"] == "configured"
