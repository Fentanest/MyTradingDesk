"use client";

/**
 * 전역 레일 끝의 로그아웃 메뉴(AUTH-04). 이 기기 로그아웃과 모든 기기 로그아웃은
 * 각각 명시 버튼이며, 모든 기기 로그아웃은 확인 문구를 한 번 더 받는다.
 * 로그아웃 뒤 진행 중인 변경 요청의 결과와 그 처리(미확정 기록)를 시간 한도 없이
 * 기다린 다음 로그인 화면으로 이동한다. 이미 보낸 요청은 끊거나 다시 보내지 않는다.
 */

import { useEffect, useRef, useState } from "react";
import { Lock } from "@/generated/frontend-shared/ui/icons";
import { logoutWebSession, startWebSessionLoginNavigation } from "@/lib/api/web-session";

export function SessionMenu() {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const dialogRef = useRef<HTMLDialogElement>(null);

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
      <button type="button" className="ds-global-rail-link" aria-label="로그아웃" title="로그아웃" onClick={() => setOpen(true)}>
        <Lock className="ds-icon ds-icon--md" aria-hidden="true" />
        <span>로그아웃</span>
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
