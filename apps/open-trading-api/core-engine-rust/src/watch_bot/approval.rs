use super::{now_rfc3339, WatchBotApprovalCandidate, WatchBotPersistedJob};

const MAX_APPROVAL_CANDIDATES: usize = 500;
pub(super) const CURRENT_APPROVAL_POLICY_VERSION: u32 = 1;
pub(super) const APPROVAL_POLICY_READY: &str = "ready";
pub(super) const APPROVAL_POLICY_ADMISSION_REQUIRED: &str = "admission_required";

pub(super) fn policy_status(job: &WatchBotPersistedJob) -> &'static str {
    if job.config.dry_run || job.config.approval_policy_version >= CURRENT_APPROVAL_POLICY_VERSION {
        APPROVAL_POLICY_READY
    } else {
        APPROVAL_POLICY_ADMISSION_REQUIRED
    }
}

pub(super) fn admit_legacy_policy(
    job: &mut WatchBotPersistedJob,
    approval_mode: &str,
) -> Result<(), String> {
    if job.config.dry_run {
        return Err("dry-run job does not require approval-policy admission".to_string());
    }
    if job.config.approval_policy_version >= CURRENT_APPROVAL_POLICY_VERSION {
        return Err("approval policy was already admitted".to_string());
    }
    job.config.approval_mode = match approval_mode.trim().to_ascii_lowercase().as_str() {
        "automatic" => "automatic".to_string(),
        "manual" => "manual".to_string(),
        _ => return Err("approval_mode must be manual or automatic".to_string()),
    };
    job.config.approval_policy_version = CURRENT_APPROVAL_POLICY_VERSION;
    job.config.updated_at = now_rfc3339();
    Ok(())
}

pub(super) enum ApprovalGate {
    Awaiting,
    Rejected,
    Approved(u64),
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
        .ok_or_else(|| format!("approval candidate not found: {candidate_id}"))?;
    if row.status != "pending" {
        return Err(format!("approval candidate is already {}", row.status));
    }
    match decision.trim().to_ascii_lowercase().as_str() {
        "approve" => {
            let quantity = quantity.unwrap_or(row.proposed_quantity);
            if quantity == 0 || quantity > row.proposed_quantity {
                return Err("approved quantity must be within 1..=proposed_quantity".to_string());
            }
            row.status = "approved".to_string();
            row.approved_quantity = Some(quantity);
        }
        "reject" => {
            row.status = "rejected".to_string();
            row.approved_quantity = None;
        }
        _ => return Err("decision must be approve or reject".to_string()),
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

    fn legacy_job(dry_run: bool) -> WatchBotPersistedJob {
        serde_json::from_value(serde_json::json!({
            "config": {
                "id": "legacy",
                "name": "legacy",
                "strategy_name": "legacy",
                "approval_mode": "automatic",
                "dry_run": dry_run
            }
        }))
        .expect("legacy job fixture")
    }

    #[test]
    fn legacy_live_policy_requires_operator_admission_and_is_versioned_once() {
        let mut job = legacy_job(false);
        assert_eq!(job.config.approval_policy_version, 0);
        assert_eq!(policy_status(&job), APPROVAL_POLICY_ADMISSION_REQUIRED);

        admit_legacy_policy(&mut job, "manual").expect("operator admission");
        assert_eq!(job.config.approval_mode, "manual");
        assert_eq!(
            job.config.approval_policy_version,
            CURRENT_APPROVAL_POLICY_VERSION
        );
        assert_eq!(policy_status(&job), APPROVAL_POLICY_READY);
        assert!(admit_legacy_policy(&mut job, "automatic").is_err());

        let dry = legacy_job(true);
        assert_eq!(policy_status(&dry), APPROVAL_POLICY_READY);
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
