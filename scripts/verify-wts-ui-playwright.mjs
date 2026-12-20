#!/usr/bin/env node
/**
 * Permanent read-only WTS UI regression gate.
 *
 * Every write method (POST/PUT/PATCH/DELETE) is intercepted before it can
 * reach the backend and recorded in `blockedWrites`.  The only write-method
 * requests allowed through are the four explicitly read-lifecycle chart view
 * POST endpoints, recorded separately in `allowedReadLifecyclePosts`.
 *
 * Target: WTS_UI_URL (default http://127.0.0.1:8080).
 * Output: a single summary JSON document on stdout; non-zero exit on failure.
 */

import { createRequire } from "node:module";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const RAW_BASE_URL = (process.env.WTS_UI_URL || "http://127.0.0.1:8080").replace(/\/+$/, "");
const BASE_URL = RAW_BASE_URL.replace(/\/trading$/, "");
const WRITE_METHODS = new Set(["POST", "PUT", "PATCH", "DELETE"]);
const READ_LIFECYCLE_POST_SUFFIXES = [
  "/api/markets/chart-cache/views/attach",
  "/api/markets/chart-cache/views/renew",
  "/api/markets/chart-cache/views/detach",
  "/api/markets/realtime/minute-candles/cancel",
];
const ROUTES = [
  "/",
  "/trading/markets",
  "/trading/markets/overseas-stock",
  "/trading/markets/watchlist",
  "/trading/markets/indices",
  "/trading/markets/investor-aggregates",
  "/trading/markets/agents",
  "/trading/portfolio",
  "/trading/builder",
  "/trading/watch-bot",
  "/trading/system/status",
  "/trading/settings",
  "/watch-live/watch-bot",
];
const FORBIDDEN_TEXT_PATTERNS = [
  { name: "NaN", pattern: String.raw`\bNaN\b` },
  { name: "undefined", pattern: String.raw`\bundefined\b` },
  { name: "[object Object]", pattern: String.raw`\[object Object\]` },
  { name: "Traceback", pattern: String.raw`Traceback` },
  { name: "net::ERR_", pattern: String.raw`net::ERR_` },
  { name: "TypeError", pattern: String.raw`\bTypeError\b` },
  { name: "ReferenceError", pattern: String.raw`\bReferenceError\b` },
  { name: "Internal Server Error", pattern: String.raw`Internal Server Error` },
  { name: "__next_error__", pattern: String.raw`__next_error__` },
];

const failures = [];
const blockedWrites = [];
const allowedReadLifecyclePosts = [];
const abortedWriteUrls = new Set();

function fail(label, detail) {
  failures.push(`${label}: ${detail}`);
}

const require = createRequire(import.meta.url);

function loadPlaywright() {
  const errors = [];
  try {
    return require("playwright");
  } catch (error) {
    errors.push(String(error?.message || error));
  }
  for (const dir of (process.env.NODE_PATH || "").split(path.delimiter).filter(Boolean)) {
    try {
      return require(require.resolve("playwright", { paths: [dir] }));
    } catch (error) {
      errors.push(String(error?.message || error));
    }
  }
  const candidates = [];
  const cacheRoot = process.env.NPM_CONFIG_CACHE || path.join(os.homedir(), ".npm");
  const npxRoot = path.join(cacheRoot, "_npx");
  try {
    for (const entry of fs.readdirSync(npxRoot)) {
      const pkg = path.join(npxRoot, entry, "node_modules", "playwright", "package.json");
      if (!fs.existsSync(pkg)) continue;
      candidates.push({ dir: path.dirname(pkg), mtime: fs.statSync(pkg).mtimeMs });
    }
  } catch {
    // cache directory is optional
  }
  candidates.sort((a, b) => b.mtime - a.mtime);
  for (const { dir } of candidates) {
    try {
      return require(require.resolve("playwright", { paths: [dir] }));
    } catch (error) {
      errors.push(String(error?.message || error));
    }
  }
  throw new Error(`playwright module not found (set NODE_PATH to a node_modules with playwright): ${errors.join("; ")}`);
}

