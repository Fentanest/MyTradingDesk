/** AUTH-06: one browser lifecycle per existing desktop/mobile project.
 * Real Go login/cookie/logout; server TTL/races/nginx are reused from AUTH-01/03.
 * Only expiry/unconfigured status responses are injected for UI-only branches. */
import { chromium, devices, expect, test, type BrowserContext, type Page } from "@playwright/test";
import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import https from "node:https";
import net from "node:net";
import os from "node:os";
import path from "node:path";

const root = path.resolve(__dirname, "../../..");
let artifacts: string;
const origin = "https://127.0.0.1:18443";
const password = "a".repeat(64); // fixed synthetic fixture input, never an operator file
let server: ChildProcess;
// Legacy loopback-TLS case keeps ignoreHTTPSErrors for its self-signed 127.0.0.1 listener;
// the LAN/domain cases below override it to false. Auth bodies/cookies must not enter trace, video or failed screenshots.
test.use({
  launchOptions: {
    executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH,
    ignoreDefaultArgs: ["--disable-back-forward-cache"],
  },
  ignoreHTTPSErrors: true, trace: "off", video: "off", screenshot: "off", serviceWorkers: "block",
});
const spawned: ChildProcess[] = [];
async function build(artifacts: string) {
  const tmp = path.join(artifacts, "tmp");
  const cache = path.join(artifacts, "go-cache");
  mkdirSync(tmp, { recursive: true });
  mkdirSync(cache, { recursive: true });
  const binary = path.join(artifacts, "browser-fixture");
  const result = spawnSync("go", ["build", "-o", binary, path.join(root, "tests/fixtures/web_session/browser.go")], {
    cwd: path.join(root, "apps/open-trading-api/api-gateway-go"),
    env: { ...process.env, GOPROXY: "off", GOSUMDB: "off", CGO_ENABLED: "0", GOCACHE: cache, GOTMPDIR: tmp }, encoding: "utf8",
  });
  writeFileSync(path.join(artifacts, "build.log"), result.stdout + result.stderr);
  expect(result.status, "offline browser fixture build").toBe(0);
  return binary;
}
async function freePort(port: number, host: string) {
  await new Promise<void>((resolve, reject) => {
    const probe = net.createServer();
    probe.once("error", reject);
    probe.listen(port, host, () => probe.close(() => resolve()));
  });
}
test.afterEach(async () => {
  for (const child of spawned.splice(0)) {
    if (child.exitCode === null) {
      const exited = new Promise(resolve => child.once("exit", resolve));
      child.kill("SIGTERM"); await exited;
    }
  }
  if (artifacts) rmSync(path.join(artifacts, "operator-fixture"), { force: true });
});

async function isolate(context: BrowserContext, stats: { external: number; blockedLocalData: number }, allowed: string[] = [origin]) {
  await context.routeWebSocket("**/*", socket => socket.close());
  await context.route("**/*", route => {
    const url = new URL(route.request().url());
    // N13 builds its data base as this fixed loopback origin. It is not a live
    // backend: intercept these reads as well; auth still uses the HTTPS origin.
    if (url.origin === "http://127.0.0.1:18080" && url.pathname.startsWith("/api/")) {
      stats.blockedLocalData++;
      return route.fulfill({ status: 503, contentType: "application/json", body: '{"code":"fixture_unavailable"}' });
    }
    if (!allowed.includes(url.origin)) { stats.external++; return route.abort(); }
    if (url.pathname.includes("/api/") && url.pathname !== "/api/fixture") {
      // Browser data requests end here. No broker/order URL reaches an HTTP server.
      return route.fulfill({ status: 503, contentType: "application/json", body: '{"code":"fixture_unavailable"}' });
    }
    return route.continue();
  });
}
async function login(page: Page, base = origin) {
  await page.goto(`${base}/login?next=/trading/settings`);
  const input = page.getByLabel("운영자 비밀");
  await expect(input).toBeFocused();
  await input.fill(password);
  await page.getByRole("button", { name: "로그인", exact: true }).click();
  await expect(page).toHaveURL(`${base}/trading/settings`);
  await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
}
async function logout(page: Page, all = false) {
  await page.getByRole("button", { name: "로그아웃", exact: true }).click();
  if (all) page.once("dialog", dialog => dialog.accept());
  await page.getByRole("button", { name: all ? "모든 기기 로그아웃" : "이 기기 로그아웃", exact: true }).click();
  await expect(page).toHaveURL(/\/login/);
}

