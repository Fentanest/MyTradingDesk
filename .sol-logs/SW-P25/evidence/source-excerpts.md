
### apps/open-trading-api/core-engine-rust/src/history_cache/mod.rs:680-757

680:             batch.absences.extend(backfill.absences);
681:             batch.pending_before = backfill.pending_before;
682:         }
683:     }
684:     response.provider_calls = calls;
685:     let pending_before = batch.pending_before;
686:     let mut merged: BTreeMap<i64, Candle> = saved
687:         .map(|s| s.bars.into_iter().map(|c| (c.ts, c)).collect())
688:         .unwrap_or_default();
689:     // Re-evaluate finality for the fetched tail using this exact calendar and
690:     // as_of. Saved history outside this requested range is never returned here.
691:     let mut query_expectation = request.clone();
692:     query_expectation.from = query.from.min(request.from);
693:     query_expectation.to = query.to.max(request.to);
694:     let fetched_expected = match expected(root, &query_expectation) {
695:         Ok(e) => e,
696:         Err(_) => return Ok(response.fail(Health::Unverified, "calendar_unverified")),
697:     };
698:     for e in &fetched_expected {
699:         if e.state == PeriodState::Closed {
700:             if let Some(c) = batch.bars.get(&e.ts) {
701:                 merged.insert(e.ts, *c);
702:             }
703:         } else {
704:             merged.remove(&e.ts);
705:         }
706:     }
707:     let continuity_from = response.continuity_from.expect("validated calendar start");
708:     for c in batch.bars.values() {
709:         let date = provider::bar_date(&request.key, c.ts)?;
710:         if date >= request.from && date < continuity_from {
711:             merged.insert(c.ts, *c);
712:         }
713:     }
714:     for c in merged.values() {
715:         let date = provider::bar_date(&request.key, c.ts)?;
716:         if date >= request.from && date <= request.to && date < continuity_from {
717:             response.bars.push(Bar {
718:                 candle: *c,
719:                 state: PeriodState::Closed,
720:                 settlement_at: c.ts,
721:             });
722:         }
723:     }
724:     // Explicit evidence of no trade/restricted supply replaces an older bar.
725:     for ts in batch.absences.keys() {
726:         merged.remove(ts);
727:     }
728:     let first_supplied = merged.keys().next().copied();
729:     for e in &calendar {
730:         if watch_bot && pending_before.is_none() && first_supplied.is_some_and(|first| e.ts < first)
731:         {
732:             continue; // pre-listing is not a missing bar
733:         }
734:         if e.state == PeriodState::Forming {
735:             if let Some(c) = batch.bars.get(&e.ts) {
736:                 response.bars.push(Bar {
737:                     candle: *c,
738:                     state: e.state,
739:                     settlement_at: e.settled_at,
740:                 });
741:             }
742:             continue;
743:         }
744:         let state = if let Some(h) = batch.absences.get(&e.ts) {
745:             *h
746:         } else if let Some(c) = merged.get(&e.ts) {
747:             response.bars.push(Bar {
748:                 candle: *c,
749:                 state: e.state,
750:                 settlement_at: e.settled_at,
751:             });
752:             Health::Healthy
753:         } else if batch
754:             .bars
755:             .first_key_value()
756:             .is_none_or(|(first, _)| e.ts < *first)
757:         {

### apps/open-trading-api/core-engine-rust/src/watch_bot/history.rs:622-725

622:     request: series::RuntimeSeriesContextRequest<'_>,
623:     deadline: Option<tokio::time::Instant>,
624: ) -> Result<RuntimeSeriesContext, String> {
625:     let series::RuntimeSeriesContextRequest {
626:         plan,
627:         symbol,
628:         base_timeframe,
629:         base_candles,
630:         market_session,
631:         feed_batch,
632:         now,
633:         ..
634:     } = request;
635:     let session = market_session.ok_or("history_cache: missing market session")?;
636:     let base = normalize_signal_timeframe(base_timeframe);
637:     let mut context = RuntimeSeriesContext {
638:         base_timeframe: base.clone(),
639:         series: HashMap::new(),
640:         benchmarks: HashMap::new(),
641:         benchmark_errors: HashMap::new(),
642:     };
643:     graph_input_health(
644:         plan,
645:         &base,
646:         &model::RuntimeSeriesRef::new("self", &base),
647:         base_candles,
648:         base_candles,
649:     )?;
650:     let visibility = model::collect_series_visibility(plan, &base)?;
651:     for series_ref in model::collect_indicator_series_refs(plan, &base) {
652:         if series_ref.target == "self" && series_ref.timeframe == base {
653:             continue;
654:         }
655:         let response = fetch(
656:             state,
657:             symbol,
658:             &series_ref.target,
659:             &series_ref.timeframe,
660:             session,
661:             now,
662:             graph_minimum(plan, &base, &series_ref.target, &series_ref.timeframe)?,
663:             deadline,
664:         )
665:         .await?;
666:         entry_health(&response)?;
667:         let required = response
668:             .last_required_closed_ts
669:             .ok_or("history_cache: required closed bar unavailable")?;
670:         let forming = visibility.get(&series_ref) == Some(&model::SeriesVisibility::Forming);
671:         let mut candles: Vec<_> = response
672:             .bars
673:             .into_iter()
674:             .filter(|b| forming || b.state == PeriodState::Closed)
675:             .map(|b| b.candle)
676:             .collect();
677:         if series_ref.target == "self" && minute_ncnt(&series_ref.timeframe).is_some() {
678:             let feed = feed_batch
679:                 .and_then(|batch| batch.get(symbol))
680:                 .cloned()
681:                 .ok_or("forming_candle_source_error: batch_result_missing")??;
682:             let raw = feed.clone().into_checked_bars()?;
683:             let engine = crate::history_cache::expectation_engine(&state.data_root)
684:                 .map_err(|e| e.to_string())?;
685:             let date = series::freshness::trading_date(session, now, true)?;
686:             let checked = series::validate_auxiliary_feed_minutes(
687:                 &engine,
688:                 symbol,
689:                 session,
690:                 date,
691:                 &raw,
692:                 &series_ref.timeframe,
693:                 now.timestamp(),
694:             )?;
695:             candles = crate::merge_store_and_live_minute(candles, &checked, &series_ref.timeframe);
696:             if !forming {
697:                 candles = series::retain_settled_auxiliary_minutes(
698:                     &engine,
699:                     symbol,
700:                     session,
701:                     date,
702:                     candles,
703:                     &series_ref.timeframe,
704:                     now.timestamp(),
705:                 )?;
706:             }
707:             if series::entry_receipt_store_failure_for_series(
708:                 plan,
709:                 &base,
710:                 &series_ref,
711:                 base_candles,
712:                 &candles,
713:                 &feed,
714:             )
715:             .unwrap_or(false)
716:             {
717:                 return Err(
718:                     "forming_candle_source_error: writer_receipt_store_failure_in_required_slots"
719:                         .into(),
720:                 );
721:             }
722:         }
723:         series::freshness::check(&candles, &Ok(required))?;
724:         graph_input_health(plan, &base, &series_ref, base_candles, &candles)?;
725:         context.series.insert(series_ref, candles);

### apps/open-trading-api/core-engine-rust/src/watch_bot/evaluation.rs:1456-1467

1456: 
1457:                     if let Some(tick) = quote_tick.as_ref() {
1458:                         super::quote_runtime::apply_quote_to_forming_bar(
1459:                             &mut candles,
1460:                             &updated.config.signal_timeframe,
1461:                             tick,
1462:                         )?;
1463:                         if candle_source_error.is_none() {
1464:                             if let Err(error) =
1465:                                 state.candles.put(&candle_cache_key, candles.clone())
1466:                             {
1467:                                 candle_source_error = Some(error.to_string());

### apps/open-trading-api/core-engine-rust/src/watch_bot/evaluation.rs:1744-1765

1744:                                 );
1745:                             let plan = &guarded_plan;
1746:                             let graph_candles = observed_signal_candles.unwrap_or(signal_candles);
1747:                             seed_graph_state_defaults(row, &plan.state_defaults);
1748:                             match super::history::context(
1749:                                 &state,
1750:                                 crate::series_fetch::RuntimeSeriesContextRequest {
1751:                                     plan,
1752:                                     symbol: &stock_code,
1753:                                     base_timeframe: &updated.config.signal_timeframe,
1754:                                     base_candles: graph_candles,
1755:                                     market_session: updated.config.market_session.as_deref(),
1756:                                     feed_batch: Some(&feed_batch),
1757:                                     now: candle_now,
1758:                                 },
1759:                                 Some(history_deadline),
1760:                             )
1761:                             .await
1762:                             {
1763:                                 Ok(series_context) => {
1764:                                     let mut benchmark_errors = series_context
1765:                                         .benchmark_errors

### apps/open-trading-api/core-engine-rust/src/watch_bot/evaluation.rs:1803-1829

1803:                                         let graph_signal = if let Some(record) = runtime_event {
1804:                                             let graph_event =
1805:                                                 super::event_runtime::to_graph_event(&record.event);
1806:                                             evaluate_graph_plan_for_event_with_session_context(
1807:                                                 plan,
1808:                                                 row,
1809:                                                 graph_candles,
1810:                                                 Some(&series_context),
1811:                                                 &fundamentals,
1812:                                                 &graph_event,
1813:                                                 &session_context,
1814:                                             )?
1815:                                         } else {
1816:                                             evaluate_graph_plan_with_session_context(
1817:                                                 plan,
1818:                                                 row,
1819:                                                 graph_candles,
1820:                                                 Some(&series_context),
1821:                                                 &fundamentals,
1822:                                                 &session_context,
1823:                                             )?
1824:                                         };
1825:                                         if !graph_signal.immediate_state_updates.is_empty() {
1826:                                             let (session_events, ordinary): (
1827:                                                 BTreeMap<_, _>,
1828:                                                 BTreeMap<_, _>,
1829:                                             ) = graph_signal

### apps/open-trading-api/core-engine-rust/src/watch_bot/quote_runtime.rs:702-743

702: /// Merge one genuine quote into the graph's forming candle. Poll-based triggers
703: /// exclude this candle; only the exact quote event sees it.
704: pub(super) fn apply_quote_to_forming_bar(
705:     candles: &mut Vec<Candle>,
706:     timeframe: &str,
707:     tick: &QuoteTickEvent,
708: ) -> Result<(), String> {
709:     let calendar_family = crate::candle_time::minute_ncnt(timeframe).is_none();
710:     let tick_ts = if let Some(minutes) = crate::candle_time::minute_ncnt(timeframe) {
711:         let width = i64::from(minutes) * 60;
712:         tick.event_epoch.div_euclid(width) * width
713:     } else {
714:         if !matches!(tick.timezone.as_str(), "Asia/Seoul" | "America/New_York") {
715:             return Err(format!(
716:                 "quote_tick daily candle requires an explicit supported timezone: {}",
717:                 tick.timezone
718:             ));
719:         }
720:         daily_timestamp(&tick.local_date)?
721:     };
722:     let tick_bucket = calendar_family
723:         .then(|| crate::candle_time::calendar_bucket_key(tick_ts, timeframe))
724:         .flatten();
725:     let existing_index = candles.iter().rposition(|candle| {
726:         if calendar_family {
727:             crate::candle_time::calendar_bucket_key(candle.ts, timeframe) == tick_bucket
728:         } else {
729:             candle.ts == tick_ts
730:         }
731:     });
732:     let daily_open = positive_or(tick.open, tick.price);
733:     let daily_high = positive_or(tick.high, tick.price).max(tick.price);
734:     let daily_low = positive_or(tick.low, tick.price).min(tick.price);
735:     let volume = if tick.accumulated_volume.is_finite() && tick.accumulated_volume > 0.0 {
736:         tick.accumulated_volume
737:     } else {
738:         tick.trade_volume
739:     };
740:     if let Some(index) = existing_index {
741:         let candle = &mut candles[index];
742:         candle.high = candle.high.max(if calendar_family {
743:             daily_high

### apps/open-trading-api/core-engine-rust/src/graph_runtime/model.rs:435-483

435: /// 보조 계열의 봉 가시성 — `candle_reference` 가 정하는 사용자 선택이다.
436: #[derive(Debug, Clone, Copy, PartialEq, Eq)]
437: pub enum SeriesVisibility {
438:     /// 완성 봉만(기본, `last_closed`/`closed_offset`/미지정). 형성 중 버킷의
439:     /// 부분값은 보이지 않는다 — 백테스트의 가시성 시프트와 같은 의미.
440:     ClosedOnly,
441:     /// 형성 중 버킷 포함(`forming`). 실시간 전용 의미라 백테스트로는 검증
442:     /// 불가하다(저장된 것은 마감 봉뿐).
443:     Forming,
444: }
445: 
446: /// 계열별 가시성 수집.
447: ///
448: /// `candle_reference` 는 조건별 스위치인데 계열 캐시는 계열당 한 벌이라,
449: /// 같은 계열을 forming 과 완성 봉으로 **섞어 참조하면 표현할 수 없다** —
450: /// 조용히 한쪽을 고르면 나머지 조건이 사용자가 고르지 않은 봉으로 평가되므로
451: /// 에러를 낸다.
452: pub fn collect_series_visibility(
453:     plan: &RuntimeGraphPlan,
454:     base_timeframe: &str,
455: ) -> Result<HashMap<RuntimeSeriesRef, SeriesVisibility>, String> {
456:     let mut out: HashMap<RuntimeSeriesRef, SeriesVisibility> = HashMap::new();
457:     let base = normalize_series_timeframe("context", base_timeframe);
458:     for node in plan.nodes.values() {
459:         if node.kind != "condition" {
460:             continue;
461:         }
462:         let series_ref = node_series_ref(node, base_timeframe);
463:         if series_ref.target == "self" && series_ref.timeframe == base {
464:             continue;
465:         }
466:         let visibility = match read_json_string(node.data.get("candle_reference")).as_deref() {
467:             Some("forming") => SeriesVisibility::Forming,
468:             _ => SeriesVisibility::ClosedOnly,
469:         };
470:         match out.get(&series_ref) {
471:             None => {
472:                 out.insert(series_ref, visibility);
473:             }
474:             Some(existing) if *existing != visibility => {
475:                 return Err(format!(
476:                     "보조 계열 {} {} 을(를) `forming` 과 완성 봉으로 섞어 참조할 수 없습니다 —                      조건들의 `candle_reference` 를 한쪽으로 통일하세요.",
477:                     series_ref.target, series_ref.timeframe
478:                 ));
479:             }
480:             Some(_) => {}
481:         }
482:     }
483:     Ok(out)

### apps/open-trading-api/core-engine-rust/src/graph_runtime/interpreter.rs:207-236

207:     source_candles: &[Candle],
208:     source_values: &[f64],
209:     base_candles: &[Candle],
210:     index_year_visibility: bool,
211: ) -> Vec<f64> {
212:     if source_candles.is_empty() || source_values.is_empty() || base_candles.is_empty() {
213:         return vec![f64::NAN; base_candles.len()];
214:     }
215:     let mut aligned = vec![f64::NAN; base_candles.len()];
216:     let visible_at = |candle: &Candle| {
217:         if index_year_visibility {
218:             crate::history_cache::index_year_visible_at(candle.ts)
219:         } else {
220:             candle.ts
221:         }
222:     };
223:     let mut source_index = 0usize;
224:     for (base_index, candle) in base_candles.iter().enumerate() {
225:         while source_index + 1 < source_candles.len()
226:             && visible_at(&source_candles[source_index + 1]) <= candle.ts
227:         {
228:             source_index += 1;
229:         }
230:         if visible_at(&source_candles[source_index]) <= candle.ts {
231:             aligned[base_index] = source_values.get(source_index).copied().unwrap_or(f64::NAN);
232:         }
233:     }
234:     aligned
235: }
236: 

### apps/open-trading-api/core-engine-rust/src/graph_runtime/interpreter.rs:805-815

805:             let offset = data
806:                 .get("candle_offset_bars")
807:                 .and_then(value_as_f64)
808:                 .filter(|value| value.is_finite() && *value >= 1.0)
809:                 .map(|value| value as usize)
810:                 .unwrap_or(1);
811:             latest.checked_sub(offset)
812:         }
813:         Some("forming") | Some("last_closed") | None => Some(latest),
814:         _ => Some(latest),
815:     }

### apps/open-trading-api/core-engine-rust/src/graph_runtime/interpreter.rs:844-847

844: fn aligned_source_index(source_candles: &[Candle], base_ts: i64) -> Option<usize> {
845:     let index = source_candles.partition_point(|candle| candle.ts <= base_ts);
846:     index.checked_sub(1)
847: }

### apps/open-trading-api/core-engine-rust/src/graph_runtime/interpreter.rs:2084-2119

2084: pub(crate) fn evaluate_graph_plan_with_prepared_cache(
2085:     plan: &RuntimeGraphPlan,
2086:     row: &WatchBotStockRuntime,
2087:     candles: &[Candle],
2088:     series_context: Option<&RuntimeSeriesContext>,
2089:     fundamentals: &BTreeMap<String, f64>,
2090:     indicator_cache: &HashMap<String, Vec<f64>>,
2091: ) -> Result<RuntimeGraphSignal, String> {
2092:     // This wrapper is preview-only. Direct price operands also need the U35
2093:     // completion axis; indicator/benchmark calculations retain original labels
2094:     // in ReplayIndicatorCache so exact timestamp intersections stay intact.
2095:     let replay_context = series_context.map(|context| {
2096:         if !context.series.keys().any(|r| consumed_index_year(&r.target, &r.timeframe)) {
2097:             return Cow::Borrowed(context);
2098:         }
2099:         let mut context = context.clone();
2100:         for (series_ref, rows) in &mut context.series {
2101:             if consumed_index_year(&series_ref.target, &series_ref.timeframe) {
2102:                 for row in rows {
2103:                     row.ts = crate::history_cache::index_year_visible_at(row.ts);
2104:                 }
2105:             }
2106:         }
2107:         Cow::Owned(context)
2108:     });
2109:     let series_context = replay_context.as_deref();
2110:     let active_entrypoints = legacy_bar_cycle_entrypoints(plan);
2111:     evaluate_graph_plan_with_prepared_cache_internal(
2112:         plan,
2113:         row,
2114:         candles,
2115:         series_context,
2116:         fundamentals,
2117:         indicator_cache,
2118:         &active_entrypoints,
2119:         &BTreeMap::new(),

### apps/open-trading-api/core-engine-rust/src/main.rs:853-870

853:                 } else {
854:                     HashMap::new()
855:                 };
856:                 match history::context(
857:                     &state,
858:                     series_fetch::RuntimeSeriesContextRequest {
859:                         plan,
860:                         symbol: code,
861:                         base_timeframe: &signal_timeframe,
862:                         base_candles: &candles,
863:                         market_session: Some(selected_session),
864:                         feed_batch: Some(&feed_batch),
865:                         now,
866:                     },
867:                     None,
868:                 )
869:                 .await
870:                 .and_then(|context| {

### apps/open-trading-api/core-engine-rust/src/main.rs:907-918

907:                                     ),
908:                                     "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
909:                                 }));
910:                         }
911:                         match graph_runtime::replay::replay_execute_preview_with_context(
912:                             plan,
913:                             code,
914:                             &candles,
915:                             Some(&series_context),
916:                         ) {
917:                             Ok(preview) => {
918:                                 logs.push(json!({

### apps/open-trading-api/core-engine-rust/src/candle_expectations/periods.rs:184-193

184:                     return Ok(unavailable("period_not_started".into(), proofs));
185:                 };
186:                 let (last, last_day) = opens.last().expect("nonempty open dates");
187:                 let settlement_at = self.settlement(last_day, *last, session, timeframe)?;
188:                 let state = if future_unsettled || range.as_of.timestamp() < settlement_at {
189:                     PeriodState::Forming
190:                 } else {
191:                     PeriodState::Closed
192:                 };
193:                 // Calendar uncertainty takes precedence over a still-open known

### apps/open-trading-api/core-engine-rust/src/candle_expectations/periods.rs:236-287

236:     fn settlement(
237:         &self,
238:         day: &calendar::Day,
239:         date: NaiveDate,
240:         session: MarketSession,
241:         timeframe: Timeframe,
242:     ) -> Result<i64> {
243:         day.settlement_entries
244:             .iter()
245:             .map(|e| {
246:                 let axis = if e.market == "us" { "us" } else { &e.venue };
247:                 let close = |windows: &[Window]| {
248:                     windows
249:                         .iter()
250:                         .filter(|w| {
251:                             w.emission != "None"
252:                                 && (e.market != "us"
253:                                     || timeframe == Timeframe::D
254:                                     || w.code == "regular")
255:                         })
256:                         .map(|w| {
257:                             if w.emission == "SinglePrintAtBoundary" {
258:                                 w.start
259:                             } else {
260:                                 w.end
261:                             }
262:                         })
263:                         .max()
264:                         .context("no active settlement window")
265:                 };
266:                 let ordinary_close = close(&self.contract.axes[axis])?;
267:                 let effective_close = if crate::wts_official_native::tagged(e) {
268:                     crate::wts_official_native::close(e)?
269:                 } else {
270:                     close(&self.effective_windows(e)?)?
271:                 };
272:                 // Preserve N1/N0's existing daily settlement lag. Shift its close
273:                 // with the date override; never take a closed UN component's time.
274:                 // US official OHLCV is regular-only, but existing finality waits for
275:                 // full-session closure (the after boundary in the one contract).
276:                 let lag = if e.market == "kr" {
277:                     let (h, m) = crate::candle_time::venue_settle_hhmm(&e.venue);
278:                     (i64::from(h) * 3600 + i64::from(m) * 60 - ordinary_close).max(0)
279:                 } else {
280:                     0
281:                 };
282:                 Ok(local_epoch(date, effective_close, session.zone())? + lag)
283:             })
284:             .collect::<Result<Vec<_>>>()?
285:             .into_iter()
286:             .max()
287:             .context("no open settlement component")

### READ ONLY /home/better0101/projects/mytradingdesk-backtest/apps/open-trading-api/core-engine-rust/src/backtest_api.rs:875-890

875:         // `forming` 보조 계열은 백테스트로 검증할 수 없다 — 저장된 것은 마감
876:         // 봉뿐이라 형성 중 부분값을 재현하려면 봉 내부 경로를 지어내야 한다.
877:         // 조용히 완성 봉으로 바꿔 돌리면 실매매와 다른 전략을 검증한 셈이
878:         // 되므로 막고 알린다.
879:         let base_tf_for_vis =
880:             graph_runtime::model::normalize_series_timeframe(&request.interval, "1d");
881:         let visibility = graph_runtime::model::collect_series_visibility(plan, &base_tf_for_vis)?;
882:         if let Some((series_ref, _)) = visibility
883:             .iter()
884:             .find(|(_, vis)| **vis == graph_runtime::model::SeriesVisibility::Forming)
885:         {
886:             return Err(format!(
887:                 "보조 계열 {} {} 이(가) `forming`(형성 중 봉)을 참조합니다 — 저장된 봉은 마감본뿐이라                  백테스트로 검증할 수 없습니다. `last_closed` 로 바꾸거나 실행 경로에서만 사용하세요.",
888:                 series_ref.target, series_ref.timeframe
889:             ));
890:         }

### READ ONLY /home/better0101/projects/mytradingdesk-backtest/apps/open-trading-api/core-engine-rust/src/backtester/series_loader.rs:36-46

36: 
37: /// Existing post-session offset for a domestic daily series read into an
38: /// intraday base. candle_store daily `ts` is UTC-midnight of the date; intraday `ts`
39: /// is a true UTC epoch, so KRX 09:00~15:30 KST lands at date+0h~date+6.5h. Shifting
40: /// the daily bar to date+16h keeps it invisible to that day's intraday bars while
41: /// still landing before the next session's 09:00 (= date+24h) — so a 15분 bar on day
42: /// D aligns to day D-1's 일봉.
43: ///
44: /// LEAN 쪽도 **같은 16시간**을 쓴다(`generator.DAILY_VISIBILITY_SHIFT_EXPR`).
45: /// 두 엔진이 다른 경계를 쓰면 같은 전략이 다른 날 진입한다.
46: const DAILY_VISIBILITY_SHIFT_SECS: i64 = 16 * 3600;

### READ ONLY /home/better0101/projects/mytradingdesk-backtest/apps/open-trading-api/core-engine-rust/src/backtester/series_loader.rs:196-221

196: fn shift_visibility(
197:     mut candles: Vec<Candle>,
198:     series_tf: &str,
199:     base_is_intraday: bool,
200:     is_us: bool,
201:     domestic_self: bool,
202: ) -> Vec<Candle> {
203:     if is_us && matches!(series_tf, "1w" | "1mo" | "1y") {
204:         for candle in &mut candles { candle.ts = crate::index_year::visible_at(candle.ts, series_tf); }
205:         return candles;
206:     }
207:     if !is_us && matches!(series_tf, "1w" | "1mo" | "1y") {
208:         return candles; // proven settlement or existing calendar-end fallback
209:     }
210:     if base_is_intraday && is_daily_or_coarser(series_tf) {
211:         for candle in &mut candles {
212:             if is_us {
213:                 let date = chrono::DateTime::from_timestamp(candle.ts, 0)
214:                     .map(|value| value.format("%Y%m%d").to_string())
215:                     .unwrap_or_default();
216:                 candle.ts = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&date, "160000");
217:             } else {
218:                 candle.ts += DAILY_VISIBILITY_SHIFT_SECS;
219:             }
220:         }
221:     } else if base_is_intraday && !domestic_self {
