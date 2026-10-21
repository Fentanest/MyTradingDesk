/**
 * 계좌 보유종목의 실시간 평가층.
 *
 * 수량·평균단가·주문가능수량은 30초 계좌 REST 스냅샷만 권위로 삼고, 기존 quote
 * SSE가 실은 현재가만 평가금액/평가손익/수익률에 덧씌운다. 국장은 J/NX/UN
 * 거래소 축, 미장은 ET daytime/pre/regular/after 시각 창이 선택 탭과 정확히
 * 일치할 때만 적용한다. 축 미상·다른 세션 값을 현재 탭 가격으로 위장하는 안은
 * 기각한다. 계좌 총 평가는 보유평가액 delta만 반영해 현금·기타 자산을 보존한다.
 */

import type {
  DeskAccount,
  DeskHolding,
  DeskInstrument,
  DeskMyPosition,
  MarketId,
} from "../types";
import type { DeskLiveAxis, DeskLiveQuoteSnapshot, DeskLiveSession } from "./types";
import { marketRulesFor } from "./market-rules";

export type LiveDeskPortfolio = {
  account: DeskAccount | undefined;
  holdings: DeskHolding[] | undefined;
  myPosition: DeskMyPosition | null | undefined;
};

/** 기존 한 연결의 구독 집합에 워치리스트·보유·선택 종목을 exact 합집합한다. */
export function deskPortfolioQuoteCodes(
  watchlist: readonly Pick<DeskInstrument, "code">[],
  holdings: readonly Pick<DeskHolding, "code">[],
  selectedCode: string,
): string[] {
  const codes = new Set<string>();
  for (const item of watchlist) if (item.code) codes.add(item.code);
  for (const holding of holdings) if (holding.code) codes.add(holding.code);
  if (selectedCode) codes.add(selectedCode);
  return Array.from(codes).sort();
}

function usableQuote(
  quote: DeskLiveQuoteSnapshot | undefined,
  axis: DeskLiveAxis | null,
  streamAlive: boolean,
): quote is DeskLiveQuoteSnapshot {
  return Boolean(
    streamAlive &&
      axis &&
      quote &&
      quote.kind === "live_tick" &&
      quote.source === "ls_sse" &&
      quote.ts > 0 &&
      quote.axis === axis &&
      Number.isFinite(quote.price) &&
      quote.price > 0,
  );
}

export function revalueDeskPortfolio({
  market,
  session,
  account,
  holdings,
  myPosition,
  selectedCode,
  quotes,
  streamAlive,
}: {
  market: MarketId;
  session: DeskLiveSession;
  account: DeskAccount | undefined;
  holdings: DeskHolding[] | undefined;
  myPosition: DeskMyPosition | null | undefined;
  selectedCode: string;
  quotes: Record<string, DeskLiveQuoteSnapshot>;
  streamAlive: boolean;
}): LiveDeskPortfolio {
  if (!account || !holdings) return { account, holdings, myPosition };
  const selectedSnapshot = holdings.find((holding) => holding.code === selectedCode && holding.qty > 0);
  // A selected position belongs to this exact holdings snapshot, including empty.
  myPosition = selectedSnapshot && myPosition
    ? { ...myPosition, qty: selectedSnapshot.qty, avgPrice: selectedSnapshot.avgPrice,
        lastPrice: selectedSnapshot.lastPrice, pnl: selectedSnapshot.pnl, pnlRate: selectedSnapshot.pnlRate }
    : null;
  if (holdings.length === 0) return { account, holdings, myPosition };

  const axis = marketRulesFor(market).expectedAxis(session);
  let liveCount = 0;
  const revalued = holdings.map((holding) => {
    const quote = quotes[holding.code];
    if (!usableQuote(quote, axis, streamAlive)) return holding;
    liveCount += 1;
    const evalAmount = holding.qty * quote.price;
    const pnl = holding.avgPrice === null ? null : holding.qty * (quote.price - holding.avgPrice);
    const pnlRate = holding.avgPrice === null ? null : holding.avgPrice > 0 ? ((quote.price / holding.avgPrice) - 1) * 100 : 0;
    return {
      ...holding,
      lastPrice: quote.price,
      evalAmount,
      pnl,
      pnlRate,
    };
  });

  if (liveCount === 0) return { account, holdings, myPosition };

  const sumKnown = (rows: DeskHolding[], field: "evalAmount" | "pnl") => rows.reduce<number | null>(
    (sum, row) => sum === null || row[field] === null ? null : sum + row[field], 0,
  );
  const snapshotEval = sumKnown(holdings, "evalAmount");
  const snapshotPnl = sumKnown(holdings, "pnl");
  const liveEval = sumKnown(revalued, "evalAmount");
  const livePnl = sumKnown(revalued, "pnl");
  const evalDelta = liveEval === null || snapshotEval === null ? null : liveEval - snapshotEval;
  const weighted = revalued.map((holding) => ({
    ...holding,
    weight: liveEval === null || holding.evalAmount === null ? null : liveEval > 0 ? (holding.evalAmount / liveEval) * 100 : 0,
  }));
  const selected = weighted.find((holding) => holding.code === selectedCode);
  const nextUnrealized = account.unrealized === null || livePnl === null || snapshotPnl === null ? null : account.unrealized + (livePnl - snapshotPnl);

  return {
    account: {
      ...account,
      evalAmount: account.evalAmount === null || evalDelta === null ? null : account.evalAmount + evalDelta,
      totalEval: account.totalEval == null || evalDelta === null ? null : account.totalEval + evalDelta,
      unrealized: nextUnrealized,
      unrealizedRate: nextUnrealized === null || account.buyAmount === null || account.unrealizedRate === null
        ? null : account.buyAmount > 0 ? (nextUnrealized / account.buyAmount) * 100 : 0,
      valuationLive: true,
    },
    holdings: weighted,
    myPosition:
      selected && myPosition
        ? {
            ...myPosition,
            // 수량·orderableQty는 계좌 스냅샷 값을 보존한다.
            qty: myPosition.qty,
            avgPrice: myPosition.avgPrice,
            lastPrice: selected.lastPrice,
            pnl: selected.pnl,
            pnlRate: selected.pnlRate,
          }
        : myPosition,
  };
}
