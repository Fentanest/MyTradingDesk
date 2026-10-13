//! KIS WebSocket frame decoder.
//!
//! KIS publishes real-time quotes via a single WebSocket connection. Each
//! incoming frame is a `|` (0x7C) delimited string with the layout:
//!
//!   <encryption_flag>|<tr_id>|<count>|<body>
//!
//! where `body` is a `^` (0x5E) delimited field list whose schema depends on
//! `tr_id`. The most-used streams are:
//!
//!   H0STCNT0   국내주식 실시간 체결가
//!   H0STASP0   국내주식 실시간 호가
//!   H0STCNI0   국내주식 실시간 체결통보 (개인)
//!
//! Subscribe is sent as JSON over the same socket:
//!
//!   { "header": {"approval_key": "...", "custtype": "P", "tr_type": "1", "content-type": "utf-8"},
//!     "body":   {"input": {"tr_id": "H0STCNT0", "tr_key": "005930"}} }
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
    /// 실시간 체결가 (H0STCNT0).
    Trade,
    /// 실시간 호가 (H0STASP0).
    Asking,
    /// 체결통보 (H0STCNI0).
    Notice,
    /// Anything else we recognized but don't decode yet.
    Other(String),
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TradeTick {
    pub code: String,
    pub time_hhmmss: String,
    pub price: f64,
    pub volume: f64,
    pub change: f64,
    pub change_pct: f64,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub accumulated_volume: f64,
    pub turnover: f64,
    pub strength: f64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub market_class_code: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub market_phase: Option<DomesticMarketPhase>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum DomesticMarketPhase {
    Pre,
    Regular,
    After,
    ClosingTrade,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum AnticipatedExchange {
    Krx,
    Nxt,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AskingBook {
    pub stock_code: String,
    pub ask_prices: Vec<f64>,
    pub ask_volumes: Vec<i64>,
    pub bid_prices: Vec<f64>,
    pub bid_volumes: Vec<i64>,
    pub total_ask_volume: i64,
    pub total_bid_volume: i64,
    pub expected_price: f64,
    pub expected_volume: i64,
    pub hour_cls_code: String,
    pub timestamp: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub market_class_code: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub market_phase: Option<DomesticMarketPhase>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub anticipated_exchange_code: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub anticipated_exchange: Option<AnticipatedExchange>,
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
    /// Filled when `kind == Trade`.
    pub trade: Option<TradeTick>,
    /// Filled when `kind == Asking`.
    pub asking: Option<AskingBook>,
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
                trade: None,
                asking: None,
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
    let wire_count = parts[2].trim().parse::<usize>().ok();
    let raw_body = parts[3].to_string();

    let kind = classify_tr_id(tr_id.as_str()).unwrap_or_else(|| match tr_id.as_str() {
        "H0STCNT0" | "H0NXCNT0" | "H0UNCNT0" | "HDFSCNT0" | "HDFFF020" | "H0IFCNT0"
        | "H0CFCNT0" | "H0MFCNT0" | "H0ZFCNT0" | "H0IOCNT0" | "H0ZOCNT0" | "H0EUCNT0"
        | "H0BJCNT0" | "H0BICNT0" => FrameKind::Trade,
        "H0STASP0" | "H0NXASP0" | "H0UNASP0" | "HDFSASP0" | "HDFSASP1" | "HDFFF010"
        | "H0IFASP0" | "H0CFASP0" | "H0MFASP0" | "H0IOASP0" | "H0EUASP0" | "H0ZFASP0"
        | "H0ZOASP0" | "H0BJASP0" => FrameKind::Asking,
        "H0STCNI0" | "H0STCNI9" | "H0GSCNI0" | "H0GSCNI9" | "H0IFCNI0" | "H0MFCNI0"
        | "H0EUCNI0" | "HDFFF1C0" | "HDFFF2C0" | "H0GFCNI0" => FrameKind::Notice,
        other => FrameKind::Other(other.to_string()),
    });

    let trade = if matches!(kind, FrameKind::Trade) {
        decode_trade(&tr_id, wire_count, &raw_body).ok()
    } else {
        None
    };
    let asking = if matches!(kind, FrameKind::Asking) {
        decode_asking(&tr_id, wire_count, &raw_body).ok()
    } else {
        None
    };
    let notice = if matches!(kind, FrameKind::Notice) {
        decode_notice(&tr_id, &raw_body).ok()
    } else {
        None
    };

    Ok(Frame {
        kind,
        tr_id,
        raw_body,
        trade,
        asking,
        notice,
    })
}

/// Decode the H0STCNT0 (체결가) body.
/// Field layout (subset of the official KIS spec) — fields are `^` separated:
///   0: MKSC_SHRN_ISCD (종목코드)
///   1: STCK_CNTG_HOUR (체결시각 HHMMSS)
///   2: STCK_PRPR (현재가)
///   4: PRDY_VRSS (전일대비)
///   5: PRDY_CTRT (전일대비율)
///  12: CNTG_VOL (체결량)
struct TradeSchema {
    code_index: usize,
    time_index: usize,
    price_index: usize,
    change_index: usize,
    change_pct_index: usize,
    volume_index: usize,
    volume_fallback_index: Option<usize>,
    open_index: Option<usize>,
    high_index: Option<usize>,
    low_index: Option<usize>,
    accumulated_volume_index: Option<usize>,
    turnover_index: Option<usize>,
    strength_index: Option<usize>,
}

fn decode_trade(tr_id: &str, wire_count: Option<usize>, body: &str) -> Result<TradeTick> {
    let f: Vec<&str> = body.split('^').collect();
    let schema = trade_schema(tr_id)
        .with_context(|| format!("trade schema not registered for tr_id={tr_id}"))?;
    let volume = parse_f64_at(&f, schema.volume_index);
    let fallback_volume = schema
        .volume_fallback_index
        .map(|index| parse_f64_at(&f, index))
        .unwrap_or(0.0);
    let market_class_code = if matches!(tr_id, "H0STCNT0" | "H0NXCNT0" | "H0UNCNT0") {
        exact_optional_code(&f, wire_count, 47, 46)
    } else {
        None
    };
    let market_phase = market_class_code.as_deref().and_then(domestic_market_phase);

    Ok(TradeTick {
        code: read_string_at(&f, schema.code_index),
        time_hhmmss: read_string_at(&f, schema.time_index),
        price: parse_f64_at(&f, schema.price_index),
        change: parse_f64_at(&f, schema.change_index),
        change_pct: parse_f64_at(&f, schema.change_pct_index),
        volume: if volume != 0.0 {
            volume
        } else {
            fallback_volume
        },
        open: schema
            .open_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        high: schema
            .high_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        low: schema
            .low_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        accumulated_volume: schema
            .accumulated_volume_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        turnover: schema
            .turnover_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        strength: schema
            .strength_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        market_class_code,
        market_phase,
    })
}

/// Decode the H0STASP0 (호가) body.
struct AskingSchema {
    code_index: usize,
    time_index: usize,
    hour_cls_index: Option<usize>,
    ask_price_indexes: &'static [usize],
    bid_price_indexes: &'static [usize],
    ask_volume_indexes: &'static [usize],
    bid_volume_indexes: &'static [usize],
    total_ask_index: Option<usize>,
    total_bid_index: Option<usize>,
    expected_price_index: Option<usize>,
    expected_volume_index: Option<usize>,
}

fn decode_asking(tr_id: &str, wire_count: Option<usize>, body: &str) -> Result<AskingBook> {
    let f: Vec<&str> = body.split('^').collect();
    let schema = asking_schema(tr_id)
        .with_context(|| format!("asking schema not registered for tr_id={tr_id}"))?;
    let ask_prices = schema
        .ask_price_indexes
        .iter()
        .map(|index| parse_f64_at(&f, *index))
        .collect::<Vec<_>>();
    let bid_prices = schema
        .bid_price_indexes
        .iter()
        .map(|index| parse_f64_at(&f, *index))
        .collect::<Vec<_>>();
    let ask_volumes = schema
        .ask_volume_indexes
        .iter()
        .map(|index| parse_i64_at(&f, *index))
        .collect::<Vec<_>>();
    let bid_volumes = schema
        .bid_volume_indexes
        .iter()
        .map(|index| parse_i64_at(&f, *index))
        .collect::<Vec<_>>();
    let total_ask_volume = schema
        .total_ask_index
        .map(|index| parse_i64_at(&f, index))
        .unwrap_or_else(|| ask_volumes.iter().sum());
    let total_bid_volume = schema
        .total_bid_index
        .map(|index| parse_i64_at(&f, index))
        .unwrap_or_else(|| bid_volumes.iter().sum());
    let market_class_code = if tr_id == "H0STASP0" {
        exact_optional_code(&f, wire_count, 63, 62)
    } else {
        None
    };
    let market_phase = market_class_code.as_deref().and_then(domestic_market_phase);
    let anticipated_exchange_code = if tr_id == "H0UNASP0" {
        exact_optional_code(&f, wire_count, 66, 65)
    } else {
        None
    };
    let anticipated_exchange = anticipated_exchange_code
        .as_deref()
        .and_then(anticipated_exchange);

    Ok(AskingBook {
        stock_code: read_string_at(&f, schema.code_index),
        timestamp: read_string_at(&f, schema.time_index),
        hour_cls_code: schema
            .hour_cls_index
            .map(|index| read_string_at(&f, index))
            .unwrap_or_default(),
        ask_prices,
        bid_prices,
        ask_volumes,
        bid_volumes,
        total_ask_volume,
        total_bid_volume,
        expected_price: schema
            .expected_price_index
            .map(|index| parse_f64_at(&f, index))
            .unwrap_or(0.0),
        expected_volume: schema
            .expected_volume_index
            .map(|index| parse_i64_at(&f, index))
            .unwrap_or(0),
        market_class_code,
        market_phase,
        anticipated_exchange_code,
        anticipated_exchange,
    })
}

fn exact_optional_code(
    fields: &[&str],
    wire_count: Option<usize>,
    expected_len: usize,
    index: usize,
) -> Option<String> {
    (wire_count == Some(1) && fields.len() == expected_len).then(|| fields[index].to_string())
}

fn domestic_market_phase(code: &str) -> Option<DomesticMarketPhase> {
    match code {
        "1" => Some(DomesticMarketPhase::Pre),
        "2" => Some(DomesticMarketPhase::Regular),
        "3" => Some(DomesticMarketPhase::After),
        "5" => Some(DomesticMarketPhase::ClosingTrade),
        _ => None,
    }
}

fn anticipated_exchange(code: &str) -> Option<AnticipatedExchange> {
    match code {
        "1" => Some(AnticipatedExchange::Krx),
        "2" => Some(AnticipatedExchange::Nxt),
        _ => None,
    }
}

fn trade_schema(tr_id: &str) -> Option<TradeSchema> {
    match tr_id {
        "H0STCNT0" | "H0NXCNT0" | "H0UNCNT0" => Some(TradeSchema {
            code_index: 0,
            time_index: 1,
            price_index: 2,
            change_index: 4,
            change_pct_index: 5,
            volume_index: 12,
            volume_fallback_index: None,
            open_index: Some(7),
            high_index: Some(8),
            low_index: Some(9),
            accumulated_volume_index: Some(13),
            turnover_index: Some(14),
            strength_index: Some(18),
        }),
        "HDFSCNT0" => Some(TradeSchema {
            code_index: 0,
            time_index: 7,
            price_index: 11,
            change_index: 13,
            change_pct_index: 14,
            volume_index: 19,
            volume_fallback_index: Some(20),
            open_index: Some(8),
            high_index: Some(9),
            low_index: Some(10),
            accumulated_volume_index: Some(20),
            turnover_index: Some(21),
            strength_index: Some(24),
        }),
        "HDFFF020" => Some(TradeSchema {
            code_index: 0,
            time_index: 8,
            price_index: 10,
            change_index: 12,
            change_pct_index: 13,
            volume_index: 11,
            volume_fallback_index: Some(17),
            open_index: None,
            high_index: None,
            low_index: None,
            accumulated_volume_index: None,
            turnover_index: None,
            strength_index: None,
        }),
        "H0IFCNT0" | "H0CFCNT0" | "H0MFCNT0" => Some(TradeSchema {
            code_index: 0,
            time_index: 1,
            price_index: 5,
            change_index: 2,
            change_pct_index: 4,
            volume_index: 9,
            volume_fallback_index: Some(10),
            open_index: None,
            high_index: None,
            low_index: None,
            accumulated_volume_index: None,
            turnover_index: None,
            strength_index: None,
        }),
        "H0ZFCNT0" | "H0IOCNT0" | "H0ZOCNT0" | "H0EUCNT0" => Some(TradeSchema {
            code_index: 0,
            time_index: 1,
            price_index: 2,
            change_index: 4,
            change_pct_index: 5,
            volume_index: 9,
            volume_fallback_index: Some(10),
            open_index: None,
            high_index: None,
            low_index: None,
            accumulated_volume_index: None,
            turnover_index: None,
            strength_index: None,
        }),
        "H0BJCNT0" | "H0BICNT0" => Some(TradeSchema {
            code_index: 0,
            time_index: 2,
            price_index: 6,
            change_index: 4,
            change_pct_index: 5,
            volume_index: 7,
            volume_fallback_index: Some(16),
            open_index: None,
            high_index: None,
            low_index: None,
            accumulated_volume_index: None,
            turnover_index: None,
            strength_index: None,
        }),
        _ => None,
    }
}

fn asking_schema(tr_id: &str) -> Option<AskingSchema> {
    match tr_id {
        "H0STASP0" | "H0NXASP0" | "H0UNASP0" => Some(AskingSchema {
            code_index: 0,
            time_index: 1,
            hour_cls_index: Some(2),
            ask_price_indexes: &[3, 4, 5, 6, 7, 8, 9, 10, 11, 12],
            bid_price_indexes: &[13, 14, 15, 16, 17, 18, 19, 20, 21, 22],
            ask_volume_indexes: &[23, 24, 25, 26, 27, 28, 29, 30, 31, 32],
            bid_volume_indexes: &[33, 34, 35, 36, 37, 38, 39, 40, 41, 42],
            total_ask_index: Some(43),
            total_bid_index: Some(44),
            expected_price_index: Some(47),
            expected_volume_index: Some(48),
        }),
        "HDFSASP0" | "HDFSASP1" => Some(AskingSchema {
            code_index: 0,
            time_index: 6,
            hour_cls_index: None,
            ask_price_indexes: &[12],
            bid_price_indexes: &[11],
            ask_volume_indexes: &[14],
            bid_volume_indexes: &[13],
            total_ask_index: Some(8),
            total_bid_index: Some(7),
            expected_price_index: None,
            expected_volume_index: None,
        }),
        "HDFFF010" => Some(AskingSchema {
            code_index: 0,
            time_index: 2,
            hour_cls_index: None,
            ask_price_indexes: &[9, 15, 21, 27, 33],
            bid_price_indexes: &[6, 12, 18, 24, 30],
            ask_volume_indexes: &[7, 13, 19, 25, 31],
            bid_volume_indexes: &[4, 10, 16, 22, 28],
            total_ask_index: None,
            total_bid_index: None,
            expected_price_index: Some(34),
            expected_volume_index: None,
        }),
        "H0IFASP0" | "H0IOASP0" | "H0CFASP0" | "H0MFASP0" | "H0EUASP0" => Some(AskingSchema {
            code_index: 0,
            time_index: 1,
            hour_cls_index: None,
            ask_price_indexes: &[2, 3, 4, 5, 6],
            bid_price_indexes: &[7, 8, 9, 10, 11],
            ask_volume_indexes: &[22, 23, 24, 25, 26],
            bid_volume_indexes: &[27, 28, 29, 30, 31],
            total_ask_index: Some(34),
            total_bid_index: Some(35),
            expected_price_index: None,
            expected_volume_index: None,
        }),
        "H0ZFASP0" => Some(AskingSchema {
            code_index: 0,
            time_index: 1,
            hour_cls_index: None,
            ask_price_indexes: &[2, 3, 4, 5, 6, 7, 8, 9, 10, 11],
            bid_price_indexes: &[12, 13, 14, 15, 16, 17, 18, 19, 20, 21],
            ask_volume_indexes: &[42, 43, 44, 45, 46, 47, 48, 49, 50, 51],
            bid_volume_indexes: &[52, 53, 54, 55, 56, 57, 58, 59, 60, 61],
            total_ask_index: Some(64),
            total_bid_index: Some(65),
            expected_price_index: None,
            expected_volume_index: None,
        }),
        "H0ZOASP0" => Some(AskingSchema {
            code_index: 0,
            time_index: 1,
            hour_cls_index: None,
            ask_price_indexes: &[2, 3, 4, 5, 6, 38, 39, 40, 41, 42],
            bid_price_indexes: &[7, 8, 9, 10, 11, 43, 44, 45, 46, 47],
            ask_volume_indexes: &[22, 23, 24, 25, 26, 58, 59, 60, 61, 62],
            bid_volume_indexes: &[27, 28, 29, 30, 31, 63, 64, 65, 66, 67],
            total_ask_index: Some(34),
            total_bid_index: Some(35),
            expected_price_index: None,
            expected_volume_index: None,
        }),
        "H0BJASP0" => Some(AskingSchema {
            code_index: 0,
            time_index: 1,
            hour_cls_index: None,
            ask_price_indexes: &[4, 10, 16, 22, 28],
            bid_price_indexes: &[5, 11, 17, 23, 29],
            ask_volume_indexes: &[6, 12, 18, 24, 30],
            bid_volume_indexes: &[7, 13, 19, 25, 31],
            total_ask_index: Some(32),
            total_bid_index: Some(33),
            expected_price_index: None,
            expected_volume_index: None,
        }),
        _ => None,
    }
}

fn parse_i64_at(fields: &[&str], index: usize) -> i64 {
    fields
        .get(index)
        .copied()
        .unwrap_or_default()
        .parse::<i64>()
        .unwrap_or(0)
}

fn parse_f64_at(fields: &[&str], index: usize) -> f64 {
    fields
        .get(index)
        .copied()
        .unwrap_or_default()
        .parse::<f64>()
        .unwrap_or(0.0)
}

fn read_string_at(fields: &[&str], index: usize) -> String {
    fields.get(index).copied().unwrap_or_default().to_string()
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
        ws_generated::WsStreamKind::Trade
        | ws_generated::WsStreamKind::ExpectedTrade
        | ws_generated::WsStreamKind::ProgramTrade => FrameKind::Trade,
        ws_generated::WsStreamKind::Asking => FrameKind::Asking,
        ws_generated::WsStreamKind::Notice => FrameKind::Notice,
        ws_generated::WsStreamKind::MarketStatus
        | ws_generated::WsStreamKind::Member
        | ws_generated::WsStreamKind::Nav
        | ws_generated::WsStreamKind::Other => FrameKind::Other(spec.key.to_string()),
    })
}

fn field(fields: &BTreeMap<String, String>, candidates: &[&str]) -> String {
    candidates
        .iter()
        .find_map(|key| fields.get(*key).filter(|value| !value.is_empty()).cloned())
        .unwrap_or_default()
}

fn parse_i64_field(fields: &BTreeMap<String, String>, candidates: &[&str]) -> i64 {
    candidates
        .iter()
        .find_map(|key| fields.get(*key))
        .and_then(|value| value.parse::<i64>().ok())
        .unwrap_or(0)
}

fn parse_f64_field(fields: &BTreeMap<String, String>, candidates: &[&str]) -> f64 {
    candidates
        .iter()
        .find_map(|key| fields.get(*key))
        .and_then(|value| value.parse::<f64>().ok())
        .unwrap_or(0.0)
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
    fn decodes_trade() {
        let body = "005930^093015^70000^0^150^0.21^0^0^0^0^0^0^100";
        let raw = format!("0|H0STCNT0|001|{body}");
        let f = decode(&raw).unwrap();
        assert!(matches!(f.kind, FrameKind::Trade));
        let t = f.trade.unwrap();
        assert_eq!(t.code, "005930");
        assert_eq!(t.price, 70000.0);
        assert_eq!(t.volume, 100.0);
    }

    #[test]
    fn decodes_asking() {
        let body = "005930^093015^0^70100^70200^70300^70400^70500^70600^70700^70800^70900^71000^70000^69900^69800^69700^69600^69500^69400^69300^69200^69100^100^90^80^70^60^50^40^30^20^10^110^120^130^140^150^160^170^180^190^200^550^650^0^0^70500^300^0^0^0^1000";
        let raw = format!("0|H0STASP0|001|{body}");
        let f = decode(&raw).unwrap();
        assert!(matches!(f.kind, FrameKind::Asking));
        let asking = f.asking.unwrap();
        assert_eq!(asking.stock_code, "005930");
        assert_eq!(asking.ask_prices[0], 70100.0);
        assert_eq!(asking.bid_prices[0], 70000.0);
        assert_eq!(asking.total_ask_volume, 550);
        assert_eq!(asking.expected_price, 70500.0);
    }

    #[test]
    fn n18_a1f_trade_metadata_requires_single_exact_current_record() {
        let mut fields = vec!["0"; 47];
        fields[0] = "005930";
        fields[1] = "160001";
        fields[2] = "70000";
        fields[46] = "3";
        let current = decode(&format!("0|H0STCNT0|001|{}", fields.join("^"))).unwrap();
        let tick = current.trade.unwrap();
        assert_eq!(tick.market_class_code.as_deref(), Some("3"));
        assert_eq!(tick.market_phase, Some(DomesticMarketPhase::After));

        fields[46] = "9";
        let unknown = decode(&format!("0|H0UNCNT0|1|{}", fields.join("^"))).unwrap();
        let tick = unknown.trade.unwrap();
        assert_eq!(tick.market_class_code.as_deref(), Some("9"));
        assert_eq!(tick.market_phase, None);

        let legacy = decode(&format!("0|H0NXCNT0|1|{}", fields[..46].join("^"))).unwrap();
        assert!(legacy.trade.unwrap().market_class_code.is_none());
        let batch = decode(&format!("0|H0STCNT0|2|{}", fields.join("^"))).unwrap();
        assert!(batch.trade.unwrap().market_class_code.is_none());
    }

    #[test]
    fn n18_a1f_asking_metadata_keeps_market_and_exchange_codes_separate() {
        let mut krx = vec!["0"; 63];
        krx[0] = "005930";
        krx[1] = "160001";
        krx[62] = "5";
        let book = decode(&format!("0|H0STASP0|1|{}", krx.join("^")))
            .unwrap()
            .asking
            .unwrap();
        assert_eq!(book.market_class_code.as_deref(), Some("5"));
        assert_eq!(book.market_phase, Some(DomesticMarketPhase::ClosingTrade));
        assert!(book.anticipated_exchange_code.is_none());

        let mut unified = vec!["0"; 66];
        unified[0] = "005930";
        unified[1] = "160001";
        unified[65] = "2";
        let book = decode(&format!("0|H0UNASP0|001|{}", unified.join("^")))
            .unwrap()
            .asking
            .unwrap();
        assert_eq!(book.anticipated_exchange_code.as_deref(), Some("2"));
        assert_eq!(book.anticipated_exchange, Some(AnticipatedExchange::Nxt));
        assert!(book.market_class_code.is_none());

        unified[65] = "X";
        let unknown = decode(&format!("0|H0UNASP0|1|{}", unified.join("^")))
            .unwrap()
            .asking
            .unwrap();
        assert_eq!(unknown.anticipated_exchange_code.as_deref(), Some("X"));
        assert_eq!(unknown.anticipated_exchange, None);
        let batch = decode(&format!("0|H0UNASP0|2|{}", unified.join("^")))
            .unwrap()
            .asking
            .unwrap();
        assert!(batch.anticipated_exchange_code.is_none());
    }

    #[test]
    fn subscribe_payload_shape() {
        let p = subscribe_payload("APR-KEY", "H0STCNT0", "005930", true);
        assert_eq!(p["header"]["tr_type"], "1");
        assert_eq!(p["body"]["input"]["tr_key"], "005930");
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
