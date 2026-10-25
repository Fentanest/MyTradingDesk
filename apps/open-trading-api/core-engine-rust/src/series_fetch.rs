//! WTS realtime batch and pure series helpers. Persistent history belongs outside this engine.
pub(crate) mod freshness;

#[cfg(test)]
use std::collections::BTreeMap;
use std::collections::{BTreeSet, HashMap};
use std::time::Duration;

#[cfg(test)]
use crate::graph_runtime::model::RuntimeSeriesContext;
use crate::graph_runtime::model::{
    RuntimeBenchmarkMarket,
    RuntimeSeriesRef,
};
use crate::state::EngineState;
use crate::{candle, graph_runtime};





pub(crate) use crate::candle_time::normalize_signal_timeframe;

pub(crate) fn candle_cache_key(code: &str, signal_timeframe: &str) -> String {
    format!(
        "{}::{}",
        code.trim().to_uppercase(),
        normalize_signal_timeframe(signal_timeframe)
    )
}

/// N2 watch-bot cache boundary: every evaluation-owned equity series is scoped
/// to the user's selected session. Keeping this composition in one function
/// prevents readers (notably held-symbol correlation) from falling back to the
/// legacy unqualified preview key.
pub(crate) fn session_candle_cache_key(
    session: &str,
    code: &str,
    signal_timeframe: &str,
) -> String {
    let normalized = crate::session_evaluation::normalize_session_token(session)
        .unwrap_or_else(|| session.trim());
    let market = if matches!(normalized, "J" | "NX" | "UN") {
        "kr"
    } else if matches!(normalized, "daytime" | "premarket" | "regular" | "after") {
        "us"
    } else {
        "unknown"
    };
    let daily_or_longer = signal_timeframe_intraday_minutes(signal_timeframe).is_none();
    let axis = crate::session_evaluation::session_storage_axis(normalized, daily_or_longer)
        .unwrap_or("unavailable");
    format!(
        "{market}::{axis}::{normalized}::{}",
        candle_cache_key(code, signal_timeframe)
    )
}

fn signal_timeframe_intraday_minutes(signal_timeframe: &str) -> Option<u32> {
    match normalize_signal_timeframe(signal_timeframe).as_str() {
        "1m" => Some(1),
        "3m" => Some(3),
        "5m" => Some(5),
        "10m" => Some(10),
        "15m" => Some(15),
        "30m" => Some(30),
        "60m" => Some(60),
        "120m" => Some(120),
        "240m" => Some(240),
        _ => None,
    }
}


/// Aggregate 1m (or finer-interval) candles into `interval_minutes` bars.
///
/// Delegates to the shared [`crate::candle_time::aggregate_minute_bars`], which buckets
/// by `ts.div_euclid(interval_minutes * 60)` — epoch-aligned buckets. For KRX
/// intraday data this aligns every supported interval to the 09:00 KST session
/// open, because 09:00 KST == 00:00 UTC and 86_400 is a multiple of every
/// supported bucket width (120m → 09:00/11:00/13:00/15:00 KST, 240m →
/// 09:00/13:00 KST).
///
/// For intervals ≤ 60m (all of which divide 60) the epoch-aligned bucket is
/// mathematically identical to the previous chrono-based floor of the
/// minute-of-hour (`hour + minute - minute % interval`), so ≤60m behaviour is
/// unchanged. For 120m/240m the old minute-of-hour floor was a bug:
/// `minute / interval == 0` collapsed every bucket to the top of its hour,
/// silently producing 60m bars for the 120m/240m timeframes.
#[cfg(test)]
fn aggregate_intraday_candles(
    candles: &[candle::Candle],
    interval_minutes: u32,
) -> Vec<candle::Candle> {
    crate::candle_time::aggregate_minute_bars(candles, interval_minutes)
}


pub(crate) use crate::candle_time::calendar_bucket_key;


#[derive(serde::Deserialize)]
#[serde(deny_unknown_fields)]
struct CandleBatchPolicy {
    revision: String,
    max_codes: usize,
    max_bars: usize,
    max_body_bytes: usize,
    max_response_bytes: usize,
    timeout_ms: u64,
    concurrency: usize,
}

#[derive(serde::Serialize)]
struct CandleBatchRequest<'a> {
    codes: &'a [String],
    market_session: &'a str,
    venue: &'a str,
    trading_date: String,
    as_of: String,
    max_bars: usize,
}

#[derive(serde::Deserialize)]
struct CandleBatchEnvelope {
    schema_version: u32,
    capability_revision: String,
    venue: String,
    market_session: String,
    trading_date: String,
    as_of: String,
    results: Vec<CandleBatchResult>,
}

#[derive(serde::Deserialize)]
struct CandleBatchResult {
    code: String,
    status: String,
    bars: Vec<CandleBatchBar>,
    source: Option<String>,
    session: Option<String>,
    capture_coverage: Option<String>,
    finality: Option<String>,
    observed_at: Option<String>,
    newest_ts: Option<i64>,
}

/// The feed labels each bar with the provider whose receipt wrote it (F1 B:
/// KIS subscription keys). The label picks the sink the owner receipt must
/// match; unlabeled legacy bars stay LS.
fn receipt_provider_for_bar_source(source: &str) -> &'static str {
    if source == "kis_realtime_capture" {
        "kis"
    } else {
        "ls"
    }
}

#[derive(serde::Deserialize)]
struct CandleBatchBar {
    ts: i64,
    o: f64,
    h: f64,
    l: f64,
    c: f64,
    v: f64,
    #[serde(default)]
    source: String,
    #[serde(default, rename = "s")]
    session: String,
    #[serde(default)]
    capture_coverage: String,
    #[serde(default)]
    finality: String,
    #[serde(default)]
    observed_at: String,
    #[serde(default)]
    owner_id: String,
    #[serde(default)]
    flush_seq: u64,
    #[serde(default)]
    origin: String,
}

#[derive(Clone, Debug)]
pub(crate) struct WriterReceiptBarState {
    pub(crate) ts: i64,
    pub(crate) owner_id: Option<String>,
    pub(crate) flush_seq: Option<u64>,
    pub(crate) origin: Option<String>,
    pub(crate) sink: crate::n16_writer_receipt_adapter::EvidenceSink,
    pub(crate) state: Option<crate::n16_writer_receipt_adapter::ReceiptEvidenceState>,
    pub(crate) source: Option<String>,
    pub(crate) session: Option<String>,
    pub(crate) capture_coverage: Option<String>,
    pub(crate) finality: Option<String>,
    pub(crate) observed_at: Option<String>,
    pub(crate) collection_generation: Option<String>,
}

#[derive(Clone, Debug)]
pub(crate) struct CheckedCandleBatchSeries {
    pub(crate) bars: Vec<candle::Candle>,
    pub(crate) source: Option<String>,
    pub(crate) session: Option<String>,
    pub(crate) capture_coverage: Option<String>,
    pub(crate) finality: Option<String>,
    pub(crate) observed_at: Option<String>,
    pub(crate) newest_ts: Option<i64>,
    pub(crate) writer_receipts: Vec<WriterReceiptBarState>,
    pub(crate) writer_failure_windows: Vec<crate::n16_writer_receipt_adapter::ReceiptFailureWindow>,
}

impl CheckedCandleBatchSeries {
    pub(crate) fn into_checked_bars(self) -> Result<Vec<candle::Candle>, String> {
        for value in [
            &self.source,
            &self.session,
            &self.capture_coverage,
            &self.finality,
        ] {
            if value.as_deref().is_some_and(|text| text.trim().is_empty()) {
                return Err("batch_result_provenance_invalid".into());
            }
        }
        if self
            .observed_at
            .as_deref()
            .is_some_and(|value| chrono::DateTime::parse_from_rfc3339(value).is_err())
        {
            return Err("batch_result_observed_at_invalid".into());
        }
        if self
            .newest_ts
            .is_some_and(|ts| self.bars.last().is_none_or(|bar| bar.ts != ts))
        {
            return Err("batch_result_newest_ts_mismatch".into());
        }
        Ok(self.bars)
    }

    pub(crate) fn has_store_failure_in_slots(
        &self,
        slots: &BTreeSet<i64>,
        timeframe: &str,
    ) -> bool {
        let Some(minutes) = crate::candle_time::minute_ncnt(timeframe) else {
            return false;
        };
        if slots.is_empty() {
            return false;
        }
        let width = i64::from(minutes).saturating_mul(60);
        slots.iter().any(|slot| {
            let slot_exclusive_end = slot.saturating_add(width);
            self.writer_failure_windows.iter().any(|failure| {
                failure.state
                    == crate::n16_writer_receipt_adapter::ReceiptEvidenceState::StoreFailure
                    && failure.bucket_from < slot_exclusive_end
                    && failure.bucket_to >= *slot
                    && self.writer_receipts.iter().any(|bar| {
                        bar.ts >= *slot
                            && bar.ts < slot_exclusive_end
                            && bar.ts >= failure.bucket_from
                            && bar.ts <= failure.bucket_to
                            && bar.owner_id.as_deref() == Some(failure.owner_id.as_str())
                            && bar.flush_seq.is_some()
                            && bar.origin.is_some()
                            && failure.sink.accepts(&bar.sink)
                    })
            })
        })
    }
}

pub(crate) fn entry_receipt_store_failure_for_series(
    plan: &graph_runtime::model::RuntimeGraphPlan,
    base_timeframe: &str,
    wanted: &RuntimeSeriesRef,
    base_candles: &[candle::Candle],
    source_candles: &[candle::Candle],
    feed_series: &CheckedCandleBatchSeries,
) -> Result<bool, String> {
    let slots = graph_runtime::interpreter::entry_observed_input_slots_for_series(
        plan,
        base_timeframe,
        base_candles,
        wanted,
        source_candles,
    )?;
    Ok(feed_series.has_store_failure_in_slots(&slots, &wanted.timeframe))
}

fn candle_batch_policy() -> Result<CandleBatchPolicy, String> {
    let raw = std::env::var("MARKET_CANDLE_BATCH_POLICY_JSON")
        .map_err(|_| "batch_capability_policy_unavailable".to_string())?;
    let policy: CandleBatchPolicy =
        serde_json::from_str(&raw).map_err(|_| "batch_capability_policy_invalid".to_string())?;
    validate_candle_batch_policy(&policy)?;
    Ok(policy)
}

fn validate_candle_batch_policy(policy: &CandleBatchPolicy) -> Result<(), String> {
    if policy.max_codes == 0
        || policy.max_codes > 200
        || policy.max_bars == 0
        || policy.max_bars > 1560
        || policy.max_body_bytes == 0
        || policy.max_body_bytes > 64 * 1024
        || policy.max_response_bytes < 4096
        || policy.max_response_bytes > 64 * 1024 * 1024
        || policy.timeout_ms < 10
        || policy.timeout_ms > 30_000
        || policy.concurrency == 0
        || policy.concurrency > 32
        || policy.revision.trim().is_empty()
    {
        return Err("batch_capability_policy_invalid".into());
    }
    Ok(())
}

fn batch_axis(session: &str) -> Result<(&'static str, String), String> {
    match session {
        "J" => Ok(("krx", "j".into())),
        "NX" => Ok(("nxt", "nx".into())),
        "UN" => Ok(("unified", "un".into())),
        "daytime" | "premarket" | "regular" | "after" => Ok(("us", session.into())),
        _ => Err(format!("unsupported batch session: {session}")),
    }
}

