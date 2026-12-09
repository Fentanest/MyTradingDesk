//! LS period/minute adapter: turns route inputs into provider requests,
//! assesses the bounded response, and owns the current-bar authority clock.
use super::*;
#[derive(Debug, PartialEq, Eq)]
pub(super) enum MinuteProviderIssue {
    /// 공급자는 봉을 반환했지만 요청 거래일과 겹치는 행이 하나도 없다.
    RangeUnavailable(String),
    /// 일부 요청 봉은 있으나 완료 거래일 또는 가장 이른 요청 경계를 증명하지 못했다.
    Incomplete(String),
}

#[derive(Debug)]
pub(super) struct MinuteProviderAssessment {
    pub(super) candles: Vec<OverseasCandle>,
    pub(super) received_rows: usize,
    pub(super) truncated: bool,
    pub(super) issue: Option<MinuteProviderIssue>,
}

/// 제한된 g3203 leg가 **실제로 요청 범위를 완결했는지** 판정한다.
///
/// fetch의 `truncated=false`는 LS 종료 신호/요청 하한 도달 증거다. 반대로 페이지
/// 상한에서 멈췄다면 요청 거래일마다 한 봉이 있다는 사실만으로는 첫 거래일의 앞부분을
/// 다 받았다고 할 수 없다. 최신→과거 walk가 가장 이른 필요 거래일보다 과거로 넘어간
/// 행을 실제로 반환했을 때만 넓은 `sdate` 때문에 생긴 절단 표식을 지울 수 있다.
/// 완료 거래일 하나가 통째로 없으면 LS 종료 신호가 있어도 무체결인지 provider 공백인지
/// 증명할 수 없으므로 불완전으로 남긴다.
pub(super) fn assess_minute_provider_fetch(
    plan: &MinuteRangePlan,
    mut candles: Vec<OverseasCandle>,
    _completed_history_covered: bool,
    fetch_truncated: bool,
    max_pages: u32,
    days: u32,
) -> MinuteProviderAssessment {
    let received_rows = candles.len();
    if received_rows == 0 {
        return MinuteProviderAssessment {
            candles,
            received_rows,
            truncated: fetch_truncated,
            issue: None,
        };
    }

    candles.retain(|candle| minute_plan_contains(plan, candle));
    if candles.is_empty() {
        return MinuteProviderAssessment { candles, received_rows, truncated: true,
            issue: Some(MinuteProviderIssue::RangeUnavailable("공급사 응답 날짜가 요청 범위와 다릅니다".into())) };
    }
    if fetch_truncated {
        return MinuteProviderAssessment { candles, received_rows, truncated: true,
            issue: Some(MinuteProviderIssue::Incomplete(minute_read_cap_reason(max_pages, days))) };
    }
    MinuteProviderAssessment {
        candles,
        received_rows,
        truncated: false,
        issue: None,
    }
}

pub(super) enum MinuteChartInput {
    Received(Box<OverseasChartFetch>),
    Daytime,
}

/// SPLIT-P3D: bounded LS history and the existing current display objects.
#[allow(clippy::too_many_arguments)]
pub(super) async fn build_chart(
    state: &Arc<EngineState>,
    ls: Option<&crate::ls_rest::LsAuth>,
    symbol: &str,
    exchcd: &'static str,
    period: &'static str,
    ncnt: Option<u32>,
    edate: &str,
    days_arg: Option<u32>,
    include_today: bool,
    budget: std::time::Duration,
    minute_input: Option<MinuteChartInput>,
) -> Result<ChartResult, String> {
    build_chart_at(
        chrono::Utc::now().timestamp(),
        state, ls, symbol, exchcd, period, ncnt, edate, days_arg, include_today, budget,
        minute_input,
    )
    .await
}

