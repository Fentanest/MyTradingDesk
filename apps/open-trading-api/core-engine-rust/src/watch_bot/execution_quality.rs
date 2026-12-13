//! Order execution-quality helpers (개선계획 테마 B): KRX price-tick (호가 단위)
//! rounding and slippage-capped marketable-limit pricing. Pure + unit-tested so
//! the live order path can opt into limit orders without market-order slippage.
//!
//! Previously every watch-bot order was a market order (`ord_dvsn "01"`, price 0
//! for KIS; `order_type "market"` for the gateway brokers), which gets a poor
//! fill in thin order books. A "marketable limit" prices the order *through* the
//! market by at most `cap_pct` so it still fills promptly but can never fill
//! worse than that cap.

use super::GatewayOrderbook;

const LIVE_ORDERBOOK_MAX_AGE_MILLIS: i64 = 10_000;
const LIVE_ENTRY_MAX_SPREAD_PCT: f64 = 1.0;
const LIVE_ENTRY_DEPTH_LEVELS: usize = 5;

/// KRX cash-equity price tick (호가 단위) after the 2023-01-25 reform.
/// Tick widens with price band; a limit price must sit on a valid tick or the
/// broker rejects it.
pub(super) fn krx_tick_size(price: u64) -> u64 {
    match price {
        p if p < 2_000 => 1,
        p if p < 5_000 => 5,
        p if p < 20_000 => 10,
        p if p < 50_000 => 50,
        p if p < 200_000 => 100,
        p if p < 500_000 => 500,
        _ => 1_000,
    }
}

/// Price formats are adapter inputs, not separate pricing algorithms.
#[derive(Debug, Clone, Copy)]
pub(super) enum PriceTick {
    Krx,
    Fixed(u64),
}

#[derive(Debug, Clone, Copy)]
pub(super) struct PriceRules {
    pub scale: u64,
    pub tick: PriceTick,
    pub round_reference: bool,
    pub max_price: f64,
}

impl PriceRules {
    pub const KRW: Self = Self {
        scale: 1,
        tick: PriceTick::Krx,
        round_reference: true,
        max_price: u64::MAX as f64,
    };
    // Preserve the existing gateway's four-decimal boundary. The broker still
    // validates a symbol's tick; this is not a claim about every US equity tick.
    pub const USD: Self = Self {
        scale: 10_000,
        tick: PriceTick::Fixed(1),
        round_reference: false,
        max_price: 999_999_999.0,
    };
}

/// Shared cap/factor/rounding flow. Directional tick rounding preserves the
/// existing pricing convention (a tick can extend beyond the percentage cap).
pub(super) fn execution_limit_price(
    market_price: f64,
    is_buy: bool,
    cap_pct: f64,
    rules: PriceRules,
) -> f64 {
    if !market_price.is_finite() || market_price <= 0.0 {
        return 0.0;
    }
    let cap = if cap_pct.is_finite() {
        cap_pct.clamp(0.0, 100.0)
    } else {
        0.0
    };
    let factor = if is_buy {
        1.0 + cap / 100.0
    } else {
        (1.0 - cap / 100.0).max(0.0)
    };
    let reference = if rules.round_reference {
        market_price.round().max(1.0)
    } else {
        market_price
    };
    let scaled = reference * factor * rules.scale as f64;
    let raw = if rules.round_reference {
        if scaled.is_finite() && scaled.round() >= 1.0 {
            scaled.round()
        } else {
            reference
        }
    } else {
        scaled
    };
    let tick = match rules.tick {
        PriceTick::Krx => krx_tick_size(raw as u64),
        PriceTick::Fixed(tick) => tick,
    } as f64;
    let units = raw / tick;
    let rounded = if is_buy { units.ceil() } else { units.floor() };
    ((rounded * tick).max(1.0) / rules.scale as f64).min(rules.max_price)
}

#[cfg(test)]
fn marketable_limit_price(price: u64, buy: bool, cap: f64) -> u64 {
    execution_limit_price(price as f64, buy, cap, PriceRules::KRW) as u64
}

#[cfg(test)]
fn overseas_marketable_limit_price(price: f64, buy: bool, cap: f64) -> f64 {
    execution_limit_price(price, buy, cap, PriceRules::USD)
}

