//! KIS WebSocket frame decoder for execution notices.
//!
//! Market-data subscriptions (quotes/orderbooks) are rejected before they reach
//! the upstream socket (`ws.rs::require_kis_execution_notice`), so this module
//! decodes only the execution-notice TRs in `KIS_EXECUTION_NOTICE_TR_IDS`.
//! Other TRs are preserved as `FrameKind::Other` for diagnostics.
//!
//! Each incoming frame is a `|` (0x7C) delimited string with the layout:
//!
//!   <encryption_flag>|<tr_id>|<count>|<body>
//!
//! where `body` is a `^` (0x5E) delimited field list whose schema depends on
//! `tr_id`. Subscribe is sent as JSON over the same socket:
//!
//!   { "header": {"approval_key": "...", "custtype": "P", "tr_type": "1", "content-type": "utf-8"},
//!     "body":   {"input": {"tr_id": "H0STCNI0", "tr_key": "dttest11"}} }
//!
//! `approval_key` is obtained from a separate REST call `/oauth2/Approval`
//! (different from the standard access token). Subscriptions can be canceled
//! by re-sending with `tr_type: "2"`.
//!
//! Module-wide dead-code suppression is intentionally rejected; supported frame
//! decoders remain wired or tested and obsolete protocol helpers are removed.

use std::collections::BTreeMap;

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use serde_json::json;