function findInstalledChromium() {
  const envExecutable = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH;
  if (envExecutable && fs.existsSync(envExecutable)) return envExecutable;
  const roots = [];
  if (process.env.PLAYWRIGHT_BROWSERS_PATH) roots.push(process.env.PLAYWRIGHT_BROWSERS_PATH);
  roots.push(path.join(os.homedir(), ".cache", "ms-playwright"));
  const revisions = [];
  for (const root of roots) {
    let entries = [];
    try {
      entries = fs.readdirSync(root, { withFileTypes: true });
    } catch {
      continue;
    }
    for (const entry of entries) {
      if (!entry.isDirectory()) continue;
      const match = /^(chromium|chromium_headless_shell)-(\d+)$/.exec(entry.name);
      if (!match) continue;
      const version = Number(match[2]);
      const kindRank = match[1] === "chromium" ? 0 : 1;
      const base = path.join(root, entry.name);
      const probes = [
        path.join(base, "chrome-linux64", "chrome"),
        path.join(base, "chrome-linux", "chrome"),
        path.join(base, "chrome-headless-shell-linux64", "chrome-headless-shell"),
        path.join(base, "chrome-linux", "headless_shell"),
      ];
      for (const executable of probes) {
        if (fs.existsSync(executable)) {
          revisions.push({ version, kindRank, executable, mtime: fs.statSync(executable).mtimeMs });
          break;
        }
      }
    }
  }
  revisions.sort((a, b) => b.version - a.version || a.kindRank - b.kindRank || b.mtime - a.mtime);
  return revisions[0]?.executable || null;
}

async function launchBrowser(chromium) {
  const candidates = [];
  try {
    const expected = chromium.executablePath();
    if (expected && fs.existsSync(expected)) candidates.push(expected);
  } catch {
    // executablePath may throw when the package has no browser metadata
  }
  const installed = findInstalledChromium();
  if (installed) candidates.push(installed);
  candidates.push(undefined);
  let lastError;
  for (const executablePath of [...new Set(candidates)]) {
    try {
      return await chromium.launch({ headless: true, ...(executablePath ? { executablePath } : {}) });
    } catch (error) {
      lastError = error;
    }
  }
  throw lastError;
}

function isAllowedReadLifecyclePost(request) {
  if (request.method() !== "POST") return false;
  let pathname;
  try {
    pathname = new URL(request.url()).pathname;
  } catch {
    return false;
  }
  return READ_LIFECYCLE_POST_SUFFIXES.some(
    (suffix) => pathname === suffix || pathname.endsWith(suffix),
  );
}

async function guardRoute(route) {
  const request = route.request();
  if (!WRITE_METHODS.has(request.method())) return route.continue();
  if (isAllowedReadLifecyclePost(request)) {
    allowedReadLifecyclePosts.push({ method: request.method(), url: request.url() });
    return route.continue();
  }
  const url = request.url();
  blockedWrites.push({ method: request.method(), url });
  abortedWriteUrls.add(url);
  return route.abort("blockedbyclient");
}

function isBlockedWriteConsoleNoise(text, locationUrl) {
  if (!/ERR_BLOCKED_BY_CLIENT|net::ERR_FAILED/i.test(text)) return false;
  if (!locationUrl) return false;
  if (abortedWriteUrls.has(locationUrl)) return true;
  for (const url of abortedWriteUrls) {
    if (locationUrl.startsWith(url) || url.startsWith(locationUrl)) return true;
  }
  return false;
}

async function newGuardedPage(context) {
  const page = await context.newPage();
  await page.route("**/*", guardRoute);
  return page;
}

function attachObservers(page) {
  const record = {
    consoleErrors: [],
    pageErrors: [],
    httpErrors: [],
  };
  page.on("console", (message) => {
    if (message.type() !== "error") return;
    const text = message.text();
    const locationUrl = message.location()?.url || "";
    if (isBlockedWriteConsoleNoise(text, locationUrl)) return;
    record.consoleErrors.push(text.slice(0, 300));
  });
  page.on("pageerror", (error) => {
    record.pageErrors.push(String(error?.message || error).slice(0, 300));
  });
  page.on("response", (response) => {
    const status = response.status();
    if (status < 400) return;
    const url = response.url();
    if (abortedWriteUrls.has(url)) return;
    record.httpErrors.push({ url, status });
  });
  return record;
}

async function createContext(browser, profile) {
  const context = await browser.newContext({
    viewport: { width: profile.width, height: profile.height },
    ...(profile.mobile ? { hasTouch: true } : {}),
  });
  await context.addInitScript((theme) => {
    try {
      window.localStorage.setItem("ds-theme", theme);
    } catch {
      // storage may be unavailable in a bootstrap document
    }
  }, profile.theme);
  return context;
}

async function settlePage(page, timeout = 5000) {
  await page.waitForLoadState("load", { timeout }).catch(() => {});
  await page.waitForTimeout(450);
}

function findForbiddenMatches(text, patterns) {
  const matches = [];
  for (const item of patterns) {
    const regex = new RegExp(item.pattern);
    const match = regex.exec(text);
    if (match) {
      const start = Math.max(0, match.index - 40);
      matches.push({
        name: item.name,
        snippet: text.slice(start, match.index + match[0].length + 60).replace(/\s+/g, " "),
      });
    }
  }
  return matches;
}

