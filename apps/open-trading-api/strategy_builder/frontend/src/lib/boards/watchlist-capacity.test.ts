import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import MarketsWatchlistPage from "@/app/markets/watchlist/page";
import { WatchlistCapacityNotice, WatchlistListPanel } from "@/app/markets/watchlist/WatchlistListPanel";
import {
  domesticRow,
  hiddenOverseasRow,
  loadWatchlists,
  overseasRow,
  watchlistOverflowKey,
} from "@/app/markets/watchlist/watchlist-preview-model";
import { getRealtimeKeys } from "@/lib/api/realtime-keys";

const hidden = { symbol: "AAPL", name: "거래소 미확인 항목", exchange: "UNKNOWN" };

function mockGateway(t: TestContext, capacity: () => Response) {
  t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL) => {
    switch (new URL(String(input)).pathname) {
      case "/api/markets/watchlists/domestic":
        return Response.json({ status: "success", data: { configured: true, entries: [
          { code: "A005930", name: "삼성전자", exchange: "kospi", symbol_verified: true },
          { code: "A000660", name: "확인 필요 항목", symbol_verified: false },
        ] } });
      case "/api/markets/watchlists/overseas":
        return Response.json({ status: "success", data: { configured: true, entries: [
          { symbol: "AAPL", name: "Apple", exchange: "NAS" }, hidden,
        ] } });
      case "/api/markets/realtime/keys":
        return capacity();
      default:
        assert.fail(`unexpected request: ${String(input)}`);
    }
  });
}

test("W#23: 저장 키와 숨김 값은 보존하고 일치하는 관심종목에 용량 초과를 표시한다", async (t) => {
  mockGateway(t, () => Response.json({ overflow: ["kr:005930", "us:AAPL", "kr:000660"] }));
  const [bundle, capacity] = await Promise.all([loadWatchlists(), getRealtimeKeys()]);
  const overflow = new Set(capacity.overflow);
  const kr = bundle.domestic.map(domesticRow);
  const us = [...bundle.overseas.map(overseasRow), ...bundle.overseasHidden.map(hiddenOverseasRow)];
  assert.deepEqual(kr.map(row => row.key), ["A005930", "A000660"]);
  assert.deepEqual(us.map(row => row.key), ["NAS|AAPL", "hidden:0"]);
  assert.deepEqual(bundle.overseasHidden, [hidden]);

  for (const [tab, rows, symbol] of [["domestic", kr, "kr:005930"], ["overseas", us, "us:AAPL"]] as const) {
    assert.deepEqual(rows.map(row => watchlistOverflowKey(row, tab, overflow)), [symbol, null]);
    const notice = renderToStaticMarkup(createElement(WatchlistCapacityNotice, { tab, rows, overflow, capacityUnavailable: false }));
    assert.match(notice, /실시간 용량 초과.*현재 목록 1종목 · 시스템 전체 3종목 미구독/);
    assert.match(notice, /href="\/system"/);

    const list = renderToStaticMarkup(createElement(WatchlistListPanel, {
      tab, rows, overflow, totalCount: rows.length, filter: "", onFilterChange() {}, live: true, disabled: false, onRemove() {},
    }));
    assert.equal((list.match(/실시간 미구독 \(용량 초과\)/g) ?? []).length, 1);
  }

  const page = renderToStaticMarkup(createElement(MarketsWatchlistPage));
  assert.doesNotMatch(page, /최대 199개/);
  assert.match(page, /실시간 구독 용량을 넘는 관심종목은 시세를 실시간으로 받지 못하며 목록과 시스템 현황에 표시됩니다/);
});

test("W#23: 용량 API 오류는 목록 응답과 분리되어 미확인 안내와 편집 가능한 행을 표시한다", async (t) => {
  mockGateway(t, () => Response.json({ message: "capacity unavailable" }, { status: 503 }));
  const [listResult, capacity] = await Promise.allSettled([loadWatchlists(), getRealtimeKeys()]);
  assert.equal(capacity.status, "rejected");
  assert.equal(listResult.status, "fulfilled");
  const rows = listResult.value.domestic.map(domesticRow);
  const html = renderToStaticMarkup(createElement(WatchlistCapacityNotice, {
    tab: "domestic", rows, overflow: null, capacityUnavailable: true,
  }));
  assert.match(html, /실시간 구독 용량을 확인하지 못했습니다/);
  assert.doesNotMatch(html, /실시간 용량 초과|미구독/);

  const list = renderToStaticMarkup(createElement(WatchlistListPanel, {
    tab: "domestic", rows, overflow: null, totalCount: rows.length, filter: "", onFilterChange() {},
    live: true, disabled: false, onRemove() {},
  }));
  assert.match(list, /aria-label="삼성전자 구독 제거"/);
  assert.doesNotMatch(list, /\bdisabled\b|실시간 미구독/);
});
