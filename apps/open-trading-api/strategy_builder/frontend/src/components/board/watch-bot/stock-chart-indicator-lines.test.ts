import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { overlayLinesFor } from "@/lib/watch-bot/indicator-lines";

// Runs the real chart closures with fake chart objects (no DOM, no network).
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Value = any;
const tree = ts.createSourceFile("WatchBotStockChart.tsx",
  readFileSync(new URL("./WatchBotStockChart.tsx", import.meta.url), "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);

function callbackOf(hook: string, marker: string): string {
  let found = "";
  function visit(node: ts.Node) {
    if (ts.isCallExpression(node) && node.expression.getText(tree) === hook
      && node.arguments[0]?.getText(tree).includes(marker)) found = node.arguments[0].getText(tree);
    ts.forEachChild(node, visit);
  }
  visit(tree);
  assert.ok(found, `${hook}:${marker}`);
  return found;
}
function compile(code: string, context: Record<string, Value>) {
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;
  return new Function(...Object.keys(context), js)(...Object.values(context));
}

const data = {
  available: true, timeframe: "5m", evaluated_timeframe: "5m",
  series: [{ node_id: "ma", title: "MA20", indicator_id: "sma", placement: "overlay" as const, points: [{ time: 100, value: 10 }, { time: 160, value: 11 }] }],
};

function harness(show: boolean) {
  const added: Array<{ data: Value[]; removed: boolean }> = [];
  const chart = {
    addSeries: (_type: Value, _options: Value) => {
      const entry = { data: [] as Value[], removed: false };
      added.push(entry);
      return { setData: (rows: Value[]) => { entry.data = rows; }, entry };
    },
    removeSeries: (series: Value) => { series.entry.removed = true; },
  };
  let legend: Value[] = [];
  const context = {
    clearIndicatorLines: () => {
      for (const line of context.indicatorSeriesRefs.current) chart.removeSeries(line);
      context.indicatorSeriesRefs.current = [];
    },
    indicatorSeriesRefs: { current: [] as Value[] },
    chartRef: { current: chart }, shownRef: { current: [{ time: 100 }, { time: 160 }] },
    showIndicatorsRef: { current: show }, indicatorDataRef: { current: data },
    watchBotPeriodMinutes: (period: string) => (period.endsWith("m") ? 5 : 0), period: "5m",
    overlayLinesFor, LineSeries: "Line", setIndicatorLegend: (rows: Value[]) => { legend = rows; },
  };
  const apply = compile(`return ${callbackOf("useCallback", "setIndicatorLegend")};`, context);
  return { apply, added, context, legend: () => legend };
}

test("strategy lines are drawn on the drawn candles and redrawing leaves no duplicate line", () => {
  const { apply, added, legend } = harness(true);
  apply();
  assert.equal(added.length, 1);
  assert.deepEqual(added[0].data, [{ time: 100, value: 10 }, { time: 160, value: 11 }]);
  assert.equal(legend().length, 1);
  apply();
  assert.equal(added.length, 2);
  assert.equal(added[0].removed, true, "the previous line is removed before a redraw");
  assert.equal(added[1].removed, false);
});

test("hiding the strategy lines removes them and the toggle effect never touches candles", () => {
  const { apply, added, legend } = harness(false);
  apply();
  assert.equal(added.length, 0);
  assert.deepEqual(legend(), []);
  const toggle = callbackOf("useEffect", "showIndicatorsRef.current = showIndicators");
  assert.ok(!/getDeskHistorySeries|setLoading|applyCandles|setData/.test(toggle), "toggle must not reload or redraw candles");
  // unmount / period change removes drawn lines
  const cleanup = callbackOf("useEffect", "getWatchBotIndicatorSeries");
  assert.match(cleanup, /clearIndicatorLines\(\)/);
  assert.match(cleanup, /controller\.abort\(\)/);
});
