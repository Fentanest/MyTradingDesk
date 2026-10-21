apps/open-trading-api/core-engine-rust/src/watch_bot/history.rs
104: 
105: /// Preview-only alignment copy. Keep the live context and indicator input dates
106: /// intact; expose auxiliary daily values on the same calendar settlement axis
107: /// that history_cache uses. Missing calendar authority fails the preview closed.
108: pub(crate) fn preview_daily_visibility(
109:     root: &str,
110:     symbol: &str,
111:     session: &str,
112:     now: chrono::DateTime<Utc>,
113:     context: &RuntimeSeriesContext,
114: ) -> Result<RuntimeSeriesContext, String> {
115:     use crate::candle_expectations::{DateRange, PeriodOutcome};
116:     let mut visible = context.clone();
117:     if minute_ncnt(&context.base_timeframe).is_none()
118:         || !context.series.keys().any(|r| r.timeframe == "1d")
119:     {
120:         return Ok(visible);
121:     }
122:     let engine = crate::history_cache::expectation_engine(root).map_err(|e| e.to_string())?;
123:     let shift = |target: &str, rows: &mut Vec<Candle>| -> Result<(), String> {
124:         if rows.is_empty() { return Ok(()); }
125:         let key = coordinate(root, symbol, target, "1d", session)?;
126:         let venue = match key.axis.as_str() {
127:             "J" => "krx", "NX" => "nxt", "UN" => "unified", _ => "regular",
128:         };
129:         let date = |ts| chrono::DateTime::from_timestamp(ts, 0)
130:             .map(|d| d.date_naive()).ok_or("preview daily date invalid");
131:         let outcome = engine.expected_periods(&key.session, venue, "D", DateRange {
132:             start: date(rows[0].ts)?, end: date(rows.last().unwrap().ts)?, as_of: now,
133:         }).map_err(|e| e.to_string())?;
134:         let PeriodOutcome::Available { periods, .. } = outcome else {
135:             return Err("preview daily settlement calendar unavailable".into());
136:         };
137:         let settlements: std::collections::BTreeMap<_, _> = periods.into_iter()
138:             .map(|p| (p.physical_ts, p.settlement_at)).collect();
139:         for row in rows {
140:             row.ts = *settlements.get(&row.ts)
141:                 .ok_or("preview daily settlement missing")?;
142:         }
143:         Ok(())
144:     };
145:     for (series_ref, rows) in &mut visible.series {
146:         if series_ref.timeframe == "1d" { shift(&series_ref.target, rows)?; }
147:     }
148:     for benchmark in visible.benchmarks.values_mut() {
149:         if benchmark.timeframe == "1d" {
150:             shift(&benchmark.resolved_target, &mut benchmark.candles)?;
151:         }
152:     }
153:     Ok(visible)
154: }
155: 
156: // F4: only capped minute inputs need convergence guards. Source: indicators.rs
716:         .await?;
717:         entry_health(&response)?;
718:         let required = response
719:             .last_required_closed_ts
720:             .ok_or("history_cache: required closed bar unavailable")?;
721:         let forming = visibility.get(&series_ref) == Some(&model::SeriesVisibility::Forming);
722:         let mut candles: Vec<_> = response
723:             .bars
724:             .into_iter()
725:             .filter(|b| forming || b.state == PeriodState::Closed)
726:             .map(|b| b.candle)
727:             .collect();
728:         if series_ref.target == "self" && minute_ncnt(&series_ref.timeframe).is_some() {
729:             let feed = feed_batch
730:                 .and_then(|batch| batch.get(symbol))

apps/open-trading-api/core-engine-rust/src/graph_runtime/interpreter.rs
422:             &Operand::Indicator {
423:                 name: indicator_id,
424:                 params: Vec::new(),
425:             },
426:             source_candles,
427:         )
428:     };
429:     // Calculate on original date labels (including exact benchmark intersections),
430:     // then align the resulting values at calendar settlement for intraday preview.
431:     let visible_source = daily_visibility
432:         .and_then(|context| context.series.get(&series_ref));
433:     let source_candles = visible_source.map(Vec::as_slice).unwrap_or(source_candles);
434:     let year_visibility = year_source || year_benchmark;
435:     let series = if std::ptr::eq(source_candles, candles) && !year_visibility {
436:         source_series
437:     } else {
438:         align_series_to_base(source_candles, &source_series, candles, year_visibility)
439:     };
440:     Some((alias, series))
441: }
442: 
443: fn build_indicator_cache(
697: }
698: 
699: impl ReplayIndicatorCache {
700:     pub(crate) fn align_daily_visibility(
701:         &mut self,
702:         plan: &RuntimeGraphPlan,
703:         candles: &[Candle],
704:         original: &RuntimeSeriesContext,
705:         visible: &RuntimeSeriesContext,
706:     ) {
707:         if crate::candle_time::minute_ncnt(&original.base_timeframe).is_none() { return; }
708:         // Match the ordinary cache's duplicate-alias winner before replacement.
709:         let mut winners = HashMap::new();
710:         for node in plan.nodes.values().filter(|n| n.kind == "indicator") {
711:             if let Some(alias) = read_string(&node.data, "alias") {
712:                 winners.insert(alias, node);
713:             }
714:         }
715:         for node in winners.into_values() {
716:             let source = node_series_ref(node, &original.base_timeframe);
717:             if source.timeframe == "1d" && original.series.contains_key(&source) {
718:                 if let Some((alias, values)) = indicator_node_series_for_mode(
719:                     node, &plan.params, candles, Some(original), false, None, Some(visible),
720:                 ) {
721:                     self.cache.insert(alias, values);
722:                     self.prefix_dependent.retain(|id| id != &node.id);
723:                 }
724:             }
725:         }
726:     }
727: 
728:     /// Refresh the prefix-dependent aliases for the prefix ending at the current
729:     /// bar and return the cache to evaluate against. Precomputed aliases are
730:     /// shared untouched across bars (O(1) per bar); prefix-dependent aliases run

apps/open-trading-api/core-engine-rust/src/graph_runtime/replay.rs
69: #[cfg(test)]
70: pub fn replay_execute_preview_with_context(
71:     plan: &RuntimeGraphPlan,
72:     symbol: &str,
73:     candles: &[Candle],
74:     series_context: Option<&RuntimeSeriesContext>,
75: ) -> Result<ExecutePreviewOutcome, String> {
76:     replay_execute_preview_with_daily_visibility(plan, symbol, candles, series_context, series_context)
77: }
78: 
79: pub(crate) fn replay_execute_preview_with_daily_visibility(
80:     plan: &RuntimeGraphPlan,
81:     symbol: &str,
82:     candles: &[Candle],
83:     series_context: Option<&RuntimeSeriesContext>,
84:     daily_visibility: Option<&RuntimeSeriesContext>,
85: ) -> Result<ExecutePreviewOutcome, String> {
86:     let mut row = WatchBotStockRuntime {
87:         code: symbol.to_string(),
88:         name: symbol.to_string(),
89:         strategy_qty: Some(0),
90:         ..WatchBotStockRuntime::default()
91:     };
92:     seed_graph_state_defaults(&mut row, &plan.state_defaults);
93: 
94:     let mut last_signal = RuntimeGraphSignal {
95:         action: Action::Hold,
96:         size: GraphOrderSize::Full,
97:         position_adjustment: false,
98:         reason: "graph runtime: no signal".to_string(),
99:         immediate_state_updates: Default::default(),
100:         post_fill_state_updates: Default::default(),
101:     };
102:     let mut simulated_orders = 0_usize;
103:     // O(N) replay: every prefix-stable indicator series is computed once over the
104:     // full candle range up front; only prefix-dependent aliases (divergence
105:     // family) are recomputed per bar. See `build_replay_indicator_cache` for the
106:     // per-indicator identity proof (bar i still only observes data <= i).
107:     let mut indicator_cache = build_replay_indicator_cache(plan, candles, series_context);
108: 
109:     if let (Some(original), Some(visible)) = (series_context, daily_visibility) {
110:         indicator_cache.align_daily_visibility(plan, candles, original, visible);
111:     }
112: 
113:     for index in 0..candles.len() {
114:         let candle = candles[index];
115:         let close = candle.close.max(0.0);
116:         let history = &candles[..=index];
117:         if row.strategy_qty.unwrap_or_default() > 0 {
118:             row.strategy_peak_price = Some(
119:                 row.strategy_peak_price
120:                     .map(|value| value.max(close))
121:                     .unwrap_or(close),
122:             );
123:             row.strategy_trough_price = Some(
124:                 row.strategy_trough_price
125:                     .map(|value| value.min(close))
126:                     .unwrap_or(close),
127:             );
128:             sync_builtin_state_from_price(&mut row, Some(close));
129:         } else {
130:             sync_builtin_state_from_price(&mut row, None);
131:         }
132: 
133:         let signal = evaluate_graph_plan_with_prepared_cache(
134:             plan,
135:             &row,
136:             history,
137:             daily_visibility,
138:             &std::collections::BTreeMap::new(),
139:             indicator_cache.for_prefix(plan, history, series_context),
140:         )?;
141:         if !signal.immediate_state_updates.is_empty() {
142:             apply_graph_state_updates(&mut row, &signal.immediate_state_updates);

apps/open-trading-api/core-engine-rust/src/main.rs
908:                                     "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
909:                                 }));
910:                         }
911:                         match history::preview_daily_visibility(
912:                             &state.data_root, code, selected_session, now, &series_context,
913:                         ).and_then(|visible| graph_runtime::replay::replay_execute_preview_with_daily_visibility(
914:                             plan, code, &candles, Some(&series_context), Some(&visible),
915:                         )) {
916:                             Ok(preview) => {
917:                                 logs.push(json!({
918:                                 "type": "info",

apps/open-trading-api/core-engine-rust/src/graph_runtime/replay_daily_tests.rs
1: use super::*;
2: use crate::graph_runtime::model::{build_plan_from_strategy, RuntimeSeriesRef};
3: use chrono::{DateTime, NaiveDate, Utc};
4: use std::collections::{BTreeMap, HashMap};
5: 
6: fn probe(after_settlement: bool) {
7:     let root = std::env::temp_dir().join(format!("sw-p25-preview-{after_settlement}-{}", std::process::id()));
8:     let today = NaiveDate::from_ymd_opt(2026, 10, 2).unwrap();
9:     let yesterday = today.pred_opt().unwrap();
10:     crate::wts_calendar::write_fixture(&root, [yesterday, today].into_iter().flat_map(|date| {
11:         [("kr", "krx"), ("us", "regular")].into_iter()
12:             .map(move |(market, venue)| crate::candle_expectations::tests::ordinary(market, venue, date))
13:     }).collect());
14:     let now: DateTime<Utc> = "2026-10-03T01:00:00Z".parse().unwrap();
15:     for (target, session, before, after) in [
16:         ("self", "J", "2026-10-02T15:00:00+09:00", "2026-10-02T16:10:00+09:00"),
17:         ("kospi", "J", "2026-10-02T16:09:59+09:00", "2026-10-02T16:10:00+09:00"),
18:         // Existing WTS US daily finality waits through after-hours, not 16:00 ET.
19:         ("spx", "regular", "2026-10-02T16:10:00-04:00", "2026-10-02T20:00:00-04:00"),
20:     ] {
21:         let as_of: DateTime<Utc> = if after_settlement {after} else {before}.parse().unwrap();
22:         let candles = vec![Candle::new(as_of.timestamp(), 50., 50., 50., 50., 1000.)];
23:         let key = RuntimeSeriesRef::new(target, "1d");
24:         let original = RuntimeSeriesContext {
25:             base_timeframe: "15m".into(),
26:             series: HashMap::from([(key.clone(), [yesterday, today].into_iter().map(|date| {
27:                 let price = if date == today {200.} else {100.};
28:                 Candle::new(date.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp(), price, price, price, price, 1000.)
29:             }).collect())]),
30:             ..Default::default()
31:         };
32:         let visible = crate::watch_bot::history::preview_daily_visibility(
33:             root.to_str().unwrap(), "005930", session, now, &original,
34:         ).unwrap();
35:         assert_eq!(visible.series[&key][1].ts, after.parse::<DateTime<Utc>>().unwrap().timestamp());
36:         assert_eq!(original.series[&key][1].ts, today.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
37:         let yaml = format!("metadata:\n  name: SW-P25\nstrategy:\n  id: sw_p25\n  indicators:\n    - id: sma\n      alias: average\n      params: {{period: 1}}\n  entry:\n    conditions:\n      - indicator: average\n        operator: greater_than\n        value: 150\n        series_target: {target}\n        series_timeframe: 1d\n        candle_reference: last_closed\n");
38:         let plan = build_plan_from_strategy(&crate::parser::parse_yaml_str(&yaml).unwrap(), &BTreeMap::new()).unwrap().unwrap();
39:         // The production preview entrypoint consumes the original calculation
40:         // context and the calendar-aligned visibility copy together.
41:         for direct_price in [false, true] {
42:             let mut plan = plan.clone();
43:             if direct_price {
44:                 let condition = plan.nodes.get_mut("legacy_entry_condition_1").unwrap();
45:                 condition.data.insert("left_type".into(), serde_json::json!("price"));
46:                 condition.data.insert("left_price_field".into(), serde_json::json!("close"));
47:                 condition.data.insert("left_series_target".into(), serde_json::json!(target));
48:                 condition.data.insert("left_series_timeframe".into(), serde_json::json!("1d"));
49:             }
50:             let result = replay_execute_preview_with_daily_visibility(
51:                 &plan, "005930", &candles, Some(&original), Some(&visible),
52:             ).unwrap();
53:             println!("SW-P25 {target} {as_of} direct_price={direct_price} orders={}", result.simulated_orders);
54:             assert_eq!(result.simulated_orders, usize::from(after_settlement), "{target} direct_price={direct_price}");
55:         }
56:     }
57:     std::fs::remove_dir_all(root).unwrap();
58: }
59: 
60: #[test]
61: fn daily_hidden_before_settlement() { probe(false); }
62: 
63: #[test]
64: fn daily_visible_after_settlement() { probe(true); }