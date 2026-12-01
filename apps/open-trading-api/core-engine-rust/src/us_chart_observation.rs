//! UC-2 API observations, never completeness evidence or a persistence source.
//! The API owns closed minutes before the FIRST request-minute; later minutes
//! belong exclusively to the socket. No browser-local calendar participates.
use crate::{
    ls_overseas_chart::{expected_minute_bucket, next_et_minute_bucket},
    ls_rest::OverseasChartFetch,
    us_session_authority::DeskSessionWindow,
};
use serde::{Deserialize, Serialize};
use std::sync::atomic::{AtomicU64, Ordering};
static GENERATION: AtomicU64 = AtomicU64::new(1);
pub(crate) fn next_generation() -> u64 {
    // Epoch microseconds stay exactly representable by the JS DTO and avoid
    // rejecting a restarted core's observations as older than the prior boot.
    let now = chrono::Utc::now().timestamp_micros().max(1) as u64;
    GENERATION
        .fetch_update(Ordering::SeqCst, Ordering::SeqCst, |previous| {
            Some(now.max(previous + 1))
        })
        .map(|previous| now.max(previous + 1))
        .unwrap()
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub(crate) struct Completion {
    #[serde(flatten)]
    pub window: crate::chart_observation::ObservationWindow,
    pub reached_start: Option<i64>,
    pub reached_end: Option<i64>,
    pub reason: String,
    pub request_generation: u64,
    pub provider_as_of: Option<i64>,
    pub provider_as_of_reason: String,
    pub completed_at: Option<i64>,
    pub observed_one_minute_count: usize,
    pub verified_no_trade_count: u64,
}
pub(crate) fn completion(
    _symbol: &str,
    w: &DeskSessionWindow,
    f: &OverseasChartFetch,
) -> Completion {
    let boundary = f.first_page_requested_at.unwrap_or(0).div_euclid(60) * 60;
    let end = w.end_ts.min(boundary).max(w.session_start_ts);
    let rows: Vec<_> = f
        .candles
        .iter()
        .filter(|r| r.ts >= w.session_start_ts && r.ts < end)
        .collect();
    let reached_start = f.candles.iter().map(|r| r.ts).min();
    let reached_end = f.candles.iter().map(|r| r.ts + 60).max();
    let start_date = chrono::DateTime::from_timestamp(w.session_start_ts, 0)
        .map(|t| {
            t.with_timezone(&chrono_tz::America::New_York)
                .format("%Y%m%d")
                .to_string()
        })
        .unwrap_or_default();
    // A terminal response to an explicitly bounded query observes the whole
    // requested range even when its first trade occurs after session open.
    // Merely hitting our floor is NOT provider pagination completion (D1).
    let pagination_complete = f.end_signal.is_some() && !f.truncated;
    let session_start_reached = reached_start.is_some_and(|s| s <= w.session_start_ts)
        || (pagination_complete
            && !f.requested_start_date.is_empty()
            && f.requested_start_date <= start_date);
    let parsing_ok = f.parse_errors == 0;
    let mut window = crate::chart_observation::ObservationWindow {
        session: w.session.clone(),
        trading_date: w.trading_date.clone(),
        window_start: w.session_start_ts,
        window_end: end,
        first_trade_ts: rows.iter().map(|r| r.ts).min(),
        api_authority_before: boundary,
        complete: false,
        pagination_complete,
        session_start_reached,
        supply_policy_clear: true,
        parsing_ok,
    };
    window.refresh_completion(end > w.session_start_ts);
    let reason = window.reason(!rows.is_empty());
    Completion {
        window,
        reached_start,
        reached_end,
        reason: reason.into(),
        request_generation: f.request_generation,
        provider_as_of: None,
        provider_as_of_reason: "provider_asof_unknown".into(),
        completed_at: f.completed_at,
        observed_one_minute_count: rows.len(),
        verified_no_trade_count: 0,
    }
}

pub(crate) fn minute_metadata(
    symbol: &str,
    windows: &[DeskSessionWindow],
    f: &OverseasChartFetch,
) -> serde_json::Value {
    serde_json::json!({"ticker_identity":crate::us_ticker_identity::annotation(symbol),"contract":"uc2_api_observation_v1", "request_generation": f.request_generation,
        "api_authority_before": f.first_page_requested_at.map(|t| t.div_euclid(60)*60),
        "provider_as_of":null,"provider_as_of_reason":"provider_asof_unknown", "completed_at":f.completed_at,
        "sessions":windows.iter().map(|w| completion(symbol,w,f)).collect::<Vec<_>>()})
}

/// A provider-native bucket has no intrabar as-of. The socket can own only
/// buckets beyond both the first request's bucket and every received API row.
pub(crate) fn native_bucket_metadata(
    minutes: u32,
    f: &OverseasChartFetch,
) -> Option<serde_json::Value> {
    if !matches!(minutes, 120 | 240) || f.parse_errors > 0 || f.request_generation == 0 {
        return None;
    }
    let in_progress_bucket_start = expected_minute_bucket(f.first_page_requested_at?, minutes);
    let last_api_bucket_start = f.candles.iter().map(|c| c.ts).max();
    let blocked_bucket_start = last_api_bucket_start
        .map_or(in_progress_bucket_start, |last| last.max(in_progress_bucket_start));
    let socket_authority_from = next_et_minute_bucket(blocked_bucket_start, minutes);
    Some(serde_json::json!({
        "contract": "uc2_native_bucket_observation_v1",
        "period_minutes": minutes,
        "request_generation": f.request_generation,
        "in_progress_bucket_start": in_progress_bucket_start,
        "socket_authority_from": socket_authority_from,
        "last_api_bucket_start": last_api_bucket_start,
        "completed_at": f.completed_at?,
        "provider_as_of": null,
        "provider_as_of_reason": "provider_asof_unknown",
    }))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::ls_rest::{EndSignal, OverseasCandle};
    fn fixture() -> (DeskSessionWindow, OverseasChartFetch) {
        let start = 1786080000; // dated policy fixture: Aug 7 daytime
        (
            DeskSessionWindow {
                trading_date: "2026-08-07".into(),
                session: "daytime".into(),
                session_start_ts: start,
                end_ts: start + 9600,
                calendar_generation: "c".into(),
                slot_generation: "s".into(),
            },
            OverseasChartFetch {
                first_page_requested_at: Some(start + 125),
                completed_at: Some(start + 190),
                requested_start_date: "20260806".into(),
                end_signal: Some(EndSignal::NoData),
                request_generation: 7,
                candles: vec![OverseasCandle {
                    ts: start + 60,
                    open: 1.0,
                    high: 1.0,
                    low: 1.0,
                    close: 1.0,
                    volume: 2.0,
                    amount: 0.0,
                    local_date: "20260807".into(),
                    local_time: "000100".into(),
                    session: Some("daytime"),
                    trading_date: "2026-08-07".into(),
                }],
                ..Default::default()
            },
        )
    }
    #[test]
    fn native_bucket_metadata_follows_et_and_blocks_late_api_rows() {
        let (_, mut fetch) = fixture();
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().timestamp();
        for (requested, start, next_120, next_240) in [
            ("2026-08-07T08:15:00Z", "2026-08-07T08:00:00Z", "2026-08-07T10:00:00Z", "2026-08-07T12:00:00Z"),
            ("2026-11-12T09:15:00Z", "2026-11-12T09:00:00Z", "2026-11-12T11:00:00Z", "2026-11-12T13:00:00Z"),
        ] {
            fetch.first_page_requested_at = Some(at(requested));
            fetch.completed_at = Some(at(requested) + 15);
            fetch.candles[0].ts = at(start);
            for (minutes, next) in [(120, next_120), (240, next_240)] {
                assert_eq!(
                    native_bucket_metadata(minutes, &fetch).unwrap(),
                    serde_json::json!({
                        "contract": "uc2_native_bucket_observation_v1",
                        "period_minutes": minutes,
                        "request_generation": 7,
                        "in_progress_bucket_start": at(start),
                        "socket_authority_from": at(next),
                        "last_api_bucket_start": at(start),
                        "completed_at": at(requested) + 15,
                        "provider_as_of": null,
                        "provider_as_of_reason": "provider_asof_unknown",
                    })
                );
            }
        }
        fetch.candles[0].ts = at("2026-11-12T11:00:00Z");
        let metadata = native_bucket_metadata(120, &fetch).unwrap();
        assert_eq!(metadata["last_api_bucket_start"], at("2026-11-12T11:00:00Z"));
        assert_eq!(metadata["socket_authority_from"], at("2026-11-12T13:00:00Z"));
        fetch.candles.clear();
        let metadata = native_bucket_metadata(120, &fetch).unwrap();
        assert_eq!(metadata["last_api_bucket_start"], serde_json::Value::Null);
        assert_eq!(metadata["socket_authority_from"], at("2026-11-12T11:00:00Z"));
    }

    #[test]
    fn native_bucket_metadata_requires_valid_acquisition() {
        let (_, fetch) = fixture();
        for minutes in [1, 5, 60] {
            assert!(native_bucket_metadata(minutes, &fetch).is_none());
        }
        for invalid in [
            OverseasChartFetch { parse_errors: 1, ..fetch.clone() },
            OverseasChartFetch { request_generation: 0, ..fetch.clone() },
            OverseasChartFetch { first_page_requested_at: None, ..fetch.clone() },
            OverseasChartFetch { completed_at: None, ..fetch },
        ] {
            assert!(native_bucket_metadata(120, &invalid).is_none());
        }
    }

    #[test]
    fn uc2_four_conditions_and_first_page_boundary() {
        let (w, f) = fixture();
        let c = completion("AAPL", &w, &f);
        assert!(c.window.complete);
        let wire = serde_json::to_value(&c).unwrap();
        assert!(
            wire.get("window").is_none(),
            "keep the existing flat wire DTO"
        );
        let shared: crate::chart_observation::ObservationWindow =
            serde_json::from_value(wire).unwrap();
        assert_eq!(shared, c.window);
        assert_eq!(c.window.api_authority_before, w.session_start_ts + 120);
        assert_eq!(c.provider_as_of, None);
        assert_eq!(c.verified_no_trade_count, 0);
        let mut bad = f.clone();
        bad.end_signal = None;
        bad.reached_floor = true;
        assert!(!completion("AAPL", &w, &bad).window.complete);
        bad = f.clone();
        bad.truncated = true;
        assert!(!completion("AAPL", &w, &bad).window.complete);
        bad = f.clone();
        bad.parse_errors = 1;
        assert_eq!(completion("AAPL", &w, &bad).reason, "parsing_failed");
        bad = f.clone();
        bad.requested_start_date = "20260808".into();
        assert!(!completion("AAPL", &w, &bad).window.complete);
        bad = f.clone();
        bad.first_page_requested_at = Some(w.session_start_ts + 9000);
        assert!(completion("NFLX", &w, &bad).window.complete);
        assert!(completion("AAPL", &w, &bad).window.complete);
    }
    #[test]
    fn uc2_generation_survives_restart_epoch_and_is_monotonic() {
        let before = chrono::Utc::now().timestamp_micros() as u64;
        let first = next_generation();
        assert!(first >= before);
        assert!(next_generation() > first);
        assert!(first < 9_007_199_254_740_991);
    }
    #[test]
    fn uc2_empty_is_not_verified_no_trade_and_four_sessions_survive_transition() {
        let (w, mut f) = fixture();
        f.candles.clear();
        assert_eq!(
            completion("AAPL", &w, &f).reason,
            "no_trades_or_not_provided"
        );
        let windows: Vec<_> = ["daytime", "premarket", "regular", "after"]
            .into_iter()
            .enumerate()
            .map(|(i, s)| DeskSessionWindow {
                session_start_ts: w.session_start_ts + i as i64 * 3600,
                end_ts: w.session_start_ts + (i as i64 + 1) * 3600,
                session: s.into(),
                ..w.clone()
            })
            .collect();
        let meta = minute_metadata("AAPL", &windows, &f);
        assert_eq!(meta["sessions"].as_array().unwrap().len(), 4);
        assert_eq!(meta["sessions"][0]["complete"], true);
        assert_eq!(meta["sessions"][1]["complete"], false);
        f.first_page_requested_at = Some(w.session_start_ts + 3700);
        let transitioned = minute_metadata("AAPL", &windows, &f);
        assert_eq!(transitioned["sessions"][0]["complete"], true);
        assert_eq!(transitioned["sessions"][0]["window_end"], windows[0].end_ts);
        assert_eq!(transitioned["sessions"][1]["complete"], true);
        assert_eq!(transitioned["sessions"][2]["complete"], false);
        assert_eq!(
            minute_metadata("AAPL", &[], &f)["sessions"],
            serde_json::json!([])
        );
    }
}
