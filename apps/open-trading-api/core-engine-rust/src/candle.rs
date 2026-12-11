//! OHLCV candle type — shared by indicators, DSL evaluator, and the KIS quote
//! parser. Timestamps are unix-second epochs.

use serde::{Deserialize, Serialize};

// Compatibility for history/backtest consumers; order paths use candle_time directly.
pub use crate::candle_time::{kst_naive_to_epoch, KST_OFFSET_SECONDS};

#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq)]
pub struct Candle {
    pub ts: i64,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    pub volume: f64,
}

impl Candle {
    pub fn new(ts: i64, open: f64, high: f64, low: f64, close: f64, volume: f64) -> Self {
        Self {
            ts,
            open,
            high,
            low,
            close,
            volume,
        }
    }
}

/// Sorted in-memory candle store keyed by stock code. N13-F4 makes this legacy
/// shared cache participate in the same resident budget as confirmed history.
/// The index keeps weak references: the combined budget owns residency and a
/// consumer pin keeps an evicted allocation charged until the pin is released.
///
#[cfg(test)]
pub struct CandleStore {
    inner: std::sync::Arc<std::sync::RwLock<std::collections::HashMap<String, CandleStoreEntry>>>,
    budget: crate::candle_cache_budget::SharedCandleBudget,
}

#[cfg(test)]
#[derive(Clone)]
struct CandleStoreEntry {
    candles: crate::candle_cache_budget::WeakCandles,
}

/// Budget charge for one index slot beyond the candle rows themselves: the
/// key (owned twice, once by the eviction cleanup), the map's key/value slot
/// layout, and a fixed allocator/map allowance.
#[cfg(test)]
pub(crate) fn store_entry_bookkeeping_bytes(code: &str) -> usize {
    code.len()
        .saturating_mul(2)
        .saturating_add(std::mem::size_of::<String>())
        .saturating_add(std::mem::size_of::<CandleStoreEntry>())
        .saturating_add(128)
}

#[cfg(test)]
impl CandleStore {
    pub fn new() -> Self {
        Self::with_budget(crate::candle_cache_budget::SharedCandleBudget::new())
    }

    pub(crate) fn with_budget(budget: crate::candle_cache_budget::SharedCandleBudget) -> Self {
        Self {
            inner: std::sync::Arc::new(std::sync::RwLock::new(std::collections::HashMap::new())),
            budget,
        }
    }

    pub fn put(
        &self,
        code: &str,
        candles: Vec<Candle>,
    ) -> Result<(), crate::candle_cache_budget::CacheBudgetError> {
        self.put_entry(code, candles)
    }

    fn put_entry(
        &self,
        code: &str,
        candles: Vec<Candle>,
    ) -> Result<(), crate::candle_cache_budget::CacheBudgetError> {
        // The eviction cleanup owns a second copy of the key until this
        // resident is removed, so both copies participate in the budget.
        let bookkeeping_bytes = store_entry_bookkeeping_bytes(code);
        let pin = self.budget.admit(candles, bookkeeping_bytes)?;
        let weak = pin.downgrade();
        let key = code.to_string();
        let previous = self.inner.write().unwrap().insert(
            key.clone(),
            CandleStoreEntry {
                candles: weak.clone(),
            },
        );
        if let Some(previous) = previous {
            self.budget.remove(&previous.candles);
        }
        let entries = std::sync::Arc::downgrade(&self.inner);
        let indexed = weak.clone();
        self.budget.register_index_cleanup(&weak, move || {
            let Some(entries) = entries.upgrade() else {
                return;
            };
            let mut entries = entries.write().unwrap();
            if entries
                .get(&key)
                .is_some_and(|current| current.candles.same_allocation(&indexed))
            {
                entries.remove(&key);
            }
        });
        Ok(())
    }

    #[cfg(test)]
    pub(crate) fn get(&self, code: &str) -> Option<crate::candle_cache_budget::PinnedCandles> {
        let weak = self
            .inner
            .read()
            .unwrap()
            .get(code)
            .map(|entry| entry.candles.clone())?;
        self.pin_weak(code, &weak)
    }

    #[cfg(test)]
    fn pin_weak(
        &self,
        code: &str,
        weak: &crate::candle_cache_budget::WeakCandles,
    ) -> Option<crate::candle_cache_budget::PinnedCandles> {
        let pinned = self.budget.pin(weak);
        if pinned.is_none() {
            let mut entries = self.inner.write().unwrap();
            if entries
                .get(code)
                .is_some_and(|current| current.candles.same_allocation(weak))
            {
                entries.remove(code);
            }
        }
        pinned
    }

    #[allow(dead_code)] // Used by the standalone N13-F4 release harness.
    pub(crate) fn index_entries(&self) -> usize {
        self.inner.read().unwrap().len()
    }
}

