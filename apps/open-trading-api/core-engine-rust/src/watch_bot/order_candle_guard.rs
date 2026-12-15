//! W8-a: every live submission requires the actual input's latest settled bar.
//! Required timestamps come from the shared calendar and the send-time clock,
//! never the last row returned by history. No quote can authorize missing bars.
use super::*;
use crate::candle::Candle;
use crate::candle_expectations::{DateRange, PeriodOutcome, SlotOutcome, Timeframe};
use chrono::{DateTime, Utc};
use std::collections::BTreeMap;

pub(super) type RowClocks = BTreeMap<i64, i64>;

#[derive(Clone, Debug)]
struct Input {
    target: String,
    timeframe: String,
    candles: Vec<Candle>,
    observed_at_millis: RowClocks,
}

#[derive(Clone, Debug, Default)]
pub(crate) struct Inputs {
    series: Vec<Input>,
    failure: Option<String>,
    minute_readiness: Option<super::history::MinuteReadiness>,
    us_daily_signal_timing: crate::history_cache::UsDailySignalTiming,
}

pub(super) fn now() -> DateTime<Utc> {
    #[cfg(test)]
    if let Ok(now) = super::history::TEST_CANDLE_NOW.try_with(|now| *now) {
        return now;
    }
    Utc::now()
}

enum CheckError {
    Expired(String),
    Unavailable(String),
}

impl From<String> for CheckError {
    fn from(message: String) -> Self {
        Self::Unavailable(message)
    }
}

impl From<&str> for CheckError {
    fn from(message: &str) -> Self {
        message.to_string().into()
    }
}

impl CheckError {
    fn message(self) -> String {
        match self {
            Self::Expired(message) | Self::Unavailable(message) => message,
        }
    }
}

impl Inputs {
    pub(super) fn primary(timeframe: &str, candles: &[Candle], health: Result<(), String>) -> Self {
        Self {
            series: vec![Input {
                target: "self".into(),
                timeframe: timeframe.into(),
                candles: candles.to_vec(),
                observed_at_millis: RowClocks::new(),
            }],
            failure: health.err(),
            minute_readiness: None,
            us_daily_signal_timing: Default::default(),
        }
    }

    pub(super) fn with_us_daily_signal_timing(
        mut self,
        timing: crate::history_cache::UsDailySignalTiming,
    ) -> Self {
        self.us_daily_signal_timing = timing;
        self
    }

    pub(super) fn set_primary_clocks(&mut self, clocks: RowClocks) {
        if let Some(primary) = self.series.first_mut() {
            primary.observed_at_millis = clocks;
        }
    }

    pub(super) fn mark_unavailable(&mut self, reason: String) {
        self.failure.get_or_insert(reason);
    }

    pub(super) fn set_minute_readiness(&mut self, readiness: Option<super::history::MinuteReadiness>) {
        self.minute_readiness = readiness;
    }

    pub(super) fn minute_readiness(&self) -> Option<super::history::MinuteReadiness> {
        self.minute_readiness
    }

    pub(super) fn add_series(&mut self, target: &str, timeframe: &str, candles: &[Candle], clocks: RowClocks) {
        self.series.push(Input {
            target: target.into(), timeframe: timeframe.into(), candles: candles.to_vec(),
            observed_at_millis: clocks,
        });
    }

    pub(super) fn check(
        &self,
        root: &str,
        symbol: &str,
        session: &str,
        at: DateTime<Utc>,
    ) -> Result<(), String> {
        self.inspect(root, symbol, session, at, false)
            .map(|_| ())
            .map_err(CheckError::message)
    }

    pub(super) fn valid_until(
        &self, root: &str, symbol: &str, session: &str, at: DateTime<Utc>,
    ) -> Result<i64, String> {
        self.inspect(root, symbol, session, at, true).map_err(CheckError::message)
    }

