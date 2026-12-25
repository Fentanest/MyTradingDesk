import { useState } from "react";
import { useSheetHistory } from "@/hooks/useSheetHistory";

export type WatchBotJobAction = "start" | "stop" | "run-now";
export type WatchBotConfirmationVariant = "primary" | "danger";

export type WatchBotConfirmation = {
  title: string;
  description: string;
  confirmLabel: string;
  variant?: WatchBotConfirmationVariant;
  action: () => void;
};

export type PendingDryAction = {
  jobId: string;
  action: "start" | "run-now";
  label: string;
};

export function watchBotDryActionLabel(action: "start" | "run-now"): string {
  return action === "start" ? "작업을 시작할까요?" : "이 작업을 지금 실행할까요?";
}

export function pendingDryActionFor(jobId: string, action: "start" | "run-now"): PendingDryAction {
  return { jobId, action, label: watchBotDryActionLabel(action) };
}

/** Shared confirmation sheet + mobile dry-action guard for the WatchBot pages. */
export function useWatchBotConfirmation({
  sheetId,
  isLive,
  viewportMode,
  runAction,
}: {
  sheetId: string;
  isLive: boolean;
  viewportMode: "desktop" | "mobile";
  runAction: (jobId: string, action: WatchBotJobAction) => Promise<unknown>;
}) {
  const [confirmation, setConfirmation] = useState<WatchBotConfirmation | null>(null);
  const [pendingDryAction, setPendingDryAction] = useState<PendingDryAction | null>(null);
  const confirmationSheet = useSheetHistory(sheetId);

  const requestConfirmation = (request: WatchBotConfirmation) => {
    setConfirmation(request);
    confirmationSheet.openSheet();
  };
  const acceptConfirmation = () => {
    const action = confirmation?.action;
    setConfirmation(null);
    confirmationSheet.closeSheet();
    action?.();
  };
  const requestJobAction = (jobId: string, action: WatchBotJobAction) => {
    if (viewportMode === "mobile" && !isLive && (action === "start" || action === "run-now")) {
      setPendingDryAction(pendingDryActionFor(jobId, action));
      return;
    }
    void runAction(jobId, action).catch(() => undefined);
  };
  const acceptDryAction = () => {
    const pending = pendingDryAction;
    setPendingDryAction(null);
    if (pending) void runAction(pending.jobId, pending.action).catch(() => undefined);
  };

  return {
    confirmation,
    setConfirmation,
    confirmationSheet,
    requestConfirmation,
    acceptConfirmation,
    pendingDryAction,
    setPendingDryAction,
    requestJobAction,
    acceptDryAction,
  };
}
