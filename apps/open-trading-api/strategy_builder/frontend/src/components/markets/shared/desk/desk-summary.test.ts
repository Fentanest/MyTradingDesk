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
