import "@/test-support/network-isolation";
import assert from 'node:assert/strict';
import test from 'node:test';
import { deskSummary } from './desk-summary';
import { DeskRetryButton } from './DeskPanels';
import { KR_PRESENTATION, US_PRESENTATION } from './presentation';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';

test('same normalized candle and company facts use the common summary with market format inputs', () => {
  const overlay = { candles: [{ time: 1, open: 10, high: 11, low: 9, close: 10, volume: 20 }], stockInfo: { financials: [], filings: [], reports: [], facts: [{ label: '시가총액', value: '100' }] } };
  for (const p of [KR_PRESENTATION, US_PRESENTATION]) {
    const result = deskSummary(overlay, 'D', p.price, p.qty);
    assert.equal(result.tiles?.[0].value, p.price(10));
    assert.deepEqual(result.hero?.rows, overlay.stockInfo.facts);
    assert.equal(deskSummary(overlay, 'D', p.price, p.qty, null, true).tiles?.[0].value, '―', 'closed authority cannot reuse an open-session tile');
  }
  assert.equal(renderToStaticMarkup(createElement(DeskRetryButton, { available: false, onRetry() {} })), '');
  assert.match(renderToStaticMarkup(createElement(DeskRetryButton, { available: true, onRetry() {} })), /다시 불러오기/);
});

test('last received OHLC and volume keep actual date in the same summary for both markets', () => {
  for (const p of [KR_PRESENTATION, US_PRESENTATION]) {
    const quote = {kind:'snapshot' as const, code:'fixture',price:129,change:7.8,changeRate:6.44,strength:null,tradeTime:'',ts:0,axis:null,tradingDate:'2026-11-11',source:'feed_snapshot',priceDate:'2026-11-11',quotedAt:1,observedAt:1,staleReason:'last_observation',durableAt:1,open:118,high:130,low:117,volume:0};
    const summary=deskSummary({tiles:[{label:'시가',value:'old'}]},'D',p.price,p.qty,quote,true);
    assert.deepEqual(summary.tiles?.map(t=>t.label),['시가 · 2026-11-11','고가 · 2026-11-11','저가 · 2026-11-11','거래량 · 2026-11-11']);
    assert.equal(summary.tiles?.[0].value,p.price(118));
    assert.equal(summary.tiles?.[3].value,p.qty(0));
    assert.equal(deskSummary({},'D',p.price,p.qty,{...quote,open:null},false).tiles?.[0].value,'―');
  }
});

test("S4b: provisional 일봉의 요약 타일은 거래량을 잠정으로 표기한다", () => {
  const overlay = { candles: [{ time: 1, open: 10, high: 11, low: 9, close: 10, volume: 20, provisional: true }] };
  const summary = deskSummary(overlay as never, 'D', KR_PRESENTATION.price, KR_PRESENTATION.qty);
  assert.equal(summary.tiles?.at(-1)?.label, '거래량 · 일봉 (잠정)');
  const settled = deskSummary(
    { candles: [{ time: 1, open: 10, high: 11, low: 9, close: 10, volume: 20 }] } as never,
    'D', KR_PRESENTATION.price, KR_PRESENTATION.qty,
  );
  assert.equal(settled.tiles?.at(-1)?.label, '거래량 · 일봉');
});

test("P3-3 market 가 주어지면 날짜 suffix 에 ET/KST 타임존 라벨을 일관되게 표시한다", () => {
  const quote = {kind:'snapshot' as const, code:'fixture',price:129,change:7.8,changeRate:6.44,strength:null,tradeTime:'',ts:0,axis:null,tradingDate:'2026-12-23',source:'feed_snapshot',priceDate:'2026-12-22',quotedAt:1,observedAt:1,staleReason:'last_observation',durableAt:1,open:118,high:130,low:117,volume:0};
  const us = deskSummary({}, 'D', US_PRESENTATION.price, US_PRESENTATION.qty, quote, true, 'us');
  assert.deepEqual(us.tiles?.map(t => t.label), [
    '시가 · 2026-12-22 ET', '고가 · 2026-12-22 ET', '저가 · 2026-12-22 ET', '거래량 · 2026-12-22 ET',
  ]);
  const krQuote = { ...quote, priceDate: '2026-12-23' };
  const kr = deskSummary({}, 'D', KR_PRESENTATION.price, KR_PRESENTATION.qty, krQuote, true, 'kr');
  assert.deepEqual(kr.tiles?.map(t => t.label), [
    '시가 · 2026-12-23 KST', '고가 · 2026-12-23 KST', '저가 · 2026-12-23 KST', '거래량 · 2026-12-23 KST',
  ]);
  // 6-인자 하위 호환: market 미전달 시 기존 라벨 유지.
  const legacy = deskSummary({}, 'D', KR_PRESENTATION.price, KR_PRESENTATION.qty, krQuote, true);
  assert.deepEqual(legacy.tiles?.map(t => t.label), [
    '시가 · 2026-12-23', '고가 · 2026-12-23', '저가 · 2026-12-23', '거래량 · 2026-12-23',
  ]);
});