function pushObserverFailures(prefix, record, result) {
  for (const message of record.pageErrors) fail(`${prefix} pageerror`, message);
  for (const entry of record.httpErrors) fail(`${prefix} HTTP ${entry.status}`, entry.url);
  if (result) {
    result.consoleErrors = record.consoleErrors;
    result.pageErrors = record.pageErrors;
    result.httpErrors = record.httpErrors;
  }
}

async function runRouteMatrix(browser) {
  const profiles = [
    { id: "desktop-light", width: 1440, height: 900, theme: "light", mobile: false },
    { id: "desktop-dark", width: 1440, height: 900, theme: "dark", mobile: false },
    { id: "mobile-390x844", width: 390, height: 844, theme: "light", mobile: true },
  ];
  const routeResults = [];
  for (const profile of profiles) {
    const context = await createContext(browser, profile);
    try {
      for (const route of ROUTES) {
        const page = await newGuardedPage(context);
        const record = attachObservers(page);
        const label = `route ${route} [${profile.id}]`;
        const result = {
          profile: profile.id,
          route,
          requestedUrl: `${BASE_URL}${route}`,
          status: null,
          finalUrl: null,
          theme: null,
          docOverflowPx: null,
          forbiddenMatches: [],
          pageErrors: [],
          httpErrors: [],
          consoleErrors: [],
          ok: false,
        };
        try {
          const response = await page.goto(`${BASE_URL}${route}`, {
            waitUntil: "domcontentloaded",
            timeout: 30000,
          });
          await settlePage(page);
          const metrics = await page.evaluate(() => {
            const text = document.body?.innerText || "";
            return {
              text,
              theme:
                document.querySelector(".ds-root")?.getAttribute("data-theme") ||
                document.querySelector(".ds-global-frame")?.getAttribute("data-theme") ||
                document.documentElement.getAttribute("data-theme") ||
                null,
              finalUrl: window.location.href,
              docOverflowPx: document.documentElement.scrollWidth - window.innerWidth,
              isGatewayLanding: Boolean(document.querySelector(".lp-wrap")),
            };
          });
          result.status = response ? response.status() : null;
          result.finalUrl = metrics.finalUrl;
          result.theme = metrics.theme;
          result.docOverflowPx = metrics.docOverflowPx;
          result.isGatewayLanding = metrics.isGatewayLanding;
          result.forbiddenMatches = findForbiddenMatches(metrics.text, FORBIDDEN_TEXT_PATTERNS);
          result.consoleErrors = record.consoleErrors;
          result.pageErrors = record.pageErrors;
          result.httpErrors = record.httpErrors;
          if (result.status !== 200) fail(label, `final HTTP ${result.status}`);
          if (route !== "/" && metrics.isGatewayLanding) {
            fail(label, "fell back to static gateway landing page instead of Next.js app route");
          }
          for (const message of record.pageErrors) fail(`${label} pageerror`, message);
          for (const entry of record.httpErrors) fail(`${label} HTTP ${entry.status}`, entry.url);
          if (result.forbiddenMatches.length > 0) {
            fail(`${label} forbidden visible text`, JSON.stringify(result.forbiddenMatches));
          }
          if (metrics.docOverflowPx > 1) {
            fail(`${label} horizontal overflow`, `${metrics.docOverflowPx}px`);
          }
        } catch (error) {
          result.error = String(error?.message || error);
          fail(label, result.error);
        } finally {
          result.consoleErrors = record.consoleErrors;
          result.pageErrors = record.pageErrors;
          result.httpErrors = record.httpErrors;
          result.ok =
            !result.error &&
            result.status === 200 &&
            !(route !== "/" && result.isGatewayLanding) &&
            result.pageErrors.length === 0 &&
            result.httpErrors.length === 0 &&
            result.forbiddenMatches.length === 0 &&
            (result.docOverflowPx ?? Infinity) <= 1;
          routeResults.push(result);
          await page.close().catch(() => {});
        }
      }
    } finally {
      await context.close().catch(() => {});
    }
  }
  return routeResults;
}

async function readChartAttributes(page, expectedCode) {
  return page.evaluate((code) => {
    const node = document.querySelector("[data-desk-chart-code]");
    if (!node) return null;
    return {
      code: node.getAttribute("data-desk-chart-code") || "",
      timeframe: node.getAttribute("data-desk-chart-timeframe") || "",
      count: Number(node.getAttribute("data-desk-chart-count") || 0),
      expectedCode: code,
    };
  }, expectedCode);
}

