/** AUTH-06: one browser lifecycle per existing desktop/mobile project.
 * Real Go login/cookie/logout; server TTL/races/nginx are reused from AUTH-01/03.
 * Only expiry/unconfigured status responses are injected for UI-only branches. */
import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import https from "node:https";
import net from "node:net";
import path from "node:path";

const root = path.resolve(__dirname, "../../..");
let artifacts: string;
const origin = "https://127.0.0.1:18443";
const password = "a".repeat(64); // fixed synthetic fixture input, never an operator file
let server: ChildProcess;
// Auth bodies/cookies must not enter trace, video or failed screenshots.
test.use({
  launchOptions: {
    executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH,
    ignoreDefaultArgs: ["--disable-back-forward-cache"],
  },
  ignoreHTTPSErrors: true, trace: "off", video: "off", screenshot: "off", serviceWorkers: "block",
});
test.beforeAll(async ({}, info) => {
  test.setTimeout(120_000);
  artifacts = info.outputPath("fixture");
  const tmp = path.join(artifacts, "tmp");
  const cache = path.join(artifacts, "go-cache");
  mkdirSync(tmp, { recursive: true });
  mkdirSync(cache, { recursive: true });
  await new Promise<void>((resolve, reject) => {
    const probe = net.createServer();
    probe.once("error", reject);
    probe.listen(18443, "127.0.0.1", () => probe.close(() => resolve()));
  });
  const binary = path.join(artifacts, "browser-fixture");
  const build = spawnSync("go", ["build", "-o", binary, path.join(root, "tests/fixtures/web_session/browser.go")], {
    cwd: path.join(root, "apps/open-trading-api/api-gateway-go"),
    env: { ...process.env, GOPROXY: "off", GOSUMDB: "off", CGO_ENABLED: "0", GOCACHE: cache, GOTMPDIR: tmp }, encoding: "utf8",
  });
  writeFileSync(path.join(artifacts, "build.log"), build.stdout + build.stderr);
  expect(build.status, "offline browser fixture build").toBe(0);
  server = spawn(binary, [root, artifacts, "http://127.0.0.1:18080"], { stdio: "ignore" });
  await expect.poll(() => new Promise<boolean>(resolve => {
    https.get(`${origin}/health/live`, { rejectUnauthorized: false }, r => { r.resume(); resolve(r.statusCode === 204); }).on("error", () => resolve(false));
  }), { timeout: 15_000 }).toBe(true);
});
test.afterAll(async () => {
  if (server && server.exitCode === null) {
    const exited = new Promise(resolve => server.once("exit", resolve));
    server.kill("SIGTERM"); await exited;
  }
  rmSync(path.join(artifacts, "operator-fixture"), { force: true });
});

async function isolate(context: BrowserContext, stats: { external: number; blockedLocalData: number }) {
  await context.routeWebSocket("**/*", socket => socket.close());
  await context.route("**/*", route => {
    const url = new URL(route.request().url());
    // N13 builds its data base as this fixed loopback origin. It is not a live
    // backend: intercept these reads as well; auth still uses the HTTPS origin.
    if (url.origin === "http://127.0.0.1:18080" && url.pathname.startsWith("/api/")) {
      stats.blockedLocalData++;
      return route.fulfill({ status: 503, contentType: "application/json", body: '{"code":"fixture_unavailable"}' });
    }
    if (url.origin !== origin) { stats.external++; return route.abort(); }
    if (url.pathname.includes("/api/") && url.pathname !== "/api/fixture") {
      // Browser data requests end here. No broker/order URL reaches an HTTP server.
      return route.fulfill({ status: 503, contentType: "application/json", body: '{"code":"fixture_unavailable"}' });
    }
    return route.continue();
  });
}
async function login(page: Page) {
  await page.goto(`${origin}/login?next=/trading/settings`);
  const input = page.getByLabel("운영자 비밀");
  await expect(input).toBeFocused();
  await input.fill(password);
  await page.getByRole("button", { name: "로그인", exact: true }).click();
  await expect(page).toHaveURL(`${origin}/trading/settings`);
  await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
}
async function logout(page: Page, all = false) {
  await page.getByRole("button", { name: "로그아웃", exact: true }).click();
  if (all) page.once("dialog", dialog => dialog.accept());
  await page.getByRole("button", { name: all ? "모든 기기 로그아웃" : "이 기기 로그아웃", exact: true }).click();
  await expect(page).toHaveURL(/\/login/);
}

