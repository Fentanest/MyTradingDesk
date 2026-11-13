import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import { searchWithPartialRetry } from './search-results';
import { searchDeskSymbols, mergeSearchResults } from './desk-symbols';

// One counterexample per adapter: nonempty partial followed by a failed refresh.
for (const market of ['kr', 'us'] as const) test(`${market} nonempty partial is published, retried once and retained on failure`, async () => {
  const original = globalThis.fetch;
  let calls = 0;
  const shown: string[][] = [];
  globalThis.fetch = async input => {
    calls++;
    assert.match(String(input), market === 'kr' ? /\/symbols\/search\?/ : /\/symbols\/overseas\/search\?/);
    if (calls === 2) throw new Error('refresh offline');
    return new Response(JSON.stringify({ partial: true, items: [market === 'kr'
      ? { code: '000660', name: 'SK하이닉스', exchange: 'kospi' }
      : { symbol: 'IBM', name: 'IBM', exchange: 'NYS' }] }), { headers: { 'content-type': 'application/json' } });
  };
  try {
    const result = await searchDeskSymbols(market, 'test', 8, { onResult: r => shown.push(r.items.map(i => i.code)) });
    assert.equal(calls, 2);
    assert.equal(result.partial, true);
    assert.deepEqual(shown, [[market === 'kr' ? '000660' : 'IBM']]);
    assert.equal(result.items[0].exchange, market === 'kr' ? 'kospi' : 'NYS');
    assert.equal(mergeSearchResults([result, result]).length, 1);
  } finally { globalThis.fetch = original; }
});

test('partial retry replaces with success, stops after second partial, and drops cancelled responses', async () => {
  let calls = 0; const shown: number[] = [];
  const load = async () => ({ partial: ++calls < 3, count: calls });
  await searchWithPartialRetry(load, { onResult: r => shown.push(r.count) }, async () => {});
  assert.equal(calls, 2); assert.deepEqual(shown, [1, 2]);
  let cancelled = false;
  await searchWithPartialRetry(load, { isCancelled: () => cancelled, onResult: () => { cancelled = true; } }, async () => {});
  assert.equal(calls, 3);
  calls = 0; cancelled = false;
  await searchWithPartialRetry(load, { isCancelled: () => cancelled }, async () => { cancelled = true; });
  assert.equal(calls, 1);
});
