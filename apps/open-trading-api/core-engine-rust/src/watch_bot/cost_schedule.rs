//! AU-W-COST — watch-bot execution-cost defaults.
//!
//! Precedence mirrors `api-gateway-go/pricing/resolver.go`: an explicit user
//! value on the job > observed broker cost > the official default row in
//! `contracts/cost-pricing-defaults.json`. Watch-bot inputs carry no observed
//! broker fee (order history has no fee fields), so that layer is empty here.
//! Matching follows the resolver: broker × market × venue × instrument ×
//! account type for commission (KIS KR without a profile = `bankis_direct`),
//! market × board × instrument for sell charges (ETF/ETN transaction tax is a
//! `not_applicable` 0 row, US sells carry SEC Section 31 only because FINRA TAF
//! is not passed through by the four brokers). A KR symbol needs board and
//! instrument, a US symbol needs instrument, from the same catalog files the
//! gateway reads.
//!
//! An unknown component stays `None`, never 0. Callers hold new buys on
//! `None`; sells and protective exits continue and record the cost as unknown.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::SystemTime;

use chrono::{NaiveDate, Utc};
use serde::Deserialize;

use super::JobExecutionCostSettings;

const CONTRACT_JSON: &str = include_str!("../../../contracts/cost-pricing-defaults.json");

#[derive(Debug, Deserialize)]
struct CostContract {
    market_charges: Vec<MarketChargeRow>,
    broker_pricing: Vec<BrokerPricingRow>,
}

#[derive(Debug, Deserialize)]
struct ChargeFields {
    #[serde(default)]
    notional_rate: Option<String>,
    #[serde(default)]
    per_share: Option<String>,
    #[serde(default)]
    fixed: Option<String>,
    effective_from: String,
    #[serde(default)]
    effective_to: Option<String>,
    resolver_eligible: bool,
}

#[derive(Debug, Deserialize)]
struct MarketChargeRow {
    component_id: String,
    market: String,
    listing_board: String,
    instrument_type: String,
    side: String,
    #[serde(flatten)]
    charge: ChargeFields,
}

#[derive(Debug, Deserialize)]
struct BrokerPricingRow {
    broker: String,
    market: String,
    execution_venue: String,
    instrument_type: String,
    account_type: String,
    side: String,
    #[serde(flatten)]
    charge: ChargeFields,
}

fn contract() -> Option<&'static CostContract> {
    static CONTRACT: OnceLock<Option<CostContract>> = OnceLock::new();
    CONTRACT
        .get_or_init(|| parse_contract(CONTRACT_JSON))
        .as_ref()
}

fn parse_contract(raw: &str) -> Option<CostContract> {
    match serde_json::from_str(raw) {
        Ok(contract) => Some(contract),
        Err(error) => {
            tracing::warn!("cost-pricing-defaults parse failed: {error}");
            None
        }
    }
}

fn axis(predicate: &str, value: &str) -> bool {
    predicate == "any" || predicate.eq_ignore_ascii_case(value)
}

fn active_on(fields: &ChargeFields, date: NaiveDate) -> bool {
    let Ok(from) = NaiveDate::parse_from_str(&fields.effective_from, "%Y-%m-%d") else {
        return false;
    };
    if date < from {
        return false;
    }
    match fields.effective_to.as_deref() {
        None => true,
        Some(to) => NaiveDate::parse_from_str(to, "%Y-%m-%d").is_ok_and(|to| date < to),
    }
}

/// Percent of notional. Per-share or fixed charges cannot be expressed as a
/// rate unless they are zero.
fn rate_pct(fields: &ChargeFields) -> Option<f64> {
    if let Some(rate) = fields.notional_rate.as_deref() {
        return rate.trim().parse::<f64>().ok().filter(|value| value.is_finite() && *value >= 0.0).map(|value| value * 100.0);
    }
    let zero = |value: Option<&str>| value.is_none_or(|text| text.trim().parse::<f64>().is_ok_and(|v| v == 0.0));
    if (fields.per_share.is_some() || fields.fixed.is_some()) && zero(fields.per_share.as_deref()) && zero(fields.fixed.as_deref()) {
        return Some(0.0);
    }
    None
}