async function waitForChartReady(page, code, timeframe, timeout = 20000) {
  await page.waitForFunction(
    ({ expectedCode, expectedTimeframe }) => {
      const node = document.querySelector("[data-desk-chart-code]");
      if (!node) return false;
      const nodeCode = node.getAttribute("data-desk-chart-code") || "";
      const nodeTf = node.getAttribute("data-desk-chart-timeframe") || "";
      const count = Number(node.getAttribute("data-desk-chart-count") || 0);
      return (
        nodeCode.toUpperCase() === expectedCode.toUpperCase() &&
        nodeTf === expectedTimeframe &&
        count > 0
      );
    },
    { expectedCode: code, expectedTimeframe: timeframe },
    { timeout },
  );
  // Let React settle any in-flight row replacement after the attribute flip.
  let previous = null;
  let stableSince = Date.now();
  const deadline = Date.now() + 4000;
  while (Date.now() < deadline) {
    const current = await readChartAttributes(page, code);
    const key = current ? `${current.timeframe}:${current.count}` : "null";
    if (key !== previous) {
      previous = key;
      stableSince = Date.now();
    } else if (Date.now() - stableSince >= 250) {
      return current;
    }
    await page.waitForTimeout(120);
  }
  return readChartAttributes(page, code);
}

async function readCanvasPixels(page, selector) {
  return page.evaluate((canvasSelector) => {
    const canvases = [...document.querySelectorAll(canvasSelector)];
    let qualifyingCount = 0;
    let nonBackgroundPixels = 0;
    let maxWidth = 0;
    let maxHeight = 0;
    const colors = new Set();
    for (const canvas of canvases) {
      const width = canvas.width;
      const height = canvas.height;
      if (!(width > 100 && height > 100)) continue;
      qualifyingCount += 1;
      maxWidth = Math.max(maxWidth, width);
      maxHeight = Math.max(maxHeight, height);
      let data;
      try {
        data = canvas.getContext("2d").getImageData(0, 0, width, height).data;
      } catch {
        continue;
      }
      const histogram = new Map();
      for (let i = 0; i < data.length; i += 4) {
        if (data[i + 3] < 24) continue;
        const key = (data[i] << 16) | (data[i + 1] << 8) | data[i + 2];
        histogram.set(key, (histogram.get(key) || 0) + 1);
      }
      let dominant = -1;
      let dominantCount = -1;
      for (const [color, count] of histogram) {
        if (count > dominantCount) {
          dominant = color;
          dominantCount = count;
        }
      }
      for (const [color, count] of histogram) {
        if (color !== dominant || histogram.size === 1) {
          if (color === dominant) continue;
          colors.add(color);
          nonBackgroundPixels += count;
        }
      }
    }
    return {
      canvasCount: canvases.length,
      qualifyingCount,
      maxWidth,
      maxHeight,
      nonBackgroundPixels,
      uniqueColors: colors.size,
    };
  }, selector);
}

