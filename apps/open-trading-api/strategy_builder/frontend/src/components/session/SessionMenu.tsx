"use client";

/**
 * 전역 레일 끝의 로그아웃 메뉴(AUTH-04). 이 기기 로그아웃과 모든 기기 로그아웃은
 * 각각 명시 버튼이며, 모든 기기 로그아웃은 확인 문구를 한 번 더 받는다.
 * 로그아웃 뒤 진행 중인 변경 요청의 결과와 그 처리(미확정 기록)를 시간 한도 없이
 * 기다린 다음 로그인 화면으로 이동한다. 이미 보낸 요청은 끊거나 다시 보내지 않는다.
 */

import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { Lock } from "@/generated/frontend-shared/ui/icons";
import {
  getServerWebSessionView,
  getWebSessionView,
  logoutWebSession,
  startWebSessionLoginNavigation,
  subscribeWebSession,
  type WebAccessMode,
} from "@/lib/api/web-session";

export const LAN_RISKS = [
  "같은 망의 공격자가 비밀번호와 세션을 가로챌 수 있습니다. 로그인 비밀번호는 운영자 비밀입니다. 유출되면 재설정 전까지 전체 권한을 빼앗길 수 있습니다.",
  "공격자가 화면 코드를 바꾸면 운영자 확인과 실주문 확인을 통과시켜 실주문을 넣거나 바꿀 수 있습니다.",
  "같은 IP의 다른 포트 서비스에도 세션 쿠키가 전달될 수 있습니다.",
  "HTTP에서는 브라우저 암호 기능·자동 복사·데스크톱 알림이 제한될 수 있습니다.",
  "인증 끄기(WTS_AUTH_DISABLED=true)는 신뢰하는 집·사무실 LAN 전용이며 클라우드 VM(1:1 NAT 포함)에서는 금지입니다.",
];

const MODE_BADGE: Record<WebAccessMode, string> = { lan: "LAN · HTTP", domain: "도메인 · HTTPS" };

export function SessionModeBadge({ mode }: { mode: WebAccessMode | null }) {
  return mode ? <span className="ds-badge ds-session-mode-badge" data-testid="session-mode-badge">{MODE_BADGE[mode]}</span> : null;
}

export function SessionModeNotice({ mode }: { mode: WebAccessMode | null }) {
  if (mode === null) return null;
  return (
    <div className="ds-stack" style={{ gap: "var(--ds-space-xs)", marginBottom: "var(--ds-space-sm)" }}>
      <p className="ds-hint" style={{ margin: 0 }}>
        {mode === "lan"
          ? "LAN 모드 · 암호화되지 않은 연결: 비밀번호·세션·화면 데이터가 평문으로 전송됩니다."
          : "도메인 모드 · HTTPS: 브라우저와 프록시 사이 연결이 암호화됩니다."}
      </p>
      {mode === "lan" ? (
        <ul className="ds-caption" style={{ margin: 0, paddingLeft: "1.2em" }}>
          {LAN_RISKS.map((risk) => <li key={risk}>{risk}</li>)}
        </ul>
      ) : null}
    </div>
  );
}

export function SessionMenu() {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const dialogRef = useRef<HTMLDialogElement>(null);
  const sessionView = useSyncExternalStore(subscribeWebSession, getWebSessionView, getServerWebSessionView);
  const accessMode = sessionView.state === "authenticated" ? sessionView.accessMode : null;

  useEffect(() => {
    const dialog = dialogRef.current;
    if (open && dialog && !dialog.open) dialog.showModal();
  }, [open]);

  const close = () => {
    if (busy) return;
    dialogRef.current?.close();
    setOpen(false);
    setError("");
  };

  const logout = async (all: boolean) => {
    if (busy) return;
    if (all && !window.confirm("모든 기기의 로그인을 종료합니다. 계속할까요?")) return;
    setBusy(true);
    setError("");
    if (!(await logoutWebSession(all))) {
      setBusy(false);
      setError("잠시 후 다시 시도하세요");
      return;
    }
    startWebSessionLoginNavigation(() => window.location.replace("/login"));
  };

  return (
    <>
      <button type="button" className="ds-global-rail-link ds-session-menu" aria-label="로그아웃" title="로그아웃" onClick={() => setOpen(true)}>
        <Lock className="ds-icon ds-icon--md" aria-hidden="true" />
        <span>로그아웃</span>
        <SessionModeBadge mode={accessMode} />
      </button>
      {open ? (
        <dialog
          ref={dialogRef}
          className="ds-card ds-session-dialog"
          aria-labelledby="session-menu-title"
          onCancel={(event) => {
            event.preventDefault();
            close();
          }}
          style={{ width: "min(360px, calc(100vw - 32px))", margin: "auto", color: "var(--ds-ink)" }}
        >
          <h2 id="session-menu-title" className="ds-prose-title" style={{ marginTop: 0 }}>로그아웃</h2>
          <SessionModeNotice mode={accessMode} />
          <div className="ds-stack" style={{ gap: "var(--ds-space-sm)" }}>
            <button className="ds-btn ds-btn--primary" type="button" disabled={busy} onClick={() => void logout(false)}>이 기기 로그아웃</button>
            <button className="ds-btn ds-btn--danger" type="button" disabled={busy} onClick={() => void logout(true)}>모든 기기 로그아웃</button>
            <button className="ds-btn ds-btn--secondary" type="button" disabled={busy} onClick={close}>취소</button>
          </div>
          {error ? <p className="ds-hint" role="alert" style={{ color: "var(--ds-danger)", marginBottom: 0 }}>{error}</p> : null}
        </dialog>
      ) : null}
    </>
  );
}
