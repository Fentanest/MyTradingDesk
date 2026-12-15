//! ET minute-grid clock shared by the chart routes, `history_cache` and the
//! expectation engine. Definitions live here so no consumer has to depend on
//! the `ls_overseas_chart` route module; `ls_overseas_chart` keeps
//! `pub(crate) use` re-exports for its existing callers.

use crate::us_session;
use chrono::Timelike;

/// 현재 칸의 시작 시각. 공급자(g3203) 분봉은 **ET 현지 자정을 기준으로 한 N분 격자**로 온다
/// (프런트 live/us.ts 도 120·240분을 ET 원문 격자로 받는다). epoch 기준으로 내림하면
/// 1~60분(60의 약수)은 ET 오프셋이 정시 단위라 같지만, 120·240분은 겨울(EST)에 한 시간
/// 어긋나 실제 현재 봉을 영영 못 찾는다(05:00 ET 120분 → 기대 05:00, 실제 04:00).
pub(crate) fn expected_minute_bucket(now: i64, minutes: u32) -> i64 {
    let step = i64::from(minutes.max(1));
    let local = us_session::local_naive_from_epoch(now);
    let minute_of_day = i64::from(local.time().hour() * 60 + local.time().minute());
    let start_minute = minute_of_day.div_euclid(step) * step;
    if matches!(minutes, 120 | 240) {
        // A native bucket can start on the other side of the DST transition.
        let midnight = local.date().and_hms_opt(0, 0, 0).unwrap();
        return us_session::local_naive_to_epoch(midnight + chrono::Duration::minutes(start_minute));
    }
    let into_bucket = (minute_of_day - start_minute) * 60 + i64::from(local.time().second());
    // 현지 시각을 다시 epoch 로 되돌리지 않고 실제 경과 시간만큼 빼 — 가을 전환의 두 번째 01:xx(EST)
    // 처럼 현지 시각이 모호한 구간에서도 값이 어긋나지 않는다.
    now - into_bucket
}

pub(crate) fn next_et_minute_bucket(ts: i64, minutes: u32) -> i64 {
    if minutes == 1 {
        // Preserve the next elapsed minute even in the repeated fall-back hour.
        return ts + 60;
    }
    let base = expected_minute_bucket(ts, minutes);
    let local = us_session::local_naive_from_epoch(base);
    let slot = (local.hour() * 60 + local.minute()) / minutes;
    let span = chrono::Duration::minutes(i64::from(minutes));
    let midnight = local.date().and_hms_opt(0, 0, 0).unwrap();
    let next_local = midnight + span * (slot + 1) as i32;
    let next = us_session::local_naive_to_epoch(next_local);
    // The spring gap maps nominal 02:00 to 01:00 EST. If that is the
    // blocked bucket itself, advance to the next wall-clock slot.
    if next <= ts {
        us_session::local_naive_to_epoch(next_local + span)
    } else {
        next
    }
}

pub(crate) fn chronological_minute_end(start: i64, minutes: u32) -> i64 {
    if 60 % minutes == 0 {
        start + i64::from(minutes) * 60
    } else {
        next_et_minute_bucket(start, minutes)
    }
}

pub(crate) fn is_us_chronological_minute_bar(start: i64, minutes: u32) -> bool {
    let end = chronological_minute_end(start, minutes);
    let first = us_session::at(start);
    let last = us_session::at(end - 1);
    let chronological = |code| matches!(code, us_session::PREMARKET | us_session::REGULAR | us_session::AFTER);
    chronological(first.code) && chronological(last.code) && first.trading_date == last.trading_date
}

