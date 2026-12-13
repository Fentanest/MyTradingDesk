//! Read-only strategy indicator lines for the stock chart overlay.
//!
//! The lines come from the job's frozen strategy snapshot and the candles already in the
//! local `history_cache`, computed by the same indicator cache the watch bot evaluates
//! with. Nothing here calls a broker or feed, changes job state or places an order.

use serde::Serialize;

use crate::{candle::Candle, graph_runtime::interpreter::ChartIndicatorLine};

use super::{
    model::WatchBotPersistedJob, EngineState, ResolvedJobRuntime,
};

pub(super) const DEFAULT_LIMIT: usize = 400;
pub(super) const MAX_LIMIT: usize = 1500;

#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct IndicatorSeriesPoint {
    pub time: i64,
    pub value: f64,
}

#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct IndicatorSeriesLine {
    pub node_id: String,
    pub title: String,
    pub indicator_id: String,
    /// `overlay` (price-axis unit) or `oscillator` (own scale).
    pub placement: &'static str,
    pub points: Vec<IndicatorSeriesPoint>,
}

#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct IndicatorSeriesResponse {
    pub available: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub reason: Option<String>,
    pub timeframe: String,
    pub evaluated_timeframe: String,
    pub series: Vec<IndicatorSeriesLine>,
}

impl IndicatorSeriesResponse {
    fn unavailable(timeframe: &str, evaluated: &str, reason: impl Into<String>) -> Self {
        Self {
            available: false,
            reason: Some(reason.into()),
            timeframe: timeframe.to_string(),
            evaluated_timeframe: evaluated.to_string(),
            series: Vec::new(),
        }
    }
}

/// Price-axis (`overlay`) vs own-scale (`oscillator`) classification of one indicator output.
pub(super) fn placement(indicator_id: &str, output: &str) -> &'static str {
    let id = indicator_id.trim().to_ascii_lowercase();
    let output = output.trim().to_ascii_lowercase();
    const PRICE_UNIT: &[&str] = &[
        "ma", "sma", "ema", "wma", "dema", "tema", "hma", "lwma", "trima", "zlema", "kama", "vidya",
        "frama", "alma", "t3", "vwma", "vwap", "supertrend", "sar", "psar", "price_source",
        "highest", "lowest", "max", "min", "midpoint", "midprice", "atr_trailing_stop",
    ];
    if PRICE_UNIT.contains(&id.as_str()) {
        return "overlay";
    }
    match id.as_str() {
        // Band indicators: the bands are prices, the derived measures are not.
        "bollinger" | "bb" | "keltner" | "accbands" | "donchian" | "pivot" => {
            if matches!(output.as_str(), "bandwidth" | "width" | "percent_b" | "pct_b" | "percent") {
                "oscillator"
            } else {
                "overlay"
            }
        }
        "ichimoku" => "overlay",
        "opening_range" => {
            if matches!(output.as_str(), "high" | "low" | "mid") { "overlay" } else { "oscillator" }
        }
        _ => "oscillator",
    }
}

/// Lines of a graph plan over `candles` (pure: no I/O). Non-finite values are omitted,
/// never replaced by 0; a line with no finite point is dropped.
pub(super) fn lines_from_candles(
    lines: Vec<ChartIndicatorLine>,
    candles: &[Candle],
) -> Vec<IndicatorSeriesLine> {
    lines
        .into_iter()
        .filter_map(|line| {
            let points = candles
                .iter()
                .zip(line.values.iter())
                .filter(|(_, value)| value.is_finite())
                .map(|(candle, value)| IndicatorSeriesPoint { time: candle.ts, value: *value })
                .collect::<Vec<_>>();
            (!points.is_empty()).then(|| IndicatorSeriesLine {
                placement: placement(&line.indicator_id, &line.output),
                node_id: line.node_id,
                title: line.title,
                indicator_id: line.indicator_id,
                points,
            })
        })
        .collect()
}

