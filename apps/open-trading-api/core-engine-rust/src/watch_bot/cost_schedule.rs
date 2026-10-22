//! AU-W-COST — watch-bot execution costs.
//!
//! Precedence: a value the user entered on the job > the gateway's order
//! schedule for the executing broker (`GET /api/portfolio/pricing/order-schedule`),
//! which already applies that broker's portfolio account settings (account
//! type, user rates) over the observed broker rate over the official default
//! of `contracts/cost-pricing-defaults.json`, and classifies the symbol from
//! the shared masters. The core never re-derives rows or forms an account_ref.
//!
//! Each charge is computed with the gateway's arithmetic — exact decimals,
//! the row's min/max/cap and its rounding mode/increment per component — so a
//! fill matches the portfolio projection to the won/cent.
//!
//! Unknown is never 0: an unread schedule, an unclassified symbol or an
//! unpublished row leaves the component `None`. New buys are held; sells and
//! exits continue and record that component as unknown. KR ETF/ETN fund income
//! tax is unknown as in the gateway (`partial`): the buy is allowed on a known
//! commission and the sell records its tax as unknown.

use std::collections::HashMap;
use std::sync::Arc;

use serde::Deserialize;

use super::JobExecutionCostSettings;

#[derive(Debug, Clone, Default, Deserialize, PartialEq)]
pub(super) struct ChargeFields {
    #[serde(default)]
    notional_rate: Option<String>,
    #[serde(default)]
    per_share: Option<String>,
    #[serde(default)]
    fixed: Option<String>,
    #[serde(default)]
    min: Option<String>,
    #[serde(default)]
    max: Option<String>,
    #[serde(default)]
    cap: Option<String>,
    #[serde(default)]
    rules: Option<Vec<ConditionalRule>>,
    #[serde(default)]
    rounding_mode: String,
    #[serde(default)]
    rounding_increment: String,
    #[serde(default)]
    calculation_order: Vec<String>,
}

#[derive(Debug, Clone, Default, Deserialize, PartialEq)]
struct ConditionalRule {
    #[serde(default)]
    when: Option<RulePredicate>,
    #[serde(default)]
    otherwise: bool,
    #[serde(default)]
    charge: RuleCharge,
}

#[derive(Debug, Clone, Default, Deserialize, PartialEq)]
struct RulePredicate {
    notional_lte: String,
}

#[derive(Debug, Clone, Default, Deserialize, PartialEq)]
struct RuleCharge {
    #[serde(default)]
    notional_rate: Option<String>,
    #[serde(default)]
    fixed: Option<String>,
}

#[derive(Debug, Clone, Deserialize)]
struct ScheduledCharge {
    #[serde(default)]
    status: String,
    #[serde(default)]
    charge: Option<ChargeFields>,
}

#[derive(Debug, Clone, Deserialize)]
struct OrderSchedule {
    #[serde(default)]
    commission: HashMap<String, ScheduledCharge>,
    #[serde(default)]
    sell_status: String,
    #[serde(default)]
    sell_charges: Vec<ScheduledCharge>,
}

#[derive(Debug, Clone, Deserialize)]
struct ScheduleItem {
    symbol: String,
    #[serde(default)]
    instrument_type: String,
    #[serde(default)]
    schedule: Option<OrderSchedule>,
}

#[derive(Debug, Clone, Deserialize)]
pub(super) struct OrderScheduleData {
    /// latest | previous | saved_settings | official_default (gateway basis).
    #[serde(default)]
    pub(super) basis: String,
    #[serde(default)]
    items: Vec<ScheduleItem>,
}

#[derive(Debug, Clone, Deserialize)]
pub(super) struct OrderScheduleResponse {
    pub(super) data: OrderScheduleData,
}

impl OrderScheduleResponse {
    pub(super) fn extend(&mut self, other: OrderScheduleResponse) {
        self.data.items.extend(other.data.items);
    }
}

// ---------------------------------------------------------------------------
// Exact decimal arithmetic (the gateway uses math/big.Rat).

#[derive(Debug, Clone, Copy)]
struct Q {
    n: i128,
    d: i128,
}

