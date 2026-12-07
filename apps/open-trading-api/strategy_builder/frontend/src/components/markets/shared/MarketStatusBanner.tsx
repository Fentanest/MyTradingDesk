"use client";

import {
  marketStatusUnverifiedFor,
  useMarketStatus,
} from "@/components/markets/shared/useMarketRealtimeAlerts";
import type { LsMarketStatus } from "@/lib/api/market";

const MARKET_LABEL: Record<string, string> = {
  kospi: "코스피",
  kosdaq: "코스닥",
  unknown: "시장",
};

function marketLabel(market: string): string {
  return MARKET_LABEL[market] ?? market.toUpperCase();
}

// MarketStatusBanner surfaces market-wide 사이드카(sidecar)/서킷브레이커(circuit
// breaker) events (md:market-status, KIS H0STMKO0), next to the top-right gear. It is self-quiet:
// when no market control is active it renders nothing, so it never clutters the bar.
// 재기동 직후처럼 장운영 프레임을 아직 못 받은 사실은 별도 중립 칩으로 표시한다.
export function MarketStatusBanner({
  alerts: alertsProp,
  unverified: unverifiedProp,
}: {
  /**
   * 이미 폴해 둔 경보 목록. 데스크처럼 상위 페이지가 폴 훅을 직접 소유한 경우
   * (규칙 7 — 같은 엔드포인트를 배너가 또 폴하지 않게) 여기로 내려주면 내부
   * 폴이 꺼진다. 무인자 사용처는 종전대로 내부 10초 폴로 동작한다.
   */
  alerts?: LsMarketStatus[];
  /** 재기동 직후 미확인 표기. 미전달 시 내부 폴 결과로 판정한다. */
  unverified?: boolean;
}) {
  const internal = useMarketStatus(undefined, alertsProp === undefined);
  const alerts = alertsProp ?? internal.alerts;
  const unverified =
    unverifiedProp ?? (alertsProp === undefined ? marketStatusUnverifiedFor(internal, null) : false);
  if (alerts.length === 0 && !unverified) {
    return null;
  }

  const chips: Array<{ key: string; label: string; tone: "circuit" | "sidecar" }> =
    [];
  // 한투 장운영은 축(KRX·NXT·통합)마다 한 행이다 — 같은 시장·경보는 칩 하나.
  for (const alert of alerts) {
    const label = marketLabel(alert.market);
    if (alert.circuit === "on" && !chips.some((chip) => chip.key === `${alert.market}-circuit`)) {
      chips.push({
        key: `${alert.market}-circuit`,
        label: `${label} 써킷브레이커`,
        tone: "circuit",
      });
    }
    if (alert.sidecar === "on" && !chips.some((chip) => chip.key === `${alert.market}-sidecar`)) {
      chips.push({
        key: `${alert.market}-sidecar`,
        label: `${label} 사이드카`,
        tone: "sidecar",
      });
    }
  }
  if (chips.length === 0 && !unverified) {
    return null;
  }

  return (
    <div
      role="status"
      aria-label="시장 운영 경보"
      className="flex flex-wrap items-center gap-1.5"
    >
      {unverified ? (
        <span
          data-testid="market-status-unverified"
          title="장운영(서킷브레이커·사이드카) 수신 기록 기준 · 재기동 직후 미확인"
          className="inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-slate-300 bg-slate-50 px-2.5 py-1 text-[11px] font-bold text-slate-600"
        >
          재기동 직후 미확인
        </span>
      ) : null}
      {chips.map((chip) => (
        <span
          key={chip.key}
          className={
            chip.tone === "circuit"
              ? "inline-flex items-center gap-1 rounded-full border border-rose-300 bg-rose-50 px-2.5 py-1 text-[11px] font-bold text-rose-700"
              : "inline-flex items-center gap-1 rounded-full border border-amber-300 bg-amber-50 px-2.5 py-1 text-[11px] font-bold text-amber-700"
          }
        >
          <span
            className={
              chip.tone === "circuit"
                ? "h-1.5 w-1.5 animate-pulse rounded-full bg-rose-500"
                : "h-1.5 w-1.5 animate-pulse rounded-full bg-amber-500"
            }
          />
          {chip.label}
        </span>
      ))}
    </div>
  );
}

export default MarketStatusBanner;