#[cfg(test)]
impl Default for CandleStore {
    fn default() -> Self {
        Self::new()
    }
}

#[cfg(test)]
mod kst_epoch_tests {
    use super::*;

    /// 캔들 ts 는 **진짜 UTC epoch**(절대 시각)여야 한다.
    ///
    /// 2026-07-30 정규화 이전에는 KIS/LS 가 준 KST 벽시계를 `and_utc()` 로
    /// 감싸 실제보다 9시간 앞선 값을 저장했다. 그 상태로는 `now()` 와 비교하면
    /// 어긋나고, 미장(ET + DST)을 같은 저장소에 넣으면 규약이 성립하지 않는다.
    #[test]
    fn kst_wall_clock_becomes_true_utc_epoch() {
        // 2026-05-04 09:00 KST = 2026-05-04 00:00 UTC
        let naive = chrono::NaiveDate::from_ymd_opt(2026, 5, 4)
            .unwrap()
            .and_hms_opt(9, 0, 0)
            .unwrap();
        let ts = kst_naive_to_epoch(naive);

        let expected = chrono::DateTime::parse_from_rfc3339("2026-05-04T00:00:00Z")
            .unwrap()
            .timestamp();
        assert_eq!(ts, expected, "KST 09:00 은 UTC 00:00 이어야 한다");

        // UTC 로 읽으면 00시, KST 로 읽으면 09시.
        let as_utc = chrono::DateTime::from_timestamp(ts, 0).unwrap();
        assert_eq!(as_utc.format("%H").to_string(), "00");
        let kst = crate::util::kst_offset();
        assert_eq!(
            as_utc.with_timezone(&kst).format("%H").to_string(),
            "09",
            "KST 로 읽으면 장 시작 시각이어야 한다"
        );
    }

    /// 장 마감(15:30 KST)이 날짜를 넘지 않아야 한다 — 종전에는 다음날 00:30 이
    /// 되어 하루가 두 날짜로 쪼개졌다.
    #[test]
    fn market_close_stays_on_the_same_kst_day() {
        let naive = chrono::NaiveDate::from_ymd_opt(2026, 5, 4)
            .unwrap()
            .and_hms_opt(15, 30, 0)
            .unwrap();
        let ts = kst_naive_to_epoch(naive);
        let kst = crate::util::kst_offset();
        let back = chrono::DateTime::from_timestamp(ts, 0)
            .unwrap()
            .with_timezone(&kst);
        assert_eq!(
            back.format("%Y-%m-%d %H:%M").to_string(),
            "2026-05-04 15:30"
        );
    }
}

#[cfg(test)]
mod timeframe_convention_tests {
    /// **두 규약이 공존한다. 섞으면 안 된다.**
    ///
    ///   * 분봉 ts = 진짜 UTC epoch(절대 시각). `kst_naive_to_epoch` 를 쓴다.
    ///   * 일봉/주/월/년 ts = 그 날짜의 **UTC 자정**(날짜 표현). 오프셋을 주지 않는다.
    ///
    /// 일봉에 KST 오프셋을 주면 `toISOString().slice(0, 10)` 로 날짜를 뽑는
    /// 차트가 하루씩 밀리고, 주/월 집계 경계도 어긋난다. 반대로 분봉을 UTC
    /// 자정 규약으로 두면 장 시간이 9시간 밀려 하루가 두 날짜로 쪼개진다.
    #[test]
    fn daily_stays_utc_midnight_while_minute_is_absolute() {
        let day = chrono::NaiveDate::from_ymd_opt(2026, 5, 4).unwrap();

        // 일봉: UTC 자정 그대로.
        let daily_ts = day.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        assert_eq!(
            chrono::DateTime::from_timestamp(daily_ts, 0)
                .unwrap()
                .format("%Y-%m-%d %H:%M")
                .to_string(),
            "2026-05-04 00:00",
            "일봉을 UTC 로 읽으면 그 날짜의 자정이어야 한다"
        );

        // 분봉: KST 09:00 → UTC 00:00 (절대 시각).
        let minute_ts = super::kst_naive_to_epoch(day.and_hms_opt(9, 0, 0).unwrap());
        assert_eq!(
            minute_ts, daily_ts,
            "KST 09:00 은 그날 UTC 자정과 같은 순간이다"
        );

        // 장 마감 15:30 KST 는 같은 날 06:30 UTC — 날짜를 넘지 않는다.
        let close_ts = super::kst_naive_to_epoch(day.and_hms_opt(15, 30, 0).unwrap());
        assert_eq!(
            chrono::DateTime::from_timestamp(close_ts, 0)
                .unwrap()
                .format("%Y-%m-%d %H:%M")
                .to_string(),
            "2026-05-04 06:30"
        );
    }
}
