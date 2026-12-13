"use client";

import { useCallback, useEffect, useState } from "react";
import { AlertTriangle } from "@/generated/frontend-shared/ui/icons";
import {
  getWatchBotNotificationSettings,
  updateWatchBotNotificationSettings,
} from "@/lib/api/watch-bot";
import { ALERT_KIND_LABEL } from "@/lib/watch-bot/notifications";
import type { WatchBotWorkspaceKind } from "@/lib/watch-bot-profile";
import type {
  WatchBotAlertKind,
  WatchBotChannelStatus,
  WatchBotNotificationSettings,
  WatchBotNotificationSettingsUpdate,
} from "@/types/watch-bot";

const REFRESH_MS = 30_000;

export interface DeliveryFailure {
  channel: string;
  failures: number;
  at: string | null;
  reason: string;
}

/** 채널별 마지막 전송이 실패했거나 연속 실패 중이면 앱 안에 보일 경고 목록을 만든다. */
export function deliveryFailures(settings: WatchBotNotificationSettings | null): DeliveryFailure[] {
  if (!settings) return [];
  const rows: [string, WatchBotChannelStatus][] = [
    ["웹훅", settings.delivery_status.webhook],
    ["텔레그램", settings.delivery_status.telegram],
  ];
  return rows
    .filter(([, status]) => status.consecutive_failures > 0 || Boolean(status.last_error))
    .map(([channel, status]) => ({
      channel,
      failures: status.consecutive_failures,
      at: status.last_attempt_at ?? null,
      reason: status.last_error ?? "원인 미확인",
    }));
}

export function NotificationFailureBanner({ failures }: { failures: DeliveryFailure[] }) {
  if (failures.length === 0) return null;
  return (
    <div role="alert" className="ds-card" style={{ borderColor: "var(--ds-danger)", color: "var(--ds-danger)" }}>
      <div className="ds-row" style={{ gap: 8, flexWrap: "wrap" }}>
        <AlertTriangle className="ds-icon" />
        <strong>외부 알림 전송 실패</strong>
      </div>
      <ul style={{ margin: "8px 0 0", paddingLeft: 18 }}>
        {failures.map((failure) => (
          <li key={failure.channel}>
            {failure.channel}: {failure.failures}회 연속 실패 · 최근 시도 {failure.at ?? "-"} · 사유 {failure.reason}
          </li>
        ))}
      </ul>
      <p className="ds-caption" style={{ margin: "8px 0 0" }}>
        주문과 워치봇 평가는 영향을 받지 않습니다. 설정을 확인한 뒤 다음 알림 때 다시 전송됩니다.
      </p>
    </div>
  );
}

interface ViewProps {
  settings: WatchBotNotificationSettings;
  busy: boolean;
  error: string | null;
  webhookUrl: string;
  telegramToken: string;
  telegramChatId: string;
  onWebhookUrl: (value: string) => void;
  onTelegramToken: (value: string) => void;
  onTelegramChatId: (value: string) => void;
  onSave: (update: WatchBotNotificationSettingsUpdate) => void;
}

