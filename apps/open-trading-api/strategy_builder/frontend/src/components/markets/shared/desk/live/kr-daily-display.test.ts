import assert from "node:assert/strict";
import test from "node:test";
import { krDailyDisplay } from "./kr-daily-display";
import { deskFormingRender } from "./forming-render";
import type { DeskCandle } from "../types";

const official: DeskCandle = {time:1790899200,open:70000,high:71000,low:69000,close:70500,volume:11501250,
  dailyDisplay:{regular_volume:11236638,after_high:72000,after_low:68000,after_close:71500,reason:""}};

test("U9 toggle preserves official input and never adds after volume twice", () => {
  const regular=krDailyDisplay([official],"regular")[0];
  const after=krDailyDisplay([official],"after")[0];
  assert.equal(regular.volume,11236638);assert.equal(regular.close,70500);
  assert.equal(after.volume,11501250);assert.equal(after.high,72000);assert.equal(after.low,68000);assert.equal(after.close,71500);
  assert.equal(official.close,70500);assert.equal(official.volume,11501250);
  const period={...official,dailyDisplay:undefined};
  assert.deepEqual(krDailyDisplay([period],"after"),[period]);
});
test("missing after volume draws histogram whitespace with a separate total reference", () => {
  const missing={...official,dailyDisplay:{regular_volume:null,after_high:null,after_low:null,after_close:null,reason:"provider_query_failed"}};
  const rows=krDailyDisplay([missing],"regular");
  assert.equal(rows[0].volumeUnavailable,true);assert.equal(rows[0].totalVolumeReference,11501250);
  const render=deskFormingRender({rows,timeframe:"D",theme:"light",market:"kr",forming:null});
  assert.equal(render.candles.length,1);assert.equal(Object.hasOwn(render.volumes[0],"value"),false);
});