fn gcd(mut a: i128, mut b: i128) -> i128 {
    while b != 0 {
        (a, b) = (b, a % b);
    }
    a.abs().max(1)
}

impl Q {
    fn new(n: i128, d: i128) -> Self {
        let g = gcd(n, d);
        Q { n: n / g, d: d / g }
    }
    fn parse(text: &str) -> Option<Q> {
        let text = text.trim();
        let (whole, frac) = text.split_once('.').unwrap_or((text, ""));
        if whole.is_empty() && frac.is_empty()
            || !whole.bytes().all(|b| b.is_ascii_digit())
            || !frac.bytes().all(|b| b.is_ascii_digit())
            || frac.len() > 18
        {
            return None;
        }
        let d = 10i128.checked_pow(frac.len() as u32)?;
        let n = format!("{whole}{frac}").parse::<i128>().ok()?;
        Some(Q::new(n, d))
    }
    fn mul(self, other: Q) -> Q {
        let a = Q::new(self.n, other.d);
        let b = Q::new(other.n, self.d);
        Q::new(a.n * b.n, a.d * b.d)
    }
    fn le(self, other: Q) -> bool {
        self.n * other.d <= other.n * self.d
    }
    fn round_to(self, increment: Q, mode: &str) -> Q {
        let units = Q::new(self.n * increment.d, self.d * increment.n);
        let floor = units.n.div_euclid(units.d);
        let remainder = units.n.rem_euclid(units.d);
        let whole = match mode {
            "up" if remainder != 0 => floor + 1,
            "half_up" if 2 * remainder >= units.d => floor + 1,
            _ => floor,
        };
        Q::new(whole * increment.n, increment.d)
    }
}

/// `pricing.calculateCharge`: base form, then min/max/cap/round in the row's order.
fn charge_amount(fields: &ChargeFields, notional: Q, quantity: Q) -> Option<Q> {
    let mut amount = if let Some(rate) = fields.notional_rate.as_deref() {
        notional.mul(Q::parse(rate)?)
    } else if let Some(per_share) = fields.per_share.as_deref() {
        quantity.mul(Q::parse(per_share)?)
    } else if let Some(fixed) = fields.fixed.as_deref() {
        Q::parse(fixed)?
    } else if let Some(rules) = fields.rules.as_ref() {
        let rule = rules.iter().find(|rule| match &rule.when {
            Some(when) => Q::parse(&when.notional_lte).is_some_and(|limit| notional.le(limit)),
            None => rule.otherwise,
        })?;
        match (&rule.charge.fixed, &rule.charge.notional_rate) {
            (Some(fixed), _) => Q::parse(fixed)?,
            (None, Some(rate)) => notional.mul(Q::parse(rate)?),
            (None, None) => return None,
        }
    } else {
        return None;
    };
    for operation in &fields.calculation_order {
        match operation.as_str() {
            "min" => {
                if let Some(min) = fields.min.as_deref().and_then(Q::parse) {
                    if amount.le(min) {
                        amount = min;
                    }
                }
            }
            "max" | "cap" => {
                let bound = if operation == "max" { &fields.max } else { &fields.cap };
                if let Some(bound) = bound.as_deref().and_then(Q::parse) {
                    if bound.le(amount) {
                        amount = bound;
                    }
                }
            }
            "round" => amount = amount.round_to(Q::parse(&fields.rounding_increment)?, &fields.rounding_mode),
            _ => {}
        }
    }
    Some(amount)
}

/// Sum of components in ledger units (scale per display unit); `None` if any is unknown.
pub(super) fn charges_ledger_amount(charges: &[ChargeFields], gross_ledger: u64, quantity: u64, scale: u64) -> Option<u64> {
    let scale = scale.max(1) as i128;
    let notional = Q::new(gross_ledger as i128, scale);
    let quantity = Q::new(quantity as i128, 1);
    let mut total: i128 = 0;
    for fields in charges {
        let amount = charge_amount(fields, notional, quantity)?.mul(Q::new(scale, 1));
        total += amount.n.div_euclid(amount.d);
    }
    u64::try_from(total).ok()
}

