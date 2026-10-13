import type { DeskCandle } from "../types";

/**
 * 캔들 시계열 정규화 — lightweight-charts 는 시간이 **엄격히 증가**해야 하며
 * 중복/역순/NaN 이 하나라도 섞이면 assertion 으로 차트 전체가 죽는다
 * ("data must be asc ordered by time" → 화면에는 Application error).
 *
 * 실측(2026-08-02, 000660): 캔들스토어 UN 일봉에 중복 날짜 18건 — NX 저장소에
 * 동일 행 2건이 들어있고, UN 응답은 스테일 부분 행 + 정상 병합 행을 함께 낸다.
 * 정상 병합 행이 배열 뒤쪽에 오므로 **같은 시각은 마지막 행이 이긴다**.
 * 근본 수정은 캔들스토어 쪽 몫이고, 여기는 어떤 입력에도 차트가 살아남게
 * 하는 방어 계층이다.
 */
export function normalizeCandleSeries(candles: DeskCandle[]): DeskCandle[] {
  const byTime = new Map<number, DeskCandle>();
  for (const c of candles) {
    if (!Number.isFinite(c.time)) continue;
    // OHLC 에 NaN 이 섞인 오염 행은 값을 지어내 메꾸지 않고 행째 버린다.
    if (![c.open, c.high, c.low, c.close, c.volume].every(Number.isFinite)) continue;
    // `unsettled`(진행 중 봉 표식)를 포함한 부가 필드는 그대로 통과시킨다 —
    // 차트 라이브 틱 경로가 마지막 봉을 덧칠해도 되는지 판정하는 근거다.
    byTime.set(c.time, c);
  }
  return Array.from(byTime.values()).sort((a, b) => a.time - b.time);
}