/// Clock-injected form of [`build_chart`]. Callers that need a frozen wall
/// clock (byte-fixed tests) pass it explicitly; production keeps using
/// `Utc::now()` through [`build_chart`].
#[allow(clippy::too_many_arguments)]
pub(super) async fn build_chart_at(
    now: i64,
    state: &Arc<EngineState>,
    ls: Option<&crate::ls_rest::LsAuth>,
    symbol: &str,
    exchcd: &'static str,
    period: &'static str,
    ncnt: Option<u32>,
    edate: &str,
    days_arg: Option<u32>,
    include_today: bool,
    budget: std::time::Duration,
    minute_input: Option<MinuteChartInput>,
) -> Result<ChartResult, String> {
    let intraday = crate::intraday_adapter::begin_us(&state.data_root, edate, days_arg, ncnt, now);
    let mut result = match ncnt {
        Some(n) => {
            let days = normalize_minute_days(days_arg, n);
            let range = minute_range_plan(edate, days, include_today, now)?;
            let max_pages = minute_max_pages(n, days);
            let mut prov = Provenance {
                source: "ls_g3203".into(),
                include_today,
                ..Default::default()
            };
            let live = match (minute_input, ls) {
                (Some(MinuteChartInput::Received(joined)), _) => Ok(*joined),
                (input, Some(_)) => {
                    let daytime_minutes = matches!(input, Some(MinuteChartInput::Daytime));
                    // Legacy wire adapters use the same owner, cursor, deadline
                    // and observation-only branch as the desk/history endpoint.
                    let request = crate::history_cache::Request {
                        key: crate::history_cache::Key { market: "us".into(),
                            axis: exchange_label(exchcd).into(), symbol: symbol.into(),
                            timeframe: format!("{n}m"), adjusted: false,
                            session: if daytime_minutes { us_session::DAYTIME } else { "all" }.into() },
                        from: range.from, to: range.to,
                        as_of: chrono::DateTime::from_timestamp(now, 0).ok_or("invalid chart clock")?,
                        min_bars: 1,
                    };
                    if daytime_minutes {
                        Box::pin(crate::history_cache::fetch_daytime_observation(state, &request, budget))
                            .await.map_err(|e| e.to_string())
                    } else {
                        tokio::time::timeout(budget, Box::pin(crate::history_cache::fetch(state, &request))).await
                            .map_err(|_| format!("LS 예산({budget:?}) 초과"))
                            .and_then(|r| r.map_err(|e| e.to_string()))
                            .and_then(|r| r.observation.ok_or_else(|| r.reason.unwrap_or_else(|| "provider_query_failed".into())))
                    }
                }
                (_, None) => Err(
                    "LS central egress is not configured; 분봉 provider leg를 실행할 수 없다"
                        .to_string(),
                ),
            };
            let mut fetch = live?;
            prov.api_observation = Some((n, fetch.clone()));
            if n > 1 {
                prov.native_bucket_observation = Some((n, fetch.clone()));
            }
            let assessment = assess_minute_provider_fetch(
                &range,
                std::mem::take(&mut fetch.candles),
                false,
                fetch.truncated,
                max_pages,
                days,
            );
            let MinuteProviderAssessment {
                candles,
                received_rows,
                truncated,
                issue,
            } = assessment;
            fetch.candles = candles;
            fetch.truncated = truncated;
            // provider가 실제 반환한 행수와 요청 필터 뒤 화면 행수를 분리한다.
            // 과거 `to`를 무시한 120행을 0행/no_row로 지우면 시장 무자료와
            // provider 범위 미확보를 구분할 수 없다.
            prov.live_leg_rows = received_rows;
            match issue {
                Some(MinuteProviderIssue::RangeUnavailable(reason)) => {
                    prov.live_leg_outcome = "error".to_string();
                    prov.provider_error_class = "range_unavailable".to_string();
                    prov.provider_error_message = reason.clone();
                    prov.live_error = Some(reason.clone());
                    prov.truncated_reason = reason;
                }
                Some(MinuteProviderIssue::Incomplete(reason)) => {
                    prov.live_leg_outcome = "bars".to_string();
                    prov.provider_error_class = "range_incomplete".to_string();
                    prov.provider_error_message = reason.clone();
                    prov.truncated_reason = reason;
                }
                None => {
                    prov.live_leg_outcome = if fetch.candles.is_empty() {
                        "no_row"
                    } else {
                        "bars"
                    }
                    .to_string();
                }
            }
            keep_recent_trading_days(&mut fetch.candles, days as usize);
            if fetch.truncated && prov.truncated_reason.is_empty() {
                prov.truncated_reason = minute_read_cap_reason(max_pages, days);
            }
            ChartResult { fetch, prov }
        }
        None => {
            let win = daily_windows(period, edate, days_arg);
            let max_pages = daily_max_pages(period, days_arg);
            let ls = ls.ok_or_else(|| "LS central egress is not configured".to_string())?;
            let request = crate::history_cache::Request {
                key: crate::history_cache::Key { market: "us".into(), axis: exchange_label(exchcd).into(),
                    symbol: symbol.into(), timeframe: period.into(), adjusted: true, session: "regular".into() },
                from: chrono::NaiveDate::parse_from_str(&win.fetch_sdate, "%Y%m%d").map_err(|e| e.to_string())?,
                to: chrono::NaiveDate::parse_from_str(edate, "%Y%m%d").map_err(|e| e.to_string())?,
                as_of: chrono::DateTime::from_timestamp(now, 0).ok_or("invalid chart clock")?, min_bars: 1,
            };
            let mut fetch = crate::history_cache::fetch_with_budget(state, &request, max_pages, budget)
                .await.map_err(|e| e.to_string())?;
            let observed_at: std::collections::BTreeMap<i64, i64> = fetch
                .bars
                .iter()
                .filter_map(|bar| bar.bar_observed_at.map(|at| (bar.candle.ts, at.timestamp_millis())))
                .collect();
            let mut chart_candles = match fetch.period_observation.take() {
                Some(observation) => observation,
                None => history_period_candles(&fetch.bars),
            };
            if let Some(reason) = failure_reason(&fetch, &chart_candles, period) {
                if chart_candles.candles.is_empty() {
                    return Err(reason);
                }
                chart_candles.truncated = true;
                if chart_candles.failure_reason.is_none() {
                    chart_candles.failure_reason = Some(reason);
                }
            }
            // Repair/backfill rows can land in `response.bars` after the provider
            // observation page snapshot. Keep provider labels where present and
            // add the remaining stored rows so the chart never drops recovered bars.
            let observed: std::collections::BTreeSet<i64> =
                chart_candles.candles.iter().map(|bar| bar.ts).collect();
            let missing: Vec<crate::history_cache::Bar> = fetch
                .bars
                .iter()
                .filter(|bar| !observed.contains(&bar.candle.ts))
                .cloned()
                .collect();
            if !missing.is_empty() {
                let recovered = history_period_candles(&missing);
                chart_candles.candles.extend(recovered.candles);
            }
            chart_candles.candles.sort_by_key(|bar| bar.ts);
            chart_candles.candles.dedup_by_key(|bar| bar.ts);
            let mut live_bars = std::mem::take(&mut chart_candles.candles);
            // LS history is fetched even for include_today=false. The existing
            // pure settlement rule still excludes unfinished D/W/M/Y bars.
            live_bars.retain(|bar| {
                bar.local_date.as_str() >= win.fetch_sdate.as_str()
                    && bar.local_date.as_str() <= edate
                    && (include_today
                        || !crate::us_session::is_unsettled_daily_bar(bar.ts, period, now))
                    && (official_daily_live_leg_allowed(period, now)
                        || bar.trading_date != us_session::at(now).trading_date)
            });
            let mut prov = Provenance {
                source: "ls_g3204".into(),
                include_today,
                live_leg_rows: live_bars.len(),
                live_leg_outcome: if live_bars.is_empty() {
                    "no_row"
                } else {
                    "bars"
                }
                .into(),
                truncated_reason: chart_candles.failure_reason.clone()
                    .unwrap_or_else(|| if chart_candles.truncated { "ls_page_cap" } else { "" }.into()),
                bar_observed_at: observed_at,
                ..Default::default()
            };
            let ls = Some(ls);
            // g3101에는 날짜가 없으므로 **정규장 안에서만** 날짜를 부여해 보존한다.
            // g3204가 이미 당일 행을 주더라도 16:00 뒤 no-row 회귀에 대비해 최신
            // 공식 OHLCV를 덮어 쓴다. AFTER에는 LS를 새로 호출하지 않고 같은 날짜로
            // 보존된 값만 읽는다. W/M/Y는 기간 누적 계약이 없어 금지한다.
            let now_session = us_session::at(now);
            let mut captured_seed: Option<LoadedRegularDailySeed> = None;
            // N15-R3-5: a failed capture is kept as an authority outcome.
            let mut seed_capture_failed = false;
            if quote_seed_capture_allowed(period, include_today, &now_session) {
                if let Some(ls) = ls {
                    match tokio::time::timeout(
                        DAILY_SEED_BUDGET,
                        ls.fetch_overseas_quote_detail(exchcd, symbol),
                    )
                    .await
                    {
                        Ok(Ok(payload)) => {
                            if let Some(seed) =
                                quote_seed_from_g3101(&payload, &now_session.trading_date)
                            {
                                preserve_regular_daily_seed(
                                    &state.data_root,
                                    exchcd,
                                    symbol,
                                    &seed,
                                    now,
                                );
                                captured_seed = Some(LoadedRegularDailySeed {
                                    candle: seed,
                                    captured_at: rfc3339_epoch(now),
                                });
                            }
                        }
                        Ok(Err(error)) => {
                            seed_capture_failed = true;
                            tracing::debug!("us chart {symbol}/D: g3101 quote seed 실패({error})")
                        }
                        Err(_) => {
                            seed_capture_failed = true;
                            tracing::debug!(
                                "us chart {symbol}/D: g3101 quote seed 예산({DAILY_SEED_BUDGET:?}) 초과"
                            )
                        }
                    }
                } else {
                    // No LS egress: the seed source could not be asked.
                    seed_capture_failed = true;
                }
            }
            let has_current_daily = live_bars
                .iter()
                .any(|bar| bar.trading_date == now_session.trading_date);
            let overlay_allowed = quote_seed_overlay_allowed(
                period,
                include_today,
                &now_session,
                has_current_daily,
                false,
            );
            let seed = if overlay_allowed {
                captured_seed.or_else(|| {
                    load_regular_daily_seed(
                        &state.data_root,
                        exchcd,
                        symbol,
                        &now_session.trading_date,
                    )
                })
            } else {
                None
            };
            prov.quote_seed_outcome =
                quote_seed_outcome(overlay_allowed, seed.is_some(), seed_capture_failed)
                    .to_string();
            if let Some(seed) = seed {
                prov.quote_seed_ts = Some(seed.candle.ts);
                prov.provider_captured_at = seed.captured_at;
                prov.source = "ls_g3204+quote_seed".to_string();
                live_bars.push(seed.candle);
            }
            chart_candles.candles = merge_daily_by_bucket(live_bars, Vec::new(), period);
            ChartResult { fetch: chart_candles, prov }
        }
    };
    result.prov.live_rows = result.fetch.candles.len();
    finalize_current_bar_authority(&mut result.prov, &result.fetch.candles, symbol, period, ncnt, now);
    result.prov.intraday = Some(intraday.finish());
    Ok(result)
}