/// Notional rate in percent, for estimates (sizing, venue comparison).
pub(super) fn charges_rate_pct(charges: &[ChargeFields]) -> f64 {
    charges
        .iter()
        .filter_map(|fields| {
            fields.notional_rate.clone().or_else(|| {
                fields.rules.as_ref()?.iter().find(|rule| rule.otherwise)?.charge.notional_rate.clone()
            })
        })
        .filter_map(|rate| rate.trim().parse::<f64>().ok())
        .sum::<f64>()
        * 100.0
}

/// A user-entered percent as a charge: the KR rows round down to 1 won, the US
/// commission rows half-up and the SEC row up to 1 cent.
pub(super) fn user_pct_charge(pct: f64, us: bool, sell_charge: bool) -> ChargeFields {
    let (mode, increment) = match (us, sell_charge) {
        (false, _) => ("down", "1"),
        (true, false) => ("half_up", "0.01"),
        (true, true) => ("up", "0.01"),
    };
    ChargeFields {
        notional_rate: Some(format!("{:.12}", pct.max(0.0) / 100.0)),
        rounding_mode: mode.into(),
        rounding_increment: increment.into(),
        calculation_order: vec!["rate".into(), "round".into()],
        ..ChargeFields::default()
    }
}

// ---------------------------------------------------------------------------

/// Every sell component with its fields; a field-less `not_applicable` entry
/// (FINRA TAF for the four brokers) charges nothing; an `estimated` component
/// (decision 12: billing unconfirmed, e.g. US ETN SEC) is charged at its
/// published rate and flagged; anything else is unknown.
fn scheduled_sell_charges(schedule: &OrderSchedule) -> Option<(Vec<ChargeFields>, bool)> {
    let mut charges = Vec::new();
    let mut estimated = false;
    for component in &schedule.sell_charges {
        match (&component.charge, component.status.as_str()) {
            (Some(fields), "resolved" | "observed" | "not_applicable") => charges.push(fields.clone()),
            (Some(fields), "estimated") => {
                estimated = true;
                charges.push(fields.clone());
            }
            (None, "not_applicable") => {}
            _ => return None,
        }
    }
    Some((charges, estimated))
}

/// AU-W-COST-F3: conservative upper bound (ledger units) of cost components a
/// fill could not resolve, so realized PnL keeps only confirmed amounts while
/// the loss breakers never treat "unknown" as 0.
/// - commission: 0.5% of gross, the highest published per-order stock
///   commission among the four brokers' official tables (LS 영업점 0.48%,
///   LS·한투 미국 오프라인 0.50%).
/// - KR sell charges: 0.20% of gross (statutory KOSPI/KOSDAQ sell tax) plus
///   15.4% of a positive gain (배당소득세 14% + 지방소득세 1.4%, withheld on at
///   most the gain of a taxable ETF/ETN).
/// - US sell charges: SEC 0.00206% of gross rounded up to a cent (the four
///   brokers do not pass FINRA TAF through).
pub(super) fn unconfirmed_cost_bound(us: bool, scale: u64, gross: u64, gain: i64, fee_unknown: bool, tax_unknown: bool) -> u64 {
    let ceil = |numerator: u128, denominator: u128| numerator.div_ceil(denominator);
    let gross = u128::from(gross);
    let mut bound: u128 = 0;
    if fee_unknown {
        bound += ceil(gross * 5, 1_000);
    }
    if tax_unknown {
        if us {
            let cent = u128::from(scale / 100).max(1);
            bound += ceil(ceil(gross * 206, 10_000_000), cent).max(1) * cent;
        } else {
            bound += ceil(gross * 2, 1_000) + ceil(u128::from(gain.max(0) as u64) * 154, 1_000);
        }
    }
    u64::try_from(bound).unwrap_or(u64::MAX)
}

fn venue_axis(value: &str) -> Option<&'static str> {
    match value.trim().to_ascii_uppercase().as_str() {
        "KRX" | "J" => Some("KRX"),
        "NXT" | "NX" => Some("NXT"),
        _ => None,
    }
}

fn user_value(value: Option<f64>) -> Option<f64> {
    value.filter(|value| value.is_finite()).map(|value| value.max(0.0))
}

