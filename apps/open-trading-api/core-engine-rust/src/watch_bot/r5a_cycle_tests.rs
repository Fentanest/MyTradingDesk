//! WTS #140 R5a r2: real `evaluate_job_once` cycles proving the `evaluation.rs` wiring of the
//! YAML-only portfolio limits (cash reserve, max open positions, `atr_risk` → `volatility_target`).
//! Local mock gateway only — no broker request is sent. The live-mode unconfirmed-equity cycle
//! lives in `equity_pct_cycle_tests.rs` next to the harness it reuses.
use super::super::*;
use super::tests::{instant, root};
use axum::{Json, Router};
use serde_json::{json, Value};

pub(super) const CODES: [&str; 3] = ["005930", "000660", "035420"];

/// `[high, low, close]` bars; the k-th newest weekday up to 2026-11-11 takes `bars[len-1-k]`,
/// older weekdays stay flat at the first close (a flat prefix keeps Wilder ATR exact).
fn bar_for(bars: &[[f64; 3]], newest_first_index: usize) -> [f64; 3] {
    if newest_first_index < bars.len() {
        bars[bars.len() - 1 - newest_first_index]
    } else {
        [bars[0][2]; 3]
    }
}

fn weekdays_newest_first() -> Vec<chrono::NaiveDate> {
    use chrono::Datelike;
    let mut date = chrono::NaiveDate::from_ymd_opt(2026, 11, 11).unwrap();
    let mut out = Vec::new();
    while out.len() < 60 {
        if date.weekday().num_days_from_monday() < 5 {
            out.push(date);
        }
        date -= chrono::Duration::days(1);
    }
    out
}

