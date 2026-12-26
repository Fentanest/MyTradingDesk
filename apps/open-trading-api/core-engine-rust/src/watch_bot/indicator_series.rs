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
    let raw_out = output.trim().to_ascii_lowercase();
    let out = if raw_out.is_empty() { "value" } else { raw_out.as_str() };
    if matches!(
        id.as_str(),
        "sma"
            | "ma"
            | "ema"
            | "wma"
            | "dema"
            | "tema"
            | "hma"
            | "kama"
            | "alma"
            | "lwma"
            | "trima"
            | "t3"
            | "zlema"
            | "frama"
            | "vidya"
            | "higher_tf_ema"
            | "vwap"
            | "session_vwap"
            | "vwma"
            | "ichimoku"
            | "sar"
            | "psar"
            | "keltner"
            | "donchian"
            | "accbands"
            | "envelope"
            | "atr_trailing_stop"
            | "maximum"
            | "max"
            | "highest"
            | "highest_high"
            | "minimum"
            | "min"
            | "lowest"
            | "lowest_low"
            | "high_pullback_level"
            | "low_rebound_level"
            | "high_breakout_level"
            | "recent_extrema_band"
            | "midpoint"
            | "midprice"
            | "pivot"
            | "bb_upper"
            | "bb_middle"
            | "bb_lower"
            | "opening_range_high"
            | "opening_range_low"
            | "opening_range_mid"
            | "adaptive_exit_trail_level"
            | "regression_intercept"
    ) {
        return "overlay";
    }
    match id.as_str() {
        "bollinger" | "bb" => {
            if matches!(out, "upper" | "middle" | "lower" | "value") { "overlay" } else { "oscillator" }
        }
        "supertrend" => {
            if out == "value" { "overlay" } else { "oscillator" }
        }
        "price_source" => {
            if matches!(out, "close" | "price" | "open" | "high" | "low" | "value") {
                "overlay"
            } else {
                "oscillator"
            }
        }
        "adaptive_exit" => {
            if matches!(out, "trail_level" | "value") { "overlay" } else { "oscillator" }
        }
        "opening_range" => {
            if matches!(out, "high" | "low" | "mid" | "value") { "overlay" } else { "oscillator" }
        }
        "regression" => {
            if matches!(out, "value" | "intercept") { "overlay" } else { "oscillator" }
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
    let is_us = market
        .as_ref()
        .is_some_and(|market| market.tz == crate::indicator_context::MarketTimezone::Us);
    let investor_flow = if crate::graph_runtime::model::plan_uses_investor_flow(&plan) && !is_us {
        let upper = stock_code.trim().to_ascii_uppercase();
        let code = upper.strip_prefix('A').unwrap_or(&upper);
        crate::ls_api::read_cached_watch_bot_investor_flow(&state.data_root, code, "U")
    } else {
        None
    };
    let lines = crate::graph_runtime::interpreter::chart_indicator_lines_with_investor_flow(
        &plan, &candles, &evaluated, market, us_session_state.as_ref(), investor_flow,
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
        let mut bars = (0..10).map(|i| (FIRST + i * crate::test_support::time::DAY, 100.0 + (i * i) as f64)).collect::<Vec<_>>();
        bars.push((now().timestamp() + 5 * crate::test_support::time::DAY, 500.0));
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
        assert_eq!(ma.points.first().map(|p| p.time), Some(FIRST + 2 * crate::test_support::time::DAY));
        assert_eq!(ma.points.first().map(|p| p.value), Some((100.0 + 101.0 + 104.0) / 3.0));
        assert!(ma.points.iter().chain(&rsi.points).all(|p| p.value.is_finite()));
        // the not-yet-closed bar is not in any line
        assert!(ma.points.iter().all(|p| p.time < now().timestamp()));
        assert_eq!(ma.points.last().map(|p| p.time), Some(FIRST + 9 * crate::test_support::time::DAY));
        // the limit keeps the newest bars
        let limited = build_response(&state, &graph_job("1d"), "005930", None, Some(4), now());
        let ma = limited.series.iter().find(|l| l.node_id == "ma").unwrap();
        assert_eq!(ma.points.len(), 4);
        assert_eq!(ma.points.first().map(|p| p.time), Some(FIRST + 6 * crate::test_support::time::DAY));
    }

    #[test]
    fn missing_cache_other_timeframe_and_legacy_jobs_answer_unavailable_with_a_reason() {
        let dir = crate::test_temp::TestTempDir::new("series-none");
        let state = state_at(dir.path());
        let empty = build_response(&state, &graph_job("1d"), "005930", Some("D"), None, now());
        assert!(!empty.available && empty.series.is_empty());
        assert!(empty.reason.as_deref().is_some_and(|r| r.contains("봉")), "{:?}", empty.reason);
        seed_daily(dir.path(), &[(FIRST, 100.0), (FIRST + crate::test_support::time::DAY, 101.0)]);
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
        seed_daily(dir.path(), &(0..10).map(|i| (FIRST + i * crate::test_support::time::DAY, 100.0 + i as f64)).collect::<Vec<_>>());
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

    #[test]
    fn placement_matches_strategy_preview_classification() {
        for (id, output) in [
            ("price_source", "volume"),
            ("price_source", "change"),
            ("supertrend", "direction"),
        ] {
            assert_eq!(placement(id, output), "oscillator", "{id}.{output}");
        }
        for (id, output) in [
            ("session_vwap", "value"),
            ("adaptive_exit", "trail_level"),
            ("higher_tf_ema", "value"),
            ("maximum", "value"),
            ("minimum", "value"),
            ("highest_high", "value"),
            ("lowest_low", "value"),
            ("high_pullback_level", "value"),
            ("low_rebound_level", "value"),
            ("high_breakout_level", "value"),
            ("recent_extrema_band", "high_ref"),
            ("recent_extrema_band", "low_ref"),
            ("recent_extrema_band", "high_trigger"),
            ("recent_extrema_band", "low_trigger"),
            ("regression", "value"),
            ("regression", "intercept"),
            ("price_source", "open"),
            ("price_source", "high"),
            ("price_source", "low"),
            ("price_source", "close"),
            ("supertrend", "value"),
        ] {
            assert_eq!(placement(id, output), "overlay", "{id}.{output}");
        }
        for (id, output) in [
            ("adaptive_exit", "bull_mode"),
            ("regression", "slope"),
            ("bollinger", "bandwidth"),
            ("bollinger", "percent_b"),
            ("opening_range", "range_pct"),
        ] {
            assert_eq!(placement(id, output), "oscillator", "{id}.{output}");
        }
    }

    fn flow_plan(indicator_id: &str, output: &str) -> crate::graph_runtime::model::RuntimeGraphPlan {
        let node = crate::graph_runtime::model::RuntimeGraphNode {
            id: "flow".into(),
            kind: "indicator".into(),
            title: "flow".into(),
            data: json!({
                "indicator_id": indicator_id,
                "alias": "flow",
                "output": output,
                "params": {"period": 1}
            })
            .as_object()
            .unwrap()
            .clone(),
        };
        crate::graph_runtime::model::build_plan(
            "bar_close".into(),
            Default::default(),
            Default::default(),
            Default::default(),
            vec![node],
            Vec::new(),
        )
        .unwrap()
    }

    fn daily_date(ts: i64) -> String {
        chrono::DateTime::from_timestamp(ts, 0)
            .unwrap()
            .format("%Y%m%d")
            .to_string()
    }

    #[test]
    fn chart_indicator_lines_with_investor_flow_renders_all_nine_outputs() {
        let candles: Vec<Candle> = (0..10)
            .map(|i| {
                let ts = FIRST + i * crate::test_support::time::DAY;
                let close = 100.0 + i as f64;
                Candle::new(ts, close, close + 1.0, close - 1.0, close, 10.0)
            })
            .collect();
        let rows: Vec<crate::graph_runtime::model::RuntimeInvestorFlowRow> = candles
            .iter()
            .enumerate()
            .map(|(i, candle)| crate::graph_runtime::model::RuntimeInvestorFlowRow {
                date: daily_date(candle.ts),
                foreign_value: 10.0 + i as f64,
                foreign_qty: 100.0 + i as f64,
                inst_value: 5.0 + i as f64,
                inst_qty: 50.0 + i as f64,
                retail_value: 2.0 + i as f64,
                retail_qty: 20.0 + i as f64,
            })
            .collect();
        for side in ["foreign_net_buy", "inst_net_buy", "retail_net_buy"] {
            for output in ["value", "qty", "consecutive_days"] {
                let plan = flow_plan(side, output);
                let lines = crate::graph_runtime::interpreter::chart_indicator_lines_with_investor_flow(
                    &plan,
                    &candles,
                    "1d",
                    Some(crate::indicator_context::EvalMarket::new(false)),
                    None,
                    Some(rows.clone()),
                );
                assert_eq!(lines.len(), 1, "{side}.{output}");
                assert!(
                    lines[0].values.last().is_some_and(|value| value.is_finite()),
                    "{side}.{output}: {:?}",
                    lines[0].values
                );
                assert!(
                    lines[0].values.iter().any(|value| value.is_finite()),
                    "{side}.{output}"
                );
            }
        }
    }

    fn flow_graph_job(indicator_id: &str, output: &str) -> WatchBotPersistedJob {
        let mut job = graph_job("1d");
        job.config.builder_state = Some(json!({"algorithm": {"graph": {
            "entryTrigger": "bar_close",
            "nodes": [
                {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                {"id": "flow", "kind": "indicator", "title": "FLOW", "data": {
                    "indicator_id": indicator_id, "alias": "flow", "output": output,
                    "params": {"period": 1}
                }},
                {"id": "buy", "kind": "action", "data": {"action": "buy"}}
            ],
            "edges": [
                {"source": "trigger", "target": "flow"},
                {"source": "flow", "target": "buy"}
            ]
        }}}));
        job
    }

    fn seed_investor_flow_cache(root: &std::path::Path, dates: &[String]) {
        let dir = root.join("wts-stock-info/kis-investor-daily/U");
        std::fs::create_dir_all(&dir).unwrap();
        let rows: Vec<serde_json::Value> = dates
            .iter()
            .enumerate()
            .map(|(i, date)| {
                json!({
                    "stck_bsop_date": date,
                    "frgn_ntby_tr_pbmn": 10.0 + i as f64,
                    "frgn_ntby_qty": 100.0 + i as f64,
                    "orgn_ntby_tr_pbmn": 5.0 + i as f64,
                    "orgn_ntby_qty": 50.0 + i as f64,
                    "prsn_ntby_tr_pbmn": 2.0 + i as f64,
                    "prsn_ntby_qty": 20.0 + i as f64
                })
            })
            .collect();
        let saved = json!({
            "source": "kis", "tr": "FHPTJ04160001", "code": "005930", "exchange": "U",
            "rows": rows
        });
        std::fs::write(dir.join("005930.json"), serde_json::to_vec(&saved).unwrap()).unwrap();
    }

    #[test]
    fn live_watch_bot_chart_reads_investor_flow_cache_for_all_nine_outputs() {
        let dir = crate::test_temp::TestTempDir::new("series-flow");
        let bars: Vec<(i64, f64)> = (0..10).map(|i| (FIRST + i * crate::test_support::time::DAY, 100.0 + i as f64)).collect();
        seed_daily(dir.path(), &bars);
        let dates: Vec<String> = bars.iter().map(|(ts, _)| daily_date(*ts)).collect();
        seed_investor_flow_cache(dir.path(), &dates);
        let state = state_at(dir.path());
        for side in ["foreign_net_buy", "inst_net_buy", "retail_net_buy"] {
            for output in ["value", "qty", "consecutive_days"] {
                let job = flow_graph_job(side, output);
                let response = build_response(&state, &job, "005930", None, None, now());
                assert!(response.available, "{side}.{output}: {:?}", response.reason);
                let line = response
                    .series
                    .iter()
                    .find(|line| line.indicator_id == side && line.title == "FLOW")
                    .unwrap_or_else(|| panic!("{side}.{output}: {:?}", response.series));
                assert_eq!(line.placement, "oscillator", "{side}.{output}");
                assert!(!line.points.is_empty(), "{side}.{output}");
                assert!(line.points.iter().all(|point| point.value.is_finite()), "{side}.{output}");
            }
        }
        // Leading `A` / lowercase KR codes normalize to the same cache key.
        let job = flow_graph_job("foreign_net_buy", "value");
        let normalized = build_response(&state, &job, " a005930 ", None, None, now());
        assert!(normalized.available, "{:?}", normalized.reason);
        assert_eq!(normalized.series.len(), 1);
    }
}