pub(super) fn build_response(
    state: &EngineState,
    job: &WatchBotPersistedJob,
    stock_code: &str,
    requested_timeframe: Option<&str>,
    limit: Option<usize>,
    now: chrono::DateTime<chrono::Utc>,
) -> IndicatorSeriesResponse {
    let evaluated = crate::candle_time::normalize_signal_timeframe(&job.config.signal_timeframe);
    let requested = requested_timeframe
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(crate::candle_time::normalize_signal_timeframe)
        .unwrap_or_else(|| evaluated.clone());
    if requested != evaluated {
        return IndicatorSeriesResponse::unavailable(
            &requested,
            &evaluated,
            format!("차트 타임프레임({requested})이 이 작업의 평가 타임프레임({evaluated})과 달라 전략 지표선을 표시하지 않습니다"),
        );
    }
    let plan = match super::resolve_job_runtime(state, &job.config) {
        Ok(ResolvedJobRuntime::Graph(plan)) => plan,
        Ok(ResolvedJobRuntime::Legacy { .. }) => {
            return IndicatorSeriesResponse::unavailable(
                &requested,
                &evaluated,
                "기본 조건 전략은 차트 지표선을 제공하지 않습니다",
            )
        }
        Err(error) => {
            return IndicatorSeriesResponse::unavailable(
                &requested,
                &evaluated,
                format!("전략을 불러오지 못했습니다: {error}"),
            )
        }
    };
    let session = job.config.market_session.clone().unwrap_or_default();
    let key = match super::history::coordinate(&state.data_root, stock_code, "self", &evaluated, &session) {
        Ok(key) => key,
        Err(error) => return IndicatorSeriesResponse::unavailable(&requested, &evaluated, error),
    };
    let limit = limit.unwrap_or(DEFAULT_LIMIT).clamp(1, MAX_LIMIT);
    let mut candles = match crate::history_cache::read_cached_recent(&state.data_root, &key, MAX_LIMIT) {
        Ok(rows) => rows,
        Err(_) => {
            return IndicatorSeriesResponse::unavailable(
                &requested,
                &evaluated,
                "저장된 봉을 읽지 못했습니다",
            )
        }
    };
    // Display only: drop bars that have not closed yet (the evaluation never reads them).
    let timing = job.config.us_daily_signal_timing;
    let closed = candles
        .iter()
        .take_while(|bar| {
            crate::history_cache::bar_timing_for_us_daily_signal(&key, bar.ts, timing)
                .is_ok_and(|(_, end)| end <= now.timestamp())
        })
        .count();
    candles.truncate(closed);
    if candles.is_empty() {
        return IndicatorSeriesResponse::unavailable(
            &requested,
            &evaluated,
            "저장된 봉이 없어 전략 지표선을 계산할 수 없습니다",
        );
    }
    // Indicators are computed over every closed cached bar (warm-up included), then the
    // newest `limit` bars are returned.
    let market = super::history::eval_market_for_symbol(stock_code).ok();
    // A US intraday selection scopes `opening_range_*` to the selected session window, exactly as the
    // evaluation does through these state keys.
    let us_session_state = market
        .as_ref()
        .filter(|market| market.tz == crate::indicator_context::MarketTimezone::Us)
        .filter(|_| !session.is_empty())
        .map(|_| {
            std::collections::BTreeMap::from([
                ("__n2_session_timezone".to_string(), serde_json::json!(crate::us_session::ZONE_NAME)),
                ("__n2_market_session".to_string(), serde_json::json!(session)),
            ])
        });
    let lines = crate::graph_runtime::interpreter::chart_indicator_lines(
        &plan, &candles, &evaluated, market, us_session_state.as_ref(),
    );
    let start = candles.len().saturating_sub(limit);
    let visible = &candles[start..];
    let lines = lines
        .into_iter()
        .map(|mut line| {
            line.values = line.values.split_off(start.min(line.values.len()));
            line
        })
        .collect();
    let series = lines_from_candles(lines, visible);
    IndicatorSeriesResponse {
        available: true,
        reason: series.is_empty().then(|| "이 전략에 차트에 그릴 수 있는 지표가 없습니다".to_string()),
        timeframe: requested,
        evaluated_timeframe: evaluated,
        series,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn placement_separates_price_unit_lines_from_own_scale_ones() {
        for (id, output) in [
            ("sma", "value"), ("ema", "value"), ("bollinger", "upper"), ("keltner", "lower"),
            ("vwap", "value"), ("supertrend", "value"), ("ichimoku", "kijun"), ("sar", "value"),
            ("donchian", "upper"), ("opening_range", "high"),
        ] {
            assert_eq!(placement(id, output), "overlay", "{id}/{output}");
        }
        for (id, output) in [
            ("rsi", "value"), ("macd", "signal"), ("obv", "value"), ("adx", "value"),
            ("atr", "value"), ("bollinger", "bandwidth"), ("bollinger", "percent_b"),
            ("opening_range", "range_pct"),
        ] {
            assert_eq!(placement(id, output), "oscillator", "{id}/{output}");
        }
    }

    fn line(values: Vec<f64>) -> ChartIndicatorLine {
        ChartIndicatorLine {
            node_id: "n1".into(), title: "T".into(), indicator_id: "sma".into(),
            output: "value".into(), values,
        }
    }

    #[test]
    fn non_finite_points_are_omitted_never_invented_as_zero() {
        let candles = (0..4).map(|i| Candle::new(1000 + i, 1.0, 1.0, 1.0, 1.0, 1.0)).collect::<Vec<_>>();
        let out = lines_from_candles(vec![line(vec![f64::NAN, 2.0, f64::INFINITY, 4.0])], &candles);
        assert_eq!(out.len(), 1);
        assert_eq!(
            out[0].points,
            vec![
                IndicatorSeriesPoint { time: 1001, value: 2.0 },
                IndicatorSeriesPoint { time: 1003, value: 4.0 },
            ]
        );
        // a line with no finite value at all is dropped rather than drawn as zeros
        assert!(lines_from_candles(vec![line(vec![f64::NAN; 4])], &candles).is_empty());
    }

    use serde_json::json;

    const DAY: i64 = 86_400;
    /// 2026-11-02 00:00 UTC (a Monday); bar `i` is the i-th calendar day.
    const FIRST: i64 = 1_793_577_600;

    fn state_at(root: &std::path::Path) -> EngineState {
        EngineState { data_root: root.to_string_lossy().into_owned(), ..Default::default() }
    }

    fn seed_daily(root: &std::path::Path, bars: &[(i64, f64)]) {
        let key = super::super::history::coordinate(root.to_str().unwrap(), "005930", "self", "1d", "J").unwrap();
        let id = crate::calendar_contract::hash(&serde_json::to_vec(&key).unwrap());
        let dir = root.join("history-cache");
        std::fs::create_dir_all(&dir).unwrap();
        let rows = bars.iter().map(|(ts, close)| json!({
            "ts": ts, "open": close, "high": close + 1.0, "low": close - 1.0, "close": close, "volume": 10.0
        })).collect::<Vec<_>>();
        let saved = json!({
            "key": key, "bars": rows, "first_supplied_ts": bars[0].0,
            "krx_finality_version": 0, "received_at": {}
        });
        std::fs::write(dir.join(format!("{id}.json")), serde_json::to_vec(&saved).unwrap()).unwrap();
    }

    fn graph_job(timeframe: &str) -> WatchBotPersistedJob {
        serde_json::from_value(json!({
            "config": {
                "id": "series", "name": "series", "strategy_name": "series", "strategy_kind": "graph",
                "enabled": false, "dry_run": true, "execution_provider": "kiwoom", "execution_profile": "prod",
                "market_session": "J", "signal_timeframe": timeframe, "allow_overnight": true,
                "stocks": [{"code": "005930", "exchange_name": "KOSPI"}],
                "builder_state": {"algorithm": {"graph": {
                    "entryTrigger": "bar_close",
                    "nodes": [
                        {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                        {"id": "ma", "kind": "indicator", "title": "MA3", "data": {"indicator_id": "sma", "alias": "ma3", "output": "value", "params": {"period": 3}}},
                        {"id": "rsi", "kind": "indicator", "title": "RSI3", "data": {"indicator_id": "rsi", "alias": "rsi3", "output": "value", "params": {"period": 3}}},
                        {"id": "buy", "kind": "action", "data": {"action": "buy"}}
                    ],
                    "edges": [
                        {"source": "trigger", "target": "ma"}, {"source": "trigger", "target": "rsi"},
                        {"source": "ma", "target": "buy"}
                    ]
                }}}
            },
            "runtime": {}
        })).unwrap()
    }

    fn now() -> chrono::DateTime<chrono::Utc> {
        "2026-12-13T00:00:00Z".parse().unwrap()
    }

    #[test]
    fn lines_come_from_cached_bars_only_with_overlay_and_oscillator_split() {
        let dir = crate::test_temp::TestTempDir::new("series-ok");
        // 10 closed bars plus one dated after `now` (not closed yet: never plotted)
        let mut bars = (0..10).map(|i| (FIRST + i * DAY, 100.0 + (i * i) as f64)).collect::<Vec<_>>();
        bars.push((now().timestamp() + 5 * DAY, 500.0));
        seed_daily(dir.path(), &bars);
        // a state with no gateway/broker: any broker call would fail the evaluation, none is made
        let state = state_at(dir.path());
        let response = build_response(&state, &graph_job("1d"), "005930", Some("D"), None, now());
        assert!(response.available, "{:?}", response.reason);
        assert_eq!((response.timeframe.as_str(), response.evaluated_timeframe.as_str()), ("1d", "1d"));
        let ma = response.series.iter().find(|l| l.node_id == "ma").expect("sma line");
        let rsi = response.series.iter().find(|l| l.node_id == "rsi").expect("rsi line");
        assert_eq!((ma.placement, rsi.placement), ("overlay", "oscillator"));
        // sma(3) is first defined on the 3rd bar: warm-up bars are omitted, not 0
        assert_eq!(ma.points.first().map(|p| p.time), Some(FIRST + 2 * DAY));
        assert_eq!(ma.points.first().map(|p| p.value), Some((100.0 + 101.0 + 104.0) / 3.0));
        assert!(ma.points.iter().chain(&rsi.points).all(|p| p.value.is_finite()));
        // the not-yet-closed bar is not in any line
        assert!(ma.points.iter().all(|p| p.time < now().timestamp()));
        assert_eq!(ma.points.last().map(|p| p.time), Some(FIRST + 9 * DAY));
        // the limit keeps the newest bars
        let limited = build_response(&state, &graph_job("1d"), "005930", None, Some(4), now());
        let ma = limited.series.iter().find(|l| l.node_id == "ma").unwrap();
        assert_eq!(ma.points.len(), 4);
        assert_eq!(ma.points.first().map(|p| p.time), Some(FIRST + 6 * DAY));
    }

    #[test]
    fn missing_cache_other_timeframe_and_legacy_jobs_answer_unavailable_with_a_reason() {
        let dir = crate::test_temp::TestTempDir::new("series-none");
        let state = state_at(dir.path());
        let empty = build_response(&state, &graph_job("1d"), "005930", Some("D"), None, now());
        assert!(!empty.available && empty.series.is_empty());
        assert!(empty.reason.as_deref().is_some_and(|r| r.contains("봉")), "{:?}", empty.reason);
        seed_daily(dir.path(), &[(FIRST, 100.0), (FIRST + DAY, 101.0)]);
        let other = build_response(&state, &graph_job("1d"), "005930", Some("5m"), None, now());
        assert!(!other.available);
        assert_eq!((other.timeframe.as_str(), other.evaluated_timeframe.as_str()), ("5m", "1d"));
        assert!(other.reason.as_deref().is_some_and(|r| r.contains("타임프레임")));
    }

    #[test]
    fn the_jobs_frozen_snapshot_is_read_not_the_strategy_file_on_disk() {
        let dir = crate::test_temp::TestTempDir::new("series-snapshot");
        let state = state_at(dir.path());
        let fixture: serde_json::Value = serde_json::from_str(include_str!(
            "../../../../../contracts/strategy/fixtures/F19-duplicate-fingerprint.json"
        )).unwrap();
        let path = crate::strategy_candidates(&state.data_root, "snap-sma").remove(0);
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        std::fs::write(&path, serde_yaml::to_string(&fixture["documents"]["D0"]).unwrap()).unwrap();
        let mut job = graph_job("1d");
        job.config.builder_state = None;
        job.config.strategy_id = "snap-sma".into();
        // without a snapshot the job reads the file
        seed_daily(dir.path(), &(0..10).map(|i| (FIRST + i * DAY, 100.0 + i as f64)).collect::<Vec<_>>());
        super::super::decision::capture_strategy_snapshot(&state, &mut job.config).unwrap();
        std::fs::remove_file(&path).unwrap();
        let pinned = build_response(&state, &job, "005930", None, None, now());
        assert!(
            !pinned.reason.as_deref().unwrap_or_default().contains("전략을 불러오지 못했습니다"),
            "snapshot ignored: {:?}", pinned.reason
        );
        let mut unpinned = job.clone();
        unpinned.config.strategy_snapshot_yaml = None;
        unpinned.config.strategy_snapshot_sha256 = None;
        let lost = build_response(&state, &unpinned, "005930", None, None, now());
        assert!(!lost.available);
        assert!(lost.reason.as_deref().is_some_and(|r| r.contains("전략을 불러오지 못했습니다")), "{:?}", lost.reason);
    }
}
