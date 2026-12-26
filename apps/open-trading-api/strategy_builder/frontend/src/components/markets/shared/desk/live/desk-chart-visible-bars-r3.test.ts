import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  deskVisibleBarCount,
  deskVisibleBarsAfterRange,
  planDeskVisibleBarsApplication,
  resetDeskVisibleBarsOnContextChange,
  resolveDeskVisibleBarsCommit,
  type DeskVisibleBarsState,
} from "./forming-render";
import { planFirstChartWindow } from "./chart-request";

type Draw = {
  state: DeskVisibleBarsState;
  input: number;
  range: { from: number; to: number } | null;
  fitContent: boolean;
};

function draw(
  state: DeskVisibleBarsState,
  total: number,
  timeframe: string,
  args: { sameContext: boolean; arriving: boolean },
): Draw {
  state = resetDeskVisibleBarsOnContextChange(state, args.sameContext);
  const firstMinuteWindow = !state.explicit && timeframe.endsWith("m") && total > 0 && args.arriving
    ? planFirstChartWindow({ timeframe, width: 1440 }).visibleBars
    : null;
  if (firstMinuteWindow != null) state = { ...state, bars: firstMinuteWindow };
  const plan = planDeskVisibleBarsApplication(state, total);
  if (plan.range == null) {
    state = deskVisibleBarsAfterRange(state, total);
    return { state, input: total, range: null, fitContent: true };
  }
  const observed = deskVisibleBarCount(plan.range, total) ?? total;
  state = deskVisibleBarsAfterRange(state, observed);
  return { state, input: observed, range: plan.range, fitContent: false };
}

test("R3-1: daily 401 → 15m 8 bars → daily 401 restores the full daily range", () => {
  const state: DeskVisibleBarsState = { bars: null, explicit: false };
  const daily = draw(state, 401, "D", { sameContext: false, arriving: true });
  assert.deepEqual(daily.state, { bars: null, explicit: false });
  assert.equal(daily.fitContent, true);
  assert.equal(daily.range, null);
  assert.equal(daily.input, 401);

  const fifteen = draw(daily.state, 8, "15m", { sameContext: false, arriving: true });
  assert.equal(fifteen.state.explicit, false);
  assert.notEqual(fifteen.state.bars, 8, "an automatic short series must not pin its 8-bar count");
  assert.equal(fifteen.state.bars, 240, "the automatic first window stays the planned 240 bars");
  assert.equal(fifteen.fitContent, true);
  assert.equal(fifteen.input, 8, "the input still shows the visible bar count");

  const backDaily = draw(fifteen.state, 401, "D", { sameContext: false, arriving: true });
  assert.deepEqual(backDaily.state, { bars: null, explicit: false }, "context switch clears the pinned count");
  assert.equal(backDaily.range, null);
  assert.equal(backDaily.fitContent, true);
  assert.equal(backDaily.input, 401);
});

test("R3-1: daily 995 → 60m 2 bars → weekly/monthly/yearly restore 995", () => {
  let state: DeskVisibleBarsState = { bars: null, explicit: false };
  const daily = draw(state, 995, "D", { sameContext: false, arriving: true });
  assert.equal(daily.fitContent, true);
  assert.equal(daily.input, 995);

  const sixty = draw(daily.state, 2, "60m", { sameContext: false, arriving: true });
  assert.equal(sixty.state.explicit, false);
  assert.notEqual(sixty.state.bars, 2, "a 2-bar minute series must not poison the next daily/weekly view");
  assert.equal(sixty.fitContent, true);
  assert.equal(sixty.input, 2);
  assert.equal(sixty.range, null);

  state = sixty.state;
  for (const timeframe of ["W", "M", "Y"] as const) {
    const restored = draw(state, 995, timeframe, { sameContext: false, arriving: true });
    assert.deepEqual(restored.state, { bars: null, explicit: false }, timeframe);
    assert.equal(restored.range, null, timeframe);
    assert.equal(restored.fitContent, true, timeframe);
    assert.equal(restored.input, 995, timeframe);
    state = restored.state;
  }
});

test("R3-1: a transient short overlay in the same timeframe restores 401 when 401 bars arrive", () => {
  let state: DeskVisibleBarsState = { bars: null, explicit: false };
  const initial = draw(state, 401, "D", { sameContext: false, arriving: true });
  state = initial.state;

  const shortOverlay = draw(state, 2, "D", { sameContext: true, arriving: false });
  assert.deepEqual(shortOverlay.state, { bars: null, explicit: false });
  assert.equal(shortOverlay.fitContent, true);
  assert.equal(shortOverlay.range, null);
  assert.equal(shortOverlay.input, 2);

  const restored = draw(shortOverlay.state, 401, "D", { sameContext: true, arriving: false });
  assert.deepEqual(restored.state, { bars: null, explicit: false });
  assert.equal(restored.range, null, "401 bars are not squeezed into an automatic 2-bar window");
  assert.equal(restored.fitContent, true);
  assert.equal(restored.input, 401);
});

