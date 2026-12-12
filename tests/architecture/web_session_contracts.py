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


def test_base_compose_is_closed_until_access_conf_is_applied():
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text())["services"]
    env = services["api-gateway"]["environment"]
    assert env["WTS_ACCESS_MODE"] == "" and env["WTS_PUBLIC_ORIGIN"] == ""
    web = services["web-gateway"]
    assert "ports" not in web and "networks" not in web  # publish/proxy network come from access.conf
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
