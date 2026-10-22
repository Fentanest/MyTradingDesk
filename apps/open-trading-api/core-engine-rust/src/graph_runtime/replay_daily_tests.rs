use super::*;
use crate::graph_runtime::model::{build_plan_from_strategy, RuntimeSeriesRef};
use chrono::{DateTime, NaiveDate, Utc};
use std::collections::{BTreeMap, HashMap};

fn probe(after_settlement: bool) {
    let root = std::env::temp_dir().join(format!("sw-p25-preview-{after_settlement}-{}", std::process::id()));
    let today = NaiveDate::from_ymd_opt(2026, 10, 2).unwrap();
    let yesterday = today.pred_opt().unwrap();
    crate::wts_calendar::write_fixture(&root, [yesterday, today].into_iter().flat_map(|date| {
        [("kr", "krx"), ("us", "regular")].into_iter()
            .map(move |(market, venue)| crate::candle_expectations::tests::ordinary(market, venue, date))
    }).collect());
    let now: DateTime<Utc> = "2026-10-03T01:00:00Z".parse().unwrap();
    for (target, session, before, after) in [
        // KRX D volume includes the after-market, so it settles at 20:10 KST;
        // the KOSPI index is a regular-session value on its own 16:10 clock.
        ("self", "J", "2026-10-02T16:11:00+09:00", "2026-10-02T20:10:00+09:00"),
        ("kospi", "J", "2026-10-02T16:09:59+09:00", "2026-10-02T16:10:00+09:00"),
        // Existing WTS US daily finality waits through after-hours, not 16:00 ET.
        ("spx", "regular", "2026-10-02T16:10:00-04:00", "2026-10-02T20:00:00-04:00"),
    ] {
        let as_of: DateTime<Utc> = if after_settlement {after} else {before}.parse().unwrap();
        let candles = vec![Candle::new(as_of.timestamp(), 50., 50., 50., 50., 1000.)];
        let key = RuntimeSeriesRef::new(target, "1d");
        let original = RuntimeSeriesContext {
            base_timeframe: "15m".into(),
            series: HashMap::from([(key.clone(), [yesterday, today].into_iter().map(|date| {
                let price = if date == today {200.} else {100.};
                Candle::new(date.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp(), price, price, price, price, 1000.)
            }).collect())]),
            ..Default::default()
        };
        let yaml = format!("metadata:\n  name: SW-P25\nstrategy:\n  id: sw_p25\n  indicators:\n    - id: sma\n      alias: average\n      params: {{period: 1}}\n  entry:\n    conditions:\n      - indicator: average\n        operator: greater_than\n        value: 150\n        series_target: {target}\n        series_timeframe: 1d\n        candle_reference: last_closed\n");
        let plan = build_plan_from_strategy(&crate::parser::parse_yaml_str(&yaml).unwrap(), &BTreeMap::new()).unwrap().unwrap();
        let (_, visible) = crate::watch_bot::history::preview_visibility(
            root.to_str().unwrap(), "005930", session, now, &plan, &[], &original,
        ).unwrap();
        assert_eq!(visible.series[&key][1].ts, after.parse::<DateTime<Utc>>().unwrap().timestamp());
        assert_eq!(original.series[&key][1].ts, today.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
        // The production preview entrypoint consumes the original calculation
        // context and the calendar-aligned visibility copy together.
        for direct_price in [false, true] {
            let mut plan = plan.clone();
            if direct_price {
                let condition = plan.nodes.get_mut("legacy_entry_condition_1").unwrap();
                condition.data.insert("left_type".into(), serde_json::json!("price"));
                condition.data.insert("left_price_field".into(), serde_json::json!("close"));
                condition.data.insert("left_series_target".into(), serde_json::json!(target));
                condition.data.insert("left_series_timeframe".into(), serde_json::json!("1d"));
            }
            let result = replay_execute_preview_with_visibility(
                &plan, "005930", &candles, Some(&original), Some((&candles, &visible)),
            ).unwrap();
            println!("SW-P25 {target} {as_of} direct_price={direct_price} orders={}", result.simulated_orders);
            assert_eq!(result.simulated_orders, usize::from(after_settlement), "{target} direct_price={direct_price}");
        }
    }
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn daily_hidden_before_settlement() { probe(false); }

#[test]
fn daily_visible_after_settlement() { probe(true); }