    fn inspect(
        &self, root: &str, symbol: &str, session: &str, at: DateTime<Utc>, deadline: bool,
    ) -> Result<i64, CheckError> {
        if let Some(reason) = &self.failure {
            return Err(format!("봉 신선도 미확인 · {reason} · 주문 전송 안 됨").into());
        }
        if self.series.is_empty() {
            return Err("봉 신선도 미확인 · 판정 입력 없음 · 주문 전송 안 됨".into());
        }
        let engine = crate::history_cache::expectation_engine(root)
            .map_err(|e| format!("봉 신선도 미확인 · {e}"))?;
        let mut valid_until = i64::MAX;
        for input in &self.series {
            let key =
                super::history::coordinate(root, symbol, &input.target, &input.timeframe, session)?;
            // Forming inputs require their actual source receipt clock. Missing
            // clocks remain Unknown (W8-b supplies per-bar source clocks), never
            // the cycle start / current HTTP lookup time as invented evidence.
            for bar in &input.candles {
                let (start, end) = crate::history_cache::bar_timing_for_us_daily_signal(
                    &key,
                    bar.ts,
                    self.us_daily_signal_timing,
                )
                .map_err(|e| e.to_string())?;
                if start > at.timestamp() {
                    return Err("봉 신선도 미확인 · 미래 봉".into());
                }
                if end > at.timestamp() && !key.index() && bar.volume == 0.0 {
                    return Err("봉 신선도 미확인 · 형성 중 봉에 오늘 체결 없음".into());
                }
                if end > at.timestamp() {
                    let received = input.observed_at_millis.get(&bar.ts).copied()
                        .filter(|received| *received > 0 && *received <= at.timestamp_millis())
                        .ok_or("봉 신선도 미확인 · 형성 중 봉의 원천 수신 시각 없음")?;
                    let expires = received + super::gateway::WATCH_BOT_PRICE_MAX_AGE_MILLIS;
                    if !super::gateway::gateway_price_is_fresh_at(received, at.timestamp_millis()) {
                        return Err(CheckError::Expired("형성 중 봉의 원천 수신 시각 만료".into()));
                    }
                    valid_until = valid_until.min(expires.div_euclid(1000));
                }
            }
            // The oldest supplied date only bounds the search. It never grants
            // freshness: inspect current expected periods first and walk back.
            let first = input
                .candles
                .iter()
                .filter_map(|c| DateTime::from_timestamp(c.ts, 0))
                .map(|ts| {
                    if key.timeframe.ends_with('m') {
                        ts.with_timezone(&if key.market == "us" {
                            chrono_tz::America::New_York
                        } else {
                            chrono_tz::Asia::Seoul
                        })
                        .date_naive()
                    } else {
                        ts.date_naive()
                    }
                })
                .min()
                .ok_or("봉 신선도 미확인 · 봉 없음")?;
            // US chronological minute input. The non-daytime line (`"all"`) never authorizes a
            // decision in the ET 20:00~04:00 daytime window or while closed. The D528 line
            // (`"all_with_daytime"`) includes daytime bars, so only `closed` (Friday 20:00 ET
            // to Sunday 19:59 ET) is blocked here; a stale or missing daytime bar still fails
            // the freshness walk below (Expired) exactly like any other session.
            let code = crate::us_session::at(at.timestamp()).code;
            if key.all_sessions() && matches!(code, crate::us_session::DAYTIME | crate::us_session::CLOSED) {
                return Err(CheckError::Expired("주간거래 시간 · 시간순 분봉 입력 없음".into()));
            }
            if key.all_sessions_with_daytime() && code == crate::us_session::CLOSED {
                return Err(CheckError::Expired("미국장 휴장 시간 · 신규 판단 없음".into()));
            }
            let mut date = if key.chronological_us_minutes() {
                chrono::NaiveDate::parse_from_str(&crate::us_session::at(at.timestamp()).trading_date, "%Y-%m-%d")
                    .map_err(|e| e.to_string())?
            } else {
                crate::series_fetch::freshness::trading_date(&key.session, at, key.timeframe.ends_with('m'))?
            };
            let current_date = date;
            let required = loop {
                if date < first {
                    return Err(CheckError::Expired("필요한 최근 완성봉 없음".into()));
                }
                let (required, previous) = if key.chronological_us_minutes() {
                    (chronological_required(&engine, &key, date, at)?, date.pred_opt())
                } else if key.timeframe.ends_with('m') {
                    let required = match engine
                        .expected_slots(&key.session, date, &key.timeframe)
                        .map_err(|e| e.to_string())?
                    {
                        SlotOutcome::Available { slots, .. } => slots
                            .into_iter()
                            .filter(|s| s.settled_at <= at.timestamp())
                            .map(|s| (s.ts, s.ts_end))
                            .max_by_key(|slot| slot.0),
                        SlotOutcome::KnownClosed { .. } => None,
                        SlotOutcome::Unavailable { reason, .. } => {
                            return Err(format!("봉 신선도 미확인 · {reason}").into())
                        }
                    };
                    (required, date.pred_opt())
                } else {
                    let (start, end) = Timeframe::parse(&key.timeframe)
                        .and_then(|tf| tf.bounds(date))
                        .map_err(|e| e.to_string())?;
                    let range = DateRange {
                        start,
                        end,
                        as_of: at,
                    };
                    let outcome = if key.market == "kr" && key.index() {
                        engine.expected_kr_index_periods(&key.timeframe, range)
                    } else {
                        let venue = if key.market == "us" {
                            "regular"
                        } else {
                            crate::series_fetch::freshness::session_venue(&key.session)?
                        };
                        engine.expected_periods(&key.session, venue, &key.timeframe, range)
                    }
                    .map_err(|e| e.to_string())?;
                    let required = match outcome {
                        PeriodOutcome::Available { periods, .. } => periods
                            .into_iter()
                            .filter(|p| {
                                crate::history_cache::bar_timing_for_us_daily_signal(
                                    &key,
                                    p.physical_ts,
                                    self.us_daily_signal_timing,
                                )
                                .is_ok_and(|(_, end)| end <= at.timestamp())
                            })
                            .map(|p| (p.physical_ts, p.physical_ts))
                            .max_by_key(|slot| slot.0),
                        PeriodOutcome::KnownClosed { .. } => None,
                        PeriodOutcome::Unavailable { reason, .. } => {
                            return Err(format!("봉 신선도 미확인 · {reason}").into())
                        }
                    };
                    (required, start.pred_opt())
                };
                if let Some(required) = required {
                    break required;
                }
                date = previous.ok_or("봉 신선도 미확인 · 날짜 범위 오류")?;
            };
            let (required, slot_end) = required;
            let coverage = (input.target == "self" && key.timeframe.ends_with('m')).then(||
                self.minute_readiness.and_then(|proof| proof.no_trade)).flatten();
            let bar = input.candles.iter().find(|c| c.ts == required);
            match bar {
                None => {
                    if crate::series_fetch::freshness::check_window(&input.candles, required, slot_end, coverage).is_err() {
                        return Err(CheckError::Expired(format!(
                            "봉 신선도 미확인 · {}/{} 필요한 최근 완성봉 {required} 없음 · 주문 전송 안 됨",
                            input.target, input.timeframe
                        )));
                    }
                }
                Some(c) if !crate::history_cache::valid_bar(c) => {
                    return Err(format!(
                        "봉 신선도 미확인 · {}/{} 필요한 최근 완성봉 {required} 손상 · 주문 전송 안 됨",
                        input.target, input.timeframe
                    ).into());
                }
                Some(c) => {
                    let us_after_settlement =
                        self.us_daily_signal_timing
                            == crate::history_cache::UsDailySignalTiming::AfterSettlement
                            && key.market == "us"
                            && !key.index()
                            && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y");
                    if us_after_settlement {
                        let settled_at = crate::history_cache::bar_timing_for_us_daily_signal(
                            &key,
                            c.ts,
                            self.us_daily_signal_timing,
                        )
                        .map_err(|e| e.to_string())?
                        .1;
                        let observed = input.observed_at_millis.get(&c.ts).copied();
                        if !observed.is_some_and(|observed| {
                            observed >= settled_at.saturating_mul(1000)
                                && observed <= at.timestamp_millis()
                        }) {
                            return Err(
                                "봉 신선도 미확인 · 미국 일봉 야간 정산 전 부분 거래량 봉 · 주문 전송 안 됨"
                                    .into(),
                            );
                        }
                    }
                }
            }
            if deadline {
                valid_until = valid_until.min(next_settlement(&engine, &key, current_date, at, self.us_daily_signal_timing)?);
            }
        }
        Ok(valid_until)
    }
}