#[cfg(test)]
mod n14_e_batch_tests {
    use super::*;
    use crate::graph_runtime::model::{
        RuntimeGraphEdge, RuntimeGraphEntrypoint, RuntimeGraphNode, RuntimeGraphPlan,
        RuntimeRiskSettings,
    };
    use serde_json::{Map, Value};
    use std::sync::{
        atomic::{AtomicUsize, Ordering},
        Arc,
    };

    #[test]
    fn w_a1_batch_bar_preserves_writer_receipt_identity() {
        let bar: CandleBatchBar = serde_json::from_value(serde_json::json!({
            "ts": 1, "o": 1.0, "h": 2.0, "l": 1.0, "c": 2.0, "v": 3.0,
            "source": "ls_realtime_capture", "s": "regular",
            "capture_coverage": "complete", "finality": "final",
            "observed_at": "2026-09-18T19:01:00Z",
            "owner_id": "owner-a", "flush_seq": 17, "origin": "observed"
        }))
        .unwrap();
        assert_eq!(bar.owner_id, "owner-a");
        assert_eq!(bar.flush_seq, 17);
        assert_eq!(bar.origin, "observed");
        assert_eq!(bar.source, "ls_realtime_capture");
        assert_eq!(bar.session, "regular");
        assert_eq!(bar.capture_coverage, "complete");
        assert_eq!(bar.finality, "final");
        assert_eq!(bar.observed_at, "2026-09-18T19:01:00Z");
    }

    #[test]
    fn f1_b_bar_source_selects_the_receipt_provider() {
        assert_eq!(
            receipt_provider_for_bar_source("kis_realtime_capture"),
            "kis"
        );
        assert_eq!(receipt_provider_for_bar_source("ls_realtime_capture"), "ls");
        assert_eq!(receipt_provider_for_bar_source(""), "ls");
    }

    fn receipt_sink() -> crate::n16_writer_receipt_adapter::EvidenceSink {
        crate::n16_writer_receipt_adapter::EvidenceSink {
            provider: "ls".into(),
            market: "kr".into(),
            listing_exchange: "kospi".into(),
            symbol: "005930".into(),
            feed_axis: "unified".into(),
            tr: "US3".into(),
            channel: "trade".into(),
        }
    }

    pub(super) fn receipt_bar(ts: i64, owner_id: &str) -> WriterReceiptBarState {
        WriterReceiptBarState {
            ts,
            owner_id: Some(owner_id.into()),
            flush_seq: Some(1),
            origin: Some("observed".into()),
            sink: receipt_sink(),
            state: None,
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            collection_generation: None,
        }
    }

    pub(super) fn receipt_failure(
        ts: i64,
        owner_id: &str,
    ) -> crate::n16_writer_receipt_adapter::ReceiptFailureWindow {
        crate::n16_writer_receipt_adapter::ReceiptFailureWindow {
            owner_id: owner_id.into(),
            sink: receipt_sink(),
            bucket_from: ts,
            bucket_to: ts,
            state: crate::n16_writer_receipt_adapter::ReceiptEvidenceState::StoreFailure,
        }
    }

    pub(super) fn entry_sma_plan(
        series_timeframe: &str,
        period: u64,
        offset: u64,
    ) -> RuntimeGraphPlan {
        let nodes = [
            RuntimeGraphNode {
                id: "trigger".into(),
                kind: "trigger".into(),
                title: "trigger".into(),
                data: Map::new(),
            },
            RuntimeGraphNode {
                id: "sma".into(),
                kind: "indicator".into(),
                title: "sma".into(),
                data: Map::from_iter([
                    ("indicator_id".into(), Value::String("sma".into())),
                    ("alias".into(), Value::String("sma_entry".into())),
                    ("series_target".into(), Value::String("self".into())),
                    (
                        "series_timeframe".into(),
                        Value::String(series_timeframe.into()),
                    ),
                    ("params".into(), serde_json::json!({"period": period})),
                ]),
            },
            RuntimeGraphNode {
                id: "condition".into(),
                kind: "condition".into(),
                title: "condition".into(),
                data: Map::from_iter([
                    ("mode".into(), Value::String("condition".into())),
                    ("left_type".into(), Value::String("indicator".into())),
                    (
                        "left_indicator_alias".into(),
                        Value::String("sma_entry".into()),
                    ),
                    ("right_type".into(), Value::String("value".into())),
                    ("right_value".into(), Value::from(0)),
                    ("operator".into(), Value::String("greater_than".into())),
                    (
                        "candle_reference".into(),
                        Value::String(if offset > 0 {
                            "closed_offset".into()
                        } else {
                            "last_closed".into()
                        }),
                    ),
                    ("candle_offset_bars".into(), Value::from(offset)),
                ]),
            },
            RuntimeGraphNode {
                id: "buy".into(),
                kind: "action".into(),
                title: "buy".into(),
                data: Map::from_iter([("action".into(), Value::String("buy".into()))]),
            },
        ];
        let edges = [
            RuntimeGraphEdge {
                source: "trigger".into(),
                target: "condition".into(),
                branch: None,
            },
            RuntimeGraphEdge {
                source: "condition".into(),
                target: "buy".into(),
                branch: None,
            },
        ];
        let nodes = nodes
            .into_iter()
            .map(|node| (node.id.clone(), node))
            .collect::<HashMap<_, _>>();
        let mut incoming = HashMap::<String, Vec<RuntimeGraphEdge>>::new();
        let mut outgoing = HashMap::<String, Vec<RuntimeGraphEdge>>::new();
        for edge in edges {
            incoming
                .entry(edge.target.clone())
                .or_default()
                .push(edge.clone());
            outgoing.entry(edge.source.clone()).or_default().push(edge);
        }
        RuntimeGraphPlan {
            entrypoints: vec![RuntimeGraphEntrypoint {
                id: "trigger".into(),
                trigger: "bar_close".into(),
            }],
            params: BTreeMap::new(),
            state_defaults: BTreeMap::new(),
            risk: RuntimeRiskSettings::default(),
            position_sizing: None,
            nodes,
            incoming,
            outgoing,
        }
    }

    fn entry_condition_plan(condition_data: Map<String, Value>) -> RuntimeGraphPlan {
        let nodes = [
            RuntimeGraphNode {
                id: "trigger".into(),
                kind: "trigger".into(),
                title: "trigger".into(),
                data: Map::new(),
            },
            RuntimeGraphNode {
                id: "condition".into(),
                kind: "condition".into(),
                title: "condition".into(),
                data: condition_data,
            },
            RuntimeGraphNode {
                id: "buy".into(),
                kind: "action".into(),
                title: "buy".into(),
                data: Map::from_iter([("action".into(), Value::String("buy".into()))]),
            },
        ];
        let edges = [
            RuntimeGraphEdge {
                source: "trigger".into(),
                target: "condition".into(),
                branch: None,
            },
            RuntimeGraphEdge {
                source: "condition".into(),
                target: "buy".into(),
                branch: None,
            },
        ];
        let nodes = nodes
            .into_iter()
            .map(|node| (node.id.clone(), node))
            .collect::<HashMap<_, _>>();
        let mut incoming = HashMap::<String, Vec<RuntimeGraphEdge>>::new();
        let mut outgoing = HashMap::<String, Vec<RuntimeGraphEdge>>::new();
        for edge in edges {
            incoming
                .entry(edge.target.clone())
                .or_default()
                .push(edge.clone());
            outgoing.entry(edge.source.clone()).or_default().push(edge);
        }
        RuntimeGraphPlan {
            entrypoints: vec![RuntimeGraphEntrypoint {
                id: "trigger".into(),
                trigger: "bar_close".into(),
            }],
            params: BTreeMap::new(),
            state_defaults: BTreeMap::new(),
            risk: RuntimeRiskSettings::default(),
            position_sizing: None,
            nodes,
            incoming,
            outgoing,
        }
    }

    fn candles_at(times: impl IntoIterator<Item = i64>) -> Vec<candle::Candle> {
        times
            .into_iter()
            .map(|ts| candle::Candle::new(ts, 1.0, 2.0, 1.0, 2.0, 1.0))
            .collect()
    }

