//! W8-a: every live submission requires the actual input's latest settled bar.
//! Required timestamps come from the shared calendar and the send-time clock,
//! never the last row returned by history. No quote can authorize missing bars.
use super::*;
use crate::candle::Candle;
use crate::candle_expectations::{DateRange, PeriodOutcome, PeriodState, SlotOutcome, Timeframe};
use chrono::{DateTime, Utc};

#[derive(Clone, Debug)]
struct Input {
    target: String,
    timeframe: String,
    candles: Vec<Candle>,
    observed_at_millis: Option<i64>,
}

#[derive(Clone, Debug, Default)]
pub(super) struct Inputs {
    series: Vec<Input>,
    failure: Option<String>,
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
                observed_at_millis: None,
            }],
            failure: health.err(),
        }
    }

    pub(super) fn observe_primary(&mut self, received_at_millis: i64) {
        if let Some(primary) = self.series.first_mut() {
            primary.observed_at_millis = Some(received_at_millis);
        }
    }

    pub(super) fn extend_context(
        &mut self,
        context: &crate::graph_runtime::model::RuntimeSeriesContext,
    ) {
        for (reference, candles) in &context.series {
            self.series.push(Input {
                target: reference.target.clone(),
                timeframe: reference.timeframe.clone(),
                candles: candles.clone(),
                observed_at_millis: None,
            });
        }
        for benchmark in context.benchmarks.values() {
            self.series.push(Input {
                target: benchmark.resolved_target.clone(),
                timeframe: benchmark.timeframe.clone(),
                candles: benchmark.candles.clone(),
                observed_at_millis: None,
            });
        }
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
                let (start, end) =
                    crate::history_cache::bar_timing(&key, bar.ts).map_err(|e| e.to_string())?;
                if start > at.timestamp() {
                    return Err("봉 신선도 미확인 · 미래 봉".into());
                }
                if end > at.timestamp() && !key.index() && bar.volume == 0.0 {
                    return Err("봉 신선도 미확인 · 형성 중 봉에 오늘 체결 없음".into());
                }
                if end > at.timestamp() {
                    let received = input.observed_at_millis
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
            let mut date = crate::series_fetch::freshness::trading_date(
                &key.session,
                at,
                key.timeframe.ends_with('m'),
            )?;
            let current_date = date;
            let required = loop {
                if date < first {
                    return Err(CheckError::Expired("필요한 최근 완성봉 없음".into()));
                }
                let (required, previous) = if key.timeframe.ends_with('m') {
                    let required = match engine
                        .expected_slots(&key.session, date, &key.timeframe)
                        .map_err(|e| e.to_string())?
                    {
                        SlotOutcome::Available { slots, .. } => slots
                            .into_iter()
                            .filter(|s| s.settled_at <= at.timestamp())
                            .map(|s| s.ts)
                            .max(),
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
                                crate::history_cache::bar_timing(&key, p.physical_ts)
                                    .is_ok_and(|(_, end)| end <= at.timestamp())
                            })
                            .map(|p| p.physical_ts)
                            .max(),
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
            let bar = input.candles.iter().find(|c| c.ts == required);
            match bar {
                None => {
                    return Err(CheckError::Expired(format!(
                        "봉 신선도 미확인 · {}/{} 필요한 최근 완성봉 {required} 없음 · 주문 전송 안 됨",
                        input.target, input.timeframe
                    )));
                }
                Some(c) if !crate::history_cache::valid_bar(c) => {
                    return Err(format!(
                        "봉 신선도 미확인 · {}/{} 필요한 최근 완성봉 {required} 손상 · 주문 전송 안 됨",
                        input.target, input.timeframe
                    ).into());
                }
                Some(_) => {}
            }
            if deadline {
                valid_until = valid_until.min(next_settlement(&engine, &key, current_date, at)?);
            }
        }
        Ok(valid_until)
    }
}

fn next_settlement(
    engine: &crate::candle_expectations::ExpectationEngine<crate::history_cache::WtsCalendar>,
    key: &crate::history_cache::Key,
    mut date: chrono::NaiveDate,
    at: DateTime<Utc>,
) -> Result<i64, String> {
    loop {
        if key.timeframe.ends_with('m') {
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
                        let (_, end) = crate::history_cache::bar_timing(key, period.physical_ts)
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
) -> Inputs {
    let at = now();
    let result = async {
        let response = super::history::fetch(
            state,
            symbol,
            "self",
            timeframe,
            session,
            at,
            1,
            Some(tokio::time::Instant::now() + super::history::CYCLE_HISTORY_BUDGET),
        )
        .await?;
        super::history::entry_health(&response)?;
        let mut candles: Vec<_> = response
            .bars
            .into_iter()
            .filter(|b| b.state == PeriodState::Closed)
            .map(|b| b.candle)
            .collect();
        if crate::candle_time::minute_ncnt(timeframe).is_some() {
            if let Some(Ok(feed)) = feed {
                let raw = feed.clone().into_checked_bars()?;
                let date = crate::series_fetch::freshness::trading_date(session, at, true)?;
                let feed = crate::series_fetch::validate_auxiliary_feed_minutes(
                    symbol,
                    session,
                    date,
                    &raw,
                    timeframe,
                    at.timestamp(),
                )?;
                candles = crate::merge_store_and_live_minute(candles, &feed, timeframe);
            }
        }
        Ok::<_, String>(candles)
    }
    .await;
    match result {
        Ok(candles) => Inputs::primary(timeframe, &candles, Ok(())),
        Err(reason) => Inputs {
            failure: Some(reason),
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