test("HTTPS 로그인·탭/새로고침·logout/all·만료·설정 안내", async ({ page, context, browser }, info) => {
  test.setTimeout(150_000);
  artifacts = info.outputPath("fixture");
  await freePort(18443, "127.0.0.1");
  const binary = await build(artifacts);
  server = spawn(binary, [root, artifacts, "http://127.0.0.1:18080"], { stdio: "ignore" });
  spawned.push(server);
  await expect.poll(() => new Promise<boolean>(resolve => {
    https.get(`${origin}/health/live`, { rejectUnauthorized: false }, r => { r.resume(); resolve(r.statusCode === 204); }).on("error", () => resolve(false));
  }), { timeout: 15_000 }).toBe(true);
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
    await context.route(`${origin}/auth/status`, route => route.fulfill({ json: { configured: true, authenticated: false, access_mode: "domain", public_origin: origin } }));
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

// ── B5 (LW-05): non-localhost plain-HTTP LAN and trusted-TLS domain acceptance ──
// No browser security-exception flags; no ignoreHTTPSErrors; cookie values never read.
const RISKS = ["지속 탈취", "실주문", "다른 포트", "HTTP에서는 브라우저", "클라우드 VM"];
const RISK_TEXT = ["같은 망의 공격자가", "실주문을 넣거나 바꿀 수", "같은 IP의 다른 포트", "HTTP에서는 브라우저 암호 기능", "클라우드 VM(1:1 NAT 포함)"];
function lanAddress(): string {
  if (process.env.WTS_B5_LAN_IP) return process.env.WTS_B5_LAN_IP;
  for (const [name, list] of Object.entries(os.networkInterfaces())) {
    if (/^(docker|br-|veth|virbr|lo|mtd-)/.test(name)) continue;
    for (const a of list ?? []) {
      if (a.family !== "IPv4" || a.internal || a.address.startsWith("169.254.")) continue;
      if (/^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(a.address)) return a.address;
    }
  }
  throw new Error("no private non-loopback IPv4 for the LAN case (set WTS_B5_LAN_IP)");
}
function rawGet(host: string, port: number, headers: Record<string, string>, p: string, tls?: { ca: string; servername: string }) {
  return new Promise<{ status: number; location: string; body: string }>((resolve, reject) => {
    const mod = tls ? https : http;
    mod.get({ host, port, path: p, headers, ...(tls ? { ca: tls.ca, servername: tls.servername } : {}) }, r => {
      let body = ""; r.on("data", d => (body += d)); r.on("end", () => resolve({ status: r.statusCode ?? 0, location: String(r.headers.location ?? ""), body }));
    }).on("error", reject);
  });
}
async function waitHealthy(url: string) {
  await expect.poll(() => new Promise<boolean>(resolve => {
    const mod = url.startsWith("https") ? https : http;
    mod.get(url, r => { r.resume(); resolve(r.statusCode === 204); }).on("error", () => resolve(false));
  }), { timeout: 15_000 }).toBe(true);
}
function expireAll(controlPort: number) {
  return new Promise<number>((resolve, reject) => {
    const req = http.request({ host: "127.0.0.1", port: controlPort, path: "/__fixture/expire-all", method: "POST" }, r => { r.resume(); resolve(r.statusCode ?? 0); });
    req.on("error", reject); req.end();
  });
}
const hasCookie = async (context: BrowserContext, name: string) => (await context.cookies()).some(c => c.name === name);

test.describe("B5 LAN HTTP / domain TLS", () => {
  test.use({ ignoreHTTPSErrors: false });

  test("LAN: 비-localhost HTTP 로그인·평문 고지·Host·만료", async ({ page, context }, info) => {
    test.skip(info.project.name !== "desktop-chromium", "LAN HTTP case runs on the desktop project only");
    test.setTimeout(150_000);
    const ip = lanAddress(), port = 18444, dummyPort = 18446, controlPort = 18445;
    const lan = `http://${ip}:${port}`, dummyOrigin = `http://${ip}:${dummyPort}`;
    artifacts = info.outputPath("fixture-lan");
    for (const p of [port, dummyPort]) await freePort(p, ip);
    await freePort(controlPort, "127.0.0.1");
    const binary = await build(artifacts);
    spawned.push(spawn(binary, ["--mode", "lan", "--listen", `${ip}:${port}`, "--origin", lan, "--root", root, "--work", artifacts,
      "--upstream", "http://127.0.0.1:18080", "--dummy-port-listen", `${ip}:${dummyPort}`, "--control-listen", `127.0.0.1:${controlPort}`], { stdio: "ignore" }));
    await waitHealthy(`${lan}/health/live`);
    const stats = { external: 0, blockedLocalData: 0 };
    await isolate(context, stats, [lan, dummyOrigin]);
    const authPosts: string[] = [], dataPosts: string[] = [];
    context.on("request", request => {
      const u = new URL(request.url());
      if (request.method() !== "POST") return;
      if (u.pathname.includes("/api/")) dataPosts.push(u.pathname);
      if (u.pathname.startsWith("/auth/")) authPosts.push(u.pathname);
    });
    // 1+3: the form stays locked until /auth/status matches this address.
    let release!: () => void;
    const gate = new Promise<void>(resolve => (release = resolve));
    await page.route(`${lan}/auth/status`, async route => { await gate; await route.fallback(); });
    await page.goto(`${lan}/login?next=/trading/settings`, { waitUntil: "domcontentloaded" });
    expect(await page.evaluate(() => window.isSecureContext)).toBe(false);
    await expect(page.getByLabel("운영자 비밀")).toBeDisabled();
    await expect(page.locator("#form")).toBeHidden();
    release();
    await expect(page.getByLabel("운영자 비밀")).toBeEnabled();
    await page.unroute(`${lan}/auth/status`);
    await expect(page.locator("#access-mode-badge")).toHaveText("LAN 모드 · 암호화되지 않은 연결");
    const risks = page.locator("#access-risk-details li");
    await expect(risks).toHaveCount(5);
    for (const text of RISK_TEXT) await expect(page.locator("#access-risk-details")).toContainText(text);
    expect(RISKS).toHaveLength(5);
    // 4: a different public_origin locks the form and no login POST is ever sent.
    await page.route(`${lan}/auth/status`, route => route.fulfill({ json: { configured: true, authenticated: false, access_mode: "lan", public_origin: "http://192.0.2.1:18444" } }));
    await page.reload();
    await expect(page.locator("#access-mode-badge")).toHaveText("접속 주소 확인 필요");
    await expect(page.locator("#form")).toBeHidden();
    await expect(page.getByLabel("운영자 비밀")).toBeDisabled();
    expect(authPosts).toEqual([]);
    await page.unroute(`${lan}/auth/status`);
    // 5: wrong Host → document 302 /login, API 403 csrf_rejected (real nginx rules).
    const wrongDoc = await rawGet(ip, port, { Host: `wrong.invalid:${port}`, Accept: "text/html" }, "/trading/settings");
    expect([wrongDoc.status, wrongDoc.location]).toEqual([302, "/login"]);
    const wrongApi = await rawGet(ip, port, { Host: `wrong.invalid:${port}`, Accept: "application/json" }, "/api/fixture");
    expect(wrongApi.status).toBe(403);
    expect(JSON.parse(wrongApi.body).code).toBe("csrf_rejected");
    // 6: real login → LAN cookie attributes (booleans only), refresh and new tab keep it.
    await page.goto(`${lan}/login?next=/trading/settings`);
    await page.getByLabel("운영자 비밀").fill(password);
    await page.getByRole("button", { name: "로그인", exact: true }).click();
    await expect(page).toHaveURL(`${lan}/trading/settings`);
    await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
    const cookie = (await context.cookies()).find(c => c.name === "wts-lan-session");
    expect(Boolean(cookie && !cookie.secure && cookie.httpOnly && cookie.sameSite === "Strict" && cookie.path === "/")).toBe(true);
    expect(await hasCookie(context, "__Host-wts-session")).toBe(false);
    await page.reload();
    await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
    const tab = await context.newPage();
    await tab.goto(`${lan}/trading/settings`);
    await expect(tab.getByTestId("pricing-settings-panel")).toBeVisible();
    await expect(tab.getByTestId("session-mode-badge")).toHaveText("LAN · HTTP");
    await tab.getByRole("button", { name: "로그아웃", exact: true }).click();
    await expect(tab.getByRole("dialog")).toContainText("LAN 모드 · 암호화되지 않은 연결");
    for (const text of RISK_TEXT) await expect(tab.getByRole("dialog")).toContainText(text);
    await tab.close();
    // 7: non-secure context features: randomUUID is absent, CSPRNG fallback source and Notification guidance.
    const features = await page.evaluate(() => ({
      secure: window.isSecureContext, uuid: typeof crypto.randomUUID, rnd: typeof crypto.getRandomValues, subtle: typeof crypto.subtle, notification: typeof Notification,
    }));
    expect(features).toEqual({ secure: false, uuid: "undefined", rnd: "function", subtle: "undefined", notification: "function" }); // Notification exists but is unusable over HTTP; the app classifies by isSecureContext
    // The watch-bot "HTTP 연결에서는 데스크톱 알림을…" text needs live dashboard data, which this
    // data-blocked fixture withholds; B3's WatchBotRiskAlerts unit test owns that wording.
    // 8: the same IP's other port receives the cookie (RFC 6265 ports are not isolated); boolean only.
    const probe = await context.newPage();
    await probe.goto(dummyOrigin);
    const received = (JSON.parse(await probe.locator("body").innerText()) as { received: boolean }).received;
    expect(received).toBe(true);
    await probe.close();
    // 9: real server-side expiry, then a header-less document request lands on /login.
    expect(await expireAll(controlPort)).toBe(204);
    const stale = (await context.cookies()).find(c => c.name === "wts-lan-session");
    const noFetchMeta = await rawGet(ip, port, { Host: `${ip}:${port}`, Accept: "text/html", Cookie: `wts-lan-session=${stale?.value ?? ""}` }, "/trading/settings");
    expect([noFetchMeta.status, noFetchMeta.location]).toEqual([302, "/login"]);
    await page.goto(`${lan}/trading/settings`);
    await expect(page).toHaveURL(`${lan}/login`);
    await expect(page.getByLabel("운영자 비밀")).toBeVisible();
    // 10: no order or data writes, nothing external.
    expect(dataPosts).toEqual([]);
    expect(stats.external).toBe(0);
  });

  test("domain: 신뢰 TLS 로그인·__Host- 쿠키·로그아웃", async ({}, info) => {
    test.skip(info.project.name !== "mobile-chromium", "domain TLS case runs on the mobile project only");
    test.setTimeout(240_000);
    const ip = lanAddress(), port = 18453, controlPort = 18455, host = "wts-b5.test";
    const dom = `https://${host}:${port}`;
    artifacts = info.outputPath("fixture-domain");
    await freePort(port, ip);
    await freePort(controlPort, "127.0.0.1");
    const binary = await build(artifacts);
    spawned.push(spawn(binary, ["--mode", "domain", "--listen", `${ip}:${port}`, "--origin", dom, "--root", root, "--work", artifacts,
      "--upstream", "http://127.0.0.1:18080", "--control-listen", `127.0.0.1:${controlPort}`], { stdio: "ignore" }));
    await expect.poll(() => existsSync(path.join(artifacts, "test-ca.pem")), { timeout: 15_000 }).toBe(true);
    // Trust the throwaway CA only in a work-private HOME's NSS db (never ~/.pki). The host has no
    // certutil, so a short-lived alpine container writes the db into that temp directory.
    const home = mkdtempSync(path.join(os.tmpdir(), "wts124-b5-home-"));
    let browser;
    try {
      const nss = path.join(home, ".pki/nssdb");
      mkdirSync(nss, { recursive: true });
      const trust = spawnSync("docker", ["run", "--rm", "-v", `${home}:/h`, "-v", `${path.join(artifacts, "test-ca.pem")}:/ca.pem:ro`, "alpine:3.20", "sh", "-c",
        `apk add -q --no-cache nss-tools >/dev/null && certutil -N -d sql:/h/.pki/nssdb --empty-password && certutil -A -d sql:/h/.pki/nssdb -n wts-b5-test-ca -t C,, -i /ca.pem && chown -R ${process.getuid!()}:${process.getgid!()} /h`], { encoding: "utf8" });
      expect(trust.status, "isolated NSS trust store").toBe(0);
      browser = await chromium.launch({
        executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH,
        env: { ...process.env, HOME: home },
        args: [`--host-resolver-rules=MAP ${host} ${ip}`],
        ignoreDefaultArgs: ["--disable-back-forward-cache"],
      });
      const context = await browser.newContext({ ...devices["Pixel 7"], ignoreHTTPSErrors: false, serviceWorkers: "block" });
      const stats = { external: 0, blockedLocalData: 0 };
      await isolate(context, stats, [dom]);
      const page = await context.newPage();
      await page.goto(`${dom}/login?next=/trading/settings`);
      expect(await page.evaluate(() => window.isSecureContext)).toBe(true);
      await expect(page.locator("#access-mode-badge")).toHaveText("도메인 모드 · HTTPS");
      await page.getByLabel("운영자 비밀").fill(password);
      await page.getByRole("button", { name: "로그인", exact: true }).click();
      await expect(page).toHaveURL(`${dom}/trading/settings`);
      await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
      const cookie = (await context.cookies()).find(c => c.name === "__Host-wts-session");
      expect(Boolean(cookie?.secure && cookie.httpOnly && cookie.sameSite === "Strict" && cookie.path === "/")).toBe(true);
      expect(await hasCookie(context, "wts-lan-session")).toBe(false);
      await page.reload();
      await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
      await expect(page.getByTestId("session-mode-badge")).toHaveText("도메인 · HTTPS");
      await logout(page);
      expect(await hasCookie(context, "__Host-wts-session")).toBe(false);
      await login(page, dom);
      await logout(page, true);
      expect(await hasCookie(context, "__Host-wts-session")).toBe(false);
      expect(stats.external).toBe(0);
    } finally {
      await browser?.close();
      rmSync(home, { recursive: true, force: true });
    }
  });
});
