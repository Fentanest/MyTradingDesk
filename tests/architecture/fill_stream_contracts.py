"""F2-1 internal fill stream boundary; live behavior is covered by Go tests."""

from pathlib import Path
import re

import yaml


from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]
GO = ROOT / "apps/open-trading-api/api-gateway-go"


def test_internal_route_is_registered_outside_api_group():
    main = (GO / "main.go").read_text()
    handler = (GO / "handlers/fill_stream.go").read_text()
    assert main.index("handlers.RegisterFillStreamInternal(app, deps)") < main.index(
        'api := app.Group("/api")'
    )
    assert 'fillStreamPath = "/internal/fills/stream"' in handler or re.search(
        r'fillStreamPath\s*=\s*"/internal/fills/stream"', handler
    )
    assert normalize_source('app.Get(fillStreamPath, fillStreamHandler(d))') in normalize_source(handler)
    assert "api.Get(fillStreamPath" not in handler


def test_web_gateway_has_no_internal_location():
    nginx = (ROOT / "apps/web-gateway/nginx.conf").read_text()
    # Inspect declarations, not comments mentioning the internal route.
    assert not re.search(r"^\s*location\s+(?:=\s*)?/internal(?:/|\s|\{)", nginx, re.M)


def test_signature_and_file_only_secret_boundary():
    source = (GO / "handlers/fill_stream.go").read_text()
    assert 'os.Getenv(fillSecretFileEnv)' in source
    assert 'os.ReadFile(path)' in source
    assert normalize_source('fillSecretFileEnv       = "FILL_STREAM_SECRET_FILE"') in normalize_source(source)
    assert normalize_source('if !ctl.verify(c)') in normalize_source(source)
    assert 'fiber.StatusForbidden' in source
    assert normalize_source('hmac.Equal(got, wantBytes)') in normalize_source(source)
    assert 'ctx.Get(fillSignatureHeader)' in source
    assert 'ctx.Get(fillTimestampHeader)' in source
    assert 'os.Getenv("FILL_STREAM_SECRET")' not in source


def test_compose_shares_a_file_path_and_no_inline_fill_secret():
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text())["services"]
    gateway = services["api-gateway"]
    core = services["core-engine"]
    path = "/run/secrets/ls_coordinator_api_gateway"
    assert gateway["environment"]["FILL_STREAM_SECRET_FILE"] == path
    assert core["environment"]["FILL_STREAM_SECRET_FILE"] == path
    assert "ls_coordinator_api_gateway" in gateway["secrets"]
    assert "ls_coordinator_api_gateway" in core["secrets"]
    for service in (gateway, core):
        assert "FILL_STREAM_SECRET" not in service["environment"]