/// B6 — data-freshness gate. A LIVE *limit* order must price against a real
/// quote; if the quote fell back to a (possibly stale) candle close, refuse it
/// rather than resting a limit at a far-off price. Market orders still execute
/// at the live touch, and dry-run never trades real money, so both pass.
/// Returns a Korean block reason when the order must be skipped.
pub(super) fn stale_quote_block_reason(
    is_dry_run: bool,
    price_is_live: bool,
    order_is_limit: bool,
) -> Option<&'static str> {
    if is_dry_run || price_is_live || !order_is_limit {
        return None;
    }
    Some("시세 지연 · 실전 지정가 주문 건너뜀")
}

/// Match the original live-order safety boundary using the actual wire format.
pub(super) fn order_quote_block_reason(
    config: &super::WatchBotJobConfig,
    price_is_live: bool,
    order_is_limit: bool,
) -> Option<&'static str> {
    stale_quote_block_reason(config.dry_run, price_is_live, order_is_limit)
}

/// B4 — active volatility interruption gate. Only new BUYs are
/// blocked: exits must remain available to reduce risk. The Redis-backed safety
/// snapshot is mandatory for live entries, while dry-run remains deterministic
/// and independent of feed availability.
pub(super) fn entry_halt_block_reason(
    is_dry_run: bool,
    is_buy: bool,
    safety_snapshot_available: bool,
    vi_active: bool,
) -> Option<&'static str> {
    if is_dry_run || !is_buy {
        return None;
    }
    if !safety_snapshot_available {
        return Some("후보 종목의 VI 상태를 확인할 수 없어 신규 진입을 차단합니다.");
    }
    if vi_active {
        return Some("종목 VI 발동 중이라 신규 진입을 차단합니다.");
    }
    None
}

/// Live BUY liquidity gate. The requested order-routing axis must have a recent,
/// internally valid book; spread may not exceed 1%, and aggregate ask quantity
/// across the nearest five price levels must cover the order. Dry-run and SELL
/// exits bypass this gate so risk reduction never depends on book availability.
pub(super) fn entry_orderbook_block_reason(
    is_dry_run: bool,
    is_buy: bool,
    book: Option<&GatewayOrderbook>,
    expected_axis: &str,
    quantity: u64,
    now_millis: i64,
) -> Option<String> {
    if is_dry_run || !is_buy {
        return None;
    }
    let Some(book) = book else {
        return Some("실시간 호가를 조회할 수 없어 신규 진입을 차단합니다.".to_string());
    };
    if !book.present || !book.axis.eq_ignore_ascii_case(expected_axis) {
        return Some(format!(
            "주문 축({expected_axis})의 실시간 호가가 없어 신규 진입을 차단합니다."
        ));
    }
    let fresh = book.recv_ts > 0
        && now_millis
            .checked_sub(book.recv_ts)
            .is_some_and(|age| (0..=LIVE_ORDERBOOK_MAX_AGE_MILLIS).contains(&age));
    if !fresh {
        return Some("실시간 호가가 10초 신선도 범위를 벗어나 신규 진입을 차단합니다.".to_string());
    }

    let best_ask = book
        .ask_prices
        .iter()
        .copied()
        .find(|price| price.is_finite() && *price > 0.0);
    let best_bid = book
        .bid_prices
        .iter()
        .copied()
        .find(|price| price.is_finite() && *price > 0.0);
    let (Some(best_ask), Some(best_bid)) = (best_ask, best_bid) else {
        return Some("최우선 매도·매수 호가가 없어 신규 진입을 차단합니다.".to_string());
    };
    if best_ask <= best_bid {
        return Some("최우선 호가가 역전되거나 교차해 신규 진입을 차단합니다.".to_string());
    }
    let midpoint = (best_ask + best_bid) / 2.0;
    let spread_pct = (best_ask - best_bid) / midpoint * 100.0;
    if !spread_pct.is_finite() || spread_pct > LIVE_ENTRY_MAX_SPREAD_PCT {
        return Some(format!(
            "호가 스프레드가 {:.3}%로 상한 {:.3}%를 넘어 신규 진입을 차단합니다.",
            spread_pct, LIVE_ENTRY_MAX_SPREAD_PCT
        ));
    }

    let ask_depth = book
        .ask_prices
        .iter()
        .zip(&book.ask_volumes)
        .take(LIVE_ENTRY_DEPTH_LEVELS)
        .filter(|(price, volume)| price.is_finite() && **price > 0.0 && **volume > 0)
        .map(|(_, volume)| *volume as u64)
        .fold(0_u64, u64::saturating_add);
    if quantity == 0 || ask_depth < quantity {
        return Some(format!(
            "상위 {}단계 매도 잔량({}주)이 주문 수량({}주)보다 적어 신규 진입을 차단합니다.",
            LIVE_ENTRY_DEPTH_LEVELS, ask_depth, quantity
        ));
    }
    None
}