    fn receipt_series(receipt_ts: i64, failure_ts: i64) -> CheckedCandleBatchSeries {
        CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![receipt_bar(receipt_ts, "owner-a")],
            writer_failure_windows: vec![receipt_failure(failure_ts, "owner-a")],
        }
    }

    #[test]
    fn w_a1_failure_inside_five_minute_source_slot_blocks() {
        let start = 1_758_326_400;
        let series = CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![receipt_bar(start + 120, "owner-a")],
            writer_failure_windows: vec![receipt_failure(start + 120, "owner-a")],
        };
        assert!(series.has_store_failure_in_slots(&BTreeSet::from([start]), "5m"));
    }

    #[test]
    fn w_a1_4d_failure_does_not_borrow_owner_from_another_minute() {
        let start = 1_758_326_400;
        let series = CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![
                receipt_bar(start, "owner-a"),
                receipt_bar(start + 60, "owner-a"),
                receipt_bar(start + 120, "owner-b"),
                receipt_bar(start + 180, "owner-b"),
                receipt_bar(start + 240, "owner-b"),
            ],
            writer_failure_windows: vec![receipt_failure(start + 120, "owner-a")],
        };

        assert!(!series.has_store_failure_in_slots(&BTreeSet::from([start]), "5m"));
    }

    #[test]
    fn w_a1_4d_failure_blocks_matching_owner_in_same_minute() {
        let start = 1_758_326_400;
        let series = CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![
                receipt_bar(start, "owner-a"),
                receipt_bar(start + 60, "owner-a"),
                receipt_bar(start + 120, "owner-a"),
                receipt_bar(start + 180, "owner-b"),
                receipt_bar(start + 240, "owner-b"),
            ],
            writer_failure_windows: vec![receipt_failure(start + 120, "owner-a")],
        };

        assert!(series.has_store_failure_in_slots(&BTreeSet::from([start]), "5m"));
    }

    #[test]
    fn w_a1_sma_history_failure_honors_owner() {
        let end = 1_758_326_400;
        let series = CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![
                receipt_bar(end - 180, "owner-a"),
                receipt_bar(end - 120, "owner-a"),
                receipt_bar(end, "owner-new"),
            ],
            writer_failure_windows: vec![
                receipt_failure(end - 180, "owner-a"),
                receipt_failure(end - 120, "owner-a"),
                receipt_failure(end, "owner-old"),
            ],
        };
        assert!(series
            .has_store_failure_in_slots(&BTreeSet::from([end - 180, end - 120, end - 60]), "1m"));
        assert!(!series.has_store_failure_in_slots(&BTreeSet::from([end]), "1m"));
    }

    #[test]
    fn w_a1_offset_outside_requirement_window_does_not_block() {
        let end = 1_758_326_400;
        let outside_offset_window = CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![receipt_bar(end - 300, "owner-a")],
            writer_failure_windows: vec![receipt_failure(end - 300, "owner-a")],
        };
        assert!(!outside_offset_window.has_store_failure_in_slots(
            &BTreeSet::from([end - 240, end - 180, end - 120, end - 60, end]),
            "1m"
        ));
    }

    #[test]
    fn w_a1_entry_requirement_uses_indicator_n_offset_and_auxiliary_timeframe() {
        let primary = entry_sma_plan("1m", 3, 2);
        let end = 1_758_326_400;
        let candles = (0..=5)
            .map(|index| candle::Candle::new(end - (5 - index) * 60, 1.0, 1.0, 1.0, 1.0, 1.0))
            .collect::<Vec<_>>();
        let primary_slots = graph_runtime::interpreter::entry_observed_input_slots_for_series(
            &primary,
            "1m",
            &candles,
            &RuntimeSeriesRef::new("self", "1m"),
            &candles,
        )
        .unwrap();
        assert_eq!(
            primary_slots,
            BTreeSet::from([end - 240, end - 180, end - 120])
        );

        let auxiliary = entry_sma_plan("5m", 3, 0);
        let base = vec![candle::Candle::new(end - 60, 1.0, 1.0, 1.0, 1.0, 1.0)];
        let auxiliary_candles = (0..=3)
            .map(|index| candle::Candle::new(end - (3 - index) * 300, 1.0, 1.0, 1.0, 1.0, 1.0))
            .collect::<Vec<_>>();
        let auxiliary_slots = graph_runtime::interpreter::entry_observed_input_slots_for_series(
            &auxiliary,
            "1d",
            &base,
            &RuntimeSeriesRef::new("self", "5m"),
            &auxiliary_candles,
        )
        .unwrap();
        assert_eq!(
            auxiliary_slots,
            BTreeSet::from([end - 900, end - 600, end - 300])
        );
        let auxiliary_feed = CheckedCandleBatchSeries {
            bars: vec![],
            source: None,
            session: None,
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_receipts: vec![receipt_bar(end - 480, "owner-a")],
            writer_failure_windows: vec![receipt_failure(end - 480, "owner-a")],
        };
        assert!(auxiliary_feed.has_store_failure_in_slots(&auxiliary_slots, "5m"));
        assert!(!auxiliary_feed.has_store_failure_in_slots(&auxiliary_slots, "1d"));
    }

    #[test]
    fn w_a1_4c_actual_closed_offset_excludes_newer_slots() {
        let end = 1_758_326_400;
        let candles = candles_at((0..=5).map(|index| end - (5 - index) * 60));
        let plan = entry_sma_plan("1m", 3, 2);
        let wanted = RuntimeSeriesRef::new("self", "1m");

        for failure_ts in [end - 60, end] {
            let feed = receipt_series(failure_ts, failure_ts);
            assert!(!entry_receipt_store_failure_for_series(
                &plan, "1m", &wanted, &candles, &candles, &feed,
            )
            .unwrap());
        }
        let consumed_failure = receipt_series(end - 180, end - 180);
        assert!(entry_receipt_store_failure_for_series(
            &plan,
            "1m",
            &wanted,
            &candles,
            &candles,
            &consumed_failure,
        )
        .unwrap());
    }

    #[test]
    fn w_a1_4c_actual_forming_slot_includes_failure_after_settled_end() {
        let settled = 1_758_326_400;
        let forming = settled + 300;
        let plan = entry_condition_plan(Map::from_iter([
            ("mode".into(), Value::String("condition".into())),
            ("left_type".into(), Value::String("price".into())),
            ("left_price_field".into(), Value::String("close".into())),
            ("right_type".into(), Value::String("value".into())),
            ("right_value".into(), Value::from(0)),
            ("operator".into(), Value::String("greater_than".into())),
            ("candle_reference".into(), Value::String("forming".into())),
        ]));
        let candles = candles_at([settled, forming]);
        let failure = receipt_series(forming + 120, forming + 120);
        let wanted = RuntimeSeriesRef::new("self", "5m");
        let signal = graph_runtime::interpreter::evaluate_graph_plan_with_context(
            &plan,
            &crate::watch_bot::WatchBotStockRuntime::default(),
            &candles,
            None,
            &BTreeMap::new(),
        )
        .unwrap();
        assert!(matches!(signal.action, crate::strategy::Action::Buy));
        assert!(entry_receipt_store_failure_for_series(
            &plan, "5m", &wanted, &candles, &candles, &failure,
        )
        .unwrap());
    }

    #[test]
    fn w_a1_4c_actual_expression_close_zero_reads_latest_slot() {
        let end = 1_758_326_400;
        let plan = entry_condition_plan(Map::from_iter([
            ("mode".into(), Value::String("expression".into())),
            ("expression".into(), Value::String("close[0] > 0".into())),
        ]));
        let candles = candles_at([end - 60, end]);
        let failure = receipt_series(end, end);
        let wanted = RuntimeSeriesRef::new("self", "1m");
        let signal = graph_runtime::interpreter::evaluate_graph_plan_with_context(
            &plan,
            &crate::watch_bot::WatchBotStockRuntime::default(),
            &candles,
            None,
            &BTreeMap::new(),
        )
        .unwrap();
        assert!(matches!(signal.action, crate::strategy::Action::Buy));
        assert!(entry_receipt_store_failure_for_series(
            &plan, "1m", &wanted, &candles, &candles, &failure,
        )
        .unwrap());
    }

    #[test]
    fn w_a1_4d_expression_static_arithmetic_uses_evaluator_offset() {
        let end = 1_758_326_400;
        let wanted = RuntimeSeriesRef::new("self", "1m");
        let candles = candles_at([end - 180, end - 120, end - 60, end]);
        let mut plan = entry_condition_plan(Map::from_iter([
            ("mode".into(), Value::String("expression".into())),
            (
                "expression".into(),
                Value::String("close[1 + 1] > 0".into()),
            ),
        ]));

        let signal = graph_runtime::interpreter::evaluate_graph_plan_with_context(
            &plan,
            &crate::watch_bot::WatchBotStockRuntime::default(),
            &candles,
            None,
            &BTreeMap::new(),
        )
        .unwrap();
        assert!(matches!(signal.action, crate::strategy::Action::Buy));
        assert!(entry_receipt_store_failure_for_series(
            &plan,
            "1m",
            &wanted,
            &candles,
            &candles,
            &receipt_series(end - 120, end - 120),
        )
        .unwrap());
        assert!(!entry_receipt_store_failure_for_series(
            &plan,
            "1m",
            &wanted,
            &candles,
            &candles,
            &receipt_series(end, end),
        )
        .unwrap());

        plan.params.insert("extra".into(), Value::from(1));
        plan.nodes.get_mut("condition").unwrap().data.insert(
            "expression".into(),
            Value::String("close[1 + $extra] > 0".into()),
        );
        assert!(entry_receipt_store_failure_for_series(
            &plan,
            "1m",
            &wanted,
            &candles,
            &candles,
            &receipt_series(end - 120, end - 120),
        )
        .unwrap());
        assert!(!entry_receipt_store_failure_for_series(
            &plan,
            "1m",
            &wanted,
            &candles,
            &candles,
            &receipt_series(end, end),
        )
        .unwrap());
    }

    #[test]
    fn w_a1_4c_actual_daily_primary_uses_aligned_minute_auxiliary_slot() {
        let base_ts = 1_758_326_520;
        let auxiliary = candles_at([base_ts - 420, base_ts - 120, base_ts + 180]);
        let base = candles_at([base_ts]);
        let plan = entry_sma_plan("5m", 2, 0);
        let wanted = RuntimeSeriesRef::new("self", "5m");
        let mut context = RuntimeSeriesContext {
            base_timeframe: "1d".into(),
            ..RuntimeSeriesContext::default()
        };
        context.series.insert(wanted.clone(), auxiliary.clone());
        let signal = graph_runtime::interpreter::evaluate_graph_plan_with_context(
            &plan,
            &crate::watch_bot::WatchBotStockRuntime::default(),
            &base,
            Some(&context),
            &BTreeMap::new(),
        )
        .unwrap();
        assert!(matches!(signal.action, crate::strategy::Action::Buy));

        let newer_failure = receipt_series(base_ts + 180, base_ts + 180);
        assert!(!entry_receipt_store_failure_for_series(
            &plan,
            "1d",
            &wanted,
            &base,
            &auxiliary,
            &newer_failure,
        )
        .unwrap());
        let aligned_failure = receipt_series(base_ts - 360, base_ts - 360);
        assert!(entry_receipt_store_failure_for_series(
            &plan,
            "1d",
            &wanted,
            &base,
            &auxiliary,
            &aligned_failure,
        )
        .unwrap());
    }

    #[tokio::test]
    async fn w_a1_gateway_core_actual_http_roundtrip() {
        let Ok(url) = std::env::var("W_A1_GATEWAY_URL") else {
            return;
        };
        if url.trim().is_empty() {
            return;
        }
        let root = std::path::Path::new("/tmp/mtd-w-a1-4-shared")
            .join(format!("http-{}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
        let state = super::tests::n7f_test_state(&root, &url);
        let now = chrono::DateTime::parse_from_rfc3339("2026-09-18T20:00:00Z")
            .unwrap()
            .with_timezone(&chrono::Utc);
        let result = fetch_feed_minute_candles_batch_with_policy(
            &state,
            &["AAPL".into()],
            "regular",
            now,
            Ok(CandleBatchPolicy {
                revision: "fixture-e0".into(),
                max_codes: 200,
                max_bars: 10,
                max_body_bytes: 8192,
                max_response_bytes: 8192,
                timeout_ms: 30_000, // deadline not under test (W-INTEG-FIX)
                concurrency: 1,
            }),
        )
        .await;
        let series = result["AAPL"].as_ref().unwrap();
        assert_eq!(series.bars.len(), 3);
        assert_eq!(series.writer_receipts.len(), 3);
        assert_eq!(series.bars[0].ts, 1789758000);
        assert_eq!(series.writer_receipts[0].ts, 1789758000);
        assert_eq!(
            series.writer_receipts[0].owner_id.as_deref(),
            Some("owner-old")
        );
        assert_eq!(series.writer_receipts[0].flush_seq, Some(16));
        assert_eq!(
            series.writer_receipts[0].origin.as_deref(),
            Some("observed")
        );
        assert!(series.writer_receipts[0].state.is_none());
        assert_eq!(series.observed_at.as_deref(), Some("2026-09-18T19:03:00Z"));
        assert_eq!(
            series.writer_receipts[0].observed_at.as_deref(),
            Some("2026-09-18T19:01:00Z")
        );
        assert_eq!(series.writer_receipts[0].finality.as_deref(), Some("final"));
        assert_eq!(
            series.writer_receipts[0].source.as_deref(),
            Some("ls_realtime_capture")
        );
        assert_eq!(
            series.writer_receipts[1].owner_id.as_deref(),
            Some("owner-new")
        );
        assert_eq!(series.writer_receipts[1].flush_seq, Some(17));
        assert_eq!(series.writer_receipts[2].owner_id, None);
        assert_eq!(series.writer_receipts[2].flush_seq, None);
        assert_eq!(series.writer_receipts[2].origin, None);
        assert_eq!(
            series.writer_receipts[2].finality.as_deref(),
            Some("forming")
        );
        assert_eq!(
            series.writer_receipts[2].observed_at.as_deref(),
            Some("2026-09-18T19:03:00Z")
        );
        let _ = std::fs::remove_dir_all(root);
    }

    #[test]
    fn n14_e_batch_axis_is_exact_and_has_no_fallback_alias() {
        assert_eq!(batch_axis("J").unwrap(), ("krx", "j".into()));
        assert_eq!(batch_axis("NX").unwrap(), ("nxt", "nx".into()));
        assert_eq!(batch_axis("UN").unwrap(), ("unified", "un".into()));
        assert!(batch_axis("").is_err());
    }

    #[test]
    fn n14_e_batch_policy_keeps_hard_caps() {
        let mut policy = CandleBatchPolicy {
            revision: "test".into(),
            max_codes: 200,
            max_bars: 1560,
            max_body_bytes: 64 * 1024,
            max_response_bytes: 64 * 1024 * 1024,
            timeout_ms: 30_000,
            concurrency: 2,
        };
        assert!(validate_candle_batch_policy(&policy).is_ok());
        policy.max_codes = 201;
        assert!(validate_candle_batch_policy(&policy).is_err());
        policy.max_codes = 200;
        policy.max_response_bytes += 1;
        assert!(validate_candle_batch_policy(&policy).is_err());
        policy.max_response_bytes -= 1;
        policy.max_body_bytes = 0;
        assert!(validate_candle_batch_policy(&policy).is_err());
        policy.max_body_bytes = 64 * 1024;
        policy.concurrency = 0;
        assert!(validate_candle_batch_policy(&policy).is_err());
    }

    #[test]
    fn n14_r13_candidate_policy_has_go_schema() {
        let raw = include_str!("../../contracts/candle-batch-policy-candidate-n14-e0.json");
        let policy: CandleBatchPolicy = serde_json::from_str(raw).unwrap();
        assert!(validate_candle_batch_policy(&policy).is_ok());
        assert_eq!(policy.revision, "n14-e0-w-e-b1");
        assert_eq!(policy.max_codes, 200);
        assert_eq!(policy.max_bars, 1560);
        assert_eq!(policy.max_body_bytes, 65536);
        assert_eq!(policy.max_response_bytes, 67108864);
        assert_eq!(policy.timeout_ms, 5000);
        assert_eq!(policy.concurrency, 2);
    }

    fn policy(max_codes: usize, timeout_ms: u64, cap: usize) -> CandleBatchPolicy {
        CandleBatchPolicy {
            revision: "test".into(),
            max_codes,
            max_bars: 10,
            max_body_bytes: 8192,
            max_response_bytes: cap,
            timeout_ms,
            concurrency: 1,
        }
    }

    async fn state_for(
        handler: axum::Router,
    ) -> (
        EngineState,
        Arc<AtomicUsize>,
        tokio::task::JoinHandle<()>,
        std::path::PathBuf,
    ) {
        let root = std::env::temp_dir().join(format!(
            "n14-e-batch-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        std::fs::create_dir_all(&root).unwrap();
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let task = tokio::spawn(async move {
            axum::serve(listener, handler).await.unwrap();
        });
        let requests = Arc::new(AtomicUsize::new(0));
        (
            super::tests::n7f_test_state(&root, &url),
            requests,
            task,
            root,
        )
    }

    #[tokio::test]
    async fn n14_e_batch_404_413_503_have_no_get_fallback() {
        for status in [
            axum::http::StatusCode::NOT_FOUND,
            axum::http::StatusCode::PAYLOAD_TOO_LARGE,
            axum::http::StatusCode::SERVICE_UNAVAILABLE,
        ] {
            let seen = Arc::new(AtomicUsize::new(0));
            let seen_handler = seen.clone();
            let app = axum::Router::new().fallback(move |request: axum::extract::Request| {
                let seen = seen_handler.clone();
                async move {
                    assert_eq!(request.method(), axum::http::Method::POST);
                    assert_eq!(request.uri().path(), "/api/markets/realtime/candles/batch");
                    seen.fetch_add(1, Ordering::SeqCst);
                    status
                }
            });
            let (state, _, server, root) = state_for(app).await;
            let result = fetch_feed_minute_candles_batch_with_policy(
                &state,
                &["005930".into()],
                "J",
                chrono::Utc::now(),
                // W-INTEG-FIX: the deadline is not under test; the 30 s cap only
                // stops a loaded host from turning a fast status into a timeout.
                Ok(policy(200, 30_000, 4096)),
            )
            .await;
            assert!(result["005930"]
                .as_ref()
                .unwrap_err()
                .contains(&status.to_string()));
            assert_eq!(seen.load(Ordering::SeqCst), 1);
            server.abort();
            let _ = std::fs::remove_dir_all(root);
        }
    }

    /// Polls `fetch` on the paused current-thread clock (W-INTEG-FIX). The test
    /// future stays runnable through `yield_now`, so the scheduler only parks
    /// with a zero timeout: loopback I/O keeps progressing but tokio never
    /// auto-advances the paused clock while a request is still in flight.
    /// Virtual time moves only when `step` says so, after the handler counted
    /// the request it is about to hold. The std-clock deadline is a hang
    /// watchdog only; no assertion depends on it.
    async fn drive_paused<F: std::future::Future>(
        fetch: F,
        seen: &AtomicUsize,
        step: Duration,
    ) -> F::Output {
        tokio::pin!(fetch);
        let watchdog = std::time::Instant::now() + Duration::from_secs(30);
        let mut advanced_for = 0;
        loop {
            tokio::select! {
                result = &mut fetch => return result,
                _ = tokio::task::yield_now() => {
                    let arrived = seen.load(Ordering::SeqCst);
                    if arrived > advanced_for {
                        advanced_for = arrived;
                        tokio::time::advance(step).await;
                    }
                    assert!(
                        std::time::Instant::now() < watchdog,
                        "real-time watchdog expired before the batch fetch finished"
                    );
                }
            }
        }
    }

    #[tokio::test(start_paused = true)]
    async fn n14_e_chunk_timeout_cancels_remaining_chunks() {
        let seen = Arc::new(AtomicUsize::new(0));
        let seen_handler = seen.clone();
        let app = axum::Router::new().fallback(move |request: axum::extract::Request| {
            let seen = seen_handler.clone();
            async move {
                assert_eq!(request.method(), axum::http::Method::POST);
                assert_eq!(request.uri().path(), "/api/markets/realtime/candles/batch");
                // Counted in the same poll that arms the 50 ms sleep, so the
                // 10 ms advance below always lands while this answer is held.
                seen.fetch_add(1, Ordering::SeqCst);
                tokio::time::sleep(Duration::from_millis(50)).await;
                axum::http::StatusCode::OK
            }
        });
        let (state, _, server, root) = state_for(app).await;
        let codes = vec!["005930".into(), "000660".into()];
        // The first chunk's arrival advances time by exactly its 10 ms deadline
        // while the handler still holds the answer. A second chunk sent anyway
        // would reach the handler and fail the count below.
        let result = drive_paused(
            fetch_feed_minute_candles_batch_with_policy(
                &state,
                &codes,
                "J",
                chrono::Utc::now(),
                Ok(policy(1, 10, 4096)),
            ),
            &seen,
            Duration::from_millis(10),
        )
        .await;
        assert!(result
            .values()
            .all(|value| value.as_ref().unwrap_err() == "batch_chunk_deadline_exceeded"));
        assert_eq!(
            seen.load(Ordering::SeqCst),
            1,
            "remaining chunk must be cancelled"
        );
        server.abort();
        let _ = std::fs::remove_dir_all(root);
    }

    #[tokio::test]
    async fn n14_e_streaming_cap_is_checked_before_json_decode() {
        let app = axum::Router::new().fallback(|| async {
            let chunks = vec![
                Ok::<_, std::convert::Infallible>(axum::body::Bytes::from(vec![b'x'; 3000])),
                Ok(axum::body::Bytes::from(vec![b'y'; 1097])),
            ];
            axum::response::Response::new(axum::body::Body::from_stream(futures::stream::iter(
                chunks,
            )))
        });
        let (state, _, server, root) = state_for(app).await;
        let result = fetch_feed_minute_candles_batch_with_policy(
            &state,
            &["005930".into()],
            "J",
            chrono::Utc::now(),
            Ok(policy(1, 30_000, 4096)), // deadline not under test (W-INTEG-FIX)
        )
        .await;
        assert_eq!(
            result["005930"].as_ref().unwrap_err(),
            "batch_response_bytes_exceeded"
        );
        server.abort();
        let _ = std::fs::remove_dir_all(root);
    }

    #[tokio::test(start_paused = true)]
    async fn n14_e_cycle_deadline_is_distinct_from_chunk_deadline() {
        let seen = Arc::new(AtomicUsize::new(0));
        let seen_handler = seen.clone();
        let app = axum::Router::new().fallback(move |request: axum::extract::Request| { let seen = seen_handler.clone(); async move {
            let body = axum::body::to_bytes(request.into_body(), 64 * 1024).await.unwrap();
            let input: serde_json::Value = serde_json::from_slice(&body).unwrap();
            // Counted in the same poll that arms the 50 ms sleep (see drive_paused).
            seen.fetch_add(1, Ordering::SeqCst);
            tokio::time::sleep(Duration::from_millis(50)).await;
            let code = input["codes"][0].as_str().unwrap();
            axum::Json(serde_json::json!({"schema_version":1,"capability_revision":"test","venue":input["venue"],"market_session":input["market_session"],"trading_date":input["trading_date"],"as_of":input["as_of"],"results":[{"code":code,"status":"ok","bars":[{"ts":1,"o":1.0,"h":1.0,"l":1.0,"c":1.0,"v":1.0}],"newest_ts":1}]}))
        }});
        let (state, _, server, root) = state_for(app).await;
        let codes = (0..40).map(|index| format!("C{index}")).collect::<Vec<_>>();
        // Every arrival advances 50 ms: each chunk ends well inside its 500 ms
        // deadline while the 1500 ms cycle budget runs out at the 30th chunk.
        let result = drive_paused(
            fetch_feed_minute_candles_batch_with_policy(
                &state,
                &codes,
                "J",
                chrono::Utc::now(),
                Ok(policy(1, 500, 4096)),
            ),
            &seen,
            Duration::from_millis(50),
        )
        .await;
        assert!(result.values().any(|value| value
            .as_ref()
            .is_err_and(|error| error == "batch_cycle_deadline_exceeded")));
        assert!(
            seen.load(Ordering::SeqCst) < codes.len(),
            "cycle deadline must cancel an unstarted chunk"
        );
        server.abort();
        let _ = std::fs::remove_dir_all(root);
    }

    #[tokio::test]
    async fn n14_e_one_batch_is_shared_and_checked_status_is_preserved() {
        let seen = Arc::new(AtomicUsize::new(0));
        let seen_handler = seen.clone();
        let app = axum::Router::new().fallback(move |request: axum::extract::Request| { let seen = seen_handler.clone(); async move {
            seen.fetch_add(1, Ordering::SeqCst);
            let body = axum::body::to_bytes(request.into_body(), 64 * 1024).await.unwrap();
            let input: serde_json::Value = serde_json::from_slice(&body).unwrap();
            axum::Json(serde_json::json!({"schema_version":1,"capability_revision":"test","venue":input["venue"],"market_session":input["market_session"],"trading_date":input["trading_date"],"as_of":input["as_of"],"results":[
                {"code":"A","status":"ok","bars":[{"ts":1,"o":1.0,"h":1.0,"l":1.0,"c":1.0,"v":1.0}],"newest_ts":1},
                {"code":"B","status":"redis_error","bars":[]}
            ]}))
        }});
        let (state, _, server, root) = state_for(app).await;
        let result = fetch_feed_minute_candles_batch_with_policy(
            &state,
            &["A".into(), "B".into()],
            "J",
            chrono::Utc::now(),
            Ok(policy(200, 30_000, 4096)), // deadline not under test (W-INTEG-FIX)
        )
        .await;
        assert_eq!(seen.load(Ordering::SeqCst), 1);
        assert_eq!(
            result["A"]
                .as_ref()
                .unwrap()
                .clone()
                .into_checked_bars()
                .unwrap()
                .len(),
            1
        );
        assert_eq!(
            result["B"].as_ref().unwrap_err(),
            "batch_result_status:redis_error"
        );
        let primary = result["A"].clone().unwrap().into_checked_bars().unwrap();
        let auxiliary = result["A"].clone().unwrap().into_checked_bars().unwrap();
        assert_eq!(
            primary, auxiliary,
            "primary and auxiliary reuse the same cycle result"
        );
        assert_eq!(seen.load(Ordering::SeqCst), 1);
        server.abort();
        let _ = std::fs::remove_dir_all(root);
    }
}

async fn read_capped_response(
    mut response: reqwest::Response,
    cap: usize,
) -> Result<Vec<u8>, String> {
    if let Some(length) = response.content_length() {
        if length > cap as u64 {
            return Err("batch_response_bytes_exceeded".into());
        }
    }
    let mut raw =
        Vec::with_capacity(response.content_length().unwrap_or(0).min(cap as u64) as usize);
    while let Some(chunk) = response
        .chunk()
        .await
        .map_err(|e| format!("batch_body: {e}"))?
    {
        if raw.len().saturating_add(chunk.len()) > cap {
            return Err("batch_response_bytes_exceeded".into());
        }
        raw.extend_from_slice(&chunk);
    }
    Ok(raw)
}

pub(crate) async fn fetch_feed_minute_candles_batch_checked(
    state: &EngineState,
    codes: &[String],
    market_session: &str,
    now: chrono::DateTime<chrono::Utc>,
) -> HashMap<String, Result<CheckedCandleBatchSeries, String>> {
    fetch_feed_minute_candles_batch_with_policy(
        state,
        codes,
        market_session,
        now,
        candle_batch_policy(),
    )
    .await
}

async fn fetch_feed_minute_candles_batch_with_policy(
    state: &EngineState,
    codes: &[String],
    market_session: &str,
    now: chrono::DateTime<chrono::Utc>,
    policy: Result<CandleBatchPolicy, String>,
) -> HashMap<String, Result<CheckedCandleBatchSeries, String>> {
    let mut output = HashMap::new();
    if codes.is_empty() {
        return output;
    }
    let policy = match policy {
        Ok(value) => value,
        Err(error) => {
            for code in codes {
                output.insert(code.clone(), Err(error.clone()));
            }
            return output;
        }
    };
    let (venue, request_session) = match batch_axis(market_session) {
        Ok(value) => value,
        Err(error) => {
            for code in codes {
                output.insert(code.clone(), Err(error.clone()));
            }
            return output;
        }
    };
    let trading_date = match freshness::trading_date(market_session, now, true) {
        Ok(date) => date.to_string(),
        Err(error) => {
            for code in codes {
                output.insert(code.clone(), Err(error.clone()));
            }
            return output;
        }
    };
    let cycle_budget = Duration::from_millis(policy.timeout_ms.saturating_mul(3));
    let cycle = async {
        for chunk in codes.chunks(policy.max_codes) {
            let as_of = now.to_rfc3339();
            let request = CandleBatchRequest {
                codes: chunk,
                market_session: &request_session,
                venue,
                trading_date: trading_date.clone(),
                as_of: as_of.clone(),
                max_bars: policy.max_bars,
            };
            let chunk_work = async {
                let response = state
                    .http
                    .post(format!(
                        "{}/api/markets/realtime/candles/batch",
                        state.gateway_internal_url.trim_end_matches('/')
                    ))
                    .json(&request)
                    .send()
                    .await
                    .map_err(|e| format!("batch_transport: {e}"))?;
                let status = response.status();
                if !status.is_success() {
                    return Err(format!("batch_http_status:{status}"));
                }
                read_capped_response(response, policy.max_response_bytes).await
            };
            let raw = tokio::time::timeout(Duration::from_millis(policy.timeout_ms), chunk_work)
                .await
                .map_err(|_| "batch_chunk_deadline_exceeded".to_string())??;
            let envelope: CandleBatchEnvelope =
                serde_json::from_slice(&raw).map_err(|_| "batch_decode_error".to_string())?;
            if envelope.schema_version != 1
                || envelope.capability_revision != policy.revision
                || envelope.venue != venue
                || envelope.market_session != request_session
                || envelope.trading_date != trading_date
                || envelope.as_of != as_of
            {
                return Err("batch_envelope_mismatch".into());
            }
            if envelope.results.len() != chunk.len() {
                return Err("batch_result_count_mismatch".into());
            }
            let mut chunk_output = HashMap::with_capacity(chunk.len());
            for (expected, result) in chunk.iter().zip(envelope.results) {
                if result.code != *expected {
                    return Err("batch_result_code_mismatch".into());
                }
                if result.status != "ok" {
                    chunk_output.insert(
                        expected.clone(),
                        Err(format!("batch_result_status:{}", result.status)),
                    );
                    continue;
                }
                if result.bars.len() > policy.max_bars {
                    return Err("batch_result_bars_exceeded".into());
                }
                let mut bars = Vec::with_capacity(result.bars.len());
                let mut writer_receipts = Vec::with_capacity(result.bars.len());
                let mut evidence_bars = Vec::with_capacity(result.bars.len());
                let mut evidence_indexes = Vec::with_capacity(result.bars.len());
                for row in result.bars {
                    let bar = candle::Candle {
                        ts: row.ts,
                        open: row.o,
                        high: row.h,
                        low: row.l,
                        close: row.c,
                        volume: row.v,
                    };
                    if bar.ts <= 0
                        || ![bar.open, bar.high, bar.low, bar.close]
                            .iter()
                            .all(|v| v.is_finite() && *v > 0.0)
                        || !bar.volume.is_finite()
                        || bar.volume < 0.0
                    {
                        bars.clear();
                        break;
                    }
                    let sink = crate::n16_writer_receipt_adapter::EvidenceSink {
                        provider: receipt_provider_for_bar_source(&row.source).into(),
                        market: if venue == "us" {
                            "us".into()
                        } else {
                            "kr".into()
                        },
                        listing_exchange: String::new(),
                        symbol: expected.clone(),
                        // owner_id + flush_seq is the instance identity. The Redis
                        // bar does not repeat the writer's provider-specific axis/TR;
                        // the receipt owner/flush records retain and bind those values.
                        feed_axis: String::new(),
                        tr: String::new(),
                        channel: "trade".into(),
                    };
                    let identity = WriterReceiptBarState {
                        ts: bar.ts,
                        owner_id: (!row.owner_id.is_empty()).then(|| row.owner_id.clone()),
                        flush_seq: (row.flush_seq > 0).then_some(row.flush_seq),
                        origin: (!row.origin.is_empty()).then(|| row.origin.clone()),
                        sink: sink.clone(),
                        state: None,
                        source: (!row.source.is_empty()).then(|| row.source.clone()),
                        session: (!row.session.is_empty()).then(|| row.session.clone()),
                        capture_coverage: (!row.capture_coverage.is_empty())
                            .then(|| row.capture_coverage.clone()),
                        finality: (!row.finality.is_empty()).then(|| row.finality.clone()),
                        observed_at: (!row.observed_at.is_empty()).then(|| row.observed_at.clone()),
                        collection_generation: None,
                    };
                    writer_receipts.push(identity);
                    if !row.owner_id.is_empty() && row.flush_seq > 0 && !row.origin.is_empty() {
                        let evidence = crate::n16_writer_receipt_adapter::EvidenceBar {
                            owner_id: row.owner_id,
                            flush_seq: row.flush_seq,
                            sink,
                            bucket_ts: bar.ts,
                            o: bar.open,
                            h: bar.high,
                            l: bar.low,
                            c: bar.close,
                            v: bar.volume,
                            origin: row.origin,
                        };
                        evidence_indexes.push(writer_receipts.len() - 1);
                        evidence_bars.push(evidence);
                    }
                    bars.push(bar);
                }
                let mut writer_failure_windows = Vec::new();
                if !evidence_bars.is_empty() {
                    if let Ok(receipt) =
                        crate::n16_writer_receipt_adapter::consume_runtime_writer_receipt_batch(
                            now,
                            &evidence_bars,
                        )
                    {
                        for ((index, state), generation) in evidence_indexes
                            .into_iter()
                            .zip(receipt.states)
                            .zip(receipt.collection_generations)
                        {
                            writer_receipts[index].state = Some(state);
                            writer_receipts[index].collection_generation = generation;
                        }
                        writer_failure_windows = receipt.explicit_failures;
                    }
                }
                if bars.is_empty() {
                    chunk_output.insert(expected.clone(), Err("batch_result_invalid_ohlcv".into()));
                } else {
                    bars.sort_by_key(|bar| bar.ts);
                    writer_receipts.sort_by_key(|bar| bar.ts);
                    chunk_output.insert(
                        expected.clone(),
                        Ok(CheckedCandleBatchSeries {
                            bars,
                            source: result.source,
                            session: result.session,
                            capture_coverage: result.capture_coverage,
                            finality: result.finality,
                            observed_at: result.observed_at,
                            newest_ts: result.newest_ts,
                            writer_receipts,
                            writer_failure_windows,
                        }),
                    );
                }
            }
            output.extend(chunk_output);
        }
        Ok::<(), String>(())
    };
    if let Err(error) = tokio::time::timeout(cycle_budget, cycle)
        .await
        .unwrap_or_else(|_| Err("batch_cycle_deadline_exceeded".into()))
    {
        for code in codes {
            output
                .entry(code.clone())
                .or_insert_with(|| Err(error.clone()));
        }
    }
    output
}


/// Merge persistent-store minute bars (history) with the feed's realtime 1m bars
/// (today), aggregating the live 1m up to `signal_timeframe` first, so an intraday
/// eval/preview sees a fully current series without per-symbol KIS chart calls.
pub(crate) fn merge_store_and_live_minute(
    store: Vec<candle::Candle>,
    feed_1m: &[candle::Candle],
    signal_timeframe: &str,
) -> Vec<candle::Candle> {
    if feed_1m.is_empty() {
        return store;
    }
    let ncnt = crate::candle_time::minute_ncnt(signal_timeframe).unwrap_or(1);
    let live = crate::candle_time::aggregate_minute_bars(feed_1m, ncnt);
    let mut map: std::collections::BTreeMap<i64, candle::Candle> =
        std::collections::BTreeMap::new();
    for c in store {
        map.insert(c.ts, c);
    }
    for c in live {
        map.insert(c.ts, c); // live (today) overrides/extends the stored history
    }
    map.into_values().collect()
}

fn auxiliary_minute_error(
    symbol: &str,
    market_session: &str,
    trading_date: chrono::NaiveDate,
    signal_timeframe: &str,
    reason: &str,
    detail: impl std::fmt::Display,
) -> String {
    format!(
        "auxiliary_minute_integrity: symbol={} session={} trading_date={} timeframe={} reason={} {}",
        symbol.trim(),
        market_session,
        trading_date,
        normalize_signal_timeframe(signal_timeframe),
        reason,
        detail,
    )
}

/// Select the global realtime 1m stream onto one N2 session axis and prove the
/// represented target buckets before aggregation. A row outside the selected
/// session is intentionally discarded: the gateway owns one integrated stream,
/// and overlapping J/NX clocks cannot identify an execution venue. A row inside
/// a declared slot but carrying a different label is corruption, not another
/// session, and therefore fails closed with its coordinate.
pub(crate) enum AuxiliaryMinuteGrid {
    Available {
        source_slots: Vec<crate::candle_expectations::Slot>,
        source_labels: std::collections::BTreeSet<i64>,
        target_by_ts: std::collections::BTreeMap<i64, crate::candle_expectations::Slot>,
    },
    KnownClosed,
    Unavailable(String),
}

pub(crate) fn prepare_auxiliary_minute_grid<C: crate::candle_expectations::Calendar>(
    engine: &crate::candle_expectations::ExpectationEngine<C>,
    market_session: &str,
    trading_date: chrono::NaiveDate,
    signal_timeframe: &str,
) -> Result<AuxiliaryMinuteGrid, String> {
    use crate::candle_expectations::SlotOutcome;
    let source_slots = match engine
        .expected_slots(market_session, trading_date, "1m")
        .map_err(|error| error.to_string())?
    {
        SlotOutcome::Available { slots, .. } => slots,
        SlotOutcome::KnownClosed { .. } => return Ok(AuxiliaryMinuteGrid::KnownClosed),
        SlotOutcome::Unavailable { reason, .. } => {
            return Ok(AuxiliaryMinuteGrid::Unavailable(reason));
        }
    };
    let target_slots = match engine
        .expected_slots(
            market_session,
            trading_date,
            &normalize_signal_timeframe(signal_timeframe),
        )
        .map_err(|error| error.to_string())?
    {
        SlotOutcome::Available { slots, .. } => slots,
        SlotOutcome::KnownClosed { .. } => return Ok(AuxiliaryMinuteGrid::KnownClosed),
        SlotOutcome::Unavailable { reason, .. } => {
            return Ok(AuxiliaryMinuteGrid::Unavailable(reason));
        }
    };
    Ok(AuxiliaryMinuteGrid::Available {
        source_labels: source_slots.iter().map(|slot| slot.ts).collect(),
        target_by_ts: target_slots
            .into_iter()
            .map(|slot| (slot.ts, slot))
            .collect(),
        source_slots,
    })
}

pub(crate) fn validate_auxiliary_feed_minutes<C: crate::candle_expectations::Calendar>(
    engine: &crate::candle_expectations::ExpectationEngine<C>,
    symbol: &str,
    market_session: &str,
    trading_date: chrono::NaiveDate,
    feed_1m: &[candle::Candle],
    signal_timeframe: &str,
    now_ts: i64,
) -> Result<Vec<candle::Candle>, String> {
    let grid =
        prepare_auxiliary_minute_grid(engine, market_session, trading_date, signal_timeframe)?;
    validate_auxiliary_feed_minutes_with_grid(
        &grid,
        symbol,
        market_session,
        trading_date,
        feed_1m,
        signal_timeframe,
        now_ts,
    )
}

pub(crate) fn validate_auxiliary_feed_minutes_with_grid(
    grid: &AuxiliaryMinuteGrid,
    symbol: &str,
    market_session: &str,
    trading_date: chrono::NaiveDate,
    feed_1m: &[candle::Candle],
    signal_timeframe: &str,
    now_ts: i64,
) -> Result<Vec<candle::Candle>, String> {
    use std::collections::{BTreeMap, BTreeSet};

    let outcome_error = |reason: String| {
        auxiliary_minute_error(
            symbol,
            market_session,
            trading_date,
            signal_timeframe,
            "slot_grid_unavailable",
            reason,
        )
    };
    let (source_slots, source_labels, target_by_ts) = match grid {
        AuxiliaryMinuteGrid::Available {
            source_slots,
            source_labels,
            target_by_ts,
        } => (source_slots, source_labels, target_by_ts),
        AuxiliaryMinuteGrid::KnownClosed => return Ok(Vec::new()),
        AuxiliaryMinuteGrid::Unavailable(reason) => {
            return Err(outcome_error(reason.clone()));
        }
    };

    let mut selected = BTreeMap::new();
    for bar in feed_1m {
        if source_labels.contains(&bar.ts) {
            if selected.insert(bar.ts, *bar).is_some() {
                return Err(auxiliary_minute_error(
                    symbol,
                    market_session,
                    trading_date,
                    signal_timeframe,
                    "duplicate_minute_label",
                    format_args!("ts={}", bar.ts),
                ));
            }
            continue;
        }
        if source_slots
            .iter()
            .any(|slot| bar.ts > slot.ts && bar.ts < slot.ts_end)
        {
            return Err(auxiliary_minute_error(
                symbol,
                market_session,
                trading_date,
                signal_timeframe,
                "unexpected_minute_label",
                format_args!("ts={}", bar.ts),
            ));
        }
        // The realtime Redis series is integrated. Rows wholly outside this
        // session (including J's NXT-only premarket) are not candidates.
    }
    if selected.is_empty() {
        return Ok(Vec::new());
    }

    let selected_labels: BTreeSet<i64> = selected.keys().copied().collect();
    let first = *selected_labels.first().expect("selected is non-empty");
    let last = *selected_labels.last().expect("selected is non-empty");
    if let Some(missing) = source_slots
        .iter()
        .filter(|slot| slot.ts >= first && slot.ts <= last)
        .find(|slot| !selected_labels.contains(&slot.ts))
    {
        return Err(auxiliary_minute_error(
            symbol,
            market_session,
            trading_date,
            signal_timeframe,
            "minute_gap",
            format_args!(
                "missing_ts={} observed_start={} observed_end={}",
                missing.ts, first, last
            ),
        ));
    }

    let width = i64::from(crate::candle_time::minute_ncnt(signal_timeframe).unwrap_or(1)) * 60;
    let mut observed_buckets: BTreeMap<i64, i64> = BTreeMap::new();
    for ts in selected_labels.iter().copied() {
        let bucket_ts = ts.div_euclid(width) * width;
        if !target_by_ts.contains_key(&bucket_ts) {
            return Err(auxiliary_minute_error(
                symbol,
                market_session,
                trading_date,
                signal_timeframe,
                "unexpected_target_label",
                format_args!("source_ts={ts} target_ts={bucket_ts}"),
            ));
        }
        observed_buckets
            .entry(bucket_ts)
            .and_modify(|end| *end = (*end).max(ts))
            .or_insert(ts);
    }
    for (bucket_ts, observed_end) in observed_buckets {
        let target = &target_by_ts[&bucket_ts];
        let completed = target.settled_at <= now_ts;
        if let Some(missing) = source_slots
            .iter()
            .filter(|slot| slot.ts.div_euclid(width) * width == bucket_ts)
            .filter(|slot| completed || slot.ts <= observed_end)
            .find(|slot| !selected_labels.contains(&slot.ts))
        {
            return Err(auxiliary_minute_error(
                symbol,
                market_session,
                trading_date,
                signal_timeframe,
                "minute_gap",
                format_args!(
                    "target_ts={bucket_ts} target_kind={:?} missing_ts={} observed_end={observed_end}",
                    target.kind, missing.ts
                ),
            ));
        }
    }

    Ok(selected.into_values().collect())
}

/// Keep completed bars for a session-aware auxiliary minute series using N2's
/// actual slot settlement boundary. Historical bars precede today's first slot;
/// today's rows must be declared slot labels and must have settled. This helper
/// is intentionally minute-only so the shared D/W/M/Y visibility contract and
/// the still-separate native 60m design remain unchanged.
pub(crate) fn retain_settled_auxiliary_minutes<C: crate::candle_expectations::Calendar>(
    engine: &crate::candle_expectations::ExpectationEngine<C>,
    symbol: &str,
    market_session: &str,
    trading_date: chrono::NaiveDate,
    candles: Vec<candle::Candle>,
    signal_timeframe: &str,
    now_ts: i64,
) -> Result<Vec<candle::Candle>, String> {
    use crate::candle_expectations::SlotOutcome;
    use std::collections::BTreeMap;

    let outcome_error = |reason: String| {
        auxiliary_minute_error(
            symbol,
            market_session,
            trading_date,
            signal_timeframe,
            "slot_grid_unavailable",
            reason,
        )
    };
    let slots = match engine
        .expected_slots(
            market_session,
            trading_date,
            &normalize_signal_timeframe(signal_timeframe),
        )
        .map_err(|error| outcome_error(error.to_string()))?
    {
        SlotOutcome::Available { slots, .. } => slots,
        SlotOutcome::KnownClosed { .. } => return Ok(candles),
        SlotOutcome::Unavailable { reason, .. } => return Err(outcome_error(reason)),
    };
    let Some(first_ts) = slots.first().map(|slot| slot.ts) else {
        return Ok(candles);
    };
    let slots_by_ts: BTreeMap<_, _> = slots.iter().map(|slot| (slot.ts, slot)).collect();
    Ok(candles
        .into_iter()
        .filter(|bar| {
            bar.ts < first_ts
                || slots_by_ts
                    .get(&bar.ts)
                    .is_some_and(|slot| slot.settled_at <= now_ts)
        })
        .collect())
}






pub(crate) fn benchmark_market_for_symbol(
    data_root: &str,
    symbol: &str,
) -> Result<RuntimeBenchmarkMarket, String> {
    let normalized = symbol.trim().trim_start_matches('A');
    // 국장 단축코드: 숫자로 시작하는 6자리 영숫자(예: 0030R0). 마스터에 없으면 미확인 오류.
    if normalized.len() == 6
        && normalized.as_bytes()[0].is_ascii_digit()
        && normalized.bytes().all(|byte| byte.is_ascii_digit() || byte.is_ascii_uppercase())
    {
        let market = crate::master::load_symbols(data_root)
            .into_iter()
            .find(|entry| entry.code.trim_start_matches('A') == normalized)
            .map(|entry| entry.market.to_ascii_uppercase())
            .ok_or_else(|| {
                format!(
                    "{symbol}의 KOSPI/KOSDAQ 시장을 symbols.json에서 확인할 수 없어 benchmark_target=auto를 해석할 수 없습니다"
                )
            })?;
        return match market.as_str() {
            "KOSPI" => Ok(RuntimeBenchmarkMarket::Kospi),
            "KOSDAQ" => Ok(RuntimeBenchmarkMarket::Kosdaq),
            other => Err(format!(
                "{symbol}의 시장 `{other}`는 beta/alpha benchmark를 지원하지 않습니다"
            )),
        };
    }
    if !normalized.is_empty()
        && normalized
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'-' | b'/' | b'_'))
    {
        return Ok(RuntimeBenchmarkMarket::Us);
    }
    Err(format!(
        "{symbol}의 시장을 판별할 수 없습니다 — benchmark 대상 시장을 포함한 정상 종목코드를 사용하세요"
    ))
}

pub(crate) fn validate_benchmark_session(
    market: RuntimeBenchmarkMarket,
    timeframe: &str,
    market_session: Option<&str>,
) -> Result<(), String> {
    if signal_timeframe_intraday_minutes(timeframe).is_none() {
        return Ok(());
    }
    let actual = market_session.map(str::trim).unwrap_or_default();
    match market {
        RuntimeBenchmarkMarket::Kospi | RuntimeBenchmarkMarket::Kosdaq if actual == "J" => Ok(()),
        RuntimeBenchmarkMarket::Kospi | RuntimeBenchmarkMarket::Kosdaq => Err(format!(
            "국장 장중 beta/alpha는 KRX 정규장(J)에서만 사용할 수 있습니다 (현재 session: {})",
            if actual.is_empty() {
                "미지정"
            } else {
                actual
            }
        )),
        RuntimeBenchmarkMarket::Us if actual.eq_ignore_ascii_case("regular") => Ok(()),
        RuntimeBenchmarkMarket::Us => {
            Err(format!(
            "미장 장중 beta/alpha는 정규장(regular)에서만 사용할 수 있습니다 (현재 session: {})",
            if actual.is_empty() { "미지정" } else { actual }
        ))
        }
    }
}




pub(crate) struct RuntimeSeriesContextRequest<'a> {
    pub(crate) plan: &'a graph_runtime::model::RuntimeGraphPlan,
    pub(crate) symbol: &'a str,
    pub(crate) base_timeframe: &'a str,
    pub(crate) base_candles: &'a [candle::Candle],
    pub(crate) market_session: Option<&'a str>,
    pub(crate) feed_batch: Option<&'a HashMap<String, Result<CheckedCandleBatchSeries, String>>>,
    pub(crate) now: chrono::DateTime<chrono::Utc>,
}


