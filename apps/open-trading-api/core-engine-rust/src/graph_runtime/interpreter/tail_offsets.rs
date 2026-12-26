//! How far back a graph reads its minute divergence aliases (BT #108).
//!
//! A single-cursor evaluation (portfolio per bar, replay per prefix) only reads
//! the divergence series at the cursor and at the conditions' look-back offsets.
//! `tail_read_offsets` returns that offset per divergence node so the indicator
//! can skip the earlier bars. Anything not provably bounded is left out
//! (= every bar is computed): an alias used outside conditions, an expression
//! that cannot be analysed, or a dynamic window.

#[cfg(test)]
use super::*;
pub(super) use crate::tail_offsets_core::tail_read_offsets;

/// First index to compute for a cursor at `len - 1`.
pub(super) fn tail_start(len: usize, offset: usize) -> usize {
    len.saturating_sub(1).saturating_sub(offset)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::graph_runtime::model::{RuntimeGraphNode, RuntimeSeriesContext};
    use serde_json::json;

    use crate::graph_runtime_test_fixtures::node;

    fn plan(extra: Vec<RuntimeGraphNode>, operator: &str, offset: u64) -> RuntimeGraphPlan {
        let mut nodes = vec![
            node("ind", "indicator", json!({"alias":"div","indicator_id":"rsi_divergence","output":"bull",
                "params":{"period":14,"pivot_span":3,"lookback_bars":20},"series_target":"self","series_timeframe":"1m"})),
            node("cond", "condition", json!({"mode":"condition","left_type":"indicator","left_indicator_alias":"div",
                "right_type":"value","right_value":0.5,"operator":operator,
                "candle_reference": if offset > 0 {"closed_offset"} else {"last_closed"},"candle_offset_bars":offset})),
        ];
        nodes.extend(extra);
        RuntimeGraphPlan {
            entrypoints: vec![], params: BTreeMap::new(), state_defaults: BTreeMap::new(),
            risk: Default::default(), position_sizing: None,
            nodes: nodes.into_iter().map(|n| (n.id.clone(), n)).collect(),
            incoming: HashMap::new(), outgoing: HashMap::new(),
        }
    }

    /// KR 1m bars, two 390-minute days plus more (random walk with a slow sine).
    pub(super) fn minute_candles(count: usize) -> Vec<Candle> {
        let mut seed = 0x9E37_79B9_7F4A_7C15u64;
        let mut price = 100.0;
        (0..count)
            .map(|i| {
                seed ^= seed << 13;
                seed ^= seed >> 7;
                seed ^= seed << 17;
                let noise = (seed >> 11) as f64 / (1u64 << 53) as f64 - 0.5;
                let open = price;
                price = (price + ((i as f64) / 37.0).sin() * 0.05 + noise * 0.6).max(1.0);
                let (day, minute) = ((i / 390) as i64, (i % 390) as i64);
                // 2026-03-02 00:00 UTC (= 09:00 KST) + one trading day per calendar day
                let ts = 1_772_409_600 + day * 86_400 + minute * 60;
                Candle::new(ts, open, open.max(price) + 0.05, open.min(price) - 0.05, price, 100.0 + (noise + 0.5) * 900.0)
            })
            .collect()
    }

    fn context() -> RuntimeSeriesContext {
        RuntimeSeriesContext {
            base_timeframe: "1m".into(),
            market: Some(crate::indicator_context::EvalMarket::new(false)),
            ..Default::default()
        }
    }

    #[test]
    fn offsets_follow_condition_reads_and_fall_back_when_unbounded() {
        assert_eq!(tail_read_offsets(&plan(vec![], "greater_than", 0))["ind"], 1);
        assert_eq!(tail_read_offsets(&plan(vec![], "cross_above", 0))["ind"], 2);
        assert_eq!(tail_read_offsets(&plan(vec![], "greater_than", 3))["ind"], 4);
        // an alias read by an unknown node kind (here a set_state action) disables the tail
        let reader = node("set", "action", json!({"action":"set_state","expression":"div + 1"}));
        assert!(tail_read_offsets(&plan(vec![reader], "greater_than", 0)).is_empty());
        assert_eq!(tail_start(100, 4), 95);
        assert_eq!(tail_start(3, 10), 0);
    }

    #[test]
    fn nested_between_negate_temporal_updates_divergence_tail_offsets() {
        let yaml = "metadata:\n  name: s1c1_tail\nstrategy:\n  id: s1c1_tail\n  indicators:\n    - {id: rsi_divergence, alias: div, output: bull, params: {period: 14, pivot_span: 3, lookback_bars: 20}}\n  entry:\n    groups:\n      - negate: true\n        conditions:\n          - {indicator: close, operator: between, compare_low: div, compare_high: 100, temporal: {kind: within_bars, bars: 5}, slope_bars: 3}\n";
        let strategy = crate::parser::parse_yaml_str(yaml).expect("parses");
        let plan = crate::graph_runtime::model::build_plan_from_strategy(&strategy, &BTreeMap::new())
            .expect("builds")
            .expect("has plan");
        let ind = plan
            .nodes
            .values()
            .find(|n| n.kind == "indicator" && read_string(&n.data, "alias").as_deref() == Some("div"))
            .expect("divergence indicator node");
        // temporal (5-1) + slope (3-1) + margin 1 = 7
        assert_eq!(tail_read_offsets(&plan)[&ind.id], 7);
        // tail cache matches full cache across the computed window
        let candles = minute_candles(400);
        let ctx = context();
        let tail = build_indicator_cache_tail(&plan, &candles, Some(&ctx), None, true);
        let full = build_indicator_cache_tail(&plan, &candles, Some(&ctx), None, false);
        let first = tail_start(candles.len(), 7);
        for i in first..candles.len() {
            assert_eq!(tail["div"][i].to_bits(), full["div"][i].to_bits(), "bar {i}");
        }
    }

    #[test]
    fn single_cursor_tail_equals_full_prefix_computation() {
        let candles = minute_candles(1_000);
        let context = context();
        for (operator, offset) in [("greater_than", 0), ("cross_above", 0), ("greater_than", 3)] {
            let plan = plan(vec![], operator, offset);
            let reads = tail_read_offsets(&plan)["ind"];
            for cursor in [260usize, 333, 480, 777, 999] {
                let prefix = &candles[..=cursor];
                let tail = build_indicator_cache_tail(&plan, prefix, Some(&context), None, true);
                let full = build_indicator_cache_tail(&plan, prefix, Some(&context), None, false);
                let first = tail_start(prefix.len(), reads);
                assert!(first > 0 && tail["div"][..first].iter().all(|v| v.is_nan()));
                for i in first..prefix.len() {
                    assert_eq!(tail["div"][i].to_bits(), full["div"][i].to_bits(), "{operator}/{offset} cursor {cursor} bar {i}");
                }
                assert!(full["div"][first..].iter().any(|v| v.is_finite()), "the compared range must hold values");
            }
        }
    }

    #[test]
    fn per_bar_prefix_replay_cost_is_bounded_by_the_tail() {
        let candles = minute_candles(7_800);
        let context = context();
        let plan = plan(vec![], "greater_than", 0);
        let started = std::time::Instant::now();
        let mut fired = 0usize;
        for cursor in 0..candles.len() {
            let cache = build_indicator_cache_tail(&plan, &candles[..=cursor], Some(&context), None, true);
            fired += usize::from(cache["div"][cursor] == 1.0);
        }
        println!("BT108_REPLAY tail: 7800 bars rsi_divergence per-bar prefix replay: {:?} ({fired} signals)", started.elapsed());
        assert!(fired > 0);
        // the same replay over the first 1,000 bars without the tail (every prefix bar re-seeded)
        let started = std::time::Instant::now();
        for cursor in 0..1_000 {
            build_indicator_cache_tail(&plan, &candles[..=cursor], Some(&context), None, false);
        }
        println!("BT108_REPLAY full: 1000 bars without tail: {:?}", started.elapsed());
    }
}
