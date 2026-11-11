//! Shared policy bytes and actual classifier regression for the N18 boundary.
use super::*;

#[test]
fn n18_policy_boundaries_and_parser_regressions() {
    let raw = include_bytes!("../../contracts/temporary-order-policy.json");
    let p = Policy::parse(raw);
    assert!(p.supported);
    let fixture: Value = serde_json::from_slice(include_bytes!(
        "../../contracts/fixtures/n18-boundaries.json"
    ))
    .unwrap();
    let rows = fixture["cases"].as_array().unwrap();
    assert_eq!(rows.len(), 18);
    for row in rows {
        let at = DateTime::parse_from_rfc3339(row["utc"].as_str().unwrap())
            .unwrap()
            .with_timezone(&Utc);
        let blocked = false; // E-09: temporary evening ban removed; session resolver owns admission.
        for op in [Operation::New, Operation::Revise, Operation::Reserve] {
            assert_eq!(p.check(at, true, op).is_err(), blocked)
        }
        assert!(p.check(at, true, Operation::Cancel).is_ok());
        assert!(p.check(at, false, Operation::New).is_ok());
    }
    for candidate in [
        String::from_utf8_lossy(raw).replace("\"version\": 1", "\"version\":9,\"verſion\":1"),
        String::from_utf8_lossy(raw).replace("[\"KRX\", \"NXT\", \"SOR\"]", "[\"KRX NXT SOR\"]"),
        String::from_utf8_lossy(raw).replace(
            "[\"new\", \"increase\", \"revise\", \"protect\", \"reserve\"]",
            "[\"new increase revise protect reserve\"]",
        ),
    ] {
        assert!(!Policy::parse(candidate.as_bytes()).supported);
    }
}

#[test]
fn n18_final_wire_rejects_nested_alias_and_unregistered_paths() {
    for raw in [
        r#"{"version":9,"verſion":1}"#,
        r#"{"A":1,"a":1}"#,
        r#"{"A":1,"A":2}"#,
    ] {
        assert!(strict_json(raw.as_bytes()).is_err());
    }
    let path = "/uapi/domestic-stock/v1/trading/order-rvsecncl";
    for body in [
        json!({}),
        json!({"RVSE_CNCL_DVSN_CD":"03"}),
        json!({"RVSE_CNCL_DVSN_CD":"02","request":{"RVSE_CNCL_DVSN_CD":"01"}}),
    ] {
        assert!(classify(path, "TTTC0013U", &body).is_err());
    }
    assert_eq!(
        classify(path, "TTTC0013U", &json!({"RVSE_CNCL_DVSN_CD":"02"})).unwrap(),
        (true, Operation::Cancel)
    );
    for bad in [
        format!("{path}?x=1"),
        format!("{path}#x"),
        path.replace("trading/", "trading/../trading/"),
        path.replace("order-", "order%2d"),
    ] {
        assert!(classify(&bad, "TTTC0013U", &json!({"RVSE_CNCL_DVSN_CD":"02"})).is_err());
    }
    assert!(classify(
        "/uapi/overseas-stock/v1/trading/unknown",
        "TTTT1002U",
        &json!({})
    )
    .is_err());
    assert!(
        !classify(
            "/uapi/overseas-stock/v1/trading/order",
            "TTTT1002U",
            &json!({})
        )
        .unwrap()
        .0
    );
}