pub(super) struct Cycle {
    pub price: f64,
    pub bars: Vec<[f64; 3]>,
    pub holdings: Vec<(&'static str, u64)>,
}

impl Default for Cycle {
    fn default() -> Self {
        Self { price: 100.0, bars: vec![[101.0, 99.0, 100.0]], holdings: vec![], }
    }
}

pub(super) struct Out {
    pub job: WatchBotPersistedJob,
}

impl Out {
    pub fn filled(&self, code: &str) -> u64 {
        self.job.fills.iter().filter(|f| f.stock_code == code && f.side == "BUY").map(|f| f.quantity).sum()
    }
    pub fn buy_total(&self) -> u64 {
        CODES.iter().map(|c| self.filled(c)).sum()
    }
    pub fn text(&self) -> String {
        let mut parts: Vec<String> = self.job.events.iter().map(|e| e.message.clone()).collect();
        parts.extend(self.job.stocks.iter().filter_map(|r| r.last_order_message.clone()));
        parts.join(" | ")
    }
    pub fn report(&self) -> String {
        format!("rows={:?} halt={:?} fills={:?} cash={} err={:?} text={}",
            self.job.stocks.iter().map(|r| (r.code.clone(), r.last_signal_action.clone(), r.last_signal_reason.clone(), r.last_order_status.clone(), r.last_order_message.clone())).collect::<Vec<_>>(),
            self.job.runtime.buy_halt.as_ref().map(|h| h.reason.clone()),
            self.job.fills.iter().map(|f| (f.stock_code.clone(), f.side.clone(), f.quantity)).collect::<Vec<_>>(),
            self.job.performance.cash_balance, self.job.runtime.last_error, self.text())
    }
}

/// One dry-run cycle at 2026-11-12 10:05 KST. `extra` is merged over the base job value.
pub(super) async fn run(cycle: Cycle, extra: Value) -> Out {
    let at = instant("2026-11-12T01:05:30Z");
    let test_temp = root();
    let data_root = test_temp.path().to_path_buf();
    let bars = cycle.bars.clone();
    let price = cycle.price;
    let app = Router::new().fallback(move |request: axum::extract::Request| {
        let bars = bars.clone();
        async move {
            let path = request.uri().path().to_string();
            let value = if path == "/api/markets/realtime/prices" {
                json!({"quotes": CODES.iter().map(|c| json!({"code": c, "price": price,
                    "recv_ts": chrono::Utc::now().timestamp_millis()})).collect::<Vec<_>>()})
            } else if path.starts_with("/internal/candle-ingestion/history-cache/") {
                let query = reqwest::Url::parse(&format!("http://fixture{}", request.uri())).unwrap();
                let get = |k: &str| query.query_pairs().find(|(key, _)| key == k).map(|(_, v)| v.replace('-', "")).unwrap_or_default();
                let (from, to) = (get("from"), get("to"));
                let mut rows: Vec<Value> = weekdays_newest_first().into_iter().enumerate().filter_map(|(k, d)| {
                    let text = d.format("%Y%m%d").to_string();
                    let [h, l, c] = bar_for(&bars, k);
                    (from.as_str() <= text.as_str() && (to.is_empty() || text.as_str() <= to.as_str())).then(|| json!({
                        "stck_bsop_date": text, "stck_oprc": c, "stck_hgpr": h, "stck_lwpr": l, "stck_clpr": c, "acml_vol": "10"}))
                }).collect();
                rows.reverse();
                json!({"rt_cd": "0", "output2": rows})
            } else {
                json!({})
            };
            Json(value)
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
    let state = std::sync::Arc::new(crate::series_fetch::tests::n7f_test_state(&data_root, &base));
    let manager = &state.watch_bot;
    let stocks: Vec<Value> = CODES.iter().map(|c| json!({"code": c, "exchange": "kospi"})).collect();
    let rows: Vec<Value> = CODES.iter().map(|c| {
        let held = cycle.holdings.iter().find(|(code, _)| code == c).map(|(_, q)| *q).unwrap_or(0);
        if held > 0 { json!({"code": c, "strategy_qty": held, "strategy_cost_amount": held * 100,
            "strategy_avg_entry_price": 100.0}) } else { json!({"code": c}) }
    }).collect();
    let mut value = json!({
        "config": {"id": "r5a-cycle", "name": "r5a", "strategy_name": "r5a", "strategy_kind": "graph", "enabled": true,
            "dry_run": true, "execution_provider": "ls", "market_session": "J", "signal_timeframe": "1d",
            "allow_overnight": true, "cooldown_seconds": 0, "commission_rate_pct": 0.0, "tax_rate_pct": 0.0,
            "stocks": stocks, "quantity_per_trade": 40_000,
            "builder_state": {"risk": {}, "algorithm": {"graph": {"entryTrigger": "bar_close", "nodes": [
                {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                {"id": "buy", "kind": "action", "data": {"action": "buy"}}],
                "edges": [{"source": "trigger", "target": "buy"}]}}}},
        "stocks": rows,
        "performance": {"initial_capital": 10_000_000u64, "current_equity": 10_000_000u64, "cash_balance": 10_000_000u64}
    });
    merge(&mut value, extra);
    let mut job: WatchBotPersistedJob = serde_json::from_value(value).unwrap();
    // Held rows need a matching ledger fill so the position is the strategy's own.
    for (code, qty) in &cycle.holdings {
        job.fills.push(serde_json::from_value(json!({"id": format!("held-{code}"), "timestamp": chrono::Utc::now().to_rfc3339(),
            "stock_code": code, "side": "BUY", "quantity": qty, "submitted_quantity": qty, "price": 100,
            "gross_amount": qty * 100, "net_amount": qty * 100, "remaining_quantity": 0, "reconciliation_status": "filled"})).unwrap());
    }
    let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
    let mut workspace = empty_workspace("fixture", "prod", kind);
    workspace.kill_switch = false;
    workspace.jobs.push(job);
    super::tests::install_fixture_workspace(manager, workspace).await;
    super::super::history::TEST_CANDLE_NOW
        .scope(at, manager.evaluate_job_once(state.clone(), "fixture", "prod", kind, "r5a-cycle"))
        .await
        .unwrap();
    let job = manager.workspace_snapshot("fixture", "prod", kind).await.jobs[0].clone();
    server.abort();
    Out { job }
}

fn merge(base: &mut Value, extra: Value) {
    match (base, extra) {
        (Value::Object(b), Value::Object(e)) => {
            for (k, v) in e {
                merge(b.entry(k).or_insert(Value::Null), v);
            }
        }
        (b, e) => *b = e,
    }
}

fn risk(extra: Value) -> Value {
    json!({"config": {"builder_state": {"risk": extra}}})
}

// (a) YAML-only `min_cash_reserve_pct`: same-cycle multi-symbol buys draw down one pre-reserved
// balance, so the cash left is never below the reserve; at/below the reserve every BUY is blocked.
#[tokio::test]
async fn cycle_a_yaml_min_cash_reserve_holds_across_symbols_and_blocks_at_the_reserve() {
    let out = run(Cycle::default(), risk(json!({"minCashReservePct": 10}))).await;
    let reserve = 1_000_000;
    assert!(out.buy_total() > 0, "buys happen above the reserve: {}", out.report());
    assert!(out.job.performance.cash_balance >= reserve, "{}", out.report());
    assert!(out.buy_total() * 100 <= 10_000_000 - reserve, "{}", out.report());
    let control = run(Cycle::default(), json!({})).await;
    assert!(control.job.performance.cash_balance < reserve, "no YAML reserve spends past it: {}", control.report());

    let at_reserve = json!({"config": {"builder_state": {"risk": {"minCashReservePct": 10}}},
        "performance": {"cash_balance": 1_000_000u64}});
    let blocked = run(Cycle::default(), at_reserve).await;
    assert_eq!(blocked.buy_total(), 0, "{}", blocked.report());
    assert!(blocked.text().contains("현금 유보"), "{}", blocked.report());
}

fn atr_job_extra() -> Value {
    let extra = json!({"config": {"quantity_per_trade": null,
        "builder_state": {
            "positionSizing": {"enabled": true, "basis": "atr_risk", "value": 1, "atrPeriod": 3, "atrMultiplier": 2},
            "risk": {"volatilityTarget": {"enabled": true, "targetAnnualPct": 15, "lookbackBars": 3, "maxScale": 1}}}}});
    extra
}

fn candles_of(bars: &[[f64; 3]]) -> Vec<crate::candle::Candle> {
    let flat = bars[0][2];
    std::iter::repeat([flat; 3]).take(6).chain(bars.iter().copied()).enumerate()
        .map(|(i, [h, l, c])| crate::candle::Candle::new(i as i64 * 86_400, c, h, l, c, 1.0)).collect()
}

// (c) YAML `atr_risk` + YAML `volatility_target`: exact quantity, forming bar excluded (B3), and
// an unusable ATR blocks the BUY with the real reason (N3).
#[tokio::test]
async fn cycle_c_yaml_atr_risk_then_volatility_target_uses_closed_bars_only() {
    use super::super::portfolio_risk::{atr_risk_quantity, volatility_target_quantity, MinuteSessionSpan};
    let bars = vec![[101.0, 99.0, 100.0], [104.0, 98.0, 103.0], [105.0, 97.0, 99.0], [108.0, 99.0, 106.0],
        [107.0, 95.0, 98.0], [110.0, 99.0, 107.0]];
    let candles = candles_of(&bars);
    let base = atr_risk_quantity(&candles, 10_000_000, 1.0, 3, 2.0, WatchBotMoney::KRW).unwrap();
    let expected = volatility_target_quantity(&candles, base, "1d", 15.0, 3, 1.0, MinuteSessionSpan::Regular).unwrap().quantity;
    assert!(expected > 0 && expected < base, "scenario must exercise the volatility scale: {base} -> {expected}");

    let closed = run(Cycle { bars: bars.clone(), ..Cycle::default() }, atr_job_extra()).await;
    assert_eq!(closed.filled("005930"), expected, "{}", closed.report());
    // B3: the sizing slice is confirmed bars only — an extreme forming bar never reaches the formulas.
    let mut with_forming = bars.clone();
    with_forming.push([160.0, 100.0, 160.0]);
    let forming = candles_of(&with_forming);
    let polluted = atr_risk_quantity(&forming, 10_000_000, 1.0, 3, 2.0, WatchBotMoney::KRW).unwrap();
    assert_ne!(polluted, base, "the extreme bar would change the ATR quantity if it leaked in");
    let sliced = super::super::portfolio_risk::closed_sizing_candles(&forming, candles.len());
    assert_eq!(atr_risk_quantity(sliced, 10_000_000, 1.0, 3, 2.0, WatchBotMoney::KRW).unwrap(), base);
    assert_eq!(volatility_target_quantity(sliced, base, "1d", 15.0, 3, 1.0, MinuteSessionSpan::Regular).unwrap().quantity, expected);
    assert_eq!(super::super::portfolio_risk::closed_sizing_candles(&forming, 99).len(), forming.len(), "closed_count is clamped");

    let flat = vec![[100.0, 100.0, 100.0]];
    let reason = atr_risk_quantity(&candles_of(&flat), 10_000_000, 1.0, 3, 2.0, WatchBotMoney::KRW).unwrap_err();
    let blocked = run(Cycle { bars: flat, ..Cycle::default() }, atr_job_extra()).await;
    assert_eq!(blocked.buy_total(), 0, "{}", blocked.report());
    assert!(blocked.text().contains(&reason), "real ATR reason surfaces ({reason}): {}", blocked.report());
    assert!(!blocked.text().contains("사용가능 예수금 기준으로 매수 수량을 배정할 수 없습니다"), "{}", blocked.report());
}

fn pending_buy(code: &str) -> Value {
    json!({"id": format!("pending-{code}"), "timestamp": chrono::Utc::now().to_rfc3339(), "stock_code": code,
        "side": "BUY", "dry_run": false, "client_intent_id": format!("intent-{code}"), "order_id": "9990001",
        "submitted_quantity": 50, "quantity": 0, "price": 100, "remaining_quantity": 50, "reconciliation_status": "accepted"})
}

// (d) YAML-only `max_open_positions`: full book blocks new symbols; a pending unfilled BUY holds a
// slot (N7); the cycle-start count is conservative — a same-cycle SELL frees no slot (N1).
#[tokio::test]
async fn cycle_d_yaml_max_open_positions_counts_holdings_and_pending_buys() {
    let limit = risk(json!({"maxOpenPositions": 1}));
    let control = run(Cycle::default(), limit.clone()).await;
    let opened: Vec<_> = CODES.iter().filter(|c| control.filled(c) > 0).collect();
    assert_eq!(opened.len(), 1, "exactly one new symbol fits: {}", control.report());

    let held = run(Cycle { holdings: vec![("005930", 100)], ..Cycle::default() }, limit.clone()).await;
    assert_eq!(held.filled("000660") + held.filled("035420"), 0, "full book blocks new symbols: {}", held.report());

    let mut with_pending = limit.clone();
    merge(&mut with_pending, json!({"fills": [pending_buy("000660")]}));
    let pending = run(Cycle::default(), with_pending).await;
    assert_eq!(pending.filled("005930") + pending.filled("035420"), 0,
        "a pending unfilled BUY holds the only slot: {}", pending.report());

    // N1: the protective SELL of the held symbol fills this cycle, yet WTS keeps the cycle-start count.
    let mut sell_first = limit;
    merge(&mut sell_first, json!({"config": {"protective_stop_price": 105.0}}));
    let same_cycle = run(Cycle { holdings: vec![("005930", 100)], ..Cycle::default() }, sell_first).await;
    assert!(same_cycle.job.fills.iter().any(|f| f.stock_code == "005930" && f.side == "SELL"), "{}", same_cycle.report());
    assert_eq!(same_cycle.filled("000660") + same_cycle.filled("035420"), 0,
        "same-cycle SELL frees no slot until the next cycle: {}", same_cycle.report());
}

/// P1-21: RiskPct sizing uses ATR(atr_period) × multiplier × money.scale as 1R
/// when `risk.stop_loss.basis: atr` is configured, and fails closed to 0 shares
/// when ATR is unusable (zero / insufficient bars).
#[tokio::test]
async fn cycle_p1_21_risk_pct_uses_atr_stop_one_r_and_fails_closed() {
    use super::super::portfolio_risk::atr_risk_quantity;
    let bars = vec![[101.0, 99.0, 100.0], [101.0, 99.0, 100.0], [101.0, 99.0, 100.0]];
    let candles = candles_of(&bars);
    let expected = atr_risk_quantity(&candles, 10_000_000, 0.5, 3, 2.0, WatchBotMoney::KRW).unwrap();
    assert!(expected > 0, "scenario must produce a positive ATR 1R size");
    // YAML/builder PositionSizingRule::RiskPct + YAML stop_loss basis atr.
    let yaml_sizing = json!({"config": {"quantity_per_trade": null, "builder_state": {
        "positionSizing": {"enabled": true, "basis": "risk_pct", "value": 0.5},
        "risk": {"stopLoss": {"enabled": true, "basis": "atr", "atrPeriod": 3, "atrMultiplier": 2}}
    }}});
    let out = run(Cycle { bars: bars.clone(), ..Cycle::default() }, yaml_sizing.clone()).await;
    assert_eq!(out.filled("005930"), expected, "{}", out.report());
    assert_eq!(out.filled("000660"), expected, "{}", out.report());

    // Job-level buy_sizing_basis = risk_per_trade_pct with risk_stop_loss_pct omitted.
    let job_sizing = json!({"config": {
        "quantity_per_trade": null,
        "buy_sizing_basis": "risk_per_trade_pct",
        "buy_sizing_value": 0.5,
        "builder_state": {
            "risk": {"stopLoss": {"enabled": true, "basis": "atr", "atrPeriod": 3, "atrMultiplier": 2}}
        }
    }});
    let out = run(Cycle { bars: bars.clone(), ..Cycle::default() }, job_sizing).await;
    assert_eq!(out.filled("005930"), expected, "{}", out.report());

    // ATR = 0 (flat bars) fails closed to 0 shares.
    let flat = vec![[100.0, 100.0, 100.0]];
    let out = run(Cycle { bars: flat, ..Cycle::default() }, yaml_sizing.clone()).await;
    assert_eq!(out.buy_total(), 0, "ATR=0 must stay 0 shares: {}", out.report());

    // Insufficient bars for the ATR period fail closed to 0 shares.
    let mut too_long = yaml_sizing;
    too_long["config"]["builder_state"]["risk"]["stopLoss"]["atrPeriod"] = json!(1000);
    let out = run(Cycle { bars, ..Cycle::default() }, too_long).await;
    assert_eq!(out.buy_total(), 0, "insufficient ATR bars must stay 0 shares: {}", out.report());
}
