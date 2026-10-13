import { deskDirClass } from "@/components/markets/shared/desk/DeskPanels";
import { formatYmd } from "@/lib/boards/live-boards";
import type { MarketNetBuyData } from "./market-net-buy";

export function MarketNetBuyCard({ data, scope, error }: {
  data: MarketNetBuyData | null;
  scope: string;
  error?: string | null;
}) {
  return (
    <div className="ds-card">
      <div className="ds-row" style={{ marginBottom: "var(--ds-space-sm)", flexWrap: "wrap" }}>
        <span className="ds-prose-title">시장 전체 순매수</span>
        {data ? (
          <>
            <span className="ds-badge ds-badge--solid">
              <span className="ds-dot ds-dot--live" />
              실데이터
            </span>
            <span className="ds-badge ds-badge--muted">{formatYmd(data.basisDate)} 거래일 기준</span>
          </>
        ) : (
          <span className="ds-badge ds-badge--muted">unavailable — 한투 0404 응답 없음</span>
        )}
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
          {scope} · 순매수 대금 · 억원
        </span>
      </div>
      <div className="ds-hero-stats">
        {data?.stats.map((stat) => (
          <div key={stat.label} className="ds-stat" style={{ gap: 2 }}>
            <span className="ds-stat-label">{stat.sub ? `└ ${stat.label}` : stat.label}</span>
            <span
              className={`${stat.sub ? "ds-data-md" : "ds-data-lg"} ${stat.amountEok == null ? "" : deskDirClass(stat.amountEok)}`}
              style={{ fontWeight: stat.sub ? 600 : 700 }}
            >
              {stat.amountEok == null ? "—" : `${stat.amountEok > 0 ? "+" : ""}${stat.amountEok.toLocaleString("ko-KR")}`}
            </span>
            {stat.amountEok == null && (
              <span className="ds-caption">미제공 · {stat.unavailableReason || "한투 0404 순매수 대금 미제공"}</span>
            )}
          </div>
        ))}
      </div>
      {!data && <p className="ds-caption">{error || "일별 투자자 합계를 표시할 수 없습니다. 샘플 값으로 대체하지 않습니다."}</p>}
    </div>
  );
}
