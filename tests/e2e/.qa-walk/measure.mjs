// W4a: read-only desk measurement. Never persist headers, bodies, cookies or login screens.
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { fileURLToPath } from 'node:url';

export const TARGETS = ['005930', '009150', '035420', '079550', '086520'];
const HERE = path.dirname(fileURLToPath(import.meta.url));
const sha = value => createHash('sha256').update(value).digest('hex');
export function safeURL(raw) {
  const u = new URL(raw);
  // Only market coordinates and immutable static bundle identifiers are retained.
  const allowed = /^\/(?:api\/(?:markets|domestic-stock\/quote)|trading\/api\/markets)(?:\/|$)/.test(u.pathname);
  const bundle = /^\/trading\/_next\/static\/[\w./-]+\.js$/.test(u.pathname);
  const query = {};
  if (allowed) for (const key of ['market', 'period', 'window', 'from', 'to', 'as_of', 'code', 'codes', 'symbol']) {
    const value = u.searchParams.get(key);
    if (value && value.length <= 512 && /^[\dA-Za-z_:.,+\-TZ]+$/.test(value)) query[key] = value;
  }
  return { path: allowed || bundle ? u.pathname : '/[redacted]', query };
}
export function validateTargets(codes, n) {
  if (![1, 5].includes(n) || codes.length !== n || new Set(codes).size !== n ||
      codes.some((code, index) => code !== TARGETS[index])) throw new Error('invalid_targets');
}
export function isDaily(r, code, clickAt) {
  return r.startedAt >= clickAt && r.path === `/api/markets/realtime/daily-candles/${code}` &&
    r.query.market === 'J' && r.query.period === 'D';
}
export function assess(row, n) {
  const reasons = [];
  const reqs = row.requests.filter(r => isDaily(r, row.code, row.clickAt));
  if (!reqs.length) reasons.push('zero_target_requests');
  if (reqs.some(r => r.state !== 'finished' || r.status !== 200)) reasons.push('failed_or_unfinished_request');
  if (!row.visibility.length || row.visibility.some(v => v.state !== 'visible')) reasons.push('hidden_or_unobserved');
  const d = row.daily;
  const response = reqs.find(r => r.state === 'finished' && r.status === 200 && d && r.responseAt <= d.appliedAt);
  if (!d || d.code !== row.code || d.session !== 'J' || d.timeframe !== 'D' || d.phase !== 'live' ||
      d.count <= 0 || d.generation <= row.beforeGeneration || d.at < row.clickAt || !response ||
      d.selected !== row.code || d.selectedSession !== 'J' || !d.canvasVisible || d.empty) reasons.push('unbound_or_stale_chart');
  if (!d || d.at - row.clickAt > (n === 1 ? 3000 : 40000)) reasons.push('daily_deadline');
  const p = row.price;
  if (!p || p.code !== row.code || p.axis !== 'J' || !p.source || p.source === 'watchlist' ||
      !(p.value > 0) || p.selected !== row.code || p.selectedSession !== 'J' || p.at < row.clickAt ||
      Number(p.text.replace(/[^\d.]/g, '')) !== p.value) reasons.push('unbound_price');
  if (n === 1 && (!p || p.at - row.clickAt > 3000)) reasons.push('price_deadline');
  if (row.errors.length) reasons.push('observed_error');
  if (row.final && (!row.final.price || row.final.price.code !== row.code || row.final.price.axis !== 'J' || !(row.final.price.value > 0))) reasons.push('final_price_failed');
  if (row.final && (row.final.applied?.phase !== 'live' || row.final.applied?.selected !== row.code || row.final.applied?.session !== 'J' || row.final.applied?.selectedSession !== 'J' || row.final.applied?.count <= 0 || row.final.applied?.empty)) reasons.push('final_display_failed');
  return { passed: reasons.length === 0, reasons, dailyMs: d ? d.at - row.clickAt : null,
    priceMs: p ? p.at - row.clickAt : null, targetRequests: reqs.length };
}