async function runDeskSymbolCheck(browser, market, route, symbol) {
  const context = await createContext(browser, {
    width: 1440,
    height: 900,
    theme: "light",
    mobile: false,
  });
  const page = await newGuardedPage(context);
  const record = attachObservers(page);
  const label = `chart ${market} ${route} ${symbol}`;
  const result = {
    market,
    route,
    symbol,
    beforeBars: null,
    minuteBars: null,
    afterBars: null,
    barCountRetained: false,
    canvas: null,
    todayIntraday: null,
    pageErrors: [],
    httpErrors: [],
    consoleErrors: [],
    ok: false,
  };
  try {
    const url = `${BASE_URL}${route}?code=${encodeURIComponent(symbol)}`;
    const response = await page.goto(url, { waitUntil: "domcontentloaded", timeout: 30000 });
    if (response && response.status() !== 200) {
      fail(label, `final HTTP ${response.status()}`);
    }

    const before = await waitForChartReady(page, symbol, "D", 20000);
    if (!before || before.code.toUpperCase() !== symbol.toUpperCase()) {
      fail(label, `daily chart for ${symbol} not ready: ${JSON.stringify(before)}`);
    } else {
      result.beforeBars = before.count;
    }
    await page.waitForFunction(
      () =>
        [...document.querySelectorAll("[data-desk-chart-canvas] canvas")].some(
          (canvas) => canvas.width > 100 && canvas.height > 100,
        ),
      { timeout: 10000 },
    ).catch(() => {});
    await page.waitForTimeout(600);

    const canvas = await readCanvasPixels(page, "[data-desk-chart-canvas] canvas");
    result.canvas = {
      ...canvas,
      ok:
        canvas.qualifyingCount > 0 &&
        canvas.nonBackgroundPixels > 0 &&
        canvas.uniqueColors >= 3,
    };
    if (!result.canvas.ok) {
      fail(label, `canvas render check failed: ${JSON.stringify(result.canvas)}`);
    }

    // 일봉 → 분봉(3m) → 일봉 복귀 시 일봉 봉수 유지 검증.
    await page.locator('[data-desk-timeframe-option="3m"]').first().click({ timeout: 10000 });
    const minute = await waitForChartReady(page, symbol, "3m", 20000);
    result.minuteBars = minute?.count ?? null;
    if (!minute || minute.timeframe !== "3m" || !(minute.count > 0)) {
      fail(label, `minute (3m) chart not ready: ${JSON.stringify(minute)}`);
    }
    await page.locator('[data-desk-timeframe-option="D"]').first().click({ timeout: 10000 });
    const after = await waitForChartReady(page, symbol, "D", 20000);
    result.afterBars = after?.count ?? null;
    result.barCountRetained =
      typeof result.beforeBars === "number" &&
      typeof result.afterBars === "number" &&
      result.afterBars >= result.beforeBars &&
      result.afterBars > 0;
    if (!result.barCountRetained) {
      fail(
        label,
        `daily bar count dropped after D -> 3m -> D: before=${result.beforeBars} after=${result.afterBars}`,
      );
    }

    // 당일 3분봉 탭: 존재하는 SVG 차트에 NaN 속성/path 0건.
    await page.getByRole("button", { name: "당일 3분봉", exact: true }).first().click({ timeout: 10000 });
    await page.waitForSelector('[data-testid="today-chart-hover"], .ds-empty, [role="status"]', { timeout: 8000 }).catch(() => {});
    await page.waitForTimeout(1400);
    const intraday = await page.evaluate(() => {
      const hover = document.querySelector('[data-testid="today-chart-hover"]');
      const svgInfo = hover ? { root: hover } : null;
      if (!svgInfo) {
        const card = document.body?.innerText || "";
        return {
          hoverFound: false,
          svgCount: 0,
          pathCount: 0,
          nanCount: 0,
          bad: [],
          visibleForbidden: /\bNaN\b|\bundefined\b/.test(card),
        };
      }
      const svgs = [...hover.querySelectorAll("svg")];
      let pathCount = 0;
      let nanCount = 0;
      const bad = [];
      for (const svg of svgs) {
        pathCount += svg.querySelectorAll("path, polyline, line, rect, circle").length;
        for (const node of [svg, ...svg.querySelectorAll("*")]) {
          for (const attribute of node.attributes || []) {
            if (/NaN|Infinity|undefined/.test(attribute.value)) {
              nanCount += 1;
              if (bad.length < 8) {
                bad.push({
                  tag: node.tagName,
                  attr: attribute.name,
                  value: attribute.value.slice(0, 100),
                });
              }
            }
          }
        }
      }
      const text = document.body?.innerText || "";
      return {
        hoverFound: true,
        svgCount: svgs.length,
        pathCount,
        nanCount,
        bad,
        visibleForbidden: /\bNaN\b|\bundefined\b/.test(text),
      };
    });
    result.todayIntraday = {
      ...intraday,
      ok:
        !intraday.visibleForbidden &&
        (!intraday.hoverFound ||
          (intraday.svgCount > 0 && intraday.pathCount > 0 && intraday.nanCount === 0)),
    };
    if (!result.todayIntraday.ok) {
      fail(label, `intraday SVG check failed: ${JSON.stringify(result.todayIntraday)}`);
    }
  } catch (error) {
    result.error = String(error?.message || error);
    fail(label, result.error);
  } finally {
    pushObserverFailures(label, record, result);
    result.ok =
      !result.error &&
      result.pageErrors.length === 0 &&
      result.httpErrors.length === 0 &&
      Boolean(result.canvas?.ok) &&
      result.barCountRetained &&
      Boolean(result.todayIntraday?.ok);
    await page.close().catch(() => {});
    await context.close().catch(() => {});
  }
  return result;
}

