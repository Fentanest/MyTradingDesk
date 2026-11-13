import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { unavailablePersistenceCoverage } from "@/lib/api/n7s9-lrh";
import { DeskChartPanel } from "./DeskChartPanel";
import { DeskFlowPanel } from "./DeskFlowPanel";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";

test("WTS-QA4: 국장·미장 차트는 내부 보존 상태를 화면에 표시하지 않는다", () => {
  for (const presentation of [KR_PRESENTATION, US_PRESENTATION]) {
    const html = renderToStaticMarkup(createElement(DeskChartPanel, {
      presentation, instrument: { code: "TEST", name: "시험 종목" }, theme: "light",
      persistenceCoverage: unavailablePersistenceCoverage("old_server_or_not_supported"),
    }));
    assert.match(html, /data-desk-persistence-status="unavailable"/);
    assert.match(html, /data-desk-persistence-reason="old_server_or_not_supported"/);
    assert.doesNotMatch(html, /<span data-desk-persistence-coverage/);
    assert.doesNotMatch(html, /저장 자료 확인 불가/);
    assert.match(html, /조회 중/);
    assert.doesNotMatch(html, /자료 없음 · 과거 시세/);
    assert.doesNotMatch(html, /<details data-desk-persistence-coverage/);
  }
});

test("P8 R3 NEW-F01·02·03: 추정 수급 안내·날짜·표 머리·외국계 요약 단위", () => {
  const html = renderToStaticMarkup(createElement(DeskFlowPanel, {
    theme: "light", presentation: KR_PRESENTATION, resizable: false,
    data: {
      institutionEstimate: {
        asOf: "20261013", columns: ["외국인", "기관", "합산"],
        slots: [{ t: "1차 추정", values: [-390000, 46000, -344000] }],
      },
      institutionIntraday: {
        note: "KIS 0416 외국인·기관 장중 추정 입력 시각은 공식 안내상 변동될 수 있습니다.",
        slots: [
          { t: "1차", foreign: -390000, institution: 46000, combined: -344000 },
          { t: "2차", foreign: -636000, institution: 46000, combined: -590000 },
        ],
      },
      foreignIntraday: [{ t: "14:55", net: -1100000 }, { t: "16:15", net: -1193337 }],
    },
  }));
  assert.doesNotMatch(html, /KIS|0416|20261013/);
  assert.match(html, /2026-10-13 기준/);
  for (const label of ["외국인", "기관", "합산"]) assert.ok(html.includes(`${label}(주)</th>`));
  assert.match(html, /-390,000/);
  assert.match(html, /\+46,000/);
  assert.match(html, /-344,000/);
  assert.match(html, /집계 시각은 장 운영에 따라 다름/);
  assert.match(html, /확정 아님/);
  assert.match(html, /최대 ±1,193,337 주/);
  assert.match(html, /현재 -1,193,337주/);
});