/// US 지수 분봉(`t3518`)이 정규장(`[regular_open, regular_close) ET`) 구간과 겹치는지 판정한다.
/// (D545·D546, BT·WTS 공통 계약: `start < regular_close && end > regular_open`, 같은 ET 평일)
/// - `start`는 `interval_start` 규약(`wire_end - minutes * 60`)이며 `end = start + minutes * 60`이다.
/// - 끝 시각 `09:30` 이하(프리마켓)와 마감 이후 순수 장외 버킷(`1m 16:01`, `5m 16:05`,
///   `60m 17:00`, `240m 20:00`, 조기 폐장일 `1m..60m > 13:00`·`120m 16:00` 등)을 제외한다.
/// - 반대로 `60/120/240m` 개장 첫 봉과 조기 폐장일 `120m 14:00`(`[12:00, 14:00)`)·
///   `240m 16:00`(`[12:00, 16:00)`)처럼 실제 정규장 시간을 포함하는 봉은 보존한다.
pub(crate) fn is_us_regular_index_minute_bar_in_window(
    start: i64,
    minutes: u32,
    regular_open_secs: i64,
    regular_close_secs: i64,
) -> bool {
    use chrono::Datelike;
    if minutes == 0 || regular_open_secs >= regular_close_secs {
        return false;
    }
    let Some(end) = start.checked_add(i64::from(minutes) * 60) else {
        return false;
    };
    let start_local = us_session::local_naive_from_epoch(start);
    let end_minus_1 = us_session::local_naive_from_epoch(end - 1);
    if start_local.date() != end_minus_1.date()
        || matches!(start_local.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun)
    {
        return false;
    }
    let start_secs = i64::from(start_local.num_seconds_from_midnight());
    let end_secs = i64::from(end_minus_1.num_seconds_from_midnight()) + 1;
    start_secs < regular_close_secs && end_secs > regular_open_secs
}

#[cfg(test)]
pub(crate) fn is_us_regular_index_minute_bar(start: i64, minutes: u32) -> bool {
    is_us_regular_index_minute_bar_in_window(start, minutes, 9 * 3600 + 30 * 60, 16 * 3600)
}

pub(crate) fn is_us_regular_index_minute_bar_with_lookup(
    lookup: &mut crate::wts_calendar::IndexRegularWindowLookup,
    start: i64,
    minutes: u32,
) -> bool {
    let yyyymmdd = us_session::local_naive_from_epoch(start)
        .date()
        .format("%Y%m%d")
        .to_string();
    let (open, close) = lookup
        .window("us", &yyyymmdd)
        .unwrap_or((9 * 3600 + 30 * 60, 16 * 3600));
    is_us_regular_index_minute_bar_in_window(start, minutes, open, close)
}

#[cfg(test)]
pub(crate) fn is_us_regular_index_minute_bar_with_calendar(
    root: Option<&str>,
    start: i64,
    minutes: u32,
) -> bool {
    let mut lookup = crate::wts_calendar::IndexRegularWindowLookup::load(root);
    is_us_regular_index_minute_bar_with_lookup(&mut lookup, start, minutes)
}

/// 국장 지수 분봉(`kis:FHKUP03500200`) 정규장 판정 (D545·D546, BT·WTS 공통 계약).
/// 원문 라벨은 KST 시작 시각(`interval_start`)이며 `15:30:00` 종가 동시호가 봉을 포함한다.
/// KST 평일 `regular_open <= start <= regular_close` (기본 `09:00:00..=15:30:00`).
pub(crate) fn is_kr_regular_index_minute_bar_in_window(
    start: i64,
    regular_open_secs: i64,
    regular_close_secs: i64,
) -> bool {
    use chrono::Datelike;
    if regular_open_secs > regular_close_secs {
        return false;
    }
    let Some(utc) = chrono::DateTime::from_timestamp(start, 0) else {
        return false;
    };
    let local = utc.with_timezone(&chrono_tz::Asia::Seoul);
    if matches!(local.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun) {
        return false;
    }
    let start_secs = i64::from(local.num_seconds_from_midnight());
    start_secs >= regular_open_secs && start_secs <= regular_close_secs
}

