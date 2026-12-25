#!/usr/bin/env node

/**
 * N13 stage-1 후보 빌드/같은-origin 프록시.
 *
 * 실행 시 고정한 commit/index tree를 /tmp 격리 사본으로 풀어
 * workspace/watch-live 두 flavor를 직렬 빌드한다. 실행 support와 후보
 * 파일을 같은 tree에 대조하며 운영 `.next`·`.env*`·data·secret은 복사하지 않고
 * 8080/2997 fallback도 없다. 알 수 없는 프로세스를 종료하거나 점유 포트를
 * 바꾸는 방식은 기각했다. Turbopack은 후보 root 밖의 설치 의존성 symlink를
 * 거부하므로, 의존성을 복제하지 않고 재사용할 수 있는 webpack build를 쓴다.
 */

import { runN13Server } from "./n13-server-core.mjs";

// Concurrent candidates must not reuse another job's local servers.
const portOffset = Number(process.env.N13_PORT_OFFSET ?? "0");
if (!Number.isInteger(portOffset) || portOffset < 0 || portOffset > 47000) throw new Error("invalid N13_PORT_OFFSET");
const PORTS = { gateway: 18080 + portOffset, workspace: 13000 + portOffset, watchLive: 13002 + portOffset };

const SHARED_ROOT = "apps/open-trading-api/frontend-shared";
const SCRIPTS_ROOT = "apps/open-trading-api/scripts";
const STRATEGY_ROOT = "apps/open-trading-api/strategy_builder/frontend";
const RUNTIME_SOURCES = [
  "tests/e2e/specs/qa-w-fix-t-copy.spec.ts",
  "tests/e2e/specs/uc2-browser-acceptance.spec.ts",
  "tests/e2e/playwright.n13.config.ts",
  "tests/e2e/specs/n13-theme.spec.ts",
  "tests/e2e/specs/indices.desktop.spec.ts",
  "tests/e2e/support/n13-u9-fixture.ts",
  "tests/e2e/specs/n15-us-session-candles.spec.ts",
  "tests/e2e/specs/n13-u11-today.spec.ts",
  "tests/e2e/specs/n13-u7-watchlist.spec.ts",
  "tests/e2e/specs/w-n2-session-required.spec.ts",
  "tests/e2e/specs/n13-stage3-portfolio.spec.ts",
  "tests/e2e/support/n13-stage3-fixture.ts",
  "tests/e2e/specs/n18-aftermarket.spec.ts",
  "tests/e2e/support/n18-aftermarket-fixture.ts",
  "tests/fixtures/n13-stage3/page-v3.json",
  "tests/fixtures/n13-stage3/projection-v2.json",
  "tests/e2e/specs/n160a-production.spec.ts",
  "tests/e2e/specs/n14-b-last-known.spec.ts",
  "tests/e2e/specs/n14-ij-portfolio.spec.ts",
  "apps/open-trading-api/contracts/fixtures/intraday-evidence-v1/unknown-valid.json",
  "apps/open-trading-api/api-gateway-go/handlers/testdata/n13-u11-today-J.json",
  "apps/open-trading-api/api-gateway-go/handlers/testdata/n13-u11-today-NX.json",
  "apps/open-trading-api/api-gateway-go/handlers/testdata/n13-u11-today-UN.json",
  "apps/open-trading-api/strategy_builder/frontend/src/lib/api/aftermarket-support.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/lib/api/market.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/lib/api/today-minute.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/lib/api/order-resolution.ts",
  "apps/open-trading-api/contracts/domestic-session-contract.json",
  "apps/open-trading-api/strategy_builder/frontend/src/generated/domestic-session-contract.json",
  "apps/open-trading-api/strategy_builder/frontend/src/lib/markets/domestic-market-time.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/types.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/kr.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/stream.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/useQuoteOnlyStream.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/account-live.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/live/useDeskLiveData.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/useDeskController.ts",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/DeskPage.tsx",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/DeskTradePanel.tsx",
  "apps/open-trading-api/strategy_builder/frontend/src/components/markets/shared/desk/mobile/DeskMobileSymbol.tsx",
  "tests/e2e/support/n13-offline.ts",
  "tests/e2e/support/n13-server.mjs",
  "tests/e2e/support/n13-server-core.mjs",
  "tests/e2e/support/n13-source-proof.mjs",
];

runN13Server({
  ports: PORTS,
  materializedRoots: [SHARED_ROOT, SCRIPTS_ROOT, STRATEGY_ROOT],
  runtimeSources: RUNTIME_SOURCES,
  artifactPrefixes: [
    "/tmp/n13-step1-artifacts",
    ".sol-logs/UC-2/",
    ".sol-logs/W-E2E-STALE/",
    ".sol-logs/QA-W-FIX-T/",
  ],
  flavors: [
    {
      key: "workspace",
      dir: "workspace",
      appRelative: STRATEGY_ROOT,
      sourceRoots: [SHARED_ROOT, SCRIPTS_ROOT, STRATEGY_ROOT],
      portKey: "workspace",
      readyPath: "/trading/markets",
      env: (commonEnv) => ({
        ...commonEnv,
        NEXT_PUBLIC_BASE_PATH: "/trading",
        NEXT_PUBLIC_APP_FLAVOR: "workspace",
        NEXT_PUBLIC_WORKSPACE_KIND: "dry-run",
        NEXT_PUBLIC_WORKSPACE_API_PREFIX: "/api/auto-trading/dry-run",
        NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND: "dry-run",
        NEXT_PUBLIC_WATCH_BOT_API_PREFIX: "/api/auto-trading/dry-run",
      }),
    },
    {
      key: "watch_live",
      dir: "watch-live",
      appRelative: STRATEGY_ROOT,
      sourceRoots: [SHARED_ROOT, SCRIPTS_ROOT, STRATEGY_ROOT],
      portKey: "watchLive",
      readyPath: "/watch-live",
      env: (commonEnv) => ({
        ...commonEnv,
        NEXT_PUBLIC_BASE_PATH: "/watch-live",
        NEXT_PUBLIC_APP_FLAVOR: "watchbot",
        NEXT_PUBLIC_WORKSPACE_KIND: "live-order",
        NEXT_PUBLIC_WORKSPACE_API_PREFIX: "/api/auto-trading/live-order",
        NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND: "live-order",
        NEXT_PUBLIC_WATCH_BOT_API_PREFIX: "/api/auto-trading/live-order",
      }),
    },
  ],
  gatewayApiPattern: /\/(trading|backtest|watch-live)\/api\//,
  gatewayProxies: [
    { prefix: "/trading", port: PORTS.workspace },
    { prefix: "/watch-live", port: PORTS.watchLive },
  ],
  manifestSourceRoots: [
    "apps/open-trading-api/strategy_builder/frontend",
    "apps/open-trading-api/frontend-shared",
  ],
  nextMode: "bin",
  nodeModulesMode: "symlink",
});