/// `pricing.DefaultChargeNotApplicable`: these brokers list SEC Fee only.
fn default_charge_not_applicable(broker: &str, component_id: &str) -> bool {
    component_id == "us_finra_taf" && matches!(broker, "kis" | "kiwoom" | "ls" | "toss")
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(super) struct SymbolClass {
    /// KOSPI/KOSDAQ for KR, empty for US.
    pub(super) board: String,
    /// stock / ETF / ETN.
    pub(super) instrument: String,
}

/// `handlers.normalizePortfolioCatalogSymbol` in the gateway.
fn classify_kr(market: &str, etf_gubun: &str, security_group: &str) -> Option<SymbolClass> {
    let board = market.trim().to_ascii_uppercase();
    if board != "KOSPI" && board != "KOSDAQ" {
        return None;
    }
    let instrument = match (etf_gubun, security_group) {
        ("1", "08") => "ETF",
        ("2", "15") => "ETN",
        ("0", "01") | (" " | "0", "ST") => "stock",
        _ => return None,
    };
    Some(SymbolClass { board, instrument: instrument.to_string() })
}

/// KIS US master security_type: 2 = stock, 3 = ETP. Anything else stays unknown.
fn classify_us(security_type: &str) -> Option<SymbolClass> {
    let instrument = match security_type.trim() {
        "2" => "stock",
        "3" => "ETF",
        _ => return None,
    };
    Some(SymbolClass { board: String::new(), instrument: instrument.to_string() })
}

#[derive(Deserialize)]
struct KrCatalogRow {
    code: String,
    #[serde(default)]
    market: String,
    #[serde(default)]
    etf_gubun: String,
    #[serde(default)]
    security_group: String,
}

#[derive(Deserialize)]
struct UsCatalogRow {
    #[serde(default)]
    symbol: String,
    #[serde(default)]
    security_type: String,
}

type ClassMap = HashMap<String, Option<SymbolClass>>;

/// Duplicate codes are ambiguous and stay unknown, as in the gateway.
fn insert_class(map: &mut ClassMap, key: String, class: Option<SymbolClass>) {
    map.entry(key).and_modify(|existing| *existing = None).or_insert(class);
}

fn parse_kr_catalog(raw: &str) -> Option<ClassMap> {
    let rows: Vec<KrCatalogRow> = serde_json::from_str(raw).ok()?;
    let mut map = ClassMap::new();
    for row in rows {
        let class = classify_kr(&row.market, &row.etf_gubun, &row.security_group);
        insert_class(&mut map, row.code.trim().to_string(), class);
    }
    (!map.is_empty()).then_some(map)
}

fn parse_us_catalog(raw: &str) -> Option<ClassMap> {
    let rows: Vec<UsCatalogRow> = serde_json::from_str(raw).ok()?;
    let mut map = ClassMap::new();
    for row in rows {
        insert_class(&mut map, row.symbol.trim().to_ascii_uppercase(), classify_us(&row.security_type));
    }
    (!map.is_empty()).then_some(map)
}

struct CatalogCache {
    path: PathBuf,
    modified: SystemTime,
    map: Arc<ClassMap>,
}

/// Reloads when the file's mtime changes; an unreadable file is unknown.
fn cached_catalog(
    slot: &'static Mutex<Option<CatalogCache>>,
    path: PathBuf,
    parse: fn(&str) -> Option<ClassMap>,
) -> Option<Arc<ClassMap>> {
    let modified = std::fs::metadata(&path).and_then(|meta| meta.modified()).ok()?;
    let mut guard = slot.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
    if let Some(cache) = guard.as_ref() {
        if cache.path == path && cache.modified == modified {
            return Some(cache.map.clone());
        }
    }
    let raw = std::fs::read_to_string(&path).ok()?;
    let map = Arc::new(parse(&raw)?);
    *guard = Some(CatalogCache { path, modified, map: map.clone() });
    Some(map)
}

fn classify_symbol(data_root: &str, code: &str, us: bool) -> Option<SymbolClass> {
    static KR: Mutex<Option<CatalogCache>> = Mutex::new(None);
    static US: Mutex<Option<CatalogCache>> = Mutex::new(None);
    let root = Path::new(data_root).join("shared/catalog");
    if us {
        let map = cached_catalog(&US, root.join("us/symbols.json"), parse_us_catalog)?;
        map.get(&code.trim().to_ascii_uppercase()).cloned().flatten()
    } else {
        let map = cached_catalog(&KR, root.join("kr/symbols.json"), parse_kr_catalog)?;
        let code = code.trim().trim_start_matches(['A', 'a']);
        map.get(code).cloned().flatten()
    }
}

fn official_commission_pct(
    contract: &CostContract,
    broker: &str,
    us: bool,
    venue: &str,
    class: &SymbolClass,
    date: NaiveDate,
) -> Option<f64> {
    let market = if us { "US" } else { "KR" };
    let venue = if us { "any" } else { venue };
    // Unspecified KIS domestic profiles use the standard BanKIS schedule.
    let account_type = if broker == "kis" && !us { "bankis_direct" } else { "" };
    let row = contract.broker_pricing.iter().find(|row| {
        axis(&row.broker, broker)
            && axis(&row.market, market)
            && axis(&row.execution_venue, venue)
            && axis(&row.instrument_type, &class.instrument)
            && axis(&row.account_type, account_type)
            && axis(&row.side, "sell")
            && active_on(&row.charge, date)
    })?;
    if !row.charge.resolver_eligible {
        return None;
    }
    rate_pct(&row.charge)
}

fn official_sell_charge_pct(
    contract: &CostContract,
    broker: &str,
    us: bool,
    class: &SymbolClass,
    date: NaiveDate,
) -> Option<f64> {
    let market = if us { "US" } else { "KR" };
    let matches = |row: &&MarketChargeRow| {
        axis(&row.market, market)
            && axis(&row.listing_board, &class.board)
            && axis(&row.instrument_type, &class.instrument)
            && axis(&row.side, "sell")
    };
    let mut expected = contract
        .market_charges
        .iter()
        .filter(matches)
        .map(|row| row.component_id.as_str())
        .collect::<Vec<_>>();
    expected.sort_unstable();
    expected.dedup();
    let mut total = 0.0;
    for component in expected {
        if default_charge_not_applicable(broker, component) {
            continue;
        }
        let row = contract
            .market_charges
            .iter()
            .filter(matches)
            .rfind(|row| row.component_id == component && row.charge.resolver_eligible && active_on(&row.charge, date))?;
        total += rate_pct(&row.charge)?;
    }
    Some(total)
}

fn market_date(us: bool) -> NaiveDate {
    let now = Utc::now();
    if us {
        now.with_timezone(&chrono_tz::America::New_York).date_naive()
    } else {
        now.with_timezone(&chrono_tz::Asia::Seoul).date_naive()
    }
}

fn venue_axis(value: &str) -> Option<&'static str> {
    match value.trim().to_ascii_uppercase().as_str() {
        "KRX" | "J" => Some("KRX"),
        "NXT" | "NX" => Some("NXT"),
        _ => None,
    }
}