pub(crate) fn is_kr_regular_index_minute_bar_with_lookup(
    lookup: &mut crate::wts_calendar::IndexRegularWindowLookup,
    start: i64,
) -> bool {
    let Some(utc) = chrono::DateTime::from_timestamp(start, 0) else {
        return false;
    };
    let local = utc.with_timezone(&chrono_tz::Asia::Seoul);
    let yyyymmdd = local.date_naive().format("%Y%m%d").to_string();
    let (open, close) = lookup
        .window("kr", &yyyymmdd)
        .unwrap_or((9 * 3600, 15 * 3600 + 30 * 60));
    is_kr_regular_index_minute_bar_in_window(start, open, close)
}

#[cfg(test)]
pub(crate) fn is_kr_regular_index_minute_bar_with_calendar(root: Option<&str>, start: i64) -> bool {
    let mut lookup = crate::wts_calendar::IndexRegularWindowLookup::load(root);
    is_kr_regular_index_minute_bar_with_lookup(&mut lookup, start)
}

/// D528 (#125 piece 3): the chronological line of a strategy that selected `daytime`. Same shape
/// as [`is_us_chronological_minute_bar`] with the weekly-daytime session admitted; `closed`
/// (Friday 20:00 ET to Sunday 19:59 ET) and bars that straddle a trading-date boundary stay out.
pub(crate) fn is_us_chronological_minute_bar_with_daytime(start: i64, minutes: u32) -> bool {
    let end = chronological_minute_end(start, minutes);
    let first = us_session::at(start);
    let last = us_session::at(end - 1);
    let chronological = |code| {
        matches!(
            code,
            us_session::DAYTIME | us_session::PREMARKET | us_session::REGULAR | us_session::AFTER
        )
    };
    chronological(first.code) && chronological(last.code) && first.trading_date == last.trading_date
}

#[cfg(test)]
mod tests {
    use super::*;

    /// 기대 현재 칸 = 공급자 ET 자정 기준 N분 격자. 세션(프리·정규·애프터·주간거래) × EST/EDT ×
    /// 120·240분, 그리고 1~60분이 epoch 내림과 같음(불변)을 표로 고정한다.
    #[test]
    fn expected_minute_bucket_follows_the_provider_et_grid() {
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().timestamp();
        // (현재 시각 UTC, 분, 기대 칸 ET "YYYYMMDD","HHMMSS")
        let table: [(&str, u32, &str, &str); 20] = [
            // 겨울(EST): 프리 05:00, 정규 10:30, 애프터 17:00, 주간거래 21:00
            ("2026-11-12T10:00:00Z", 120, "20261112", "040000"),
            ("2026-11-12T10:00:00Z", 240, "20261112", "040000"),
            ("2026-11-12T15:30:00Z", 120, "20261112", "100000"),
            ("2026-11-12T15:30:00Z", 240, "20261112", "080000"),
            ("2026-11-12T22:00:00Z", 120, "20261112", "160000"),
            ("2026-11-12T22:00:00Z", 240, "20261112", "160000"),
            ("2026-11-13T02:00:00Z", 120, "20261112", "200000"),
            ("2026-11-13T02:00:00Z", 240, "20261112", "200000"),
            // 여름(EDT)
            ("2026-08-07T09:00:00Z", 120, "20260807", "040000"),
            ("2026-08-07T09:00:00Z", 240, "20260807", "040000"),
            ("2026-08-07T14:30:00Z", 120, "20260807", "100000"),
            ("2026-08-07T14:30:00Z", 240, "20260807", "080000"),
            ("2026-08-07T21:00:00Z", 120, "20260807", "160000"),
            ("2026-08-07T21:00:00Z", 240, "20260807", "160000"),
            ("2026-08-08T01:00:00Z", 120, "20260807", "200000"),
            ("2026-08-08T01:00:00Z", 240, "20260807", "200000"),
            // 정규장 09:30 시작 직후도 ET 자정 격자(09:30 이 아니다)
            ("2026-11-12T14:31:00Z", 120, "20261112", "080000"),
            ("2026-11-12T14:31:00Z", 240, "20261112", "080000"),
            ("2026-08-07T13:31:00Z", 120, "20260807", "080000"),
            ("2026-08-07T13:31:00Z", 240, "20260807", "080000"),
        ];
        for (now, minutes, date, time) in table {
            assert_eq!(
                expected_minute_bucket(at(now), minutes),
                us_session::local_yyyymmdd_hhmmss_to_epoch(date, time),
                "{now} {minutes}m",
            );
        }
        // 1~60분은 이전 epoch 내림과 같다(불변).
        for minutes in [1u32, 3, 5, 10, 15, 30, 60] {
            for now in [at("2026-11-12T10:07:31Z"), at("2026-08-07T13:44:12Z"), at("2026-11-13T02:29:59Z")] {
                let step = i64::from(minutes) * 60;
                assert_eq!(expected_minute_bucket(now, minutes), now.div_euclid(step) * step, "{minutes}m");
            }
        }
    }

