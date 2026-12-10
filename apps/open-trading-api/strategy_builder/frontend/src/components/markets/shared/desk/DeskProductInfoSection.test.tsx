import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { ContextPanelResponse } from "@/lib/api/context";
import type { DeskProductInfo } from "@/lib/api/product-info";
import { DeskStockInfoPanel } from "./DeskFeaturePanels";
import {
  DeskProductInfoRefreshController,
  DeskProductInfoSectionView,
  formatFetchedAt,
  isNonStockProductInfo,
} from "./DeskProductInfoSection";
import { mergeUsEtfOverviewFacts } from "./live/stock-info";

const FETCHED_AT = "2026-12-10T03:04:05Z";

function productInfo(overrides: Partial<DeskProductInfo> = {}): DeskProductInfo {
  return {
    market: "kr",
    symbol: "069500",
    productType: "etf",
    productLabel: "ETF",
    supportStatus: "supported",
    snapshotNature: "rest_snapshot",
    fetchedAt: FETCHED_AT,
    sourceLabel: "한국투자증권 조회",
    facts: [
      { key: "nav", label: "NAV", value: "35202.31", status: "available" },
      { key: "disparity", label: "괴리율", value: "0.00%", status: "available" },
      { key: "tax_type", label: "과세유형", value: "비과세", status: "available" },
      { key: "maturity_date", label: "만기일", value: "2026-12-31", status: "available" },
    ],
    components: {
      status: "available",
      items: [
        { code: "005930", name: "삼성전자", weightPct: "22.50", price: "72000", evalAmount: "1200000" },
      ],
    },
    unsupportedFields: [],
    ...overrides,
  };
}

function view(info: DeskProductInfo, extras: { refreshing?: boolean; refreshFailed?: boolean } = {}) {
  return renderToStaticMarkup(createElement(DeskProductInfoSectionView, {
    info,
    refreshing: extras.refreshing ?? false,
    refreshFailed: extras.refreshFailed ?? false,
    onRefresh: () => {},
  }));
}

test("비주식 상품 판별은 ETF·ETN 만 true, 주식/미확인은 false", () => {
  assert.equal(isNonStockProductInfo(productInfo({ productType: "etf" })), true);
  assert.equal(isNonStockProductInfo(productInfo({ productType: "etn" })), true);
  assert.equal(isNonStockProductInfo(productInfo({ productType: "stock" })), false);
  assert.equal(isNonStockProductInfo(undefined), false);
  assert.equal(isNonStockProductInfo(null), false);
});

test("국장 ETF 카드는 숫자·짧은 한국어·스냅샷 시각과 구성종목 표를 그린다", () => {
  const html = view(productInfo());
  assert.match(html, /ETF/);
  assert.match(html, /한국투자증권 조회/);
  assert.match(html, /조회 \(스냅샷\)/);
  assert.match(html, /0\.00%/);
  assert.match(html, /비과세/);
  assert.match(html, /삼성전자/);
  assert.match(html, /22\.50%/);
  assert.match(html, /새로고침/);
  assert.doesNotMatch(html, /TR ID|FHPST|HTTP/);
});

test("갱신 중에는 기존 값과 문구를 지우지 않고 버튼만 갱신 중으로 둔다", () => {
  const html = view(productInfo(), { refreshing: true });
  assert.match(html, /갱신 중/);
  assert.match(html, /35202\.31/);
  assert.match(html, /비과세/);
  assert.doesNotMatch(html, /확인 중/);
});

test("갱신 실패는 기존 값을 유지하고 마지막 조회 시각만 보조 표시한다", () => {
  const html = view(productInfo(), { refreshFailed: true });
  assert.match(html, /갱신 실패 · 마지막 조회 \d{2}:\d{2}:\d{2}/);
  assert.match(html, /35202\.31/);
  assert.doesNotMatch(html, /확인 중/);
});

test("국장 ETN 은 만기일과 구성종목 미지원 안내를 그린다", () => {
  const html = view(productInfo({
    productType: "etn",
    productLabel: "ETN",
    components: { status: "unsupported", items: [], note: "ETN은 구성종목 정보를 제공하지 않습니다" },
  }));
  assert.match(html, /ETN/);
  assert.match(html, /2026-12-31/);
  assert.match(html, /ETN은 구성종목 정보를 제공하지 않습니다/);
});

test("미장 ETF 는 공통 항목만 보이고 NAV·괴리율·구성종목은 미지원 안내다", () => {
  const html = view(productInfo({
    market: "us",
    symbol: "SPY",
    supportStatus: "partial",
    snapshotNature: "catalog_only",
    sourceLabel: "종목 마스터",
    facts: [
      { key: "overview:종목명", label: "종목명", value: "SPDR S&P 500 ETF", status: "available" },
      { key: "overview:시가총액", label: "시가총액", value: "$500.00B", status: "available" },
    ],
    components: { status: "unsupported", items: [], note: "미장은 구성종목 정보를 제공하지 않습니다" },
    unsupportedFields: [
      { key: "nav", label: "NAV", reason: "미장 조회 원천 미제공" },
      { key: "lp_holding_rate", label: "LP 보유비율", reason: "미장 조회 원천 미제공" },
    ],
  }));
  assert.match(html, /SPDR S&amp;P 500 ETF/);
  assert.match(html, /미장 조회 원천 미제공/);
  assert.match(html, /LP 보유비율/);
  assert.doesNotMatch(html, /PER\(TTM\)|PBR|EPS/);
});

