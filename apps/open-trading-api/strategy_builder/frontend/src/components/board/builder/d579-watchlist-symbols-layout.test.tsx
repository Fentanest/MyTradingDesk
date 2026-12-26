import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { WatchlistAddPanel } from "@/app/markets/watchlist/WatchlistAddPanel";
import { SymbolSearch } from "@/components/symbols/SymbolSearch";

test("BB-WTS-UI-014: WatchlistAddPanel 은 공용 useListboxNavigation 과 combobox/listbox ARIA 를 사용한다", () => {
  const source = readFileSync(
    new URL("../../../app/markets/watchlist/WatchlistAddPanel.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /@\/generated\/frontend-shared\/hooks\/use-listbox-navigation/);
  assert.match(source, /useListboxNavigation\(/);

  const html = renderToStaticMarkup(
    createElement(WatchlistAddPanel, {
      tab: "domestic",
      query: "삼성",
      onQueryChange: () => {},
      candidates: [
        {
          market: "domestic",
          key: "005930",
          code: "005930",
          name: "삼성전자",
          exchange: "KOSPI",
          sector: null,
          already: false,
          symbol: { code: "005930", name: "삼성전자", exchange: "kospi", exchange_name: "KOSPI" },
        },
        {
          market: "domestic",
          key: "009150",
          code: "009150",
          name: "삼성전기",
          exchange: "KOSPI",
          sector: null,
          already: true,
          symbol: { code: "009150", name: "삼성전기", exchange: "kospi", exchange_name: "KOSPI" },
        },
      ],
      searching: false,
      searchError: null,
      searchNotice: null,
      disabled: false,
      onAdd: () => {},
    }),
  );
  assert.match(html, /role="combobox"/);
  assert.match(html, /aria-expanded="true"/);
  assert.match(html, /aria-controls="[^"]+"/);
  assert.match(html, /role="listbox"/);
  assert.equal((html.match(/role="option"/g) ?? []).length, 2);
  assert.match(html, /aria-selected="false"/);
});

test("BB-FE-028: SymbolSearch 는 시퀀스/AbortController 레이스 차단·지우기 버튼 속성·스피너 비충돌을 보장한다", () => {
  const source = readFileSync(
    new URL("../../symbols/SymbolSearch.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /requestSeqRef/);
  assert.match(source, /new AbortController\(\)/);
  assert.match(source, /\{query && !isLoading && \(/);
  assert.match(source, /type="button"\s+aria-label="검색어 지우기"/);

  const html = renderToStaticMarkup(createElement(SymbolSearch, { onSelect: () => {} }));
  assert.match(html, /종목 검색/);
});

test("BB-FE-042: RootLayout 은 suppressHydrationWarning 과 페인트 전 테마 초기화 스크립트를 포함한다", () => {
  const layoutSource = readFileSync(
    new URL("../../../app/layout.tsx", import.meta.url),
    "utf8",
  );
  assert.match(layoutSource, /<html lang="ko" suppressHydrationWarning>/);
  assert.match(layoutSource, /URLSearchParams\(window\.location\.search\)\.get\("theme"\)/);
  assert.match(layoutSource, /localStorage\.getItem\("ds-theme"\)/);
  assert.match(layoutSource, /setAttribute\("data-theme",t\)/);
  assert.match(layoutSource, /style\.colorScheme=t/);
});
