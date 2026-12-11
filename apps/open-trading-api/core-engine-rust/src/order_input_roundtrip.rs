//! The gateway returns the core's exact original signed bytes, never new bounds.
use super::ExecutionWindow;
use anyhow::{Context, Result};
use base64::Engine;
use chrono::{DateTime, Utc};
use serde::Deserialize;
use serde_json::Value;

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Proof {
    pub raw_base64: String,
    pub signature: String,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Envelope {
    schema_version: u32,
    request_id: String,
    #[serde(default)]
    operation_id: Option<String>,
    issued_at_utc: i64,
    end_utc: i64,
    input_valid_until_utc: i64,
    input_validity_reason: String,
    market: String,
    provider: String,
    profile: String,
    user_id: String,
    order: Value,
}
pub(crate) struct Bounds {
    end: i64,
    input: i64,
}
impl Bounds {
    pub(crate) fn check_deadlines(&self, now: DateTime<Utc>) -> Result<()> {
        ExecutionWindow::new(1, self.end)
            .with_input_validity(self.input)
            .check(now)
    }
    pub(crate) fn apply(
        &self,
        window: Option<ExecutionWindow>,
        now: DateTime<Utc>,
    ) -> Result<Option<ExecutionWindow>> {
        let mut window = window.context("missing US session window")?;
        window.end_utc = window.end_utc.min(self.end);
        window = window.with_input_validity(self.input);
        window.check(now)?;
        Ok(Some(window))
    }
}
fn scalar<'a>(v: &'a Value, key: &str) -> Result<&'a Value> {
    let value = v.get(key).context("signed command field unavailable")?;
    anyhow::ensure!(
        value.is_string() || value.is_number(),
        "invalid signed command field"
    );
    Ok(value)
}
pub(crate) struct Authenticated(Envelope);
pub(crate) fn authenticate(proof: &Proof, now: DateTime<Utc>) -> Result<Authenticated> {
    let raw = base64::engine::general_purpose::STANDARD
        .decode(&proof.raw_base64)
        .context("invalid internal order proof")?;
    anyhow::ensure!(
        raw.len() <= 65536 && super::verify_gateway_order_input(&raw, &proof.signature)?,
        "invalid internal order proof"
    );
    let v = crate::n18_order_guard::strict_json(&raw)?;
    let e: Envelope = serde_json::from_value(v)?;
    let operation = e
        .operation_id
        .as_deref()
        .is_some_and(|operation| !operation.is_empty());
    let reason = e.input_validity_reason.as_str();
    let scope_ok = match (e.market.as_str(), e.provider.as_str()) {
        // Existing US path.
        ("us", "kis") => {
            reason == "decision_input" && e.end_utc > 0 && e.input_valid_until_utc > 0
        }
        // Watch-bot KIS domestic orders and registered stop commands.
        ("kr", "kis") => match reason {
            "decision_input" => e.end_utc > 0 && e.input_valid_until_utc > 0,
            "stop_restore" => operation && e.end_utc > 0 && e.input_valid_until_utc == 0,
            "dependent_stop_cancel" => operation && e.input_valid_until_utc > 0,
            "orphan_cancel" => operation && e.input_valid_until_utc == 0,
            _ => false,
        },
        _ => false,
    };
    anyhow::ensure!(
        e.schema_version == 1
            && !e.request_id.is_empty()
            && e.request_id.len() <= 256
            && !e.user_id.is_empty()
            && e.user_id.len() <= 128
            && !e.user_id.contains(['\r', '\n', '\0'])
            && e.profile == "prod"
            && scope_ok
            && e.issued_at_utc > 0
            && e.issued_at_utc <= now.timestamp() + 60,
        "invalid internal order scope"
    );
    // Gateway admission already enforces issuance freshness and durable request-ID
    // claiming. Waiting afterwards must be judged by the signed input limit.
    Ok(Authenticated(e))
}
impl Authenticated {
    pub(crate) fn reason(&self) -> &str {
        &self.0.input_validity_reason
    }

    pub(crate) fn signed_venue(&self) -> Option<&str> {
        self.0.order["venue"]
            .as_str()
            .map(str::trim)
            .filter(|venue| !venue.is_empty())
    }

