import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { SessionModeBadge, SessionModeNotice } from "./SessionMenu";

const render = (node: Parameters<typeof renderToStaticMarkup>[0]) => renderToStaticMarkup(node);

test("lan: 배지와 평문 위험 5항목", () => {
  assert.match(render(createElement(SessionModeBadge, { mode: "lan" })), /LAN · HTTP/);
  const html = render(createElement(SessionModeNotice, { mode: "lan" }));
  assert.match(html, /암호화되지 않은 연결/);
  assert.equal((html.match(/<li/g) ?? []).length, 5);
  assert.match(html, /가로챌 수 있습니다/);
  assert.match(html, /실주문을 넣거나 바꿀 수 있습니다/);
  assert.match(html, /다른 포트 서비스/);
  assert.match(html, /브라우저 암호 기능/);
  assert.match(html, /클라우드 VM\(1:1 NAT 포함\)에서는 금지/);
});

test("domain: 배지와 암호화 안내, 위험 목록 없음", () => {
  assert.match(render(createElement(SessionModeBadge, { mode: "domain" })), /도메인 · HTTPS/);
  const html = render(createElement(SessionModeNotice, { mode: "domain" }));
  assert.match(html, /연결이 암호화됩니다/);
  assert.doesNotMatch(html, /<li/);
});

test("null: 배지·안내 모두 생략", () => {
  assert.equal(render(createElement(SessionModeBadge, { mode: null })), "");
  assert.equal(render(createElement(SessionModeNotice, { mode: null })), "");
});