    /// 가을 전환일의 두 번째 01:30(EST, 06:30Z)에서도 기대 칸은 실제 경과 시간 기준으로 맞다.
    #[test]
    fn expected_minute_bucket_is_exact_in_the_repeated_fall_back_hour() {
        let at = chrono::DateTime::parse_from_rfc3339("2026-11-01T06:30:00Z").unwrap().timestamp();
        assert_eq!(expected_minute_bucket(at, 1), at);
        assert_eq!(expected_minute_bucket(at, 60), at - 1800);
        assert_eq!(expected_minute_bucket(at + 59, 1), at);
        assert_eq!(next_et_minute_bucket(at, 1), at + 60);
    }

    #[test]
    fn native_et_bucket_successor_across_midnight_and_dst() {
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().timestamp();
        for (minutes, local_slot, expected_start, expected_next) in [
            (120, "2026-11-13T03:05:00Z", "2026-11-13T03:00:00Z", "2026-11-13T05:00:00Z"),
            (240, "2026-11-13T03:05:00Z", "2026-11-13T01:00:00Z", "2026-11-13T05:00:00Z"),
            // Nominal spring 02:00 uses the shared gap normalization.
            (120, "2026-03-08T05:00:00Z", "2026-03-08T05:00:00Z", "2026-03-08T06:00:00Z"),
            (120, "2026-03-08T07:10:00Z", "2026-03-08T06:00:00Z", "2026-03-08T08:00:00Z"),
            (240, "2026-03-08T07:10:00Z", "2026-03-08T05:00:00Z", "2026-03-08T08:00:00Z"),
            (120, "2026-11-01T06:30:00Z", "2026-11-01T04:00:00Z", "2026-11-01T07:00:00Z"),
            (240, "2026-11-01T06:30:00Z", "2026-11-01T04:00:00Z", "2026-11-01T09:00:00Z"),
        ] {
            assert_eq!(expected_minute_bucket(at(local_slot), minutes), at(expected_start));
            assert_eq!(next_et_minute_bucket(at(expected_start), minutes), at(expected_next));
        }
    }

    const PARITY_CONTRACT: &str = include_str!("../../contracts/us-minute-chronological-parity-v1.json");

    struct ParityRow {
        start: i64,
        visible: i64,
        ohlcv: [f64; 5],
        include: bool,
    }

    fn parity_epoch(text: &str) -> i64 {
        chrono::DateTime::parse_from_rfc3339(text).unwrap().timestamp()
    }

    fn parity_case(id: &str) -> (u32, i64, String, Vec<ParityRow>) {
        let contract: serde_json::Value = serde_json::from_str(PARITY_CONTRACT).unwrap();
        let case = contract["equity_cases"]
            .as_array()
            .unwrap()
            .iter()
            .find(|case| case["id"] == id)
            .unwrap_or_else(|| panic!("missing parity case {id}"));
        let minutes = case["minutes"].as_u64().unwrap() as u32;
        let rows = case["rows"]
            .as_array()
            .unwrap()
            .iter()
            .map(|row| {
                let ohlcv: Vec<f64> = row["ohlcv"].as_array().unwrap().iter().map(|v| v.as_f64().unwrap()).collect();
                let start = parity_epoch(row["start_et"].as_str().unwrap());
                let visible = parity_epoch(row["visible_et"].as_str().unwrap());
                assert_eq!(visible, start + i64::from(minutes) * 60, "{id}: visible = start + minutes");
                ParityRow { start, visible, ohlcv: ohlcv.try_into().unwrap(), include: row["include"].as_bool().unwrap() }
            })
            .collect();
        (
            minutes,
            parity_epoch(case["as_of_et"].as_str().unwrap()),
            case["expected_sha256"].as_str().unwrap().to_string(),
            rows,
        )
    }

