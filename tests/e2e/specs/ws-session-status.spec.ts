/** N6: same reservation facts do not flash during the existing 15 s refresh. */
import path from "node:path";
import { mkdirSync, writeFileSync } from "node:fs";
import { test, expect } from "../support/n13-offline";
import { gateway } from "../support/require-target";

test.use({ serviceWorkers: "block", launchOptions: { executablePath: "/usr/bin/google-chrome" } });
test("N6 reservation text and DOM stay stable on identical background snapshots", async ({ page }, info) => {
  await page.clock.install();
  let calls = 0;
  let phase = "release_pending";
  let occupied = 3;
  const records: Array<{ receipt: number; text: string }> = [];
  // This existing diagnostic child polls its own read. Own it explicitly;
  // unavailable is not a successful empty key list, and no request is forwarded.
  await page.route("**/api/markets/realtime/keys", route => route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ message: "N6 상태 시험에서 키 목록은 미제공" }) }));
  await page.route("**/api/system/status", route => {
    calls++;
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({
      status: "degraded", checked_at: new Date(Date.parse("2026-11-13T03:01:00Z") + calls * 1000).toISOString(),
      readiness: { status: "ready", dependencies: [] }, services: [], credentials: [], api_usage: [],
      market_feed: { status: "degraded", sockets: [], total_sockets: 3, connected_sockets: 2, subscribed: 20,
        ws_sessions: { state: phase, last_observed: { complete: true, occupied, limit: 3, observed_at: "2026-11-13T03:00:00Z" } } },
    }) });
  });
  await page.goto(`${gateway}/trading/system/status`, { waitUntil: "networkidle" });
  await page.getByText("관리자 진단", { exact: true }).click();
  const line = page.locator("[data-ls-socket-reservations]");
  const original = "LS 연결 예약 3/3 · 반환 미확인 · 마지막 관측 2026-11-13 12:00:00 KST";
  await expect(line).toHaveText(original);
  await line.evaluate(node => {
    const stats = { node, changes: 0, removals: 0, initial: node.outerHTML };
    const content = new MutationObserver(items => { stats.changes += items.length; });
    content.observe(node, { childList: true, characterData: true, attributes: true, subtree: true });
    const identity = new MutationObserver(items => {
      for (const item of items) for (const removed of item.removedNodes) {
        if (removed === node || removed.contains(node)) stats.removals++;
      }
    });
    identity.observe(node.parentElement!, { childList: true, subtree: true });
    Object.assign(window, { __n6Reservation: stats });
  });
  records.push({ receipt: calls, text: await line.innerText() });
  for (let step = 0; step < 3; step++) {
    const prior = calls;
    await page.clock.fastForward(15_001);
    await expect.poll(() => calls).toBeGreaterThan(prior);
    await expect(line).toHaveText(original);
    expect(await line.evaluate(node => {
      const s = (window as unknown as { __n6Reservation: { node: Element; initial: string; changes: number; removals: number } }).__n6Reservation;
      return { same: s.node === node, html: node.outerHTML === s.initial, changes: s.changes, removals: s.removals };
    })).toEqual({ same: true, html: true, changes: 0, removals: 0 });
    records.push({ receipt: calls, text: await line.innerText() });
  }
  phase = "reserved"; occupied = 2;
  const prior = calls;
  await page.clock.fastForward(15_001);
  await expect.poll(() => calls).toBeGreaterThan(prior);
  await expect(line).toHaveText("LS 연결 예약 2/3 · 사용 중 · 마지막 관측 2026-11-13 12:00:00 KST");
  expect(await line.evaluate(node => (window as unknown as { __n6Reservation: { node: Element } }).__n6Reservation.node === node)).toBe(true);
  records.push({ receipt: calls, text: await line.innerText() });
  const output = info.outputPath("reservation-timeline.json");
  mkdirSync(path.dirname(output), { recursive: true });
  writeFileSync(output, JSON.stringify({ unchanged_receipts: 3, text_changes_before_fact_change: 0, dom_mutations_before_fact_change: 0, records }, null, 2));
});
