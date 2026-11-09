/**
 * 하나의 Next 빌드가 여러 공개 basePath flavor로 배포될 때의 route admission.
 *
 * P5 결론: 최상위 화면은 전역 레일 등재와 이 허용목록을 함께 통과해야 한다.
 * `/markets/candle-store` 파일만 만들고 여기서 누락하는 방식은 middleware가
 * 데스크로 되돌리므로 기각한다. 세션/브로커 선택은 이 모듈의 관심사가 아니다.
 *
 * F-4 결론: 브라우저 탭과 설치 앱 이름은 MyTradingDesk 계열만 사용한다.
 * KIS를 앱 소유자로 내세우는 이름은 멀티 브로커 통합 표면과 충돌하므로 기각하고,
 * KIS라는 이름은 시세·계좌·주문 같은 브로커 기능 표기에만 남긴다.
 */

import {
  WATCH_BOT_WORKSPACE_DESCRIPTION,
  WATCH_BOT_WORKSPACE_KIND,
} from "@/lib/watch-bot-profile";

export type AppFlavor = "builder" | "trading" | "watchbot" | "workspace";

const BUILDER_ROUTE_PREFIXES = ["/builder"];
const TRADING_EXACT_ROUTES = [
  "/markets",
  "/markets/overseas-stock",
  "/markets/indices",
  "/markets/investor-aggregates",
  "/markets/agents",
  "/markets/watchlist",
  "/system/status",
  "/portfolio",
  "/settings",
];
const WATCHBOT_ROUTE_PREFIXES = ["/watch-bot"];

export const APP_FLAVOR: AppFlavor =
  process.env.NEXT_PUBLIC_APP_FLAVOR === "workspace"
    ? "workspace"
    : process.env.NEXT_PUBLIC_APP_FLAVOR === "trading"
      ? "trading"
      : process.env.NEXT_PUBLIC_APP_FLAVOR === "watchbot"
        ? "watchbot"
        : "builder";

export const APP_HOME_ROUTE =
  APP_FLAVOR === "workspace" || APP_FLAVOR === "trading"
    ? "/markets"
    : APP_FLAVOR === "watchbot"
      ? "/watch-bot"
      : "/builder";

export const APP_TITLE =
  APP_FLAVOR === "workspace"
    ? "MyTradingDesk Workspace"
    : APP_FLAVOR === "trading"
      ? "MyTradingDesk Trading Desk"
      : APP_FLAVOR === "watchbot"
        ? WATCH_BOT_WORKSPACE_KIND === "live-order"
          ? "MyTradingDesk Auto Trading Live Bot"
          : "MyTradingDesk Auto Trading Dry-Run Bot"
        : "MyTradingDesk Strategy Import";

export const APP_DESCRIPTION =
  APP_FLAVOR === "workspace"
    ? "시세·전략 가져오기·모의 자동매매를 한곳에서 운영하는 통합 워크스페이스"
    : APP_FLAVOR === "trading"
      ? "멀티 브로커 거래·실시간 시세·포지션 운영 허브"
      : APP_FLAVOR === "watchbot"
        ? `${WATCH_BOT_WORKSPACE_DESCRIPTION} 대시보드`
        : "전략 가져오기·검사·실행 허브";

export function isFlavorRouteAllowed(pathname: string) {
  if (pathname === "/") return true;

  const tradingRouteAllowed = TRADING_EXACT_ROUTES.includes(pathname);
  const watchbotRouteAllowed = WATCHBOT_ROUTE_PREFIXES.some(
    (prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`),
  );
  const builderRouteAllowed = BUILDER_ROUTE_PREFIXES.some(
    (prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`),
  );

  if (APP_FLAVOR === "workspace") {
    return tradingRouteAllowed || watchbotRouteAllowed || builderRouteAllowed;
  }

  if (APP_FLAVOR === "trading") return tradingRouteAllowed;

  if (APP_FLAVOR === "watchbot") return watchbotRouteAllowed;

  return builderRouteAllowed;
}
