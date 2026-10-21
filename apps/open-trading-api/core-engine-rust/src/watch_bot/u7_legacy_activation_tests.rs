//! The restart activation gate, using only synthetic files and inactive services.
use serde_json::{json, Value};
use crate::{state::EngineState, watch_bot::WatchBotJobConfig};

#[test]
fn u7_legacy_builder_activation() {
    let spec: Value = serde_json::from_str(include_str!("../../../../../contracts/strategy/fixtures/U7-legacy-builder-decoration.json")).unwrap();
    let root = std::env::temp_dir().join(format!("u7-f2-activation-{}", std::process::id()));
    std::fs::create_dir_all(root.join("shared/strategies")).unwrap();
    let state = EngineState {
        candles: crate::candle::CandleStore::new(),
        fundamentals: crate::fundamentals::FundamentalsStore::new(),
        http: reqwest::Client::builder().no_proxy().build().unwrap(),
        auth: None, ls_auth: None,
        data_root: root.to_str().unwrap().into(),
        gateway_internal_url: String::new(), context_service_url: String::new(),
        realtime_hub: crate::ws::RealtimeHub::new(),
        watch_bot: crate::watch_bot::WatchBotManager::default(),
    };
    for case in spec["cases"].as_array().unwrap() {
        std::fs::write(root.join("shared/strategies/legacy.kis.yaml"), case["yaml"].as_str().unwrap()).unwrap();
        let mut config: WatchBotJobConfig = serde_json::from_value(json!({
            "id":"legacy", "name":"legacy", "strategy_name":"legacy", "strategy_id":"legacy",
            "stocks":[{"code":"005930"}], "market_session":"J"
        })).unwrap();
        super::decision::validate_session_activation(&state, &config).unwrap();
        super::decision::validate_moving_average_periods(&state, &config).unwrap();
        config.builder_state = Some(case["builder_state"].clone());
        assert!(super::decision::validate_session_activation(&state, &config).unwrap_err().contains("RISK_LEGACY_KEY_REMOVED: risk.adaptive_exit"));
        let risk = config.builder_state.as_mut().unwrap()["risk"].as_object_mut().unwrap();
        risk.remove("adaptiveExit");
        risk.remove("regimeGuard");
        super::decision::validate_session_activation(&state, &config).unwrap();
        super::decision::validate_moving_average_periods(&state, &config).unwrap();
        // Saved BuilderState carries the strategy scope at top-level stateScope (S3 B1).
        config.builder_state.as_mut().unwrap()["stateScope"] = json!("strategy");
        assert!(super::decision::validate_session_activation(&state, &config).unwrap_err().starts_with("STATE_SEMANTICS_UNRESOLVED: builder_state.stateScope"));
        config.builder_state.as_mut().unwrap()["stateScope"] = json!("per_symbol");
        super::decision::validate_session_activation(&state, &config).unwrap();
        println!("U7_F2_ACTIVATION={} yaml=accepted builder_state=accepted", case["id"]);
    }
    drop(state);
    std::fs::remove_dir_all(root).unwrap();
}