/// Latest settled slot of the US chronological line on `date`: the union of the three
/// non-daytime sessions, plus the daytime session for the D528 line (`"all_with_daytime"`).
/// Any unavailable session is unverified (fail-closed); a date on which every session is
/// known closed has no slot and the caller walks back.
fn chronological_slots(
    engine: &crate::candle_expectations::ExpectationEngine<crate::history_cache::WtsCalendar>,
    key: &crate::history_cache::Key,
    date: chrono::NaiveDate,
) -> Result<Vec<(i64, i64, i64)>, String> {
    let minutes = crate::candle_time::minute_ncnt(&key.timeframe).ok_or("minute interval")?;
    let mut rows = Vec::new();
    let sessions: &[&str] = if key.all_sessions_with_daytime() {
        &[crate::us_session::DAYTIME, crate::us_session::PREMARKET, crate::us_session::REGULAR, crate::us_session::AFTER]
    } else {
        &[crate::us_session::PREMARKET, crate::us_session::REGULAR, crate::us_session::AFTER]
    };
    for &session in sessions {
        match engine.expected_slots(session, date, &key.timeframe).map_err(|e| e.to_string())? {
            SlotOutcome::Available { slots, .. } => rows.extend(
                slots.into_iter()
                    .filter(|s| key.admits_chronological_minute_bar(s.ts, minutes))
                    .map(|s| (s.ts, s.ts_end, s.settled_at)),
            ),
            SlotOutcome::KnownClosed { .. } => {}
            SlotOutcome::Unavailable { reason, .. } => return Err(format!("봉 신선도 미확인 · {reason}")),
        }
    }
    Ok(rows)
}

