import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { decodePortfolioPage } from "@/lib/api/portfolio-contract";
import { accountUnreadDetail, captureSummaryLabel, progressLabel, progressPages } from "./native-display";

const fixture = () => JSON.parse(readFileSync(new URL("../../../../../../../tests/fixtures/n13-stage3/page-v3.json", import.meta.url), "utf8"));

// A paged broker read that is still running reaches the screen as "조회 진행 중 n쪽",
// not as a failed/unread account, and the strict page decoder accepts the new fields.
test("in-progress reads decode and render as progress, not failure", () => {
  const raw = fixture();
  raw.valuations[0].in_progress = ["KRW balance 3 pages received"];
  raw.broker_errors = [{ broker: raw.valuations[0].broker, error_class: "in_progress", detail: "broker portfolio read in progress: 5 pages received" }];
  const page = decodePortfolioPage(raw);
  assert.equal(page.valuations[0].in_progress?.[0], "KRW balance 3 pages received");
  const summary = captureSummaryLabel(page);
  assert.match(summary, /조회 진행 중 5쪽/);
  assert.doesNotMatch(summary, /조회 실패/);
  const detail = accountUnreadDetail({ status: "partial", in_progress: ["KRW balance 3 pages received"],
    native_currency_totals: page.valuations[0].native_currency_totals?.map(total => total.currency === "KRW" ? { ...total, evaluation_amount: { ...total.evaluation_amount, amount: null, status: "unavailable" as const } } : total) });
  assert.match(detail, /국내 잔고 조회 진행 중 3쪽/);
  assert.doesNotMatch(detail, /미조회/);
});

test("progress wording is fixed; only the count changes", () => {
  assert.equal(progressPages("KRW balance 3 pages received"), 3);
  assert.equal(progressLabel(3), "조회 진행 중 3쪽");
  assert.equal(progressLabel(null), "조회 진행 중");
});

test("a failed broker read is still a failure", () => {
  const raw = fixture();
  raw.broker_errors = [{ broker: raw.valuations[0].broker, error_class: "broker_unavailable" }];
  const summary = captureSummaryLabel(decodePortfolioPage(raw));
  assert.match(summary, /조회 실패/);
  assert.doesNotMatch(summary, /조회 진행 중/);
});

// R3-G2L: balances complete while the ledger is still walking — the ledger progress is shown
// on its own, the account stays "조회 완료", and repeated identical input gives identical text.
test("a ledger still walking stays visible when balances are complete", async () => {
  const raw = fixture();
  raw.valuations[0].status = "complete";
  raw.valuations[0].in_progress = ["cashflow 7 pages received"];
  raw.broker_errors = [];
  const page = decodePortfolioPage(raw);
  const summary = captureSummaryLabel(page);
  assert.match(summary, /조회 완료 1계좌/);
  assert.match(summary, /원장 조회 진행 중 7쪽/);
  assert.doesNotMatch(summary, /미조회|조회 실패/);
  assert.equal(accountUnreadDetail(page.valuations[0]), "");
  for (let i = 0; i < 3; i++) assert.equal(captureSummaryLabel(decodePortfolioPage(structuredClone(raw))), summary);
  const React = (await import("react")).default;
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { PortfolioAccountTable } = await import("./PortfolioAccountTable");
  const html = renderToStaticMarkup(React.createElement(PortfolioAccountTable, { valuations: page.valuations, accountLabels: new Map() }));
  assert.match(html, /조회 완료 · 원장 조회 진행 중 7쪽/);
});