/// Job-level cost inputs. `for_stock` resolves one order's charges.
#[derive(Debug, Clone, Default)]
pub(super) struct JobCostPolicy {
    commission_override: Option<f64>,
    tax_override: Option<f64>,
    slippage_override: Option<f64>,
    krx_fee_bps_override: Option<f64>,
    nxt_fee_bps_override: Option<f64>,
    broker: String,
    /// None = the job's market could not be determined.
    us: Option<bool>,
    session: Option<String>,
    /// None = the gateway schedule was not read this cycle.
    schedule: Option<Arc<HashMap<String, ScheduleItem>>>,
}

impl JobCostPolicy {
    /// Test fixture: every rate user-entered (KRW).
    #[cfg(test)]
    pub(super) fn explicit(commission_pct: f64, tax_pct: f64, slippage_pct: f64) -> Self {
        Self {
            commission_override: Some(commission_pct),
            tax_override: Some(tax_pct),
            slippage_override: Some(slippage_pct),
            us: Some(false),
            ..Self::default()
        }
    }

    pub(super) fn from_job(config: &super::WatchBotJobConfig) -> Self {
        Self {
            commission_override: user_value(config.commission_rate_pct),
            tax_override: user_value(config.tax_rate_pct),
            slippage_override: user_value(config.slippage_rate_pct),
            krx_fee_bps_override: user_value(config.execution_policy.krx_fee_bps),
            nxt_fee_bps_override: user_value(config.execution_policy.nxt_fee_bps),
            broker: super::api::normalize_execution_provider(&config.execution_provider),
            us: super::resolve_job_money(&config.stocks).ok().map(|money| money.is_us()),
            session: config.market_session.clone(),
            schedule: None,
        }
    }

    pub(super) fn broker(&self) -> &str {
        &self.broker
    }