/// Job-level cost inputs. `for_stock` resolves the per-order rates.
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
    data_root: String,
}

fn user_value(value: Option<f64>) -> Option<f64> {
    value.filter(|value| value.is_finite()).map(|value| value.max(0.0))
}

impl JobCostPolicy {
    /// Test fixture: every rate user-entered.
    #[cfg(test)]
    pub(super) fn explicit(commission_pct: f64, tax_pct: f64, slippage_pct: f64) -> Self {
        Self {
            commission_override: Some(commission_pct),
            tax_override: Some(tax_pct),
            slippage_override: Some(slippage_pct),
            ..Self::default()
        }
    }

    pub(super) fn from_job(config: &super::WatchBotJobConfig, data_root: &str) -> Self {
        Self {
            commission_override: user_value(config.commission_rate_pct),
            tax_override: user_value(config.tax_rate_pct),
            slippage_override: user_value(config.slippage_rate_pct),
            krx_fee_bps_override: user_value(config.execution_policy.krx_fee_bps),
            nxt_fee_bps_override: user_value(config.execution_policy.nxt_fee_bps),
            broker: super::api::normalize_execution_provider(&config.execution_provider),
            us: super::resolve_job_money(&config.stocks).ok().map(|money| money.is_us()),
            session: config.market_session.clone(),
            data_root: data_root.to_string(),
        }
    }

