"""Non-price Alpha response parsing built on the single metered transport.

Direct HTTP was rejected so transcript, CSV and fundamentals cannot bypass the
shared persistent quota ledger. P4d removed the stock/indicator adapters and
their CSV date filter; the transport itself admits only the exact non-price
function set, so a new caller cannot restore the price path with a variable.
"""

import json
import os
from datetime import datetime

import requests

from .alpha_vantage_transport import (
    is_alpha_vantage_rate_limit_payload,
    send_alpha_vantage_request,
)
from .errors import (
    VendorNotConfiguredError,
    VendorRateLimitError,
    VendorUnavailableError,
)

# Network timeout (seconds) so a stalled Alpha Vantage request can't hang the
# CLI/agents indefinitely (#990).
REQUEST_TIMEOUT = 30


class AlphaVantageNotConfiguredError(VendorNotConfiguredError):
    """Raised when Alpha Vantage is selected but no API key is configured.

    A VendorNotConfiguredError (and thus still a ValueError), so the routing
    layer's "vendor unavailable" handling and existing ValueError callers both
    keep working.
    """
    pass


def get_api_key() -> str:
    """Retrieve the API key for Alpha Vantage from environment variables."""
    api_key = os.getenv("ALPHA_VANTAGE_API_KEY")
    if not api_key:
        raise AlphaVantageNotConfiguredError(
            "ALPHA_VANTAGE_API_KEY environment variable is not set."
        )
    return api_key

def format_datetime_for_api(date_input, end_of_day: bool = False) -> str:
    """Convert various date formats to the YYYYMMDDTHHMM Alpha Vantage expects.

    A plain date means midnight, which is the start of that day. For the end of
    a window pass ``end_of_day`` so the day itself is inside it, rather than
    dropping everything published on the analysis date.
    """
    if isinstance(date_input, str):
        # If already in correct format, return as-is
        if len(date_input) == 13 and 'T' in date_input:
            return date_input
        # Try to parse common date formats
        try:
            dt = datetime.strptime(date_input, "%Y-%m-%d")
            return dt.strftime("%Y%m%dT2359" if end_of_day else "%Y%m%dT0000")
        except ValueError:
            try:
                dt = datetime.strptime(date_input, "%Y-%m-%d %H:%M")
                return dt.strftime("%Y%m%dT%H%M")
            except ValueError:
                raise ValueError(f"Unsupported date format: {date_input}") from None
    elif isinstance(date_input, datetime):
        return date_input.strftime("%Y%m%dT%H%M")
    else:
        raise ValueError(f"Date must be string or datetime object, got {type(date_input)}")

class AlphaVantageRateLimitError(VendorRateLimitError):
    """Raised when the Alpha Vantage API rate limit is exceeded."""
    pass

def _make_api_request(function_name: str, params: dict) -> dict | str:
    """Helper function to make API requests and handle responses.

    Raises:
        AlphaVantageRateLimitError: When API rate limit is exceeded
    """
    # Create a copy of params to avoid modifying the original
    api_key = get_api_key()
    api_params = params.copy()
    api_params.update({
        "function": function_name,
        "apikey": api_key,
        "source": "trading_agents",
    })

    # Handle entitlement parameter if present in params or global variable
    current_entitlement = globals().get('_current_entitlement')
    entitlement = api_params.get("entitlement") or current_entitlement

    if entitlement:
        api_params["entitlement"] = entitlement
    elif "entitlement" in api_params:
        # Remove entitlement if it's None or empty
        api_params.pop("entitlement", None)

    # requests quotes the full URL (``apikey`` included) in HTTP, connection and
    # timeout errors. Re-raise the same class with the key replaced and nothing
    # attached, outside the ``except`` so no chain carries it (upstream #1324).
    try:
        response = send_alpha_vantage_request(
            function_name=function_name,
            params=api_params,
            timeout=REQUEST_TIMEOUT,
        )
        response.raise_for_status()
    except requests.RequestException as exc:
        error = type(exc)(str(exc).replace(api_key, "***")) if api_key else exc
    else:
        error = None
    if error is not None:
        raise error

    response_text = response.text

    # Error responses are JSON; data responses are usually CSV (or data-keyed
    # JSON). A non-JSON body is normal data.
    try:
        response_json = json.loads(response_text)
    except json.JSONDecodeError:
        return response_text

    # Alpha Vantage reports problems via "Information" / "Note". Classify so a
    # genuine rate limit and an invalid/missing key aren't conflated (#991):
    # rate-limit phrasing is checked first because those notices also mention
    # "API key" ("your API key ... 25 requests per day").
    def scrubbed(text: str) -> str:
        # Alpha Vantage can echo the key in its notices; error text reaches logs.
        return text.replace(api_key, "***") if api_key else text

    notice = response_json.get("Information") or response_json.get("Note")
    if notice:
        notice = scrubbed(notice)
        if is_alpha_vantage_rate_limit_payload(response_json):
            raise AlphaVantageRateLimitError(f"Alpha Vantage rate limit exceeded: {notice}")
        low = notice.lower()
        if "api key" in low or "apikey" in low:
            # Reuse the existing "not configured" error so a bad key surfaces as
            # a real, actionable failure rather than a mislabeled rate limit (#991).
            raise AlphaVantageNotConfiguredError(f"Alpha Vantage API key invalid or missing: {notice}")

    # A call it rejects comes back as {"Error Message": ...}, for an unknown
    # symbol and for a malformed call alike, so it says nothing about the
    # instrument (#1442).
    rejection = response_json.get("Error Message")
    if rejection:
        raise VendorUnavailableError(f"Alpha Vantage rejected the request: {scrubbed(str(rejection))}")

    return response_text