    pub(super) fn market(&self) -> Option<&'static str> {
        self.us.map(|us| if us { "us" } else { "kr" })
    }

    /// Whether the gateway schedule is needed at all (some rate not user-entered).
    pub(super) fn needs_schedule(&self) -> bool {
        self.commission_override.is_none() || self.tax_override.is_none()
    }

    /// Short fact for a held buy (commission unknown).
    pub(super) fn hold_reason(&self, code: &str) -> &'static str {
        let Some(items) = self.schedule.as_ref() else {
            return "비용표 조회 실패 · 매수 보류";
        };
        match items.get(&code.trim().to_ascii_uppercase()) {
            Some(item) if item.schedule.is_some() => "수수료 요율 없음 · 매수 보류",
            _ => "종목 분류 없음 · 매수 보류",
        }
    }

    pub(super) fn with_schedule(mut self, response: OrderScheduleResponse) -> Self {
        let items = response
            .data
            .items
            .into_iter()
            .map(|item| (item.symbol.trim().to_ascii_uppercase(), item))
            .collect::<HashMap<_, _>>();
        self.schedule = Some(Arc::new(items));
        self
    }

    /// Charges for one order of `code`. `venue` is the routed KRX/NXT venue when
    /// known; otherwise the job's session decides (UN = the higher known
    /// commission of KRX/NXT, the gateway's conservative maximum).
    pub(super) fn for_stock(&self, code: &str, venue: Option<&str>) -> JobExecutionCostSettings {
        let us = self.us.unwrap_or(false);
        let item = self
            .schedule
            .as_ref()
            .and_then(|items| items.get(&code.trim().to_ascii_uppercase()))
            .and_then(|item| item.schedule.as_ref().map(|schedule| (item, schedule)));
        let commission = match self.commission_override {
            Some(pct) if self.us.is_some() => Some(vec![user_pct_charge(pct, us, false)]),
            Some(_) => None,
            None => item.and_then(|(item, schedule)| self.scheduled_commission(item, schedule, venue)),
        };
        // A `partial` schedule (KR ETF/ETN fund income tax unknown) leaves the
        // sell charges unknown; that never blocks a buy (decision 12).
        let (sell_charges, sell_estimated) = match self.tax_override {
            Some(pct) if self.us.is_some() => (Some(vec![user_pct_charge(pct, us, true)]), false),
            Some(_) => (None, false),
            None => match item.filter(|(_, schedule)| schedule.sell_status == "available").and_then(|(_, schedule)| scheduled_sell_charges(schedule)) {
                Some((charges, estimated)) => (Some(charges), estimated),
                None => (None, false),
            },
        };
        JobExecutionCostSettings {
            commission,
            sell_charges,
            sell_estimated,
            // 10/22 decision 2: slippage applies only when the user enters it.
            slippage_rate_pct: self.slippage_override.unwrap_or(0.0),
            scale: if us { super::WatchBotMoney::USD.scale } else { super::WatchBotMoney::KRW.scale },
        }
    }

    fn scheduled_commission(&self, item: &ScheduleItem, schedule: &OrderSchedule, venue: Option<&str>) -> Option<Vec<ChargeFields>> {
        let lookup = |venue: &str| {
            schedule
                .commission
                .get(venue)
                .filter(|charge| matches!(charge.status.as_str(), "resolved" | "observed"))
                .and_then(|charge| charge.charge.clone())
        };
        if self.us == Some(true) {
            return lookup("any").map(|fields| vec![fields]);
        }
        let fund = matches!(item.instrument_type.as_str(), "ETF" | "ETN");
        let chosen = match venue.and_then(venue_axis).or_else(|| self.session.as_deref().and_then(venue_axis)) {
            Some(venue) => lookup(venue),
            None if fund => lookup("KRX"),
            None => match (lookup("KRX"), lookup("NXT")) {
                (Some(krx), Some(nxt)) => Some(
                    if charges_rate_pct(std::slice::from_ref(&nxt)) > charges_rate_pct(std::slice::from_ref(&krx)) { nxt } else { krx },
                ),
                (one, other) => one.or(other),
            },
        };
        chosen.map(|fields| vec![fields])
    }

    /// KRX/NXT commission in bp for `best_explicit` venue comparison: explicit
    /// venue bp > the job's explicit commission > the scheduled venue rate.
    pub(super) fn venue_fee_bps(&self, code: &str) -> Option<(f64, f64)> {
        let bps = |venue: &str| {
            self.for_stock(code, Some(venue))
                .commission
                .map(|charges| charges_rate_pct(&charges) * 100.0)
        };
        let krx = self.krx_fee_bps_override.or_else(|| bps("KRX"))?;
        let nxt = self.nxt_fee_bps_override.or_else(|| bps("NXT"))?;
        Some((krx, nxt))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn charge(rate: &str, mode: &str, increment: &str) -> ChargeFields {
        ChargeFields {
            notional_rate: Some(rate.into()),
            rounding_mode: mode.into(),
            rounding_increment: increment.into(),
            calculation_order: vec!["rate".into(), "round".into()],
            ..ChargeFields::default()
        }
    }

    fn schedule_json() -> OrderScheduleResponse {
        // Shape of the gateway response (handlers/pricing_order_schedule.go).
        serde_json::from_value(serde_json::json!({"data":{"items":[
            {"symbol":"005930","status":"classified","listing_board":"KOSPI","instrument_type":"stock","schedule":{
                "commission":{"KRX":{"status":"resolved","charge":{"notional_rate":"0.0001","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}},
                              "NXT":{"status":"resolved","charge":{"notional_rate":"0.000145","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}}},
                "sell_status":"available","sell_charges":[
                    {"status":"resolved","charge":{"notional_rate":"0.0015","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}},
                    {"status":"resolved","charge":{"notional_rate":"0.0005","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}}]}},
            {"symbol":"069500","status":"classified","listing_board":"KOSPI","instrument_type":"ETF","schedule":{
                "commission":{"KRX":{"status":"resolved","charge":{"notional_rate":"0.00015","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}}},
                "sell_status":"partial","sell_charges":[{"status":"not_applicable","charge":{"notional_rate":"0","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}},{"status":"unavailable"}]}},
            {"symbol":"999999","status":"unclassified","reason":"instrument_master_missing"}
        ]}})).unwrap()
    }

    fn kr_policy() -> JobCostPolicy {
        JobCostPolicy { broker: "kiwoom".into(), us: Some(false), session: Some("UN".into()), ..JobCostPolicy::default() }
            .with_schedule(schedule_json())
    }

    // Order counterexamples: account user rate from the gateway, KR ETF sell
    // (fund tax unknown), US sell rounding, explicit user 0, schedule unread.
    #[test]
    fn gateway_schedule_drives_amounts_with_component_rounding() {
        let policy = kr_policy();
        // Per-component floor: 0.15% and 0.05% of 1,234,567 won = 1,851 + 617.
        let stock = policy.for_stock("005930", Some("KRX"));
        assert_eq!(stock.fee_amount(1_234_567, 10), Some(123));
        assert_eq!(stock.sell_tax_amount(1_234_567, 10), Some(2_468));
        assert!(stock.buy_allowed());
        // UN without a routed venue: the higher of KRX/NXT.
        assert_eq!(policy.for_stock("005930", None).fee_amount(1_000_000, 1), Some(145));
        let (krx_bps, nxt_bps) = policy.venue_fee_bps("005930").unwrap();
        assert!((krx_bps - 1.0).abs() < 1e-9 && (nxt_bps - 1.45).abs() < 1e-9);
        // KR ETF: commission known, fund income tax unknown -> buy allowed (decision 12), sell tax unknown.
        let etf = policy.for_stock("069500", None);
        assert_eq!(etf.fee_amount(1_000_000, 1), Some(150));
        assert_eq!(etf.sell_tax_amount(1_000_000, 1), None);
        assert!(etf.buy_allowed());
        // Unclassified symbol and an unread schedule stay unknown.
        for costs in [policy.for_stock("999999", None), JobCostPolicy { us: Some(false), ..JobCostPolicy::default() }.for_stock("005930", None)] {
            assert_eq!((costs.fee_amount(1_000, 1), costs.sell_tax_amount(1_000, 1)), (None, None));
            assert!(!costs.buy_allowed());
        }
        assert_eq!(kr_policy().for_stock("005930", None).slippage_rate_pct, 0.0);
    }

    // Decision 12: US ETN SEC billing unconfirmed -> estimated at the published
    // rate (never exempt, never 0), the buy is not held, the sell is flagged.
    #[test]
    fn us_etn_sec_is_an_estimate_and_does_not_hold_buys() {
        let response: OrderScheduleResponse = serde_json::from_value(serde_json::json!({"data":{"items":[
            {"symbol":"FNGU","status":"classified","instrument_type":"ETN","schedule":{
                "commission":{"any":{"status":"resolved","charge":{"notional_rate":"0.001","rounding_mode":"down","rounding_increment":"0.01","calculation_order":["rate","round"]}}},
                "sell_status":"available","sell_charges":[{"status":"estimated","charge":{"notional_rate":"0.0000206","rounding_mode":"up","rounding_increment":"0.01","calculation_order":["rate","round"]}}]}}
        ]}})).unwrap();
        let policy = JobCostPolicy { broker: "toss".into(), us: Some(true), ..JobCostPolicy::default() }.with_schedule(response);
        let etn = policy.for_stock("FNGU", None);
        assert!(etn.buy_allowed() && etn.sell_estimated);
        // $1,000 sell: SEC 0.0206 rounds up to $0.03 (ledger 1e-4 USD).
        assert_eq!(etn.sell_tax_amount(10_000_000, 10), Some(300));
        let mut row = super::super::WatchBotStockRuntime { code: "FNGU".into(), strategy_qty: Some(10), strategy_cost_amount: Some(9_000_000), ..Default::default() };
        let outcome = super::super::ledger::apply_strategy_fill_to_row(&mut row, super::super::Side::Sell, 10, 100.0, super::super::WatchBotMoney::USD, &etn, true, None, None, Default::default());
        assert_eq!((outcome.fill.fee_amount, outcome.fill.tax_amount), (Some(10_000), Some(300)));
        assert_eq!(outcome.fill.note.as_deref(), Some("예상 비용 포함"));
    }

    #[test]
    fn user_values_override_and_round_like_the_gateway() {
        // Explicit 0 is a user value, not unknown.
        let zero = JobCostPolicy::explicit(0.0, 0.0, 0.0).for_stock("005930", None);
        assert_eq!((zero.fee_amount(1_000_000, 1), zero.sell_tax_amount(1_000_000, 1)), (Some(0), Some(0)));
        // US sell of $1,234.5678 (ledger 1e-4 USD): 0.25% half-up = $3.09, SEC 0.00206% up = $0.03.
        let us = JobCostPolicy { commission_override: Some(0.25), tax_override: Some(0.00206), us: Some(true), ..JobCostPolicy::default() }
            .for_stock("AAPL", None);
        assert_eq!(us.fee_amount(12_345_678, 3), Some(30_900));
        assert_eq!(us.sell_tax_amount(12_345_678, 3), Some(300));
    }

    #[test]
    fn unconfirmed_cost_bound_is_conservative() {
        // KR: 0.20% of 1,000,000 + 15.4% of a 100,000 gain.
        assert_eq!(unconfirmed_cost_bound(false, 1, 1_000_000, 100_000, false, true), 2_000 + 15_400);
        // KR commission unknown only: 0.5%.
        assert_eq!(unconfirmed_cost_bound(false, 1, 1_000_000, -5, true, false), 5_000);
        // US $1,000 (ledger 1e-4): SEC 0.0206 rounds up to $0.03; a $1 sell still owes a cent.
        assert_eq!(unconfirmed_cost_bound(true, 10_000, 10_000_000, 0, false, true), 300);
        assert_eq!(unconfirmed_cost_bound(true, 10_000, 10_000, 0, false, true), 100);
        assert_eq!(unconfirmed_cost_bound(false, 1, 1_000_000, 0, false, false), 0);
    }

    #[test]
    fn exact_decimal_rules_cap_and_rounding() {
        let notional = Q::new(123_456, 100); // 1,234.56
        assert_eq!(charge_amount(&charge("0.0025", "half_up", "0.01"), notional, Q::new(1, 1)).map(|q| (q.n, q.d)), Some((309, 100)));
        let taf = ChargeFields {
            per_share: Some("0.000195".into()),
            cap: Some("9.79".into()),
            rounding_mode: "up".into(),
            rounding_increment: "0.01".into(),
            calculation_order: vec!["per_share".into(), "cap".into(), "round".into()],
            ..ChargeFields::default()
        };
        assert_eq!(charge_amount(&taf, notional, Q::new(100_000, 1)).map(|q| (q.n, q.d)), Some((979, 100)));
        assert!(Q::parse("-1").is_none() && Q::parse("1e3").is_none());
    }

    #[test]
    fn unknown_sell_cost_is_recorded_as_unknown_not_zero() {
        let mut row = super::super::WatchBotStockRuntime {
            code: "005930".into(),
            strategy_qty: Some(10),
            strategy_cost_amount: Some(700_000),
            ..Default::default()
        };
        let costs = JobExecutionCostSettings { scale: 1, ..JobExecutionCostSettings::default() };
        let outcome = super::super::ledger::apply_strategy_fill_to_row(
            &mut row,
            super::super::Side::Sell,
            10,
            70_000.0,
            super::super::WatchBotMoney::KRW,
            &costs,
            true,
            None,
            None,
            Default::default(),
        );
        assert_eq!((outcome.fill.fee_amount, outcome.fill.tax_amount), (None, None));
        assert_eq!(outcome.fill.note.as_deref(), Some("비용 미확인"));
        assert_eq!(row.strategy_qty, Some(0), "the sell itself still applies");
        // F3: PnL keeps confirmed amounts (gross 700,000 - cost 700,000 = 0); the
        // unknown part is a reserve (0.5% + 0.2% of gross, no gain) that makes
        // the trade a loss for the breakers instead of a 0-cost win.
        assert_eq!(outcome.fill.realized_pnl, Some(0));
        assert_eq!(row.strategy_cost_reserve, Some(3_500 + 1_400));
        assert_eq!((row.strategy_winning_trades, row.strategy_losing_trades), (0, 1));
    }
}