    /// Rates for one order of `code`. `venue` is the routed KRX/NXT venue
    /// when known; otherwise the job's session decides (UN = the higher of
    /// the known KRX/NXT commissions, as the gateway's conservative maximum).
    pub(super) fn for_stock(&self, code: &str, venue: Option<&str>) -> JobExecutionCostSettings {
        let class = match self.us {
            Some(us) if self.commission_override.is_none() || self.tax_override.is_none() => {
                classify_symbol(&self.data_root, code, us)
            }
            _ => None,
        };
        self.resolve(class.as_ref(), venue, contract())
    }

    fn resolve(
        &self,
        class: Option<&SymbolClass>,
        venue: Option<&str>,
        contract: Option<&CostContract>,
    ) -> JobExecutionCostSettings {
        let official = match (self.us, class, contract) {
            (Some(us), Some(class), Some(contract)) => Some((us, class, contract, market_date(us))),
            _ => None,
        };
        let commission = self.commission_override.or_else(|| {
            let (us, class, contract, date) = official?;
            let lookup = |venue: &str| official_commission_pct(contract, &self.broker, us, venue, class, date);
            if us {
                return lookup("any");
            }
            let fund = matches!(class.instrument.as_str(), "ETF" | "ETN");
            match venue.and_then(venue_axis).or_else(|| self.session.as_deref().and_then(venue_axis)) {
                Some(venue) => lookup(venue),
                None if fund => lookup("KRX"),
                None => match (lookup("KRX"), lookup("NXT")) {
                    (Some(krx), Some(nxt)) => Some(krx.max(nxt)),
                    (one, other) => one.or(other),
                },
            }
        });
        let tax = self.tax_override.or_else(|| {
            let (us, class, contract, date) = official?;
            official_sell_charge_pct(contract, &self.broker, us, class, date)
        });
        JobExecutionCostSettings {
            commission_rate_pct: commission,
            tax_rate_pct: tax,
            // 10/22 decision 2: slippage applies only when the user enters it.
            slippage_rate_pct: self.slippage_override.unwrap_or(0.0),
        }
    }

