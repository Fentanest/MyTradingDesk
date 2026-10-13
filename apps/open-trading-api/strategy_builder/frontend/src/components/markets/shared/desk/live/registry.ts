import type { MarketId } from "../types";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
import type { DeskLiveAdapter } from "./types";

export function deskLiveAdapterFor(market: MarketId): DeskLiveAdapter {
  return market === "kr" ? krDeskLiveAdapter : usDeskLiveAdapter;
}
