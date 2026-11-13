import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import ts from "typescript";
import type { DeskMobileTabId, DeskTabId } from "../types";

test("mobile today reaches the shared controller while other tabs and cleanup keep their mapping", () => {
  // Run the shell's actual effect, including cleanup, without a browser or live controller.
  const file = ts.createSourceFile("DeskMobileShell.tsx", readFileSync("src/components/markets/shared/desk/mobile/DeskMobileShell.tsx", "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  let effect: ts.ArrowFunction | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isCallExpression(node) && node.expression.getText(file) === "useEffect" && ts.isArrowFunction(node.arguments[0])) effect = node.arguments[0];
    ts.forEachChild(node, visit);
  };
  visit(file);
  assert.ok(effect);
  const run = new Function("controller", "symbolScreen", "activeTab", `return (${effect.getText(file)})();`) as (
    controller: { setTab: (tab: DeskTabId) => void; setEntryVisible: (visible: boolean) => void },
    screen: { open: boolean }, tab: DeskMobileTabId,
  ) => () => void;
  // Today -> another panel -> flow -> today -> home is the regression boundary.
  const cases: [boolean, DeskMobileTabId, DeskTabId][] = [
    [true, "intraday", "intraday"], [true, "orderbook", "chart"],
    [true, "tape", "chart"], [true, "orders", "chart"],
    [true, "technical", "chart"], [true, "info", "chart"],
    [true, "community", "chart"], [true, "account", "chart"],
    [true, "flow", "flow"], [true, "intraday", "intraday"],
    [false, "intraday", "chart"], [false, "flow", "chart"],
  ];
  for (const [open, activeTab, expected] of cases) {
    const tabs: DeskTabId[] = [], visibility: boolean[] = [];
    const cleanup = run({ setTab: tab => tabs.push(tab), setEntryVisible: visible => visibility.push(visible) }, { open }, activeTab);
    assert.deepEqual([tabs, visibility], [[expected], [open]], `${open}/${activeTab}`);
    cleanup();
    assert.deepEqual([tabs, visibility], [[expected, "chart"], [open, false]]);
  }
});
