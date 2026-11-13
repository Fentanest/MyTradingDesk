import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { load } from "js-yaml";
type TemplateDoc = {
  metadata: { name: string; description: string; author?: string; tags?: string[] };
  strategy: { category: string; params: Record<string, unknown>; indicators: { id: string }[]; entry: { conditions: unknown[] }; exit: { conditions: unknown[] } };
};
const DIR = new URL("../../../../../backtester/templates/", import.meta.url);
const templates = fs.readdirSync(DIR).filter((name) => name.endsWith(".kis.yaml"))
  .map((name) => ({ name, text: fs.readFileSync(new URL(name, DIR), "utf8") }));

test("every declared template parameter drives the strategy", () => {
  for (const { name, text } of templates) {
    const doc = load(text) as TemplateDoc;
    const { params, ...rest } = doc.strategy;
    const body = JSON.stringify(rest);
    for (const param of Object.keys(params ?? {})) {
      assert.ok(body.includes(`"$${param}"`), `${name}: ${param} declared but unused`);
    }
  }
  const ma = (load(templates.find((row) => row.name === "ma_divergence.kis.yaml")!.text) as TemplateDoc).strategy;
  assert.equal(ma.indicators[0].id, "disparity");
  assert.deepEqual(ma.entry.conditions[0], { indicator: "gap", operator: "less_equal", value: "$buy_level" });
  // F4: 변동성 축소(정규화 ATR ≤ 기준) AND 돌파 — 설명의 두 조건이 모두 진입 조건에 있다.
  const vb = (load(templates.find((row) => row.name === "volatility_breakout.kis.yaml")!.text) as TemplateDoc).strategy;
  assert.deepEqual(vb.entry.conditions, [
    { indicator: "natr", operator: "less_equal", value: "$max_natr" },
    { indicator: "daily_return", operator: "greater_than", value: "$breakout_pct" },
  ]);
});

// BD-01~03·D59: 이름·설명·분류·태그에 영문 코드·개발 메모가 없다.
