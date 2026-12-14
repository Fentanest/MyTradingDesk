//! One durable cancellation chain per symbol. A receipt for a mutation and
//! evidence of its effect are separate facts.
use super::super::*;
use core_engine_rust::order_reconcile::{self, Contract, Decision, Input};
use serde::ser::SerializeStruct;
use serde::{Deserialize, Serialize};
use serde_json::Value;

use super::super::model::broker_stop_w3::{check_ratchet_preconditions, RatchetInputs};

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum Phase {
    CancelPending,
    CancelAccepted,
    CancelUnknown,
    Ready,
    ExitPending,
    RestoreDue,
    RestorePending,
    Active,
    Gap,
    Terminal,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Stop {
    pub order_no: String,
    pub organization_no: String,
    pub venue: String,
    #[serde(default)]
    pub exchange_division: String,
    pub ordered: u64,
    pub trigger_price: u64,
    pub limit_price: u64,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct OwnerAck {
    pub order_no: String,
    pub cumulative_cursor: u64,
    pub cumulative_amount: u64,
    pub cancelled_quantity: Option<u64>,
    pub owner_accounting_revision: u64,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Permit {
    pub cancel_operation_id: String,
    pub prev_terminal_attempt_id: Option<String>,
    pub resolved_observation_revision: u64,
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize)]
pub struct State {
    pub phase: Phase,
    pub cancel_operation_id: String,
    pub stop: Stop,
    pub trading_date: String,
    pub evidence_ref: String,
    pub signal_key: String,
    pub input_valid_until_utc: i64,
    pub owner_ack: Option<OwnerAck>,
    pub exit_attempt_id: Option<String>,
    pub exit_nosend_revision: Option<u64>,
    pub restore_attempt_id: Option<String>,
    pub consumed_permit: Option<Permit>,
    pub reason: Option<String>,
    #[serde(default)]
    pub waiting_for_session: bool,
    #[serde(default)]
    pub reattach: Option<ReattachIntent>,
    /// W3: durable ratchet target recorded *before* the cancel is sent.
    #[serde(default)]
    pub ratchet: Option<RatchetTarget>,
    /// W3 UI: derivation source of the stop price (`"explicit"` | `"stop_loss"` | `"stop_loss_atr"` | `"trailing_stop"`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub trigger_source: Option<String>,
}

/// New resting-stop target of a trailing ratchet (ledger units).
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct RatchetTarget {
    pub trigger_price: u64,
    pub limit_price: u64,
    pub quantity: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub trigger_source: Option<String>,
}

impl Serialize for State {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let Self {
            phase,
            cancel_operation_id,
            stop,
            trading_date,
            evidence_ref,
            signal_key,
            input_valid_until_utc,
            owner_ack,
            exit_attempt_id,
            exit_nosend_revision,
            restore_attempt_id,
            consumed_permit,
            reason,
            waiting_for_session,
            reattach,
            ratchet,
            trigger_source,
        } = self;
        let protection_text = reattach_protection_text(phase, reason.as_deref());
        let fields = 14
            + usize::from(reattach.is_some())
            + usize::from(ratchet.is_some())
            + usize::from(trigger_source.is_some())
            + usize::from(protection_text.is_some());
        let mut state = serializer.serialize_struct("State", fields)?;
        state.serialize_field("phase", phase)?;
        state.serialize_field("cancel_operation_id", cancel_operation_id)?;
        state.serialize_field("stop", stop)?;
        state.serialize_field("trading_date", trading_date)?;
        state.serialize_field("evidence_ref", evidence_ref)?;
        state.serialize_field("signal_key", signal_key)?;
        state.serialize_field("input_valid_until_utc", input_valid_until_utc)?;
        state.serialize_field("owner_ack", owner_ack)?;
        state.serialize_field("exit_attempt_id", exit_attempt_id)?;
        state.serialize_field("exit_nosend_revision", exit_nosend_revision)?;
        state.serialize_field("restore_attempt_id", restore_attempt_id)?;
        state.serialize_field("consumed_permit", consumed_permit)?;
        state.serialize_field("reason", reason)?;
        state.serialize_field("waiting_for_session", waiting_for_session)?;
        if let Some(reattach) = reattach {
            state.serialize_field("reattach", reattach)?;
        }
        if let Some(ratchet) = ratchet {
            state.serialize_field("ratchet", ratchet)?;
        }
        if let Some(trigger_source) = trigger_source {
            state.serialize_field("trigger_source", trigger_source)?;
        }
        if let Some(text) = protection_text {
            state.serialize_field("protection_text", text)?;
        }
        state.end()
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ReattachIntent {
    trading_date: String,
    created_at: String,
    quantity: u64,
    #[serde(default)]
    input_valid_until_utc: i64,
}

fn allows_soft_stop_fallback(reason: Option<&str>) -> bool {
    matches!(reason, Some(
        "reattach_rejected" | "reattach_failed" | "reattach_session_unavailable"
    ))
}

const NO_PROTECTION_TEXT: &str = "보호 없음 · 확인 대기";

pub(in crate::watch_bot) fn reattach_protection_text(phase: &Phase, reason: Option<&str>) -> Option<&'static str> {
    let reason = reason?;
    if *phase == Phase::Terminal
        && matches!(reason, "ratchet_target_breached" | "ratchet_session_rollover" | "ratchet_restore_rejected"
            | "ratchet_live_price_unavailable" | "ratchet_position_changed")
    {
        return Some("증권사 손절 없음 · 감시형 손절 유지");
    }
    if reason == "awaiting_exit_settlement"
        || reason == "remaining_quantity_unverified"
        || reason.starts_with("reattach_")
    {
        Some(if *phase == Phase::Gap && allows_soft_stop_fallback(Some(reason)) {
            "감시형 손절 유지"
        } else {
            NO_PROTECTION_TEXT
        })
    } else {
        None
    }
}

impl State {
    /// A ratchet that cannot be completed ends the chain without blocking the soft stop.
    fn abandon_ratchet(&mut self, reason: &str) {
        self.ratchet = None;
        self.phase = Phase::Terminal;
        self.reason = Some(reason.into());
    }

    pub(in crate::watch_bot) fn blocks_new_intents(&self) -> bool {
        !matches!(self.phase, Phase::Active | Phase::Terminal)
    }

    pub(in crate::watch_bot) fn awaits_exit_settlement(&self) -> bool {
        self.exit_attempt_id.is_some()
            && self.exit_nosend_revision.is_none()
            && self.reattach.is_none()
            && (self.phase == Phase::ExitPending
                || self.phase == Phase::Gap && matches!(self.reason.as_deref(), Some(
                    "remaining_quantity_unverified" | "reattach_waiting_for_session" | "reattach_deferred"
                )))
    }

    fn definitive_reattach_failure(&self) -> bool {
        self.phase == Phase::Gap && allows_soft_stop_fallback(self.reason.as_deref())
    }

    pub(in crate::watch_bot) fn permit(&self, observation: &Observation) -> Option<Permit> {
        if self.phase != Phase::RestoreDue {
            return None;
        }
        let base = self.exit_nosend_revision?;
        let previous = self.restore_attempt_id.clone();
        let revision = if previous.is_some() {
            let consumed = self.consumed_permit.as_ref()?;
            let reason = self.reason.as_deref()?;
            if observation.resolved_attempt_id != previous
                || observation.resolved_reason.as_deref() != Some(reason)
                || observation.revision <= consumed.resolved_observation_revision
                || (observation.session_changed
                    && !matches!(reason, "order_session_unavailable" | "order_session_ended"))
            {
                return None;
            }
            observation.revision
        } else {
            base
        };
        let permit = Permit {
            cancel_operation_id: self.cancel_operation_id.clone(),
            prev_terminal_attempt_id: previous,
            resolved_observation_revision: revision,
        };
        (self.consumed_permit.as_ref() != Some(&permit)).then_some(permit)
    }
}

#[derive(Debug, Deserialize)]
pub(in crate::watch_bot) struct VenueProof {
    #[serde(rename = "excg_dvsn_cd")]
    pub division: String,
    #[serde(rename = "excg_id_dvsn_Cd", alias = "excg_id_dvsn_cd")]
    pub id: String,
    #[serde(default, rename = "excg_id_dvsn_name")]
    pub name: String,
}

pub(in crate::watch_bot) fn venue_proven(expected: &str, proof: &VenueProof) -> bool {
    let name_matches = match expected {
        "KRX" => matches!(proof.name.trim(), "" | "KRX" | "한국거래소"),
        "NXT" => matches!(proof.name.trim(), "" | "NXT" | "넥스트레이드" | "대체거래소"),
        _ => false,
    };
    name_matches && proof.id == expected && !proof.division.trim().is_empty()
}

#[derive(Debug, Deserialize)]
pub(in crate::watch_bot) struct Preflight {
    pub scope: String,
    pub trading_date: String,
    pub symbol: String,
    pub side: String,
    pub order_type: String,
    pub evidence_ref: String,
    pub complete: bool,
    pub possible_qty: u64,
    pub stop: Stop,
    pub kis_exchange: Option<VenueProof>,
}

impl Preflight {
    pub(in crate::watch_bot) fn proves(&self, scope: &str, row: &WatchBotStockRuntime, provider: &str, market: &str) -> bool {
        use core_engine_rust::broker_stop_contract as contract;
        let Some(spec) = contract::spec(provider, market) else { return false };
        self.scope == scope
            && self.symbol == row.code
            && self.complete
            && !self.evidence_ref.is_empty()
            && self.side == "SELL"
            && contract::matches_open_order_type(provider, market, &self.order_type)
            && contract::venue_allowed(provider, market, &self.stop.venue)
            && (!spec.requires_org_no || !self.stop.organization_no.is_empty())
            && (provider != "kis" || self.kis_exchange.as_ref().is_some_and(|proof| {
                venue_proven(&self.stop.venue, proof)
                    && !proof.name.is_empty()
                    && proof.division == self.stop.exchange_division
            }))
            && row.broker_stop_order_no.as_ref() == Some(&self.stop.order_no)
            && row.broker_stop_org_no.as_ref().is_none_or(|org| org == &self.stop.organization_no)
            && self.possible_qty > 0
            && self.possible_qty <= self.stop.ordered
            && (!spec.requires_trigger_price || self.stop.trigger_price > 0)
            && (!spec.requires_limit_price || self.stop.limit_price > 0)
    }
}

#[derive(Debug, Deserialize)]
pub(in crate::watch_bot) struct Observation {
    pub input: Input,
    pub decision: Decision,
    pub evidence_ref: String,
    pub revision: u64,
    pub trading_date: String,
    pub symbol: String,
    pub order_no: String,
    pub original_order_no: String,
    pub organization_no: String,
    pub venue: String,
    pub kis_exchange: Option<VenueProof>,
    pub children_complete: bool,
    pub child_order_no: Option<String>,
    pub child_remaining: Option<u64>,
    pub filled_qty: Option<u64>,
    pub cancelled_qty: Option<u64>,
    pub cumulative_amount: Option<u64>,
    pub session_open: bool,
    #[serde(default)]
    pub session_changed: bool,
    pub resolved_attempt_id: Option<String>,
    pub resolved_reason: Option<String>,
    pub receipt_operation_id: Option<String>,
    #[serde(default)]
    pub attempted: Option<bool>,
    pub receipt: Option<Value>,
}

impl Observation {
    pub(in crate::watch_bot) fn verified(&self, operation: &str, scope: &str, symbol: &str) -> bool {
        let path = crate::calendar_contract::contract_dir().join("order-reconcile-v1.json");
        let Ok(raw) = std::fs::read(path) else { return false };
        let Ok(contract) = serde_json::from_slice::<Contract>(&raw) else { return false };
        !self.evidence_ref.is_empty()
            && self.revision > 0
            && self.symbol == symbol
            && self.input.operation_id == operation
            && self.input.expected_scope == scope
            && self.input.expected_order_no == self.order_no
            && self.input.resolution.is_none()
            && order_reconcile::decide(&contract, &self.input) == self.decision
            && self.decision.status == "confirmed"
    }

    pub(in crate::watch_bot) fn cancellation(
        &self,
        state: &State,
        scope: &str,
        symbol: &str,
        provider: &str,
    ) -> Option<OwnerAck> {
        let stop = &state.stop;
        if !self.verified(&state.cancel_operation_id, scope, symbol)
            || self.input.operation != if state.signal_key.is_empty() { "orphan_cancel" } else { "stop_cancel" }
            || self.trading_date != state.trading_date
            || self.original_order_no != stop.order_no
            || self.organization_no != stop.organization_no
            || self.venue != stop.venue
            || !self.children_complete
            || (provider == "kis"
                && !self
                    .kis_exchange
                    .as_ref()
                    .is_some_and(|p| venue_proven(&stop.venue, p) && p.division == stop.exchange_division))
            || self
                .child_order_no
                .as_ref()
                .is_some_and(|child| child.is_empty() || child == &stop.order_no || self.child_remaining != Some(0))
            || (self.order_no != stop.order_no && self.child_order_no.as_ref() != Some(&self.order_no))
            || self.input.ordered.parse::<u64>().ok() != Some(stop.ordered)
            || self.input.remaining.parse::<u64>().ok() != Some(0)
        {
            return None;
        }
        let filled = self.filled_qty?;
        let cancelled = self.cancelled_qty?;
        if self.input.filled.parse().ok() != Some(filled)
            || (self.decision.order_state == "cancelled" && self.input.cancelled.parse().ok() != Some(cancelled))
            || filled.checked_add(cancelled) != Some(stop.ordered)
            || !matches!(self.decision.order_state.as_str(), "filled" | "cancelled")
        {
            return None;
        }
        let amount = if filled == 0 { 0 } else { self.cumulative_amount.filter(|amount| *amount >= filled)? };
        Some(OwnerAck {
            order_no: self.child_order_no.as_ref().unwrap_or(&stop.order_no).clone(),
            cumulative_cursor: filled,
            cumulative_amount: amount,
            cancelled_quantity: Some(cancelled),
            owner_accounting_revision: 0,
        })
    }
}

use super::super::{
    gateway::StopGateway,
    order_outcome::{self, Outcome},
};

pub(in crate::watch_bot) struct Cycle<'a> {
    pub gateway: StopGateway<'a>,
    pub workspace_kind: &'a str,
    pub money: WatchBotMoney,
    pub costs: &'a super::super::cost_schedule::JobCostPolicy,
}

/// A ratchet cancel needs at least this much order session left to finish its restore.
const RATCHET_MIN_SESSION_SECONDS: i64 = 60;

const STOP_SAVE_ERROR: &str = "보호 주문 상태 저장 실패 · ";

pub(in crate::watch_bot) fn record_symbol_failure(row: &mut WatchBotStockRuntime, error: String) -> Result<(), String> {
    if error.starts_with(STOP_SAVE_ERROR) || super::super::workspace::is_stale_job_commit_error(&error) {
        return Err(error);
    }
    tracing::warn!(symbol = %row.code, %error, "watch-bot stop reconciliation blocked");
    if row.broker_stop_protection.as_ref().is_some_and(|state| state.phase == Phase::Gap && (state.reattach.is_some() || state.awaits_exit_settlement())) {
        return Ok(());
    }
    row.last_order_status = Some("broker_stop_reconciliation_blocked".into());
    row.last_order_message = Some(error);
    Ok(())
}

impl Cycle<'_> {
    fn date_for(&self, at: chrono::DateTime<chrono::Utc>) -> String {
        if self.gateway.market == "us" {
            // Broker-stop scope trading date (toss=US trading day, kiwoom=ET 20:30 rollover).
            // Unknown → empty (fail-closed).
            return crate::us_session::stop_trading_date_yyyymmdd(self.gateway.provider, at.timestamp())
                .unwrap_or_default();
        }
        at.with_timezone(&chrono_tz::Asia::Seoul).format("%Y%m%d").to_string()
    }

    fn date(&self) -> String {
        self.date_for(super::super::order_candle_guard::now())
    }

    pub(in crate::watch_bot) async fn save(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &WatchBotStockRuntime,
    ) -> Result<(), String> {
        if !job.stocks.iter().any(|stored| stored.code.eq_ignore_ascii_case(&row.code)) {
            return Err(format!("{STOP_SAVE_ERROR}보호 주문을 저장할 종목 상태가 없습니다"));
        }
        super::super::protect_ledger::copy_runtime_projection(job, row);
        *revision = manager
            .persist_broker_stop_transition(&self.gateway, self.workspace_kind, *revision, job.clone())
            .await
            .map_err(|error| {
                if super::super::workspace::is_stale_job_commit_error(&error) {
                    error
                } else {
                    format!("{STOP_SAVE_ERROR}{error}")
                }
            })?;
        job.runtime.state_revision = *revision;
        Ok(())
    }

    pub(in crate::watch_bot) async fn cancel(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        decision_input: (&str, i64),
        orphan: bool,
    ) -> Result<(), String> {
        self.cancel_stop(manager, job, revision, row, decision_input, orphan, None).await
    }

    /// W3 trailing ratchet: same Preflight → Cancel → Observation::cancellation →
    /// restore chain, started only when the five pre-cancel invariants hold. No amend TR.
    pub(in crate::watch_bot) async fn ratchet(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        inputs: RatchetInputs<'_>,
    ) -> Result<(), String> {
        self.ratchet_with_source(manager, job, revision, row, inputs, None).await
    }

    pub(in crate::watch_bot) async fn ratchet_with_source(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        mut inputs: RatchetInputs<'_>,
        desired_source: Option<&'static str>,
    ) -> Result<(), String> {
        inputs.protection_phase = row.broker_stop_protection.as_ref().map(|s| s.phase.clone());
        inputs.resting_order_present = row.broker_stop_order_no.is_some();
        inputs.latched = row.protect.latched;
        inputs.unresolved_live_intent = super::super::reconcile::has_unresolved_live_order_intent(&job.fills);
        // Cheap local gate first (no broker read when the invariants already fail).
        inputs.current_trigger = Some(0);
        if check_ratchet_preconditions(&inputs).is_err() {
            return Ok(());
        }
        inputs.current_trigger = None;
        let signal = format!("ratchet:{}", super::super::reconcile::new_attempt_id()?);
        let until = super::super::order_candle_guard::now().timestamp() + 60;
        self.cancel_stop(manager, job, revision, row, (&signal, until), false, Some((inputs, desired_source))).await
    }

    #[allow(clippy::too_many_arguments)]
    async fn cancel_stop(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        decision_input: (&str, i64),
        orphan: bool,
        ratchet: Option<(RatchetInputs<'_>, Option<&'static str>)>,
    ) -> Result<(), String> {
        if row.broker_stop_protection.as_ref().is_some_and(State::blocks_new_intents) {
            return Err("보호 주문 대사 진행 중".into());
        }
        let (signal_key, valid_until) = decision_input;
        let date = self.date();
        let scope = self.gateway.scope(&row.code, &date);
        let mut preflight_req = serde_json::json!({
            "scope": scope, "symbol": row.code, "trading_date": date,
            "order_no": row.broker_stop_order_no, "organization_no": row.broker_stop_org_no,
        });
        if self.gateway.market == "us" {
            // Kiwoom ust21050 only reports the exchange group ("미국"); send the
            // confirmed listing exchange (NAS/NYS/AMS) so preflight can bind it.
            let stock = job
                .config
                .stocks
                .iter()
                .find(|s| s.code.eq_ignore_ascii_case(&row.code))
                .ok_or_else(|| "보호 주문 종목 거래소 미확인".to_string())?;
            let venue = super::super::evaluation::us_stop_venue(stock)?;
            preflight_req["venue"] = serde_json::json!(venue);
        }
        let pre: Preflight = self
            .gateway
            .read("preflight", preflight_req)
            .await?;
        if !pre.proves(&scope, row, self.gateway.provider, self.gateway.market) || pre.trading_date != date {
            return Err("보호 주문의 거래소·유형·귀속 미확인".into());
        }
        // Invariant 4 is judged against the broker-reported resting trigger; any
        // failure returns before a state is persisted or a cancel is registered.
        let ratchet_target = match ratchet {
            Some((mut inputs, desired_source)) => {
                inputs.current_trigger = Some(pre.stop.trigger_price);
                // Invariant 2: the gateway must prove the order session stays open for
                // a while longer; otherwise the cancel could strand the position.
                let session_query = serde_json::json!({
                    "scope": scope, "symbol": row.code, "trading_date": date, "venue": pre.stop.venue,
                });
                let end = match self.gateway.read::<Value>("stop_session", session_query).await {
                    Ok(value) => value["session_end_utc"].as_i64(),
                    Err(error) => {
                        tracing::warn!(symbol = %row.code, %error, "broker stop ratchet session unavailable");
                        None
                    }
                };
                inputs.session_open = inputs.session_open
                    && end.is_some_and(|end| end >= super::super::order_candle_guard::now().timestamp() + RATCHET_MIN_SESSION_SECONDS);
                match check_ratchet_preconditions(&inputs) {
                    Ok((trigger_price, limit_price)) => {
                        Some(RatchetTarget {
                            trigger_price,
                            limit_price,
                            quantity: pre.possible_qty,
                            trigger_source: desired_source.map(str::to_string),
                        })
                    }
                    Err(code) => {
                        tracing::info!(symbol = %row.code, code, "broker stop ratchet skipped");
                        return Ok(());
                    }
                }
            }
            None => None,
        };

        let mut state = State {
            phase: Phase::CancelPending,
            cancel_operation_id: super::super::reconcile::new_attempt_id()?,
            stop: pre.stop,
            trading_date: date,
            evidence_ref: pre.evidence_ref,
            signal_key: signal_key.into(),
            input_valid_until_utc: valid_until,
            owner_ack: None,
            exit_attempt_id: None,
            exit_nosend_revision: None,
            restore_attempt_id: None,
            consumed_permit: None,
            reason: None,
            waiting_for_session: false,
            reattach: None,
            ratchet: ratchet_target,
            trigger_source: row.broker_stop_trigger_source.clone(),
        };
        let command = serde_json::json!({
            "operation_id": state.cancel_operation_id, "scope": scope, "symbol": row.code,
            "trading_date": state.trading_date, "stop": state.stop, "evidence_ref": state.evidence_ref,
            "input_valid_until_utc": (!orphan).then_some(valid_until),
            "purpose": if orphan { "orphan_cancel" } else { "dependent_stop_cancel" },
        });
        let mut command = command;
        if let Some(target) = &state.ratchet {
            // Fixed in the gateway's cancel record before any cancel egress (invariant 5).
            command["ratchet_trigger_price"] = serde_json::json!(target.trigger_price);
            command["ratchet_limit_price"] = serde_json::json!(target.limit_price);
        }
        if let Err(error) = self.register(&command, &state.cancel_operation_id, &scope).await {
            if !orphan {
                return Err(error);
            }
            tracing::warn!(operation = %state.cancel_operation_id, %error, "orphan stop cancellation registration failed");
            state.reason = Some("orphan_cancel_registration_failed".into());
        }
        row.broker_stop_protection = Some(state.clone());
        self.save(manager, job, revision, row).await?;
        if !orphan && super::super::order_candle_guard::now().timestamp() >= valid_until {
            state.phase = Phase::Active;
        } else {
            let purpose = if orphan { "orphan_cancel" } else { "dependent_stop_cancel" };
            let result = self.gateway.dispatch(purpose, command).await;
            if orphan && state.reason.as_deref() == Some("orphan_cancel_registration_failed") {
                // The independent cancel was sent without pre-registration:
                // record its egress so the reconciler can recover it by the
                // original order number. A failed record stays visible.
                let outcome = match &result {
                    Ok(_) => "accepted",
                    Err(error) => match order_outcome::error_outcome(error) {
                        Outcome::Rejected(_) => "rejected",
                        Outcome::NotSent => "not_sent",
                        _ => "unknown",
                    },
                };
                if outcome != "not_sent" {
                    let client = super::super::gateway_reconcile::ReconcileClient {
                        http: &self.gateway.state.http, base: &self.gateway.state.gateway_internal_url,
                        user_id: self.gateway.user_id, mode: self.gateway.mode,
                        provider: self.gateway.provider, profile: self.gateway.profile,
                    };
                    let recorded = client.unregistered_cancel(&serde_json::json!({
                        "operation_id": state.cancel_operation_id, "user_id": self.gateway.user_id,
                        "job_id": self.gateway.job_id, "provider": self.gateway.provider,
                        "profile": self.gateway.profile,
                        "account_ref": "",
                        "market": "kr", "symbol": row.code, "trading_date": state.trading_date,
                        "original_order_no": state.stop.order_no, "c1_outcome": outcome,
                        "broker_order_no": state.stop.order_no, "evidence_ref": state.evidence_ref,
                        "evidence_sha256": "",
                    })).await;
                    if let Err(error) = recorded {
                        tracing::warn!(operation = %state.cancel_operation_id, %error, "unregistered cancel record failed");
                        // `reason` already shows the registration failure; the
                        // reconciler still recovers the cancel by original number.
                    }
                }
            }
            state.phase = match result {
                Ok(_) => Phase::CancelAccepted,
                Err(ref error) => match order_outcome::error_outcome(error) {
                    Outcome::NotSent => Phase::Active,
                    _ => Phase::CancelUnknown,
                },
            };
        }
        row.broker_stop_protection = Some(state);
        self.save(manager, job, revision, row).await
    }

    pub(in crate::watch_bot) async fn register(
        &self,
        command: &Value,
        operation: &str,
        scope: &str,
    ) -> Result<(), String> {
        let receipt = self.gateway.read::<Value>("register", command.clone()).await;
        let receipt = match receipt {
            Ok(value) => value,
            Err(_) => {
                self.gateway
                    .read(
                        "registration",
                        serde_json::json!({
                            "operation_id": operation, "scope": scope,
                        }),
                    )
                    .await?
            }
        };
        if receipt["operation_id"] != operation || receipt["scope"] != scope || receipt["registered"] != true {
            return Err("N21 주문 작업 등록 미확인".into());
        }
        Ok(())
    }

    pub(in crate::watch_bot) async fn recover(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        allow_restore: bool,
    ) -> Result<(), String> {
        self.recover_priced(manager, job, revision, row, allow_restore, None).await
    }

    /// `live_price` is the fresh quote in ledger units (None = unknown); a ratchet
    /// restore is refused when the price already sits at or below its new trigger.
    pub(in crate::watch_bot) async fn recover_priced(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        allow_restore: bool,
        live_price: Option<u64>,
    ) -> Result<(), String> {
        let Some(mut state) = row.broker_stop_protection.clone().filter(State::blocks_new_intents) else {
            return Ok(());
        };
        // Old checkpoints can still carry the incorrect message alongside
        // the current protection view, even before history can be queried.
        if let Some(reason) = state.reason.as_deref().filter(|reason| {
            state.phase == Phase::Gap
                && row.last_order_message.as_deref().is_some_and(|message| {
                    let is_gap_message = message.starts_with("손절 미부착 · ");
                    let old_spelling = is_gap_message && message.ends_with(" · 보호 없음(확인 대기)")
                        && reattach_protection_text(&state.phase, Some(reason)).is_some();
                    let old_confirmation = (*reason == "reattach_unconfirmed" || state.awaits_exit_settlement())
                        && (message == "손절 미부착 · 재부착 접수 확인 중"
                            || (is_gap_message && message.ends_with(" · 감시형 손절 유지")));
                    old_spelling || old_confirmation
                })
        }) {
            event_reattach_gap(job, row, reason);
            self.save(manager, job, revision, row).await?;
        }
        if state.ratchet.is_some() && state.phase == Phase::RestoreDue && self.date() != state.trading_date {
            // The trading day ended before the new stop could be placed: it cannot be
            // restored under this scope any more. Free the soft stop instead of waiting.
            state.abandon_ratchet("ratchet_session_rollover");
            row.broker_stop_protection = Some(state);
            return self.save(manager, job, revision, row).await;
        }
        if state.reattach.is_some() {
            if state.reason.as_deref() == Some("reattach_unconfirmed") {
                return self.recover_reattach(manager, job, revision, row, state, allow_restore).await;
            }
            return Ok(());
        }
        if state.awaits_exit_settlement()
            && exit_fill(job, row, &state).is_some_and(|fill| fill.order_id.is_some())
        {
            // The ordinary broker history and owned ledger are reconciled later
            // in this cycle. An accepted receipt alone proves no fill quantity.
            return Ok(());
        }
        let scope = self.gateway.scope(&row.code, &state.trading_date);
        let operation = if state.awaits_exit_settlement() {
            state.exit_attempt_id.as_deref().unwrap_or(&state.cancel_operation_id)
        } else if state.phase == Phase::RestorePending {
            state.restore_attempt_id.as_deref().unwrap_or(&state.cancel_operation_id)
        } else {
            &state.cancel_operation_id
        };
        let raw: Value = self
            .gateway
            .read(
                "reconcile",
                serde_json::json!({
                    "operation_id": operation, "scope": scope, "symbol": row.code,
                    "trading_date": state.trading_date, "venue": state.stop.venue,
                }),
            )
            .await?;
        let observation = serde_json::from_value::<Observation>(raw).map_err(|err| err.to_string())?;
        if observation.input.operation_id != operation
            || observation.input.expected_scope != scope
            || observation.symbol != row.code
            || observation.trading_date != state.trading_date
        {
            return Err("보호 주문 대사 범위 불일치".into());
        }
        match state.phase {
            Phase::CancelPending | Phase::CancelAccepted | Phase::CancelUnknown | Phase::Ready => {
                if let Some(mut ack) = observation.cancellation(&state, &scope, &row.code, self.gateway.provider) {
                    state.phase = if ack.cancelled_quantity == Some(0) { Phase::Terminal } else { Phase::Ready };
                    state.reason = None;
                    if state.owner_ack.as_ref().is_none_or(|old| {
                        old.order_no != ack.order_no
                            || old.cumulative_cursor != ack.cumulative_cursor
                            || old.cumulative_amount != ack.cumulative_amount
                            || old.cancelled_quantity != ack.cancelled_quantity
                    }) {
                        self.apply_accounting(job, row, &state, &ack, 0)?;
                        ack.owner_accounting_revision = observation.revision;
                        state.evidence_ref = observation.evidence_ref.clone();
                        state.owner_ack = Some(ack);
                        row.broker_stop_order_no = None;
                        row.broker_stop_org_no = None;
                        row.broker_stop_trigger_price = None;
                        row.broker_stop_limit_price = None;
                        row.broker_stop_trigger_source = None;
                    }
                } else {
                    if observation.receipt_operation_id.as_deref() == Some(operation)
                        && observation
                            .receipt
                            .as_ref()
                            .is_some_and(|receipt| matches!(order_outcome::outcome(receipt), Outcome::NotSent))
                    {
                        state.phase = Phase::Active;
                    } else {
                        state.phase = Phase::CancelUnknown;
                        state.reason = Some("cancel_quantity_unverified".into());
                    }
                }
                if state.phase == Phase::Ready && state.ratchet.is_some() {
                    if state.owner_ack.as_ref().is_some_and(|ack| ack.cumulative_cursor > 0) {
                        // Partial/full fill of the resting stop: never re-attach a ratcheted stop.
                        state.phase = Phase::Terminal;
                        state.reason = Some("ratchet_stop_filled".into());
                    } else {
                        // Nothing was sold and no exit decision exists: restore at once
                        // (this same call), without any decision-input wait.
                        state.exit_nosend_revision = Some(observation.revision);
                        state.phase = Phase::RestoreDue;
                    }
                }
                if state.phase == Phase::Terminal {
                    state.ratchet = None;
                }
                if state.phase == Phase::Ready
                    && !state.signal_key.is_empty()
                    && super::super::order_candle_guard::now().timestamp() >= state.input_valid_until_utc
                {
                    // Keep applied accounting and its receipt together even if
                    // registration of the local NoSend record is unavailable.
                    if row.broker_stop_protection.as_ref() != Some(&state) {
                        row.broker_stop_protection = Some(state.clone());
                        self.save(manager, job, revision, row).await?;
                    }
                    let id = super::super::reconcile::new_attempt_id()?;
                    let proof: Value = serde_json::from_str(&super::super::order_candle_guard::expired_denial())
                        .map_err(|error| error.to_string())?;
                    self.register(
                        &serde_json::json!({
                            "operation_id": id, "scope": scope, "symbol": row.code,
                            "trading_date": state.trading_date, "purpose": "decision_input",
                            "cancel_operation_id": state.cancel_operation_id,
                            "input_valid_until_utc": state.input_valid_until_utc,
                            "owner_ack": state.owner_ack, "no_send": proof,
                        }),
                        &id,
                        &scope,
                    )
                    .await?;
                    state.exit_attempt_id = Some(id);
                    state.exit_nosend_revision = Some(observation.revision);
                    state.phase = Phase::ExitPending;
                }
            }
            Phase::ExitPending if state.exit_nosend_revision.is_some() => state.phase = Phase::RestoreDue,
            Phase::ExitPending | Phase::Gap
                if state.awaits_exit_settlement()
                    && observation.receipt_operation_id.as_deref() == Some(operation)
                    && observation.receipt.as_ref().is_some_and(|receipt| {
                        matches!(order_outcome::outcome(receipt), Outcome::NotSent | Outcome::Rejected(_))
                    }) =>
            {
                let proof = observation.receipt.as_ref().unwrap().to_string();
                super::super::reconcile::mark_live_order_intent_unknown(&mut job.fills, operation, &proof)?;
                exit_disposition(&mut state, Some(&proof), observation.revision);
            }
            Phase::ExitPending | Phase::Gap
                if state.awaits_exit_settlement()
                    && observation.verified(operation, &scope, &row.code)
                    && observation.input.operation == "new"
                    && observation.trading_date == state.trading_date =>
            {
                super::super::reconcile::bind_reconciled_live_order_intent(
                    &mut job.fills, &mut job.approval_candidates, operation, &observation.order_no,
                )?;
                exit_disposition(&mut state, None, observation.revision);
                row.broker_stop_protection = Some(state);
                self.save(manager, job, revision, row).await?;
                // The cycle rebuilds rows from the owned runtime after this save.
                ownership::sync_job_runtime(job, &self.gateway.state.data_root);
                return Ok(());
            }
            Phase::RestorePending
                if observation.receipt_operation_id.as_deref() == Some(operation)
                    && observation.receipt.as_ref().is_some_and(|receipt| {
                        matches!(order_outcome::outcome(receipt), Outcome::NotSent | Outcome::Rejected(_))
                    }) =>
            {
                Self::record_restore_failure(&mut state, observation.receipt.as_ref().unwrap());
            }
            Phase::RestorePending
                if observation.verified(operation, &scope, &row.code)
                    && observation.input.operation == "stop_new"
                    && observation.input.ordered.parse().ok()
                        == state.owner_ack.as_ref().and_then(|ack| ack.cancelled_quantity)
                    && observation.trading_date == state.trading_date
                    && observation.venue == state.stop.venue
                    && (self.gateway.provider != "kis"
                        || observation
                            .kis_exchange
                            .as_ref()
                            .is_some_and(|proof| venue_proven(&state.stop.venue, proof))) =>
            {
                self.activate(job, row, &mut state, &observation.order_no, &observation.organization_no)?;
            }
            _ => {}
        }
        if state.phase == Phase::Ready && state.signal_key.is_empty() {
            state.phase = Phase::Terminal;
        }
        state.waiting_for_session =
            state.phase == Phase::RestoreDue && (!observation.session_open || self.date() != state.trading_date);
        if state.waiting_for_session {
            row.last_order_status = Some("broker_stop_protection_gap".into());
            row.last_order_message = Some("보호 공백 · 거래 세션 종료 · 대사 대기".into());
        }
        if row.broker_stop_protection.as_ref() != Some(&state) {
            row.broker_stop_protection = Some(state.clone());
            self.save(manager, job, revision, row).await?;
        }
        if state.phase == Phase::RestoreDue
            && observation.verified(&state.cancel_operation_id, &scope, &row.code)
            && observation
                .cancellation(&state, &scope, &row.code, self.gateway.provider)
                .zip(state.owner_ack.as_ref())
                .is_some_and(|(latest, stored)| {
                    latest.order_no == stored.order_no
                        && latest.cumulative_cursor == stored.cumulative_cursor
                        && latest.cumulative_amount == stored.cumulative_amount
                        && latest.cancelled_quantity == stored.cancelled_quantity
                        && observation.revision >= stored.owner_accounting_revision
                })
            && allow_restore
            && observation.session_open
            && self.date() == state.trading_date
        {
            self.restore(manager, job, revision, row, state, &observation, live_price).await?;
        }
        Ok(())
    }

    pub(in crate::watch_bot) async fn resolve_unresolved_submission(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
    ) -> Result<(), String> {
        let Some((parent, operation, created, venue)) = job.fills.iter().find_map(|fill| {
            fill.broker_stop_intent
                .as_ref()
                .filter(|child| child.unresolved() && fill.stock_code.eq_ignore_ascii_case(&row.code))
                .map(|child| {
                    (
                        fill.client_intent_id.clone().unwrap_or_default(),
                        child.id.clone(),
                        child.created_at.clone(),
                        child.venue.clone(),
                    )
                })
        }) else {
            return Ok(());
        };
        if parent.is_empty() || operation.is_empty() {
            return Ok(());
        }
        let date = chrono::DateTime::parse_from_rfc3339(&created)
            .map(|at| self.date_for(at.with_timezone(&chrono::Utc)))
            .unwrap_or_else(|_| self.date());
        if date.is_empty() {
            return Ok(());
        }
        let scope = self.gateway.scope(&row.code, &date);
        // An unregistered legacy attempt or an unavailable query stays
        // unresolved: no second stop is ever sent.
        let raw: Value = match self
            .gateway
            .read(
                "reconcile",
                serde_json::json!({
                    "operation_id": operation, "scope": scope, "symbol": row.code,
                    "trading_date": date, "venue": venue,
                }),
            )
            .await
        {
            Ok(value) => value,
            Err(error) => {
                tracing::warn!(symbol = %row.code, %error, "broker stop submission reconcile unavailable");
                return Ok(());
            }
        };
        let observation = serde_json::from_value::<Observation>(raw).map_err(|err| err.to_string())?;
        if observation.trading_date != date || observation.symbol != row.code {
            return Ok(());
        }
        let changed = WatchBotManager::apply_submission_observation(
            job,
            row,
            &parent,
            &operation,
            &scope,
            &observation,
            self.money,
            self.costs,
        )?;
        if changed {
            self.save(manager, job, revision, row).await?;
        }
        Ok(())
    }

    pub(in crate::watch_bot) async fn settle_exit(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        account: (&[super::super::GatewayOrderHistoryOrder], &HashMap<String, GatewayHolding>),
        allow_reattach: bool,
    ) -> Result<(), String> {
        let Some(mut state) = row.broker_stop_protection.clone().filter(|state| {
            state.awaits_exit_settlement() || state.definitive_reattach_failure()
        }) else {
            return Ok(());
        };
        let (history, holdings) = account;
        let remaining = remaining_quantity(job, row, &state, history, holdings, self.money);
        if state.definitive_reattach_failure() && remaining != Remaining::Confirmed(0) {
            return Ok(());
        }
        let quantity = match remaining {
            Remaining::Pending => {
                exit_disposition(&mut state, None, *revision);
                if row.broker_stop_protection.as_ref() != Some(&state) {
                    row.broker_stop_protection = Some(state);
                    row.last_order_status = Some("submitted".into());
                    row.last_order_message = Some("증권사 손절 재부착 대기 · 매도 미체결".into());
                    self.save(manager, job, revision, row).await?;
                }
                return Ok(());
            }
            Remaining::Unverified => {
                if mark_remaining_unverified(job, row) {
                    self.save(manager, job, revision, row).await?;
                }
                return Ok(());
            }
            Remaining::Confirmed(0) => {
                state.phase = Phase::Terminal;
                state.reason = None;
                state.waiting_for_session = false;
                row.broker_stop_protection = Some(state);
                return self.save(manager, job, revision, row).await;
            }
            Remaining::Confirmed(quantity) => quantity,
        };

        if !allow_reattach {
            state.waiting_for_session = false;
            return self.save_reattach_gap(manager, job, revision, row, state, "reattach_deferred").await;
        }
        let Some(exit) = state.exit_attempt_id.as_deref() else { return Ok(()) };
        let date = self.date();
        let id = format!("{exit}:reattach");
        let scope = self.gateway.scope(&row.code, &date);
        let query = serde_json::json!({
            "scope": scope, "symbol": row.code, "trading_date": date, "venue": state.stop.venue,
        });
        let session = if crate::n18_order_guard::policy()
            .check(super::super::order_candle_guard::now(), !self.money.is_us(), crate::n18_order_guard::Operation::New)
            .is_ok()
        {
            self.gateway.read::<Value>("stop_session", query).await
        } else {
            Ok(Value::Null)
        };
        let end = match session {
            Ok(value) => value["session_end_utc"].as_i64(),
            Err(error) => {
                tracing::warn!(symbol = %row.code, %error, "watch-bot stop session unavailable");
                None
            }
        };
        let Some(end) = end.filter(|end| *end > super::super::order_candle_guard::now().timestamp()) else {
            state.waiting_for_session = true;
            return self.save_reattach_gap(manager, job, revision, row, state, "reattach_waiting_for_session").await;
        };
        let attempt = ReattachIntent {
            trading_date: date,
            created_at: super::super::order_candle_guard::now().to_rfc3339(),
            quantity,
            input_valid_until_utc: end,
        };
        let command = reattach_command(exit, &id, &scope, &row.code, &state.stop, &attempt);
        state.waiting_for_session = false;
        if let Err(error) = self.register(&command, &id, &scope).await {
            tracing::warn!(symbol = %row.code, %error, "watch-bot stop reattachment registration failed");
            return self.save_reattach_gap(manager, job, revision, row, state, "reattach_failed").await;
        }

        // The workspace owns the attempt before the transport can claim it.
        state.reattach = Some(attempt);
        state.phase = Phase::Gap;
        state.reason = Some("reattach_unconfirmed".into());
        row.broker_stop_protection = Some(state.clone());
        row.last_order_status = Some("broker_stop_protection_gap".into());
        row.last_order_message = Some(reattach_gap_message("reattach_unconfirmed"));
        self.save(manager, job, revision, row).await?;
        self.send_reattach(manager, job, revision, row, state, (id, command)).await
    }

    async fn send_reattach(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        mut state: State,
        (id, command): (String, Value),
    ) -> Result<(), String> {
        let quantity = state.reattach.as_ref().ok_or("재부착 의도 미확인")?.quantity;
        // decisions.md의 2026-12-02 사용자 결정에 따라 원래 손절가·지정가·거래소를 유지하는 재부착은 order_candle_guard::send의 봉 낡음 검사 예외다.
        match super::super::evaluation::send_registered_broker_stop(self, command).await {
            Ok((order, org)) => {
                if let Err(error) = self.activate_stop(job, row, &mut state, (id, quantity), (&order, &org)) {
                    tracing::warn!(symbol = %row.code, %error, "watch-bot stop reattachment identity unverified");
                    event_reattach_gap(job, row, "reattach_unconfirmed");
                    return self.save(manager, job, revision, row).await;
                }
                finish_reattach(job, row, state);
                self.save(manager, job, revision, row).await
            }
            Err(error) => {
                tracing::warn!(symbol = %row.code, %error, "watch-bot stop reattachment failed");
                let reason = reattach_failure(&error);
                if reason == "reattach_unconfirmed" {
                    event_reattach_gap(job, row, reason);
                    self.save(manager, job, revision, row).await
                } else {
                    self.save_reattach_gap(manager, job, revision, row, state, reason).await
                }
            }
        }
    }

    async fn save_reattach_gap(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        mut state: State,
        reason: &str,
    ) -> Result<(), String> {
        state.phase = Phase::Gap;
        state.reason = Some(reason.into());
        if row.broker_stop_protection.as_ref() != Some(&state) {
            event_reattach_gap(job, row, reason);
            row.broker_stop_protection = Some(state);
            self.save(manager, job, revision, row).await?;
        }
        Ok(())
    }

    async fn recover_reattach(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        mut state: State,
        allow_restore: bool,
    ) -> Result<(), String> {
        let attempt = state.reattach.as_ref().ok_or("재부착 의도 미확인")?;
        let exit = state.exit_attempt_id.as_deref().ok_or("재부착 매도 의도 미확인")?;
        let id = format!("{exit}:reattach");
        let scope = self.gateway.scope(&row.code, &attempt.trading_date);
        let observation: Observation = self.gateway.read("reconcile", serde_json::json!({
            "operation_id": id, "scope": scope, "symbol": row.code,
            "trading_date": attempt.trading_date, "venue": state.stop.venue,
        })).await?;
        if observation.input.operation_id != id || observation.input.expected_scope != scope
            || observation.symbol != row.code || observation.trading_date != attempt.trading_date
        {
            return Err("보호 주문 재부착 대사 범위 불일치".into());
        }
        if observation.verified(&id, &scope, &row.code)
            && observation.input.operation == "stop_new"
            && observation.input.ordered.parse().ok() == Some(attempt.quantity)
            && observation.venue == state.stop.venue
            && (self.gateway.provider != "kis" || observation.kis_exchange.as_ref()
                .is_some_and(|proof| venue_proven(&state.stop.venue, proof)))
        {
            let quantity = attempt.quantity;
            self.activate_stop(job, row, &mut state, (id, quantity),
                (&observation.order_no, &observation.organization_no))?;
            finish_reattach(job, row, state);
            self.save(manager, job, revision, row).await?;
            self.reconcile_resting(manager, job, revision, row).await?;
            // Evaluation rebuilds the runtime rows from the owned checkpoint.
            ownership::sync_job_runtime(job, &self.gateway.state.data_root);
            return Ok(());
        }
        if observation.receipt_operation_id.as_deref() == Some(&id) {
            if let Some(receipt) = observation.receipt {
                let reason = reattach_failure(&receipt.to_string());
                if allows_soft_stop_fallback(Some(reason)) {
                    self.save_reattach_gap(manager, job, revision, row, state, reason).await?;
                    ownership::sync_job_runtime(job, &self.gateway.state.data_root);
                    return Ok(());
                }
            } else if observation.attempted == Some(false)
                && observation.order_no.is_empty()
                && observation.input.operation == "stop_new"
            {
                // The gateway fsyncs its one-shot claim before broker egress.
                // Only an explicit unclaimed record can resume the saved command.
                let session_open = self.date() == attempt.trading_date && observation.session_open;
                let valid = attempt.input_valid_until_utc > super::super::order_candle_guard::now().timestamp();
                let owned = ownership::owned_quantity_for_symbol(job, &row.code, self.money);
                if allow_restore && session_open && valid && owned == attempt.quantity
                    && super::super::protect_ledger::mismatch(job, &row.code).is_none()
                {
                    let command = reattach_command(exit, &id, &scope, &row.code, &state.stop, attempt);
                    self.send_reattach(manager, job, revision, row, state, (id, command)).await?;
                } else {
                    let reason = if session_open { "reattach_failed" } else { "reattach_session_unavailable" };
                    self.save_reattach_gap(manager, job, revision, row, state, reason).await?;
                }
                ownership::sync_job_runtime(job, &self.gateway.state.data_root);
                return Ok(());
            }
        }
        let message = reattach_gap_message("reattach_unconfirmed");
        if row.last_order_message.as_deref() != Some(&message) {
            event_reattach_gap(job, row, "reattach_unconfirmed");
            self.save(manager, job, revision, row).await?;
        }
        Ok(())
    }

    pub(in crate::watch_bot) async fn reconcile_resting(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
    ) -> Result<(), String> {
        let Some(order) = row.broker_stop_order_no.as_deref() else { return Ok(()) };
        let cancelling = row.broker_stop_protection.as_ref().is_some_and(|state| {
            matches!(state.phase, Phase::CancelPending | Phase::CancelAccepted | Phase::CancelUnknown)
        });
        if !cancelling && row.broker_stop_protection.as_ref().is_some_and(State::blocks_new_intents) {
            return Ok(());
        }
        let Some(fill) = job.fills.iter().find(|fill| {
            fill.is_broker_stop_ledger
                && fill.stock_code == row.code
                && fill.parent_stop_order_id.as_deref() == Some(order)
                && fill.provider == self.gateway.provider
                && fill.account == self.gateway.account
        }) else {
            return Ok(());
        };
        let Some(ordered) = fill.submitted_quantity else { return Err("보호 주문 원수량 미확인".into()) };
        let operation = fill.id.clone();
        let trading_date = chrono::DateTime::parse_from_rfc3339(&fill.timestamp)
            .map(|at| self.date_for(at.with_timezone(&chrono::Utc)))
            .unwrap_or_else(|_| super::super::reconcile::fill_order_date(fill));
        if trading_date.is_empty() {
            return Ok(());
        }
        let scope = self.gateway.scope(&row.code, &trading_date);
        let observation: Observation = self
            .gateway
            .read(
                "reconcile",
                serde_json::json!({
                    "operation_id": operation, "scope": scope, "symbol": row.code,
                    "trading_date": trading_date, "order_no": order,
                }),
            )
            .await?;
        if !observation.verified(&operation, &scope, &row.code)
            || observation.input.operation != "stop_new"
            || observation.trading_date != trading_date
            || observation.original_order_no != order
            || !observation.children_complete
            || (self.gateway.provider == "kis"
                && (fill.broker_org_no.as_ref() != Some(&observation.organization_no)
                    || !observation.kis_exchange.as_ref().is_some_and(|proof| venue_proven(&observation.venue, proof))))
            || observation.input.ordered.parse().ok() != Some(ordered)
            || observation.child_order_no.as_ref().is_some_and(|child| child != &observation.order_no)
        {
            return Ok(());
        }
        let (Some(filled), Ok(remaining)) = (observation.filled_qty, observation.input.remaining.parse::<u64>()) else {
            return Ok(());
        };
        if observation.input.filled.parse().ok() != Some(filled) || filled.checked_add(remaining) != Some(ordered) {
            return Ok(());
        }
        let Some(amount) = observation.cumulative_amount.filter(|amount| *amount >= filled) else { return Ok(()) };
        if filled == 0
            || filled < fill.quantity
            || (filled == fill.quantity && fill.remaining_quantity == Some(remaining))
        {
            return Ok(());
        }
        let stop = Stop {
            order_no: order.into(),
            organization_no: observation.organization_no,
            venue: observation.venue,
            exchange_division: observation.kis_exchange.map_or_else(String::new, |proof| proof.division),
            ordered,
            trigger_price: 0,
            limit_price: fill.price,
        };
        let original = State {
            phase: Phase::Active,
            cancel_operation_id: if cancelling {
                row.broker_stop_protection.as_ref().unwrap().cancel_operation_id.clone()
            } else {
                operation
            },
            stop,
            trading_date,
            evidence_ref: observation.evidence_ref,
            signal_key: String::new(),
            input_valid_until_utc: 0,
            owner_ack: None,
            exit_attempt_id: None,
            exit_nosend_revision: None,
            restore_attempt_id: None,
            consumed_permit: None,
            reason: None,
            waiting_for_session: false,
            reattach: None,
            ratchet: None,
            trigger_source: row.broker_stop_trigger_source.clone(),
        };
        let ack = OwnerAck {
            order_no: observation.child_order_no.unwrap_or(observation.order_no),
            cumulative_cursor: filled,
            cumulative_amount: amount,
            cancelled_quantity: None,
            owner_accounting_revision: observation.revision,
        };
        let protection = row.broker_stop_protection.clone();
        self.apply_accounting(job, row, &original, &ack, remaining)?;
        if cancelling {
            row.broker_stop_protection = protection;
            if let Some(state) = &mut row.broker_stop_protection {
                state.owner_ack = Some(ack);
            }
        }
        if remaining == 0 && !cancelling {
            row.broker_stop_order_no = None;
            row.broker_stop_org_no = None;
            row.broker_stop_trigger_price = None;
            row.broker_stop_limit_price = None;
            row.broker_stop_trigger_source = None;
        }
        self.save(manager, job, revision, row).await
    }

    fn apply_accounting(
        &self,
        job: &mut WatchBotPersistedJob,
        row: &mut WatchBotStockRuntime,
        state: &State,
        ack: &OwnerAck,
        remaining: u64,
    ) -> Result<(), String> {
        let mut accounted = job.clone();
        let mut projection = row.clone();
        self.apply_accounting_checked(&mut accounted, &mut projection, state, ack, remaining)?;
        *job = accounted;
        *row = projection;
        Ok(())
    }

    fn apply_accounting_checked(
        &self,
        job: &mut WatchBotPersistedJob,
        row: &mut WatchBotStockRuntime,
        state: &State,
        ack: &OwnerAck,
        remaining: u64,
    ) -> Result<(), String> {
        if !ownership::ownership_ready(job) {
            return Err("보호 주문 체결의 작업 소유를 확인할 수 없습니다".into());
        }
        let before = ownership::owned_quantity_for_symbol(job, &row.code, self.money);
        let index = job.fills.iter().position(|fill| {
            fill.is_broker_stop_ledger
                && fill.stock_code == row.code
                && fill.parent_stop_order_id.as_ref() == Some(&state.stop.order_no)
                && fill.account == self.gateway.account
                && fill.provider == self.gateway.provider
                && fill.profile == self.gateway.profile
        });
        let index = match index {
            Some(index) => index,
            None => {
                let mut fill = self.ledger(row, &state.stop, &state.cancel_operation_id, state.stop.ordered);
                let date = chrono::NaiveDate::parse_from_str(&state.trading_date, "%Y%m%d")
                    .map_err(|error| error.to_string())?;
                fill.timestamp = if self.gateway.market == "us" {
                    use chrono::TimeZone;
                    chrono_tz::America::New_York
                        .from_local_datetime(&date.and_hms_opt(12, 0, 0).ok_or("보호 주문 거래일 오류")?)
                        .single()
                        .ok_or("보호 주문 거래일 오류")?
                        .to_rfc3339()
                } else {
                    format!("{}T09:00:00+09:00", date.format("%Y-%m-%d"))
                };
                job.fills.insert(0, fill);
                0
            }
        };
        let fill = &mut job.fills[index];
        if fill.quantity > ack.cumulative_cursor
            || fill.submitted_quantity != Some(state.stop.ordered)
            || (fill.quantity > 0 && fill.order_id.as_ref() != Some(&ack.order_no))
            || (fill.quantity == ack.cumulative_cursor
                && ack.cumulative_cursor > 0
                && fill.gross_amount != Some(ack.cumulative_amount))
        {
            return Err("보호 주문 체결 누계 불일치".into());
        }
        if job.fills.iter().enumerate().any(|(candidate, fill)| {
            candidate != index
                && fill.stock_code == row.code
                && fill.order_id.as_ref() == Some(&ack.order_no)
                && super::super::reconcile::fill_order_date(fill) == state.trading_date
        }) {
            return Err("보호 주문 체결번호가 다른 주문에 기록되어 있습니다".into());
        }
        let fill = &mut job.fills[index];
        fill.order_id = Some(ack.order_no.clone());
        fill.cancel_operation_id = Some(state.cancel_operation_id.clone());
        let delta = ack.cumulative_cursor - fill.quantity;
        if delta > before {
            return Err("보호 주문 체결이 작업 소유 수량을 초과합니다".into());
        }
        if delta > 0 {
            let event = WatchBotRuntimeEventEnvelope {
                kind: "order_fill".into(),
                market: self.gateway.market.into(),
                provider: self.gateway.provider.into(),
                profile: self.gateway.profile.into(),
                account: self.gateway.account.into(),
                symbol: row.code.clone(),
                order_id: Some(ack.order_no.clone()),
                side: Some("SELL".into()),
                event_at: now_rfc3339(),
                data: [
                    ("order_date".into(), Value::from(state.trading_date.clone())),
                    ("cumulative_filled_qty".into(), Value::from(ack.cumulative_cursor)),
                    ("cumulative_filled_amount".into(), Value::from(ack.cumulative_amount)),
                ]
                .into(),
                ..Default::default()
            };
            super::super::reconcile::apply_runtime_fill_event(&mut job.fills, &event, self.costs, self.money)?;
        }
        let fill = &mut job.fills[index];
        fill.remaining_quantity = Some(remaining);
        fill.reconciliation_status = Some(
            if remaining > 0 {
                "partial"
            } else if ack.cancelled_quantity.is_none_or(|qty| qty == 0) {
                "filled"
            } else if ack.cumulative_cursor == 0 {
                "cancelled"
            } else {
                "partial_cancelled"
            }
            .into(),
        );
        ownership::rebuild_job_owned_state(job, std::slice::from_mut(row), &HashMap::new(), self.money);
        if ownership::owned_quantity_for_symbol(job, &row.code, self.money) != before - delta {
            return Err("보호 주문 체결 소유 적용 수량 불일치".into());
        }
        Ok(())
    }

    fn ledger(&self, row: &WatchBotStockRuntime, stop: &Stop, id: &str, quantity: u64) -> WatchBotFill {
        WatchBotFill {
            id: id.into(),
            client_intent_id: Some(id.into()),
            timestamp: now_rfc3339(),
            stock_code: row.code.clone(),
            stock_name: row.name.clone(),
            side: "SELL".into(),
            provider: self.gateway.provider.into(),
            profile: self.gateway.profile.into(),
            account: self.gateway.account.into(),
            price: stop.limit_price,
            venue: Some(stop.venue.clone()),
            broker_org_no: Some(stop.organization_no.clone()).filter(|org| !org.is_empty()),
            submitted_quantity: Some(quantity),
            remaining_quantity: Some(quantity),
            is_broker_stop_ledger: true,
            parent_stop_order_id: Some(stop.order_no.clone()),
            reconciliation_status: Some("submitted".into()),
            ..Default::default()
        }
    }

    fn activate(
        &self,
        job: &mut WatchBotPersistedJob,
        row: &mut WatchBotStockRuntime,
        state: &mut State,
        order: &str,
        org: &str,
    ) -> Result<(), String> {
        let id = state.restore_attempt_id.as_deref().ok_or("복원 시도 미확인")?;
        let ack = state.owner_ack.as_ref().ok_or("보호 주문 취소량 미확인")?;
        let quantity = ack.cancelled_quantity.ok_or("보호 주문 취소량 미확인")?;
        self.activate_stop(job, row, state, (id.to_owned(), quantity), (order, org))
    }

    fn activate_stop(
        &self,
        job: &mut WatchBotPersistedJob,
        row: &mut WatchBotStockRuntime,
        state: &mut State,
        (id, quantity): (String, u64),
        (order, org): (&str, &str),
    ) -> Result<(), String> {
        if order.is_empty() || order == state.stop.order_no || (self.gateway.provider == "kis" && org.is_empty()) {
            return Err("복원 주문번호·조직 미확인".into());
        }
        let mut stop = state.stop.clone();
        stop.order_no = order.into();
        stop.organization_no = org.into();
        stop.ordered = quantity;
        if let Some(target) = state.ratchet.take() {
            stop.trigger_price = target.trigger_price;
            stop.limit_price = target.limit_price;
            if target.trigger_source.is_some() {
                state.trigger_source = target.trigger_source;
            }
        }
        let mut fill = self.ledger(row, &stop, &id, quantity);
        if let Some(attempt) = &state.reattach {
            fill.timestamp = attempt.created_at.clone();
        }
        fill.cancel_operation_id = Some(state.cancel_operation_id.clone());
        job.fills.insert(0, fill);
        row.broker_stop_order_no = Some(order.into());
        row.broker_stop_org_no = Some(org.into()).filter(|org: &String| !org.is_empty());
        row.broker_stop_trigger_price = Some(stop.trigger_price);
        row.broker_stop_limit_price = Some(stop.limit_price);
        row.broker_stop_trigger_source = state.trigger_source.clone();
        state.stop = stop;
        state.phase = Phase::Active;
        state.reason = None;
        state.waiting_for_session = false;
        Ok(())
    }

    async fn restore(
        &self,
        manager: &WatchBotManager,
        job: &mut WatchBotPersistedJob,
        revision: &mut u64,
        row: &mut WatchBotStockRuntime,
        mut state: State,
        observation: &Observation,
        live_price: Option<u64>,
    ) -> Result<(), String> {
        let scope = self.gateway.scope(&row.code, &state.trading_date);
        let Some(ack) = state.owner_ack.as_ref() else {
            return Ok(());
        };
        let quantity = ownership::owned_quantity_for_symbol(job, &row.code, self.money);
        if state.ratchet.is_some()
            && (quantity == 0
                || Some(quantity) != ack.cancelled_quantity
                || super::super::protect_ledger::mismatch(job, &row.code).is_some())
        {
            // The holding changed under the pending ratchet: it can never be restored
            // as planned, so free the soft stop today instead of waiting in RestoreDue.
            state.abandon_ratchet("ratchet_position_changed");
            row.broker_stop_protection = Some(state);
            return self.save(manager, job, revision, row).await;
        }
        if quantity == 0
            || Some(quantity) != ack.cancelled_quantity
            || super::super::protect_ledger::mismatch(job, &row.code).is_some()
            || crate::n18_order_guard::policy()
                .check(super::super::order_candle_guard::now(), !self.money.is_us(), crate::n18_order_guard::Operation::New)
                .is_err()
        {
            return Ok(());
        }
        let Some(permit) = state.permit(observation) else {
            return Ok(());
        };
        if let Some(target) = &state.ratchet {
            // Never send a stop on an unknown or already crossed market. Terminal (not
            // Gap) keeps the soft protective exit unblocked.
            let reason = match live_price {
                None => Some("ratchet_live_price_unavailable"),
                Some(live) if live <= target.trigger_price => Some("ratchet_target_breached"),
                Some(_) => None,
            };
            if let Some(reason) = reason {
                state.abandon_ratchet(reason);
                row.broker_stop_protection = Some(state);
                return self.save(manager, job, revision, row).await;
            }
        }
        let id = super::super::reconcile::new_attempt_id()?;
        let target = state
            .ratchet
            .as_ref()
            .map_or((state.stop.trigger_price, state.stop.limit_price), |t| (t.trigger_price, t.limit_price));
        let command = serde_json::json!({
            "operation_id": id, "scope": scope, "symbol": row.code, "trading_date": state.trading_date,
            "purpose": "stop_restore", "permit": permit, "quantity": quantity, "venue": state.stop.venue,
            "trigger_price": target.0, "limit_price": target.1,
            "evidence_ref": state.evidence_ref, "owner_accounting_revision": ack.owner_accounting_revision,
        });
        self.register(&command, &id, &scope).await?;
        state.restore_attempt_id = Some(id);
        state.consumed_permit = Some(permit);
        state.phase = Phase::RestorePending;
        row.broker_stop_protection = Some(state.clone());
        self.save(manager, job, revision, row).await?;
        // decisions.md의 2026-12-02 사용자 결정에 따라 원래 손절가·지정가·거래소를 유지하는 복원은 order_candle_guard::send의 봉 낡음 검사 예외다.
        match self.gateway.dispatch("stop_restore", command).await {
            Ok(payload) => {
                let id = order_outcome::accepted_order_id(&payload).ok_or("복원 주문번호 미확인")?;
                let org = super::super::evaluation::extract_broker_org_no(&payload).unwrap_or_default();
                self.activate(job, row, &mut state, &id, &org)?;
            }
            Err(error) => {
                if let Ok(receipt) = crate::n18_order_guard::strict_json(error.as_bytes()) {
                    Self::record_restore_failure(&mut state, &receipt);
                }
            }
        }
        row.broker_stop_protection = Some(state);
        self.save(manager, job, revision, row).await
    }
    fn record_restore_failure(state: &mut State, receipt: &Value) {
        let reason = match order_outcome::outcome(receipt) {
            Outcome::NotSent => order_outcome::denial_code(receipt),
            Outcome::Rejected(rejected) => Some(if rejected.code.is_empty() { rejected.reason } else { rejected.code }),
            _ => return,
        };
        if state.ratchet.is_some()
            && !matches!(reason.as_deref(), Some("order_session_unavailable" | "order_session_ended"))
        {
            // The broker refused the new price (or it was not sent for a non-session
            // reason): retrying cannot succeed, so do not strand the position.
            state.abandon_ratchet("ratchet_restore_rejected");
            return;
        }
        state.phase = Phase::RestoreDue;
        state.reason = reason;
    }
}