/// Overseas GSH orderbooks do not have KRX/NXT/UN venue axes. Validate the
/// shared safety properties while deliberately ignoring the domestic axis tag.
pub(super) fn overseas_entry_orderbook_block_reason(
    book: Option<&GatewayOrderbook>,
    quantity: u64,
    now_millis: i64,
) -> Option<String> {
    let Some(mut book) = book.cloned() else {
        return Some("실시간 미장 호가를 조회할 수 없어 신규 진입을 차단합니다.".to_string());
    };
    // Reuse the mature spread/depth/freshness checks with a synthetic expected
    // axis. No market data is changed; only the inapplicable domestic label is
    // normalized for this pure validation call.
    if book.axis.trim().is_empty() {
        book.axis = "overseas".to_string();
    }
    let expected = book.axis.clone();
    entry_orderbook_block_reason(false, true, Some(&book), &expected, quantity, now_millis)
}

/// The current watch-bot account/candle/order path is domestic-only. Codes that
/// are explicitly tagged with a US venue, or cannot be represented as a Korean
/// six-character equity code, must not reach domestic KIS/gateway order submission.
pub(super) fn domestic_watch_stock_supported(
    code: &str,
    exchange: &str,
    exchange_name: &str,
) -> bool {
    let exchange = exchange.trim().to_ascii_lowercase();
    let exchange_name = exchange_name.trim().to_ascii_lowercase();
    if matches!(
        exchange.as_str(),
        "nas" | "nasd" | "nasdaq" | "nys" | "nyse" | "ams" | "amex" | "arca" | "us"
    ) || matches!(
        exchange_name.as_str(),
        "nasdaq" | "nyse" | "amex" | "arca" | "us"
    ) {
        return false;
    }
    let code = code.trim().to_ascii_uppercase();
    crate::domestic_stock_code::is_short_code(code.strip_prefix('A').unwrap_or(&code))
}

/// D2 — job-level absolute protective stop/take-profit. Returns a force-exit
/// reason when a held position's market price breaches the configured stop (≤) or
/// target (≥). Populated e.g. from a 2999 report's `stop_loss`/`price_target` so
/// the report's risk plan is enforced automatically regardless of the strategy.
pub(super) fn protective_exit_reason(
    holding_qty: u64,
    market_price: f64,
    stop_price: Option<f64>,
    take_profit_price: Option<f64>,
) -> Option<&'static str> {
    // Keep this protection-only call free of a force clock: its existing caller
    // owns freshness and FORCE_SELL precedence.
    crate::graph_runtime::risk_policy::EffectiveRiskPolicy {
        protective_stop_price: stop_price,
        protective_take_profit_price: take_profit_price,
        ..Default::default()
    }
    .priority_exit(holding_qty.min(i64::MAX as u64) as i64, market_price, None)
}

/// Which absolute protective price was breached. A stop is a hard risk exit; a
/// target (take-profit) is not, so it keeps cooldown and manual approval.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum ProtectiveExitKind {
    Stop,
    TakeProfit,
}