    fn parity_sha256(rows: &[&ParityRow]) -> String {
        let mut sorted: Vec<&ParityRow> = rows.to_vec();
        sorted.sort_by_key(|row| row.start);
        let mut bytes = Vec::new();
        for row in sorted {
            bytes.extend_from_slice(&row.start.to_le_bytes());
            bytes.extend_from_slice(&row.visible.to_le_bytes());
            for value in row.ohlcv {
                bytes.extend_from_slice(&value.to_le_bytes());
            }
        }
        crate::calendar_contract::hash(&bytes)
    }

    /// BT loader predicate (`backtester/data_loader.rs:1084-1105`): ET start minute-of-day in
    /// `[04:00, 20:00)` and `start + minutes*60 <= as_of`.
    fn bt_loader_includes(row: &ParityRow, minutes: u32, as_of: i64) -> bool {
        let local = us_session::local_naive_from_epoch(row.start);
        let minute_of_day = local.time().hour() * 60 + local.time().minute();
        (240..1200).contains(&minute_of_day) && row.start + i64::from(minutes) * 60 <= as_of
    }

    #[test]
    fn parity_fixture_equity_cases_match_bt_chronological_sha256() {
        let contract: serde_json::Value = serde_json::from_str(PARITY_CONTRACT).unwrap();
        let ids: Vec<&str> = contract["equity_cases"].as_array().unwrap().iter().map(|c| c["id"].as_str().unwrap()).collect();
        assert_eq!(ids.len(), 3);
        for id in ids {
            let (minutes, as_of, expected, rows) = parity_case(id);
            let included: Vec<&ParityRow> = rows.iter().filter(|row| bt_loader_includes(row, minutes, as_of)).collect();
            for row in &rows {
                assert_eq!(bt_loader_includes(row, minutes, as_of), row.include, "{id} start={}", row.start);
            }
            assert_eq!(parity_sha256(&included), expected, "{id}");
        }
    }

    /// WTS `is_us_chronological_minute_bar` differs from the BT loader on weekend DST rows (closed
    /// on weekends) and on end-session checks (`19:56` 5m ends `20:01`), so only the weekday cases
    /// are asserted against the contract hash; the boundaries are pinned separately.
    #[test]
    fn us_minute_weekday_parity_and_end_session_boundaries() {
        for id in ["direct_15m_crosses_open_close_and_18", "direct_60m_crosses_open_with_empty_gap"] {
            let (minutes, as_of, expected, rows) = parity_case(id);
            let included: Vec<&ParityRow> = rows
                .iter()
                .filter(|row| is_us_chronological_minute_bar(row.start, minutes) && row.visible <= as_of)
                .collect();
            assert_eq!(included.len(), rows.len(), "{id}");
            assert_eq!(parity_sha256(&included), expected, "{id}");
        }
        let at = |s: &str| parity_epoch(s);
        // (start ET, minutes, included)
        for (start, minutes, expected) in [
            ("2024-07-01T19:55:00-04:00", 5, true),
            ("2024-07-01T19:56:00-04:00", 5, false),
            ("2024-07-01T20:00:00-04:00", 5, false),
            ("2024-07-01T03:55:00-04:00", 5, false),
            ("2024-07-01T04:00:00-04:00", 5, true),
            // Friday evening -> weekend closed -> Monday pre-market, around both DST changes.
            ("2024-03-08T19:55:00-05:00", 5, true),
            ("2024-03-09T04:00:00-05:00", 5, false),
            ("2024-03-11T03:55:00-04:00", 5, false),
            ("2024-03-11T04:00:00-04:00", 5, true),
            ("2024-11-01T19:55:00-04:00", 5, true),
            ("2024-11-02T04:00:00-04:00", 5, false),
            ("2024-11-04T03:55:00-05:00", 5, false),
            ("2024-11-04T04:00:00-05:00", 5, true),
        ] {
            assert_eq!(is_us_chronological_minute_bar(at(start), minutes), expected, "{start} {minutes}m");
        }
        assert_eq!(chronological_minute_end(at("2024-07-01T19:56:00-04:00"), 5), at("2024-07-01T20:01:00-04:00"));
    }

