"use client";

import {
  explainActionLabel,
  explainOperatorLabel,
  explainStatus,
  explainStatusLabel,
  formatExplainBarTime,
  formatExplainOperand,
  formatExplainValue,
} from "@/lib/watch-bot/explain";
import type { WatchBotSignalExplain } from "@/types/watch-bot";

const STATUS_BADGE: Record<string, string> = {
  met: "ds-badge ds-badge--success",
  unmet: "ds-badge",
  unreached: "ds-badge ds-badge--muted",
  error: "ds-badge ds-badge--danger",
};

/** Why the last evaluation decided what it did: condition outcomes and last-bar indicator values. */
export function WatchBotExplainPanel({
  explain,
  market,
}: {
  explain?: WatchBotSignalExplain | null;
  market: "kr" | "us";
}) {
  return (
    <div className="ds-card" data-testid="watch-bot-explain">
      <div className="ds-card-head">
        <div>
          <strong>판단 근거</strong>
          <p className="ds-caption">마지막 평가에서 각 조건이 어떻게 판정됐는지 보여 줍니다.</p>
        </div>
      </div>
      {!explain ? (
        <div className="ds-empty">아직 이 종목의 판단 근거가 기록되지 않았습니다. 다음 평가 후 표시됩니다.</div>
      ) : (
        <div style={{ display: "grid", gap: 12 }}>
          <div className="ds-row" style={{ flexWrap: "wrap", gap: 12 }}>
            <span>평가 봉 <strong>{formatExplainBarTime(explain.evaluated_bar_ts, market)}</strong></span>
            <span>판단 <strong>{explainActionLabel(explain.signal_action)}</strong></span>
            <span style={{ overflowWrap: "anywhere" }}>{explain.signal_reason}</span>
          </div>
          {explain.conditions.length === 0 ? (
            <div className="ds-caption">이 평가에서 판정한 조건이 없습니다.</div>
          ) : (
            <ul style={{ listStyle: "none", padding: 0, margin: 0, display: "grid", gap: 6 }}>
              {explain.conditions.map(condition => {
                const status = explainStatus(condition.status);
                const compared = status === "met" || status === "unmet" || status === "error";
                return (
                  <li key={condition.node_id} style={{ overflowWrap: "anywhere" }}>
                    <span className={STATUS_BADGE[status]} data-status={status}>{explainStatusLabel(condition.status)}</span>{" "}
                    <strong>{condition.title || condition.node_id}</strong>
                    {compared && (condition.left_label || condition.right_label) ? (
                      <span className="ds-caption">
                        {" · "}
                        {formatExplainOperand(condition.left_label, condition.left_value)}
                        {condition.operator ? ` ${explainOperatorLabel(condition.operator)} ` : " "}
                        {formatExplainOperand(condition.right_label, condition.right_value)}
                      </span>
                    ) : null}
                    {status === "error" && condition.error ? (
                      <div className="ds-caption" role="alert">{condition.error}</div>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          )}
          {explain.indicators.length > 0 ? (
            <div>
              <div className="ds-caption">평가 봉의 지표 값</div>
              <ul style={{ listStyle: "none", padding: 0, margin: 0, display: "grid", gap: 4 }}>
                {explain.indicators.map(indicator => (
                  <li key={indicator.node_id}>
                    {indicator.title || indicator.indicator_id}{" "}
                    <span className="ds-caption">({indicator.series_timeframe})</span>{" "}
                    <strong>{formatExplainValue(indicator.value)}</strong>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
}
