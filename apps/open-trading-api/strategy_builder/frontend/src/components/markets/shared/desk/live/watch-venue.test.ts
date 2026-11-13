import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { normalizeOverseasWatchlistEntries } from "@/lib/watchlist-normalize";
import { overseasRow } from "@/app/markets/watchlist/watchlist-preview-model";
import { usDeskLiveAdapter } from "./us";
import { fetchContextCommunity } from "./community";

test("venue is part of watchlist settings identity without changing saved fields", () => {
  const entries = normalizeOverseasWatchlistEntries([
    { symbol: "AAPL", name: "Apple", exchange: "NAS" },
    { symbol: "AAPL", name: "Apple NYS", exchange: "NYS" },
    { symbol: "AAPL", name: "duplicate", exchange: "NAS" },
  ]);
  assert.deepEqual(entries.map(overseasRow).map(row => row.key), ["NAS|AAPL", "NYS|AAPL"]);
  assert.deepEqual(entries.map(entry => [entry.symbol, entry.exchange]), [["AAPL", "NAS"], ["AAPL", "NYS"]]);
});

test("desk retains explicit venues and resolves a legacy entry without a venue", async () => {
  const original = globalThis.fetch;
  const entries = [{ symbol: "AAPL", name: "Apple", exchange: "NAS" },
    { symbol: "AAPL", name: "Apple NYS", exchange: "NYS" }, { symbol: "IBM", name: "Legacy IBM" }];
  globalThis.fetch = async input => {
    const url = String(input);
    if (url.includes("watchlists/overseas")) return Response.json({ status: "success", data: { entries } });
    if (url.includes("symbols/overseas/search")) return Response.json({ items: [{ symbol: "IBM", exchange: "NYS" }, { symbol: "AAPL", exchange: "NAS" }] });
    throw new Error(`Unexpected request: ${url}`);
  };
  try {
    const legacy = await usDeskLiveAdapter.fetchQuote({ code: "IBM", session: "", timeframe: "D" });
    assert.deepEqual(legacy.overlay.watchlist?.map(row => [row.code, row.exchange]), [["IBM", "NYS"], ["AAPL", "NAS"], ["AAPL", "NYS"]]);
    const selected = await usDeskLiveAdapter.fetchQuote({ code: "AAPL", exchange: "NYS", session: "", timeframe: "D" });
    assert.deepEqual(selected.overlay.watchlist?.filter(row => row.code === "AAPL").map(row => row.exchange), ["NAS", "NYS"]);
    assert.equal(selected.overlay.watchlist?.find(row => row.code === "AAPL" && row.exchange === "NYS")?.orderExchange, "");
  } finally { globalThis.fetch = original; }
});

test("community hides absent chip values and keeps a real topic and holding label", async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async () => Response.json({ market: "kr", ticker: "005930", status: "ok", markdown:
    `## Toss Securities community\n### Empty chips\n- Topic: None\n- Holding status: None\n- Link: https://community.example.invalid/community/empty\n### Real chips\n- Topic: 코웨이\n- Holding status: holding\n- Link: https://community.example.invalid/community/real` });
  try {
    const patch = await fetchContextCommunity("kr", "005930");
    const posts = patch.overlay.community?.sources.find(source => source.source === "toss")?.posts;
    assert.ok(posts);
    assert.deepEqual(posts.map(post => [post.topic, post.holdingStatus]), [[undefined, undefined], ["코웨이", "보유중"]]);
  } finally { globalThis.fetch = original; }
});