    const DAYTIME_CONTRACT: &str = include_str!("../../contracts/us-minute-daytime-inclusion-contract.json");

    /// D528 sibling contract, byte-identical to BT `#106`: all 23 cases, unconditionally.
    #[test]
    fn daytime_inclusion_contract_cases_match_both_predicates() {
        let contract: serde_json::Value = serde_json::from_str(DAYTIME_CONTRACT).unwrap();
        let cases = contract["cases"].as_array().unwrap();
        assert_eq!(cases.len(), 23);
        for case in cases {
            let id = case["id"].as_str().unwrap();
            let start = parity_epoch(case["start_et"].as_str().unwrap());
            let minutes = case["minutes"].as_u64().unwrap() as u32;
            let state = us_session::at(start);
            assert_eq!(state.code, case["expected_session_code"].as_str().unwrap(), "{id}");
            assert_eq!(state.trading_date, case["expected_trading_date"].as_str().unwrap(), "{id}");
            assert_eq!(
                is_us_chronological_minute_bar_with_daytime(start, minutes),
                case["include_when_daytime"].as_bool().unwrap(),
                "{id} with daytime",
            );
            assert_eq!(
                is_us_chronological_minute_bar(start, minutes),
                case["include_when_non_daytime"].as_bool().unwrap(),
                "{id} without daytime",
            );
        }
        // N-r5-2: the DST Sunday early morning is closed for both modes, the effective daytime
        // rows are Sunday 20:00 ET and the Monday 03:55 ET that follows.
        for id in [
            "dst_spring_sunday_0155_est_5m_closed", "dst_spring_sunday_0355_edt_5m_closed",
            "dst_fall_sunday_0355_est_5m_closed",
        ] {
            let case = cases.iter().find(|c| c["id"] == id).unwrap();
            assert_eq!(case["include_when_daytime"], false, "{id}");
            assert_eq!(case["include_when_non_daytime"], false, "{id}");
        }
        for id in [
            "dst_spring_sunday_2000_edt_5m_daytime", "dst_spring_monday_0355_edt_5m_daytime",
            "dst_fall_sunday_2000_est_5m_daytime", "dst_fall_monday_0355_est_5m_daytime",
        ] {
            let case = cases.iter().find(|c| c["id"] == id).unwrap();
            assert_eq!(case["include_when_daytime"], true, "{id}");
            assert_eq!(case["include_when_non_daytime"], false, "{id}");
        }
    }

