import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { DESIGN_TOKENS, MARKET_DIRECTION } from '../../../../generated/frontend-shared/design/tokens';

const css = readFileSync('../../frontend-shared/src/design/tokens.css', 'utf8');
const blocks = [
  css.match(/:root\s*\{([\s\S]*?)\n\}/)![1],
  css.match(/\[data-market="us"\]\s*\{([\s\S]*?)\n\}/)![1],
  css.match(/\[data-theme="dark"\]\s*\{([\s\S]*?)\n\}/)![1],
  css.match(/\[data-market="us"\]\[data-theme="dark"\]\s*\{([\s\S]*?)\n\}/)![1],
];
const rgb = (hex: string) => [1, 3, 5].map(i => parseInt(hex.slice(i, i+2), 16));
function luminance(rgb: number[]) {
  return rgb.map(v => v/255).map(v => v <= .04045 ? v/12.92 : ((v+.055)/1.055)**2.4)
    .reduce((sum, v, i) => sum+v*[.2126, .7152, .0722][i], 0);
}
function contrast(a: number[], b: number[]) {
  const values = [luminance(a), luminance(b)].sort((a,b) => a-b);
  return (values[1]+.05)/(values[0]+.05);
}

test('small direction text and badges meet 4.5:1 on shared surfaces; CSS and chart palettes agree', () => {
  let index = 0;
  for (const theme of ['light', 'dark'] as const) for (const market of ['kr', 'us'] as const) {
    const block = blocks[index++], tokens = DESIGN_TOKENS[theme];
    for (const direction of ['up', 'down'] as const) {
      const hex = block.match(new RegExp(`--ds-${direction}:\\s*(#[a-f0-9]+);`))![1];
      assert.equal(hex, MARKET_DIRECTION[market][theme][direction]);
      if (market === 'kr') assert.equal(hex, tokens[direction]);
      const foreground = rgb(hex);
      const tint = block.match(new RegExp(`--ds-${direction}-soft:\\s*rgba\\(([^)]+)\\)`))![1].split(',').map(Number);
      for (const surface of [tokens.surface, tokens.canvas, tokens.surfaceSunken]) {
        const background = rgb(surface);
        const badge = background.map((v,i) => tint[i]*tint[3]+v*(1-tint[3]));
        assert.ok(contrast(foreground, background) >= 4.5, `${market}/${theme}/${direction} on ${surface}`);
        assert.ok(contrast(foreground, badge) >= 4.5, `${market}/${theme}/${direction} badge on ${surface}`);
      }
    }
  }
});
