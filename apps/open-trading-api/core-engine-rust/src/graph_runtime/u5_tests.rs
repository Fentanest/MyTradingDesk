use super::*;
use serde_json::json;

fn spec() -> Value {
    serde_json::from_str(include_str!(
        "../../../../../contracts/strategy/fixtures/F11-session-fund.json"
    ))
    .unwrap()
}

#[test]
fn u5_f11_wts_session_snapshot_preserved() {
    let spec = spec();
    for case in spec["cases"].as_array().unwrap() {
        let mut candles = Vec::new();
        let state = BTreeMap::from([
            ("__n2_session_timezone".into(), case["timezone"].clone()),
            ("__n2_market_session".into(), case["session"].clone()),
        ]);
        for row in case["bars"].as_array().unwrap() {
            let v = row["ohlcv"]
                .as_array()
                .unwrap()
                .iter()
                .map(|v| v.as_f64().unwrap())
                .collect::<Vec<_>>();
            candles.push(Candle::new(
                row["ts"].as_i64().unwrap(),
                v[0],
                v[1],
                v[2],
                v[3],
                v[4],
            ));
        }
        let data =
            serde_json::from_value(json!({"left_type":"session","left_session_field":"volume"}))
                .unwrap();
        assert_eq!(
            operand_series(
                &data,
                "left",
                &candles,
                &HashMap::new(),
                None,
                &BTreeMap::new(),
                &state
            )
            .as_ref(),
            &[25.0; 4]
        );
    }
}