async function runIndicesChecks(browser) {
  const context = await createContext(browser, {
    width: 1440,
    height: 900,
    theme: "light",
    mobile: false,
  });
  const page = await newGuardedPage(context);
  const record = attachObservers(page);
  const label = "indices /trading/markets/indices";
  const result = {
    route: "/trading/markets/indices",
    tileCount: 0,
    sparklines: [],
    detailChart: null,
    pageErrors: [],
    httpErrors: [],
    consoleErrors: [],
    ok: false,
  };
  try {
    const response = await page.goto(`${BASE_URL}/trading/markets/indices`, {
      waitUntil: "domcontentloaded",
      timeout: 30000,
    });
    if (response && response.status() !== 200) {
      fail(label, `final HTTP ${response.status()}`);
    }
    await page.waitForSelector(".indices-tiles .indices-tile", { timeout: 20000 });
    await page.waitForFunction(
      () => {
        const tiles = [...document.querySelectorAll(".indices-tiles .indices-tile")];
        return (
          tiles.length >= 6 &&
          tiles.slice(0, 6).every((tile) => Boolean(tile.querySelector("svg polyline, svg path")))
        );
      },
      { timeout: 15000 },
    ).catch(() => {});
    await page.waitForFunction(
      () => {
        const shell = document.querySelector(".ds-indices-chart-shell");
        if (!shell) return false;
        const canvases = [...shell.querySelectorAll(".indices-plot canvas")];
        return (
          canvases.some((canvas) => canvas.width > 100 && canvas.height > 100) ||
          Boolean(shell.querySelector(".indices-plot svg path, .indices-plot svg polyline"))
        );
      },
      { timeout: 15000 },
    ).catch(() => {});
    await page.waitForTimeout(500);

    const indices = await page.evaluate(() => {
      const tiles = [...document.querySelectorAll(".indices-tiles .indices-tile")];
      const sparklines = tiles.map((tile) => {
        const svg = tile.querySelector("svg");
        let nanCount = 0;
        const bad = [];
        if (svg) {
          for (const node of [svg, ...svg.querySelectorAll("*")]) {
            for (const attribute of node.attributes || []) {
              if (/NaN|Infinity|undefined/.test(attribute.value)) {
                nanCount += 1;
                if (bad.length < 6) {
                  bad.push({
                    tag: node.tagName,
                    attr: attribute.name,
                    value: attribute.value.slice(0, 80),
                  });
                }
              }
            }
          }
        }
        return {
          label: tile.querySelector(".ds-prose-title")?.textContent?.trim() || "",
          svgFound: Boolean(svg),
          pathCount: svg
            ? svg.querySelectorAll("polyline, path").length
            : 0,
          nanCount,
          bad,
        };
      });
      const shell = document.querySelector(".ds-indices-chart-shell");
      const plot = document.querySelector(".ds-indices-chart-shell .indices-plot");
      const shellText = shell?.innerText || "";
      const failureTextCount = (shellText.match(/조회 실패/g) || []).length;
      const plotCanvases = plot ? [...plot.querySelectorAll("canvas")] : [];
      let qualifyingCanvasCount = 0;
      let nonBackgroundPixels = 0;
      for (const canvas of plotCanvases) {
        const width = canvas.width;
        const height = canvas.height;
        if (!(width > 100 && height > 100)) continue;
        qualifyingCanvasCount += 1;
        let data;
        try {
          data = canvas.getContext("2d").getImageData(0, 0, width, height).data;
        } catch {
          continue;
        }
        const histogram = new Map();
        for (let i = 0; i < data.length; i += 4) {
          if (data[i + 3] < 24) continue;
          const key = (data[i] << 16) | (data[i + 1] << 8) | data[i + 2];
          histogram.set(key, (histogram.get(key) || 0) + 1);
        }
        let dominant = -1;
        let dominantCount = -1;
        for (const [color, count] of histogram) {
          if (count > dominantCount) {
            dominant = color;
            dominantCount = count;
          }
        }
        for (const [color, count] of histogram) {
          if (color !== dominant) nonBackgroundPixels += count;
        }
      }
      const plotSvg = plot?.querySelector("svg");
      const plotSvgPathCount = plotSvg
        ? plotSvg.querySelectorAll("path, polyline, line").length
        : 0;
      const plotText = plot?.innerText || "";
      return {
        tileCount: tiles.length,
        sparklines,
        detailChart: {
          shellFound: Boolean(shell),
          failureTextCount,
          canvasCount: plotCanvases.length,
          qualifyingCanvasCount,
          nonBackgroundPixels,
          svgFound: Boolean(plotSvg),
          svgPathCount: plotSvgPathCount,
          plotErrorText: (plotText.match(/조회 실패/g) || []).length,
        },
      };
    });

    result.tileCount = indices.tileCount;
    result.sparklines = indices.sparklines;
    result.detailChart = indices.detailChart;
    const sparkOk =
      result.tileCount === 6 &&
      result.sparklines.length === 6 &&
      result.sparklines.every(
        (item) => item.svgFound && item.pathCount > 0 && item.nanCount === 0,
      );
    if (!sparkOk) {
      fail(label, `6 index sparklines not rendered cleanly: ${JSON.stringify(result.sparklines)}`);
    }
    const detail = result.detailChart;
    const detailOk =
      detail.shellFound &&
      detail.failureTextCount === 0 &&
      detail.plotErrorText === 0 &&
      ((detail.qualifyingCanvasCount > 0 && detail.nonBackgroundPixels > 0) ||
        (detail.svgFound && detail.svgPathCount > 0));
    if (!detailOk) {
      fail(label, `detail chart check failed: ${JSON.stringify(detail)}`);
    }
    result.ok = sparkOk && detailOk;
  } catch (error) {
    result.error = String(error?.message || error);
    fail(label, result.error);
  } finally {
    pushObserverFailures(label, record, result);
    if (result.pageErrors.length > 0 || result.httpErrors.length > 0) result.ok = false;
    await page.close().catch(() => {});
    await context.close().catch(() => {});
  }
  return result;
}