/// 실패 시 차트가 쓰는 사유. provider 세부 원문이 있으면 그것을, 없으면
/// 저장 계층의 실패 어휘에 TR/주기를 붙여 기존 `truncated_reason` 계약을 유지한다.
fn failure_reason(
    response: &crate::history_cache::Response,
    observation: &OverseasChartFetch,
    period: &str,
) -> Option<String> {
    if response.verified {
        return None;
    }
    if let Some(detail) = observation.failure_reason.clone() {
        return Some(detail);
    }
    response
        .reason
        .as_deref()
        .filter(|reason| *reason != "insufficient_closed_history")
        .map(|reason| {
            if reason == "history_call_budget_exhausted" {
                reason.to_string()
            } else {
                format!("{reason}: {}/{}", observation.tr, period)
            }
        })
}

/// US 주식 D/W/M/Y 저장 응답을 차트 wire 행으로 되살린다. 저장 세그먼트는
/// provider 라벨/거래대금을 보존하지 않으므로, 웜 히트에서는 ts의 UTC 일자와
/// `volume*close`로만 채운다. `bar_observed_at`은 호출자가 별도로 보존한다.
fn history_period_candles(bars: &[crate::history_cache::Bar]) -> OverseasChartFetch {
    let mut fetch = OverseasChartFetch { tr: "g3204".into(), ..Default::default() };
    fetch.candles = bars
        .iter()
        .filter_map(|bar| {
            let date = chrono::DateTime::from_timestamp(bar.candle.ts, 0)?.date_naive();
            Some(OverseasCandle {
                ts: bar.candle.ts,
                local_date: date.format("%Y%m%d").to_string(),
                local_time: String::new(),
                trading_date: date.format("%Y-%m-%d").to_string(),
                session: None,
                open: bar.candle.open,
                high: bar.candle.high,
                low: bar.candle.low,
                close: bar.candle.close,
                volume: bar.candle.volume,
                amount: bar.candle.volume * bar.candle.close,
            })
        })
        .collect();
    fetch
}

