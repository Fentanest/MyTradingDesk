import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { krDeskLiveAdapter } from "./kr";
import { fetchContextCommunity } from "./community";
import { fetchContextHeadlines } from "./headlines";
import { fetchContextStockInfo } from "./stock-info";

function mockFetch(route: (url: string) => unknown) {
  const old = globalThis.fetch;
  globalThis.fetch = (async (url) => new Response(JSON.stringify(route(String(url))), { status: 200, headers: { "Content-Type": "application/json" } })) as typeof fetch;
  return () => { globalThis.fetch = old; };
}

test("P8 표시 매핑: 원/주/배 단위와 KIS 식별자 이름은 실제 어댑터 출력에 반영", async () => {
  const restore = mockFetch((url) => {
    if (url.includes("/quote/price/")) return { status: "success", data: { price: 1460000, high: 1578000, low: 1455000, volume: 3926087, w52_high: 3002000, w52_low: 402000, per: 24.8, pbr: 8.51, eps: 58955, foreign_ownership: 49.41 } };
    if (url.includes("/order/account")) return { status: "success", data: { provider: "kis", deposit: { deposit: 0, purchase_amount: 0, eval_amount: 0, total_eval: 0, profit_loss: 0 }, holdings: [] } };
    if (url.includes("/account/info")) return { status: "success", data: { provider: "kis", provider_display: "미지정", account_no: "***" } };
    throw new Error(`Unexpected mock request: ${new URL(url, "http://fixture").pathname}`);
  });
  try {
    const ctx = { code: "000660", session: "UN", timeframe: "D" } as const;
    const hero = (await krDeskLiveAdapter.fetchHero!(ctx)).overlay.hero;
    const rows = new Map(hero?.rows.map((r) => [r.label, r.value]));
    assert.equal(rows.get("거래량"), "3,926,087주");
    assert.equal(rows.get("52주 최고"), "3,002,000원");
    assert.equal(rows.get("EPS"), "58,955원");
    assert.equal(rows.get("PER"), "24.80배");
    assert.equal(rows.get("PBR"), "8.51배");
    assert.equal(rows.get("외국인 지분율"), "49.41%");
    const account = (await krDeskLiveAdapter.fetchAccount!(ctx)).overlay;
    assert.equal(account.account?.broker, "한국투자증권");
    assert.deepEqual(account.holdings, []);
    assert.equal(account.myPosition, null);
  } finally { restore(); }
});

test("P8 종목 정보: 빈 뉴스는 빈 목록이며 응답에 있는 반도체 업종은 이름으로 표시", async () => {
  const restore = mockFetch((url) => {
    if (url.includes("headlines")) return { status: "empty", markdown: "", meta: { headline_entries: [] } };
    if (url.includes("company-overview")) return { status: "ok", markdown: "Stock Name: 합성종목\nIndustry Code: 2612", meta: {} };
    if (/official|reports|financials/.test(url)) return { status: "ok", markdown: "", meta: {} };
    throw new Error(`Unexpected mock request: ${new URL(url, "http://fixture").pathname}`);
  });
  try {
    assert.deepEqual((await fetchContextHeadlines("kr", "TEST-P8-NEWS")).overlay.news, []);
    const info = (await fetchContextStockInfo("kr", "TEST-P8-INFO")).overlay.stockInfo;
    assert.deepEqual(info?.facts?.find((f) => f.label === "업종"), { label: "업종", value: "반도체(2612)" });
  } finally { restore(); }
});


test("Q6 empty entries retain the source's unavailable state", async () => {
  const restore = mockFetch(() => ({ status: "ok", markdown: "## Toss Securities community\nStatus: unavailable",
    sources: [{ source: "Toss 커뮤니티", status: "ok" }], meta: { community_entries: [] },
  }));
  try {
    const patch = await fetchContextCommunity("kr", "086520");
    const toss = patch.overlay.community?.sources?.find(row => row.source === "toss");
    assert.equal(toss?.status, "unavailable");
    assert.equal(toss?.posts.length, 0);
    assert.equal(patch.overlay.community?.sources?.length, 3);
  } finally { restore(); }
});

test("WTS-QA4: cached count rows are not ratings, and official source URLs open the filing", async () => {
  const restore = mockFetch((url) => {
    if (url.includes("/reports?")) return { status: "ok", meta: { report_entries: [{
      title: "추천 추이", action_entries: [
        { broker: "period=2026-11-01", action: "", from_grade: "", to_grade: "" },
        { broker: "Example Research", action: "up", from_grade: "Hold", to_grade: "Buy", published_at: "2026-11-04" },
      ],
    }] } };
    if (url.includes("/official?")) return { status: "ok", meta: { filing_entries: [{
      title: "Official filing", form: "10-K", link: "", source: "https://www.sec.gov/Archives/example.htm",
    }] } };
    return { status: "empty", markdown: "", meta: {} };
  });
  try {
    const info = (await fetchContextStockInfo("us", "TEST-QA4-INFO")).overlay.stockInfo!;
    assert.equal(info.reports.length, 1);
    assert.equal(info.reports[0].broker, "Example Research");
    assert.equal(info.reports[0].title, "상향 · Hold → Buy");
    assert.equal(info.filings[0].source, "SEC");
    assert.equal(info.filings[0].href, "https://www.sec.gov/Archives/example.htm");
  } finally { restore(); }
});