async function runPortfolioChecks(browser) {
  const context = await createContext(browser, {
    width: 1440,
    height: 900,
    theme: "light",
    mobile: false,
  });
  const page = await newGuardedPage(context);
  const record = attachObservers(page);
  const label = "portfolio /trading/portfolio";
  const result = {
    route: "/trading/portfolio",
    svgChartCount: 0,
    charts: [],
    nanCount: 0,
    errorTextMatches: [],
    pageErrors: [],
    httpErrors: [],
    consoleErrors: [],
    ok: false,
  };
  try {
    const response = await page.goto(`${BASE_URL}/trading/portfolio`, {
      waitUntil: "domcontentloaded",
      timeout: 30000,
    });
    if (response && response.status() !== 200) {
      fail(label, `final HTTP ${response.status()}`);
    }
    await page.waitForFunction(
      () =>
        Boolean(
          document.querySelector(
            '[data-testid="portfolio-twr-chart"], [data-testid="portfolio-public-return-chart"], [data-testid="portfolio-twr-empty"], [data-testid="portfolio-public-return-empty"]',
          ),
        ),
      { timeout: 15000 },
    ).catch(() => {});
    await page.waitForTimeout(600);

    const portfolio = await page.evaluate(() => {
      const nodes = [
        ...document.querySelectorAll(
          '[data-testid="portfolio-twr-chart"], [data-testid="portfolio-public-return-chart"]',
        ),
      ];
      const charts = nodes.map((node) => {
        const svg = node.tagName.toLowerCase() === "svg" ? node : node.querySelector("svg");
        if (!svg) {
          return {
            testId: node.getAttribute("data-testid") || "",
            svgFound: false,
            pathCount: 0,
            rendered: false,
            nanCount: 0,
            bad: [],
          };
        }
        let nanCount = 0;
        const bad = [];
        for (const element of [svg, ...svg.querySelectorAll("*")]) {
          for (const attribute of element.attributes || []) {
            if (/NaN|Infinity|undefined/.test(attribute.value)) {
              nanCount += 1;
              if (bad.length < 6) {
                bad.push({
                  tag: element.tagName,
                  attr: attribute.name,
                  value: attribute.value.slice(0, 80),
                });
              }
            }
          }
        }
        const rect = svg.getBoundingClientRect();
        const paths = [...svg.querySelectorAll("path")];
        const nonEmptyPathCount = paths.filter((pathNode) => {
          const d = pathNode.getAttribute("d") || "";
          return d.replace(/\s+/g, " ").trim().length > 0;
        }).length;
        return {
          testId: node.getAttribute("data-testid") || "",
          svgFound: true,
          pathCount: nonEmptyPathCount,
          rendered: rect.width > 0 && rect.height > 0,
          width: rect.width,
          height: rect.height,
          nanCount,
          bad,
        };
      });
      const text = document.body?.innerText || "";
      const forbidden = [];
      const patterns = [
        { name: "NaN", pattern: "\\bNaN\\b" },
        { name: "undefined", pattern: "\\bundefined\\b" },
        { name: "[object Object]", pattern: "\\[object Object\\]" },
        { name: "Traceback", pattern: "Traceback" },
        { name: "net::ERR_", pattern: "net::ERR_" },
        { name: "TypeError", pattern: "\\bTypeError\\b" },
        { name: "ReferenceError", pattern: "\\bReferenceError\\b" },
        { name: "Internal Server Error", pattern: "Internal Server Error" },
        { name: "__next_error__", pattern: "__next_error__" },
        { name: "조회 실패", pattern: "조회 실패" },
        { name: "불러오기 실패", pattern: "불러오기 실패" },
      ];
      for (const item of patterns) {
        const match = new RegExp(item.pattern).exec(text);
        if (match) {
          const start = Math.max(0, match.index - 40);
          forbidden.push({
            name: item.name,
            snippet: text.slice(start, match.index + match[0].length + 60).replace(/\s+/g, " "),
          });
        }
      }
      return {
        charts,
        nanCount: charts.reduce((sum, chart) => sum + chart.nanCount, 0),
        forbidden,
      };
    });

    result.svgChartCount = portfolio.charts.filter((chart) => chart.svgFound).length;
    result.charts = portfolio.charts;
    result.nanCount = portfolio.nanCount;
    result.errorTextMatches = portfolio.forbidden;

    for (const chart of result.charts) {
      if (!chart.svgFound) {
        fail(label, `chart ${chart.testId} has no svg`);
      } else if (chart.nanCount > 0 || chart.pathCount <= 0 || !chart.rendered) {
        fail(label, `svg chart check failed: ${JSON.stringify(chart)}`);
      }
    }
    if (result.nanCount > 0) {
      fail(label, `svg chart attributes contain NaN/Infinity/undefined (${result.nanCount})`);
    }
    if (result.errorTextMatches.length > 0) {
      fail(label, `error/NaN text found: ${JSON.stringify(result.errorTextMatches)}`);
    }
    result.ok =
      result.nanCount === 0 &&
      result.errorTextMatches.length === 0 &&
      result.charts.every(
        (chart) => chart.svgFound && chart.nanCount === 0 && chart.pathCount > 0 && chart.rendered,
      );
  } catch (error) {
    result.error = String(error?.message || error);
    fail(label, result.error);
  } finally {
    pushObserverFailures(label, record, result);
    if (result.pageErrors.length > 0 || result.httpErrors.length > 0) result.ok = false;
    await page.close().catch(() => {});
    await context.close().catch(() => {});
  }
  return result;
}

