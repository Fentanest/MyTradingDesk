import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskAmendNumberInput } from "./DeskFeaturePanels";
import { DeskOrderNumberInput } from "./DeskOrderNumberInput";

function editor(decimals: boolean, initial = "") {
  let raw = initial;
  const props = () => ({ value: raw, decimals, label: decimals ? "정정 가격" : "정정 수량", width: 82, onValueChange: (value: string) => { raw = value; } });
  const change = (value: string) => {
    const child = DeskAmendNumberInput(props()).props.children[1];
    assert.equal(child.type, DeskOrderNumberInput);
    const input = { value, selectionStart: value.length, setSelectionRange() {} };
    DeskOrderNumberInput(child.props).props.onChange({ currentTarget: input });
  };
  return { change, raw: () => raw, html: () => renderToStaticMarkup(createElement(DeskAmendNumberInput, props())) };
}

test("amendment integer input groups pasted digits, removes leading zeros and keeps numeric callback values", () => {
  const quantity = editor(false, "0001");
  assert.match(quantity.html(), /value="1"/);
  quantity.change("001,234");
  assert.equal(quantity.raw(), "1234");
  assert.match(quantity.html(), /value="1,234"/);
  assert.equal(Number.parseInt(quantity.raw(), 10), 1234);
  quantity.change("1.5");
  assert.equal(quantity.raw(), "1234"); // Reject, never silently change 1.5 to 15.
  quantity.change("000");
  assert.equal(quantity.raw(), "0");
  assert.match(quantity.html(), /value="0"/);
  quantity.change("");
  assert.equal(quantity.raw(), "");
  assert.match(quantity.html(), /value=""/);

  const price = editor(false);
  price.change("001,461,000");
  assert.match(price.html(), /value="1,461,000"/);
  assert.equal(Number(price.raw()), 1461000);
});

test("amendment US price preserves fraction digits and editing dot while removing only redundant integer zeros", () => {
  const price = editor(true);
  price.change("001,234.50");
  assert.equal(price.raw(), "1234.50");
  assert.match(price.html(), /inputMode="decimal"[^>]*value="1,234.50"/);
  assert.equal(Number(price.raw()), 1234.5);
  price.change("000.0012");
  assert.equal(price.raw(), "0.0012");
  assert.match(price.html(), /value="0.0012"/);
  assert.equal(Number(price.raw()), 0.0012);
  price.change("000.");
  assert.equal(price.raw(), "0.");
  assert.match(price.html(), /value="0\."/);
  price.change("12.3.4");
  assert.equal(price.raw(), "0.");
});
