use super::{now_rfc3339, WatchBotApprovalCandidate, WatchBotPersistedJob};

const MAX_APPROVAL_CANDIDATES: usize = 500;
pub(super) const CURRENT_APPROVAL_POLICY_VERSION: u32 = 1;
pub(super) const APPROVAL_POLICY_READY: &str = "ready";
pub(super) fn policy_status(_job: &WatchBotPersistedJob) -> &'static str {
    APPROVAL_POLICY_READY
}

pub(super) fn admit_legacy_policy(
    job: &mut WatchBotPersistedJob,
    approval_mode: &str,
) -> Result<(), String> {
    if job.config.dry_run {
        return Err("가상 매매 작업은 실주문 승인 설정이 필요 없습니다".to_string());
    }
    if job.config.approval_policy_version >= CURRENT_APPROVAL_POLICY_VERSION {
        return Err("실주문 승인 방식은 이미 확정되었습니다".to_string());
    }
    job.config.approval_mode = match approval_mode.trim().to_ascii_lowercase().as_str() {
        "automatic" => "automatic".to_string(),
        "manual" => "manual".to_string(),
        _ => return Err("실주문 승인은 수동 또는 자동 중 하나를 선택해야 합니다".to_string()),
    };
    job.config.approval_policy_version = CURRENT_APPROVAL_POLICY_VERSION;
    job.config.updated_at = now_rfc3339();
    Ok(())
}

pub(super) enum ApprovalGate {
    Awaiting,
    Rejected,
    Approved(u64),
    /// Manual-approval job that opted in (`allow_auto_protective_exit`): a hard
    /// protective exit goes out without a queued approval. Audited separately.
    ApprovedAutoProtective(u64),
}

/// Consume the saved approval mode after the ordinary order guards.
/// U1: manual mode lets hard protective exits through only when the job opted in
/// with `allow_auto_protective_exit`.
pub(super) fn gate_order(
    config: &super::WatchBotJobConfig,
    rows: &mut Vec<WatchBotApprovalCandidate>,
    signal_key: &str, stock_code: &str, side: &str, quantity: u64,
    is_protective_exit: bool,
) -> ApprovalGate {
    if config.approval_mode == "automatic" { ApprovalGate::Approved(quantity) }
    else if config.allow_auto_protective_exit && is_protective_exit { ApprovalGate::ApprovedAutoProtective(quantity) }
    else { gate_candidate(rows, signal_key, stock_code, side, quantity) }
}

/// Admit an already-guarded live candidate. Repeated cycles reuse the same
/// signal-key row, so restarts cannot create duplicate approval requests.
pub(super) fn gate_candidate(
    rows: &mut Vec<WatchBotApprovalCandidate>,
    signal_key: &str,
    stock_code: &str,
    side: &str,
    proposed_quantity: u64,
) -> ApprovalGate {
    if let Some(row) = rows.iter_mut().find(|row| row.signal_key == signal_key) {
        return match row.status.as_str() {
            "approved" => ApprovalGate::Approved(
                row.approved_quantity
                    .unwrap_or(row.proposed_quantity)
                    .min(proposed_quantity)
                    .max(1),
            ),
            "rejected" | "consumed" | "superseded" => ApprovalGate::Rejected,
            _ => ApprovalGate::Awaiting,
        };
    }
    rows.push(WatchBotApprovalCandidate {
        id: format!("approval:{stock_code}:{signal_key}"),
        signal_key: signal_key.to_string(),
        stock_code: stock_code.to_string(),
        side: side.to_string(),
        proposed_quantity,
        approved_quantity: None,
        status: "pending".to_string(),
        guards_passed_at: now_rfc3339(),
        decided_at: None,
        decision_note: None,
    });
    if rows.len() > MAX_APPROVAL_CANDIDATES {
        let removable = rows
            .iter()
            .position(|row| matches!(row.status.as_str(), "consumed" | "rejected" | "superseded"));
        if let Some(index) = removable {
            rows.remove(index);
        }
    }
    ApprovalGate::Awaiting
}