test("R3-1: a manual 50-bar choice stays explicit across same-timeframe updates", () => {
  let state: DeskVisibleBarsState = { bars: null, explicit: false };
  const initial = draw(state, 401, "D", { sameContext: false, arriving: true });
  state = initial.state;

  const committed = resolveDeskVisibleBarsCommit(state, "50", 401);
  assert.deepEqual(committed, { state: { bars: 50, explicit: true }, display: "50", apply: true });
  state = committed.state;
  const applied = draw(state, 401, "D", { sameContext: true, arriving: false });
  state = applied.state;
  assert.deepEqual(applied.range, { from: 351, to: 400 });
  assert.equal(applied.fitContent, false);
  assert.equal(applied.input, 50);
  assert.deepEqual(state, { bars: 50, explicit: true });

  // Same timeframe refresh with more data re-applies the user's 50 bars at the right edge.
  const refreshed = draw(state, 995, "D", { sameContext: true, arriving: false });
  assert.deepEqual(refreshed.state, { bars: 50, explicit: true });
  assert.deepEqual(refreshed.range, { from: 945, to: 994 });
  assert.equal(refreshed.input, 50);
});

test("R3-1: manual zoom keeps explicit range sync; empty commit returns to auto fit; invalid commit restores display", () => {
  let state: DeskVisibleBarsState = { bars: null, explicit: false };
  const fifteen = draw(state, 8, "15m", { sameContext: false, arriving: true });
  // Wheel/drag marks the user's view explicit before the range callback updates the count.
  state = deskVisibleBarsAfterRange({ ...fifteen.state, explicit: true }, 6);
  assert.deepEqual(state, { bars: 6, explicit: true });
  const manualZoom = draw(state, 300, "15m", { sameContext: true, arriving: false });
  assert.deepEqual(manualZoom.range, { from: 294, to: 299 });
  assert.deepEqual(manualZoom.state, { bars: 6, explicit: true });

  const user50 = resolveDeskVisibleBarsCommit({ bars: 50, explicit: true }, "50", 401);
  assert.equal(user50.apply, true);
  const cleared = resolveDeskVisibleBarsCommit(user50.state, "   ", 401);
  assert.deepEqual(cleared, { state: { bars: null, explicit: false }, display: null, apply: true });
  const auto = draw(cleared.state, 401, "D", { sameContext: true, arriving: false });
  assert.equal(auto.fitContent, true);
  assert.equal(auto.range, null);
  assert.equal(auto.input, 401);

  assert.deepEqual(
    resolveDeskVisibleBarsCommit({ bars: 50, explicit: true }, "3", 401),
    { state: { bars: 50, explicit: true }, display: "50", apply: false },
  );
  assert.deepEqual(
    resolveDeskVisibleBarsCommit({ bars: 50, explicit: true }, "abc", 401),
    { state: { bars: 50, explicit: true }, display: "50", apply: false },
  );
  assert.deepEqual(
    resolveDeskVisibleBarsCommit({ bars: null, explicit: false }, "2", 401),
    { state: { bars: null, explicit: false }, display: "401", apply: false },
    "an invalid automatic commit restores the currently visible bar count",
  );
  assert.deepEqual(
    resolveDeskVisibleBarsCommit({ bars: 240, explicit: false }, "2", 8),
    { state: { bars: 240, explicit: false }, display: "8", apply: false },
    "a short automatic minute series restores its visible 8 bars, not the 240-bar first window",
  );
  assert.deepEqual(
    resolveDeskVisibleBarsCommit({ bars: null, explicit: false }, "2", 0),
    { state: { bars: null, explicit: false }, display: "", apply: false },
  );
});

test("R3-1: DeskChartPanel wires the context/auto/manual policy helpers", () => {
  const panel = readFileSync(new URL("../DeskChartPanel.tsx", import.meta.url), "utf8");
  assert.match(panel, /resetDeskVisibleBarsOnContextChange\(visibleBarsRef\.current, sameContext\)/);
  assert.match(panel, /planDeskVisibleBarsApplication\(visibleBarsRef\.current, total\)/);
  assert.match(panel, /deskVisibleBarsAfterRange\(visibleBarsRef\.current, bars\)/);
  assert.match(panel, /resolveDeskVisibleBarsCommit\(visibleBarsRef\.current, barsInput, totalBarsRef\.current\)/);
  assert.doesNotMatch(panel, /if \(!sameContext\) visibleBarsRef\.current\.explicit = false;/);
});
