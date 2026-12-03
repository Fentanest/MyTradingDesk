import { test, expect } from '../support/n13-offline';
import path from 'node:path';
test.use({ serviceWorkers: 'block', colorScheme: 'light', video: 'off', launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const gateway = process.env.WEB_GATEWAY_URL!;
const before = process.env.KRUS_B2_BEFORE === '1';

for (const market of ['kr', 'us'] as const) {
  test(`B2 ${market} outside search and canonical minute request`, async ({ page, isMobile }, info) => {
    await page.addInitScript(() => localStorage.setItem('ds-theme', 'light'));
    await page.route('**/auth/status', route => new URL(route.request().url()).pathname === '/auth/status'
      ? route.fulfill({ json: { configured: true, authenticated: true, time_anchor: { anchor_id: 'a'.repeat(32), server_ms: Date.now() } } }) : route.fallback());
    await page.route('**/api/markets/realtime/minute-candles/cancel', route => route.fulfill({ json: { state: 'cancelled', gate_closed: true, core_ack: true } }));
    await page.route('**/api/markets/overseas/session-authority?*', route => {
      const asOf = Math.floor(Date.now() / 1000);
      return route.fulfill({ json: { schema_version: 1, market: 'us', exchange: new URL(route.request().url()).searchParams.get('exchange'), state: 'open', reason: 'fixture', as_of: asOf, valid_until: asOf + 30, active_session: 'regular', trading_date: '2026-09-04', session_start_ts: asOf - 1800, calendar_state: 'confirmed_open', basis: 'confirmed', slot_generation: 'a'.repeat(64), calendar_generation: 'b'.repeat(64), authority_generation: 'c'.repeat(64) } });
    });
    let searches = 0;
    const code = market === 'kr' ? '000660' : 'IBM';
    await page.route('**/api/symbols/search?*', route => {
      const params = new URL(route.request().url()).searchParams;
      if (params.get('q')?.toUpperCase() !== code || (params.get('market') === 'us') !== (market === 'us')) return route.fallback();
      searches++;
      return route.fulfill({ json: { items: [market === 'kr' ? { code, name: 'SK하이닉스', exchange: 'kospi' } : { symbol: code, name: 'IBM', exchange: 'NYS' }], partial: searches === 1 } });
    });
    await page.goto(`${gateway}/trading/markets${market === 'us' ? '/overseas-stock' : ''}`, { waitUntil: 'domcontentloaded' });
    await expect(page.locator('[data-desk-symbol]').first()).toBeVisible();
    if (!isMobile) await page.getByRole('button', { name: '종목 필터', exact: true }).click();
    await page.locator('.ds-sidebar input').fill(code);
    if (before && market === 'us') {
      await page.waitForTimeout(700);
      await expect(page.locator('[data-desk-search-result]')).toHaveCount(0);
    } else {
      const result = page.locator(`[data-desk-search-result="${code}"]`);
      await expect(result).toBeVisible();
      if (!before) await expect.poll(() => searches).toBe(2);
    }
    await page.screenshot({ path: path.join(process.env.N13_ARTIFACT_DIR!, `${before ? 'before' : 'after'}-${market}-${info.project.name}.png`) });
    if (before) return;
    await page.locator(`[data-desk-search-result="${code}"]`).click();
    if (isMobile) await expect(page.getByTestId('desk-mobile-symbol')).toBeVisible();
    await expect(page.locator('[data-desk-selected-code]')).toHaveAttribute('data-desk-selected-code', code);

    const requested = page.waitForRequest(request => {
      const url = new URL(request.url());
      return (url.pathname.endsWith(`/minute-candles/${code}`) || url.pathname.endsWith(`/overseas/candles/${code}`)) && url.searchParams.get('period') === '1m' && url.searchParams.has('request_id');
    });
    await page.locator('[data-desk-timeframe-option="1m"]').click();
    const url = new URL((await requested).url());
    expect(url.searchParams.get('limit')).toBe('1680'); // FIRSTWIN 9188e341: 240 visible + 1440 warmup
    if (market === 'us') expect(url.searchParams.get('exchange')).toBe('NYS');
    await info.attach('canonical-request', { body: JSON.stringify({ market, mobile: isMobile, path: url.pathname, query: Object.fromEntries(url.searchParams) }), contentType: 'application/json' });
  });
}
