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
}