    pub(crate) fn signed_ord_dvsn(&self) -> Option<&str> {
        self.0.order["ord_dvsn"]
            .as_str()
            .map(str::trim)
            .filter(|dvsn| !dvsn.is_empty())
    }

    pub(crate) fn bind(
        &self,
        path: &str,
        tr: &str,
        body: &Value,
        account: &str,
        product: &str,
    ) -> Result<Bounds> {
        let e = &self.0;
        let side = e.order["ord_dv"]
            .as_str()
            .context("signed order side unavailable")?;
        anyhow::ensure!(
            matches!(side, "buy" | "sell") && e.order["order_dv"] == side,
            "signed side mismatch"
        );
        let session = e.order["session"]
            .as_str()
            .context("signed session unavailable")?;
        let expected_path = if session == "daytime" {
            "/uapi/overseas-stock/v1/trading/daytime-order"
        } else {
            anyhow::ensure!(
                matches!(session, "pre" | "premarket" | "regular" | "after"),
                "invalid signed session"
            );
            "/uapi/overseas-stock/v1/trading/order"
        };
        let matrix: Value =
            serde_json::from_slice(include_bytes!("generated_kis_us_order_tr.json"))?;
        anyhow::ensure!(
            path == expected_path && matrix[path][side]["real"].as_str() == Some(tr),
            "signed TR/side mismatch"
        );
        anyhow::ensure!(
            matches!(
                e.order["OVRS_EXCG_CD"].as_str(),
                Some("NASD" | "NYSE" | "AMEX")
            ),
            "not a US signed command"
        );
        // Verify the outgoing business fields, without rebuilding or selecting a TR.
        for key in [
            "PDNO",
            "ORD_QTY",
            "OVRS_ORD_UNPR",
            "OVRS_EXCG_CD",
            "ORD_DVSN",
            "ORD_SVR_DVSN_CD",
        ] {
            anyhow::ensure!(
                scalar(&e.order, key)? == scalar(body, key)?,
                "signed command mismatch"
            );
        }
        for key in ["CTAC_TLNO", "MGCO_APTM_ODNO", "SLL_TYPE", "session"] {
            anyhow::ensure!(e.order.get(key) == body.get(key), "signed command mismatch");
        }
        for (key, value) in body.as_object().context("invalid outgoing command")? {
            if key != "CANO" && key != "ACNT_PRDT_CD" {
                anyhow::ensure!(e.order.get(key) == Some(value), "signed command mismatch");
            }
        }
        for (key, configured) in [("CANO", account), ("ACNT_PRDT_CD", product)] {
            anyhow::ensure!(
                !configured.is_empty() && body[key].as_str() == Some(configured),
                "signed account mismatch"
            );
            if let Some(original) = e.order.get(key) {
                anyhow::ensure!(
                    original.as_str() == Some(configured),
                    "signed account mismatch"
                );
            }
        }
        Ok(Bounds {
            end: e.end_utc,
            input: e.input_valid_until_utc,
        })
    }

