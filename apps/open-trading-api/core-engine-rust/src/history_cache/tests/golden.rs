use super::*;
use serde_json::{json, Value};

const AS_OF: &str = "2026-12-01T15:00:00Z";

fn golden_path(name: &str) -> std::path::PathBuf {
    std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("src/history_cache/tests/golden")
        .join(format!("{name}.json"))
}

/// Only fields that still read the live wall clock are normalized, and only when
/// they carry a value. A `null` stays `null` so null↔value changes are caught
/// (`L7-K2-PLAN.md` §4-5-2).
fn normalize(value: &mut Value) {
    match value {
        Value::Object(map) => {
            for (key, child) in map.iter_mut() {
                match key.as_str() {
                    "observed_at" | "evaluated_at" if !child.is_null() => {
                        *child = json!("<normalized>")
                    }
                    _ => normalize(child),
                }
            }
        }
        Value::Array(items) => items.iter_mut().for_each(normalize),
        _ => {}
    }
}

fn check(name: &str, body: &Response) {
    let mut body = serde_json::to_value(body).unwrap();
    normalize(&mut body);
    let actual = serde_json::to_string_pretty(&body).unwrap();
    let expected = std::fs::read_to_string(golden_path(name))
        .unwrap_or_else(|e| panic!("missing golden {name}: {e}"));
    assert_eq!(actual, expected, "golden {name} changed");
}

fn request(market: &str, symbol: &str, timeframe: &str, session: &str) -> Request {
    Request {
        key: Key {
            market: market.into(),
            axis: if market == "kr" { "J" } else { "NAS" }.into(),
            symbol: symbol.into(),
            timeframe: timeframe.into(),
            adjusted: market == "kr",
            session: session.into(),
        },
        from: "2026-11-28".parse().unwrap(),
        to: "2026-12-01".parse().unwrap(),
        as_of: AS_OF.parse().unwrap(),
        min_bars: 1,
    }
}

fn bar(ts: i64, close: f64, current: bool) -> Bar {
    Bar {
        candle: Candle::new(ts, close, close + 1.0, close - 1.0, close, 10.0),
        state: crate::candle_expectations::PeriodState::Closed,
        settlement_at: ts + 60,
        bar_observed_at: None,
        current_bar: current,
        provider_received: true,
    }
}

fn base(market: &str, symbol: &str, timeframe: &str) -> Response {
    let request = request(market, symbol, timeframe, if market == "kr" { "J" } else { "all" });
    let mut response = Response::new(&request);
    response.health = Health::Healthy;
    response.verified = true;
    response.block_new_buy = false;
    response.block_additional_entry = false;
    response.protection_requires_fresh_realtime_quote = false;
    response.provider_calls = 1;
    response.bars = vec![bar(1_700_000_000, 100.0, false), bar(1_700_000_060, 101.0, true)];
    response.latest_received = Some(LatestReceived {
        ts: 1_700_000_060,
        at: AS_OF.parse().unwrap(),
    });
    response
}

#[test]
fn response_wire_is_byte_identical() {
    // v1: one-minute all-sessions key.
    check("response_v1", &base("us", "AAPL", "1m"));

    // v2: directly requested N-minute key.
    check("response_v2", &base("us", "AAPL", "5m"));

    // Desk projection attached to a v2 response.
    let mut desk = base("us", "AAPL", "5m");
    desk.desk_chart_response = Some(json!({
        "rows": [{"ts": 1700000000, "close": 100.0}],
        "windows": [{"session": "regular", "slot_generation": "slot-1"}],
        "range": {"from": "2026-11-28", "to": "2026-12-01"},
        "confirmed_session_counts": {"regular": 2}
    }));
    desk.continuity = vec![Continuity {
        ts: 1_700_000_000,
        state: Health::Healthy,
    }];
    desk.continuity_from = Some("2026-11-28".parse().unwrap());
    check("response_desk", &desk);

    // Partial: rows survived, newest receipt recorded, still unverified.
    let mut partial = base("us", "AAPL", "3m");
    partial.verified = false;
    partial.block_new_buy = true;
    partial.block_additional_entry = true;
    partial.protection_requires_fresh_realtime_quote = true;
    partial.health = Health::Unverified;
    partial.reason = Some("history_backfill_in_progress".into());
    partial.provider_calls = 2;
    partial.last_required_closed_ts = Some(1_700_000_060);
    check("response_partial", &partial);

    // Stale retained display snapshot.
    let mut stale = base("us", "AAPL", "1m");
    stale.cache_observed_at = Some("2026-12-01T14:00:00Z".parse().unwrap());
    check("response_stale", &stale);

    // Empty: no rows and no verification, but a well-formed response.
    let mut empty = Response::new(&request("us", "AAPL", "1m", "all"));
    empty.health = Health::Unverified;
    empty.provider_calls = 1;
    check("response_empty", &empty);

    // Error response: no rows, no verification.
    let mut error = Response::new(&request("kr", "005930", "1m", "J"));
    error = error.fail(Health::QueryFailed, "provider_query_failed");
    error.provider_calls = 1;
    check("response_error", &error);
}
