import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { readFileSync } from "node:fs";

import { alertText, initialAlertCursor, pickFreshAlerts } from "./notifications";
import {
  NotificationFailureBanner,
  WatchBotNotificationSettingsView,
  deliveryFailures,
} from "@/components/board/watch-bot/WatchBotNotificationSettings";
import type { WatchBotEvent, WatchBotNotificationSettings } from "@/types/watch-bot";

const ev = (seq: number, kind: WatchBotEvent["alert_kind"] = "order_filled"): WatchBotEvent => ({
  id: `evt_${seq}_1`,
  timestamp: "2026-12-13T00:00:00Z",
  level: "info",
  kind: "order",
  message: `m${seq}`,
  dry_run: false,
  seq,
  alert_kind: kind,
  stock_name: "삼성전자",
  stock_code: "005930",
  price: 70000,
  quantity: 3,
});

test("첫 폴링은 기준선만 잡고 과거 이벤트를 알리지 않는다", () => {
  const first = pickFreshAlerts([ev(100), ev(99)], initialAlertCursor());
  assert.deepEqual(first.fresh, []);
  assert.equal(first.cursor.lastSeq, 100);
  assert.equal(first.cursor.initialized, true);
});

test("새 이벤트만 순번 오름차순으로 한 번 알린다(숫자 비교: 9 < 10 < 100)", () => {
  const cursor = pickFreshAlerts([ev(9)], initialAlertCursor()).cursor;
  const second = pickFreshAlerts([ev(100), ev(10), ev(9)], cursor);
  assert.deepEqual(second.fresh.map((e) => e.seq), [10, 100]);
  const again = pickFreshAlerts([ev(100), ev(10), ev(9)], second.cursor);
  assert.deepEqual(again.fresh, []);
});

test("첫 폴링이 빈 배열이어도 기준선을 확정해 직후 첫 알림이 삼켜지지 않는다", () => {
  const empty = pickFreshAlerts([], initialAlertCursor());
  assert.deepEqual(empty.cursor, { initialized: true, lastSeq: 0 });
  const first = pickFreshAlerts([ev(5)], empty.cursor);
  assert.deepEqual(first.fresh.map((e) => e.seq), [5]);
});

test("대시보드 미수신(undefined)이면 기준선을 정하지 않는다", () => {
  const unloaded = pickFreshAlerts(undefined, initialAlertCursor());
  assert.equal(unloaded.cursor.initialized, false);
  assert.deepEqual(pickFreshAlerts([ev(7)], unloaded.cursor).fresh, [], "첫 실제 폴링은 기준선만 잡는다");
});

test("seq 없는 레거시 이벤트와 알림 분류 없는 이벤트는 알리지 않는다", () => {
  const cursor = pickFreshAlerts([ev(1)], initialAlertCursor()).cursor;
  const legacy = { ...ev(2), seq: undefined } as WatchBotEvent;
  const plain = { ...ev(3), alert_kind: undefined } as WatchBotEvent;
  assert.deepEqual(pickFreshAlerts([legacy, plain], cursor).fresh, []);
});

test("알림 문구는 종목·작업·가격·수량·사유만 담는다", () => {
  const text = alertText({ ...ev(1), job_name: "작업A", dry_run: true });
  assert.match(text.title, /\[모의\] 주문 체결/);
  for (const part of ["삼성전자(005930)", "작업 작업A", "70,000", "수량 3", "m1"]) assert.ok(text.body.includes(part), part);
});

test("브라우저 알림은 훅 한 곳에서만 만든다(RiskAlerts 단독 발송 제거)", () => {
  const alerts = readFileSync(new URL("../../components/board/watch-bot/WatchBotRiskAlerts.tsx", import.meta.url), "utf8");
  assert.ok(!alerts.includes("new Notification("));
  const hook = readFileSync(new URL("../../components/board/watch-bot/useWatchBotNotifications.ts", import.meta.url), "utf8");
  assert.equal((hook.match(/new Notification\(/g) ?? []).length, 1);
  assert.ok(hook.includes("useToast"));
  const page = readFileSync(new URL("../../components/board/watch-bot/WatchBotWorkspacePage.tsx", import.meta.url), "utf8");
  assert.equal((page.match(/useWatchBotNotifications\(/g) ?? []).length, 1);
  assert.ok(page.includes("WatchBotNotificationSettingsPanel"));
});

const settings = (over: Partial<WatchBotNotificationSettings> = {}): WatchBotNotificationSettings => ({
  webhook_enabled: true,
  webhook_configured: true,
  webhook_url_masked: "http…(60)",
  telegram_enabled: true,
  telegram_configured: true,
  telegram_bot_token_masked: "1234…(46)",
  telegram_chat_id_masked: "-100…(14)",
  enabled_alert_kinds: ["order_filled"],
  available_alert_kinds: ["order_filled", "order_rejected", "protective_exit", "risk_trip", "buy_halt", "kill_switch", "system_error"],
  delivery_status: {
    webhook: { consecutive_failures: 0, last_success_at: "t" },
    telegram: { consecutive_failures: 3, last_error: "HTTP 401", last_attempt_at: "2026-12-13T01:00:00Z" },
    last_dispatched_event_seq: 9,
  },
  ...over,
});

test("전송 실패는 앱 안에 채널·횟수·시각·사유로 표시되고 정상은 숨는다", () => {
  const failures = deliveryFailures(settings());
  assert.equal(failures.length, 1);
  const html = renderToStaticMarkup(createElement(NotificationFailureBanner, { failures }));
  for (const part of ["외부 알림 전송 실패", "텔레그램", "3회 연속 실패", "HTTP 401", "2026-12-13T01:00:00Z"]) assert.ok(html.includes(part), part);
  assert.equal(renderToStaticMarkup(createElement(NotificationFailureBanner, { failures: [] })), "");
  assert.deepEqual(deliveryFailures(null), []);
});

test("설정 화면은 마스킹 값만 보여 주고 입력칸은 비밀번호 형식이며 7종 유형을 고른다", () => {
  const noop = () => undefined;
  const html = renderToStaticMarkup(
    createElement(WatchBotNotificationSettingsView, {
      settings: settings(), busy: false, error: null, webhookUrl: "", telegramToken: "", telegramChatId: "",
      onWebhookUrl: noop, onTelegramToken: noop, onTelegramChatId: noop, onSave: noop,
    }),
  );
  for (const part of ["http…(60)", "1234…(46)", "-100…(14)", "HTTPS 웹훅 사용", "텔레그램 봇 사용", "주문 체결", "시스템 오류", "URL 삭제"]) assert.ok(html.includes(part), part);
  assert.ok(html.includes('type="password"'));
  assert.ok(html.includes("모든 워치봇 작업 공간(모의·실전)에 공용"));
  assert.ok(!html.includes('value="https') && !html.includes("123456789"));
});
