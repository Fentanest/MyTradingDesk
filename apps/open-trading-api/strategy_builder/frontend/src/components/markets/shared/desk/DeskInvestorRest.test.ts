import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskInvestorRest, INVESTOR_REST_CARDS, buildInvestorRestQuery, investorRestMarketFor, programInvestorCurves, resolveDeskInvestorRestMarket, InvestorRestResult, formatInvestorRestCell } from "./DeskInvestorRest";
import { DeskFlowPanel } from "./DeskFlowPanel";
import { krDeskLiveAdapter } from "./live/kr";
import { KR_PRESENTATION } from "./presentation";

test("P3H1: REST cards keep selected exchange; KRX-only surfaces are hidden on NXT/통합", () => {
  const krx = renderToStaticMarkup(createElement(DeskInvestorRest, { code: "005930", session: "J", theme: "light" }));
  assert.equal(INVESTOR_REST_CARDS.length, 10);
  for (const [, title] of INVESTOR_REST_CARDS) assert.ok(krx.includes(title), title);
  const html = renderToStaticMarkup(createElement(DeskInvestorRest, { code: "005930", session: "UN", theme: "light" }));
  for (const [surface, title] of INVESTOR_REST_CARDS) {
    const krxOnly = surface === "foreign-estimate" || surface === "member-ticks" || surface === "short-top";
    assert.equal(html.includes(title), !krxOnly, title);
  }
  assert.match(html, /통합/);
  assert.match(html, /회원사 목록 불러오는 중/);
  assert.doesNotMatch(html, /0454|0466|공식 축|원문/);
  assert.match(html, /종료일/);
  const unavailable = renderToStaticMarkup(createElement(DeskFlowPanel, {
    data: { marketInvestorUnavailableReason: "시장 미확인" },
    theme: "light", presentation: KR_PRESENTATION, resizable: false,
  }));
  assert.match(unavailable, /오늘 시장 전체 투자자별 누적/);
  assert.match(unavailable, /시장 투자자 · 자료를 불러오지 못했습니다/);
  assert.doesNotMatch(unavailable, /시장 미확인|시장 투자자 조회 실패/);
});
test("P3H1 F1: 0466 official -47 stays unscaled with missing-value gaps", () => {
  // Official workbook 0466 response example, row 62: 기타(7100), all_ntby_qty=-47.
  const curve = programInvestorCurves({ available: true, columns: [], rows: [], series: [
    { time: "10:01", rows: [{ invr_cls_code: "7100", invr_cls_name: "기 타", all_ntby_qty: "-47" }] },
    { time: "10:02", rows: [{ invr_cls_code: "7100", invr_cls_name: "기 타", all_ntby_qty: "" }] },
  ] });
  assert.deepEqual(curve.times, ["10:01", "10:02"]);
  assert.deepEqual(curve.series, [{ label: "기타", unit: "", values: [-47, null] }]);
});


test("P8 D1: 표 수치·시각과 머리 서식, 내부 코드는 숨기고 미확인 단위는 한 번만 표시", () => {
  assert.equal(formatInvestorRestCell("bsop_hour", "113303"), "11:33:03");
  assert.equal(formatInvestorRestCell("stck_prpr", "1459000"), "1,459,000원");
  assert.equal(formatInvestorRestCell("whol_smtn_ntby_tr_pbmn", "-1004185329000"), "-1,004,185,329,000");
  assert.equal(formatInvestorRestCell("all_ntby_amt", "-8115"), "-8,115");
  assert.equal(formatInvestorRestCell("all_ntby_qty", ""), "―");
  const html = renderToStaticMarkup(createElement(InvestorRestResult, { surface: "program-investors", title: "당일 프로그램 매매동향", theme: "light", data: {
    available: true, observed_at: "2026-10-13T02:32:12Z",
    columns: [{ key: "invr_cls_code", label: "투자자코드" }, { key: "invr_cls_name", label: "투자자 구분" }, { key: "all_ntby_amt", label: "전체순매수대금" }],
    rows: [{ invr_cls_code: "7100", invr_cls_name: "기 타", all_ntby_amt: "-8115" }], note: "원문 값 · 단위 미확인", raw_output: { token: "should-not-render" },
  } }));
  assert.match(html, /조회 11:32 KST/);
  assert.match(html, /<thead>/);
  assert.match(html, /-8,115/);
  assert.doesNotMatch(html, /단위 확인 중/);
  assert.match(html, /수량·금액은 제공 원문 단위/);
  assert.match(html, /조회 /);
  assert.doesNotMatch(html, /7100|투자자코드|원문 값|should-not-render/);
});

