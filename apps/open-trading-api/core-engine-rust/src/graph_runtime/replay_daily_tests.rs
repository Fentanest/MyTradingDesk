use super::*;
use crate::graph_runtime::model::{build_plan_from_strategy, RuntimeSeriesRef};
use chrono::{DateTime, NaiveDate, Utc};
use std::collections::{BTreeMap, HashMap};

struct FixtureRoot(std::path::PathBuf);

impl Drop for FixtureRoot {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

fn probe(date: &str, us_offset: &str, after_settlement: bool) {
    let fixture = FixtureRoot(std::env::temp_dir().join(format!(
        "sw-p25-preview-{date}-{after_settlement}-{}", std::process::id()
    )));
    let root = &fixture.0;
    let today: NaiveDate = date.parse().unwrap();
    let yesterday = today.pred_opt().unwrap();
    crate::wts_calendar::write_fixture(root, [yesterday, today].into_iter().flat_map(|date| {
        [("kr", "krx"), ("us", "regular")].into_iter()
            .map(move |(market, venue)| crate::candle_expectations::tests::ordinary(market, venue, date))
    }).collect());
    let now = today.succ_opt().unwrap().and_hms_opt(1, 0, 0).unwrap().and_utc();
    for (target, session, after) in [
        // KR stock: next-calendar-day KST06:00; KR index stays UTC+16h; US ET16:00.
        ("self", "J", "21:00:00Z".to_owned()),
        ("kospi", "J", "16:00:00Z".to_owned()),
        ("spx", "regular", format!("16:00:00{us_offset}")),
    ].map(|(target, session, close)| (target, session, format!("{date}T{close}"))) {
        let settlement: DateTime<Utc> = after.parse().unwrap();
        let as_of = if after_settlement { settlement } else { settlement - chrono::Duration::seconds(1) };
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
            Default::default(),
        ).unwrap();
        assert_eq!(visible.series[&key][1].ts, settlement.timestamp());
        assert_eq!(original.series[&key][1].ts, today.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
        // The production preview entrypoint consumes the original calculation
        // context and the calculation-time visibility copy together.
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
                &plan, "005930", &candles, Some(&original), Some((&candles, &visible)), None,
            ).unwrap();
            println!("SW-P25 {target} {as_of} direct_price={direct_price} orders={}", result.simulated_orders);
            assert_eq!(result.simulated_orders, usize::from(after_settlement), "{target} direct_price={direct_price}");
        }
    }
}

#[test]
fn daily_hidden_before_settlement() { probe("2026-10-02", "-04:00", false); }

#[test]
fn daily_visible_after_settlement() { probe("2026-10-02", "-04:00", true); }


#[test]
fn daily_winter_settlement_boundary() {
    probe("2026-01-15", "-05:00", false);
    probe("2026-01-15", "-05:00", true);
}