fn exit_fill<'a>(job: &'a WatchBotPersistedJob, row: &WatchBotStockRuntime, state: &State) -> Option<&'a WatchBotFill> {
    let attempt = state.exit_attempt_id.as_deref()?;
    job.fills.iter().find(|fill| {
        fill.client_intent_id.as_deref() == Some(attempt)
            && fill.cancel_operation_id.as_deref() == Some(&state.cancel_operation_id)
            && fill.stock_code.eq_ignore_ascii_case(&row.code)
            && fill.side == "SELL"
            && !fill.dry_run
    })
}

#[derive(Debug, PartialEq, Eq)]
enum Remaining {
    Pending,
    Unverified,
    Confirmed(u64),
}

fn remaining_quantity(
    job: &WatchBotPersistedJob,
    row: &WatchBotStockRuntime,
    state: &State,
    history: &[super::super::GatewayOrderHistoryOrder],
    holdings: &HashMap<String, GatewayHolding>,
    money: WatchBotMoney,
) -> Remaining {
    use super::super::{protect_ledger, reconcile};
    let Some(fill) = exit_fill(job, row, state) else { return Remaining::Unverified };
    let Some(order) = reconcile::matching_order_history(fill, history) else { return Remaining::Unverified };
    let Some(submitted) = fill.submitted_quantity else { return Remaining::Unverified };
    if submitted == 0 || order.order_qty != submitted || order.filled_qty != fill.quantity
        || order.filled_qty > submitted || reconcile::order_side(&order.order_type) != Some("SELL")
        || !ownership::ownership_ready(job) || protect_ledger::mismatch(job, &row.code).is_some()
    {
        return Remaining::Unverified;
    }
    let status = fill.reconciliation_status.as_deref();
    // Some history adapters retain the arithmetic unfilled quantity on an
    // explicitly cancelled order. The terminal owned ledger and cancellation
    // status must agree before that quantity ceases to count as working.
    let exit_terminal = status == Some("filled") && order.filled_qty == submitted && order.unfilled_qty == 0
        || matches!(status, Some("cancelled" | "partial_cancelled"))
            && matches!(order.status.trim().to_ascii_lowercase().as_str(),
                "cancelled" | "canceled" | "partial_cancelled" | "취소확인");
    if !exit_terminal {
        return if order.unfilled_qty > 0 && matches!(status, Some("submitted" | "pending" | "partial")) {
            Remaining::Pending
        } else {
            Remaining::Unverified
        };
    }
    if protect_ledger::pending(&job.fills, &row.code).sell != 0 {
        return Remaining::Unverified;
    }
    let owned = ownership::owned_quantity_for_symbol(job, &row.code, money);
    let normalized_code = row.code.trim().to_ascii_uppercase();
    if owned == 0 || holdings.get(&normalized_code).is_some_and(|holding| holding.quantity >= owned) {
        Remaining::Confirmed(owned)
    } else {
        Remaining::Unverified
    }
}

