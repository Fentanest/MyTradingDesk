"use client";

import { useEffect, useRef } from "react";

/** 인증 값은 부모 화면의 메모리에만 둔다. 네이티브 모달이 초점과 Escape를 처리한다. */
export function OperatorAuthDialog({ open, token, onTokenChange, onClose }: {
  open: boolean;
  token: string;
  onTokenChange: (value: string) => void;
  onClose: () => void;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!open || !dialog) return;
    if (!dialog.open) dialog.showModal();
  }, [open]);

  if (!open) return null;
  return (
    <dialog
      ref={dialogRef}
      className="ds-card"
      aria-labelledby="agents-auth-title"
      onCancel={onClose}
      onClose={onClose}
      style={{ width: "min(420px, calc(100vw - 32px))", margin: "auto", color: "var(--ds-ink)", maxHeight: "80dvh", overflowY: "auto" }}
    >
      <h2 id="agents-auth-title" className="ds-prose-title">관리자 인증</h2>
      <p className="ds-hint">분석 실행·중지·재시작에는 관리자 인증이 필요합니다. 인증 정보는 페이지를 떠나면 사라집니다.</p>
      <label className="ds-field">
        <span className="ds-label">운영자 토큰</span>
        <input className="ds-input" type="password" autoComplete="off" autoFocus value={token} onChange={(event) => onTokenChange(event.target.value)} />
      </label>
      <div className="ds-row" style={{ justifyContent: "flex-end", marginTop: "var(--ds-space-sm)" }}>
        <button className="ds-btn ds-btn--utility" type="button" onClick={() => onTokenChange("")}>인증 해제</button>
        <button className="ds-btn ds-btn--primary" type="button" onClick={onClose}>닫기</button>
      </div>
    </dialog>
  );
}
