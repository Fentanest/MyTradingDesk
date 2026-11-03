from service import db, storage


def test_storage_passes_the_requested_ttl_to_both_durable_cache_reads(tmp_path, monkeypatch):
    from storage_test_support import patch_storage_settings
    patch_storage_settings(tmp_path, monkeypatch)
    calls = []
    def load(*args, **kwargs):
        calls.append((args, kwargs))
        return None
    monkeypatch.setattr(db, 'load_bundle', load)
    monkeypatch.setattr(db, 'load_latest_bundle', load)
    assert storage.load_cached_bundle('kr', '086520', 900, '2026-11-04', 'community') is None
    assert storage.load_latest_bundle('kr', '086520', 86400, 'community') is None
    assert [kw['ttl_seconds'] for _, kw in calls] == [900, 86400]


def test_db_expiry_is_bound_to_last_store_not_unchanged_content_date(monkeypatch):
    queries = []
    class Cursor:
        def __enter__(self): return self
        def __exit__(self, *args): pass
        def execute(self, sql, params): queries.append((sql, params))
        def fetchone(self): return None
    class Connection:
        def cursor(self): return Cursor()
    monkeypatch.setattr(db, 'is_enabled', lambda: True)
    monkeypatch.setattr(db, '_get_conn', lambda: Connection())
    assert db.load_bundle('kr', '086520', '2026-11-04', 'community', ttl_seconds=900) is None
    assert db.load_latest_bundle('kr', '086520', 'community', ttl_seconds=900) is None
    for sql, params in queries:
        assert "stored_at >= now() - (%s * interval '1 second')" in sql
        assert params[-1] == 900
        assert 'generated_at' not in sql