test("HTTPS 로그인·탭/새로고침·logout/all·만료·설정 안내", async ({ page, context, browser }, info) => {
  test.setTimeout(90_000);
  const stats = { external: 0, blockedLocalData: 0 };
  await isolate(context, stats);
  const posts: string[] = [];
  const dataPosts: string[] = [];
  context.on("request", request => {
    const p = new URL(request.url()).pathname;
    if (request.method() === "POST" && p.includes("/api/")) dataPosts.push(p);
    if (request.method() === "POST" && p.startsWith("/auth/")) {
      posts.push(p);
      expect(request.headers()["x-wts-request"]).toBe("1");
    }
  });
  await page.goto(`${origin}/login?next=/trading/settings`);
  await expect(page.getByLabel("운영자 비밀")).toBeFocused();
  await page.evaluate(() => localStorage.setItem("ds-theme", "dark"));
  await page.reload();
  await expect(page.locator(".ds-root")).toHaveAttribute("data-theme", "dark");
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.screenshot({ path: path.join(artifacts, `${info.project.name}-login.png`) });
  // Failed input is cleared and never automatically retried.
  await page.getByLabel("운영자 비밀").fill("invalid-synthetic-input");
  await page.getByRole("button", { name: "로그인", exact: true }).click();
  await expect(page.getByRole("alert")).toHaveText("입력값을 확인하세요");
  await expect(page.getByLabel("운영자 비밀")).toHaveValue("");
  expect(posts).toEqual(["/auth/login"]);
  await login(page);
  const cookie = (await context.cookies()).find(c => c.name === "__Host-wts-session");
  // Compare booleans only: never print a cookie value on assertion failure.
  expect(Boolean(cookie?.secure && cookie.httpOnly && cookie.sameSite === "Strict" && cookie.path === "/" && cookie.domain === "127.0.0.1")).toBe(true);
  expect(await page.evaluate(() => document.cookie.includes("__Host-wts-session"))).toBe(false);
  expect(await page.evaluate(secret => [JSON.stringify(localStorage), JSON.stringify(sessionStorage)].some(s => s.includes(secret) || s.includes("__Host-wts-session")), password)).toBe(false);
  const expiry = cookie!.expires;
  await page.reload();
  await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
  const tab = await context.newPage();
  await tab.goto(`${origin}/trading/settings`);
  await expect(tab.getByTestId("pricing-settings-panel")).toBeVisible();
  expect((await context.cookies()).find(c => c.name === "__Host-wts-session")?.expires).toBe(expiry);
  // A second browser context has its own cookie and survives this-device logout.
  const other = await browser.newContext({ ignoreHTTPSErrors: true, serviceWorkers: "block" });
  await isolate(other, stats);
  const otherPage = await other.newPage();
  try {
    await login(otherPage);
    // Logout replaces the current document. Leave a protected entry behind it
    // so traversal exercises both the authenticated document and the login entry.
    await page.goto(`${origin}/trading/settings?history=logout`);
    await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
    await logout(page);
    const logoutBack = await page.goBack();
    await expect(page).toHaveURL(`${origin}/trading/settings`);
    // The isolated Go gate returns 401 on a document load. If Chromium
    // restores the document from cache, the frontend gate must cover it.
    if (logoutBack?.status() !== 401) {
      await expect(page.locator("section[role=alert]")).toBeVisible();
    }
    await expect(page.getByTestId("pricing-settings-panel")).toHaveCount(0);
    await page.goForward();
    await expect(page).toHaveURL(/\/login/);
    await expect(page.getByLabel("운영자 비밀")).toBeVisible();
    await expect(page.getByTestId("pricing-settings-panel")).toHaveCount(0);
    await expect(tab.locator("section[role=alert]")).toContainText("로그아웃되었습니다");
    await expect(tab.getByTestId("pricing-settings-panel")).toHaveCount(0);
    expect((await context.cookies()).some(c => c.name === "__Host-wts-session")).toBe(false);
    await otherPage.reload();
    await expect(otherPage.getByTestId("pricing-settings-panel")).toBeVisible();
    await login(page);
    await expect(tab.getByTestId("pricing-settings-panel")).toBeVisible();
    await logout(page, true);
    await otherPage.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(otherPage.locator("section[role=alert]")).toContainText("세션이 종료되었습니다");
    await expect(otherPage.getByTestId("pricing-settings-panel")).toHaveCount(0);
    await tab.close();
    await login(page);
    // Real server 24h expiry is covered with fake clock in AUTH-01. This exercises
    // the browser's expiry response and persisted-pageshow cleanup without waiting 24h.
    await context.route(`${origin}/auth/status`, route => route.fulfill({ json: { configured: true, authenticated: false } }));
    await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })));
    await expect(page.locator("section[role=alert]")).toContainText("세션이 종료되었습니다");
    await expect(page.getByTestId("pricing-settings-panel")).toHaveCount(0);
    await page.getByRole("button", { name: "다시 로그인" }).click();
    await expect(page.getByLabel("운영자 비밀")).toBeVisible();
    await page.goBack();
    await expect(page).toHaveURL(`${origin}/trading/settings`);
    await expect(page.locator("section[role=alert]")).toContainText("세션이 종료되었습니다");
    await expect(page.getByTestId("pricing-settings-panel")).toHaveCount(0);
    await page.goForward();
    await expect(page.getByLabel("운영자 비밀")).toBeVisible();
    await expect(page.getByTestId("pricing-settings-panel")).toHaveCount(0);
    await context.route(`${origin}/auth/status`, route => route.fulfill({ json: { configured: false, authenticated: false } }));
    await page.reload();
    await expect(page.getByRole("alert")).toHaveText("운영자 비밀 설정이 필요합니다");
    await expect(page.getByLabel("운영자 비밀")).toBeHidden();
    // No automatic login/write retries after failure, logout or expiry.
    expect(posts).toEqual(["/auth/login", "/auth/login", "/auth/logout", "/auth/login", "/auth/logout-all", "/auth/login"]);
    expect(dataPosts).toEqual([]);
    expect(stats.external).toBe(0);
    await page.screenshot({ path: path.join(artifacts, `${info.project.name}-setup.png`) });
  } finally {
    await other.close();
    // Only observed browser events: broker/order sends are not measured here.
    // The former upstreamApi counted an unused fixture URL, not upstream traffic.
    writeFileSync(path.join(artifacts, `${info.project.name}-network.json`), JSON.stringify({ ...stats, authPosts: posts, dataPosts }, null, 2));
  }
});