pub(super) fn decide_candidate(
    rows: &mut [WatchBotApprovalCandidate],
    candidate_id: &str,
    decision: &str,
    quantity: Option<u64>,
    note: Option<String>,
) -> Result<WatchBotApprovalCandidate, String> {
    let row = rows
        .iter_mut()
        .find(|row| row.id == candidate_id)
        .ok_or_else(|| "승인 후보를 찾을 수 없습니다".to_string())?;
    if row.status != "pending" {
        return Err("이미 처리된 승인 후보입니다".to_string());
    }
    match decision.trim().to_ascii_lowercase().as_str() {
        "approve" => {
            let quantity = quantity.unwrap_or(row.proposed_quantity);
            if quantity == 0 || quantity > row.proposed_quantity {
                return Err(format!(
                    "승인 수량은 1주부터 {}주까지 입력할 수 있습니다",
                    row.proposed_quantity
                ));
            }
            row.status = "approved".to_string();
            row.approved_quantity = Some(quantity);
        }
        "reject" => {
            row.status = "rejected".to_string();
            row.approved_quantity = None;
        }
        _ => return Err("승인 또는 거절 중 하나를 선택해야 합니다".to_string()),
    }
    row.decided_at = Some(now_rfc3339());
    row.decision_note = note
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty());
    Ok(row.clone())
}

pub(super) fn consume_candidate(rows: &mut [WatchBotApprovalCandidate], signal_key: &str) {
    if let Some(row) = rows
        .iter_mut()
        .find(|row| row.signal_key == signal_key && row.status == "approved")
    {
        row.status = "consumed".to_string();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn degate_saved_modes_and_user_change_drive_actual_approval_gate() {
        use serde_json::json;
        for (mode, manual) in [(Some("manual"), true),(Some("automatic"), false),(None, true)] {
            let mut input=json!({"config":{"id":"legacy","name":"legacy","strategy_name":"legacy","dry_run":false,"approval_policy_version":0}});
            if let Some(mode)=mode { input["config"]["approval_mode"]=json!(mode); }
            let mut job:WatchBotPersistedJob=serde_json::from_value(input).unwrap();
            assert_eq!(job.config.approval_mode,if manual {"manual"} else {"automatic"});
            assert_eq!(policy_status(&job),APPROVAL_POLICY_READY);
            let gate=gate_order(&job.config,&mut job.approval_candidates,"entry","005930","BUY",10,false);
            if manual {
                assert!(matches!(gate,ApprovalGate::Awaiting));
                assert_eq!(job.approval_candidates[0].proposed_quantity,10);
                let id=job.approval_candidates[0].id.clone();
                decide_candidate(&mut job.approval_candidates,&id,"approve",Some(7),None).unwrap();
                assert!(matches!(gate_order(&job.config,&mut job.approval_candidates,"entry","005930","BUY",10,false),ApprovalGate::Approved(7)));
            } else { assert!(matches!(gate,ApprovalGate::Approved(10))); assert!(job.approval_candidates.is_empty()); }
            assert_eq!(job.config.approval_policy_version,0,"reading/evaluation must not migrate stored jobs");
            // This is the existing explicit user-setting endpoint, not startup migration.
            admit_legacy_policy(&mut job,"automatic").unwrap();
            assert!(matches!(gate_order(&job.config,&mut job.approval_candidates,"next","005930","BUY",9,false),ApprovalGate::Approved(9)));
        }
    }

    #[test]
    fn approval_is_deduped_bounded_and_cannot_increase_quantity() {
        let mut rows = Vec::new();
        assert!(matches!(
            gate_candidate(&mut rows, "s1", "005930", "BUY", 10),
            ApprovalGate::Awaiting
        ));
        assert!(matches!(
            gate_candidate(&mut rows, "s1", "005930", "BUY", 10),
            ApprovalGate::Awaiting
        ));
        assert_eq!(rows.len(), 1);
        let id = rows[0].id.clone();
        assert!(decide_candidate(&mut rows, &id, "approve", Some(11), None).is_err());
        decide_candidate(
            &mut rows,
            &id,
            "approve",
            Some(4),
            Some("risk reduced".into()),
        )
        .unwrap();
        assert!(matches!(
            gate_candidate(&mut rows, "s1", "005930", "BUY", 10),
            ApprovalGate::Approved(4)
        ));
        consume_candidate(&mut rows, "s1");
        assert!(matches!(
            gate_candidate(&mut rows, "s1", "005930", "BUY", 10),
            ApprovalGate::Rejected
        ));
    }
}