#[cfg(test)]
pub(super) mod tests {
    use super::*;

    #[test]
    fn alphanumeric_korean_code_is_not_classified_as_us() {
        let err = benchmark_market_for_symbol("/nonexistent-data-root", "0030R0").unwrap_err();
        assert!(err.contains("symbols.json"), "{err}");
        assert!(matches!(
            benchmark_market_for_symbol("/nonexistent-data-root", "AAPL"),
            Ok(RuntimeBenchmarkMarket::Us)
        ));
    }

    #[test]
    fn n18_r1_aftermarket_daily_ttl_and_existing_settlement_boundaries() {
        // Retain WTS settlement inputs; the removed storage TTL is out of scope.
        assert_eq!(crate::candle_time::venue_settle_hhmm("krx"), (20, 10));
        assert_eq!(crate::candle_time::venue_settle_hhmm("nxt"), (20, 30));
        assert_eq!(crate::candle_time::venue_settle_hhmm("unified"), (20, 30));
    }




    fn fixture_batch_policy() -> CandleBatchPolicy {
        CandleBatchPolicy {
            revision: "fixture-e0".into(),
            max_codes: 200,
            max_bars: 1560,
            max_body_bytes: 64 * 1024,
            max_response_bytes: 64 * 1024 * 1024,
            timeout_ms: 500,
            concurrency: 2,
        }
    }


