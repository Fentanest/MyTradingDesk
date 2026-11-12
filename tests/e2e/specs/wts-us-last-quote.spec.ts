/** Offline last observation display. Order submission is never exercised. */
import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const before = process.env.WTS_US_LAST_PHASE === 'before';
const out = path.resolve(__dirname, '../../../.sol-logs/WTS-US-LAST-QUOTE');
const gateway = process.env.WEB_GATEWAY_URL!;
test.use({ video: 'off', trace: 'off', launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const cases = [
  { name: 'slow-clock', skew: -5000, closed: false, axis: 'after' },
  { name: 'fast-clock', skew: 40000, closed: false, axis: 'after' },
  { name: 'closed', skew: 0, closed: true, axis: 'after' },
  { name: 'no-session-tick', skew: 0, closed: false, axis: 'regular' },
  { name: 'no-today', skew: 0, closed: false, axis: 'after' },
  { name: 'authority-offline', skew: 0, closed: false, axis: 'after' },
];
test('US last price, rate and recorded curve survive closed/missing/current clock and empty polls', async ({ page }) => {
  test.setTimeout(300_000);
  mkdirSync(out, { recursive: true });
  for (const c of cases) {
    await page.unrouteAll({ behavior: 'wait' });
    await page.clock.setFixedTime(new Date(Date.now() + c.skew));
    let priceReads = 0, trendReads = 0, empty = false;
    await page.route('**/api/execution/live-orders', r => r.fulfill({ json: { enabled: false } }));
    await page.route('**/api/markets/overseas/session-authority?*', r => {
      if (c.name === 'authority-offline') return r.fulfill({ status: 503, json: { error: 'offline' } });
      const now = Math.floor(Date.now() / 1000);
      return r.fulfill({ json: { schema_version: 1, market: 'us', exchange: 'NAS', state: c.closed ? 'closed' : 'open', reason: 'fixture', as_of: now, valid_until: now + 30,
        active_session: c.closed ? null : 'after', trading_date: '2026-11-10', session_start_ts: c.closed ? null : now - 3600,
        calendar_state: c.closed ? 'confirmed_closed' : 'confirmed_open', basis: 'confirmed', slot_generation: 'a'.repeat(64), calendar_generation: 'b'.repeat(64), authority_generation: 'c'.repeat(64) } });
    });
    await page.route('**/api/markets/watchlists/overseas', r => r.fulfill({ json: { status: 'success', data: { entries: ['AAPL', 'IBM'].map((symbol, i) => ({ symbol, name: symbol, exchange: i ? 'NYS' : 'NAS' })) } } }));
    await page.route('**/api/markets/realtime/prices?*', r => {
      const u = new URL(r.request().url());
      const codes = u.searchParams.get('codes')!.split(',');
      if (u.searchParams.get('include_stale') !== 'true') return r.fulfill({ json: { quotes: codes.map(code => ({ code, present: false })) } });
      priceReads++;
      return r.fulfill({ json: { source: 'ls-last-known', market: 'us', quote_axis: u.searchParams.get('session'), quotes: empty ? [] : codes.map(symbol => ({ kind: 'snapshot', market: 'us', symbol, quote_axis: c.axis, price: symbol === 'AAPL' ? 350.84 : 210.5,
        change: symbol === 'AAPL' ? 3.84 : 2.5, change_pct: symbol === 'AAPL' ? 1.11 : 1.2, previous_close: symbol === 'AAPL' ? 347 : 208,
        source: 'feed_snapshot', price_date: '2026-11-09', quoted_at: '2026-11-10T00:30:00Z', observed_at: '2026-11-10T00:30:01Z', durable_at: '2026-11-10T00:30:02Z', stale_reason: 'last_known_snapshot', display_only: true })) } });
    });
    await page.route('**/api/markets/trends/today?*', r => { trendReads++; return r.fulfill({ json: { status: 'success', data: { market: 'overseas', session: c.axis, date: '2026-11-09', session_open: !c.closed, series: empty ? [] : ['AAPL','IBM'].map(symbol => ({ symbol, session: c.axis, date: '2026-11-09', points: [0,1,2].map(i => ({ timestamp: 1794268800000 + i * 30000, price: (symbol === 'AAPL' ? 350 : 210) + i * 0.42 })) })) } } }); });
    await page.goto(gateway + '/trading/markets/overseas-stock');
    const rows = page.locator('[data-desk-symbol]');
    await expect(rows).toHaveCount(2);
    if (before) {
      await page.waitForTimeout(3500);
    } else {
      for (const [code, price, rate] of [['AAPL','350.84','1.11'], ['IBM','210.50','1.20']]) {
        const row = page.locator(`[data-desk-symbol="${code}"]`);
        await expect(row).toContainText(price);
        await expect(row).toContainText(rate);
        await expect(row.locator('svg polyline')).not.toHaveCount(0);
      }
      await expect(page.locator('[data-desk-current-price]')).toContainText('350.84');
      await expect(page.locator('[data-desk-price-source]')).toContainText('2026');
      await page.evaluate(() => {
        const errors: string[] = [];
        const check = () => { if (/시세 없음/.test(document.body.innerText)) errors.push(document.body.innerText); };
        const observer = new MutationObserver(check); observer.observe(document.body, { childList: true, subtree: true, characterData: true });
        Object.assign(window, { __lastQuoteErrors: errors, __lastQuoteObserver: observer }); check();
      });
      empty = true;
      await page.waitForTimeout(30_000);
      expect(await page.evaluate(() => (window as any).__lastQuoteErrors.length)).toBe(0);
      await expect(page.locator('[data-desk-symbol="AAPL"] svg polyline')).not.toHaveCount(0);
      await expect(page.locator('[data-desk-spark-note]')).toHaveCount(c.closed ? 0 : 1);
      await expect(page.locator('[data-desk-current-price]')).toContainText('350.84');
    }
    const phase = before ? 'before' : 'after';
    await page.screenshot({ path: path.join(out, `${phase}-${c.name}.png`), fullPage: true });
    writeFileSync(path.join(out, `${phase}-${c.name}.json`), JSON.stringify({ ...c, priceReads, trendReads, text: await rows.allTextContents(), header: await page.locator('[data-desk-current-price]').innerText(), missingTextChanges: before ? null : await page.evaluate(() => (window as any).__lastQuoteErrors.length) }, null, 2));
  }
});