    /// KIS domestic signed command → session/input bounds. The envelope order is
    /// the gateway's watch-bot command (stock_code/action/quantity/stop_price…),
    /// so every field is checked against the exact `kis_rest::OrderRequest`.
    pub(crate) fn bind_domestic_execute(
        &self,
        order: &crate::kis_rest::OrderRequest,
        configured_account: &str,
        configured_product: &str,
    ) -> Result<DomesticBounds> {
        let e = &self.0;
        anyhow::ensure!(
            e.market == "kr"
                && e.provider == "kis"
                && matches!(e.input_validity_reason.as_str(), "decision_input" | "stop_restore"),
            "not a domestic execute command"
        );
        anyhow::ensure!(
            e.order["stock_code"].as_str() == Some(order.code.as_str()),
            "signed stock mismatch"
        );
        let action = e.order["action"]
            .as_str()
            .context("signed action unavailable")?;
        let expected_side = match order.side {
            crate::kis_rest::Side::Buy => "buy",
            crate::kis_rest::Side::Sell => "sell",
        };
        anyhow::ensure!(
            action.eq_ignore_ascii_case(expected_side),
            "signed side mismatch"
        );
        anyhow::ensure!(
            e.order["quantity"].as_u64() == Some(order.qty),
            "signed quantity mismatch"
        );
        let signed_stop = e.order["stop_price"].as_u64().unwrap_or(0);
        let order_stop = order.cndt_pric.filter(|price| *price > 0);
        anyhow::ensure!(
            (signed_stop > 0).then_some(signed_stop) == order_stop,
            "signed stop mismatch"
        );
        if signed_stop > 0 {
            anyhow::ensure!(
                order.ord_dvsn == crate::kis_rest::kis_stop_ord_dvsn(),
                "signed stop division mismatch"
            );
        }
        if let Some(venue) = e.order["venue"]
            .as_str()
            .map(str::trim)
            .filter(|venue| !venue.is_empty())
        {
            anyhow::ensure!(
                venue.eq_ignore_ascii_case(order.excg_id.trim()),
                "signed venue mismatch"
            );
        }
        if e.order["order_type"].as_str() == Some("limit") {
            let signed_price = e.order["price"].as_u64().unwrap_or(0);
            if signed_price > 0 {
                let expected = if matches!(order.ord_dvsn.as_str(), "05" | "06") {
                    0
                } else {
                    signed_price
                };
                anyhow::ensure!(order.price == expected, "signed price mismatch");
            }
        }
        anyhow::ensure!(
            !configured_account.is_empty()
                && !configured_product.is_empty()
                && order.account == configured_account
                && order.product_code == configured_product,
            "signed account mismatch"
        );
        Ok(DomesticBounds {
            end: e.end_utc,
            input: e.input_valid_until_utc,
            reason: e.input_validity_reason.clone(),
        })
    }

    /// KIS domestic stop cancellation command binding. The public cancel request's
    /// venue is never trusted; this only proves the signed stop fields.
    pub(crate) fn bind_domestic_cancel(
        &self,
        cancel: &crate::kis_rest::CancelRequest,
        configured_account: &str,
        configured_product: &str,
    ) -> Result<DomesticBounds> {
        let e = &self.0;
        anyhow::ensure!(
            e.market == "kr"
                && e.provider == "kis"
                && matches!(
                    e.input_validity_reason.as_str(),
                    "dependent_stop_cancel" | "orphan_cancel"
                ),
            "not a domestic cancel command"
        );
        // Each identity must be present in the signed body and match; a body
        // that omits it would otherwise bind nothing.
        let signed_match = |keys: [&str; 2], actual: &str, what: &'static str| -> Result<()> {
            anyhow::ensure!(!actual.is_empty(), what);
            let mut found = false;
            for key in keys {
                if let Some(value) = e.order.get(key) {
                    anyhow::ensure!(value.as_str() == Some(actual), what);
                    found = true;
                }
            }
            anyhow::ensure!(found, what);
            Ok(())
        };
        signed_match(
            ["order_no", "orgn_odno"],
            &cancel.orgn_odno,
            "signed order number mismatch",
        )?;
        signed_match(
            ["org_no", "krx_fwdg_ord_orgno"],
            &cancel.krx_fwdg_ord_orgno,
            "signed organization mismatch",
        )?;
        anyhow::ensure!(
            e.order["rvse_cncl_dvsn_cd"].as_str() == Some(cancel.rvse_cncl_dvsn_cd.as_str()),
            "signed reverse division mismatch"
        );
        anyhow::ensure!(
            e.order["ord_dvsn"].as_str() == Some(cancel.ord_dvsn.as_str()),
            "signed order division mismatch"
        );
        let venue = e.order["venue"]
            .as_str()
            .map(str::trim)
            .filter(|venue| !venue.is_empty())
            .context("signed cancel venue unavailable")?;
        anyhow::ensure!(
            venue.eq_ignore_ascii_case(cancel.excg_id.trim()),
            "signed venue mismatch"
        );
        anyhow::ensure!(
            !configured_account.is_empty()
                && !configured_product.is_empty()
                && cancel.account == configured_account
                && cancel.product_code == configured_product,
            "signed account mismatch"
        );
        Ok(DomesticBounds {
            end: e.end_utc,
            input: e.input_valid_until_utc,
            reason: e.input_validity_reason.clone(),
        })
    }
}