/// LS 가 **"이 종목/구간에 자료가 없다"**고 답한 빈 결과인가(실패로 인한 0행이 아니라).
/// `genuine_empty` 는 `ls_rest` 가 IGW40011/0행 응답에서 세운다.
pub(super) fn is_genuine_empty(data: &ChartResult) -> bool {
    data.fetch.candles.is_empty() && data.fetch.genuine_empty
}

/// 스토어 봉 + 라이브 봉을 **캘린더 버킷 키**로 병합(라이브 우선). 일봉 계열 전용.
///
/// ts 키를 쓰지 않는 이유는 국장 `series_fetch::merge_store_and_live_daily` 와 같다:
/// W/M/Y 는 진행 중 버킷이 날마다 다른 ts 로 오므로 ts 로만 보면 같은 주가 두 봉으로
/// 남는다. 미장 g3204 의 W/M/Y 스탬프 규약은 아직 미검증이라, 버킷 키로 접으면
/// 어느 규약이든(버킷 시작/마지막 거래일) 중복이 생기지 않는다.
pub(super) fn merge_daily_by_bucket(
    store: Vec<OverseasCandle>,
    live: Vec<OverseasCandle>,
    period: &str,
) -> Vec<OverseasCandle> {
    if live.is_empty() {
        return store;
    }
    let timeframe = crate::series_fetch::normalize_signal_timeframe(period);
    let live_buckets: std::collections::HashSet<(i32, u32, u32)> = live
        .iter()
        .filter_map(|c| crate::series_fetch::calendar_bucket_key(c.ts, &timeframe))
        .collect();
    let mut out: Vec<OverseasCandle> = store
        .into_iter()
        .filter(|c| {
            crate::series_fetch::calendar_bucket_key(c.ts, &timeframe)
                .is_none_or(|k| !live_buckets.contains(&k))
        })
        .collect();
    out.extend(live);
    out.sort_by_key(|c| c.ts);
    out.dedup_by_key(|c| c.ts);
    out
}