/// `protective_exit_reason` plus the breached kind. The stop is evaluated alone
/// first, mirroring the shared policy's stop-before-target precedence.
pub(super) fn protective_exit(
    holding_qty: u64,
    market_price: f64,
    stop_price: Option<f64>,
    take_profit_price: Option<f64>,
) -> Option<(&'static str, ProtectiveExitKind)> {
    let reason = protective_exit_reason(holding_qty, market_price, stop_price, take_profit_price)?;
    let kind = if protective_exit_reason(holding_qty, market_price, stop_price, None).is_some() {
        ProtectiveExitKind::Stop
    } else {
        ProtectiveExitKind::TakeProfit
    };
    Some((reason, kind))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn protective_exit_fires_on_stop_and_target() {
        // Stop at 9,000: price 8,900 ≤ stop → exit.
        assert_eq!(
            protective_exit_reason(10, 8_900.0, Some(9_000.0), Some(12_000.0)),
            Some("보호 손절가 도달")
        );
        // Target at 12,000: price 12,100 ≥ target → exit.
        assert_eq!(
            protective_exit_reason(10, 12_100.0, Some(9_000.0), Some(12_000.0)),
            Some("보호 익절가 도달")
        );
        // In between → hold.
        assert_eq!(
            protective_exit_reason(10, 10_000.0, Some(9_000.0), Some(12_000.0)),
            None
        );
        // Not held / no levels / zero price → no exit.
        assert_eq!(
            protective_exit_reason(0, 8_000.0, Some(9_000.0), None),
            None
        );
        assert_eq!(protective_exit_reason(10, 8_000.0, None, None), None);
        assert_eq!(protective_exit_reason(10, 0.0, Some(9_000.0), None), None);
    }

    #[test]
    fn freshness_gate_blocks_only_stale_live_limit_orders() {
        // Stale-priced live limit → blocked.
        assert!(stale_quote_block_reason(false, false, true).is_some());
        // Live quote → allowed.
        assert!(stale_quote_block_reason(false, true, true).is_none());
        // Market order tolerates a stale reference (executes at the live touch).
        assert!(stale_quote_block_reason(false, false, false).is_none());
        // Dry-run never blocks (no real money).
        assert!(stale_quote_block_reason(true, false, true).is_none());
    }

    #[test]
    fn degate_wire_order_format_keeps_original_live_limit_quote_boundary() {
        use super::super::{execution_policy, WatchBotMoney};
        for (money, requested, dry, live, wire_limit, wire_price, blocked) in [
            (WatchBotMoney::USD, None, false, false, true, 10.05, true),
            (WatchBotMoney::KRW, None, false, false, false, 0.0, false),
            (WatchBotMoney::USD, None, true, false, true, 10.05, false),
            (WatchBotMoney::USD, None, false, true, true, 10.05, false),
            (WatchBotMoney::USD, Some("limit"), false, false, true, 10.05, true),
        ] {
            let config: super::super::WatchBotJobConfig = serde_json::from_value(serde_json::json!({
                "id":"boundary", "name":"boundary", "strategy_name":"fixture",
                "dry_run":dry, "order_price_type":requested
            })).unwrap();
            let submission = execution_policy::OrderSubmission::build(
                execution_policy::execution_capabilities("ls", money), requested, 10.0, true, 0.5
            ).unwrap();
            assert_eq!(submission.is_limit(), wire_limit);
            assert_eq!(submission.order_type(), if wire_limit { "limit" } else { "market" });
            assert!((submission.price - wire_price).abs() < 1e-9);
            assert_eq!(
                order_quote_block_reason(&config, live, submission.is_limit()),
                if blocked { Some("시세 지연 · 실전 지정가 주문 건너뜀") } else { None }
            );
        }
    }

    #[test]
    fn entry_halt_gate_blocks_only_live_buys() {
        assert!(entry_halt_block_reason(false, true, false, false).is_some());
        assert!(entry_halt_block_reason(false, true, true, true).is_some());
        assert!(entry_halt_block_reason(false, true, true, false).is_none());
        assert!(entry_halt_block_reason(false, false, false, true).is_none());
        assert!(entry_halt_block_reason(true, true, false, true).is_none());
    }

    fn orderbook(axis: &str, recv_ts: i64) -> GatewayOrderbook {
        GatewayOrderbook {
            stock_code: "005930".to_string(),
            ask_prices: vec![70_100.0, 70_200.0, 70_300.0, 70_400.0, 70_500.0],
            ask_volumes: vec![10, 20, 30, 40, 50],
            bid_prices: vec![70_000.0, 69_900.0],
            recv_ts,
            present: true,
            axis: axis.to_string(),
        }
    }

    #[test]
    fn entry_orderbook_gate_checks_axis_freshness_spread_and_depth() {
        let now = 1_800_000_000_000_i64;
        let healthy = orderbook("nxt", now - 1_000);
        assert!(
            entry_orderbook_block_reason(false, true, Some(&healthy), "nxt", 100, now).is_none()
        );

        let wrong_axis = orderbook("krx", now - 1_000);
        assert!(
            entry_orderbook_block_reason(false, true, Some(&wrong_axis), "nxt", 1, now).is_some()
        );
        let stale = orderbook("nxt", now - 10_001);
        assert!(entry_orderbook_block_reason(false, true, Some(&stale), "nxt", 1, now).is_some());

        let mut wide = orderbook("nxt", now - 1_000);
        wide.ask_prices[0] = 71_000.0;
        assert!(entry_orderbook_block_reason(false, true, Some(&wide), "nxt", 1, now).is_some());
        assert!(
            entry_orderbook_block_reason(false, true, Some(&healthy), "nxt", 151, now).is_some()
        );
        assert!(entry_orderbook_block_reason(false, true, None, "nxt", 1, now).is_some());
    }

    #[test]
    fn entry_orderbook_gate_never_blocks_dry_run_or_sell_exit() {
        let now = 1_800_000_000_000_i64;
        assert!(entry_orderbook_block_reason(true, true, None, "krx", 10, now).is_none());
        assert!(entry_orderbook_block_reason(false, false, None, "krx", 10, now).is_none());
    }

    #[test]
    fn domestic_watch_stock_gate_rejects_overseas_symbols() {
        assert!(domestic_watch_stock_supported("005930", "kospi", "KOSPI"));
        assert!(domestic_watch_stock_supported("A005930", "", ""));
        assert!(!domestic_watch_stock_supported("AAPL", "nas", "NASDAQ"));
        assert!(!domestic_watch_stock_supported("AAPL", "", ""));
        assert!(!domestic_watch_stock_supported("AAPL", "kospi", "KOSPI"));
    }

    #[test]
    fn tick_size_matches_krx_bands() {
        assert_eq!(krx_tick_size(1_999), 1);
        assert_eq!(krx_tick_size(2_000), 5);
        assert_eq!(krx_tick_size(4_999), 5);
        assert_eq!(krx_tick_size(5_000), 10);
        assert_eq!(krx_tick_size(19_999), 10);
        assert_eq!(krx_tick_size(20_000), 50);
        assert_eq!(krx_tick_size(49_999), 50);
        assert_eq!(krx_tick_size(50_000), 100);
        assert_eq!(krx_tick_size(199_999), 100);
        assert_eq!(krx_tick_size(200_000), 500);
        assert_eq!(krx_tick_size(499_999), 500);
        assert_eq!(krx_tick_size(500_000), 1_000);
    }

    #[test]
    fn round_to_tick_ceils_and_floors() {
        // 50,123 → tick 100: up 50,200 / down 50,100.
        assert_eq!(marketable_limit_price(50_123, true, 0.0), 50_200);
        assert_eq!(marketable_limit_price(50_123, false, 0.0), 50_100);
        // On-tick value is unchanged either way.
        assert_eq!(marketable_limit_price(50_000, true, 0.0), 50_000);
        assert_eq!(marketable_limit_price(50_000, false, 0.0), 50_000);
        // Sub-2,000 has a 1원 tick → unchanged.
        assert_eq!(marketable_limit_price(1_234, true, 0.0), 1_234);
    }

    #[test]
    fn marketable_limit_caps_buy_above_and_sell_below() {
        // BUY 50,000 + 1% = 50,500 (on tick 100).
        assert_eq!(marketable_limit_price(50_000, true, 1.0), 50_500);
        // SELL 50,000 - 1% = 49,500 (tick 50 in 20k–50k band).
        assert_eq!(marketable_limit_price(50_000, false, 1.0), 49_500);
        // BUY with a fractional cap rounds UP to the next valid tick.
        // 50,000 + 0.3% = 50,150 → ceil tick100 → 50,200.
        assert_eq!(marketable_limit_price(50_000, true, 0.3), 50_200);
        // SELL with a fractional cap rounds DOWN. 50,000 - 0.3% = 49,850 → tick50.
        assert_eq!(marketable_limit_price(50_000, false, 0.3), 49_850);
    }

    #[test]
    fn marketable_limit_zero_cap_prices_at_market() {
        assert_eq!(marketable_limit_price(12_345, true, 0.0), 12_350); // ceil tick10
        assert_eq!(marketable_limit_price(12_345, false, 0.0), 12_340); // floor tick10
        assert_eq!(marketable_limit_price(0, true, 1.0), 0);
    }

    #[test]
    fn overseas_marketable_limit_keeps_decimal_prices_and_directional_cap() {
        assert!((overseas_marketable_limit_price(12.3456, true, 0.5) - 12.4074).abs() < 1e-9);
        assert!((overseas_marketable_limit_price(12.3456, false, 0.5) - 12.2838).abs() < 1e-9);
        assert_eq!(overseas_marketable_limit_price(f64::NAN, true, 1.0), 0.0);
    }

    #[test]
    fn overseas_orderbook_gate_does_not_require_a_domestic_axis() {
        let now = 1_785_000_000_000;
        let book = GatewayOrderbook {
            present: true,
            axis: String::new(),
            recv_ts: now - 1_000,
            ask_prices: vec![100.1],
            bid_prices: vec![100.0],
            ask_volumes: vec![10],
            ..GatewayOrderbook::default()
        };
        assert!(overseas_entry_orderbook_block_reason(Some(&book), 5, now).is_none());
        assert!(overseas_entry_orderbook_block_reason(Some(&book), 11, now).is_some());
    }
}