test("미지원 상품군은 짧은 한국어 안내만 표시한다", () => {
  const html = view(productInfo({
    productType: "elw",
    productLabel: "ELW",
    supportStatus: "unsupported",
    snapshotNature: "none",
    facts: [],
    components: { status: "unsupported", items: [], note: "이 상품은 구성종목 정보를 제공하지 않습니다" },
    notice: "ELW 정보는 아직 표시할 수 없습니다",
  }));
  assert.match(html, /ELW 정보는 아직 표시할 수 없습니다/);
});

test("비주식 상품은 주식 전용 섹션을 숨기고 뉴스·AI 보고서를 유지한다", () => {
  const html = renderToStaticMarkup(createElement(DeskStockInfoPanel, {
    data: { facts: [], financials: [], filings: [], reports: [], productInfo: productInfo() },
    news: [{ at: "12-10", source: "테스트", title: "ETF 헤드라인", href: "https://example.test/news" }],
    agentReports: [],
    theme: "light",
  }));
  assert.match(html, /한국투자증권 조회/);
  assert.match(html, /뉴스 헤드라인/);
  assert.match(html, /ETF 헤드라인/);
  assert.doesNotMatch(html, /종목 개요/);
  assert.doesNotMatch(html, /공시 \/ 원문/);
  assert.doesNotMatch(html, /증권사 리포트/);
  assert.doesNotMatch(html, /재무 요약/);
  assert.doesNotMatch(html, /최근 5개년 재무/);
});

test("일반 주식은 기존 4섹션을 그대로 그린다", () => {
  const html = renderToStaticMarkup(createElement(DeskStockInfoPanel, {
    data: {
      facts: [{ label: "종목명", value: "삼성전자" }],
      financials: [{ label: "매출액 (2025)", value: "300조" }],
      filings: [{ date: "12-01", title: "분기보고서", source: "DART" }],
      reports: [{ date: "12-02", broker: "테스트증권", title: "매수 유지" }],
      productInfo: productInfo({ productType: "stock", productLabel: "주식", supportStatus: "supported", snapshotNature: "none", facts: [], components: { status: "empty", items: [] } }),
    },
    theme: "light",
  }));
  assert.match(html, /종목 개요/);
  assert.match(html, /공시 \/ 원문/);
  assert.match(html, /증권사 리포트/);
  assert.match(html, /재무 요약/);
  assert.doesNotMatch(html, /새로고침/);
});

test("미장 상품 facts 에는 company-overview 공통 항목만 병합된다", () => {
  const overview = {
    status: "ok",
    markdown: "Name: SPY\nMarket Cap: 500000000000\n52 Week High: 600\nPE Ratio (TTM): 24.5\nSector: Technology",
  } as unknown as ContextPanelResponse;
  const merged = mergeUsEtfOverviewFacts(productInfo({ market: "us", symbol: "SPY", facts: [] }), overview);
  const labels = merged.facts.map((fact) => fact.label);
  assert.deepEqual(labels, ["종목명", "시가총액", "52주 최고"]);
  assert.ok(merged.facts.every((fact) => fact.status === "available"));
});

test("갱신 실행 중 기존 값 유지와 실패 보조 상태를 컨트롤러가 보존한다", async () => {
  const info = productInfo();
  let finish!: (next: DeskProductInfo) => void;
  const controller = new DeskProductInfoRefreshController(
    info,
    () => new Promise<DeskProductInfo>((resolve) => { finish = resolve; }),
    () => {},
  );
  const running = controller.refresh();
  assert.equal(controller.refreshing, true);
  assert.equal(controller.display.facts[0]?.value, "35202.31");
  finish(productInfo({ facts: [{ key: "nav", label: "NAV", value: "36000.00", status: "available" }] }));
  await running;
  assert.equal(controller.refreshing, false);
  assert.equal(controller.error, false);
  assert.equal(controller.display.facts[0]?.value, "36000.00");

  const failing = new DeskProductInfoRefreshController(info, async () => { throw new Error("boom"); }, () => {});
  await failing.refresh();
  assert.equal(failing.error, true);
  assert.equal(failing.display.facts[0]?.value, "35202.31");
});

test("종목 전환은 진행 중 새로고침을 취소하고 늦은 응답을 무시한다", async () => {
  const info = productInfo();
  let sawAbort = false;
  const controller = new DeskProductInfoRefreshController(
    info,
    (_current, signal) => {
      return new Promise<DeskProductInfo>((_resolve, reject) => {
        signal.addEventListener("abort", () => {
          sawAbort = true;
          reject(new DOMException("aborted", "AbortError"));
        });
      });
    },
    () => {},
  );
  const running = controller.refresh();
  const next = productInfo({ symbol: "500068", productType: "etn", productLabel: "ETN" });
  controller.sync(next);
  assert.equal(sawAbort, true);
  await running;
  assert.equal(controller.refreshing, false);
  assert.equal(controller.error, false);
  assert.equal(controller.display.symbol, "500068");
  assert.equal(controller.display.productLabel, "ETN");
  assert.equal(controller.isCurrent(next), true);
  assert.equal(controller.isCurrent(info), false);
});

test("조회 시각은 시장별 명시 시간대로 고정된다", () => {
  assert.equal(formatFetchedAt(FETCHED_AT, "kr"), "12:04:05");
  assert.equal(formatFetchedAt(FETCHED_AT, "us"), "22:04:05");
  assert.equal(formatFetchedAt("", "kr"), "");
});

test("수동 새로고침은 현재 상품군을 명시해 재조회한다", () => {
  const source = readFileSync("src/components/markets/shared/desk/DeskProductInfoSection.tsx", "utf8");
  assert.match(source, /getDeskProductInfo\(current\.market, current\.symbol, \{ productType: current\.productType, refresh: true, signal \}\)/);
});