fn next_us_open_after(now: i64) -> i64 {
    let mut probe = now + 60;
    let end = now + 8 * 86_400;
    while probe <= end {
        if us_session::at(probe).open {
            return probe;
        }
        probe += 60;
    }
    now + 6 * 3600
}

fn next_regular_open_after(now: i64) -> i64 {
    let mut probe = now + 60;
    let end = now + 8 * 86_400;
    while probe <= end {
        let session = us_session::at(probe);
        if session.open && session.code == us_session::REGULAR {
            return probe;
        }
        probe += 60;
    }
    now + 24 * 3600
}

pub(super) fn rfc3339_epoch(ts: i64) -> String {
    chrono::DateTime::from_timestamp(ts, 0)
        .map(|value| value.to_rfc3339())
        .unwrap_or_default()
}

/// D 현재 봉의 권위 단계가 바뀌는 다음 ET 경계(16:00)를 TTL 상한으로 돌려준다.
/// 20:00 `provisional → final` 승격은 공용 계약(`us-daily-settlement-contract.json`)에
/// 따라 제거했다 — 확정은 익일 평일 09:30 ET 재수신이다. 경계가 기본 TTL보다
/// 멀면 다음 정상 재조회가 다시 계산하므로 표식을 세우지 않는다.
pub(super) fn daily_authority_retry(now: i64, ttl: std::time::Duration) -> (i64, bool) {
    let default_retry = now + ttl.as_secs() as i64;
    let local = us_session::local_naive_from_epoch(now);
    let minute = local.time().hour() * 60 + local.time().minute();
    let hour = (minute < 16 * 60).then_some(16);
    let Some(boundary_local) = hour.and_then(|hour| local.date().and_hms_opt(hour, 0, 0)) else {
        return (default_retry, false);
    };
    let boundary = us_session::local_naive_to_epoch(boundary_local);
    if boundary > now && boundary < default_retry {
        (boundary, true)
    } else {
        (default_retry, false)
    }
}

