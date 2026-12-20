import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

test("R3-3: bar count label, input and camera button are one nowrap toolbar unit", () => {
  const panel = readFileSync(new URL("../DeskChartPanel.tsx", import.meta.url), "utf8");
  const wrapperStart = panel.indexOf(
    'className="ds-desk-chart-controls inline-flex items-center whitespace-nowrap shrink-0"',
  );
  assert.ok(wrapperStart >= 0, "the toolbar controls wrapper must carry the non-wrapping classes");
  const openStart = panel.lastIndexOf("<div", wrapperStart);
  const wrapperEnd = panel.indexOf("\n        </div>", wrapperStart);
  assert.ok(openStart >= 0 && wrapperEnd > openStart, "wrapper boundaries must be readable");
  const wrapper = panel.slice(openStart, wrapperEnd);
  assert.match(wrapper, /style=\{\{[^}]*display:\s*"inline-flex"[^}]*alignItems:\s*"center"[^}]*gap:\s*6[^}]*whiteSpace:\s*"nowrap"[^}]*flexShrink:\s*0/);
  for (const marker of [
    ">봉수</span>",
    'aria-label="최근 N봉만 표시"',
    'aria-label="차트 PNG 저장"',
    "<Camera",
  ]) {
    assert.equal(panel.split(marker).length - 1, 1, `${marker} must appear exactly once in the panel`);
    assert.ok(wrapper.includes(marker), `${marker} must be inside the single controls wrapper`);
  }
  // No sibling control remains between the flexible spacer and the wrapper.
  const spacerEnd = panel.indexOf('<div style={{ flex: 1, minWidth: 0 }} />');
  assert.ok(spacerEnd >= 0 && spacerEnd < openStart);
  assert.equal(panel.slice(spacerEnd, openStart).includes('aria-label="최근 N봉만 표시"'), false);
});

test("R3-3: CSS keeps the controls group together and preserves the mobile input rule", () => {
  const css = readFileSync(new URL("../../../../../app/globals.css", import.meta.url), "utf8");
  const rule = css.match(/\.ds-desk-chart-controls\s*\{([^}]*)\}/);
  assert.ok(rule, ".ds-desk-chart-controls rule must exist");
  const body = rule[1];
  assert.match(body, /display:\s*inline-flex/);
  assert.match(body, /align-items:\s*center/);
  assert.match(body, /gap:\s*6px/);
  assert.match(body, /white-space:\s*nowrap/);
  assert.match(body, /flex-shrink:\s*0/);
  assert.match(css, /\.ds-desk-mobile-chart \.ds-input\[aria-label="최근 N봉만 표시"\]\s*\{\s*min-height:\s*44px;\s*\}/);
});
