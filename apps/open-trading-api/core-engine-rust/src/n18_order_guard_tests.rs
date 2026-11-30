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
        let blocked = row["blocked"].as_bool().unwrap();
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

#[test]
fn order_window_undefined_products_are_explicit_and_new_tuples_fail_closed() {
    use WindowRequirement::*;
    for (path, tr, body) in [
        (
            "/uapi/domestic-stock/v1/trading/order-resv",
            "CTSC0008U",
            json!({}),
        ),
        (
            "/uapi/domestic-stock/v1/trading/order-resv-rvsecncl",
            "CTSC0013U",
            json!({}),
        ),
        (
            "/uapi/domestic-futureoption/v1/trading/order",
            "TTTO1101U",
            json!({}),
        ),
        ("/uapi/domestic-bond/v1/trading/buy", "TTTC0952U", json!({})),
        (
            "/uapi/overseas-stock/v1/trading/order",
            "TTTS1002U",
            json!({}),
        ),
    ] {
        assert!(
            matches!(window_requirement(path, tr, &body).unwrap(), Undefined(_)),
            "{path} {tr}"
        );
        assert!(check_wire_window(path, tr, &body, Utc::now(), None).is_ok());
    }
    assert_eq!(
        window_requirement(
            "/uapi/domestic-stock/v1/trading/order-cash",
            "TTTC0012U",
            &json!({})
        )
        .unwrap(),
        Required
    );
    assert!(check_wire_window(
        "/uapi/domestic-stock/v1/trading/order-cash",
        "TTTC0012U",
        &json!({}),
        Utc::now(),
        None
    )
    .is_err());
    assert!(window_requirement(
        "/uapi/domestic-bond/v1/trading/buy",
        "NEW_UNREGISTERED_TR",
        &json!({})
    )
    .is_err());
    let path = "/uapi/overseas-futureoption/v1/trading/order-rvsecncl";
    assert_eq!(
        window_requirement(path, "OTFM3003U", &json!({"FM_MKPR_CVSN_YN":"N"})).unwrap(),
        Cancel
    );
    assert!(matches!(
        window_requirement(path, "OTFM3003U", &json!({"FM_MKPR_CVSN_YN":"Y"})).unwrap(),
        Undefined(_)
    ));
}

#[test]
fn decision_input_limit_has_earliest_bound_reason() {
    let now = chrono::DateTime::from_timestamp(100, 0).unwrap();
    for (session, input, code) in [
        (200, 90, "order_input_expired"),
        (90, 200, "order_session_ended"),
        (90, 90, "order_session_ended"),
    ] {
        let w = ExecutionWindow::new(1, session).with_input_validity(input);
        assert_eq!(
            w.check(now)
                .unwrap_err()
                .downcast_ref::<Denial>()
                .unwrap()
                .code,
            code
        );
    }
    assert!(ExecutionWindow::new(1, 200).check(now).is_ok());
}

#[test]
fn domestic_futureoption_night_revision_uses_registered_tr() {
    let path = "/uapi/domestic-futureoption/v1/trading/order-rvsecncl";
    let revise = json!({"RVSE_CNCL_DVSN_CD":"01"});
    assert_eq!(
        window_requirement(path, "STTN1103U", &revise).unwrap(),
        WindowRequirement::Undefined("domestic_futureoption")
    );
    assert!(window_requirement(path, "TTTN1103U", &revise).is_err());
}