/// 받아온 봉을 **가장 최근 `days` 개 거래일**로 자른다.
///
/// 캘린더 일수로 자르지 않는 이유: 주말·미국 공휴일·조기폐장을 서버가 알 수 없고
/// (LS 에 미장 캘린더 TR 이 없다), 토스 캘린더를 필수 의존으로 걸지 않기로 했다.
/// 응답에 실제로 존재하는 거래일 집합으로 자르면 그 지식이 아예 필요 없다.
///
/// 기준이 `local_date` 가 아니라 `trading_date` 인 이유: 야간 주간거래(ET 20:00~)는
/// 익일 거래일에 속하므로, 캘린더 일자로 자르면 ET 21:00 과 다음날 01:00 이 **같은
/// 세션인데도** 다른 날로 갈라져 오버나이트 곡선이 자정에서 두 조각 난다.
pub(super) fn keep_recent_trading_days(candles: &mut Vec<OverseasCandle>, days: usize) {
    if days == 0 || candles.is_empty() {
        return;
    }
    let key = |c: &OverseasCandle| -> String {
        if c.trading_date.is_empty() {
            c.local_date.clone()
        } else {
            c.trading_date.clone()
        }
    };
    let mut dates: Vec<String> = candles.iter().map(key).collect();
    dates.sort();
    dates.dedup();
    if dates.len() <= days {
        return;
    }
    let floor = dates[dates.len() - days].clone();
    candles.retain(|c| key(c) >= floor);
}

