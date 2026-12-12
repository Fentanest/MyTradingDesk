use serde::Deserialize;

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayRealtimeStatusResponse {
    #[serde(default)]
    pub(super) entry_safety: GatewayEntrySafety,
    #[serde(default)]
    pub(super) configured: bool,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayActiveVIResponse {
    #[serde(default)]
    pub(super) entry_safety: GatewayEntrySafety,
    pub(super) active: Vec<GatewayVI>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayVI {
    #[serde(default)]
    pub(super) code: String,
    #[serde(default)]
    #[allow(dead_code)] // Wire listing detail; candidate listing comes from its confirmed coordinate.
    pub(super) market: String,
    #[serde(default)]
    pub(super) axis: String,
    #[serde(default)]
    pub(super) active: bool,
    #[serde(default)]
    pub(super) kis_exch_cls_code: String,
    #[serde(default)]
    pub(super) business_date: String,
}

#[derive(Debug, Clone, Deserialize)]
pub(super) struct GatewayHoldingsResponse {
    pub(super) data: Vec<GatewayHolding>,
}

#[derive(Debug, Clone, Deserialize)]
pub(super) struct GatewayHolding {
    pub(super) stock_code: String,
    #[serde(default)]
    pub(super) stock_name: String,
    pub(super) quantity: u64,
    /// Broker-reported immediately sellable quantity when that account API
    /// exposes it. A missing value falls back to total account quantity only
    /// as a conservative ceiling; it never defines job ownership.
    #[serde(default)]
    pub(super) available_quantity: Option<u64>,
    /// SW-INT2-F2: the gateway sends null for an unknown amount. None blocks
    /// new buys for the symbol (weight unknown); sells and protection use the
    /// quantity only and keep running. Never read as 0.
    #[serde(default)]
    pub(super) avg_price: Option<u64>,
    #[serde(default)]
    pub(super) current_price: Option<u64>,
    #[serde(default)]
    pub(super) eval_amount: Option<u64>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayBalanceSummaryResponse {
    pub(super) data: GatewayBalanceSummaryInput,
    /// 응답 최상위에 시각이 오는 게이트웨이도 받는다(`data.updated_at` 이 우선).
    #[serde(default, alias = "synced_at", alias = "cached_at")]
    pub(super) updated_at: Option<String>,
}

/// Wire values may be absent/null. Only a complete snapshot is admitted to the
/// existing numeric sizing/accounting consumers; unknown is never converted to 0.
#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayBalanceSummaryInput {
    // None = old gateway omitted the key; Some(None) = explicit unknown.
    #[serde(default, deserialize_with = "present_settlement_deposit")]
    pub(super) settlement_deposit: Option<Option<u64>>,
    pub(super) deposit: Option<u64>,
    pub(super) total_eval: Option<u64>,
    pub(super) purchase_amount: Option<u64>,
    pub(super) eval_amount: Option<u64>,
    /// 게이트웨이가 잔고를 증권사에서 읽은 시각(RFC3339). 없으면 이번 조회 시각.
    #[serde(default, alias = "synced_at", alias = "cached_at")]
    pub(super) updated_at: Option<String>,
    #[serde(default)]
    pub(super) cash_state: String,
    #[serde(default)]
    pub(super) valuation_status: String,
}

fn present_settlement_deposit<'de, D: serde::Deserializer<'de>>(
    deserializer: D,
) -> Result<Option<Option<u64>>, D::Error> {
    Option::<u64>::deserialize(deserializer).map(Some)
}

impl GatewayBalanceSummaryInput {
    pub(super) fn confirmed_domestic(self, provider: &str) -> Option<GatewayBalanceSummary> {
        let settlement_key_absent = self.settlement_deposit.is_none();
        let mut summary = self.confirmed()?;
        // Older LS gateways expose D+2 cash as deposit = t0424.sunamt1.
        // Prefer the explicit wire value, including zero. Never infer cash.
        if provider == "ls" && settlement_key_absent {
            summary.settlement_deposit = Some(summary.deposit);
        }
        Some(summary)
    }

    /// US account: the same `confirmed()` gate as the domestic route, fed from
    /// the gateway's `inquire-balance` `output2` (WTS #145). Unlike KR, an old
    /// gateway that omits `valuation_status` is NOT trusted: the status must be
    /// `complete`, the cash `actual`/`available`/`confirmed`, and total/cash/
    /// holdings valuation finite non-negative numbers. A missing or unparsable
    /// observation time stays visible to `confirmed()` as `observed_at: None`
    /// (stale, fail-closed) and is never replaced with the current time.
    pub(super) fn confirmed_overseas(
        balance: &serde_json::Value,
        money: super::market::WatchBotMoney,
        deposit: Option<u64>,
        purchase_amount: Option<u64>,
    ) -> Option<GatewayBalanceSummary> {
        let output2 = balance.get("output2")?;
        let text = |key: &str| output2.get(key).and_then(serde_json::Value::as_str).unwrap_or_default().trim();
        if text("valuation_status") != "complete"
            || !matches!(text("cash_state"), "actual" | "available" | "confirmed") {
            return None;
        }
        let amount = |key: &str| -> Option<u64> {
            let value = match output2.get(key)? {
                serde_json::Value::Number(n) => n.as_f64()?,
                serde_json::Value::String(s) => s.replace(',', "").trim().parse::<f64>().ok()?,
                _ => return None,
            };
            (value.is_finite() && value >= 0.0).then(|| money.to_ledger(value))
        };
        let tot_evlu_amt = amount("tot_evlu_amt")?;
        let cash = amount("cash_amount")?;
        let total = amount("total_eval")?;
        let observed = ["cached_at", "updated_at", "synced_at"].iter()
            .find_map(|key| output2.get(*key).or_else(|| balance.get(*key)).and_then(serde_json::Value::as_str))
            .unwrap_or_default();
        GatewayBalanceSummaryInput {
            settlement_deposit: Some(Some(cash)),
            deposit,
            total_eval: Some(total),
            purchase_amount,
            eval_amount: Some(tot_evlu_amt),
            updated_at: Some(observed.to_string()),
            cash_state: text("cash_state").to_string(),
            valuation_status: "complete".to_string(),
        }.confirmed()
    }

    pub(super) fn confirmed(self) -> Option<GatewayBalanceSummary> {
        if !matches!(self.cash_state.as_str(), "" | "actual" | "available" | "confirmed")
            || !matches!(self.valuation_status.as_str(), "" | "complete") {
            return None;
        }
        Some(GatewayBalanceSummary {
            deposit: self.deposit?, total_eval: Some(self.total_eval?),
            purchase_amount: self.purchase_amount?, eval_amount: self.eval_amount?,
            settlement_deposit: self.settlement_deposit.flatten(),
            // 시각 필드가 있는데 해석되지 않으면 None → 낡음(fail-closed).
            observed_at: match self.updated_at.as_deref() {
                None => Some(chrono::Utc::now()),
                Some(raw) => chrono::DateTime::parse_from_rfc3339(raw.trim())
                    .ok()
                    .map(|t| t.with_timezone(&chrono::Utc)),
            },
        })
    }
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayBalanceSummary {
    /// Cash on the holdings settlement basis, supplied by the gateway.
    /// Missing/null stays unknown; it must not become zero.
    #[serde(default)]
    pub(super) settlement_deposit: Option<u64>,
    #[serde(default)]
    pub(super) deposit: u64,
    #[serde(default)]
    // Overseas buying power + holdings is not confirmed account equity.
    pub(super) total_eval: Option<u64>,
    #[serde(default)]
    pub(super) purchase_amount: u64,
    #[serde(default)]
    pub(super) eval_amount: u64,
    /// 이 잔고를 관측한 시각. `None` = 시각 미확인(총자산 신선도 판정에서 낡음).
    #[serde(default)]
    pub(super) observed_at: Option<chrono::DateTime<chrono::Utc>>,
}

#[derive(Debug, Clone, Deserialize)]
pub(super) struct GatewayPendingResponse {
    pub(super) data: GatewayPendingData,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayPendingData {
    pub(super) orders: Vec<GatewayPendingOrder>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayPendingOrder {
    #[serde(default)]
    pub(super) order_no: String,
    #[serde(default)]
    pub(super) org_no: String,
    /// P2-F2: original response venue, empty when the broker did not provide it.
    #[serde(default)]
    pub(super) venue: String,
    /// 원주문 주문구분 원문(`ord_dvsn_cd`). 구 응답에는 없을 수 있다.
    #[serde(default)]
    pub(super) ord_dvsn_cd: String,

    #[serde(default)]
    pub(super) stock_code: String,
    #[serde(default)]
    pub(super) unfilled_qty: u64,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayOrderHistoryResponse {
    #[serde(default)]
    pub(super) stale: bool,
    pub(super) data: GatewayOrderHistoryData,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayOrderHistoryData {
    #[serde(default)]
    pub(super) stale: bool,
    pub(super) orders: Vec<GatewayOrderHistoryOrder>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayOrderHistoryOrder {
    #[serde(default)]
    pub(super) order_no: String,
    #[serde(default)]
    pub(super) stock_code: String,
    #[serde(default)]
    pub(super) stock_name: String,
    #[serde(default)]
    pub(super) order_type: String,
    #[serde(default)]
    pub(super) order_qty: u64,
    #[serde(default)]
    pub(super) order_price: u64,
    #[serde(default)]
    pub(super) avg_price: u64,
    #[serde(default)]
    pub(super) total_filled_amount: u64,
    #[serde(default)]
    pub(super) filled_qty: u64,
    #[serde(default)]
    pub(super) unfilled_qty: u64,
    #[serde(default)]
    pub(super) order_date: String,
    #[serde(default)]
    pub(super) cancelled: bool,
    #[serde(default)]
    pub(super) status: String,
    /// AU-W-COST-F3: broker-settled per-order commission/tax (KRW) when the
    /// broker response carries them (Toss executions, Kiwoom ka10076).
    #[serde(default)]
    pub(super) fee_amount: Option<u64>,
    #[serde(default)]
    pub(super) tax_amount: Option<u64>,
}

/// Response of the LS realtime feed price route (`/api/markets/realtime/prices`),
/// served from the ls-market-feed Redis bus (md:*) — used as the primary current
/// price source; missing/stale symbols remain unavailable.
#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct LsFeedPricesResponse {
    #[serde(default)]
    pub(super) quotes: Vec<LsFeedQuote>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct LsFeedQuote {
    #[serde(default)]
    pub(super) code: String,
    #[serde(default)]
    pub(super) price: f64,
    #[serde(default)]
    pub(super) recv_ts: i64,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayBatchPrice {
    #[serde(default)]
    pub(super) stock_code: String,
    #[serde(default)]
    pub(super) stock_name: String,
    #[serde(default)]
    pub(super) price: f64,
    #[serde(default)]
    pub(super) recv_ts: i64,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayOrderbooksResponse {
    #[serde(default)]
    pub(super) orderbooks: Vec<GatewayOrderbook>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayOrderbook {
    #[serde(default)]
    pub(super) stock_code: String,
    #[serde(default)]
    pub(super) ask_prices: Vec<f64>,
    #[serde(default)]
    pub(super) ask_volumes: Vec<i64>,
    #[serde(default)]
    pub(super) bid_prices: Vec<f64>,
    #[serde(default)]
    pub(super) recv_ts: i64,
    #[serde(default)]
    pub(super) present: bool,
    #[serde(default)]
    pub(super) axis: String,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayEntryConfirmation {
    #[serde(default)]
    socket: Option<GatewayEntrySocket>,
    #[serde(default)]
    pub(super) registration_ack_at: i64,
    #[serde(default)]
    pub(super) registration_revision: u64,
    #[serde(default)]
    pub(super) state: String,
    #[serde(default)]
    pub(super) measured: bool,
    #[serde(default)]
    pub(super) last_confirmed_at: i64,
    #[serde(default)]
    #[allow(dead_code)] // Wire diagnostics; liveness is measured from the socket's receive time.
    pub(super) last_received_at: i64,
    #[serde(default)]
    pub(super) reason: String,
}

#[derive(Debug, Clone, Deserialize)]
struct GatewayEntrySocket {
    generation: u64,
    business_date: String,
    connected: bool,
    last_received_at: i64,
}

fn entry_timestamp_fresh(ts: i64, now_ms: i64, limit: i64) -> bool {
    ts > 0 && ts <= now_ms && now_ms - ts <= limit
}

impl GatewayEntryConfirmation {
    pub(super) fn shares_live_socket(&self, other: &Self, today: &str, now_ms: i64) -> bool {
        matches!((&self.socket, &other.socket), (Some(left), Some(right))
            if left.generation > 0 && left.generation == right.generation
                && [left, right].into_iter().all(|socket|
                    socket.connected && socket.business_date == today
                        && entry_timestamp_fresh(socket.last_received_at, now_ms, 90_000)))
    }

    pub(super) fn krx_vi_registration_at(&self, observed_at: i64) -> bool {
        self.state == "unconfirmed"
            && self.reason == "waiting_for_vi_snapshot"
            && self.registration_revision > 0
            && self.registration_ack_at > 0
            && self.registration_ack_at <= observed_at
    }

    pub(super) fn confirmed_at(&self, observed_at: i64) -> bool {
        self.state == "confirmed"
            && self.measured
            && self.last_confirmed_at > 0
            && self.last_confirmed_at <= observed_at
    }
}

#[derive(Debug, Clone, Default, Deserialize)]
pub(super) struct GatewayEntrySafety {
    #[serde(default)]
    #[cfg(test)]
    pub(super) socket_generation: u64,
    #[serde(default)]
    pub(super) provider: String,
    #[serde(default)]
    #[cfg(test)]
    pub(super) connected: bool,
    #[serde(default)]
    pub(super) observed_at: i64,
    #[serde(default)]
    #[cfg(test)]
    pub(super) last_received_at: i64,
    #[serde(default)]
    #[cfg(test)]
    pub(super) business_date: String,
    #[serde(default)]
    pub(super) vi: std::collections::HashMap<String, GatewayEntryConfirmation>,
}

impl GatewayEntrySafety {
    pub(super) fn is_fresh(&self, now_ms: i64) -> bool {
        self.provider == "kis" && entry_timestamp_fresh(self.observed_at, now_ms, 20_000)
    }

    #[cfg(test)]
    pub(super) fn is_current(&self, today: &str, now_ms: i64) -> bool {
        self.is_fresh(now_ms)
            && self.connected
            && self.socket_generation > 0
            && entry_timestamp_fresh(self.last_received_at, now_ms, 90_000)
            && self.business_date == today
    }
}