/// Signed domestic bounds. Each reason keeps its own deadline: a provider stop
/// restore waits on the session, a dependent stop cancel on the input window,
/// and an orphan cancel has no time bound (its registration is already proven).
pub(crate) struct DomesticBounds {
    end: i64,
    input: i64,
    reason: String,
}

impl DomesticBounds {
    pub(crate) fn reason(&self) -> &str {
        &self.reason
    }

    pub(crate) fn check_deadlines(&self, now: DateTime<Utc>) -> Result<()> {
        match self.reason.as_str() {
            "decision_input" => {
                anyhow::ensure!(self.end > 0, crate::n18_order_guard::session_denial(false));
                anyhow::ensure!(
                    self.input > 0,
                    crate::n18_order_guard::input_denial(false)
                );
                anyhow::ensure!(
                    now.timestamp() < self.input,
                    crate::n18_order_guard::input_denial(true)
                );
                anyhow::ensure!(
                    now.timestamp() < self.end,
                    crate::n18_order_guard::session_denial(true)
                );
            }
            "stop_restore" => {
                anyhow::ensure!(self.end > 0, crate::n18_order_guard::session_denial(false));
                anyhow::ensure!(
                    now.timestamp() < self.end,
                    crate::n18_order_guard::session_denial(true)
                );
            }
            "dependent_stop_cancel" => {
                anyhow::ensure!(
                    self.input > 0,
                    crate::n18_order_guard::input_denial(false)
                );
                anyhow::ensure!(
                    now.timestamp() < self.input,
                    crate::n18_order_guard::input_denial(true)
                );
            }
            "orphan_cancel" => {}
            _ => anyhow::bail!("signed command purpose unavailable"),
        }
        Ok(())
    }

    pub(crate) fn apply_execute(
        &self,
        window: Option<ExecutionWindow>,
        now: DateTime<Utc>,
    ) -> Result<Option<ExecutionWindow>> {
        anyhow::ensure!(
            matches!(self.reason.as_str(), "decision_input" | "stop_restore"),
            "not a domestic execute command"
        );
        let mut window = window.context("missing domestic session window")?;
        window.end_utc = window.end_utc.min(self.end);
        window = if self.reason == "stop_restore" {
            window.for_stop_restore()
        } else {
            window.with_input_validity(self.input)
        };
        window.check(now)?;
        Ok(Some(window))
    }
}


#[cfg(test)]
mod domestic_proof_tests {
    use super::*;
    use crate::kis_rest::{OrderRequest, Side};
    use serde_json::json;

    struct KeyEnv(Option<std::ffi::OsString>);
    impl Drop for KeyEnv {
        fn drop(&mut self) {
            match self.0.take() {
                Some(v) => std::env::set_var("FILL_STREAM_SECRET_FILE", v),
                None => std::env::remove_var("FILL_STREAM_SECRET_FILE"),
            }
        }
    }

    fn proof(reason: &str, operation: Option<&str>, end: i64, input: i64, order: Value) -> Proof {
        let raw = serde_json::to_vec(&json!({
            "schema_version": 1, "request_id": "r1", "operation_id": operation,
            "issued_at_utc": 1_000, "end_utc": end, "input_valid_until_utc": input,
            "input_validity_reason": reason, "market": "kr", "provider": "kis",
            "profile": "prod", "user_id": "fixture", "order": order,
        }))
        .unwrap();
        Proof {
            signature: crate::order_execution_window::sign_gateway_order_input(&raw).unwrap(),
            raw_base64: base64::engine::general_purpose::STANDARD.encode(raw),
        }
    }

    fn buy(qty: u64, venue: &str) -> OrderRequest {
        OrderRequest {
            _mode: "prod".into(),
            account: "12345678".into(),
            product_code: "01".into(),
            code: "005930".into(),
            side: Side::Buy,
            qty,
            price: 70_000,
            ord_dvsn: "00".into(),
            cndt_pric: None,
            excg_id: venue.into(),
        }
    }

