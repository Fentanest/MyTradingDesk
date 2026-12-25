"use client";

import type { ReactNode } from "react";
import { useFocusTrap } from "@/generated/frontend-shared/hooks/use-focus-trap";

export function Dialog({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const panelRef = useFocusTrap<HTMLDivElement>(true, onClose, undefined, {
    lockBodyScroll: true,
  });
  return (
    <div
      role="presentation"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
      style={{
        position: "fixed",
        inset: 0,
        // z계급: 내비100 < 모달120 < 시트130 < 풀스크린140 (원 지시서 §10-8)
        zIndex: 120,
        background: "rgba(2,6,23,.64)",
        display: "grid",
        placeItems: "start center",
        padding: "6vh 20px 20px",
      }}
    >
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="ds-card"
        style={{
          width: "min(1100px, 96vw)",
          maxHeight: "88vh",
          overflow: "auto",
        }}
      >
        <div className="ds-card-head" style={{ paddingInline: 0 }}>
          <strong className="ds-data-lg">{title}</strong>
          <button
            type="button"
            className="ds-btn ds-btn--sm ds-btn--utility"
            onClick={onClose}
          >
            닫기
          </button>
        </div>
        {children}
      </div>
    </div>
  );
}

