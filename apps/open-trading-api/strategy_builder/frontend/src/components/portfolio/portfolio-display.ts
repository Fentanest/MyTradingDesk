/**
 * 포트폴리오 숫자 표시 의미만 소유한다. 방향색과 잔고 원값으로 그리는 매입가액
 * 가용성을 한곳에서 판정한다. 평가액·손익·환율까지 이 helper에서 다시 계산하는
 * 안은 서버/실시간 가격 계약을 중복하므로 기각했다. 비유한 값은 색을 붙이지
 * 않고 0만 중립으로 표시한다.
 */

export type PortfolioDirectionClass = "ds-up" | "ds-down" | "ds-flat" | "";

/** Shared up/down/flat → direction CSS class mapping. */
export function directionClassFor(direction: string | null | undefined): PortfolioDirectionClass {
  if (direction === "up") return "ds-up";
  if (direction === "down") return "ds-down";
  if (direction === "flat") return "ds-flat";
  return "";
}

export function portfolioDirectionClass(
  value: number | null | undefined,
): PortfolioDirectionClass {
  if (value == null || !Number.isFinite(value)) return "";
  return directionClassFor(value > 0 ? "up" : value < 0 ? "down" : "flat");
}

export function portfolioPurchaseAmount(
  quantity: number,
  averagePrice: number | null | undefined,
): number | null {
  if (quantity === 0 || averagePrice == null) return null;
  const amount = quantity * averagePrice;
  return Number.isFinite(amount) ? amount : null;
}

/** A period without a value while the whole-history return exists has too short a record (N8). */
export function periodPercentage(value: number | null | undefined, all: number | null | undefined): string {
  if (value != null && Number.isFinite(value)) return `${value.toFixed(2)}%`;
  return all != null && Number.isFinite(all) ? "기간 미달" : "—";
}