pub(in crate::watch_bot) fn confirmed_soft_stop_quantity(
    job: &WatchBotPersistedJob,
    row: &WatchBotStockRuntime,
    history: &[super::super::GatewayOrderHistoryOrder],
    holdings: &HashMap<String, GatewayHolding>,
    money: WatchBotMoney,
) -> Option<u64> {
    let state = row.broker_stop_protection.as_ref()?;
    if !state.definitive_reattach_failure() || row.broker_stop_order_no.is_some() {
        return None;
    }
    match remaining_quantity(job, row, state, history, holdings, money) {
        Remaining::Confirmed(quantity) if quantity > 0 => Some(quantity),
        _ => None,
    }
}

pub(in crate::watch_bot) fn mark_remaining_unverified(job: &mut WatchBotPersistedJob, row: &mut WatchBotStockRuntime) -> bool {
    let Some(state) = row.broker_stop_protection.as_mut().filter(|state| state.awaits_exit_settlement()) else { return false };
    if state.reason.as_deref() == Some("remaining_quantity_unverified") {
        return false;
    }
    state.phase = Phase::Gap;
    state.reason = Some("remaining_quantity_unverified".into());
    state.waiting_for_session = false;
    event_reattach_gap(job, row, "remaining_quantity_unverified");
    true
}

