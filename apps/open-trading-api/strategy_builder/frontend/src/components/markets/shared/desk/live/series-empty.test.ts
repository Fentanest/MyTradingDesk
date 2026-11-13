import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskIntradayPanel } from "../DeskFeaturePanels";
import { KR_PRESENTATION, US_PRESENTATION } from "../presentation";

// Actual common renderer: success, server calendar failure, and request failure
// must remain distinct, regardless of the adapter's diagnostic detail.
test("ENDUSER2: both markets render the same empty success and keep failures separate", () => {
  for (const presentation of [KR_PRESENTATION, US_PRESENTATION]) {
    const data = { points: [], today: { startTs: null, endTs: null, asOf: "2026-11-05T01:00:00Z", tradingDate: "2026-11-05", coverage: "unavailable" as const, status: "before_open" } };
    const render = (status: { phase: "live" | "failed"; reason: string }, value = data) => renderToStaticMarkup(createElement(DeskIntradayPanel, { presentation, data: value, status }));
    const success = render({ phase: "live", reason: "전 세션 3분봉 0봉 () · 분봉 확인 필요" });
    assert.match(success, /아직 표시할 거래가 없습니다/);
    assert.doesNotMatch(success, /0봉|분봉 확인 필요|조회 실패|불러오는 중/);
    const failed = render({ phase: "failed", reason: "upstream_failed" });
    assert.match(failed, /조회 실패/);
    assert.doesNotMatch(failed, /아직 표시할 거래가 없습니다/);
    assert.match(render({ phase: "live", reason: "calendar_unavailable" }, { ...data, today: { ...data.today, status: "calendar_unavailable" } }), /거래 내역을 불러오지 못했습니다/);
  }
});
