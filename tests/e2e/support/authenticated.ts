/** Data-screen fixtures use an authenticated session, including newly opened tabs.
 * The real login suite imports Playwright directly and never uses this stub. */
import { test as base } from "@playwright/test";
export { expect } from "@playwright/test";
export type { Page, Route } from "@playwright/test";

export const test = base.extend<{ operatorSession: void }>({
  operatorSession: [async ({ context }, use) => {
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
        body: JSON.stringify({ configured: true, authenticated: true }),
      });
    });
    await use();
  }, { auto: true }],
});
