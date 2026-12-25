//! 차트 공용 요청/관측 시계와 테스트 전용 고정·통지 훅(훅만 `#[cfg(test)]`).
//!
//! # 왜 별도 모듈인가
//! `history_cache` 비시험 파일은 K2-3f 구조 경계상 `ls_overseas_chart` 의
//! `desk::`/`params::` 만 참조할 수 있다. 분봉 차트 시험이 고정한 시계를
//! `history_cache::provider::observation_now_ts` 까지 같은 값으로 보게 하려면
//! 이 훅이 차트 라우트 루트 밖의 최하위 공용 모듈에 있어야 한다.
//! `test_latency.rs` 와 같은 `#[cfg(test)]` crate-root 모듈이다.
//!
//! # 왜 필요한가
//! 요청 시계(`request_now`)는 슬롯 대기 **전에** 잡고, 같은 분의 요청은 한 번의 tail
//! 을 공유한다. 벽시계로 그 경계를 다루면 시험마다 분·초 경계를 넘나드는 경쟁이 생겨
//! `TZ=Pacific/Kiritimati` 같은 부하에서 거짓 실패가 났다(L7-K2-S3). 시계를 고정하고
//! "시계를 잡았다"는 통지를 받으면 경계를 결정적으로 세울 수 있다.
//!
//! 반드시 [`Enabled`] RAII 가드로 켜고, 가드가 드롭되면(패닉 포함) 벽시계·무통지로
//! 돌아간다.

#[cfg(test)]
use std::collections::BTreeMap;
#[cfg(test)]
use std::sync::{Mutex, MutexGuard};
#[cfg(test)]
use tokio::sync::mpsc::{unbounded_channel, UnboundedReceiver, UnboundedSender};

/// Request/observation clock shared by chart modules. Production uses the wall
/// clock; tests may freeze one symbol's clock through [`Enabled`].
pub(crate) fn now_ts(symbol: &str) -> i64 {
    #[cfg(test)]
    if let Some(ts) = frozen_ts(symbol) {
        return ts;
    }
    #[cfg(not(test))]
    let _ = symbol;
    chrono::Utc::now().timestamp()
}

#[cfg(test)]
#[derive(Default)]
struct Hooks {
    // 종목별 고정 시각 — 다른 종목 요청은 벽시계를 그대로 쓴다. 시험은 자기
    // 종목 항목만 등록·갱신·제거하므로 병렬 시험끼리 서로의 시계를 건드리지 않는다.
    frozen: BTreeMap<String, i64>,
    // 종목별 통지 — 다른 시험이 낸 요청이 이 시험의 통지로 새지 않게 거른다.
    captured: BTreeMap<String, UnboundedSender<()>>,
}

#[cfg(test)]
static HOOKS: Mutex<Hooks> = Mutex::new(Hooks {
    frozen: BTreeMap::new(),
    captured: BTreeMap::new(),
});

#[cfg(test)]
fn hooks() -> MutexGuard<'static, Hooks> {
    HOOKS
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner)
}

/// `symbol` 의 요청에 고정된 시각. 해당 종목이 아니거나 가드가 없으면 `None`.
#[cfg(test)]
pub(crate) fn frozen_ts(symbol: &str) -> Option<i64> {
    let h = hooks();
    h.frozen.get(symbol).copied()
}

/// 요청이 `request_now` 를 잡은 직후 통지한다(가드가 없거나 다른 종목이면 무시).
#[cfg(test)]
pub(crate) fn captured(symbol: &str) {
    if let Some(tx) = hooks().captured.get(symbol) {
        let _ = tx.send(());
    }
}

/// 고정 시계 + 대기 종목의 캡처 통지. 드롭하면 원래대로 되돌린다.
#[cfg(test)]
pub(crate) struct Enabled {
    symbol: String,
    captures: UnboundedReceiver<()>,
}

#[cfg(test)]
impl Enabled {
    pub(crate) fn freeze(ts: i64, symbol: &str) -> Self {
        let symbol = symbol.to_ascii_uppercase();
        let (tx, rx) = unbounded_channel();
        let mut h = hooks();
        h.frozen.insert(symbol.clone(), ts);
        h.captured.insert(symbol.clone(), tx);
        drop(h);
        Self {
            symbol,
            captures: rx,
        }
    }

    /// 실행 중인 요청이 다음에 잡을 시각으로 전진시킨다.
    pub(crate) fn set(&self, ts: i64) {
        hooks().frozen.insert(self.symbol.clone(), ts);
    }

    /// 다음 요청이 `request_now` 를 잡았다는 통지(슬롯 대기 전).
    pub(crate) async fn next_capture(&mut self) {
        self.captures
            .recv()
            .await
            .expect("clock guard lives until the test ends");
    }
}

#[cfg(test)]
impl Drop for Enabled {
    fn drop(&mut self) {
        let mut h = hooks();
        h.frozen.remove(&self.symbol);
        h.captured.remove(&self.symbol);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn dropping_one_symbol_guard_keeps_the_other_symbol_clock() {
        let a = Enabled::freeze(100, "SYM_A");
        let b = Enabled::freeze(200, "SYM_B");
        assert_eq!(frozen_ts("SYM_A"), Some(100));
        assert_eq!(frozen_ts("SYM_B"), Some(200));
        drop(a);
        assert_eq!(frozen_ts("SYM_A"), None);
        assert_eq!(frozen_ts("SYM_B"), Some(200));
        assert!(hooks().captured.contains_key("SYM_B"));
        b.set(300);
        assert_eq!(frozen_ts("SYM_B"), Some(300));
        drop(b);
        assert_eq!(frozen_ts("SYM_B"), None);
    }
}
