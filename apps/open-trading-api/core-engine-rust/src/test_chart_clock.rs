//! 테스트 전용 시계·통지 훅. 운영 빌드에는 존재하지 않는다(`#[cfg(test)]`).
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

use std::sync::{Mutex, MutexGuard};
use tokio::sync::mpsc::{unbounded_channel, UnboundedReceiver, UnboundedSender};

#[derive(Default)]
struct Hooks {
    // (종목, 고정 시각) — 같은 바이너리의 다른 시험·다른 종목 요청은 벽시계를
    // 그대로 쓴다. 시험은 자기 종목만 고정한다.
    frozen: Option<(String, i64)>,
    // (종목, 통지) — 다른 시험이 낸 요청이 이 시험의 통지로 새지 않게 거른다.
    captured: Option<(String, UnboundedSender<()>)>,
}

static HOOKS: Mutex<Hooks> = Mutex::new(Hooks {
    frozen: None,
    captured: None,
});

fn hooks() -> MutexGuard<'static, Hooks> {
    HOOKS
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner)
}

/// `symbol` 의 요청에 고정된 시각. 해당 종목이 아니거나 가드가 없으면 `None`.
pub(crate) fn frozen_ts(symbol: &str) -> Option<i64> {
    let h = hooks();
    let (only, ts) = h.frozen.as_ref()?;
    (only == symbol).then_some(*ts)
}

/// 요청이 `request_now` 를 잡은 직후 통지한다(가드가 없거나 다른 종목이면 무시).
pub(crate) fn captured(symbol: &str) {
    if let Some((only, tx)) = hooks().captured.as_ref() {
        if only == symbol {
            let _ = tx.send(());
        }
    }
}

/// 고정 시계 + 대기 종목의 캡처 통지. 드롭하면 원래대로 되돌린다.
pub(crate) struct Enabled {
    symbol: String,
    captures: UnboundedReceiver<()>,
}

impl Enabled {
    pub(crate) fn freeze(ts: i64, symbol: &str) -> Self {
        let symbol = symbol.to_ascii_uppercase();
        let (tx, rx) = unbounded_channel();
        let mut h = hooks();
        h.frozen = Some((symbol.clone(), ts));
        h.captured = Some((symbol.clone(), tx));
        drop(h);
        Self {
            symbol,
            captures: rx,
        }
    }

    /// 실행 중인 요청이 다음에 잡을 시각으로 전진시킨다.
    pub(crate) fn set(&self, ts: i64) {
        hooks().frozen = Some((self.symbol.clone(), ts));
    }

    /// 다음 요청이 `request_now` 를 잡았다는 통지(슬롯 대기 전).
    pub(crate) async fn next_capture(&mut self) {
        self.captures
            .recv()
            .await
            .expect("clock guard lives until the test ends");
    }
}

impl Drop for Enabled {
    fn drop(&mut self) {
        let mut h = hooks();
        h.frozen = None;
        h.captured = None;
    }
}
