//! Production contract fixtures only. Temporary roots never construct workers
//! or access the live data directory; IDs map to production-manifest.json.
use super::*;
use std::fs;
struct Temporary(std::path::PathBuf);
impl Temporary {
    fn new() -> Self {
        static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
        let p = std::env::temp_dir().join(format!(
            "n160a-production-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
        ));
        fs::create_dir(&p).unwrap();
        Self(p)
    }
    fn path(&self) -> &Path {
        &self.0
    }
}
impl Drop for Temporary {
    fn drop(&mut self) {
        fs::remove_dir_all(&self.0).unwrap();
    }
}

fn fixture(id: &str) -> Value {
    let p = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../contracts/fixtures/intraday-evidence-v1/production")
        .join(format!("{id}.json"));
    serde_json::from_slice(&fs::read(p).unwrap()).unwrap()
}
fn unknown() -> Value {
    fixture("P01")["wire"].clone()
}
fn invoke(mut e: Value) -> ProducerResult {
    let codec = load_bundle(&crate::calendar_contract::contract_dir()).unwrap();
    e["generation"]["policy"] = json!(crate::generated_intraday_bundle::POLICY_GENERATION);
    produce(
        &codec,
        "fixture",
        e["identity"].clone(),
        e["generation"].clone(),
        ProducerClock {
            as_of: e["as_of_ts"].as_i64().unwrap(),
            fetched_at: None,
        },
        e["fetch"].clone(),
        &json!([fixture("P01")["row"]]),
    )
}
#[test]
fn n160a_production_bindings() {
    for id in ["B01", "B02", "B03", "B04", "B05", "B06", "B07", "B08"] {
        let f = fixture(id);
        let mut out = vec![];
        binding::encode(&f["input"], &mut out).unwrap();
        assert_eq!(
            out.iter().map(|b| format!("{b:02x}")).collect::<String>(),
            f["encoding_hex"],
            "{id}"
        );
        assert_eq!(binding::hash(&f["input"]).unwrap(), f["hash"], "{id}");
    }
    let mut rows = fixture("B05")["input"].clone();
    let first = binding::rows(&rows).unwrap();
    rows.as_array_mut().unwrap().reverse();
    assert_ne!(binding::rows(&rows).unwrap(), first);
}
#[test]
fn n160a_production_p01_unknown_content_bound() {
    let a = invoke(unknown());
    assert!(a.error.is_none(), "{:?}", a);
    let e = a.evidence.unwrap();
    assert_eq!(e["capabilities"], json!([]));
    assert_eq!(e["coverage"]["window_complete"], false);
    assert_eq!(
        e["generation"]["policy"],
        crate::generated_intraday_bundle::POLICY_GENERATION
    );
    let b = invoke(unknown()).evidence.unwrap();
    assert_eq!(e["generation"]["response"], b["generation"]["response"]);
    let mut changed = unknown();
    changed["as_of_ts"] = json!(changed["as_of_ts"].as_i64().unwrap() + 1);
    assert_ne!(
        invoke(changed).evidence.unwrap()["generation"]["response"],
        e["generation"]["response"]
    );
}
#[test]
fn n160a_production_p02_missing_generation() {
    for key in ["calendar", "slot_contract"] {
        let mut e = unknown();
        e["generation"][key] = Value::Null;
        let r = invoke(e);
        assert_eq!(r.error, Some(format!("generation_unavailable:{key}")));
        assert!(r.evidence.is_none());
    }
}
#[test]
fn n160a_production_p03_source_null() {
    let mut e = unknown();
    e["generation"]["source"] = Value::Null;
    let result = invoke(e);
    assert!(result.error.is_none(), "{:?}", result);
    assert_eq!(
        result.evidence.unwrap()["generation"]["source"],
        Value::Null
    );
}
#[test]
fn n160a_production_p05_us_range() {
    let p = begin_us("does-not-exist", "20260909", Some(2), Some(1), 1788960720).finish();
    assert_eq!(p["error"], "range_not_supported");
    let mut body = json!({"candles":[fixture("P05")["row"]]});
    us_chart(&mut body, Some(&p));
    assert_eq!(
        body["intraday_evidence_result"]["error"],
        "range_not_supported"
    );
    assert_eq!(body["candles"].as_array().unwrap().len(), 1);
}
#[test]
fn n160a_production_p06_bundle_missing() {
    let dir = Temporary::new();
    assert!(load_bundle(dir.path()).is_err());
}

#[test]
fn n160a_production_r02_legacy_preserved() {
    let mut v = json!({"period":"D","candles":[fixture("R02")["row"]],"error":"old","empty_reason":"old_reason"});
    let before = v.clone();
    unsupported(&mut v);
    for key in ["period", "candles", "error", "empty_reason"] {
        assert_eq!(v[key], before[key]);
    }
    assert_eq!(
        v["intraday_evidence_result"]["error"],
        "range_not_supported"
    );
}

#[test]
fn n160a_production_us_actual_calendar_acquisition_and_cache() {
    let dir = Temporary::new();
    let day = chrono::NaiveDate::from_ymd_opt(2026, 9, 9).unwrap();
    let entry = crate::candle_expectations::tests::ordinary("us", "regular", day);
    crate::wts_calendar::write_fixture(dir.path(), vec![entry]);
    let path = dir.path().join("shared/wts-calendar.json");
    let a = begin_us(
        dir.path().to_str().unwrap(),
        "20260909",
        Some(1),
        Some(1),
        1788960720,
    )
    .finish();
    assert!(a.get("error").is_none(), "{a}");
    let body = json!({"session":"regular","exchcd":"82","symbol":"TEST","period":"1m","bar_labeling":"interval_start","live_leg_outcome":"skipped","candles":[fixture("P01")["row"]]});
    let mut first = body.clone();
    us_chart(&mut first, Some(&a));
    assert!(
        first.get("intraday_evidence").is_some(),
        "{}",
        first["intraday_evidence_result"]
    );
    let mut second = body;
    us_chart(&mut second, Some(&a));
    assert_eq!(first["intraday_evidence"], second["intraday_evidence"]);
    let row_hash = binding::rows(&first["candles"]).unwrap();
    assert_eq!(
        first["intraday_evidence"]["generation"]["response"],
        binding::response("us_chart", &first["intraday_evidence"], &row_hash).unwrap()
    );
    assert_eq!(
        first["intraday_evidence"]["generation"]["source"],
        Value::Null
    );
    let pending = begin_us(
        dir.path().to_str().unwrap(),
        "20260909",
        Some(1),
        Some(1),
        1788960720,
    );
    fs::write(&path, b"broken").unwrap();
    assert_eq!(pending.finish()["error"], "generation_changed");
}
#[test]
fn n160a_production_fetch_facts_and_policy_absence() {
    let codec = load_bundle(&crate::calendar_contract::contract_dir()).unwrap();
    for state in ["not_attempted", "returned", "failed", "unknown"] {
        let mut e = unknown();
        e["fetch"] = json!({"state":state,"stop_reason":"actual-stop","page_chain_hash":null});
        let r = invoke(e.clone()).evidence.unwrap();
        assert_eq!(r["fetch"], e["fetch"]);
    }
    let mut e = unknown();
    e["generation"]["policy"] = Value::Null;
    let result = produce(
        &codec,
        "fixture",
        e["identity"].clone(),
        e["generation"].clone(),
        ProducerClock {
            as_of: e["as_of_ts"].as_i64().unwrap(),
            fetched_at: None,
        },
        e["fetch"].clone(),
        &json!([]),
    );
    assert_eq!(
        result.error.as_deref(),
        Some("generation_unavailable:policy")
    );
}
