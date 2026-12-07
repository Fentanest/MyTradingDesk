import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskFinancials, DeskFinancialSeries, DeskStatementKind, DeskStatementTable } from "./types";
import { DeskFinancialsPanel } from "./DeskFinancialsPanel";
import { DeskStockInfoPanel } from "./DeskFeaturePanels";
import { fetchContextFinancials } from "./live/financials";
import { fetchContextStockInfo } from "./live/stock-info";

const EMPTY_AXIS = { periods: [], groups: [] };

function historyGroup(id: string, granularity: string, badge: string | undefined, periods = ["2024", "2025"]) {
  return {
    id,
    title: id,
    granularity,
    periods,
    series: [{ label: "매출액", values: periods.map((_, i) => 100 + i * 10) }],
    rows: [{ label: "매출액", values: periods.map((_, i) => 100 + i * 10) }],
    ...(badge === undefined ? {} : { source_diagnostics: { source_badge: badge } }),
  };
}

function financialsResponse(groups: unknown[], mirrored = false) {
  return mirrored
    ? { status: "ok", statement_history_groups: groups }
    : { status: "ok", meta: { statement_history_groups: groups } };
}

async function withFetch(
  body: (url: string) => unknown,
  run: () => Promise<void>,
) {
  const prior = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL) =>
    Response.json(body(String(input)))) as typeof fetch;
  try {
    await run();
  } finally {
    globalThis.fetch = prior;
  }
}

const financialsUrl = (url: string) => url.includes("/financials?");

test("매퍼: 국장·미장 공용 — 기간별 배지 독립 유지와 5개년·요약 재무 매핑", async () => {
  await withFetch(
    (url) =>
      financialsUrl(url)
        ? financialsResponse([
            historyGroup("income_annual", "annual", "정정 공시 반영"),
            historyGroup("income_quarterly", "quarterly", "비공식 출처(Yahoo)", ["2025Q3"]),
          ])
        : { status: "ok", markdown: "", meta: {} },
    async () => {
      for (const market of ["kr", "us"] as const) {
        const ticker = `FIN-${market}`;
        const patch = (await fetchContextFinancials(market, ticker)).overlay;
        assert.deepEqual(patch.financials!.byPeriod!["연"].sourceBadges, ["정정 공시 반영"]);
        assert.deepEqual(patch.financials!.byPeriod!["분기"].sourceBadges, ["비공식 출처(Yahoo)"]);
        assert.deepEqual(patch.financials5y!.sourceBadges, ["정정 공시 반영"]);

        const info = (await fetchContextStockInfo(market, ticker)).overlay.stockInfo!;
        assert.deepEqual(info.financialSourceBadges, ["정정 공시 반영"]);
      }
    },
  );
});

test("매퍼: 최상위 미러 폴백과 빈/공백 배지 무시, 공시 비율 없을 때 성장 그룹 사용", async () => {
  await withFetch(
    (url) =>
      financialsUrl(url)
        ? financialsResponse([historyGroup("income_annual", "annual", "   ")], true)
        : { status: "ok", markdown: "", meta: {} },
    async () => {
      const patch = (await fetchContextFinancials("kr", "MIRROR-FIN")).overlay;
      assert.equal(patch.financials!.byPeriod!["연"].sourceBadges, undefined);
      assert.equal(patch.financials5y!.sourceBadges, undefined);
    },
  );

  await withFetch(
    (url) =>
      financialsUrl(url)
        ? financialsResponse([historyGroup("income_annual", "annual", undefined), historyGroup("growth_annual", "annual", "정정 공시 반영")])
        : { status: "ok", markdown: "", meta: {} },
    async () => {
      const info = (await fetchContextStockInfo("kr", "GROWTH-FIN")).overlay.stockInfo!;
      assert.deepEqual(info.financialSourceBadges, ["정정 공시 반영"]);
    },
  );
});

function statementTable(): DeskStatementTable {
  return { periods: ["2025"], rows: [{ label: "매출액", values: ["120"] }] };
}

const statementKinds: DeskStatementKind[] = ["손익계산서", "포괄손익계산서", "재무상태표", "자본변동표", "현금흐름표"];