    #[test]
    fn domestic_kis_proof_authenticates_binds_and_rejects_tampering() {
        let _guard = crate::history_cache::lock_owner_tests();
        let temp = crate::test_temp::TestTempDir::new("kr-proof");
        let key = temp.path().join("key");
        std::fs::write(&key, vec![b'k'; 64]).unwrap();
        let _restore = KeyEnv(std::env::var_os("FILL_STREAM_SECRET_FILE"));
        std::env::set_var("FILL_STREAM_SECRET_FILE", &key);
        let now = DateTime::from_timestamp(1_100, 0).unwrap();
        let order = json!({"stock_code":"005930","action":"buy","order_type":"limit",
            "quantity":3,"price":70000,"venue":"NXT"});

        let good = proof("decision_input", None, 2_000, 1_500, order.clone());
        let auth = authenticate(&good, now).unwrap();
        let bounds = auth.bind_domestic_execute(&buy(3, "NXT"), "12345678", "01").unwrap();
        assert!(bounds.check_deadlines(now).is_ok());
        // Past the signed input limit and past the signed session end.
        assert!(bounds.check_deadlines(DateTime::from_timestamp(1_500, 0).unwrap()).is_err());
        // Field / account / venue mismatches are refused.
        assert!(auth.bind_domestic_execute(&buy(4, "NXT"), "12345678", "01").is_err());
        assert!(auth.bind_domestic_execute(&buy(3, "KRX"), "12345678", "01").is_err());
        assert!(auth.bind_domestic_execute(&buy(3, "NXT"), "99999999", "01").is_err());
        // A tampered body or signature never authenticates.
        let mut other = order.clone();
        other["quantity"] = json!(30);
        let mut forged = proof("decision_input", None, 2_000, 1_500, other);
        forged.signature = good.signature.clone();
        assert!(authenticate(&forged, now).is_err());
        let mut bad_sig = proof("decision_input", None, 2_000, 1_500, order.clone());
        bad_sig.signature.replace_range(0..2, "00");
        assert!(authenticate(&bad_sig, now).is_err());
        // Registered stop reasons need an operation id and the right bounds.
        assert!(authenticate(&proof("stop_restore", None, 2_000, 0, order.clone()), now).is_err());
        assert!(authenticate(&proof("stop_restore", Some("op"), 2_000, 0, order.clone()), now).is_ok());
        assert!(authenticate(&proof("orphan_cancel", Some("op"), 0, 1_500, order.clone()), now).is_err());

        let cancel_order = json!({"order_no":"0000000017","org_no":"00950","venue":"NXT",
            "ord_dvsn":"22","rvse_cncl_dvsn_cd":"02"});
        let cancel = authenticate(
            &proof("dependent_stop_cancel", Some("op"), 0, 1_500, cancel_order),
            now,
        )
        .unwrap();
        let mut request = crate::kis_rest::CancelRequest {
            _mode: "prod".into(),
            account: "12345678".into(),
            product_code: "01".into(),
            krx_fwdg_ord_orgno: "00950".into(),
            orgn_odno: "0000000017".into(),
            excg_id: "NXT".into(),
            ord_dvsn: "22".into(),
            rvse_cncl_dvsn_cd: "02".into(),
            qty_all_ord_yn: "Y".into(),
            qty: 0,
            price: 0,
        };
        let bounds = cancel.bind_domestic_cancel(&request, "12345678", "01").unwrap();
        assert!(bounds.check_deadlines(now).is_ok());
        assert!(bounds.check_deadlines(DateTime::from_timestamp(1_500, 0).unwrap()).is_err());
        request.ord_dvsn = "00".into();
        assert!(cancel.bind_domestic_cancel(&request, "12345678", "01").is_err());
        request.ord_dvsn = "22".into();
        // Missing signed identity / venue is refused, not silently skipped.
        let full = json!({"order_no":"0000000017","org_no":"00950","venue":"NXT",
            "ord_dvsn":"22","rvse_cncl_dvsn_cd":"02"});
        for missing in ["order_no", "org_no", "venue"] {
            let mut order = full.clone();
            order.as_object_mut().unwrap().remove(missing);
            let auth = authenticate(&proof("orphan_cancel", Some("op"), 0, 0, order), now).unwrap();
            assert!(
                auth.bind_domestic_cancel(&request, "12345678", "01").is_err(),
                "signed body without {missing} was accepted"
            );
        }
        let auth = authenticate(&proof("orphan_cancel", Some("op"), 0, 0, full), now).unwrap();
        assert!(auth.bind_domestic_cancel(&request, "12345678", "01").is_ok());
    }
}