    pub(crate) fn n7f_test_state(root: &std::path::Path, gateway_url: &str) -> EngineState {
        EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::builder().no_proxy().build().unwrap(),
            auth: None,
            ls_auth: None,

            data_root: root.to_str().unwrap().into(),
            gateway_internal_url: gateway_url.into(),
            context_service_url: gateway_url.into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        }
    }

    fn n7f_fixed_now() -> chrono::DateTime<chrono::Utc> {
        chrono::DateTime::parse_from_rfc3339("2026-09-03T10:05:00+09:00")
            .unwrap()
            .with_timezone(&chrono::Utc)
    }

    fn write_n7f_krx_calendar(root: &std::path::Path) -> (chrono::NaiveDate, chrono::NaiveDate) {
        let today = n7f_fixed_now()
            .with_timezone(&chrono_tz::Asia::Seoul)
            .date_naive();
        let previous = today.pred_opt().unwrap();
        std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
        let entries = vec![
            crate::candle_expectations::tests::ordinary("kr", "krx", previous),
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                today,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            ),
        ];
        std::fs::write(
            root.join("shared/market-calendar/market-ledger.json"),
            serde_json::to_vec(&serde_json::json!({
                "schema_version": 2,
                "generated_at": chrono::Utc::now().to_rfc3339(),
                "entries": entries,
            }))
            .unwrap(),
        )
        .unwrap();
        (today, previous)
    }

    fn auxiliary_grid_engine(
        trading_date: chrono::NaiveDate,
    ) -> crate::candle_expectations::ExpectationEngine<
        crate::candle_expectations::tests::MemoryCalendar,
    > {
        let mut calendar = crate::candle_expectations::tests::MemoryCalendar::default();
        for (market, venue) in [("kr", "krx"), ("kr", "nxt"), ("us", "regular")] {
            calendar.0.insert(
                (market.into(), venue.into(), trading_date),
                crate::candle_expectations::tests::ordinary(market, venue, trading_date),
            );
        }
        crate::candle_expectations::ExpectationEngine::with_calendar(
            calendar,
            &crate::calendar_contract::contract_dir(),
            0,
        )
        .unwrap()
    }

    fn auxiliary_slots(
        engine: &crate::candle_expectations::ExpectationEngine<
            crate::candle_expectations::tests::MemoryCalendar,
        >,
        session: &str,
        trading_date: chrono::NaiveDate,
        timeframe: &str,
    ) -> Vec<crate::candle_expectations::Slot> {
        match engine
            .expected_slots(session, trading_date, timeframe)
            .unwrap()
        {
            crate::candle_expectations::SlotOutcome::Available { slots, .. } => slots,
            other => panic!("expected available slots: {other:?}"),
        }
    }

    fn auxiliary_bar(ts: i64, close: f64) -> candle::Candle {
        candle::Candle::new(ts, close, close, close, close, 1.0)
    }

    fn epoch(value: &str) -> i64 {
        chrono::DateTime::parse_from_rfc3339(value)
            .unwrap()
            .timestamp()
    }

    #[test]
    fn astra_auxiliary_filters_mixed_feed_for_domestic_and_us_sessions() {
        let domestic_date = chrono::NaiveDate::from_ymd_opt(2026, 9, 4).unwrap();
        let domestic = auxiliary_grid_engine(domestic_date);
        for (session, outside_ts) in [
            ("J", epoch("2026-09-04T08:00:00+09:00")),
            ("NX", epoch("2026-09-04T08:55:00+09:00")),
            ("UN", epoch("2026-09-04T08:55:00+09:00")),
        ] {
            let inside_ts = auxiliary_slots(&domestic, session, domestic_date, "1m")[0].ts;
            let selected = validate_auxiliary_feed_minutes(
                &domestic,
                "005930",
                session,
                domestic_date,
                &[
                    auxiliary_bar(outside_ts, 777.0),
                    auxiliary_bar(inside_ts, 123.0),
                ],
                "1m",
                i64::MAX / 4,
            )
            .unwrap();
            assert_eq!(selected, vec![auxiliary_bar(inside_ts, 123.0)], "{session}");
        }

        let us_date = chrono::NaiveDate::from_ymd_opt(2026, 3, 9).unwrap();
        let us = auxiliary_grid_engine(us_date);
        let first = |session| auxiliary_slots(&us, session, us_date, "1m")[0].ts;
        assert_eq!(first("daytime"), epoch("2026-03-08T20:00:00-04:00"));
        assert_eq!(first("regular"), epoch("2026-03-09T09:30:00-04:00"));
        for (session, outside_session) in [
            ("daytime", "premarket"),
            ("premarket", "regular"),
            ("regular", "after"),
            ("after", "premarket"),
        ] {
            let inside_ts = first(session);
            let selected = validate_auxiliary_feed_minutes(
                &us,
                "AAPL",
                session,
                us_date,
                &[
                    auxiliary_bar(first(outside_session), 777.0),
                    auxiliary_bar(inside_ts, 123.0),
                ],
                "1m",
                i64::MAX / 4,
            )
            .unwrap();
            assert_eq!(selected, vec![auxiliary_bar(inside_ts, 123.0)], "{session}");
        }
    }

    #[test]
    fn astra_auxiliary_rejects_zero_to_four_source_rows_for_completed_five_minute_bar() {
        let trading_date = chrono::NaiveDate::from_ymd_opt(2026, 9, 4).unwrap();
        let engine = auxiliary_grid_engine(trading_date);
        let target_ts = epoch("2026-09-04T10:00:00+09:00");
        let source: Vec<_> = auxiliary_slots(&engine, "J", trading_date, "1m")
            .into_iter()
            .filter(|slot| slot.ts.div_euclid(300) * 300 == target_ts)
            .map(|slot| auxiliary_bar(slot.ts, 123.0))
            .collect();
        assert_eq!(source.len(), 5);
        assert!(
            validate_auxiliary_feed_minutes(
                &engine,
                "005930",
                "J",
                trading_date,
                &[],
                "5m",
                target_ts + 300,
            )
            .unwrap()
            .is_empty(),
            "0행은 상위 freshness가 stale로 분류하도록 빈 선택 결과여야 한다"
        );
        for count in 1..5 {
            let error = validate_auxiliary_feed_minutes(
                &engine,
                "005930",
                "J",
                trading_date,
                &source[..count],
                "5m",
                target_ts + 300,
            )
            .expect_err("완성 버킷의 1~4행은 결손이어야 한다");
            assert!(
                error.contains("reason=minute_gap"),
                "count={count}: {error}"
            );
            assert!(error.contains("symbol=005930 session=J"), "{error}");
        }
        assert_eq!(
            validate_auxiliary_feed_minutes(
                &engine,
                "005930",
                "J",
                trading_date,
                &source,
                "5m",
                target_ts + 300,
            )
            .unwrap(),
            source
        );
    }

    #[test]
    fn astra_auxiliary_accepts_n2_partial_and_single_print_source_shapes() {
        let trading_date = chrono::NaiveDate::from_ymd_opt(2026, 9, 4).unwrap();
        let engine = auxiliary_grid_engine(trading_date);
        let targets = auxiliary_slots(&engine, "J", trading_date, "3m");
        let partial = targets
            .iter()
            .find(|slot| {
                matches!(
                    slot.kind,
                    crate::candle_expectations::SlotKind::Partial {
                        covered_seconds: 120,
                        ..
                    }
                )
            })
            .unwrap();
        let single = targets
            .iter()
            .find(|slot| {
                matches!(
                    slot.kind,
                    crate::candle_expectations::SlotKind::SinglePrint { .. }
                )
            })
            .unwrap();
        let feed: Vec<_> = auxiliary_slots(&engine, "J", trading_date, "1m")
            .into_iter()
            .filter(|slot| {
                let bucket = slot.ts.div_euclid(180) * 180;
                bucket == partial.ts || bucket == single.ts
            })
            .map(|slot| auxiliary_bar(slot.ts, 123.0))
            .collect();
        assert_eq!(feed.len(), 3, "2분 부분봉 + 단일가 한 행");
        let selected = validate_auxiliary_feed_minutes(
            &engine,
            "005930",
            "J",
            trading_date,
            &feed,
            "3m",
            i64::MAX / 4,
        )
        .unwrap();
        let aggregated = crate::candle_time::aggregate_minute_bars(&selected, 3);
        assert_eq!(aggregated.len(), 2);
        assert_eq!(aggregated[0].ts, partial.ts);
        assert_eq!(aggregated[0].volume, 2.0);
        assert_eq!(aggregated[1].ts, single.ts);
        assert_eq!(aggregated[1].volume, 1.0);
    }

    #[test]
    fn astra_auxiliary_duplicate_unexpected_closed_unknown_and_daytime_wrap() {
        let trading_date = chrono::NaiveDate::from_ymd_opt(2026, 9, 4).unwrap();
        let engine = auxiliary_grid_engine(trading_date);
        let ts = epoch("2026-09-04T10:00:00+09:00");
        let duplicate = validate_auxiliary_feed_minutes(
            &engine,
            "005930",
            "J",
            trading_date,
            &[auxiliary_bar(ts, 1.0), auxiliary_bar(ts, 2.0)],
            "1m",
            i64::MAX / 4,
        )
        .unwrap_err();
        assert!(duplicate.contains("reason=duplicate_minute_label"));
        let unexpected = validate_auxiliary_feed_minutes(
            &engine,
            "005930",
            "J",
            trading_date,
            &[auxiliary_bar(ts + 30, 1.0)],
            "1m",
            i64::MAX / 4,
        )
        .unwrap_err();
        assert!(unexpected.contains("reason=unexpected_minute_label"));

        let mut closed_calendar = crate::candle_expectations::tests::MemoryCalendar::default();
        closed_calendar.0.insert(
            ("kr".into(), "krx".into(), trading_date),
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                trading_date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            ),
        );
        let closed = crate::candle_expectations::ExpectationEngine::with_calendar(
            closed_calendar,
            &crate::calendar_contract::contract_dir(),
            0,
        )
        .unwrap();
        assert!(validate_auxiliary_feed_minutes(
            &closed,
            "005930",
            "J",
            trading_date,
            &[auxiliary_bar(ts, 1.0)],
            "1m",
            i64::MAX / 4,
        )
        .unwrap()
        .is_empty());

        let unknown = crate::candle_expectations::ExpectationEngine::with_calendar(
            crate::candle_expectations::tests::MemoryCalendar::default(),
            &crate::calendar_contract::contract_dir(),
            0,
        )
        .unwrap();
        let error = validate_auxiliary_feed_minutes(
            &unknown,
            "005930",
            "J",
            trading_date,
            &[auxiliary_bar(ts, 1.0)],
            "1m",
            i64::MAX / 4,
        )
        .unwrap_err();
        assert!(error.contains("reason=slot_grid_unavailable"));

        let sunday_daytime = chrono::DateTime::parse_from_rfc3339("2026-03-08T21:00:00-04:00")
            .unwrap()
            .with_timezone(&chrono::Utc);
        assert_eq!(
            freshness::trading_date("daytime", sunday_daytime, true).unwrap(),
            chrono::NaiveDate::from_ymd_opt(2026, 3, 9).unwrap(),
            "daytime은 ET 벽 날짜가 아니라 다음 거래일로 wrap한다"
        );
    }

    #[test]
    fn timeframe_shortcuts_keep_exact_case_and_month_minute_distinction() {
        let cases = [
            ("D", "1d"),
            ("d", "1d"),
            ("W", "1w"),
            ("w", "1w"),
            ("M", "1mo"),
            ("m", "1d"),
            ("Y", "1y"),
            ("y", "1y"),
            ("1M", "1m"),
            ("1m", "1m"),
            ("unknown", "1d"),
        ];
        for (input, expected) in cases {
            assert_eq!(normalize_signal_timeframe(input), expected, "{input}");
        }
    }

    /// 일봉 계열 ts 규약(그 날짜의 UTC 자정)으로 테스트용 봉을 만든다.
    fn day_bar(y: i32, m: u32, d: u32, close: f64) -> candle::Candle {
        let ts = chrono::NaiveDate::from_ymd_opt(y, m, d)
            .and_then(|nd| nd.and_hms_opt(0, 0, 0))
            .map(|dt| dt.and_utc().timestamp())
            .expect("ts");
        candle::Candle::new(ts, close, close, close, close, 1.0)
    }

    fn day_bucket(y: i32, m: u32, d: u32) -> (i32, u32, u32) {
        calendar_bucket_key(day_bar(y, m, d, 1.0).ts, "1d").expect("bucket")
    }

    /// 2024-01-02 09:00 KST == 2024-01-02 00:00 UTC (KST = UTC+9), so the KRX
    /// session open is exactly this UTC-midnight epoch second.
    const SESSION_OPEN_TS: i64 = 1_704_153_600;

    /// One KRX regular session (09:00–15:29 KST inclusive) of 1m bars. Bar `i`
    /// carries distinguishable OHLCV so bucket aggregation is checkable:
    /// open = 1000+i, high = 2000+i, low = 100+i, close = 1500+i, volume = 1.
    fn session_1m_bars() -> Vec<candle::Candle> {
        (0..390)
            .map(|i| {
                candle::Candle::new(
                    SESSION_OPEN_TS + (i as i64) * 60,
                    1000.0 + i as f64,
                    2000.0 + i as f64,
                    100.0 + i as f64,
                    1500.0 + i as f64,
                    1.0,
                )
            })
            .collect()
    }

    #[test]
    fn aggregates_120m_buckets_aligned_to_kst_session_open() {
        let bars = session_1m_bars();
        let aggregated = aggregate_intraday_candles(&bars, 120);

        // 09:00–15:29 KST → buckets opening 09:00 / 11:00 / 13:00 / 15:00 KST.
        assert_eq!(aggregated.len(), 4, "120m must NOT collapse to hourly bars");
        let expected_ts: Vec<i64> = (0..4).map(|k| SESSION_OPEN_TS + k * 7_200).collect();
        let actual_ts: Vec<i64> = aggregated.iter().map(|c| c.ts).collect();
        assert_eq!(actual_ts, expected_ts);

        // First bucket: bars 0..=119 → open of bar 0, close of bar 119,
        // high = max(high), low = min(low), volume = 120.
        assert_eq!(aggregated[0].open, 1000.0);
        assert_eq!(aggregated[0].close, 1500.0 + 119.0);
        assert_eq!(aggregated[0].high, 2000.0 + 119.0);
        assert_eq!(aggregated[0].low, 100.0);
        assert_eq!(aggregated[0].volume, 120.0);
        // Last bucket (15:00 KST): only bars 360..=389 → 30 minutes of volume.
        assert_eq!(aggregated[3].open, 1000.0 + 360.0);
        assert_eq!(aggregated[3].close, 1500.0 + 389.0);
        assert_eq!(aggregated[3].volume, 30.0);
    }

    #[test]
    fn aggregates_240m_buckets_aligned_to_kst_session_open() {
        let bars = session_1m_bars();
        let aggregated = aggregate_intraday_candles(&bars, 240);

        // 09:00–15:29 KST → buckets opening 09:00 / 13:00 KST.
        assert_eq!(aggregated.len(), 2, "240m must NOT collapse to hourly bars");
        assert_eq!(aggregated[0].ts, SESSION_OPEN_TS);
        assert_eq!(aggregated[1].ts, SESSION_OPEN_TS + 14_400);

        // 09:00 bucket: bars 0..=239; 13:00 bucket: bars 240..=389.
        assert_eq!(aggregated[0].open, 1000.0);
        assert_eq!(aggregated[0].close, 1500.0 + 239.0);
        assert_eq!(aggregated[0].high, 2000.0 + 239.0);
        assert_eq!(aggregated[0].low, 100.0);
        assert_eq!(aggregated[0].volume, 240.0);
        assert_eq!(aggregated[1].open, 1000.0 + 240.0);
        assert_eq!(aggregated[1].close, 1500.0 + 389.0);
        assert_eq!(aggregated[1].volume, 150.0);
    }

    /// ≤60m behaviour must stay exactly as before the 120m/240m fix: the old
    /// chrono minute-of-hour floor and the shared epoch-aligned bucket agree for
    /// every interval dividing 60. This pins the equivalence for 30m and 60m.
    #[test]
    fn aggregation_at_or_below_60m_is_unchanged() {
        let bars = session_1m_bars();

        let old_bucket = |ts: i64, interval_minutes: u32| -> i64 {
            let dt = chrono::DateTime::from_timestamp(ts, 0).expect("ts");
            let naive = dt.naive_utc();
            use chrono::Timelike;
            let bucket_minute = (naive.minute() / interval_minutes) * interval_minutes;
            naive
                .date()
                .and_hms_opt(naive.hour(), bucket_minute, 0)
                .map(|bucket| bucket.and_utc().timestamp())
                .unwrap_or(ts)
        };

        // The exact pre-fix aggregation loop, parameterised by the old bucket fn.
        let old_aggregate = |candles: &[candle::Candle], interval_minutes: u32| {
            let mut aggregated: Vec<candle::Candle> = Vec::new();
            let mut current_bucket: Option<candle::Candle> = None;
            let mut current_bucket_ts = 0_i64;
            for candle in candles {
                let bucket_ts = old_bucket(candle.ts, interval_minutes);
                match current_bucket.take() {
                    Some(mut bucket) if current_bucket_ts == bucket_ts => {
                        bucket.high = bucket.high.max(candle.high);
                        bucket.low = bucket.low.min(candle.low);
                        bucket.close = candle.close;
                        bucket.volume += candle.volume;
                        current_bucket = Some(bucket);
                    }
                    previous => {
                        if let Some(bucket) = previous {
                            aggregated.push(bucket);
                        }
                        current_bucket_ts = bucket_ts;
                        current_bucket = Some(candle::Candle::new(
                            bucket_ts,
                            candle.open,
                            candle.high,
                            candle.low,
                            candle.close,
                            candle.volume,
                        ));
                    }
                }
            }
            if let Some(bucket) = current_bucket.take() {
                aggregated.push(bucket);
            }
            aggregated
        };

        for interval in [3_u32, 5, 10, 15, 30, 60] {
            let aggregated = aggregate_intraday_candles(&bars, interval);
            let reference = old_aggregate(&bars, interval);
            assert_eq!(
                aggregated, reference,
                "{interval}m aggregation must be bit-identical to the pre-fix output"
            );
            assert_eq!(
                aggregated.len(),
                (390 + interval as usize - 1) / interval as usize
            );
            // Session-open alignment: the first bucket opens at 09:00 KST.
            assert_eq!(aggregated[0].ts, SESSION_OPEN_TS);
            // Volume conservation across buckets.
            let total: f64 = aggregated.iter().map(|c| c.volume).sum();
            assert_eq!(total, 390.0);
        }
    }

    // ── 일봉 오늘 봉 병합 ────────────────────────────────────────────────────
    // 실측 달력(2026): 07-30 목 / 07-31 금 / 08-03 월. 일봉 ts 규약은 그 날짜의
    // UTC 자정(ls_rest::parse_yyyymmdd)이므로 아래 헬퍼가 저장 규약과 동일하다.









    #[test]
    fn round3_auxiliary_actual_dst_transitions() {
        for (date, count) in [("2026-03-08", 420), ("2026-11-01", 540)] {
            let day = chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d").unwrap();
            let engine = auxiliary_grid_engine(day);
            let slots = auxiliary_slots(&engine, "daytime", day, "1m");
            assert_eq!(slots.len(), count);
            assert!(slots.windows(2).all(|w| w[1].ts - w[0].ts == 60));
            let feed: Vec<_> = slots.iter().map(|s| auxiliary_bar(s.ts, 123.0)).collect();
            let selected = validate_auxiliary_feed_minutes(
                &engine,
                "AAPL",
                "daytime",
                day,
                &feed,
                "5m",
                i64::MAX / 4,
            )
            .unwrap();
            assert_eq!(selected.len(), count);
            let bars = crate::candle_time::aggregate_minute_bars(&selected, 5);
            assert_eq!(bars.len(), count / 5);
            println!(
                "actual DST {day}: minutes={} five_minute_bars={} first={} last={}",
                selected.len(),
                bars.len(),
                slots.first().unwrap().ts,
                slots.last().unwrap().ts
            );
            for slot in &slots {
                let now = chrono::DateTime::from_timestamp(slot.ts, 0).unwrap();
                assert_eq!(freshness::trading_date("daytime", now, true).unwrap(), day);
            }
        }
    }

    #[test]
    fn round3_n2_settled_visibility_covers_all_sessions() {
        for (date, sessions) in [
            ("2026-09-04", &["J", "NX", "UN"][..]),
            (
                "2026-03-09",
                &["daytime", "premarket", "regular", "after"][..],
            ),
        ] {
            let day = chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d").unwrap();
            let engine = auxiliary_grid_engine(day);
            for session in sessions {
                let slots = auxiliary_slots(&engine, session, day, "3m");
                let settled = &slots[0];
                let forming = slots
                    .iter()
                    .find(|slot| slot.settled_at > settled.settled_at)
                    .unwrap();
                let historical = auxiliary_bar(settled.ts - 86_400, 100.0);
                let visible = retain_settled_auxiliary_minutes(
                    &engine,
                    "fixture",
                    session,
                    day,
                    vec![
                        historical,
                        auxiliary_bar(settled.ts, 123.0),
                        auxiliary_bar(forming.ts, 777.0),
                    ],
                    "3m",
                    settled.settled_at,
                )
                .unwrap();
                assert_eq!(visible, vec![historical, auxiliary_bar(settled.ts, 123.0)]);
            }
        }
    }
}
