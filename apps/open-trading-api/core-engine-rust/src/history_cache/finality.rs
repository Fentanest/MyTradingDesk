//! Periodic-bar finality policy.
//!
//! The table is ordered specific-to-general and describes when a period must be
//! re-received from the provider before it is treated as settled. Rows without a
//! delay keep the pre-existing rule (the caller supplies its own period close).
use super::Key;

// T + one calendar day, 06:00 KST = T's UTC date label + 21 hours.
// KIS rollback observed 2026-11-13 between 05:19:34 and 05:38:03 KST.
pub(super) const KR_STOCK_FINALITY_OFFSET: i64 = 21 * 3600;

/// US 주식 D/W/M/Y 저장 확정 경계. 공용 계약
/// `contracts/us-daily-settlement-contract.json` 이 정본이며, 버킷 마지막
/// 거래일의 **다음 평일 09:30 ET** 다. TZ 변환은 `chrono_tz::America::New_York`
/// 하나만 쓴다 — 수동 DST 공식은 계약과 두 벌이 된다.
pub(crate) fn us_stock_storage_settled_at(period: &str, bar_ts: i64) -> Option<i64> {
    let date = chrono::DateTime::from_timestamp(bar_ts, 0)?.date_naive();
    let bucket_end = match period {
        "D" => date,
        "W" | "M" | "Y" => crate::candle_time::bucket_final_trading_day(date, period),
        _ => return None,
    };
    let next = next_weekday_after(bucket_end);
    let local = next.and_hms_opt(9, 30, 0)?;
    chrono::TimeZone::from_local_datetime(&chrono_tz::America::New_York, &local)
        .single()
        .map(|value| value.timestamp())
}

/// 다음 평일(월~목 +1, 금 +3, 토 +2, 일 +1). 미국 공휴일 표는 의도적으로 두지
/// 않는다 — 계약은 `calendar_independent` 이며, 공휴일 미정산 봉은 다음 정규
/// 수집에서 자동 교정된다(계약 `holiday_unsettled_recovery`).
fn next_weekday_after(date: chrono::NaiveDate) -> chrono::NaiveDate {
    use chrono::{Datelike, Duration, Weekday};
    let days = match date.weekday() {
        Weekday::Mon | Weekday::Tue | Weekday::Wed | Weekday::Thu => 1,
        Weekday::Fri => 3,
        Weekday::Sat => 2,
        Weekday::Sun => 1,
    };
    date + Duration::days(days)
}

/// US 주식 D/W/M/Y 인가. 지수·분봉은 US 일봉 정산 계약 대상이 아니다.
pub(crate) fn is_us_stock_period(key: &Key) -> bool {
    key.market == "us"
        && !key.index()
        && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y")
}

/// 저장 확정 경계가 있는 축인가. KR/US 주식의 D/W/M/Y 만 해당한다.
pub(super) fn applies_storage(key: &Key) -> bool {
    matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y")
        && ((key.market == "kr" && !key.index()) || (key.market == "us" && !key.index()))
}

/// 공용 저장 확정 경계. KR 주식은 기존 06:00 KST 규칙을 그대로 쓰고, US 주식
/// D/W/M/Y 는 다음 평일 09:30 ET 계약을 쓴다. 그 외 축은 별도 경계가 없다.
pub(super) fn storage_settled_at(key: &Key, bar_ts: i64) -> Option<i64> {
    if !matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y") {
        return None;
    }
    if key.market == "kr" {
        // KR 주식 W/M/Y 저장 경계는 `bar_ts`(버킷 시작)가 아니라 봉의 실제
        // 기간 종료 + 06:00 KST다. D 는 두 값이 같고, 기존 W/M/Y 재수신 계약을
        // 그대로 유지한다.
        if key.index() {
            return None;
        }
        return super::bar_timing(key, bar_ts).ok().map(|(_, end)| end);
    }
    if key.market == "us" && !key.index() {
        return us_stock_storage_settled_at(&key.timeframe, bar_ts);
    }
    None
}

pub(super) struct FinalityPolicy {
    market: &'static str,
    index: Option<bool>,
    periods: &'static [&'static str],
    /// `Some` when the period is re-confirmed this long after its UTC date
    /// label; `None` for the existing rule with no separate delay.
    reconfirm_after: Option<i64>,
}

// Two policy entries: a KR stock period, and every remaining market/index/minute
// coordinate (US D/W/M/Y and all minute periods) under the existing rule.
const POLICIES: &[FinalityPolicy] = &[
    FinalityPolicy {
        market: "kr",
        index: Some(false),
        periods: &["D", "W", "M", "Y"],
        reconfirm_after: Some(KR_STOCK_FINALITY_OFFSET),
    },
    FinalityPolicy {
        market: "*",
        index: None,
        periods: &["*"],
        reconfirm_after: None,
    },
];

impl FinalityPolicy {
    fn matches(&self, key: &Key) -> bool {
        (self.market == "*" || self.market == key.market)
            && self.index.is_none_or(|index| index == key.index())
            && (self.periods.contains(&"*") || self.periods.contains(&key.timeframe.as_str()))
    }
}

/// The first table row matching `key`. The final row matches every coordinate.
pub(super) fn policy(key: &Key) -> &'static FinalityPolicy {
    POLICIES
        .iter()
        .find(|policy| policy.matches(key))
        .expect("finality policy table is exhaustive")
}

