import type { CSSProperties } from "react";
import type { Metadata, Viewport } from "next";
import "./globals.css";
// 디자인 토큰/프리미티브 — 좌측 상단 서비스 전환 메뉴를 포함해 `.ds-*` 를
// 쓰는 실제 화면들이 프리뷰와 같은 값을 보게 한다(전역 요소 선택자 없음).
import "@/generated/frontend-shared/design/tokens.css";
import "@/generated/frontend-shared/design/primitives.css";
import "@/generated/frontend-shared/design/strategy-flow-editor.css";
import { Providers } from "@/components/providers/Providers";
import { SessionProvider } from "@/components/session/SessionProvider";
import { APP_DESCRIPTION, APP_FLAVOR, APP_TITLE } from "@/lib/app-flavor";
import { VIEWPORT_THEME_COLORS } from "@/generated/frontend-shared/design/tokens";

const basePath = (process.env.NEXT_PUBLIC_BASE_PATH ?? "").replace(/\/+$/, "");
const publicAsset = (path: string) => `${basePath}${path}`;
const workspacePwaMetadata: Metadata =
  APP_FLAVOR === "workspace"
    ? {
        applicationName: APP_TITLE,
        manifest: publicAsset("/manifest.webmanifest"),
        appleWebApp: {
          capable: true,
          statusBarStyle: "default",
          title: APP_TITLE,
        },
        icons: {
          icon: [
            { url: publicAsset("/icon-192.png"), sizes: "192x192", type: "image/png" },
            { url: publicAsset("/icon-512.png"), sizes: "512x512", type: "image/png" },
          ],
          apple: [
            { url: publicAsset("/apple-touch-icon.png"), sizes: "180x180", type: "image/png" },
          ],
        },
      }
    : {};

export const metadata: Metadata = {
  title: APP_TITLE,
  description: APP_DESCRIPTION,
  ...workspacePwaMetadata,
};

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  viewportFit: "cover",
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: VIEWPORT_THEME_COLORS.light },
    { media: "(prefers-color-scheme: dark)", color: VIEWPORT_THEME_COLORS.dark },
  ],
};

const fallbackFontVars = {
  "--font-geist-sans": "'Pretendard Variable', 'Pretendard', 'Noto Sans KR', 'Apple SD Gothic Neo', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
  "--font-geist-mono": "'SFMono-Regular', 'JetBrains Mono', Menlo, Monaco, Consolas, 'Liberation Mono', monospace",
  "--font-noto-sans-kr": "'Pretendard Variable', 'Pretendard', 'Noto Sans KR', 'Apple SD Gothic Neo', 'Malgun Gothic', 'Segoe UI', sans-serif",
} as CSSProperties;

const THEME_INIT_SCRIPT = `(function(){try{var p=new URLSearchParams(window.location.search).get("theme");var s=window.localStorage.getItem("ds-theme");var m=window.matchMedia&&window.matchMedia("(prefers-color-scheme: dark)").matches?"dark":"light";var t=p==="dark"||p==="light"?p:(s==="dark"||s==="light"?s:m);document.documentElement.setAttribute("data-theme",t);document.documentElement.style.colorScheme=t;}catch(e){}})();`;

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {
  return (
    <html lang="ko" suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: THEME_INIT_SCRIPT }} />
      </head>
      <body className="min-h-screen antialiased" style={fallbackFontVars}>
        {/* WTS 로그인 세션 확인 전에는 데이터 화면·브로커 상태 폴링을 시작하지 않는다(AUTH-04). */}
        <SessionProvider>
          <Providers>
            {children}
          </Providers>
        </SessionProvider>
      </body>
    </html>
  );
}
