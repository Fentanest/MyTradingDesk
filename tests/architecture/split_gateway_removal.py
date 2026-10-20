"""P4-c: removed gateway entrypoints and single PROD transport ownership."""
from pathlib import Path

from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]
GATEWAY = ROOT / "apps/open-trading-api/api-gateway-go"
COORDINATOR = ROOT / "apps/open-trading-api/ls-coordinator"


def test_p4c_removed_routes_do_not_return_and_wts_history_stays_mounted():
    main = (GATEWAY / "main.go").read_text()
    for registration in ("RegisterBacktest", "RegisterNps", "RegisterCandleIngestion", "RegisterCandleIngestionPublic"):
        assert registration not in main
    for filename in ("backtest.go", "candle_ingestion.go", "coordinate_retry.go", "ingestion_observability.go", "market_overseas_chart_ax.go", "nps.go"):
        assert not (GATEWAY / "handlers" / filename).exists()
    history = (GATEWAY / "handlers/history_cache_kis.go").read_text()
    assert normalize_source('RegisterWTSHistory(app.Group("/internal/candle-ingestion"), deps)') in normalize_source(main)
    assert normalize_source('g.Get("/history-cache/:symbol", privateHistoryCacheKIS(d))') in normalize_source(history)
    provider = (ROOT / "apps/open-trading-api/core-engine-rust/src/history_cache/provider.rs").read_text()
    assert '/internal/candle-ingestion/history-cache/{}' in provider
    status = (GATEWAY / "handlers/system_status.go").read_text()
    assert "/api/candles/ingestion/" not in status
    ops = (GATEWAY / "handlers/system_ops.go").read_text()
    assert "/candle-ingestion" not in ops and "callECTL" not in ops
    overseas = (GATEWAY / "handlers/market_overseas_chart.go").read_text()
    assert "overseasAX" not in overseas and "forming_client_id" not in overseas
    assert normalize_source('formingRequested := forming != "" && view == "" && period == "D"') in normalize_source(overseas)


def test_p4c_broker_transport_has_one_prod_key_and_no_collection_selector():
    for path in (GATEWAY / "kis/collection_pool.go", COORDINATOR / "key_pool.go", COORDINATOR / "pool_scheduler.go"):
        assert not path.exists()
    auth = (GATEWAY / "auth/issuance.go").read_text()
    assert "CollectionManagers" not in auth and "KISApp2" not in auth
    budget = (GATEWAY / "kis/history_budget.go").read_text()
    assert "keys []" not in budget and "CollectionManagers" not in budget
    prod = (COORDINATOR / "prod_credential.go").read_text()
    assert "slots" not in prod and "PoolRead" not in prod
    assert "*prodCredential" in prod
    egress = (COORDINATOR / "egress.go").read_text()
    assert normalize_source('newProdCredentialState(egress.appKey, egress.appSecret)') in normalize_source(egress)
    assert "pool.eligible" not in egress
