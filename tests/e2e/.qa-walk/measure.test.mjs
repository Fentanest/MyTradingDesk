import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { assess, requestLog, safeURL, validateTargets, TARGETS } from './measure.mjs';
const good = () => ({ code: '005930', clickAt: 1000, beforeGeneration: 2, visibility: [{ state: 'visible' }], errors: [],
  requests: [{ id: 1, path: '/api/markets/realtime/daily-candles/005930', query: { market: 'J', period: 'D' }, startedAt: 1010, responseAt: 1500, status: 200, state: 'finished' }],
  daily: { code: '005930', session: 'J', timeframe: 'D', phase: 'live', at: 1600, appliedAt: 1550, generation: 3, count: 401, selected: '005930', selectedSession: 'J', canvasVisible: true, empty: false },
  price: { code: '005930', axis: 'J', source: 'quote', value: 70000, text: '70,000', at: 1400, selected: '005930', selectedSession: 'J' } });
test('fresh same-context display passes, stale chart cannot pass on count or relabel alone', () => {
  assert.equal(assess(good(), 1).passed, true);
  const row = good(); row.daily.generation = row.beforeGeneration;
  assert.equal(assess(row, 1).passed, false);
  row.daily.generation++; row.daily.appliedAt = 1200;
  assert.equal(assess(row, 1).passed, false);
});
test('failed and unfinished requests are retained and rejected; recovery remains an error', () => {
  const page = new EventEmitter(); const log = requestLog(page);
  const req = { url: () => 'https://example.test/api/markets/realtime/daily-candles/005930?market=J&period=D', resourceType: () => 'fetch', timing: () => ({}), failure: () => ({ errorText: 'net::ERR_ABORTED' }) };
  page.emit('request', req); page.emit('requestfailed', req);
  page.emit('request', { ...req });
  assert.deepEqual(log.rows.map(r => r.state), ['failed', 'unfinished']);
  for (const state of ['failed', 'unfinished']) { const row = good(); row.requests[0].state = state; assert.equal(assess(row, 1).passed, false); }
  const row = good(); row.errors.push({ kind: 'chart_failed' }); assert.equal(assess(row, 5).passed, false);
});
test('zero requests, zero/short targets, hidden tabs and selection mismatches fail closed', () => {
  const row = good(); row.requests = []; assert.equal(assess(row, 5).passed, false);
  assert.throws(() => validateTargets([], 5)); assert.throws(() => validateTargets(TARGETS.slice(0, 4), 5));
  validateTargets(TARGETS, 5);
  const hidden = good(); hidden.visibility.push({ state: 'hidden' }); assert.equal(assess(hidden, 5).passed, false);
  const mismatch = good(); mismatch.daily.selected = '009150'; assert.equal(assess(mismatch, 5).passed, false);
});
test('request metadata keeps only allowed market query and redacts unrelated account URLs', () => {
  assert.deepEqual(safeURL('https://example.test/api/markets/realtime/minute-candles/005930?market=J&period=3m&window=today&token=secret'),
    { path: '/api/markets/realtime/minute-candles/005930', query: { market: 'J', period: '3m', window: 'today' } });
  assert.deepEqual(safeURL('https://example.test/api/account/123?token=secret'), { path: '/[redacted]', query: {} });
});
