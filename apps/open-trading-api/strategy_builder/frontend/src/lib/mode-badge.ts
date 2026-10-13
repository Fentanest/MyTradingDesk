/**
 * 거래 모드 배지.
 *
 * 이 프로젝트는 KIS 모의투자를 쓰지 않는다. 모의는 시세 커버리지와 체결
 * 규칙이 실전과 달라서, 모의로 검증한 결과가 실전에서 그대로 성립하지
 * 않는다. 그래서 표시할 모드는 실전 하나뿐이다.
 *
 * `isPaperMode` 는 호출부 호환을 위해 남기되 항상 false 다 — 지우면
 * 각 화면이 자기 나름의 "모의" 판정을 되살릴 여지가 생긴다.
 */
export function isPaperMode(_mode?: string | null) {
  return false;
}

export function modeBadgeLabel(_mode?: string | null) {
  return "실전";
}

export function modeBadgeClasses(_mode?: string | null) {
  return "bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400";
}