    /// The Monday 20:00 ET to Tuesday 04:00 ET rows cross ET midnight; both filters produce the
    /// contract SHA-256 and the daytime session volume matches BT `historical_session_series`.
    #[test]
    fn daytime_midnight_wrap_parity_matches_contract_hashes_and_session_volume() {
        use crate::candle::Candle;
        let contract: serde_json::Value = serde_json::from_str(DAYTIME_CONTRACT).unwrap();
        let parity = &contract["daytime_midnight_wrap_parity"];
        let minutes = parity["minutes"].as_u64().unwrap() as u32;
        let rows = parity["rows"].as_array().unwrap();
        for (with_daytime, include_key, digest_key) in [
            (true, "include_when_daytime", "expected_sha256_daytime"),
            (false, "include_when_non_daytime", "expected_sha256_non_daytime"),
        ] {
            let mut bytes = Vec::new();
            let mut bars = Vec::new();
            let mut expected_volumes = Vec::new();
            for row in rows {
                let start = parity_epoch(row["start_et"].as_str().unwrap());
                let kept = if with_daytime {
                    is_us_chronological_minute_bar_with_daytime(start, minutes)
                } else {
                    is_us_chronological_minute_bar(start, minutes)
                };
                assert_eq!(kept, row[include_key].as_bool().unwrap(), "{} {digest_key}", row["start_et"]);
                if !kept {
                    continue;
                }
                let visible = parity_epoch(row["visible_et"].as_str().unwrap());
                assert_eq!(visible, start + i64::from(minutes) * 60);
                assert!(visible <= parity_epoch(parity["as_of_et"].as_str().unwrap()));
                let ohlcv: Vec<f64> = row["ohlcv"].as_array().unwrap().iter().map(|v| v.as_f64().unwrap()).collect();
                bytes.extend_from_slice(&start.to_le_bytes());
                bytes.extend_from_slice(&visible.to_le_bytes());
                for value in &ohlcv {
                    bytes.extend_from_slice(&value.to_le_bytes());
                }
                bars.push(Candle::new(start, ohlcv[0], ohlcv[1], ohlcv[2], ohlcv[3], ohlcv[4]));
                expected_volumes.push(row["daytime_session_volume"].as_f64());
            }
            assert_eq!(crate::calendar_contract::hash(&bytes), parity[digest_key].as_str().unwrap(), "{digest_key}");
            if with_daytime {
                let state = std::collections::BTreeMap::from([
                    ("__n2_session_timezone".to_string(), serde_json::json!("America/New_York")),
                    ("__n2_market_session".to_string(), serde_json::json!("daytime")),
                ]);
                let volumes = crate::graph_runtime::expression::historical_session_series(&bars, "volume", &state);
                assert_eq!(volumes.len(), expected_volumes.len());
                for (volume, want) in volumes.iter().zip(&expected_volumes) {
                    match want {
                        Some(want) => assert_eq!(volume, want),
                        None => assert!(volume.is_nan(), "{volume}"),
                    }
                }
                assert_eq!(
                    volumes.iter().map(|v| if v.is_nan() { None } else { Some(*v) }).collect::<Vec<_>>(),
                    vec![None, Some(10.0), Some(25.0), Some(45.0), Some(52.0), None],
                );
            }
        }
    }

    /// R7: the sibling contract replaces only the v1 `daytime` order window; v1 itself stays
    /// untouched and still lists `daytime` as an excluded window.
    #[test]
    fn daytime_inclusion_supersedes_only_the_v1_daytime_order_window() {
        let sibling: serde_json::Value = serde_json::from_str(DAYTIME_CONTRACT).unwrap();
        let v1: serde_json::Value = serde_json::from_str(PARITY_CONTRACT).unwrap();
        assert_eq!(sibling["supersedes"]["file"], "us-minute-chronological-parity-v1.json");
        assert_eq!(sibling["supersedes"]["order_windows"], serde_json::json!(["daytime"]));
        assert_eq!(sibling["supersedes"]["decision"], "D528");
        let v1_windows: Vec<&str> = v1["order_windows"].as_array().unwrap().iter().filter_map(|w| w.as_str()).collect();
        assert!(v1_windows.contains(&"daytime"));
        let modes = sibling["strategy_input_modes"].as_object().unwrap();
        for (window, mode) in modes {
            let daytime = window == "daytime";
            assert_eq!(mode["daytime_included"], daytime, "{window}");
            assert_eq!(mode["minutes_per_day"], if daytime { 1440 } else { 960 }, "{window}");
            assert_eq!(
                mode["history_cache_session"],
                if daytime { "all_with_daytime" } else { "all" },
                "{window}",
            );
        }
    }