function financialsFixture(overrides: {
  annualBadges?: string[];
  quarterlyBadges?: string[];
  annualAvailable?: boolean;
  quarterlyAvailable?: boolean;
} = {}): DeskFinancials {
  const statements = Object.fromEntries(statementKinds.map((kind) => [kind, statementTable()])) as Record<DeskStatementKind, DeskStatementTable>;
  const annualAxis = overrides.annualAvailable === false ? EMPTY_AXIS : { periods: ["2025"], groups: [] };
  const quarterlyAxis = overrides.quarterlyAvailable ? { periods: ["2025Q3"], groups: [] } : EMPTY_AXIS;
  return {
    ratioSeries: { 월: EMPTY_AXIS, 분기: quarterlyAxis, 반기: EMPTY_AXIS, 년: annualAxis },
    absoluteSeries: { 월: EMPTY_AXIS, 분기: EMPTY_AXIS, 반기: EMPTY_AXIS, 년: EMPTY_AXIS },
    granularities: ["연"],
    unitLabel: "백만원",
    byPeriod: {
      연: { statements, ...(overrides.annualBadges ? { sourceBadges: overrides.annualBadges } : {}) },
      반기: { statements },
      분기: { statements, ...(overrides.quarterlyBadges ? { sourceBadges: overrides.quarterlyBadges } : {}) },
    },
    fiveYear: { years: ["2025"], series: [] },
  };
}

const financeSeries = (sourceBadges?: string[]): DeskFinancialSeries => ({
  years: ["2024", "2025"],
  series: [{ label: "매출액", values: [100, 120], unit: "백만원" }],
  ...(sourceBadges ? { sourceBadges } : {}),
});

const render = (node: Parameters<typeof renderToStaticMarkup>[0]) => renderToStaticMarkup(node);

test("렌더: 재무제표 패널은 연간/분기 배지를 기간 축에 따라 독립 표시하고 없으면 DOM 을 만들지 않는다", () => {
  const annual = render(createElement(DeskFinancialsPanel, {
    data: financialsFixture({ annualBadges: ["정정 공시 반영"], quarterlyBadges: ["비공식 출처(Yahoo)"] }),
    theme: "light",
    resizable: false,
  }));
  assert.match(annual, /data-financial-source-badge="notice"/);
  assert.doesNotMatch(annual, /data-financial-source-badge="unofficial"/);

  const quarterly = render(createElement(DeskFinancialsPanel, {
    data: financialsFixture({ annualAvailable: false, quarterlyAvailable: true, quarterlyBadges: ["비공식 출처(Yahoo)"] }),
    theme: "dark",
    resizable: false,
  }));
  assert.match(quarterly, /data-financial-source-badge="unofficial"/);
  assert.match(quarterly, /ds-dot--warn/);
  assert.doesNotMatch(quarterly, /data-financial-source-badge="notice"/);

  const none = render(createElement(DeskFinancialsPanel, {
    data: financialsFixture(),
    theme: "light",
    resizable: false,
  }));
  assert.doesNotMatch(none, /data-financial-source-badge/);
});

test("렌더: 종목정보 패널의 재무 요약(ownFin·derivedFin)과 최근 5개년 배지, 방향색 미사용", () => {
  const own = render(createElement(DeskStockInfoPanel, {
    data: { financials: [{ label: "매출액 (2025)", value: "120" }], financialSourceBadges: ["비공식 출처(Yahoo)"] },
    financials: financeSeries(["정정 공시 반영"]),
    theme: "light",
  }));
  assert.match(own, /data-financial-source-badge="unofficial"/);
  assert.match(own, /data-financial-source-badge="notice"/);
  assert.doesNotMatch(own, /ds-badge--up|ds-badge--down/);

  const derived = render(createElement(DeskStockInfoPanel, {
    financials: financeSeries(["비공식 출처(Yahoo)"]),
    theme: "dark",
  }));
  assert.equal((derived.match(/data-financial-source-badge="unofficial"/g) ?? []).length, 2);

  const none = render(createElement(DeskStockInfoPanel, {
    data: { financials: [{ label: "매출액 (2025)", value: "120" }] },
    financials: financeSeries(),
    theme: "light",
  }));
  assert.doesNotMatch(none, /data-financial-source-badge/);
});