test("AU-W-TEXT F1: 내부 시장 상태는 숨기고 자료 부재를 사용자 말로 안내한다", () => {
  const html = renderToStaticMarkup(createElement(DeskFlowPanel, {
    data: { marketInvestorUnavailableReason: "시장 미확인" },
    theme: "light", presentation: KR_PRESENTATION, resizable: false,
  }));
  assert.doesNotMatch(html, /시장 미확인|>미확인</);
  assert.match(html, /자료를 불러오지 못했습니다/);
});

test("W#42: 0403 summary만 있거나 빈 성공 응답이면 자료 없음으로, 요청 오류이면 조회 실패로 표시한다", async (t) => {
  let trend: () => Response = () => Response.json({ status: "success", data: { available: true, rows: [], summary: { individual: 12500 } } });
  t.mock.method(globalThis, "fetch", async (input: RequestInfo | URL) => {
    const url = new URL(String(input));
    if (url.pathname.endsWith("/investor-flow/005930")) return Response.json({ status: "success", data: { flows: [] } });
    if (url.pathname.endsWith("/realtime/prices")) return Response.json({ quotes: [{ market: "KOSPI" }] });
    assert.equal(url.pathname, "/api/markets/investor-time-trend");
    assert.equal(url.searchParams.get("market"), "kospi");
    return trend();
  });
  async function fetchAndRender() {
    const patch = await krDeskLiveAdapter.fetchFlow!({ code: "005930", session: "J", timeframe: "D" });
    const data = patch.overlay.flow!;
    const html = renderToStaticMarkup(createElement(DeskFlowPanel, {
      data, theme: "light", presentation: KR_PRESENTATION, resizable: false,
    }));
    return { data, html };
  }

  const summaryOnly = await fetchAndRender();
  assert.ok(!summaryOnly.data.marketInvestorUnavailableReason);
  assert.equal(summaryOnly.data.marketInvestorToday?.rows[0].netAmtEok, 125);
  assert.match(summaryOnly.html, /\+125억/);
  assert.match(summaryOnly.html, /시장 투자자 시간대별 자료 없음/);
  assert.doesNotMatch(summaryOnly.html, /시장 투자자 조회 실패/);

  trend = () => Response.json({ status: "success", data: { available: true, rows: [], summary: { individual: null } } });
  const empty = await fetchAndRender();
  assert.equal(empty.data.marketInvestorToday, undefined);
  assert.match(empty.html, /시장 투자자 자료 없음/);
  assert.doesNotMatch(empty.html, /시장 투자자 조회 실패/);

  for (const failure of [
    () => Response.json({ status: "error", message: "provider error" }),
    () => Response.json({ status: "success" }),
    () => Response.json({ status: "success", data: { available: false } }),
    () => { throw new TypeError("Failed to fetch"); },
  ]) {
    trend = failure;
    const failed = await fetchAndRender();
    assert.match(failed.data.marketInvestorUnavailableReason ?? "", /^투자자 수급 조회 실패:/);
    assert.match(failed.html, /시장 투자자 조회 실패/);
    assert.doesNotMatch(failed.html, /시장 투자자(?: 시간대별)? 자료 없음|\+125억/);
  }
});


test("P2-3 investor REST maps exchange codes and Kosdaq symbol resolves to market=kosdaq", async (t) => {
  assert.equal(investorRestMarketFor("kosdaq"), "kosdaq");
  assert.equal(investorRestMarketFor("KQ"), "kosdaq");
  assert.equal(investorRestMarketFor("kospi"), "kospi");
  assert.equal(investorRestMarketFor("KS"), "kospi");
  assert.equal(investorRestMarketFor(""), null);
  const query = buildInvestorRestQuery({ code: "000250", exchange: "J", market: "kosdaq", member: "", from: "", to: "20261219" });
  assert.match(query, /market=kosdaq/);
  assert.match(query, /code=000250/);
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = new URL(String(input));
    if (url.pathname === "/api/symbols/000250") {
      return Response.json({ status: "success", data: { code: "000250", name: "삼천당제약", exchange: "kosdaq" } });
    }
    throw new Error(`unexpected ${url}`);
  }) as typeof fetch;
  assert.equal(await resolveDeskInvestorRestMarket("000250"), "kosdaq");
  const html = renderToStaticMarkup(createElement(DeskInvestorRest, {
    code: "000250", session: "J", theme: "light", defaultMarket: "kosdaq",
  }));
  assert.match(html, /<option value="kosdaq" selected="">코스닥<\/option>/);
  const source = readFileSync(new URL("./DeskInvestorRest.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(source, /useState\("kospi"\)/);
  assert.match(source, /resolveDeskInvestorRestMarket/);
});
