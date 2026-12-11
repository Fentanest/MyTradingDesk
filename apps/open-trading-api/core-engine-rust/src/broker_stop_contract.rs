//! Broker-resident stop support and wire specifications shared with the gateway.
use serde::Deserialize;
use std::{collections::HashMap, sync::OnceLock};

#[derive(Deserialize)]
pub struct Spec {
    supported: bool,
    #[serde(default)]
    pub order_type_code: String,
    #[serde(default)]
    pub allowed_venues: Vec<String>,
    #[serde(default)]
    pub initial_default_venue: String,
    #[serde(default)]
    pub open_order_type_labels: Vec<String>,
    #[serde(default)]
    pub requires_trigger_price: bool,
    #[serde(default)]
    pub requires_limit_price: bool,
    #[serde(default)]
    pub requires_org_no: bool,
}

pub fn spec(provider: &str, market: &str) -> Option<&'static Spec> {
    static CONTRACT: OnceLock<HashMap<String, Spec>> = OnceLock::new();
    CONTRACT
        .get_or_init(|| serde_json::from_str(include_str!("../../contracts/broker-stop-contract.json"))
            .expect("invalid embedded broker stop contract"))
        .get(&format!("{provider}/{market}"))
        .filter(|spec| spec.supported)
}

pub fn is_supported(provider: &str, market: &str) -> bool {
    spec(provider, market).is_some()
}

pub fn order_type_code(provider: &str, market: &str) -> Option<&'static str> {
    spec(provider, market).map(|spec| spec.order_type_code.as_str())
}

pub fn venue_allowed(provider: &str, market: &str, venue: &str) -> bool {
    spec(provider, market).is_some_and(|spec| spec.allowed_venues.iter().any(|v| v == venue))
}

pub fn matches_open_order_type(provider: &str, market: &str, label: &str) -> bool {
    spec(provider, market).is_some_and(|spec| spec.open_order_type_labels.iter().any(|v| v == label.trim()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn supported_stops_keep_the_native_wire_specs() {
        for (provider, kind, label, org) in [("kis", "22", "22", true), ("kiwoom", "28", "스톱지정가", false)] {
            let spec = spec(provider, "kr").unwrap();
            assert_eq!(order_type_code(provider, "kr"), Some(kind));
            assert_eq!(spec.initial_default_venue, "KRX");
            assert!(spec.requires_trigger_price && spec.requires_limit_price);
            assert_eq!(spec.requires_org_no, org);
            assert!(matches_open_order_type(provider, "kr", label));
            assert!(venue_allowed(provider, "kr", "KRX"));
            assert!(venue_allowed(provider, "kr", "NXT"));
            assert!(!venue_allowed(provider, "kr", "SOR"));
        }
        let us = spec("kiwoom", "us").unwrap();
        assert!(us.supported);
        assert_eq!(order_type_code("kiwoom", "us"), Some("34"));
        assert_eq!(us.allowed_venues, ["NAS", "NYS", "AMS"]);
        assert!(us.initial_default_venue.is_empty());
        assert!(us.requires_trigger_price && us.requires_limit_price);
        assert!(!us.requires_org_no);
        assert!(matches_open_order_type("kiwoom", "us", "STOP LIMIT"));
        assert!(venue_allowed("kiwoom", "us", "NYS"));
        assert!(!venue_allowed("kiwoom", "us", "KRX"));
        let toss = spec("toss", "kr").unwrap();
        assert!(toss.supported);
        assert_eq!(order_type_code("toss", "kr"), Some("STOP"));
        assert_eq!(toss.allowed_venues, ["KRX"]);
        assert_eq!(toss.initial_default_venue, "KRX");
        assert!(toss.requires_trigger_price && toss.requires_limit_price);
        assert!(!toss.requires_org_no);
        assert!(matches_open_order_type("toss", "kr", "STOP"));
        assert!(venue_allowed("toss", "kr", "KRX"));
        assert!(!venue_allowed("toss", "kr", "NXT"));
        let toss_us = spec("toss", "us").unwrap();
        assert!(toss_us.supported);
        assert_eq!(order_type_code("toss", "us"), Some("STOP"));
        assert_eq!(toss_us.allowed_venues, ["NAS", "NYS", "AMS"]);
        assert!(toss_us.initial_default_venue.is_empty());
        assert!(toss_us.requires_trigger_price && toss_us.requires_limit_price);
        assert!(!toss_us.requires_org_no);
        assert!(matches_open_order_type("toss", "us", "STOP"));
        assert!(venue_allowed("toss", "us", "NAS"));
        assert!(!venue_allowed("toss", "us", "KRX"));
        for (provider, market) in [("kis", "us"), ("ls", "kr"), ("ls", "us")] {
            assert!(!is_supported(provider, market), "{provider}/{market}");
        }
    }
}