/// True when a period must be re-received after its re-confirmation delay.
pub(super) fn applies(key: &Key) -> bool {
    policy(key).reconfirm_after.is_some()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn key(market: &str, symbol: &str, timeframe: &str) -> Key {
        Key {
            market: market.into(),
            axis: if market == "kr" { "J" } else { "NAS" }.into(),
            symbol: symbol.into(),
            timeframe: timeframe.into(),
            adjusted: false,
            session: if market == "kr" { "J" } else { "regular" }.into(),
        }
    }

    #[test]
    fn table_keeps_each_market_asset_period_coordinate() {
        // KR stock periods take the next-calendar-day 06:00 KST re-receive.
        for period in ["D", "W", "M", "Y"] {
            let coordinate = key("kr", "005930", period);
            assert!(applies(&coordinate), "{period}");
            assert_eq!(
                policy(&coordinate).reconfirm_after,
                Some(KR_STOCK_FINALITY_OFFSET)
            );
        }
        assert_eq!(KR_STOCK_FINALITY_OFFSET, 21 * 3600);
        // KR index periods stay on the existing rule.
        for period in ["D", "W", "M", "Y"] {
            assert!(!applies(&key("kr", "0001", period)), "{period}");
        }
        // KR minute bars stay on the existing rule.
        for period in ["1m", "5m", "60m"] {
            assert!(!applies(&key("kr", "005930", period)), "{period}");
        }
        // US periods (stock and index) stay on the existing rule.
        for symbol in ["AAPL", "SPI@SPX"] {
            for period in ["D", "W", "M", "Y"] {
                assert!(!applies(&key("us", symbol, period)), "{symbol} {period}");
            }
            for period in ["1m", "5m", "240m"] {
                assert!(!applies(&key("us", symbol, period)), "{symbol} {period}");
            }
        }
    }

    #[test]
    fn policy_table_is_exhaustive_and_ordered() {
        let coordinate = key("kr", "005930", "D");
        assert!(policy(&coordinate).reconfirm_after.is_some());
        let fallback = key("us", "AAPL", "D");
        assert!(policy(&fallback).reconfirm_after.is_none());
    }

    /// US 일봉 공용 정산 계약 16건을 파일에서 직접 읽어 전수 검증한다.
    /// 계약 파일이 없으면 skip 하지 않고 panic 한다 — 공용 계약이 사라진 것을
    /// 초록 테스트로 덮으면 WTS/BT 경계가 조용히 갈린다.
    #[test]
    fn us_daily_settlement_contract_cases_match_storage_boundary() {
        let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../contracts/us-daily-settlement-contract.json");
        let raw = std::fs::read_to_string(&path)
            .unwrap_or_else(|e| panic!("missing {}: {e}", path.display()));
        let contract: serde_json::Value =
            serde_json::from_str(&raw).expect("us-daily-settlement-contract.json is valid JSON");
        let cases = contract["cases"].as_array().expect("cases array");
        assert_eq!(cases.len(), 16, "contract must pin 16 cases");
        for case in cases {
            let id = case["id"].as_str().expect("case.id");
            let period = case["period"].as_str().expect("case.period");
            let bar_date = case["bar_date"].as_str().expect("case.bar_date");
            let bar_ts = chrono::NaiveDate::parse_from_str(bar_date, "%Y-%m-%d")
                .unwrap()
                .and_hms_opt(0, 0, 0)
                .unwrap()
                .and_utc()
                .timestamp();
            let settled_at = case["settled_at_ts"].as_i64().expect("case.settled_at_ts");
            let received_at = case["received_at_ts"]
                .as_i64()
                .expect("case.received_at_ts");
            let settled = case["settled"].as_bool().expect("case.settled");
            assert_eq!(
                us_stock_storage_settled_at(period, bar_ts),
                Some(settled_at),
                "{id}: storage settlement boundary"
            );
            assert_eq!(
                received_at >= settled_at,
                settled,
                "{id}: settled flag matches the receiving instant"
            );
        }
    }

    #[test]
    fn storage_settled_at_covers_only_stock_periods() {
        let bar_ts = chrono::NaiveDate::from_ymd_opt(2026, 12, 7)
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        // US stock D/W/M/Y는 계약 경계를 쓴다.
        for period in ["D", "W", "M", "Y"] {
            assert!(
                storage_settled_at(&key("us", "AAPL", period), bar_ts).is_some(),
                "{period}"
            );
        }
        // US 지수와 분봉은 저장 확정 경계가 없다.
        for period in ["D", "W", "M", "Y"] {
            assert_eq!(storage_settled_at(&key("us", "SPI@SPX", period), bar_ts), None);
        }
        for period in ["1m", "5m", "240m"] {
            assert_eq!(storage_settled_at(&key("us", "AAPL", period), bar_ts), None);
        }
        // KR 기존 규칙은 그대로다.
        assert_eq!(
            storage_settled_at(&key("kr", "005930", "D"), bar_ts),
            Some(bar_ts + KR_STOCK_FINALITY_OFFSET)
        );
        assert_eq!(storage_settled_at(&key("kr", "0001", "D"), bar_ts), None);
    }
}