export function WatchBotNotificationSettingsView(props: ViewProps) {
  const { settings, busy, error } = props;
  const toggleKind = (kind: WatchBotAlertKind) => {
    const current = settings.enabled_alert_kinds;
    props.onSave({
      enabled_alert_kinds: current.includes(kind) ? current.filter((k) => k !== kind) : [...current, kind],
    });
  };
  return (
    <div className="ds-card" data-testid="watch-bot-notification-settings">
      <div className="ds-card-head">
        <strong>외부 알림 (웹훅·텔레그램)</strong>
      </div>
      <p className="ds-caption" style={{ margin: "0 0 8px", fontWeight: 600 }}>
        이 설정은 모든 워치봇 작업 공간(모의·실전)에 공용으로 적용됩니다. 한 곳에서 바꾸면 다른 작업 공간의 알림에도 같은 채널·유형이 쓰입니다.
      </p>
      <p className="ds-caption" style={{ margin: "0 0 8px" }}>
        체결·거절·보호 청산·서킷·매수 중지·전체 주문 중지·시스템 오류를 알립니다. 본문에는 종목·작업명·가격·수량·사유·시각만
        담기며 계좌번호·잔고·키는 보내지 않습니다. URL·토큰은 저장 후 마스킹으로만 표시됩니다.
      </p>
      {error ? <p role="alert" style={{ color: "var(--ds-danger)" }}>{error}</p> : null}
      <div style={{ display: "grid", gap: 12 }}>
        <section>
          <label className="ds-row" style={{ gap: 8 }}>
            <input
              type="checkbox"
              checked={settings.webhook_enabled}
              disabled={busy || !settings.webhook_configured}
              onChange={(event) => props.onSave({ webhook_enabled: event.target.checked })}
            />
            HTTPS 웹훅 사용
          </label>
          <div className="ds-row" style={{ gap: 8, flexWrap: "wrap", marginTop: 6 }}>
            <span className="ds-caption">
              {settings.webhook_configured ? `저장됨: ${settings.webhook_url_masked ?? ""}` : "저장된 URL 없음"}
            </span>
            <input
              className="ds-input"
              type="password"
              autoComplete="off"
              placeholder="https://… (새 URL 입력 시 교체)"
              value={props.webhookUrl}
              onChange={(event) => props.onWebhookUrl(event.target.value)}
            />
            <button
              type="button"
              className="ds-btn ds-btn--sm"
              disabled={busy || !props.webhookUrl.trim()}
              onClick={() => props.onSave({ webhook_url: props.webhookUrl.trim() })}
            >
              URL 저장
            </button>
            {settings.webhook_configured ? (
              <button type="button" className="ds-btn ds-btn--sm" disabled={busy} onClick={() => props.onSave({ clear_webhook_url: true })}>
                URL 삭제
              </button>
            ) : null}
          </div>
        </section>
        <section>
          <label className="ds-row" style={{ gap: 8 }}>
            <input
              type="checkbox"
              checked={settings.telegram_enabled}
              disabled={busy || !settings.telegram_configured}
              onChange={(event) => props.onSave({ telegram_enabled: event.target.checked })}
            />
            텔레그램 봇 사용
          </label>
          <div className="ds-row" style={{ gap: 8, flexWrap: "wrap", marginTop: 6 }}>
            <span className="ds-caption">
              {settings.telegram_configured
                ? `저장됨: 토큰 ${settings.telegram_bot_token_masked ?? ""} · 채팅 ${settings.telegram_chat_id_masked ?? ""}`
                : "저장된 토큰·채팅 ID 없음"}
            </span>
            <input
              className="ds-input"
              type="password"
              autoComplete="off"
              placeholder="봇 토큰"
              value={props.telegramToken}
              onChange={(event) => props.onTelegramToken(event.target.value)}
            />
            <input
              className="ds-input"
              autoComplete="off"
              placeholder="채팅 ID"
              value={props.telegramChatId}
              onChange={(event) => props.onTelegramChatId(event.target.value)}
            />
            <button
              type="button"
              className="ds-btn ds-btn--sm"
              disabled={busy || (!props.telegramToken.trim() && !props.telegramChatId.trim())}
              onClick={() =>
                props.onSave({
                  ...(props.telegramToken.trim() ? { telegram_bot_token: props.telegramToken.trim() } : {}),
                  ...(props.telegramChatId.trim() ? { telegram_chat_id: props.telegramChatId.trim() } : {}),
                })
              }
            >
              저장
            </button>
            {settings.telegram_configured ? (
              <button
                type="button"
                className="ds-btn ds-btn--sm"
                disabled={busy}
                onClick={() => props.onSave({ clear_telegram_token: true, clear_telegram_chat_id: true })}
              >
                삭제
              </button>
            ) : null}
          </div>
        </section>
        <section>
          <strong className="ds-caption">알림 유형</strong>
          <div className="ds-row" style={{ gap: 12, flexWrap: "wrap", marginTop: 4 }}>
            {settings.available_alert_kinds.map((kind) => (
              <label key={kind} className="ds-row" style={{ gap: 4 }}>
                <input
                  type="checkbox"
                  checked={settings.enabled_alert_kinds.includes(kind)}
                  disabled={busy}
                  onChange={() => toggleKind(kind)}
                />
                {ALERT_KIND_LABEL[kind]}
              </label>
            ))}
          </div>
        </section>
      </div>
    </div>
  );
}

export function WatchBotNotificationSettingsPanel({ kind }: { kind: WatchBotWorkspaceKind }) {
  const [settings, setSettings] = useState<WatchBotNotificationSettings | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [webhookUrl, setWebhookUrl] = useState("");
  const [telegramToken, setTelegramToken] = useState("");
  const [telegramChatId, setTelegramChatId] = useState("");

  const load = useCallback(async () => {
    try {
      setSettings(await getWatchBotNotificationSettings(kind));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "외부 알림 설정 조회 실패");
    }
  }, [kind]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [load]);

  const save = async (update: WatchBotNotificationSettingsUpdate) => {
    setBusy(true);
    setError(null);
    try {
      setSettings(await updateWatchBotNotificationSettings(kind, update));
      if (update.webhook_url) setWebhookUrl("");
      if (update.telegram_bot_token) setTelegramToken("");
      if (update.telegram_chat_id) setTelegramChatId("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "외부 알림 설정 저장 실패");
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <NotificationFailureBanner failures={deliveryFailures(settings)} />
      {settings ? (
        <WatchBotNotificationSettingsView
          settings={settings}
          busy={busy}
          error={error}
          webhookUrl={webhookUrl}
          telegramToken={telegramToken}
          telegramChatId={telegramChatId}
          onWebhookUrl={setWebhookUrl}
          onTelegramToken={setTelegramToken}
          onTelegramChatId={setTelegramChatId}
          onSave={(update) => void save(update)}
        />
      ) : error ? (
        <p role="alert" className="ds-caption">{error}</p>
      ) : null}
    </>
  );
}
