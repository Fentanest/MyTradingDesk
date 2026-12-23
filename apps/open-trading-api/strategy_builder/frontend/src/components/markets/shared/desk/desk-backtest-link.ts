import type { ThemeName } from "@/generated/frontend-shared/design/tokens";
import {
  resolvePeerServiceUrl,
  type PeerLocationLike,
} from "@/generated/frontend-shared/utils/service-links";
import type { MarketId } from "./types";

export interface BuildBacktestDeskUrlOptions {
  symbol?: string;
  market: MarketId;
  theme: ThemeName;
  envOverride?: string;
  currentLocation?: PeerLocationLike | null;
}

/** 데스크 상단 `백테스트 ↗` 링크 — 현재 종목·시장·테마를 BT 로 전달한다. */
export function buildBacktestDeskUrl({
  symbol,
  market,
  theme,
  envOverride,
  currentLocation,
}: BuildBacktestDeskUrlOptions): string {
  return resolvePeerServiceUrl({
    target: "backtest",
    path: "/backtest/backtest",
    query: {
      symbol: symbol || undefined,
      market,
      theme,
    },
    envOverride,
    currentLocation: currentLocation ?? null,
  });
}
