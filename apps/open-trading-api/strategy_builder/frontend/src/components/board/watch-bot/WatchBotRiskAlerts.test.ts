import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { NotificationControl, readNotificationPermission } from "./WatchBotRiskAlerts";

function withWindow(win: Record<string, unknown> | undefined, run: () => void) {
  const had = Object.getOwnPropertyDescriptor(globalThis, "window");
  Object.defineProperty(globalThis, "window", { value: win, configurable: true, writable: true });
  try { run(); } finally {
    if (had) Object.defineProperty(globalThis, "window", had); else delete (globalThis as { window?: unknown }).window;
  }
}

test("비보안 문맥은 권한 API 를 건드리기 전에 insecure 로 분류한다", () => {
  let requests = 0;
  let reads = 0;
  const Notification = { requestPermission: () => { requests += 1; return Promise.resolve("granted"); }, get permission() { reads += 1; return "granted"; } };
  withWindow({ isSecureContext: false, Notification }, () => {
    (globalThis as { Notification?: unknown }).Notification = Notification;
    assert.equal(readNotificationPermission(), "insecure");
  });
  delete (globalThis as { Notification?: unknown }).Notification;
  assert.equal(requests, 0);
  assert.equal(reads, 0);
});

test("insecure 안내 문구와 HTTPS denied 문구는 분리된다", () => {
  const insecure = renderToStaticMarkup(createElement(NotificationControl, { permission: "insecure", onEnable: () => undefined }));
  assert.match(insecure, /HTTP 연결에서는 데스크톱 알림을 사용할 수 없습니다\. 화면에서 알림을 확인하세요\./);
  assert.doesNotMatch(insecure, /<button/);
  const denied = renderToStaticMarkup(createElement(NotificationControl, { permission: "denied", onEnable: () => undefined }));
  assert.match(denied, /알림 차단됨\(브라우저 설정\)/);
  assert.doesNotMatch(denied, /HTTP 연결/);
});

test("보안 문맥에서는 Notification.permission 을 그대로 쓴다", () => {
  const Notification = { permission: "denied" };
  (globalThis as { Notification?: unknown }).Notification = Notification;
  try {
    withWindow({ isSecureContext: true, Notification }, () => {
      assert.equal(readNotificationPermission(), "denied");
    });
  } finally { delete (globalThis as { Notification?: unknown }).Notification; }
});