    /// KRX/NXT commission in bp for `best_explicit` venue comparison: explicit
    /// venue bp > the job's explicit commission > official venue commission.
    pub(super) fn venue_fee_bps(&self, code: &str) -> Option<(f64, f64)> {
        let krx = self.krx_fee_bps_override.or_else(|| self.for_stock(code, Some("KRX")).commission_rate_pct.map(|pct| pct * 100.0))?;
        let nxt = self.nxt_fee_bps_override.or_else(|| self.for_stock(code, Some("NXT")).commission_rate_pct.map(|pct| pct * 100.0))?;
        Some((krx, nxt))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn policy(broker: &str, us: bool, session: &str) -> JobCostPolicy {
        JobCostPolicy {
            broker: broker.into(),
            us: Some(us),
            session: Some(session.into()),
            ..JobCostPolicy::default()
        }
    }

    fn class(board: &str, instrument: &str) -> SymbolClass {
        SymbolClass { board: board.into(), instrument: instrument.into() }
    }

    fn close(actual: Option<f64>, expected: f64) {
        let actual = actual.expect("known rate");
        assert!((actual - expected).abs() < 1e-12, "{actual} != {expected}");
    }

    #[test]
    fn committed_contract_parses() {
        assert!(contract().is_some());
    }

    // Order-specified counterexamples: KR ETF sell, US sell, explicit user 0,
    // and a missing table — each against the official schedule.
    #[test]
    fn official_defaults_follow_market_broker_venue_and_product() {
        let contract = contract();
        // KOSPI stock sell on KRX via Kiwoom: 0.015% commission, 0.05%+0.15% tax.
        let kospi = policy("kiwoom", false, "J").resolve(Some(&class("KOSPI", "stock")), None, contract);
        close(kospi.commission_rate_pct, 0.015);
        close(kospi.tax_rate_pct, 0.2);
        // KR ETF sell: transaction tax exempt, commission still charged.
        let etf = policy("kiwoom", false, "J").resolve(Some(&class("KOSPI", "ETF")), None, contract);
        close(etf.commission_rate_pct, 0.015);
        close(etf.tax_rate_pct, 0.0);
        // US sell via Toss: 0.10% commission, SEC 0.00206%, no KR sell tax.
        let us = policy("toss", true, "regular").resolve(Some(&class("", "stock")), None, contract);
        close(us.commission_rate_pct, 0.1);
        close(us.tax_rate_pct, 0.00206);
        // NXT routed fill via KIS (unspecified profile = BanKIS).
        let nxt = policy("kis", false, "UN").resolve(Some(&class("KOSDAQ", "stock")), Some("NXT"), contract);
        close(nxt.commission_rate_pct, 0.0130527);
        assert_eq!(kospi.slippage_rate_pct, 0.0);
    }

    #[test]
    fn explicit_user_values_override_and_unknown_is_never_zero() {
        let contract = contract();
        let mut explicit = policy("ls", false, "J");
        explicit.commission_override = Some(0.0);
        explicit.tax_override = Some(0.0);
        explicit.slippage_override = Some(0.05);
        let costs = explicit.resolve(None, None, None);
        assert_eq!((costs.commission_rate_pct, costs.tax_rate_pct, costs.slippage_rate_pct), (Some(0.0), Some(0.0), 0.05));
        // No table, no classification, or an unverified row stays unknown.
        let missing_table = policy("kiwoom", false, "J").resolve(Some(&class("KOSPI", "stock")), None, None);
        assert_eq!((missing_table.commission_rate_pct, missing_table.tax_rate_pct), (None, None));
        let unclassified = policy("kiwoom", false, "J").resolve(None, None, contract);
        assert_eq!((unclassified.commission_rate_pct, unclassified.tax_rate_pct), (None, None));
        let unverified = policy("ls", false, "J").resolve(Some(&class("KOSPI", "ETF")), None, contract);
        assert_eq!(unverified.commission_rate_pct, None);
        assert!(parse_contract("{").is_none());
        assert!(JobCostPolicy::default().venue_fee_bps("005930").is_none());
    }

    #[test]
    fn unknown_sell_cost_is_recorded_as_unknown_not_zero() {
        let mut row = super::super::WatchBotStockRuntime {
            code: "005930".into(),
            strategy_qty: Some(10),
            strategy_cost_amount: Some(700_000),
            ..Default::default()
        };
        let costs = JobExecutionCostSettings { commission_rate_pct: None, tax_rate_pct: None, slippage_rate_pct: 0.0 };
        assert!(!costs.is_known());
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
    }

    #[test]
    fn catalog_classification_matches_gateway() {
        let kr = parse_kr_catalog(r#"[{"code":"005930","market":"KOSPI","etf_gubun":" ","security_group":"ST"},
            {"code":"069500","market":"KOSPI","etf_gubun":"1","security_group":"08"},
            {"code":"000001","market":"KOSPI","etf_gubun":" ","security_group":"RT"}]"#).unwrap();
        assert_eq!(kr["005930"], Some(class("KOSPI", "stock")));
        assert_eq!(kr["069500"], Some(class("KOSPI", "ETF")));
        assert_eq!(kr["000001"], None);
        let us = parse_us_catalog(r#"[{"symbol":"AAPL","security_type":"2"},{"symbol":"SPY","security_type":"3"},{"symbol":"AAPL","security_type":"2"}]"#).unwrap();
        assert_eq!(us["SPY"], Some(class("", "ETF")));
        assert_eq!(us["AAPL"], None, "duplicate symbol is ambiguous");
    }
}
