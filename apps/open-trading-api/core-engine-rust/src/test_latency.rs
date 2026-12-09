//! 벽시계 지연 상한은 **비차단 기록**이다 — 2026-11-04 사용자 결정.
//!
//! 논리 단언(호출 수·행 수·건강 상태)은 차단으로 남기고, 부하에 흔들리는 벽시계
//! 상한만 초과 사실을 stderr 에 남겨 tz-matrix·검증 로그에서 읽게 한다. 느린 기계에서
//! 실패로 판정되던 지연 시험(`live5_daily_full_window_...`)의 거짓 실패를 없앤다.
//! 백테스트 저장소 `#47` S1/S4 와 같은 방식이다.
//!
//! 초과는 시험을 실패시키지 않는다 — 이 함수는 반환값이 없다. 기록만이 목적이다.

/// `measured_ms` 가 `budget_ms` 를 넘으면 한 줄을 stderr 에 직기록한다.
///
/// # 왜 `eprintln!` 이 아닌가
/// libtest 는 **통과한** 시험의 stdout/stderr 를 캡처 버퍼에 가둬 실패할 때만 보여
/// 준다. 그대로 두면 `tz-matrix-test.sh` 의 통과 존 로그에서 초과 기록이 사라져
/// "왜 느렸는지" 를 볼 수 없다. 그래서 러너 캡처를 거치지 않는 fd 2 에 직접 쓴다.
pub(crate) fn record_latency_budget(test: &str, metric: &str, measured_ms: u128, budget_ms: u128) {
    if measured_ms <= budget_ms {
        return;
    }
    let line = format!(
        "LATENCY-BUDGET-EXCEEDED (non-blocking) test={test} metric={metric} measured_ms={measured_ms} budget_ms={budget_ms}\n"
    );
    // `eprintln!` 은 libtest 캡처를 타서 통과한 시험의 출력이 사라진다. 같은 fd 2 라도
    // `io::stderr()` 핸들 직접 쓰기는 캡처 버퍼를 거치지 않는다.
    use std::io::Write;
    let _ = std::io::stderr().write_all(line.as_bytes());
}
