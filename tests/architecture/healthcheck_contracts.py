"""Track 12 healthcheck contract.

Compose orders HTTP backends by readiness, while the container restart policy
observes process liveness. UI reachability and datastore-native probes stay in
their established form; turning UI page loads into backend readiness probes was
rejected because it would erase those distinct failure signals.
"""

from __future__ import annotations

from pathlib import Path

import yaml


ROOT = Path(__file__).resolve().parents[2]


def _services() -> dict:
    return yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))["services"]


def _health_command(service: dict) -> str:
    return " ".join(service["healthcheck"]["test"])


def test_compose_healthcheck_inventory_and_policy_are_explicit() -> None:
    services = _services()
    probed = {name: service for name, service in services.items() if "healthcheck" in service}
    assert len(probed) == 11

    readiness_paths = {
        "context-service": "/health/ready",
        "tradingagents-web": "/agents/health/ready",
        "ls-coordinator": "/health/ready",
        "api-gateway": "/health/ready",
        "core-engine": "/health/ready",
        "ls-market-feed": "/health/ready",
    }
    for name, path in readiness_paths.items():
        assert path in _health_command(probed[name]), name
        assert probed[name]["restart"] == "unless-stopped", name

    # Cold-start measurements include the coordinator firewall source-set gate
    # and the feed's full 31-shard rebuild. Shorter grace periods caused
    # deploy --wait to fail immediately before both services self-recovered.
    assert probed["ls-coordinator"]["healthcheck"]["start_period"] == "60s"
    assert probed["ls-market-feed"]["healthcheck"]["start_period"] == "180s"
    # Preserve the existing core cold-start grace period.
    assert probed["core-engine"]["healthcheck"]["start_period"] == "300s"

    preserved_probes = {
        "workspace-ui": "/trading",
        "watch-bot-live-ui": "/watch-live",
        "web-gateway": "http://127.0.0.1:8080/",
        "redis": "redis-cli ping",
        "postgres": "pg_isready",
    }
    for name, marker in preserved_probes.items():
        assert marker in _health_command(probed[name]), name

    assert set(probed) == set(readiness_paths) | set(preserved_probes)
    assert "nxt-archiver" not in services


def test_every_http_backend_exposes_live_ready_and_legacy_aliases() -> None:
    source_markers = {
        "apps/context-service/service/app.py": (
            '"/health/live"',
            '"/health/ready"',
            '"/health"',
        ),
        "apps/tradingagents/tradingagents/web/app.py": (
            '"/health/live"',
            '"/health/ready"',
            '"/health"',
        ),
        "apps/open-trading-api/api-gateway-go/handlers/health.go": (
            '"/health/live"',
            '"/health/ready"',
            '"/api/health"',
        ),
        "apps/open-trading-api/core-engine-rust/src/main.rs": (
            '"/health/live"',
            '"/health/ready"',
            '"/api/health"',
        ),
        "apps/open-trading-api/ls-coordinator/main.go": (
            '"GET /health/live"',
            '"GET /health/ready"',
            '"GET /health"',
        ),
        "apps/open-trading-api/ls-market-feed/main.go": (
            '"/health/live"',
            '"/health/ready"',
            '"/health"',
        ),
    }
    for relative, markers in source_markers.items():
        source = (ROOT / relative).read_text(encoding="utf-8")
        for marker in markers:
            assert marker in source, (relative, marker)


def test_gateway_readiness_lockstep_and_web_entrypoint() -> None:
    health = (
        ROOT / "apps/open-trading-api/api-gateway-go/handlers/health.go"
    ).read_text(encoding="utf-8")
    context_proxy = (
        ROOT / "apps/open-trading-api/api-gateway-go/handlers/context_service.go"
    ).read_text(encoding="utf-8")
    nginx = (ROOT / "apps/web-gateway/nginx.conf").read_text(encoding="utf-8")

    for upstream in ("rust", "tradingagents", "context_service", "ls_coordinator"):
        assert f'probeUpstream("{upstream}"' in health
    assert health.count('"/health/ready"') >= 5
    assert 'probeUpstream("lean"' not in health
    assert 'g.Get("/health/live"' in context_proxy
    assert 'g.Get("/health/ready"' in context_proxy
    assert "location /health" in nginx
    assert "proxy_pass $up_health$request_uri" in nginx
