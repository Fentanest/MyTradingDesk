import "@/test-support/network-isolation";
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { DESIGN_TOKENS, MARKET_DIRECTION, candleSeriesOptions } from '../../../../generated/frontend-shared/design/tokens';

const css = readFileSync('../../frontend-shared/src/design/tokens.css', 'utf8');

test('small info rules connect direction classes and badges to text variants in source and generated CSS', () => {
  const paths = ['../../frontend-shared/src/design/primitives.css', 'src/generated/frontend-shared/design/primitives.css'];
  const directions = ['up', 'down'];
  assert.deepEqual(paths.map(path => {
    const primitives = readFileSync(path, 'utf8');
    return directions.map(direction => primitives.match(new RegExp(
      `\\.ds-direction-info\\.ds-${direction},\\s*\\.ds-direction-info\\.ds-badge--${direction}\\s*\\{\\s*color:\\s*var\\((--ds-[a-z-]+)\\);\\s*\\}`,
    ))?.[1]);
  }), paths.map(() => directions.map(direction => `--ds-${direction}-text`)));
});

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

test('small info foreground meets 4.5:1 while common CSS and chart palettes retain original colors', () => {
  let index = 0;
  for (const theme of ['light', 'dark'] as const) for (const market of ['kr', 'us'] as const) {
    const block = blocks[index++], tokens = DESIGN_TOKENS[theme];
    for (const direction of ['up', 'down'] as const) {
      const hex = block.match(new RegExp(`--ds-${direction}:\\s*(#[a-f0-9]+);`))![1];
      assert.equal(hex, MARKET_DIRECTION[market][theme][direction]);
      if (market === 'kr') assert.equal(hex, tokens[direction]);
      const expected = { kr: {light: {up:0xef4444,down:0x3b82f6},dark:{up:0xff6b6b,down:0x63a4ff}}, us:{light:{up:0x0f8f6f,down:0xd92b3a},dark:{up:0x26c281,down:0xff5a65}} };
      assert.equal(hex, `#${expected[market][theme][direction].toString(16).padStart(6, '0')}`);
      assert.equal(candleSeriesOptions(theme, market)[direction === 'up' ? 'upColor' : 'downColor'], hex);
      const foreground = rgb(block.match(new RegExp(`--ds-${direction}-text:\\s*(#[a-f0-9]+);`))![1]);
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
