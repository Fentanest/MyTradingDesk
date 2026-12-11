use super::execution_quality::domestic_watch_stock_supported;
use super::WatchBotStock;

/// A watch-bot job has one monetary domain. Mixing KRW and USD inside one job
/// would make cash, exposure and PnL sums meaningless, so mixed jobs fail before
/// any account read or order mutation.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum WatchBotMarket {
    Domestic,
    UnitedStates,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) struct WatchBotMoney {
    pub(super) market: WatchBotMarket,
    pub(super) currency: &'static str,
    /// Integer ledger scale per displayed currency unit. KRW has no fractional
    /// unit here; US prices keep four decimals so low-priced equities are not
    /// silently rounded to a whole dollar.
    pub(super) scale: u64,
}

impl WatchBotMoney {
    pub(super) const KRW: Self = Self {
        market: WatchBotMarket::Domestic,
        currency: "KRW",
        scale: 1,
    };
    pub(super) const USD: Self = Self {
        market: WatchBotMarket::UnitedStates,
        currency: "USD",
        scale: 10_000,
    };

    pub(super) fn is_us(self) -> bool {
        self.market == WatchBotMarket::UnitedStates
    }

    pub(super) fn to_ledger(self, value: f64) -> u64 {
        if !value.is_finite() || value <= 0.0 {
            return 0;
        }
        (value * self.scale as f64).round().max(1.0) as u64
    }

    /// Exact USD×10,000 fixed-point conversion for broker-stop trigger/limit prices
    /// (B1). Never rounds or clamps via `.max(1.0)`: rejects non-finite, `<= 0`,
    /// `< $0.0001`, overflow, or any non-zero digit past 4 decimal places.
    pub(super) fn to_ledger_usd4_exact(value: f64) -> Option<u64> {
        if !value.is_finite() || value <= 0.0 {
            return None;
        }
        let text = format!("{value}");
        if text.is_empty() || text.contains(['e', 'E', '+', '-']) {
            return None;
        }
        let mut parts = text.split('.');
        let whole_str = parts.next()?;
        let frac_str = parts.next().unwrap_or("");
        if parts.next().is_some() || whole_str.is_empty() || !whole_str.bytes().all(|b| b.is_ascii_digit()) || !frac_str.bytes().all(|b| b.is_ascii_digit()) {
            return None;
        }
        let whole: u64 = whole_str.parse().ok()?;
        // Above 2^53 / 10_000 (~$900.7B/share), IEEE-754 f64 cannot represent
        // $0.0001 increments without rounding, and u64/i64 scaling risks overflow.
        if whole > (1u64 << 53) / Self::USD.scale {
            return None;
        }
        let mut frac: u64 = 0;
        for (i, byte) in frac_str.bytes().enumerate() {
            let digit = (byte - b'0') as u64;
            if i < 4 {
                frac = frac * 10 + digit;
            } else if digit != 0 {
                return None;
            }
        }
        for _ in frac_str.len()..4 {
            frac *= 10;
        }
        let scaled = whole.checked_mul(Self::USD.scale)?.checked_add(frac)?;
        (scaled > 0).then_some(scaled)
    }

    pub(super) fn to_display(self, value: u64) -> f64 {
        value as f64 / self.scale as f64
    }

    pub(super) fn config_amount_to_ledger(self, value: u64) -> u64 {
        value.saturating_mul(self.scale)
    }

    pub(super) fn format_ledger(self, value: u64) -> String {
        if self.currency == "USD" {
            let displayed = self.to_display(value);
            return format!("${displayed:.4}")
                .trim_end_matches('0')
                .trim_end_matches('.')
                .to_string();
        }
        super::format_krw(value)
    }
}