async function main() {
  const { chromium } = loadPlaywright();
  const browser = await launchBrowser(chromium);
  let routes = [];
  let charts = { kr: [], us: [] };
  let indices = null;
  let portfolio = null;
  try {
    routes = await runRouteMatrix(browser);
    for (const symbol of ["005930", "000250"]) {
      charts.kr.push(await runDeskSymbolCheck(browser, "kr", "/trading/markets", symbol));
    }
    for (const symbol of ["AAPL", "WMT"]) {
      charts.us.push(await runDeskSymbolCheck(browser, "us", "/trading/markets/overseas-stock", symbol));
    }
    indices = await runIndicesChecks(browser);
    portfolio = await runPortfolioChecks(browser);
  } finally {
    await browser.close().catch(() => {});
  }

  const summary = {
    target: BASE_URL,
    generatedAt: new Date().toISOString(),
    ok: failures.length === 0,
    routes,
    charts,
    indices,
    portfolio,
    blockedWrites,
    allowedReadLifecyclePosts,
    failures,
    summary: {
      routeChecks: routes.length,
      routeFailures: routes.filter((route) => !route.ok).length,
      chartChecks: charts.kr.length + charts.us.length,
      chartsOk: [...charts.kr, ...charts.us].every((chart) => chart.ok),
      indicesOk: Boolean(indices?.ok),
      portfolioOk: Boolean(portfolio?.ok),
      blockedWritesCount: blockedWrites.length,
      allowedReadLifecyclePostsCount: allowedReadLifecyclePosts.length,
      failureCount: failures.length,
    },
  };
  console.log(JSON.stringify(summary, null, 2));
  if (failures.length > 0) {
    console.error(`WTS_UI_GATE_FAILED (${failures.length}):`);
    for (const failure of failures) console.error(`- ${failure}`);
    process.exitCode = 1;
  }
}

main().catch((error) => {
  const message = String(error?.stack || error?.message || error);
  failures.push(`fatal: ${message}`);
  const summary = {
    target: BASE_URL,
    generatedAt: new Date().toISOString(),
    ok: false,
    routes: [],
    charts: { kr: [], us: [] },
    indices: null,
    portfolio: null,
    blockedWrites,
    allowedReadLifecyclePosts,
    failures,
    summary: {
      failureCount: failures.length,
      blockedWritesCount: blockedWrites.length,
      allowedReadLifecyclePostsCount: allowedReadLifecyclePosts.length,
    },
  };
  console.log(JSON.stringify(summary, null, 2));
  console.error(`WTS_UI_GATE_FAILED (${failures.length}):`);
  for (const failure of failures) console.error(`- ${failure}`);
  process.exitCode = 1;
});
