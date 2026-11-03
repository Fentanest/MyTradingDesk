"use client";

import type { ReactNode } from "react";

/** 빌더 확인창 — 브라우저 기본 confirm 대신 앱 안에서 쓰는 중앙 창(데스크톱·모바일 공용). */
export function BuilderDialog({ open, title, description, children, confirmLabel, cancelLabel = "취소", danger = false, confirmDisabled = false, onConfirm, onClose }: {
  open: boolean;
  title: string;
  description?: string;
  children?: ReactNode;
  confirmLabel: string;
  cancelLabel?: string;
  danger?: boolean;
  confirmDisabled?: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  if (!open) return null;
  return (
    <div role="dialog" aria-modal="true" aria-label={title} style={{ position: "fixed", inset: 0, zIndex: 120, display: "flex", alignItems: "center", justifyContent: "center", padding: "var(--ds-space-lg)" }}>
      <button type="button" aria-label={`${title} 닫기`} onClick={onClose} style={{ position: "absolute", inset: 0, border: "none", padding: 0, background: "rgba(0, 0, 0, 0.5)", cursor: "default" }} />
      <div className="ds-modal ds-stack" style={{ position: "relative", width: "min(94vw, 420px)", gap: "var(--ds-space-md)" }}>
        <span className="ds-prose-h3">{title}</span>
        {description ? <p className="ds-prose-body" style={{ margin: 0 }}>{description}</p> : null}
        {children}
        <div className="ds-row" style={{ justifyContent: "flex-end", gap: "var(--ds-space-xs)" }}>
          <button type="button" className="ds-btn ds-btn--secondary" onClick={onClose}>{cancelLabel}</button>
          <button type="button" className={`ds-btn ${danger ? "ds-btn--danger" : "ds-btn--primary"}`} disabled={confirmDisabled} onClick={onConfirm}>{confirmLabel}</button>
        </div>
      </div>
    </div>
  );
}
