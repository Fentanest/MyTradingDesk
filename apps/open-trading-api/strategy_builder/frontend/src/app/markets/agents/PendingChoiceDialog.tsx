"use client";

import { useEffect, useRef } from "react";

export type PendingChoice = "resend" | "new" | "cancel";

/** 접수 결과를 확인하지 못한 요청이 있을 때 새 분석 시작 전 확인 — 이전 요청 다시 보내기 / 새 분석 / 취소. */
export function PendingChoiceDialog({ facts, count, onChoose, className }: {
  facts: string | null;
  count: number;
  onChoose: (choice: PendingChoice) => void;
  className?: string;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = dialogRef.current;
    if (facts && dialog && !dialog.open) dialog.showModal();
  }, [facts]);
  if (!facts) return null;
  return (
    <dialog
      ref={dialogRef}
      className={["ds-card", className].filter(Boolean).join(" ")}
      aria-labelledby="agents-pending-choice-title"
      onCancel={(event) => {
        event.preventDefault();
        onChoose("cancel");
      }}
      style={{ width: "min(460px, calc(100vw - 32px))", margin: "auto", color: "var(--ds-ink)" }}
    >
      <h2 id="agents-pending-choice-title" className="ds-prose-title">접수 결과를 확인하지 못한 요청 {count}건</h2>
      <p className="ds-hint">{facts}</p>
      <div className="ds-row" style={{ justifyContent: "flex-end", flexWrap: "wrap", marginTop: "var(--ds-space-sm)" }}>
        <button className="ds-btn ds-btn--utility" type="button" onClick={() => onChoose("cancel")}>취소</button>
        <button className="ds-btn ds-btn--secondary" type="button" onClick={() => onChoose("new")}>새 분석으로 시작</button>
        <button className="ds-btn ds-btn--primary" type="button" onClick={() => onChoose("resend")}>이전 요청 다시 보내기(같은 번호)</button>
      </div>
    </dialog>
  );
}