let nextRequestId = 0;
export function requestLog(page) {
  const rows = []; const byRequest = new Map(); const pending = [];
  page.on('request', r => {
    const safe = safeURL(r.url());
    const row = { id: ++nextRequestId, ...safe, type: r.resourceType(), startedAt: Date.now(), state: 'unfinished' };
    byRequest.set(r, row); rows.push(row);
  });
  page.on('response', response => {
    const row = byRequest.get(response.request());
    if (!row) return;
    row.responseAt = Date.now(); row.status = response.status();
    if (row.status === 200 && row.path.includes('/daily-candles/') && row.query.market === 'J' && row.query.period === 'D') {
      void page.evaluate(record => {
        const state = window.__wtsMeasurement;
        if (state?.clickAt && record.startedAt >= state.clickAt && record.path.endsWith('/' + state.target)) state.responseAt ??= record.responseAt;
      }, { path: row.path, startedAt: row.startedAt, responseAt: row.responseAt }).catch(() => {});
    }
    if (row.type === 'eventsource' && row.status === 200) row.state = 'sse_open';
  });
  page.on('requestfinished', r => {
    const row = byRequest.get(r); if (!row) return;
    row.state = 'finished'; row.finishedAt = Date.now(); row.timing = r.timing();
    if (/\/(daily|minute)-candles\/\d{6}$/.test(row.path)) pending.push((async () => {
      try {
        const payload = await (await r.response()).json();
        row.facts = {};
        for (const key of ['source', 'venue', 'period', 'as_of', 'trading_date', 'cache_health', 'cache_verified', 'provider_calls']) {
          if (['string', 'number', 'boolean'].includes(typeof payload[key])) row.facts[key] = payload[key];
        }
        if (payload.window) row.facts.window = Object.fromEntries(['start_ts', 'end_ts', 'coverage', 'status'].filter(key => ['string', 'number'].includes(typeof payload.window[key])).map(key => [key, payload.window[key]]));
        row.facts.candleCount = Array.isArray(payload.candles) ? payload.candles.length : null;
      } catch { row.facts = { state: 'unavailable' }; }
    })());
  });
  page.on('requestfailed', r => {
    const row = byRequest.get(r); if (!row) return;
    row.state = 'failed'; row.finishedAt = Date.now(); row.timing = r.timing();
    row.failure = r.failure()?.errorText === 'net::ERR_ABORTED' ? 'aborted' : 'transport_error';
  });
  page.on('websocket', socket => {
    const row = { id: ++nextRequestId, ...safeURL(socket.url()), type: 'websocket', startedAt: Date.now(), state: 'socket_open' };
    rows.push(row);
    socket.on('socketerror', () => { row.state = 'failed'; row.finishedAt = Date.now(); });
    socket.on('close', () => { if (row.state !== 'failed') row.state = 'socket_closed'; row.finishedAt = Date.now(); });
  });
  // CDP records negotiated protocol, including pending SSE, without any header logging.
  return { rows, byRequest, pending };
}
// Runs in the page: observe real DOM/paint. It never patches visibility or app requests.
export function installObserver() {
  const readJSON = (el, attr) => { try { return JSON.parse(el?.getAttribute(attr) ?? 'null'); } catch { return null; } };
  const snapshot = () => {
    const meta = document.querySelector('[data-desk-selected-code]');
    const chart = document.querySelector('[data-desk-chart-code]');
    const canvas = document.querySelector('[data-desk-candles-applied]');
    const price = document.querySelector('[data-desk-price-evidence]');
    const applied = readJSON(canvas, 'data-desk-candles-applied');
    const box = canvas?.getBoundingClientRect();
    const context = { selected: meta?.getAttribute('data-desk-selected-code'), selectedSession: meta?.getAttribute('data-desk-selected-session') };
    return { applied: applied && { ...applied, ...context, at: Date.now(), appliedAt: applied.at,
      canvasVisible: !!box && box.width > 0 && box.height > 0 && !!canvas.querySelector('canvas'),
      empty: !!chart?.querySelector('[data-desk-chart-empty]') },
      price: price && { ...readJSON(price, 'data-desk-price-evidence'), ...context, text: price.textContent, at: Date.now() },
      generation: applied?.generation ?? 0 };
  };
  window.__wtsMeasurement = { clickAt: null, responseAt: null, beforeGeneration: 0, daily: null, price: null, errors: [], visibility: [], snapshot };
  const state = window.__wtsMeasurement;
  const visibility = () => state.visibility.push({ at: Date.now(), state: document.visibilityState, focused: document.hasFocus() });
  document.addEventListener('visibilitychange', visibility); visibility();
  // Capturing records actual dispatched selection, excluding Playwright actionability delay.
  document.addEventListener('click', event => {
    const button = event.target.closest?.('button[data-desk-symbol]');
    if (!button || button.getAttribute('data-desk-symbol') !== state.target) return;
    state.clickAt = Date.now(); state.beforeGeneration = snapshot().generation;
    state.daily = null; state.price = null; state.responseAt = null; state.errors = []; state.visibility = []; visibility();
  }, true);
  function sample() {
    if (state.clickAt) {
      const s = snapshot(); const a = s.applied; const p = s.price;
      if (!state.daily && a?.code === state.target && a.session === 'J' && a.timeframe === 'D' && a.phase === 'live' &&
          a.generation > state.beforeGeneration && a.appliedAt >= state.clickAt && state.responseAt && a.appliedAt >= state.responseAt &&
          a.selected === state.target && a.selectedSession === 'J' && a.count > 0 && a.canvasVisible && !a.empty) state.daily = a;
      if (!state.price && p?.code === state.target && p.axis === 'J' && p.value > 0 && p.source && p.source !== 'watchlist' &&
          p.selected === state.target && p.selectedSession === 'J' && Number(p.text.replace(/[^\d.]/g, '')) === p.value) state.price = p;
      const priceNode = document.querySelector('[data-desk-current-price]');
      if (priceNode?.nextElementSibling?.textContent === '시세 조회 실패' && !state.errors.some(e => e.kind === 'quote_failed')) state.errors.push({ at: Date.now(), kind: 'quote_failed' });
      if (a?.phase === 'failed' && !state.errors.some(e => e.kind === 'chart_failed')) state.errors.push({ at: Date.now(), kind: 'chart_failed' });
    }
    requestAnimationFrame(sample);
  }
  requestAnimationFrame(sample);
}