pub(super) fn finalize_current_bar_authority(
    prov: &mut Provenance,
    candles: &[OverseasCandle],
    symbol: &str,
    period: &str,
    ncnt: Option<u32>,
    now: i64,
) {
    let session = us_session::at(now);
    prov.trading_date = session.trading_date.clone();
    prov.expected_source_axis = "official_regular".to_string();
    let expected_ts = ncnt.map(|minutes| expected_minute_bucket(now, minutes));
    let expected_daily_bucket = if ncnt.is_none() {
        chrono::NaiveDate::parse_from_str(&session.trading_date, "%Y-%m-%d")
            .ok()
            .and_then(|date| date.and_hms_opt(0, 0, 0))
            .and_then(|date| {
                crate::series_fetch::calendar_bucket_key(
                    date.and_utc().timestamp(),
                    &crate::series_fetch::normalize_signal_timeframe(period),
                )
            })
    } else {
        None
    };
    let current_view = crate::chart_view::current_authority(candles, |bar| {
        expected_ts
            .map(|expected| bar.ts == expected)
            .unwrap_or_else(|| {
                crate::series_fetch::calendar_bucket_key(
                    bar.ts,
                    &crate::series_fetch::normalize_signal_timeframe(period),
                ) == expected_daily_bucket
            })
    }, |bar| Some(bar.ts) == prov.quote_seed_ts,
        session.open && !(ncnt.is_none() && period == "D"
            && !matches!(session.code, us_session::REGULAR | us_session::AFTER)));
    let current = current_view.row;
    prov.current_bar_state = current_view.state.to_string();
    prov.current_bar_ts = current.map(|bar| bar.ts);
    prov.expected_bucket = expected_ts
        .map(|ts| ts.to_string())
        .unwrap_or_else(|| session.trading_date.clone());
    prov.state_as_of = rfc3339_epoch(now);
    if current_view.state == "missing_retryable" {
        // 「있어야 할 현재 봉이 없다」는 판정 근거 실측 기록(식별 정보 없음). 상태가 처음 보일 때만 한 줄.
        let line = format!(
            "us chart current bar missing: period={period} ncnt={ncnt:?} session={} expected_ts={:?} last_bar_ts={:?} bars={} live_leg={} live_rows={} provider_error_class={}",
            session.code,
            expected_ts,
            candles.last().map(|bar| bar.ts),
            candles.len(),
            prov.live_leg_outcome,
            prov.live_leg_rows,
            prov.provider_error_class,
        );
        let mut logged = MISSING_LOGGED.lock().unwrap_or_else(|e| e.into_inner());
        if logged.len() >= 512 {
            logged.clear();
        }
        if logged.insert(line.clone()) {
            tracing::info!("{line}");
        }
    }
    prov.current_bar_finality = current_bar_finality(period, ncnt, current.is_some(), now);
    prov.provider_finality =
        crate::provider_finality::current_provider_finality(current.is_some(), ncnt.is_some())
            .as_str()
            .to_string();
    if current.is_some() && prov.provider_captured_at.is_empty() {
        prov.provider_captured_at = prov.state_as_of.clone();
    }
    prov.authority_boundary_retry = false;
    prov.storage_settlement_cap = None;
    if current_view.state == "seeded" {
        prov.current_bar_source = "quote_seed".to_string();
        let (retry, boundary) = daily_authority_retry(now, DAILY_TTL);
        prov.retry_at = rfc3339_epoch(retry);
        prov.authority_boundary_retry = boundary;
    } else if current.is_some() {
        prov.current_bar_source = if prov.source.is_empty() {
            format!("ls_{}", if ncnt.is_some() { "g3203" } else { "g3204" })
        } else {
            prov.source.clone()
        };
        let ttl = if ncnt.is_some() {
            MINUTE_TTL
        } else {
            DAILY_TTL
        };
        let (retry, boundary) = if ncnt.is_none() && period == "D" {
            daily_authority_retry(now, ttl)
        } else {
            (now + ttl.as_secs() as i64, false)
        };
        prov.retry_at = rfc3339_epoch(retry);
        prov.authority_boundary_retry = boundary;
    } else if ncnt.is_none()
        && period == "D"
        && !matches!(session.code, us_session::REGULAR | us_session::AFTER)
    {
        prov.retry_at = rfc3339_epoch(next_regular_open_after(now));
    } else if !session.open {
        prov.retry_at = rfc3339_epoch(next_us_open_after(now));
    } else {
        prov.retry_at = rfc3339_epoch(now);
    }
    // S4b: US 주식 D/W/M/Y 응답에 미정산 봉이 섞여 있으면 공용 정산 경계
    // (`us_stock_storage_settled_at`, 다음 평일 09:30 ET)를 캐시 상한으로 절단한다.
    // 지수는 저장 확정 계약 대상이 아니다. `missing_retryable` 의 기존 0-TTL
    // 규칙은 그대로다 — 여기서는 `retry_at` 을 늦추지 않고 더 이른 쪽만 고른다.
    if ncnt.is_none() && !crate::history_cache::is_index_symbol(symbol) {
        let earliest_unsettled = candles
            .iter()
            .filter_map(|bar| {
                crate::history_cache::us_stock_storage_settled_at(period, bar.ts)
                    .map(|settled_at| (bar.ts, settled_at))
            })
            .filter(|(ts, settled_at)| {
                *settled_at > now
                    || !prov
                        .bar_observed_at
                        .get(ts)
                        .is_some_and(|observed| *observed >= settled_at.saturating_mul(1000))
            })
            .map(|(_, settled_at)| settled_at)
            .min();
        if let Some(settled_at) = earliest_unsettled {
            // 이 값은 `retry_at` 과 별개로 캐시 상한에만 쓴다. 장중 정상 응답의
            // `retry_at`(now + DAILY_TTL)은 그대로 두어 stale 폴백(DAILY_STALE)을
            // 10분으로 붕괴시키지 않는다.
            prov.storage_settlement_cap = Some(settled_at);
            let current_retry = chrono::DateTime::parse_from_rfc3339(&prov.retry_at)
                .ok()
                .map(|value| value.timestamp());
            if current_retry.is_none_or(|retry| retry > settled_at) {
                prov.retry_at = rfc3339_epoch(settled_at);
                prov.authority_boundary_retry = true;
            }
        }
    }
}

fn current_bar_finality(period: &str, ncnt: Option<u32>, exists: bool, now: i64) -> String {
    if !exists {
        return String::new();
    }
    if ncnt.is_some() || period != "D" {
        return "forming".to_string();
    }
    // ET 20:00 조기 `final` 승격은 제거했다. 일봉의 확정은 익일 평일 09:30 ET
    // 재수신이며, 같은 날 `final` 을 반환하면 아직 부분치인 거래량을 확정처럼
    // 표시하게 된다(공용 계약 `us_equity_daily_storage_settlement`).
    let local = us_session::local_naive_from_epoch(now);
    let minute = local.time().hour() * 60 + local.time().minute();
    if minute < 16 * 60 {
        "forming"
    } else {
        "provisional"
    }
    .to_string()
}