fn reattach_failure(error: &str) -> &'static str {
    match order_outcome::error_outcome(error) {
        Outcome::Rejected(_) => "reattach_rejected",
        Outcome::NotSent => match denial(error).as_deref() {
            Some("order_session_unavailable" | "order_session_ended") => "reattach_session_unavailable",
            _ => "reattach_failed",
        },
        _ => "reattach_unconfirmed",
    }
}

fn reattach_command(exit: &str, id: &str, scope: &str, symbol: &str, stop: &Stop, attempt: &ReattachIntent) -> Value {
    serde_json::json!({
        "operation_id": id, "scope": scope, "symbol": symbol, "trading_date": attempt.trading_date,
        "purpose": "decision_input", "side": "SELL", "order_type": "limit",
        "reattach_of": exit, "input_valid_until_utc": attempt.input_valid_until_utc, "venue": stop.venue,
        "quantity": attempt.quantity, "trigger_price": stop.trigger_price, "limit_price": stop.limit_price,
    })
}

fn reattach_gap_message(reason: &str) -> String {
    let detail = match reason {
        "awaiting_exit_settlement" => "매도 체결·취소 확인 중",
        "remaining_quantity_unverified" => "남은 보유 수량 미확인",
        "reattach_waiting_for_session" => "주문 세션 확인 대기",
        "reattach_session_unavailable" => "주문 세션 사용 불가",
        "reattach_deferred" => "재부착 실행 보류",
        "reattach_rejected" => "재부착 주문 거절",
        "reattach_unconfirmed" => "재부착 접수 미확인",
        _ => "재부착 실패",
    };
    let protection = reattach_protection_text(&Phase::Gap, Some(reason)).unwrap_or(NO_PROTECTION_TEXT);
    format!("손절 미부착 · {detail} · {protection}")
}