pub(super) fn resolve_job_money(stocks: &[WatchBotStock]) -> Result<WatchBotMoney, String> {
    let mut domestic = false;
    let mut us = false;
    for stock in stocks {
        let code = stock.code.trim();
        // F1 D4 (2026-09-23): universe tickers (@ALL/@KR/@US/@KOSPI/@KOSDAQ)
        // expanded through the market screener, which is removed. Every job
        // names individual symbols. This check runs on create/update and on
        // every evaluation, so a stored universe job stops with this reason.
        if code.starts_with('@') {
            return Err(format!(
                "특수 티커({code})는 더 이상 지원하지 않습니다. 개별 종목으로 지정해 주세요."
            ));
        }
        if domestic_watch_stock_supported(&stock.code, &stock.exchange, &stock.exchange_name) {
            domestic = true;
        } else {
            us = true;
        }
    }
    match (domestic, us) {
        (true, true) => Err(
            "한 작업에 국장과 미장 종목을 함께 넣을 수 없습니다. 시장별 작업으로 나눠 주세요."
                .to_string(),
        ),
        (false, true) => Ok(WatchBotMoney::USD),
        _ => Ok(WatchBotMoney::KRW),
    }
}

/// Every executable job owns one explicit evaluation/data axis. Persistence
/// keeps `Option` for old JSON compatibility, while every mutation/start path
/// calls this validator and therefore never manufactures a J/regular default.
pub(super) fn validate_config_market_session(
    config: &super::WatchBotJobConfig,
) -> Result<crate::session_evaluation::SessionDefinition, String> {
    let raw = config
        .market_session
        .as_deref()
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .ok_or_else(|| {
            "대상 세션이 없어 실행할 수 없습니다. 대상 세션을 선택해 주세요."
                .to_string()
        })?;
    let contracts = crate::session_evaluation::SessionContracts::load()
        .map_err(|error| {
            tracing::warn!(%error, "evaluation_sessions contract load failed");
            "세션 설정을 읽지 못했습니다".to_string()
        })?;
    let definition = contracts.session(raw)?.clone();
    let money = resolve_job_money(&config.stocks)?;
    if money.is_us() != definition.is_us() {
        return Err("대상 세션이 작업 종목의 시장과 일치하지 않습니다".to_string());
    }
    Ok(definition)
}

/// Compatibility for jobs written before currency metadata existed. Their
/// integer ledger was always KRW scale 1, so only that exact empty-metadata
/// shape may be upgraded in place. An empty USD record is never guessed.
pub(super) fn persisted_money_matches(currency: &str, scale: u64, money: WatchBotMoney) -> bool {
    let scale = scale.max(1);
    (currency.trim().is_empty() && money == WatchBotMoney::KRW && scale == 1)
        || (currency.eq_ignore_ascii_case(money.currency) && scale == money.scale)
}

