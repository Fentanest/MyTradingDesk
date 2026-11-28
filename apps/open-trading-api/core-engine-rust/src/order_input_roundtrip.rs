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
    anyhow::ensure!(
        e.schema_version == 1
            && !e.request_id.is_empty()
            && e.request_id.len() <= 256
            && !e.user_id.is_empty()
            && e.user_id.len() <= 128
            && !e.user_id.contains(['\r', '\n', '\0'])
            && e.market == "us"
            && e.provider == "kis"
            && e.profile == "prod"
            && e.input_validity_reason == "decision_input"
            && e.end_utc > 0
            && e.input_valid_until_utc > 0
            && e.issued_at_utc > 0
            && e.issued_at_utc <= now.timestamp() + 60,
        "invalid internal order scope"
    );
    // Gateway admission already enforces issuance freshness and durable request-ID
    // claiming. Waiting afterwards must be judged by the signed input limit.
    Ok(Authenticated(e))
}
impl Authenticated {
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
}
