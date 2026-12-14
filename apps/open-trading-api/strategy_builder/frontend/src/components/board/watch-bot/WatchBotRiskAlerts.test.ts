import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { readFileSync } from "node:fs";
import {
  KILL_SWITCH_BADGE_TEXT,
  KILL_SWITCH_CONFIRM_ON_TEXT,
  KILL_SWITCH_WARNING_TEXT,
  NotificationControl,
  readNotificationPermission,
} from "./WatchBotRiskAlerts";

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

test("WTS #140 R1 D538: 킬스위치 문구는 손절·익절(보호 청산) 중지를 모달·배지·경고에 밝힌다", () => {
  for (const text of [KILL_SWITCH_BADGE_TEXT, KILL_SWITCH_WARNING_TEXT, KILL_SWITCH_CONFIRM_ON_TEXT]) {
    assert.ok(text.includes("손절") && text.includes("익절"), text);
  }
  assert.ok(KILL_SWITCH_CONFIRM_ON_TEXT.includes("잔류 스톱"));
  assert.ok(KILL_SWITCH_WARNING_TEXT.includes("이미 증권사에 걸린 잔류 스톱은 남아 체결될 수 있습니다."));
  // 확인 모달·배지·경고 카드가 실제로 이 문구를 쓴다(옛 「기존 보유분을 매도하지 않습니다」 문구 부활 방지).
  const page = readFileSync(new URL("./WatchBotWorkspacePage.tsx", import.meta.url), "utf8");
  assert.ok(page.includes("KILL_SWITCH_CONFIRM_ON_TEXT"));
  const alerts = readFileSync(new URL("./WatchBotRiskAlerts.tsx", import.meta.url), "utf8");
  assert.ok(alerts.includes("{KILL_SWITCH_BADGE_TEXT}") && alerts.includes("{KILL_SWITCH_WARNING_TEXT}"));
});
