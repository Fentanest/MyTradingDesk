"""Unit tests for the context-service DB layer that need no database.

Integration against a real Postgres is exercised separately; here we only verify
the pure logic (content hashing) and the safe no-op behaviour when no DATABASE_URL
is configured so the service keeps working off file storage.
"""
from __future__ import annotations

import importlib
import os


def _fresh_db_module(monkeypatch, database_url: str = ""):
    monkeypatch.setenv("CONTEXT_SERVICE_DATABASE_URL", database_url)
    monkeypatch.setenv("DATABASE_URL", "")
    # config caches settings via lru_cache; clear so the env takes effect.
    from service import config

    config.get_settings.cache_clear()
    from service import db as db_module

    return importlib.reload(db_module)


def test_disabled_without_database_url(monkeypatch):
    db = _fresh_db_module(monkeypatch, "")
    assert db.is_enabled() is False
    # All operations must be safe no-ops / empty when disabled.
    db.store_bundle({"market": "KR", "ticker": "005930", "panels": {"a": 1}})
    assert db.load_bundle("KR", "005930", "latest") is None
    assert db.load_latest_bundle("KR", "005930") is None
    assert db.revision_count("KR", "005930") == 0


def test_content_hash_ignores_volatile_fields(monkeypatch):
    db = _fresh_db_module(monkeypatch, "")
    base = {
        "market": "KR",
        "ticker": "005930",
        "panels": {"news": ["a", "b"]},
        "analyst_blocks": {"tech": "x"},
        "overview": {"name": "Samsung"},
    }
    a = dict(base, generated_at="2026-06-11T00:00:00Z")
    b = dict(base, generated_at="2026-06-11T09:99:99Z", stored_at="whatever")
    # Same scraped content but different timestamps -> same hash.
    assert db.content_hash(a) == db.content_hash(b)
    # Changed scraped content -> different hash.
    c = dict(base, panels={"news": ["a", "b", "c"]})
    assert db.content_hash(c) != db.content_hash(a)


def test_profile_from_company_overview_bundle(monkeypatch):
    db = _fresh_db_module(monkeypatch, "")
    profile = db._profile_from_bundle(
        {
            "market": "kr",
            "ticker": "000660",
            "analysis_date": "2026-06-15",
            "overview": {"requested_ticker": "000660", "normalized_ticker": "000660.KS"},
            "panels": {
                "company_overview": {
                    "meta": {
                        "company_profile": {
                            "ticker": "000660",
                            "name": "에스케이하이닉스(주)",
                            "english_name": "SK hynix Inc.",
                            "ceo": "곽노정",
                        }
                    }
                }
            },
        }
    )

    assert profile is not None
    assert profile["market"] == "kr"
    assert profile["symbol"] == "000660"
    assert profile["name"] == "에스케이하이닉스(주)"
    assert profile["source"] == "context_bundle"
    assert profile["metadata"]["profile"]["english_name"] == "SK hynix Inc."


def test_profile_from_bundle_uses_ticker_when_profile_has_no_ticker(monkeypatch):
    db = _fresh_db_module(monkeypatch, "")
    profile = db._profile_from_bundle(
        {
            "market": "us",
            "ticker": "AAPL",
            "analysis_date": "2026-06-15",
            "panels": {
                "company_overview": {
                    "meta": {
                        "company_profile": {
                            "name": "Apple Inc.",
                            "sector": "Technology",
                            "industry": "Consumer Electronics",
                        }
                    }
                }
            },
        }
    )

    assert profile is not None
    assert profile["market"] == "us"
    assert profile["symbol"] == "AAPL"
    assert profile["name"] == "Apple Inc."
    assert profile["sector"] == "Technology"
    assert profile["industry"] == "Consumer Electronics"
