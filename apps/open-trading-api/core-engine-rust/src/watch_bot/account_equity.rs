//! `stop_loss.basis: equity_pct` 의 분모(계좌 총자산)를 이번 평가에 주입하기 위한
//! 확인·신선도 판정. 순수 함수만 둔다(시각은 `now` 로 주입).
use chrono::{DateTime, Utc};

use super::analytics::actual_account_total_equity;
use super::gateway_types::GatewayBalanceSummary;
use super::market::WatchBotMoney;

/// 총자산 관측이 이보다 오래되면 낡은 값으로 본다.
pub(super) const WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS: i64 = 120;
/// 관측 시각이 이보다 미래면(시계 어긋남) 신뢰하지 않는다.
const FUTURE_DRIFT_SECS: i64 = 60;

#[derive(Debug, Clone, Copy, PartialEq)]
pub(super) enum AccountEquity {
    /// `equity_display`: 표시 통화 단위(KRW=원, USD=달러) — `candle.close` 와 같은 단위.
    Confirmed { equity_display: f64, observed_at: DateTime<Utc> },
    Unknown,
    Stale { observed_at: Option<DateTime<Utc>> },
}

impl AccountEquity {
    pub(super) fn display(&self) -> Option<f64> {
        match self {
            Self::Confirmed { equity_display, .. } => Some(*equity_display),
            _ => None,
        }
    }

    pub(super) fn is_confirmed(&self) -> bool {
        matches!(self, Self::Confirmed { .. })
    }

    pub(super) fn buy_block_reason(&self) -> Option<&'static str> {
        match self {
            Self::Confirmed { .. } => None,
            Self::Unknown => Some("계좌 총자산 미확인 — 총자본 대비(equity_pct) 손절 기준을 계산할 수 없어 신규 매수를 차단했습니다."),
            Self::Stale { .. } => Some("계좌 총자산 갱신 지연 — 총자본 대비(equity_pct) 손절 기준이 오래되어 신규 매수를 차단했습니다."),
        }
    }
}

fn fresh(observed_at: Option<DateTime<Utc>>, now: DateTime<Utc>) -> Result<DateTime<Utc>, Option<DateTime<Utc>>> {
    match observed_at {
        Some(at)
            if (now - at).num_seconds() <= WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS
                && (at - now).num_seconds() <= FUTURE_DRIFT_SECS => Ok(at),
        other => Err(other),
    }
}

/// 실계좌: 증권사 잔고 총자산(총평가, 미평가 계좌는 예수금) + 관측 시각.
pub(super) fn live_account_equity(
    summary: Option<&GatewayBalanceSummary>,
    account_has_holdings: bool,
    money: WatchBotMoney,
    now: DateTime<Utc>,
) -> AccountEquity {
    let Some(summary) = summary else { return AccountEquity::Unknown };
    let Some(ledger) = actual_account_total_equity(summary, account_has_holdings).filter(|v| *v > 0) else {
        return AccountEquity::Unknown;
    };
    match fresh(summary.observed_at, now) {
        Ok(observed_at) => AccountEquity::Confirmed { equity_display: money.to_display(ledger), observed_at },
        Err(observed_at) => AccountEquity::Stale { observed_at },
    }
}

/// 모의: 가상 현금 + 보유 평가(현재 가격 반영). BT 의 `cash + qty * close` 와 같다.
pub(super) fn dry_run_account_equity(
    cash_balance: u64,
    strategy_market_total: u64,
    money: WatchBotMoney,
    now: DateTime<Utc>,
) -> AccountEquity {
    let ledger = cash_balance.saturating_add(strategy_market_total);
    if ledger == 0 {
        return AccountEquity::Unknown;
    }
    AccountEquity::Confirmed { equity_display: money.to_display(ledger), observed_at: now }
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::Duration;

    fn summary(total: Option<u64>, at: Option<DateTime<Utc>>) -> GatewayBalanceSummary {
        GatewayBalanceSummary { total_eval: total, observed_at: at, ..Default::default() }
    }

    #[test]
    fn live_equity_is_converted_to_display_units() {
        let now = Utc::now();
        let s = summary(Some(1_000_000), Some(now));
        assert_eq!(live_account_equity(Some(&s), true, WatchBotMoney::KRW, now).display(), Some(1_000_000.0));
        let s = summary(Some(20_000_000), Some(now));
        assert_eq!(live_account_equity(Some(&s), true, WatchBotMoney::USD, now).display(), Some(2_000.0));
    }

    #[test]
    fn live_equity_unknown_or_stale_is_not_confirmed() {
        let now = Utc::now();
        assert_eq!(live_account_equity(None, false, WatchBotMoney::KRW, now), AccountEquity::Unknown);
        assert_eq!(live_account_equity(Some(&summary(None, Some(now))), true, WatchBotMoney::USD, now), AccountEquity::Unknown);
        let old = now - Duration::seconds(WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS + 1);
        assert!(matches!(live_account_equity(Some(&summary(Some(5), Some(old))), true, WatchBotMoney::KRW, now), AccountEquity::Stale { .. }));
        let edge = now - Duration::seconds(WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS);
        assert!(live_account_equity(Some(&summary(Some(5), Some(edge))), true, WatchBotMoney::KRW, now).is_confirmed());
        let future = now + Duration::seconds(FUTURE_DRIFT_SECS + 5);
        assert!(matches!(live_account_equity(Some(&summary(Some(5), Some(future))), true, WatchBotMoney::KRW, now), AccountEquity::Stale { .. }));
        assert!(matches!(live_account_equity(Some(&summary(Some(5), None)), true, WatchBotMoney::KRW, now), AccountEquity::Stale { observed_at: None }));
    }

    #[test]
    fn dry_run_equity_is_cash_plus_market_in_display_units() {
        let now = Utc::now();
        assert_eq!(dry_run_account_equity(5_000_000, 5_000_000, WatchBotMoney::USD, now).display(), Some(1_000.0));
        assert_eq!(dry_run_account_equity(0, 0, WatchBotMoney::KRW, now), AccountEquity::Unknown);
    }
}
