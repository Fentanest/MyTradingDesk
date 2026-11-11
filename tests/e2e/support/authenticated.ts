/** Data-screen fixtures use an authenticated session, including newly opened tabs.
 * The real login suite imports Playwright directly and never uses this stub. */
import { test as base } from "@playwright/test";
export { expect } from "@playwright/test";
export type { Page, Route } from "@playwright/test";

export const test = base.extend<{ operatorSession: void }>({
  operatorSession: [async ({ context, page }, use, info) => {
    const origin = new URL(process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080").origin;
    await context.route("**/*", route => {
      if (new URL(route.request().url()).origin !== origin) return route.abort("blockedbyclient");
      return route.fallback();
    });
    await context.route("**/auth/status", route => {
      // Do not replace the separate broker /api/auth/status contract.
      if (new URL(route.request().url()).pathname !== "/auth/status") return route.fallback();
      return route.fulfill({ status: 200, contentType: "application/json",
        headers: { "Cache-Control": "no-store" },
        body: JSON.stringify({ configured: true, authenticated: true,
          time_anchor: { anchor_id: "a".repeat(32), server_ms: Date.now() } }),
      });
    });
    // The dry lifecycle requires a real, isolated backend. Other specs keep
    // their existing page-owned fixtures and the N13 server's deny boundary.
    const proxy = process.env.WTS_ISOLATED_API_PROXY;
    if (proxy && info.file.endsWith("watch-bot.desktop.spec.ts")) {
      const target = new URL(proxy);
      if (target.protocol !== "http:" || target.hostname !== "127.0.0.1" || target.username || target.password)
        throw new Error("isolated API proxy must be a credential-free loopback HTTP URL");
      await context.route("**/api/**", async route => {
        const request = route.request(), url = new URL(request.url());
        const pathname = url.pathname.replace(/^\/(trading|watch-live)(?=\/api\/)/, "");
        if (request.method() !== "GET" && !pathname.startsWith("/api/auto-trading/dry-run/") && pathname !== "/api/markets/realtime/minute-candles/cancel")
          return route.abort("blockedbyclient");
        return route.fulfill({ response: await route.fetch({ url: target.origin + pathname + url.search }) });
      });
    }
    await use();
    // Depend on page so these callbacks drain before the built-in page closes.
    if (proxy && info.file.endsWith("watch-bot.desktop.spec.ts"))
      await context.unrouteAll({ behavior: "wait" });
  }, { auto: true }],
});