async function protocolLog(context, page, log) {
  const cdp = await context.newCDPSession(page); const ids = new Map();
  await cdp.send('Network.enable');
  cdp.on('Network.requestWillBeSent', e => {
    const safe = safeURL(e.request.url);
    const row = [...log.rows].reverse().find(r => !r.cdpId && r.path === safe.path && JSON.stringify(r.query) === JSON.stringify(safe.query));
    if (row) { row.cdpId = e.requestId; ids.set(e.requestId, row); }
  });
  cdp.on('Network.responseReceived', e => {
    const row = ids.get(e.requestId); if (row) row.protocol = e.response.protocol;
  });
}
async function settle(page, rows) {
  // This only proves browser finite requests settled; server page/lease drain needs external evidence.
  const end = Date.now() + 40000; let quietSince = null;
  while (Date.now() < end) {
    const pending = rows.filter(r => r.state === 'unfinished' && !['eventsource', 'websocket'].includes(r.type));
    if (!pending.length) { quietSince ??= Date.now(); if (Date.now() - quietSince >= 1000) return { browserSettled: true, at: Date.now(), serverDrain: 'unknown' }; }
    else quietSince = null;
    await page.waitForTimeout(100);
  }
  return { browserSettled: false, at: Date.now(), serverDrain: 'unknown' };
}
function hostLoad() {
  const pressure = {};
  for (const name of ['cpu', 'io']) { try { pressure[name] = readFileSync(`/proc/pressure/${name}`, 'utf8'); } catch { pressure[name] = 'unknown'; } }
  return { at: Date.now(), loadAverage: os.loadavg(), cpu: os.cpus().map(c => c.times), pressure, scope: 'measurement_host_only' };
}
export async function run(n, prefix) {
  validateTargets(TARGETS.slice(0, n), n);
  const out = process.env.WTS_OUT;
  if (!out || !path.isAbsolute(out)) throw new Error('absolute_WTS_OUT_required');
  mkdirSync(path.join(out, 'shots'), { recursive: true, mode: 0o700 });
  const result = { schema: 'wts-entry-v2', startedAt: Date.now(), concurrency: n, targets: TARGETS.slice(0, n),
    conditions: { session: 'J', period: 'D', tab: 'chart', viewport: { width: 1440, height: 900 }, observationMs: 40000,
      defaultPolicy: 'initial symbol, or 000660 when initial equals target; finite browser requests settle, server drain separately verified',
      cache: 'unknown', appQueue: 'unknown', proxyNext: 'unknown', corePageCoordinates: 'unknown', physicalSends: 'unknown' },
    toolHashes: Object.fromEntries(['walk.mjs', 'trace1.mjs', 'measure.mjs'].map(f => [f, sha(readFileSync(path.join(HERE, f)))])),
    productSHA: process.env.WTS_PRODUCT_SHA ?? 'unknown', imageRevision: process.env.WTS_IMAGE_REVISION ?? 'unknown',
    externalEvidence: process.env.WTS_EVIDENCE_REF ?? 'unknown', loadBefore: hostLoad(), rows: [], acquisition: 'incomplete' };
  let browser;
  try {
    const { chromium } = await import('playwright');
    const { createRequire } = await import('node:module');
    const require = createRequire(import.meta.url);
    result.playwright = require('playwright/package.json').version;
    const base = new URL(process.env.WTS_BASE ?? 'https://10.20.10.229:8443');
    if (base.username || base.password || base.search || base.hash || base.pathname !== '/') throw new Error('invalid_origin');
    result.origin = base.origin;
    browser = await chromium.launch({ headless: process.env.WTS_HEADED !== '1' });
    result.browser = browser.version();
    const setup = await Promise.allSettled(TARGETS.slice(0, n).map(async code => {
      const context = await browser.newContext({ ignoreHTTPSErrors: true, viewport: result.conditions.viewport });
      const login = await context.newPage();
      await login.goto(`${base.origin}/login`);
      // Secret only enters the local login form. No storageState/HAR/trace serialization.
      const secret = process.env.WTS_TOKEN_FILE ?? '/home/better0101/projects/mytradingdesk/mytradingdesk/data/secrets/api-gateway/operator-token';
      await login.fill('#password', readFileSync(secret, 'utf8').trim());
      await login.click('#submit');
      await login.waitForURL(u => !u.pathname.startsWith('/login'), { timeout: 20000 });
      await login.close();
      const page = await context.newPage(); const log = requestLog(page);
      const row = { code, initial: null, settled: null, requests: log.rows, visibility: [], errors: [], clickAt: null };
      result.rows.push(row); // Preserve pre-click traffic even if setup later fails.
      await protocolLog(context, page, log);
      await page.addInitScript(installObserver);
      await page.goto(`${base.origin}/trading/markets`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('button[data-desk-symbol]', { timeout: 30000 });
      await page.getByRole('button', { name: '정규장', exact: true }).click();
      const initial = await page.locator('[data-desk-selected-code]').getAttribute('data-desk-selected-code');
      if (initial === code) await page.locator('button[data-desk-symbol="000660"]').click();
      const settled = await settle(page, log.rows);
      await page.locator(`button[data-desk-symbol="${code}"]`).waitFor();
      Object.assign(row, { settled, initial });
      return { context, page, row, log };
    }));
    if (setup.some(x => x.status !== 'fulfilled')) throw new Error('setup_failed');
    const contexts = setup.map(x => x.value);
    // Five independent contexts/pages remain alive. No forced visibility override.
    await Promise.all(contexts.map(async ({ page, row }) => {
      await page.evaluate(code => { window.__wtsMeasurement.target = code; }, row.code);
    }));
    const monitor = contexts.map(async ({ page, row, log }) => {
      await page.locator(`button[data-desk-symbol="${row.code}"]`).click();
      // Full window records failures/recovery and unfinished requests after first draw.
      await page.waitForTimeout(40000);
      const state = await page.evaluate(() => {
        const { snapshot, ...data } = window.__wtsMeasurement;
        return { ...data, final: snapshot(), endedAt: Date.now(), visibilityState: document.visibilityState };
      });
      Object.assign(row, state);
      row.resources = await page.evaluate(() => performance.getEntriesByType('resource').map(r => ({
        name: r.name, startTime: r.startTime, fetchStart: r.fetchStart, domainLookupStart: r.domainLookupStart,
        domainLookupEnd: r.domainLookupEnd, connectStart: r.connectStart, connectEnd: r.connectEnd,
        requestStart: r.requestStart, responseStart: r.responseStart, responseEnd: r.responseEnd, nextHopProtocol: r.nextHopProtocol,
      })));
      row.resources = row.resources.map(({ name, ...timing }) => ({ ...safeURL(name), ...timing }));
      await Promise.all(log.pending);
      for (const [request, record] of log.byRequest) if (!record.timing) record.timing = request.timing();
      row.assessment = assess(row, n);
      await page.screenshot({ path: path.join(out, 'shots', `${prefix}-${row.code}.png`) });
    });
    const completed = await Promise.allSettled(monitor);
    if (completed.some(x => x.status !== 'fulfilled')) throw new Error('measurement_interrupted');
    result.clickSpreadMs = Math.max(...result.rows.map(r => r.clickAt)) - Math.min(...result.rows.map(r => r.clickAt));
    result.bundlePaths = [...new Set(result.rows.flatMap(r => r.requests.filter(x => x.path.includes('/_next/static/')).map(x => x.path)))].sort();
    result.bundleIdentity = result.bundlePaths.length ? sha(JSON.stringify(result.bundlePaths)) : 'unknown';
    result.acquisition = result.rows.length === n ? 'complete' : 'incomplete';
    result.passed = result.acquisition === 'complete' && result.rows.every(r => r.settled.browserSettled && r.assessment.passed);
  } catch {
    // Playwright exceptions may include filled locator contents or URLs; never persist them.
    result.error = 'setup_or_measurement_failed'; result.passed = false;
  } finally {
    result.loadAfter = hostLoad(); result.endedAt = Date.now();
    result.comparisonReady = false; // W4b must bind server drain, cache/load and source/image evidence.
    if (browser) await browser.close();
    writeFileSync(path.join(out, `${prefix}-result.json`), JSON.stringify(result, null, 2), { mode: 0o600 });
  }
  if (!result.passed) process.exitCode = 1;
  return result;
}
