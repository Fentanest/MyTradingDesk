"use client";

import { useEffect, useRef, type ReactNode } from "react";

export function Dialog({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const panelRef = useRef<HTMLDivElement>(null);
  // 부모가 다시 그려져 onClose 가 바뀌어도 포커스를 첫 칸으로 되돌리지 않는다(입력 중 끊김).
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  useEffect(() => {
    const previous = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    panelRef.current
      ?.querySelector<HTMLElement>("input,select,button")
      ?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onCloseRef.current();
      if (event.key !== "Tab" || !panelRef.current) return;
      const focusable = [
        ...panelRef.current.querySelectorAll<HTMLElement>(
          "button,input,select,textarea,[tabindex]:not([tabindex='-1'])",
        ),
      ].filter((element) => !element.hasAttribute("disabled"));
      if (focusable.length === 0) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.body.style.overflow = previous;
      document.removeEventListener("keydown", onKeyDown);
    };
  }, []);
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

