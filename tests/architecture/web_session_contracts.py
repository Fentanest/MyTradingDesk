"""AUTH-03 deployment/public-surface contracts; runtime proof is the nginx fixture."""
from pathlib import Path
import re

import yaml

ROOT = Path(__file__).resolve().parents[2]
NGINX = ROOT / "apps/web-gateway/nginx.conf"


def test_session_gate_has_only_exact_public_exceptions():
    source = NGINX.read_text()
    assert "auth_request /_gateway/session-verify;" in source
    exceptions = re.findall(r"location\s+=\s+(\S+)\s*\{\s*(?:internal;\s*)?auth_request off;", source)
    assert set(exceptions) == {
        "/_gateway/session-verify", "/login", "/_gateway/login.js",
        "/_gateway/login.css", "/health/live", "/auth/status", "/auth/login",
    }
    assert source.count("auth_request off;") == len(exceptions)
    assert "location = /_gateway/session-verify {\n            internal;" in source
    for guard in ("proxy_pass_request_body off;", "proxy_pass_request_headers off;",
                  "proxy_set_header X-WTS-Method $web_original_method;",
                  "proxy_set_header X-WTS-Upgrade $http_upgrade;",
                  "proxy_next_upstream off;", "proxy_hide_header Set-Cookie;"):
        assert guard in source
    assert source.count("proxy_pass_header Set-Cookie;") == 4
    assert "auth_request_set $web_session_cookie $upstream_http_set_cookie;" in source
    assert "add_header Set-Cookie $web_session_cookie always;" in source
    for endpoint in ("logout", "logout-all"):
        block = source.split(f"location = /auth/{endpoint} {{", 1)[1].split("\n        }", 1)[0]
        assert 'add_header Cache-Control "no-store" always;' in block  # suppress inherited renewal
    assert "proxy_cache " not in source


def test_external_tls_origin_and_local_bind_are_wired_without_new_settings():
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text())["services"]
    assert services["api-gateway"]["environment"]["WTS_PUBLIC_ORIGIN"] == "${WTS_PUBLIC_ORIGIN:-}"
    web = services["web-gateway"]
    assert web["ports"] == ["127.0.0.1:${WEB_GATEWAY_PORT:-8080}:8080"]
    assert web["healthcheck"]["test"][-1] == "http://127.0.0.1:8080/health/live"
    assert "volumes" not in web  # no certificate or operator-secret mount
    dockerfile = (ROOT / "apps/web-gateway/Dockerfile").read_text()
    assert "http://127.0.0.1:8080/health/live" in dockerfile
    source = NGINX.read_text()
    assert "listen 8080;" in source
    assert "ssl_certificate" not in source and "8443" not in source
    for name, path in (("login", "login.html"), ("_gateway/login.js", "login.js"),
                       ("_gateway/login.css", "login.css")):
        assert f"location = /{name} {{" in source
        assert f"alias /usr/share/nginx/html/{path};" in source
    login = source.split("location = /login {", 1)[1].split("\n        }", 1)[0]
    assert "default_type text/html;" in login
    assert "charset utf-8;" in login


def test_nginx_isolated_fixture_covers_current_go_verify_contract():
    runner = (ROOT / "tests/fixtures/web_session/run.sh").read_text()
    assert "--network none --read-only --cap-drop ALL" in runner
    assert "GOPROXY=off GOSUMDB=off" in runner
    fixture = (ROOT / "tests/fixtures/web_session/nginx_test.go").read_text()
    assert "handlers.RegisterWebSessions(" in fixture
    assert "op.RequireOperator" in fixture
    assert '"--with-http_auth_request_module"' in fixture
    # Uses the current config and current handlers, not a hand-maintained copy.
    assert "apps/web-gateway/nginx.conf" in runner
    assert "api-gateway-go" in runner