    #[test]
    fn us_regular_index_minute_bar_matches_us_session_across_all_timeframes() {
        let from_wire = |date: &str, end_hhmmss: &str, minutes: u32| -> i64 {
            us_session::local_yyyymmdd_hhmmss_to_epoch(date, end_hhmmss) - i64::from(minutes) * 60
        };
        // EST(2026-12-14 Mon) and EDT(2026-07-01 Wed): verify all 9 native timeframes.
        for date in ["20261214", "20260701"] {
            for (minutes, wire_end, want) in [
                // 1m: 09:30 wire = [09:29,09:30) premarket; 09:31..16:00 regular; 16:01..16:16 after
                (1, "093000", false),
                (1, "093100", true),
                (1, "155900", true),
                (1, "160000", true),
                (1, "160100", false),
                (1, "160200", false),
                (1, "161600", false),
                // 3m..30m grid-exact intervals
                (3, "093000", false),
                (3, "093300", true),
                (3, "160000", true),
                (3, "160300", false),
                (5, "093000", false),
                (5, "093500", true),
                (5, "160000", true),
                (5, "160500", false),
                (5, "162000", false),
                (10, "093000", false),
                (10, "094000", true),
                (10, "160000", true),
                (10, "161000", false),
                (15, "093000", false),
                (15, "094500", true),
                (15, "160000", true),
                (15, "161500", false),
                (30, "093000", false),
                (30, "100000", true),
                (30, "160000", true),
                (30, "163000", false),
                // 60m, 120m, 240m midnight-aligned buckets
                (60, "090000", false),
                (60, "100000", true),
                (60, "160000", true),
                (60, "170000", false),
                (120, "080000", false),
                (120, "100000", true),
                (120, "160000", true),
                (120, "180000", false),
                (240, "080000", false),
                (240, "120000", true),
                (240, "160000", true),
                (240, "200000", false),
            ] {
                let start = from_wire(date, wire_end, minutes);
                assert_eq!(
                    is_us_regular_index_minute_bar(start, minutes),
                    want,
                    "{date} {minutes}m wire_end={wire_end}"
                );
            }
        }
        // Weekend is closed even inside 09:30~16:00 wall clock.
        assert!(!is_us_regular_index_minute_bar(from_wire("20261212", "120000", 1), 1));

        // D546 early close (2026-11-27 13:00 ET): 1m..60m stop at 13:00, while 120m 14:00
        // ([12:00, 14:00)) and 240m 16:00 ([12:00, 16:00)) overlap [09:30, 13:00) and stay kept.
        let open = 9 * 3600 + 30 * 60;
        let early_close = 13 * 3600;
        for (minutes, wire_end, want) in [
            (1, "130000", true),
            (1, "130100", false),
            (5, "130000", true),
            (5, "130500", false),
            (5, "142000", false),
            (60, "130000", true),
            (60, "140000", false),
            (60, "150000", false),
            (120, "120000", true),
            (120, "140000", true),
            (120, "160000", false),
            (240, "120000", true),
            (240, "160000", true),
            (240, "200000", false),
        ] {
            let start = from_wire("20261127", wire_end, minutes);
            assert_eq!(
                is_us_regular_index_minute_bar_in_window(start, minutes, open, early_close),
                want,
                "early-close {minutes}m wire_end={wire_end}"
            );
        }

        // KR index minute bar: KST weekday [09:00:00, 15:30:00] inclusive (15:30 kept, 15:31 dropped).
        let kst_epoch = |date: &str, hhmmss: &str| -> i64 {
            use chrono::TimeZone;
            let naive = chrono::NaiveDateTime::parse_from_str(
                &format!("{date}{hhmmss}"),
                "%Y%m%d%H%M%S",
            )
            .unwrap();
            chrono_tz::Asia::Seoul
                .from_local_datetime(&naive)
                .single()
                .unwrap()
                .timestamp()
        };
        assert!(!is_kr_regular_index_minute_bar_with_calendar(None, kst_epoch("20261214", "085900")));
        assert!(is_kr_regular_index_minute_bar_with_calendar(None, kst_epoch("20261214", "090000")));
        assert!(is_kr_regular_index_minute_bar_with_calendar(None, kst_epoch("20261214", "153000")));
        assert!(!is_kr_regular_index_minute_bar_with_calendar(None, kst_epoch("20261214", "153100")));
        assert!(!is_kr_regular_index_minute_bar_with_calendar(None, kst_epoch("20261212", "100000")));
    }
}
