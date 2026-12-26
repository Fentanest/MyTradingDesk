import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { inferDeskProductType, inferDomesticDeskProductType, normalizeDeskDomesticSymbol, normalizeDeskOverseasSymbol, resolveDeskQueryCode } from "@/lib/desk-product";
import { investorAggregateDeskHref } from "@/app/markets/investor-aggregates/investor-aggregate-display";

test("P2-2 desk URL accepts symbol as a safe fallback while preserving code priority", () => {
  assert.equal(resolveDeskQueryCode({ symbol: "005930" }), "005930");
  assert.equal(resolveDeskQueryCode({ symbol: "IBM" }), "IBM");
  assert.equal(resolveDeskQueryCode({ code: "000660", symbol: "005930" }), "000660");
  assert.equal(resolveDeskQueryCode({ code: ["", "005930"], symbol: "IBM" }), "005930");
  assert.equal(resolveDeskQueryCode({ code: [], symbol: ["IBM"] }), "IBM");
  assert.equal(resolveDeskQueryCode({}), "");
  // The page-level initial code path preserves existing normalization.
  const krCode = resolveDeskQueryCode({ symbol: "005930" });
  assert.equal(normalizeDeskDomesticSymbol(krCode, inferDomesticDeskProductType(krCode)), "005930");
  const usCode = resolveDeskQueryCode({ symbol: "ibm" });
  assert.equal(normalizeDeskOverseasSymbol(usCode, inferDeskProductType("us", usCode)), "IBM");
  const krPage = readFileSync("src/app/markets/page.tsx", "utf8");
  const usPage = readFileSync("src/app/markets/overseas-stock/page.tsx", "utf8");
  assert.match(krPage, /symbol\?: string \| string\[\]/);
  assert.match(usPage, /symbol\?: string \| string\[\]/);
  assert.match(krPage, /resolveDeskQueryCode\(query\)/);
  assert.match(usPage, /resolveDeskQueryCode\(query\)/);
});

test("P2-2 investor aggregate rows link to desk by symbol with mouse and keyboard handlers", () => {
  assert.equal(investorAggregateDeskHref("005930"), "/markets?symbol=005930");
  assert.equal(investorAggregateDeskHref("A B"), "/markets?symbol=A%20B");
  const page = readFileSync("src/app/markets/investor-aggregates/page.tsx", "utf8");
  assert.match(page, /useRouter/);
  assert.match(page, /investorAggregateDeskHref/);
  assert.match(page, /const openDesk = \(code: string\) => router\.push\(investorAggregateDeskHref\(code\)\)/);
  assert.ok((page.match(/onClick=\{\(\) => openDesk\(r\.code\)\}/g) ?? []).length >= 2, "0440 and 0441 table rows open desk");
  assert.doesNotMatch(page, /onOpen=\{\(\) => openDesk\(r\.code\)\}/, "BB-FE-005: mobile cards expand details instead of navigating away on open");
  assert.ok((page.match(/href=\{investorAggregateDeskHref\(r\.code\)\}/g) ?? []).length >= 2, "BB-FE-005: 0440 and 0441 mobile cards render explicit desk Link");
  assert.match(page, /onKeyDown=\{\(event\) => \{[\s\S]*?event\.key === "Enter" \|\| event\.key === " "[\s\S]*?openDesk\(r\.code\)/);
  assert.match(page, /style=\{\{ cursor: "pointer" \}\}/);
});

test("R2-4 shared desk topbar search icon button has 종목 검색 label and title", () => {
  const page = readFileSync("src/components/markets/shared/desk/DeskPage.tsx", "utf8");
  const searchIconAt = page.indexOf("<Search");
  assert.ok(searchIconAt >= 0, "DeskPage should render the Search icon button");
  const openAt = page.lastIndexOf("<button", searchIconAt);
  const closeAt = page.indexOf("</button>", searchIconAt);
  assert.ok(openAt >= 0 && closeAt > searchIconAt, "Search icon should belong to a button");
  const searchButton = page.slice(openAt, closeAt + "</button>".length);
  assert.match(searchButton, /aria-label="종목 검색"/);
  assert.match(searchButton, /title="종목 검색"/);
});