fn event_reattach_gap(job: &mut WatchBotPersistedJob, row: &mut WatchBotStockRuntime, reason: &str) {
    let message = reattach_gap_message(reason);
    row.last_order_status = Some("broker_stop_protection_gap".into());
    row.last_order_message = Some(message.clone());
    push_event(&mut job.events, new_event("risk", "warning", Some(&row.code), Some(&row.name),
        message, false, None));
}

fn finish_reattach(job: &mut WatchBotPersistedJob, row: &mut WatchBotStockRuntime, mut state: State) {
    if let Some(attempt) = state.reattach.take() {
        state.trading_date = attempt.trading_date;
    }
    row.broker_stop_protection = Some(state);
    row.last_order_status = Some("submitted".into());
    row.last_order_message = Some("남은 보유 수량의 증권사 손절 재부착 접수".into());
    push_event(&mut job.events, new_event("order", "info", Some(&row.code), Some(&row.name),
        "남은 보유 수량의 증권사 손절 재부착 접수".into(), false, None));
}

pub(in crate::watch_bot) fn denial(error: &str) -> Option<String> {
    order_outcome::denial_code(&crate::n18_order_guard::strict_json(error.as_bytes()).ok()?)
}

pub(in crate::watch_bot) fn exit_disposition(state: &mut State, error: Option<&str>, revision: u64) {
    match error {
        None => {
            state.phase = Phase::ExitPending;
            state.reason = Some("awaiting_exit_settlement".into());
            state.waiting_for_session = false;
        }
        Some(error) => match order_outcome::error_outcome(error) {
            Outcome::NotSent => {
                state.reason = denial(error);
                if matches!(state.reason.as_deref(), Some("order_input_expired" | "stale_candles")) {
                    state.phase = Phase::ExitPending;
                    state.exit_nosend_revision = Some(revision);
                } else {
                    state.phase = Phase::Gap;
                }
            }
            Outcome::Rejected(_) => {
                state.reason = Some("broker_rejected".into());
                state.phase = Phase::Gap;
            }
            _ => {}
        },
    }
}

pub(in crate::watch_bot) fn record_exit_disposition(
    job: &mut WatchBotPersistedJob,
    attempt: &str,
    error: Option<&str>,
    revision: u64,
) {
    for row in &mut job.stocks {
        if let Some(state) = row
            .broker_stop_protection
            .as_mut()
            .filter(|state| state.phase == Phase::ExitPending && state.exit_attempt_id.as_deref() == Some(attempt))
        {
            exit_disposition(state, error, revision);
        }
    }
}

#[cfg(test)]
#[path = "broker_stop_tests.rs"]
mod tests;
