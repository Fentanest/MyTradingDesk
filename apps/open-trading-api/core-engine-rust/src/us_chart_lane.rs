//! Chart refresh context. Physical sends use the shared broker coordinator's
//! limits; chart views do not own a second token bucket or wait budget.
tokio::task_local! { pub(crate) static VALIDATION: bool; }
pub(crate) fn validation() -> bool {
    VALIDATION.try_with(|v| *v).unwrap_or(false)
}
