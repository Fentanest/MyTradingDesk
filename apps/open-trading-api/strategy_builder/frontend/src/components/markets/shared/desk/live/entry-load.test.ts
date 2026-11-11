import { domainScopeSession, KR_RULES, US_RULES } from "./market-rules";
import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { acceptDeskEntryDisplay, deskEntryReady, newDeskEntry, settleDeskEntry } from './entry-load';
import { DeskPeerPanel } from '../DeskPanels';
import { DeskFlowPanel } from '../DeskFlowPanel';
import { KR_PRESENTATION } from '../presentation';
import { krDeskLiveAdapter } from './kr';
import { TodayResponseFence } from './today-intraday';
import { responseStillCurrent } from './chart-check';
import { DESK_HTTP_TIMEOUT_MS, deskDomainTimeoutMs, withDeskRequestTimeout } from './request-timeout';
import { errorMessage, type DeskLiveOverlay } from './types';
const source = readFileSync(new URL('./useDeskLiveData.ts', import.meta.url), 'utf8');
const flush = () => new Promise<void>(resolve => setImmediate(resolve));

for (const market of ['kr', 'us']) test(`${market} entry waits for same-generation display; empty/failure terminates independently`, () => {
  let entry = newDeskEntry('kr:005930:J:D', 1, '005930', 'J', 'D');
  entry = settleDeskEntry(entry, 'candles', { overlay: { candles: [{ time: 1, open: 1, high: 1, low: 1, close: 1, volume: 1 }] } }, 100);
  entry = settleDeskEntry(entry, 'quote', { overlay: { watchlist: [{ code: '005930', name: '', price: 10, rate: 0 }] } });
  assert.equal(deskEntryReady(entry), false, 'HTTP completion is not display adoption');
  assert.equal(acceptDeskEntryDisplay(entry, 'old generation', 'chart', { code: '005930', session: 'J', timeframe: 'D', at: 101, count: 1 }), entry);
  assert.equal(acceptDeskEntryDisplay(entry, entry.key, 'quote', { code: '005930', axis: 'NX', value: 10 }), entry);
  entry = acceptDeskEntryDisplay(entry, entry.key, 'chart', { code: '005930', session: 'J', timeframe: 'D', at: 101, count: 1 });
  assert.equal(deskEntryReady(entry), false);
  entry = acceptDeskEntryDisplay(entry, entry.key, 'quote', { code: '005930', axis: 'J', value: 10 });
  assert.equal(deskEntryReady(entry), true);
  const next = newDeskEntry('kr:000660:NX:3m', 2, '000660', 'NX', '3m');
  assert.equal(deskEntryReady(next), false);
  assert.equal(deskEntryReady(settleDeskEntry(settleDeskEntry(next, 'candles', { overlay: { candles: [] } }), 'quote')), true);



});

test('flow cancellation reaches HTTP and prevents follow-up requests', async () => {
  const original = globalThis.fetch; const controller = new AbortController(); let requests = 0; let observed: AbortSignal | null | undefined;
  globalThis.fetch = async (_input, init) => {
    requests++; observed = init?.signal;
    return await new Promise<Response>((_resolve, reject) => init?.signal?.addEventListener('abort', () => reject(Object.assign(new Error('cancelled'), { name: 'AbortError' })), { once: true }));
  };
  try {
    const request = krDeskLiveAdapter.fetchFlow!({ code: '009150', session: 'J', timeframe: 'D', signal: controller.signal });
    await flush(); controller.abort(); await assert.rejects(request);
    assert.equal(observed?.aborted, true); assert.equal(requests, 1);
  } finally { globalThis.fetch = original; }
});

test('peer and flow consumers distinguish unrequested, loading, empty and failed', () => {
  const peer = (phase: 'idle' | 'pending' | 'live' | 'failed') => renderToStaticMarkup(createElement(DeskPeerPanel, { presentation: KR_PRESENTATION, rows: [], status: { phase, reason: phase === 'pending' ? '조회 중' : undefined } }));
  assert.match(peer('idle'), /미조회/); assert.doesNotMatch(peer('idle'), /조회 실패/);
  assert.match(peer('pending'), /조회 중/); assert.match(peer('live'), /자료 없음/); assert.match(peer('failed'), /조회 실패/);
  const flow = renderToStaticMarkup(createElement(DeskFlowPanel, { data: {}, presentation: KR_PRESENTATION, theme: 'light', status: { phase: 'empty' }, resizable: false }));
  assert.match(flow, /자료 없음/);
});
