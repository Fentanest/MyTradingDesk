"use client";

import { useEffect, useRef, useState } from "react";

/**
 * 인증 값은 부모 화면의 메모리에만 둔다. 네이티브 모달이 초점과 Escape를 처리한다.
 * 입력은 바로 부모 값에 반영되고, 「취소」·Escape 는 창을 연 시점 값으로 되돌린다.
 */
export function OperatorAuthDialog({ open, token, onTokenChange, onClose, className }: {
  open: boolean;
  token: string;
  onTokenChange: (value: string) => void;
  onClose: () => void;
  className?: string;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  // 창을 여는 순간의 값만 기억한다(입력 중 갱신으로 덮지 않는다).
  const [openedWith, setOpenedWith] = useState<string | null>(open ? token : null);
  if (open && openedWith === null) setOpenedWith(token);
  if (!open && openedWith !== null) setOpenedWith(null);
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!open || !dialog) return;
    if (!dialog.open) dialog.showModal();
  }, [open]);

  if (!open) return null;
  const tokenAtOpen = openedWith ?? token;
  const wasAuthenticated = Boolean(tokenAtOpen.trim());
  const cancel = () => {
    onTokenChange(tokenAtOpen);
    onClose();
  };
  return (
    <dialog
      ref={dialogRef}
      className={["ds-card", className].filter(Boolean).join(" ")}
      aria-labelledby="agents-auth-title"
      onCancel={(event) => {
        event.preventDefault();
        cancel();
      }}
      style={{ width: "min(420px, calc(100vw - 32px))", margin: "auto", color: "var(--ds-ink)", maxHeight: "80dvh", overflowY: "auto" }}
    >
      <form
        method="dialog"
        onSubmit={(event) => {
          event.preventDefault();
          if (token.trim()) onClose();
        }}
      >
        <h2 id="agents-auth-title" className="ds-prose-title">관리자 인증</h2>
        <p className="ds-hint">분석 실행·중지·재시작에는 관리자 인증이 필요합니다. 인증 정보는 페이지를 떠나면 사라지며, 실행을 요청할 때 서버가 확인합니다.</p>
        <label className="ds-field">
          <span className="ds-label">인증 키</span>
          <input className="ds-input" type="password" autoComplete="off" autoFocus value={token} onChange={(event) => onTokenChange(event.target.value)} />
        </label>
        <div className="ds-row" style={{ justifyContent: "flex-end", flexWrap: "wrap", marginTop: "var(--ds-space-sm)" }}>
          <button className="ds-btn ds-btn--utility" type="button" disabled={!wasAuthenticated} onClick={() => { onTokenChange(""); onClose(); }}>인증 해제</button>
          <button className="ds-btn ds-btn--secondary" type="button" onClick={cancel}>취소</button>
          <button className="ds-btn ds-btn--primary" type="submit" disabled={!token.trim()}>인증</button>
        </div>
      </form>
    </dialog>
  );
}
