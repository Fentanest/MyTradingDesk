import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import { searchResultNotice, searchWithPartialRetry } from './search-results';
import { searchDeskSymbols, mergeSearchResults } from './desk-symbols';

// One counterexample per adapter: nonempty partial followed by a failed refresh.
for (const market of ['kr', 'us'] as const) test(`${market} nonempty partial is published, retried once and retained on failure`, async () => {
  const original = globalThis.fetch;
  const paths: string[] = [];
  const shown: string[][] = [];
  globalThis.fetch = async input => {
    const url = new URL(String(input));
    paths.push(`${url.pathname}?market=${url.searchParams.get('market')}`);
    if (paths.length === 2) throw new Error('refresh offline');
    return new Response(JSON.stringify({ partial: true, items: [market === 'kr'
      ? { code: '000660', name: 'SK하이닉스', exchange: 'kospi' }
      : { symbol: 'IBM', name: 'IBM', exchange: 'NYS' }] }), { headers: { 'content-type': 'application/json' } });
  };
  try {
    const result = await searchDeskSymbols(market, 'test', 8, { onResult: r => shown.push(r.items.map(i => i.code)) });
    assert.deepEqual(paths, Array(2).fill(`/api/symbols/search?market=${market === 'us' ? 'us' : null}`));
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

test('us search keeps an NYSE listing (KO) from the single market=us route', async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async input => {
    const url = new URL(String(input));
    assert.equal(url.pathname, '/api/symbols/search');
    assert.equal(url.searchParams.get('market'), 'us');
    return new Response(JSON.stringify({ items: [{ symbol: 'KO', name: 'Coca-Cola', exchange: 'NYS' }] }), { headers: { 'content-type': 'application/json' } });
  };
  try {
    const result = await searchDeskSymbols('us', 'KO', 8);
    assert.deepEqual(result.items.map(i => [i.code, i.exchange]), [['KO', 'NYS']]);
  } finally { globalThis.fetch = original; }
});

test('us search with only an unconfirmed-venue row is partial with a warning, not "no result"', async () => {
  const original = globalThis.fetch;
  globalThis.fetch = async () => new Response(JSON.stringify({ items: [{ symbol: 'NET', name: '클라우드플레어', exchange: '' }] }), { headers: { 'content-type': 'application/json' } });
  try {
    const result = await searchDeskSymbols('us', '클라우드플레어', 8);
    assert.equal(result.items.length, 0);
    assert.equal(result.partial, true);
    assert.ok(result.warning && result.warning.includes('NET'));
  } finally { globalThis.fetch = original; }
});

test('us search preserves the GAP ticker and re-search guidance in the displayed warning', async (t) => {
  t.mock.method(globalThis, 'fetch', async () => Response.json({
    items: [{ symbol: 'GAP', name: 'Gap Inc.', exchange: '' }],
  }));
  const result = await searchDeskSymbols('us', 'GAP', 8);
  const warning = '거래소 미확인 종목(GAP 1건) — 티커로 검색해 주세요';
  assert.deepEqual(result.items, []);
  assert.equal(result.partial, true);
  assert.equal(result.warning, warning);
  assert.equal(searchResultNotice({ partial: true, warning: 'ls overseas symbol master loading' }),
    '일부 결과만 표시 · 종목 목록을 불러오는 중입니다');
  assert.equal(searchResultNotice({ partial: true, warning: 'upstream timeout' }),
    '조회 실패 · 일부 결과만 표시');
  assert.equal(searchResultNotice(result), warning);
});

test('catalog_uncollected partial does not schedule an identical retry', async () => {
  let calls = 0;
  const result = await searchWithPartialRetry(
    async () => ({ partial: true, partial_reason: 'catalog_uncollected', calls: ++calls }),
    {},
    async () => { throw new Error('retry must be skipped for catalog_uncollected'); },
  );
  assert.equal(calls, 1);
  assert.equal(result.partial_reason, 'catalog_uncollected');
});

test('kr desk search attaches the product_type filter and parses row badges', async (t) => {
  let url = '';
  t.mock.method(globalThis, 'fetch', async (input: RequestInfo | URL) => {
    url = String(input);
    return Response.json({
      partial: false,
      items: [{ code: '069500', name: 'KODEX 200', exchange: 'kospi', product_type: 'etf', product_label: 'ETF' }],
    });
  });
  const result = await searchDeskSymbols('kr', 'KODEX', 8, {}, 'etf_etn');
  assert.equal(new URL(url).searchParams.get('product_type'), 'etf,etn');
  assert.equal(result.items[0]?.productType, 'etf');
  assert.equal(result.items[0]?.productLabel, 'ETF');
});


test('kr desk search forwards the elw filter and parses ELW row badges', async (t) => {
  const urls: string[] = [];
  t.mock.method(globalThis, 'fetch', async (input: RequestInfo | URL) => {
    urls.push(String(input));
    return Response.json({
      partial: false,
      items: [{ code: '57JBHH', name: '삼성전자 콜 ELW', exchange: 'elw', product_type: 'elw', product_label: 'ELW' }],
    });
  });
  const result = await searchDeskSymbols('kr', '57JBHH', 8, {}, 'elw');
  assert.equal(new URL(urls[0]).searchParams.get('product_type'), 'elw');
  assert.equal(result.items[0]?.productType, 'elw');
  assert.equal(result.items[0]?.productLabel, 'ELW');
  // 필터를 생략하면 기존 경로 그대로 product_type 쿼리를 붙이지 않는다.
  await searchDeskSymbols('kr', '57JBHH', 8, {});
  assert.equal(new URL(urls[1]).searchParams.has('product_type'), false);
});
