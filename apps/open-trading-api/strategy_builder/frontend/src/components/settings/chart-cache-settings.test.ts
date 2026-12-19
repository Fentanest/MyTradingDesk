import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { ChartCacheUsage, formatBytes } from "./ChartCacheSettingsPanel";

test("P3-3 cache usage formats raw bytes and preserves the raw value in title", () => {
  assert.equal(formatBytes(17_172_280), "16.4 MB");
  assert.equal(formatBytes(4_294_967_296), "4.0 GB");
  assert.equal(formatBytes(5_379), "5.3 KB");
  assert.equal(formatBytes(512), "512 B");
  assert.equal(formatBytes(1024), "1.0 KB");
  const html = renderToStaticMarkup(createElement(ChartCacheUsage, {
    unavailable: false,
    status: {
      used_bytes: 17_172_280,
      protected_bytes: 5_379,
      limit_bytes: 4_294_967_296,
      protected_overflow: false,
    } as never,
  }));
  assert.match(html, />16\.4 MB</);
  assert.match(html, />5\.3 KB</);
  assert.match(html, />4\.0 GB</);
  assert.doesNotMatch(html, />17,172,280 B</);
  assert.match(html, /title="17,172,280 B"/);
});
