//! N16-D1 bounded provider-only minute cache. It is process memory only and
//! cannot supply persistence or capture coverage.

/// Only dated, sampled g3203 one-minute windows are admissible as a supply
/// policy. The artifact is shared by chart projection and durable admission;
/// an absent coordinate remains unknown.
const SUPPLY_POLICY_JSON: &str = include_str!("../../contracts/us-minute-supply-policy-v1.json");

#[derive(Clone, Debug, serde::Deserialize)]
pub(crate) struct SupplyWindow {
    pub id: String,
    pub trading_date: String,
    pub valid_date_from: String,
    pub valid_date_through: String,
    pub start_ts: i64,
    pub end_ts_exclusive: i64,
    pub reason: String,
}

#[derive(Debug, serde::Deserialize)]
struct SupplyPolicy {
    revision: String,
    provider: String,
    tr: String,
    symbols: Vec<String>,
    period: String,
    evidence: SupplyEvidence,
    windows: Vec<SupplyWindow>,
}

#[derive(Debug, serde::Deserialize)]
struct SupplyEvidence {
    sha256: String,
}

static SUPPLY_POLICY: std::sync::LazyLock<SupplyPolicy> = std::sync::LazyLock::new(|| {
    serde_json::from_str(SUPPLY_POLICY_JSON).expect("checked supply policy artifact")
});

pub(crate) fn supply_revision() -> &'static str {
    &SUPPLY_POLICY.revision
}

pub(crate) fn supply_evidence_sha256() -> &'static str {
    &SUPPLY_POLICY.evidence.sha256
}

pub(crate) fn supply_windows(
    provider: &str,
    tr: &str,
    symbol: &str,
    period: &str,
    trading_date: &str,
) -> Vec<&'static SupplyWindow> {
    let policy = &*SUPPLY_POLICY;
    if provider != policy.provider
        || tr != policy.tr
        || period != policy.period
        || !policy.symbols.iter().any(|candidate| candidate == symbol)
    {
        return Vec::new();
    }
    policy
        .windows
        .iter()
        .filter(|window| {
            trading_date == window.trading_date
                && trading_date >= window.valid_date_from.as_str()
                && trading_date <= window.valid_date_through.as_str()
        })
        .collect()
}





#[cfg(test)]
mod tests {
    use super::*;
    use sha2::{Digest, Sha256};

    #[test]
    fn n15_e_policy_binds_evidence_and_only_sampled_slots() {
        const EVIDENCE: &str =
            include_str!("../../contracts/fixtures/n15-supply-nflx-20260806-07.json");
        assert_eq!(
            format!("{:x}", Sha256::digest(EVIDENCE.as_bytes())),
            supply_evidence_sha256()
        );
        assert_eq!(supply_revision(), "n15-e-supply-v1-nflx-20260806-07");
        let artifact: serde_json::Value = serde_json::from_str(SUPPLY_POLICY_JSON).unwrap();
        assert_eq!(artifact["schema_version"], 1);
        assert_eq!(artifact["provider"], "LS");
        assert_eq!(artifact["tr"], "g3203");
        assert_eq!(artifact["symbols"], serde_json::json!(["NFLX"]));
        assert_eq!(artifact["period"], "1m");
        assert_eq!(
            artifact["evidence"]["path"],
            "apps/open-trading-api/contracts/fixtures/n15-supply-nflx-20260806-07.json"
        );
        for window in artifact["windows"].as_array().unwrap() {
            assert_eq!(window["valid_date_from"], window["trading_date"]);
            assert_eq!(window["valid_date_through"], window["trading_date"]);
            for (field, epoch) in [
                ("utc_start", "start_ts"),
                ("utc_end_exclusive", "end_ts_exclusive"),
            ] {
                let parsed =
                    chrono::DateTime::parse_from_rfc3339(window[field].as_str().unwrap()).unwrap();
                assert_eq!(parsed.timestamp(), window[epoch].as_i64().unwrap());
            }
        }
        let after = supply_windows("LS", "g3203", "NFLX", "1m", "2026-08-06");
        let after = after.first().unwrap();
        assert_eq!(after.id, "nflx-20260806-after");
        assert_eq!(after.end_ts_exclusive - after.start_ts, 119 * 60);
        let daytime = supply_windows("LS", "g3203", "NFLX", "1m", "2026-08-07");
        let daytime = daytime.first().unwrap();
        assert_eq!(daytime.end_ts_exclusive - daytime.start_ts, 40 * 60);
        for (provider, tr, symbol, period, date) in [
            ("LS", "g3204", "NFLX", "1m", "2026-08-06"),
            ("LS", "g3203", "AAPL", "1m", "2026-08-06"),
            ("LS", "g3203", "NFLX", "3m", "2026-08-06"),
            ("LS", "g3203", "NFLX", "1m", "2026-12-06"),
        ] {
            assert!(supply_windows(provider, tr, symbol, period, date).is_empty());
        }
    }


}
