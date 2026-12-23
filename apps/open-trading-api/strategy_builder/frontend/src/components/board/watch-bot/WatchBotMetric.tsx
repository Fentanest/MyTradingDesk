export interface WatchBotMetricProps {
  label: string;
  value: string;
  hint?: string;
  toneColor?: string;
  size?: "md" | "lg";
}

/** 워치봇 화면 공용 지표 타일 — 라벨·값·선택 힌트/강조색/크기. */
export function WatchBotMetric({
  label,
  value,
  hint,
  toneColor,
  size = "md",
}: WatchBotMetricProps) {
  return (
    <div className="ds-stat">
      <span className="ds-stat-label">{label}</span>
      <strong
        className={size === "lg" ? "ds-data-lg" : "ds-data-md"}
        style={toneColor ? { color: toneColor } : undefined}
      >
        {value}
      </strong>
      {hint ? <span className="ds-caption">{hint}</span> : null}
    </div>
  );
}