pub(super) fn overseas_order_exchange(stock: &WatchBotStock) -> Result<&'static str, String> {
    let exchange = if stock.exchange.trim().is_empty() {
        stock.exchange_name.trim()
    } else {
        stock.exchange.trim()
    }
    .to_ascii_uppercase();
    match exchange.as_str() {
        "NAS" | "NASD" | "NASDAQ" | "BAQ" | "82" => Ok("NASD"),
        "NYS" | "NYSE" | "BAY" | "81" => Ok("NYSE"),
        "AMS" | "AMEX" | "ARCA" | "BAA" => Ok("AMEX"),
        _ => Err(format!(
            "{}의 미국 주문 거래소가 NASDAQ/NYSE/AMEX 중 하나로 확인되지 않습니다.",
            stock.code
        )),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn stock(code: &str, exchange: &str) -> WatchBotStock {
        WatchBotStock {
            code: code.to_string(),
            name: code.to_string(),
            exchange: exchange.to_string(),
            exchange_name: String::new(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
        }
    }

    #[test]
    fn money_domain_rejects_mixed_market_jobs() {
        assert_eq!(
            resolve_job_money(&[stock("005930", "kospi")]).unwrap(),
            WatchBotMoney::KRW
        );
        assert_eq!(
            resolve_job_money(&[stock("AAPL", "NAS")]).unwrap(),
            WatchBotMoney::USD
        );
        assert!(resolve_job_money(&[stock("005930", "kospi"), stock("AAPL", "NAS")]).is_err());
        for code in ["@ALL", "@KR", "@US", "@KOSPI", "@KOSDAQ"] {
            let error = resolve_job_money(&[stock(code, "universe")]).unwrap_err();
            assert!(error.contains("특수 티커"), "{code}: {error}");
        }
    }

    #[test]
    fn domestic_alphanumeric_short_codes_keep_market_and_currency() {
        assert_eq!(resolve_job_money(&[stock("0068Y0", "")]).unwrap(), WatchBotMoney::KRW);
        assert_eq!(resolve_job_money(&[stock("A0008Z0", "")]).unwrap(), WatchBotMoney::KRW);
        assert_eq!(resolve_job_money(&[stock("005930", ""), stock("0068Y0", "")]).unwrap(), WatchBotMoney::KRW);
        assert_eq!(resolve_job_money(&[stock("0068Y0", "NASDAQ")]).unwrap(), WatchBotMoney::USD);
        assert_eq!(resolve_job_money(&[stock("AAPL", "")]).unwrap(), WatchBotMoney::USD);
        assert_eq!(resolve_job_money(&[stock("A12345", "")]).unwrap(), WatchBotMoney::USD);
    }

    #[test]
    fn usd_ledger_keeps_four_decimal_prices() {
        assert_eq!(WatchBotMoney::USD.to_ledger(12.3456), 123_456);
        assert_eq!(WatchBotMoney::USD.to_display(123_456), 12.3456);
        assert_eq!(WatchBotMoney::KRW.to_ledger(70_100.0), 70_100);
    }

    #[test]
    fn only_legacy_domestic_ledger_accepts_missing_currency_metadata() {
        assert!(persisted_money_matches("", 1, WatchBotMoney::KRW));
        assert!(!persisted_money_matches("", 1, WatchBotMoney::USD));
        assert!(persisted_money_matches("usd", 10_000, WatchBotMoney::USD));
        assert!(!persisted_money_matches("USD", 1, WatchBotMoney::USD));
    }

    #[test]
    fn order_exchange_never_returns_daytime_quote_codes() {
        assert_eq!(
            overseas_order_exchange(&stock("AAPL", "BAQ")).unwrap(),
            "NASD"
        );
        assert_eq!(
            overseas_order_exchange(&stock("IBM", "BAY")).unwrap(),
            "NYSE"
        );
        assert_eq!(
            overseas_order_exchange(&stock("SPY", "BAA")).unwrap(),
            "AMEX"
        );
    }

    #[test]
    fn n2_requires_an_explicit_session_matching_the_job_market() {
        let config = |stock: WatchBotStock, session: Option<&str>| {
            serde_json::from_value::<super::super::WatchBotJobConfig>(serde_json::json!({
                "id": "n2", "name": "n2", "strategy_name": "fixture",
                "stocks": [stock], "market_session": session
            }))
            .unwrap()
        };
        assert!(
            validate_config_market_session(&config(stock("005930", "kospi"), None))
                .unwrap_err()
                .contains("대상 세션")
        );
        assert!(
            validate_config_market_session(&config(stock("005930", "kospi"), Some("regular")))
                .unwrap_err()
                .contains("일치하지 않습니다")
        );
        assert_eq!(
            validate_config_market_session(&config(stock("005930", "kospi"), Some("NX")))
                .unwrap()
                .code,
            "NX"
        );
        assert_eq!(
            validate_config_market_session(&config(stock("AAPL", "NAS"), Some("daytime")))
                .unwrap()
                .code,
            "daytime"
        );
    }

    #[test]
    fn b1_usd4_exact_rejects_sub_tick_rounding_clamping_and_overflow() {
        assert_eq!(WatchBotMoney::to_ledger_usd4_exact(0.0001), Some(1));
        assert_eq!(WatchBotMoney::to_ledger_usd4_exact(101.5), Some(1_015_000));
        assert_eq!(WatchBotMoney::to_ledger_usd4_exact(100.0001), Some(1_000_001));
        assert_eq!(WatchBotMoney::to_ledger_usd4_exact(210.05), Some(2_100_500));
        for rejected in [
            0.0,
            -1.0,
            f64::NAN,
            f64::INFINITY,
            0.00001,
            0.00004,
            0.00005,
            100.00004,
            100.00005,
            128.00005,
            1e15,
            1e20,
        ] {
            assert_eq!(
                WatchBotMoney::to_ledger_usd4_exact(rejected),
                None,
                "must fail closed for {rejected}"
            );
        }
    }
}
