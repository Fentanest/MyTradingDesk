"""Gateway routes must not answer with broker access tokens or approval keys.

Allowed literal owners: proxy.go (internal gateway->core order payload, never a
client response) and market_calendar.go (redaction needle list).
"""
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[2]
HANDLERS = ROOT / "apps/open-trading-api/api-gateway-go/handlers"
ALLOWED = {"proxy.go", "market_calendar.go"}
SECRET_FIELD = re.compile(r'"(?:access_token|approval_key)"')


def test_gateway_handlers_do_not_emit_token_fields() -> None:
    offenders = [
        path.name
        for path in sorted(HANDLERS.glob("*.go"))
        if not path.name.endswith("_test.go")
        and path.name not in ALLOWED
        and SECRET_FIELD.search(path.read_text(encoding="utf-8"))
    ]
    assert not offenders, "token field in gateway handler: " + ", ".join(offenders)
    auth_source = (HANDLERS / "auth.go").read_text(encoding="utf-8")
    assert 'g.Get("/token"' not in auth_source
