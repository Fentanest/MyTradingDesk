"use client";

/**
 * 앱 셸의 WTS 로그인 세션 관문(AUTH-04).
 *
 * 서버 확인(`/auth/status`)이 인증이라고 답하기 전에는 데이터 화면을 그리지 않는다.
 * 세션이 끝나면 하위 트리를 내려 화면 데이터·대기 중 확인 창·스트림·폴링을 함께
 * 정리한다. 다시 들어가는 길은 로그인 화면(전체 문서 이동)뿐이라 끝난 세션의
 * 메모리 캐시가 새 세션 화면에 섞이지 않는다. 보안 권위는 서버이며 이 관문은 표시용이다.
 */

import { useEffect, useSyncExternalStore, type ReactNode } from "react";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  checkWebSession,
  clearWebSessionCaches,
  getServerWebSessionLoginNavigation,
  getServerWebSessionView,
  getWebSessionLoginNavigation,
  getWebSessionView,
  leaveWebSessionWhileWaiting,
  loginPageHref,
  startWebSession,
  startWebSessionLoginNavigation,
  subscribeWebSession,
  type WebSessionView,
} from "@/lib/api/web-session";

function noticeText(view: WebSessionView): string {
  if (view.state === "checking") return "세션 확인 중";
  if (view.state === "unavailable") return "세션을 확인하지 못했습니다";
  if (view.state === "ended") {
    if (view.reason === "unconfigured") return "운영자 비밀 설정이 필요합니다";
    if (view.reason === "logout") return "로그아웃되었습니다";
    return "세션이 종료되었습니다. 다시 로그인해 주세요.";
  }
  return "";
}

function SessionNotice({ view }: { view: WebSessionView }) {
  const [theme] = useDsTheme();
  const navigation = useSyncExternalStore(
    subscribeWebSession, getWebSessionLoginNavigation, getServerWebSessionLoginNavigation,
  );
  const goToLogin = () => startWebSessionLoginNavigation(() => window.location.assign(loginPageHref()));
  return (
    <div
      className="ds-root"
      data-theme={theme}
      data-market="kr"
      style={{ minHeight: "100dvh", display: "grid", placeItems: "center", padding: "var(--ds-space-lg)" }}
    >
      <section className="ds-card" role={view.state === "checking" ? "status" : "alert"} style={{ width: "min(360px, 100%)", textAlign: "center" }}>
        <p className="ds-prose-title" style={{ margin: 0 }}>{noticeText(view)}</p>
        {view.state === "unavailable" ? (
          <button className="ds-btn ds-btn--primary" type="button" style={{ marginTop: "var(--ds-space-md)" }} onClick={() => void checkWebSession()}>
            다시 시도
          </button>
        ) : null}
        {view.state === "ended" && navigation === "stalled" ? (
          <>
            <p className="ds-hint">진행 중인 요청의 응답을 기다리고 있습니다. 응답이 오지 않으면 주문·작업 내역을 확인한 뒤 로그인 화면으로 이동할 수 있습니다.</p>
            <button className="ds-btn ds-btn--secondary" type="button" onClick={leaveWebSessionWhileWaiting}>
              대기 중단하고 로그인 화면으로 이동
            </button>
          </>
        ) : null}
        {view.state === "ended" && navigation !== "stalled" ? (
          <button
            className="ds-btn ds-btn--primary"
            type="button"
            style={{ marginTop: "var(--ds-space-md)" }}
            disabled={navigation !== "idle"}
            onClick={goToLogin}
          >
            {navigation !== "idle" ? "요청 결과 확인 중" : view.reason === "unconfigured" ? "로그인 화면" : "다시 로그인"}
          </button>
        ) : null}
      </section>
    </div>
  );
}

export function SessionProvider({ children }: { children: ReactNode }) {
  const view = useSyncExternalStore(subscribeWebSession, getWebSessionView, getServerWebSessionView);
  useEffect(() => startWebSession(), []);
  const hidden = view.state !== "authenticated";
  // 데이터 화면이 내려가 스트림·타이머가 정리된 뒤 한 번 더 캐시를 지운다.
  useEffect(() => {
    if (hidden) clearWebSessionCaches();
  }, [hidden]);
  if (view.state === "authenticated") return <>{children}</>;
  return <SessionNotice view={view} />;
}
