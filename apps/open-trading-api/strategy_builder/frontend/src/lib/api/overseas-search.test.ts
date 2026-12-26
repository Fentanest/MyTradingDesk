import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createRequire } from "node:module";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { searchOverseasWatchlistEntries } from "./overseas-market";
import { WatchlistAddPanel } from "@/app/markets/watchlist/WatchlistAddPanel";
import { useWatchlistPreview } from "@/app/markets/watchlist/watchlist-preview-model";
import { WatchBotStockField } from "@/components/board/watch-bot/WatchBotJobForm";

// Run the real search effects with a deterministic clock, without a DOM dependency.
const require = createRequire(import.meta.url);
const react = require("react") as typeof import("react");

async function withSearchHooks(run: (render: <T>(fn: () => T) => T, settle: () => Promise<void>) => Promise<void>) {
  const originals = { useState: react.useState, useEffect: react.useEffect, useMemo: react.useMemo, useRef: react.useRef, useCallback: react.useCallback };
  const windowDescriptor = Object.getOwnPropertyDescriptor(globalThis, "window");
  const states: unknown[] = [];
  const effects: (() => void)[] = [];
  const timers: (() => unknown)[] = [];
  let cursor = 0;
  const patchReact = () => {
    react.useState = ((initial: unknown) => {
      const slot = cursor++;
      if (!(slot in states)) states[slot] = typeof initial === "function" ? initial() : initial;
      return [states[slot], (value: unknown) => { states[slot] = typeof value === "function" ? value(states[slot]) : value; }];
    }) as typeof react.useState;
    react.useRef = ((initial: unknown) => {
      const slot = cursor++;
      if (!(slot in states)) states[slot] = { current: initial };
      return states[slot];
    }) as typeof react.useRef;
    react.useMemo = ((fn: () => unknown) => fn()) as typeof react.useMemo;
    react.useEffect = ((fn: () => void) => { effects.push(fn); }) as typeof react.useEffect;
    react.useCallback = ((fn: unknown) => fn) as typeof react.useCallback;
  };
  const restoreReact = () => {
    Object.assign(react, originals);
  };
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: () => null },
    setTimeout: (fn: () => unknown) => { timers.push(fn); return timers.length; },
    clearTimeout: () => {},
  } });
  try {
    await run(<T,>(fn: () => T) => {
      cursor = 0;
      effects.length = 0;
      patchReact();
      try {
        return fn();
      } finally {
        restoreReact();
      }
    }, async () => {
      // Only advance the search effect; board refresh is outside this fixture.
      effects.at(-1)?.();
      effects.length = 0;
      await Promise.all(timers.splice(0).map((timer) => timer()));
      // WatchBotStockField starts a void Promise.all chain.
      await new Promise<void>((resolve) => setImmediate(resolve));
    });
  } finally {
    restoreReact();
    if (windowDescriptor) Object.defineProperty(globalThis, "window", windowDescriptor);
    else Reflect.deleteProperty(globalThis, "window");
  }
}

test("cold 시게이트 partial survives API -> watchlist hook -> rendered status; complete empty keeps 없음", async () => {
  const originalFetch = globalThis.fetch;
  let partial = true;
  globalThis.fetch = async () => Response.json({ items: [], partial, warning: partial ? "ls overseas symbol master loading" : undefined });
  try {
    const response = await searchOverseasWatchlistEntries("시게이트");
    assert.equal(response.partial, true);
    assert.equal(response.warning, "ls overseas symbol master loading");
    assert.deepEqual(response.entries, []);
    await withSearchHooks(async (render, settle) => {
      let state = render(useWatchlistPreview);
      state.setTab("overseas"); state.setQuery("시게이트");
      render(useWatchlistPreview);
      await settle();
      state = render(useWatchlistPreview);
      const panel = () => renderToStaticMarkup(createElement(WatchlistAddPanel, { ...state, onQueryChange: state.setQuery, disabled: false, onAdd: state.addCandidate }));
      assert.match(panel(), /일부 결과만 표시/);
      assert.doesNotMatch(panel(), /종목이 없습니다/);
      partial = false;
      await settle();
      state = render(useWatchlistPreview);
      assert.match(panel(), /종목이 없습니다/);
    });
  } finally { globalThis.fetch = originalFetch; }
});

test("watch bot search displays partial status instead of 검색 결과 없음", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async (input) => {
    const url = new URL(String(input));
    return url.pathname === "/api/symbols/search" && url.searchParams.get("market") === "us"
      ? Response.json({ items: [], partial: true, warning: "ls overseas symbol master loading" })
      : Response.json({ items: [], total: 0, needs_update: false, total_count: 100 });
  };
  try {
    await withSearchHooks(async (render, settle) => {
      const field = () => WatchBotStockField({ value: [], onChange: () => {} });
      const initial = render(field);
      const input = initial.props.children[0].props.children[1];
      input.props.onChange({ target: { value: "시게이트" } });
      render(field);
      await settle();
      const html = renderToStaticMarkup(render(field));
      assert.match(html, /일부 결과만 표시/);
      assert.doesNotMatch(html, /검색 결과 없음/);
    });
  } finally { globalThis.fetch = originalFetch; }
});