use crate::ws_generated;

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub enum FrameKind {
    /// PINGPONG or system frame.
    System,
    /// 체결통보 (H0STCNI0 등).
    Notice,
    /// Anything else we recognized but don't decode yet.
    Other(String),
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Notice {
    pub tr_id: String,
    pub account_no: String,
    pub order_no: String,
    pub original_order_no: String,
    pub symbol: String,
    pub side: String,
    pub fill_qty: i64,
    pub fill_price: f64,
    pub fill_time: String,
    pub order_qty: i64,
    pub is_fill: bool,
    pub is_rejected: bool,
    pub is_accepted: bool,
    pub name: String,
    pub fields: BTreeMap<String, String>,
}

/// Complete runtime inventory of KIS execution notices. H0GFCNI0 is a
/// supported encrypted fill-notice alias even though the upstream generated
/// sample registry omits it, so admission and decoding share this explicit
/// inventory instead of silently depending on generated quote metadata.
pub const KIS_EXECUTION_NOTICE_TR_IDS: &[&str] = &[
    "H0STCNI0", "H0STCNI9", "H0GSCNI0", "H0GSCNI9", "H0IFCNI0", "H0MFCNI0", "H0EUCNI0", "HDFFF1C0",
    "HDFFF2C0", "H0GFCNI0",
];

pub fn is_execution_notice_tr_id(tr_id: &str) -> bool {
    let normalized = tr_id.trim().to_ascii_uppercase();
    KIS_EXECUTION_NOTICE_TR_IDS.contains(&normalized.as_str())
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Frame {
    pub kind: FrameKind,
    pub tr_id: String,
    pub raw_body: String,
    /// Filled when `kind == Notice`.
    pub notice: Option<Notice>,
}

/// Build the JSON subscription payload for one stock.
pub fn subscribe_payload(
    approval_key: &str,
    tr_id: &str,
    code: &str,
    on: bool,
) -> serde_json::Value {
    json!({
        "header": {
            "approval_key": approval_key,
            "custtype": "P",
            "tr_type": if on { "1" } else { "2" },
            "content-type": "utf-8",
        },
        "body": {
            "input": {
                "tr_id": tr_id,
                "tr_key": code,
            }
        }
    })
}

/// Decode a raw WebSocket text frame.
pub fn decode(text: &str) -> Result<Frame> {
    // PINGPONG and JSON status frames begin with `{`
    if let Some(c) = text.trim_start().chars().next() {
        if c == '{' {
            return Ok(Frame {
                kind: FrameKind::System,
                tr_id: String::new(),
                raw_body: text.to_string(),
                notice: None,
            });
        }
    }

    let parts: Vec<&str> = text.splitn(4, '|').collect();
    if parts.len() < 4 {
        anyhow::bail!("malformed frame: not enough pipe-delimited fields");
    }
    // parts[0] = encrypt flag, parts[1] = tr_id, parts[2] = count, parts[3] = body
    let tr_id = parts[1].to_string();
    let raw_body = parts[3].to_string();

    let kind = classify_tr_id(tr_id.as_str()).unwrap_or_else(|| FrameKind::Other(tr_id.clone()));
    let notice = if matches!(kind, FrameKind::Notice) {
        decode_notice(&tr_id, &raw_body).ok()
    } else {
        None
    };

    Ok(Frame {
        kind,
        tr_id,
        raw_body,
        notice,
    })
}

fn decode_notice(tr_id: &str, body: &str) -> Result<Notice> {
    let columns = notice_columns(tr_id)
        .with_context(|| format!("notice schema not registered for tr_id={tr_id}"))?;
    let values: Vec<&str> = body.split('^').collect();
    let mut fields = BTreeMap::new();
    for (index, column) in columns.iter().enumerate() {
        fields.insert(
            (*column).to_string(),
            values.get(index).copied().unwrap_or_default().to_string(),
        );
    }

    decode_notice_fields(tr_id, &fields)
}

/// Normalize the decrypted broker columns. The socket decoder and the feed's
/// GatewaySource use this same conversion after their respective wire decoders.
pub(crate) fn decode_notice_fields(
    tr_id: &str,
    fields: &BTreeMap<String, String>,
) -> Result<Notice> {
    notice_columns(tr_id)
        .with_context(|| format!("notice schema not registered for tr_id={tr_id}"))?;
    let order_no = field(fields, &["ODER_NO", "oder_no", "odno"]);
    let original_order_no = field(fields, &["OODER_NO", "ooder_no", "orgn_odno"]);
    let fill_qty = parse_i64_field(fields, &["CNTG_QTY", "cntg_qty", "ccld_qty"]);
    let fill_price = parse_f64_field(
        fields,
        &["CNTG_UNPR", "cntg_unpr", "CNTG_UNPR12", "fm_ccld_pric"],
    );
    let is_fill = match field(fields, &["CNTG_YN", "cntg_yn"]).as_str() {
        "2" => true,
        "1" => false,
        _ => tr_id == "HDFFF2C0" || fill_qty > 0,
    };

    Ok(Notice {
        tr_id: tr_id.to_string(),
        account_no: field(fields, &["ACNT_NO", "acnt_no", "acct_no"]),
        order_no,
        original_order_no,
        symbol: field(fields, &["STCK_SHRN_ISCD", "stck_shrn_iscd", "series"]),
        side: field(
            fields,
            &["SELN_BYOV_CLS", "seln_byov_cls", "sll_buy_dvsn_cd"],
        ),
        fill_qty,
        fill_price,
        fill_time: field(
            fields,
            &[
                "STCK_CNTG_HOUR",
                "stck_cntg_hour",
                "oprt_dtl_dtime",
                "ord_dtl_dtime",
            ],
        ),
        order_qty: parse_i64_field(fields, &["ODER_QTY", "oder_qty", "ord_qty"]),
        is_fill,
        is_rejected: matches!(
            field(fields, &["RFUS_YN", "rfus_yn"])
                .to_ascii_uppercase()
                .as_str(),
            "Y" | "1" | "TRUE"
        ),
        is_accepted: matches!(
            field(fields, &["ACPT_YN", "acpt_yn"])
                .to_ascii_uppercase()
                .as_str(),
            "Y" | "1" | "TRUE"
        ),
        name: field(
            fields,
            &["CNTG_ISNM40", "CNTG_ISNM", "cntg_isnm", "acnt_name"],
        ),
        fields: fields.clone(),
    })
}

fn notice_columns(tr_id: &str) -> Option<&'static [&'static str]> {
    if let Some(spec) = ws_generated::find_by_tr_id(tr_id) {
        if !spec.columns.is_empty()
            && matches!(spec.stream_kind, ws_generated::WsStreamKind::Notice)
        {
            return Some(spec.columns);
        }
    }

    match tr_id {
        "H0STCNI0" | "H0STCNI9" => Some(&[
            "CUST_ID",
            "ACNT_NO",
            "ODER_NO",
            "OODER_NO",
            "SELN_BYOV_CLS",
            "RCTF_CLS",
            "ODER_KIND",
            "ODER_COND",
            "STCK_SHRN_ISCD",
            "CNTG_QTY",
            "CNTG_UNPR",
            "STCK_CNTG_HOUR",
            "RFUS_YN",
            "CNTG_YN",
            "ACPT_YN",
            "BRNC_NO",
            "ODER_QTY",
            "ACNT_NAME",
            "ORD_COND_PRC",
            "ORD_EXG_GB",
            "POPUP_YN",
            "FILLER",
            "CRDT_CLS",
            "CRDT_LOAN_DATE",
            "CNTG_ISNM40",
            "ODER_PRC",
        ]),
        "H0GSCNI0" | "H0GSCNI9" => Some(&[
            "CUST_ID",
            "ACNT_NO",
            "ODER_NO",
            "OODER_NO",
            "SELN_BYOV_CLS",
            "RCTF_CLS",
            "ODER_KIND2",
            "STCK_SHRN_ISCD",
            "CNTG_QTY",
            "CNTG_UNPR",
            "STCK_CNTG_HOUR",
            "RFUS_YN",
            "CNTG_YN",
            "ACPT_YN",
            "BRNC_NO",
            "ODER_QTY",
            "ACNT_NAME",
            "CNTG_ISNM",
            "ODER_COND",
            "DEBT_GB",
            "DEBT_DATE",
            "START_TM",
            "END_TM",
            "TM_DIV_TP",
            "CNTG_UNPR12",
        ]),
        "H0IFCNI0" => Some(&[
            "cust_id",
            "acnt_no",
            "oder_no",
            "ooder_no",
            "seln_byov_cls",
            "rctf_cls",
            "oder_kind2",
            "stck_shrn_iscd",
            "cntg_qty",
            "cntg_unpr",
            "stck_cntg_hour",
            "rfus_yn",
            "cntg_yn",
            "acpt_yn",
            "brnc_no",
            "oder_qty",
            "acnt_name",
            "cntg_isnm",
            "oder_cond",
            "ord_grp",
            "ord_grpseq",
            "order_prc",
        ]),
        "H0MFCNI0" | "H0EUCNI0" => Some(&[
            "cust_id",
            "acnt_no",
            "oder_no",
            "ooder_no",
            "seln_byov_cls",
            "rctf_cls",
            "oder_kind2",
            "stck_shrn_iscd",
            "cntg_qty",
            "cntg_unpr",
            "stck_cntg_hour",
            "rfus_yn",
            "cntg_yn",
            "acpt_yn",
            "brnc_no",
            "oder_qty",
            "acnt_name",
            "cntg_isnm",
            "oder_cond",
        ]),
        "HDFFF1C0" => Some(&[
            "acct_no",
            "ord_dt",
            "odno",
            "orgn_ord_dt",
            "orgn_odno",
            "series",
            "rvse_cncl_dvsn_cd",
            "sll_buy_dvsn_cd",
            "cplx_ord_dvsn_cd",
            "prce_tp",
            "fm_excg_rcit_dvsn_cd",
            "ord_qty",
            "fm_lmt_pric",
            "fm_stop_ord_pric",
            "tot_ccld_qty",
            "tot_ccld_uv",
            "ord_remq",
            "fm_ord_grp_dt",
            "ord_grp_stno",
            "ord_dtl_dtime",
            "oprt_dtl_dtime",
            "work_empl",
            "crcy_cd",
            "lqd_yn",
            "lqd_lmt_pric",
            "lqd_stop_pric",
            "trd_cond",
            "term_ord_vald_dtime",
            "spec_tp",
            "ecis_rsvn_ord_yn",
            "fuop_item_dvsn_cd",
            "auto_ord_dvsn_cd",
        ]),
        "HDFFF2C0" | "H0GFCNI0" => Some(&[
            "acct_no",
            "ord_dt",
            "odno",
            "orgn_ord_dt",
            "orgn_odno",
            "series",
            "rvse_cncl_dvsn_cd",
            "sll_buy_dvsn_cd",
            "cplx_ord_dvsn_cd",
            "prce_tp",
            "fm_excg_rcit_dvsn_cd",
            "ord_qty",
            "fm_lmt_pric",
            "fm_stop_ord_pric",
            "tot_ccld_qty",
            "tot_ccld_uv",
            "ord_remq",
            "fm_ord_grp_dt",
            "ord_grp_stno",
            "ord_dtl_dtime",
            "oprt_dtl_dtime",
            "work_empl",
            "ccld_dt",
            "ccno",
            "api_ccno",
            "ccld_qty",
            "fm_ccld_pric",
            "crcy_cd",
            "trst_fee",
            "ord_mdia_online_yn",
            "fm_ccld_amt",
            "fuop_item_dvsn_cd",
        ]),
        _ => None,
    }
}

fn classify_tr_id(tr_id: &str) -> Option<FrameKind> {
    if is_execution_notice_tr_id(tr_id) {
        return Some(FrameKind::Notice);
    }
    let spec = ws_generated::find_by_tr_id(tr_id)?;
    Some(match spec.stream_kind {
        ws_generated::WsStreamKind::Notice => FrameKind::Notice,
        // Quotes/orderbooks are not subscribed; keep them as diagnostics only.
        _ => FrameKind::Other(spec.key.to_string()),
    })
}

fn field(fields: &BTreeMap<String, String>, candidates: &[&str]) -> String {
    candidates
        .iter()
        .find_map(|key| fields.get(*key).filter(|value| !value.is_empty()).cloned())
        .unwrap_or_default()
}

fn parse_field<T: std::str::FromStr + Default>(fields: &BTreeMap<String, String>, candidates: &[&str]) -> T {
    candidates
        .iter()
        .find_map(|key| fields.get(*key))
        .and_then(|value| value.parse().ok())
        .unwrap_or_default()
}

fn parse_i64_field(fields: &BTreeMap<String, String>, candidates: &[&str]) -> i64 {
    parse_field(fields, candidates)
}

fn parse_f64_field(fields: &BTreeMap<String, String>, candidates: &[&str]) -> f64 {
    parse_field(fields, candidates)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decodes_pingpong() {
        let f = decode(r#"{"header":{"tr_id":"PINGPONG"}}"#).unwrap();
        assert!(matches!(f.kind, FrameKind::System));
    }

    #[test]
    fn subscribe_payload_shape() {
        let p = subscribe_payload("APR-KEY", "H0STCNI0", "dttest11", true);
        assert_eq!(p["header"]["tr_type"], "1");
        assert_eq!(p["body"]["input"]["tr_key"], "dttest11");
    }

    #[test]
    fn decodes_notice() {
        let body = "cust1^12345678^1001^0999^02^00^00^00^005930^3^70100^093015^N^2^Y^001^3^acct^0^KRX^N^^00^^Samsung Elec^70100";
        let raw = format!("0|H0STCNI0|001|{body}");
        let f = decode(&raw).unwrap();

        assert!(matches!(f.kind, FrameKind::Notice));
        let notice = f.notice.unwrap();
        assert_eq!(notice.account_no, "12345678");
        assert_eq!(notice.order_no, "1001");
        assert_eq!(notice.symbol, "005930");
        assert_eq!(notice.fill_qty, 3);
        assert!(notice.is_fill);
        assert!(notice.is_accepted);
    }

    #[test]
    fn all_execution_notice_trs_are_registry_or_decoder_notices() {
        for tr_id in KIS_EXECUTION_NOTICE_TR_IDS {
            assert!(matches!(classify_tr_id(tr_id), Some(FrameKind::Notice)));
            assert!(
                notice_columns(tr_id).is_some(),
                "missing notice decoder schema: {tr_id}"
            );
            let frame = decode(&format!("0|{tr_id}|001|fixture")).unwrap();
            assert!(matches!(frame.kind, FrameKind::Notice));
        }
    }
}