fn chronological_required(
    engine: &crate::candle_expectations::ExpectationEngine<crate::history_cache::WtsCalendar>,
    key: &crate::history_cache::Key,
    date: chrono::NaiveDate,
    at: DateTime<Utc>,
) -> Result<Option<(i64, i64)>, String> {
    Ok(chronological_slots(engine, key, date)?
        .into_iter()
        .filter(|(_, _, settled)| *settled <= at.timestamp())
        .map(|(ts, end, _)| (ts, end))
        .max_by_key(|slot| slot.0))
}

fn next_settlement(
    engine: &crate::candle_expectations::ExpectationEngine<crate::history_cache::WtsCalendar>,
    key: &crate::history_cache::Key,
    mut date: chrono::NaiveDate,
    at: DateTime<Utc>,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Result<i64, String> {
    loop {
        if key.chronological_us_minutes() {
            if let Some(next) = chronological_slots(engine, key, date)?
                .into_iter().map(|(_, _, settled)| settled).filter(|settled| *settled > at.timestamp()).min()
            {
                return Ok(next);
            }
        } else if key.timeframe.ends_with('m') {
            match engine.expected_slots(&key.session, date, &key.timeframe).map_err(|e| e.to_string())? {
                SlotOutcome::Available { slots, .. } => {
                    if let Some(next) = slots.iter().map(|slot| slot.settled_at)
                        .filter(|settled| *settled > at.timestamp()).min()
                    {
                        return Ok(next);
                    }
                }
                SlotOutcome::KnownClosed { .. } => {}
                SlotOutcome::Unavailable { reason, .. } => return Err(reason),
            }
        } else {
            let (start, end) = Timeframe::parse(&key.timeframe).and_then(|tf| tf.bounds(date))
                .map_err(|e| e.to_string())?;
            // Read the entire period's known calendar, including dates after
            // the decision instant. The projection uses no future candles.
            let as_of = end.and_hms_opt(12, 0, 0).ok_or("기간 경계 오류")?.and_utc();
            let range = DateRange { start, end, as_of };
            let outcome = if key.market == "kr" && key.index() {
                engine.expected_kr_index_periods(&key.timeframe, range)
            } else {
                let venue = if key.market == "us" { "regular" } else {
                    crate::series_fetch::freshness::session_venue(&key.session)?
                };
                engine.expected_periods(&key.session, venue, &key.timeframe, range)
            }.map_err(|e| e.to_string())?;
            match outcome {
                PeriodOutcome::Available { periods, .. } => {
                    for period in periods {
                        let (_, end) = crate::history_cache::bar_timing_for_us_daily_signal(
                            key,
                            period.physical_ts,
                            timing,
                        )
                        .map_err(|e| e.to_string())?;
                        if end > at.timestamp() {
                            return Ok(end);
                        }
                    }
                }
                PeriodOutcome::KnownClosed { .. } => {}
                PeriodOutcome::Unavailable { reason, .. } => return Err(reason),
            }
            date = end;
        }
        date = date.succ_opt().ok_or("봉 신선도 미확인 · 날짜 범위 오류")?;
    }
}

// Quote-only exits did not read any candle at all. Read through the existing
// shared history/feed path before cancel/approval/intent; do not invent bars.
pub(super) async fn protection_inputs(
    state: &EngineState,
    symbol: &str,
    timeframe: &str,
    session: &str,
    feed: Option<&Result<crate::series_fetch::CheckedCandleBatchSeries, String>>,
    readiness: Result<Option<super::history::MinuteReadiness>, String>,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Inputs {
    let at = now();
    let readiness = match readiness {
        Ok(proof) => proof,
        Err(reason) => {
            return Inputs {
                failure: Some(reason),
                us_daily_signal_timing: timing,
                ..Inputs::default()
            }
        }
    };
    let result = async {
        let response = super::history::fetch_for_minute_input(
            state,
            symbol,
            "self",
            timeframe,
            session,
            at,
            super::history::MinuteInput { minimum_bars: 1,
                deadline: Some(tokio::time::Instant::now() + super::history::CYCLE_HISTORY_BUDGET), readiness },
        )
        .await?;
        super::history::entry_health(&response)?;
        let (mut candles, mut clocks) = super::history::observed_history_rows(response.bars, false);
        if crate::candle_time::minute_ncnt(timeframe).is_some() {
            if let Some(Ok(feed)) = feed {
                let raw = feed.clone().into_checked_bars()?;
                let date = crate::series_fetch::freshness::trading_date(session, at, true)?;
                let minutes = crate::series_fetch::validate_auxiliary_feed_minutes(
                    symbol,
                    session,
                    date,
                    &raw,
                    timeframe,
                    at.timestamp(),
                )?;
                candles = super::history::merge_observed_minutes(candles, &mut clocks, &minutes,
                    timeframe, feed, session, at.timestamp())?;
            }
        }
        Ok::<_, String>((candles, clocks))
    }
    .await;
    match result {
        Ok((candles, clocks)) => {
            let mut inputs = Inputs::primary(timeframe, &candles, Ok(()))
                .with_us_daily_signal_timing(timing);
            inputs.set_primary_clocks(clocks);
            inputs.set_minute_readiness(readiness);
            inputs
        }
        Err(reason) => Inputs {
            failure: Some(reason),
            us_daily_signal_timing: timing,
            ..Inputs::default()
        },
    }
}

pub(super) fn expired_denial() -> String {
    serde_json::json!({
        "sent": false, "blocked": true, "code": "order_input_expired",
        "message": "판정 입력 유효시간 만료",
    }).to_string()
}

/// Recheck after intent persistence / prior broker responses. Constructing a
/// future does not execute it: a denied future is dropped without polling.
/// This is ordinary/initial-stop submission only; restoration of a confirmed
/// cancelled stop is a separate policy path and must not use this entry point.
pub(super) async fn send<T>(
    root: &str,
    symbol: &str,
    session: &str,
    inputs: &Inputs,
    send: impl std::future::Future<Output = Result<T, String>>,
) -> Result<T, String> {
    inputs
        .inspect(root, symbol, session, now(), false)
        .map_err(|error| {
            let code = match error {
                CheckError::Expired(_) => "order_input_expired",
                CheckError::Unavailable(_) => "order_input_unavailable",
            };
            serde_json::json!({
                "sent": false, "blocked": true, "code": code, "message": error.message(),
            })
            .to_string()
        })?;
    send.await
}

#[cfg(test)]
pub(super) use tests::{run_stop_evaluation_fixture, StopEvaluation};

#[cfg(test)]
#[path = "order_candle_guard_tests.rs"]
mod tests;

#[cfg(test)]
#[path = "equity_pct_cycle_tests.rs"]
mod equity_pct_cycle_tests;

#[cfg(test)]
#[path = "r5a_cycle_tests.rs"]
mod r5a_cycle_tests;

#[cfg(test)]
mod wb_base_tests {
    use super::*;

    #[test]
    fn wb_base_est_native_slots_authorize_only_the_right_closed_label() {
        let root = std::env::temp_dir().join(format!("wb-base-est-{}", std::process::id()));
        let date = chrono::NaiveDate::from_ymd_opt(2026, 1, 15).unwrap();
        crate::wts_calendar::write_fixture(&root, vec![
            crate::candle_expectations::tests::ordinary("us", "regular", date),
            crate::candle_expectations::tests::ordinary("us", "regular", date.succ_opt().unwrap()),
        ]);
        let data = root.to_str().unwrap();
        let master = crate::us_master::catalog_path(data);
        std::fs::create_dir_all(master.parent().unwrap()).unwrap();
        std::fs::write(
            master,
            serde_json::to_vec(&serde_json::json!({
                "synced_at":"2026-12-01T00:00:00Z", "sources":[],
                "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
                "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
                    "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
                    "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
                    "exchcd":"82","eligible":true}]
            })).unwrap(),
        ).unwrap();
        let engine = crate::history_cache::expectation_engine(data).unwrap();
        let time = |hour| crate::us_session::local_naive_to_epoch(date.and_hms_opt(hour, 0, 0).unwrap());
        for (timeframe, minutes, session, hours) in [
            ("120m", 120, "regular", &[8, 10, 12, 14][..]),
            ("240m", 240, "premarket", &[4, 8][..]),
            ("240m", 240, "regular", &[8, 12][..]),
            ("240m", 240, "after", &[16][..]),
        ] {
            let SlotOutcome::Available { slots, .. } = engine.expected_slots(session, date, timeframe).unwrap() else {
                panic!("missing {session} slots");
            };
            let expected = hours.iter().map(|&hour| {
                let start = time(hour);
                assert_eq!(crate::ls_overseas_chart::expected_minute_bucket(start, minutes), start);
                let end = time(hour + minutes / 60);
                assert_eq!(crate::ls_overseas_chart::next_et_minute_bucket(start, minutes), end);
                (start, end)
            }).collect::<Vec<_>>();
            assert_eq!(slots.iter().map(|s| (s.ts, s.ts_end)).collect::<Vec<_>>(), expected);
            assert!(slots.iter().all(|s| s.ts >= time(4) && s.ts_end <= time(20)));
            let (ts, end) = *expected.last().unwrap();
            let direct = Candle::new(ts, 150., 151., 149., 150., 500.);
            let at = DateTime::from_timestamp(end, 0).unwrap();
            let input = |target: &str, row| {
                let mut inputs = Inputs::default();
                inputs.add_series(target, timeframe, &[row], RowClocks::new());
                inputs
            };
            // At 20:00 ET (`after` 240m close), the non-daytime `"all"` line blocks in daytime
            // while `"daytime"` (`all_with_daytime`) authorizes the closed `[16:00, 20:00)` bar.
            let check_session = if session == "after" { "daytime" } else { session };
            input("self", direct).check(data, "AAPL", check_session, at).unwrap();
            assert!(input("self", Candle { ts: ts - 3600, ..direct }).check(data, "AAPL", check_session, at).is_err());
            if session == "regular" {
                input("spx", direct).check(data, "AAPL", session, at).unwrap();
                assert!(input("spx", Candle { ts: ts - 3600, ..direct }).check(data, "AAPL", session, at).is_err());
            } else {
                assert!(input("spx", direct).check(data, "AAPL", session, at).is_err());
            }
        }
        std::fs::remove_dir_all(root).unwrap();
    }
}
