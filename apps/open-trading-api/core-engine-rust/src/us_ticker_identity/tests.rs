use super::*;

#[test]
fn tr1_registry_schema_duplicates_dates_and_approved_inventory() {
    let r = parse(SOURCE).unwrap();
    assert_eq!(r.entries.len(), 112);
    assert_eq!(
        r.entries
            .iter()
            .filter(|e| e.status == Status::ReuseConfirmed)
            .count(),
        17
    );
    assert_eq!(
        r.entries
            .iter()
            .filter(|e| e.status == Status::IdentityUnverified)
            .count(),
        94
    );
    for replacement in [
        SOURCE.replace("\"schema_version\": 2", "\"schema_version\": 3"),
        SOURCE.replace("2020-06-26", "2020-02-30"),
        SOURCE.replace("\"AGL\"", "\"ACI\""),
        SOURCE.replace("2016-01-15", "2022-01-15"),
    ] {
        assert!(parse(&replacement).is_err());
    }
    let mut bad: serde_json::Value = serde_json::from_str(SOURCE).unwrap();
    bad["entries"][18]["valid_from"] = "2020-01-01".into();
    assert!(parse(&bad.to_string()).is_err());
}


#[test]
fn tr1_observation_marks_identity_without_changing_rows() {
    let f = crate::ls_rest::OverseasChartFetch::default();
    let metadata = crate::us_chart_observation::minute_metadata("ACET", &[], &f);
    assert_eq!(metadata["ticker_identity"]["status"], "identity_unverified");
    assert_eq!(metadata["contract"], "uc2_api_observation_v1");
}

#[test]
fn tr1_fix1_sckt_early_synthetic_and_tw_exchange() {
    assert_eq!(annotation("TW")["exchange"], "NAS");
}

// A guard declared before the owner removes only this test's unique root after
// all owner/permit handles have dropped, including on assertion failure.
pub(crate) struct TempRoot(pub std::path::PathBuf);
impl TempRoot {
    pub(crate) fn new() -> Self {
        Self(
            std::env::temp_dir().join(format!(
                "tr1-{}",
                std::time::SystemTime::now()
                    .duration_since(std::time::UNIX_EPOCH)
                    .unwrap()
                    .as_nanos()
            )),
        )
    }
}
impl Drop for TempRoot {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

#[test]
fn symbol_normalization_blocks_path_escapes() {
    assert_eq!(normalize_symbol(" aapl "), Some("AAPL".into()));
    assert_eq!(normalize_symbol("BRK.B"), Some("BRK.B".into()));
    assert_eq!(normalize_symbol("RDS-A"), Some("RDS-A".into()));
    for bad in ["", "../../etc/passwd", "AA/PL", "AA PL", "..", "삼성전자"] {
        assert_eq!(normalize_symbol(bad), None, "{bad}");
    }
    assert_eq!(normalize_symbol(&"A".repeat(17)), None);
}
